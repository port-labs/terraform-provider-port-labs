// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestIntegrationResource_NotFoundIdentity(t *testing.T) {
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	core := p.core()
	testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, nil))).Diagnostics)
	fake.remove(testIntegrationID)

	resp := core.refresh()
	testIntegrationNoErrors(t, "read", resp.Diagnostics)
	if !p.isNull(resp.NewState) {
		t.Fatal("a missing integration removes the state")
	}
	warnings := testIntegrationDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Integration not found")
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail, testIntegrationID) {
		t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
	}
	if resp.NewIdentity == nil {
		t.Fatal("the response keeps the identity")
	}
	raw, err := resp.NewIdentity.IdentityData.Unmarshal(p.idType)
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := raw.As(&attrs); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := attrs["installation_id"].As(&id); err != nil || id != testIntegrationID {
		t.Fatalf("identity %q, %v", id, err)
	}
}

func TestIntegrationResource_ImportState(t *testing.T) {
	seed := func(fake *testIntegrationFake, ids ...string) {
		for _, id := range ids {
			fake.add(id, map[string]any{"installationAppType": "kafka", "installationType": "OnPrem"})
		}
	}
	importState := func(p *testIntegrationProbe, req *tfprotov6.ImportResourceStateRequest) *tfprotov6.ImportResourceStateResponse {
		t.Helper()
		req.TypeName = testIntegrationType
		resp, err := p.server.ImportResourceState(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	t.Run("the ID is the installation_id", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		seed(fake, "abc")
		p := newTestIntegrationProbe(t, fake)
		resp := importState(p, &tfprotov6.ImportResourceStateRequest{ID: "abc"})
		testIntegrationNoErrors(t, "import", resp.Diagnostics)
		if id, _ := p.str(resp.ImportedResources[0].State, "installation_id"); id != "abc" {
			t.Fatalf("installation_id %q", id)
		}
		if resp.ImportedResources[0].Identity == nil {
			t.Fatal("import sets the identity")
		}
		if len(fake.log()) != 0 {
			t.Fatal("the import itself reads nothing: the read after it does")
		}
	})
	t.Run("the identity wins over the ID", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		seed(fake, "abc", "other")
		p := newTestIntegrationProbe(t, fake)
		resp := importState(p, &tfprotov6.ImportResourceStateRequest{ID: "abc", Identity: p.identity("other")})
		testIntegrationNoErrors(t, "import", resp.Diagnostics)
		if id, _ := p.str(resp.ImportedResources[0].State, "installation_id"); id != "other" {
			t.Fatalf("installation_id %q", id)
		}
	})
	t.Run("an ID that is no installation id is an error naming the format", func(t *testing.T) {
		p := newTestIntegrationProbe(t, newTestIntegrationFake(t))
		for _, id := range []string{"A.B", "", strings.Repeat("a", 54), "a b"} {
			resp := importState(p, &tfprotov6.ImportResourceStateRequest{ID: id})
			errs := testIntegrationDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid import ID")
			if len(errs) != 1 || !strings.Contains(errs[0].Detail, "installation ID") || !strings.Contains(errs[0].Detail, "lowercase letters") {
				t.Fatalf("%q: %v", id, testIntegrationSummaries(resp.Diagnostics))
			}
			if len(resp.ImportedResources) != 0 {
				t.Fatalf("%q: nothing is imported", id)
			}
		}
	})
	t.Run("importing an integration Port does not have is an error at the read", func(t *testing.T) {
		p := newTestIntegrationProbe(t, newTestIntegrationFake(t))
		core := p.core()
		resp := importState(p, &tfprotov6.ImportResourceStateRequest{ID: "ghost"})
		testIntegrationNoErrors(t, "import", resp.Diagnostics)
		imported := resp.ImportedResources[0]
		core.state, core.private, core.identity = imported.State, imported.Private, imported.Identity
		read := core.refresh()
		if !p.isNull(read.NewState) {
			t.Fatal("no state for an integration Port does not have")
		}
	})
}

func TestIntegrationResource_Delete(t *testing.T) {
	created := func(t *testing.T) (*testIntegrationProbe, *testIntegrationCore, *testIntegrationFake) {
		return testIntegrationCreated(t, testIntegrationConfig(testIntegrationID, nil))
	}
	t.Run("404 is success without a wait", func(t *testing.T) {
		p, core, fake := created(t)
		fake.remove(testIntegrationID)
		resp := core.destroy()
		testIntegrationNoErrors(t, "delete", resp.Diagnostics)
		if got := fake.methodString(); got != "DELETE" {
			t.Fatalf("requests: %s", got)
		}
		if resp.NewState != nil && !p.isNull(resp.NewState) {
			t.Fatal("the state is removed")
		}
	})
	t.Run("202 then found then 404 is success", func(t *testing.T) {
		_, core, fake := created(t)
		fake.deleteStatus, fake.deleteLinger = 202, 3
		testIntegrationNoErrors(t, "delete", core.destroy().Diagnostics)
		if fake.count("DELETE") != 1 || fake.count("GET") != 4 {
			t.Fatalf("requests: %s", fake.methodString())
		}
	})
	t.Run("always found is an error after the bound and the state stays", func(t *testing.T) {
		p, core, fake := created(t)
		fake.deleteStatus, fake.deleteLinger = 202, 1<<30
		integrationDeleteWaitTimeout = 100 * time.Millisecond // restored by the probe's cleanup
		resp := core.destroy()
		errs := testIntegrationDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Deleting integration")
		if len(errs) != 1 || !strings.Contains(errs[0].Detail, "in time") {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
		}
		if resp.NewState != nil && p.isNull(resp.NewState) {
			t.Fatal("the state is kept when the delete did not finish")
		}
		if fake.count("DELETE") != 1 {
			t.Fatalf("the DELETE is sent once: %s", fake.methodString())
		}
	})
	t.Run("an error answer is reported and the state stays", func(t *testing.T) {
		_, core, fake := created(t)
		fake.override = func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
			if r.Method == "DELETE" {
				return 403, `{"ok":false,"error":"forbidden","message":"forbidden"}`, nil, true
			}
			return 0, "", nil, false
		}
		resp := core.destroy()
		if !testIntegrationHasError(resp.Diagnostics) || !strings.Contains(strings.Join(testIntegrationSummaries(resp.Diagnostics), " "), "admin") {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
		}
	})
}
