// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestPagePermissionsResource_NotFoundIdentity(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage("example-page", nil)
	p := newTestPagePermissionsProbe(t, fake)
	c := p.core()
	config := p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Admin"}}, nil))
	testPagePermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
	prior := c.identity

	fake.removePage("example-page")
	read := c.refresh()
	warnings := testPagePermissionsDiag(read.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Page not found")
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail, "example-page") {
		t.Fatalf("want one warning naming the page, got %v", testPagePermissionsSummaries(read.Diagnostics))
	}
	if !p.isNull(read.NewState) {
		t.Fatal("the state must be removed")
	}
	got, err := read.NewIdentity.IdentityData.Unmarshal(p.idType)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := prior.IdentityData.Unmarshal(p.idType)
	if !got.Equal(want) {
		t.Fatalf("identity %s, want the prior identity %s", got, want)
	}
}

func TestPagePermissionsResource_ImportState(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	p := newTestPagePermissionsProbe(t, fake)
	ctx := context.Background()
	imp := func(req *tfprotov6.ImportResourceStateRequest) *tfprotov6.ImportResourceStateResponse {
		t.Helper()
		req.TypeName = testPagePermissionsType
		resp, err := p.server.ImportResourceState(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := imp(&tfprotov6.ImportResourceStateRequest{ID: "a/b:c"})
	testPagePermissionsNoErrors(t, "import by ID", resp.Diagnostics)
	m := p.model(resp.ImportedResources[0].State)
	if m.PageIdentifier.ValueString() != "a/b:c" || m.ID.ValueString() != "a/b:c" {
		t.Fatalf("state: %+v", m)
	}
	if resp.ImportedResources[0].Identity == nil {
		t.Fatal("the identity must be set on import")
	}
	// The framework keeps its own marker in private data; the ownership record is never written by an import.
	if strings.Contains(string(resp.ImportedResources[0].Private), pagePermissionsOwnedKey) {
		t.Fatalf("import must not write the ownership record, got %q", resp.ImportedResources[0].Private)
	}

	// Identity wins over the ID.
	resp = imp(&tfprotov6.ImportResourceStateRequest{ID: "ignored", Identity: p.identity("from-identity")})
	testPagePermissionsNoErrors(t, "import by identity", resp.Diagnostics)
	if got := p.model(resp.ImportedResources[0].State).PageIdentifier.ValueString(); got != "from-identity" {
		t.Fatalf("identity must win over the ID, got %q", got)
	}

	// An invalid ID names the expected format.
	resp = imp(&tfprotov6.ImportResourceStateRequest{ID: ".."})
	errs := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid import ID")
	if len(errs) != 1 || !strings.Contains(errs[0].Detail, "example-page") {
		t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
	}
}

func TestPagePermissionsResource_DeleteWarns(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage("example-page", nil)
	p := newTestPagePermissionsProbe(t, fake)
	c := p.core()
	config := p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Admin"}}, map[string][]string{"teams": {"t"}}))
	testPagePermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)

	fake.reset()
	fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
		t.Errorf("Delete must send no request, got %v", r)
		return http.StatusInternalServerError, "", nil, true
	}
	resp := c.destroy()
	testPagePermissionsNoErrors(t, "delete", resp.Diagnostics)
	warnings := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Page permissions remain in Port")
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail, "example-page") || !strings.Contains(warnings[0].Detail, "read.roles") {
		t.Fatalf("want one warning naming the page and its lists, got %v", testPagePermissionsSummaries(resp.Diagnostics))
	}
	if !p.isNull(resp.NewState) {
		t.Fatal("the state must be removed")
	}
	if got := fake.list("example-page", "read", "roles"); len(got) != 1 {
		t.Fatalf("Port keeps the lists, got %v", got)
	}
}

func testPagePermissionsShortPropagation(t *testing.T) {
	t.Helper()
	timeout, delay, maxWait := pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait
	pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait = 400*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait = timeout, delay, maxWait
	})
}

func TestPagePermissionsResource_PropagationRetry(t *testing.T) {
	testPagePermissionsShortPropagation(t)
	config := func(p *testPagePermissionsProbe) *tfprotov6.DynamicValue {
		return p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Admin"}}, nil))
	}

	t.Run("a 404 that goes away", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		// The confirming GET of the permissions answers 404 too: the page is not visible yet.
		fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
			if n <= 2 {
				return http.StatusNotFound, `{"ok":false,"error":"not_found","message":"not yet"}`, nil, true
			}
			return 0, "", nil, false
		}
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		resp := c.applyConfig(config(p))
		testPagePermissionsNoErrors(t, "create", resp.Diagnostics)
		if got := testPagePermissionsMethods(fake); got != "PATCH,GET,PATCH,GET,PATCH" {
			t.Fatalf("requests %s", got)
		}
		testPagePermissionsEqualLists(t, "state", p.lists(p.resType, c.state), map[string][]string{"read.roles": {"Admin"}})
	})

	t.Run("a 404 that stays", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t) // no page: every request answers 404
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		resp := c.applyConfig(config(p))
		errs := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Page not found")
		if len(errs) != 1 || errs[0].Attribute == nil || errs[0].Attribute.String() != `AttributeName("page_identifier")` {
			t.Fatalf("want an attribute error on page_identifier, got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		if d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions"); len(d) != 0 {
			t.Fatalf("a page that stays missing is not an invalid principal: %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		if resp.NewState != nil && !p.isNull(resp.NewState) {
			t.Fatal("no state may be written for a missing page")
		}
		if n := len(fake.bodies(http.MethodPatch)); n < 2 {
			t.Fatalf("the 404 must be retried, got %d PATCH requests", n)
		}
	})

	t.Run("create without lists checks the page with a retried GET", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
			if r.Method == http.MethodGet && n == 1 {
				return http.StatusNotFound, `{"ok":false,"error":"not_found","message":"not yet"}`, nil, true
			}
			return 0, "", nil, false
		}
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		testPagePermissionsNoErrors(t, "create", c.applyConfig(p.resource(map[string]any{"page_identifier": "example-page"})).Diagnostics)
		if got := testPagePermissionsMethods(fake); got != "GET,GET" {
			t.Fatalf("requests %s", got)
		}
	})

	t.Run("Read never retries a 404", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		testPagePermissionsNoErrors(t, "create", c.applyConfig(config(p)).Diagnostics)
		fake.removePage("example-page")
		fake.reset()
		c.refresh()
		if got := testPagePermissionsMethods(fake); got != "GET" {
			t.Fatalf("Read sends one GET, got %s", got)
		}
	})

	t.Run("an update retries a 404 while the permissions are not visible", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		testPagePermissionsNoErrors(t, "create", c.applyConfig(config(p)).Diagnostics)
		fake.reset()
		fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
			if n == 1 {
				return http.StatusNotFound, `{"ok":false,"error":"not_found","message":"not yet"}`, nil, true
			}
			return 0, "", nil, false
		}
		next := p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Member"}}, nil))
		testPagePermissionsNoErrors(t, "update", c.applyConfig(next).Diagnostics)
		if got := testPagePermissionsMethods(fake); got != "PATCH,GET,PATCH" {
			t.Fatalf("requests %s", got)
		}
	})
}

func TestPagePermissionsResource_UnusableResponseIsReread(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage("example-page", nil)
	fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
		if r.Method == http.MethodPatch {
			// Port stores the list but the answer cannot be decoded: one GET settles it.
			fake.pages["example-page"]["read"] = map[string][]string{"roles": {"Admin"}}
			return http.StatusOK, "not json", nil, true
		}
		return 0, "", nil, false
	}
	p := newTestPagePermissionsProbe(t, fake)
	c := p.core()
	config := p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Admin"}}, nil))
	resp := c.applyConfig(config)
	testPagePermissionsNoErrors(t, "create", resp.Diagnostics)
	if got := testPagePermissionsMethods(fake); got != "PATCH,GET" {
		t.Fatalf("requests %s", got)
	}
	testPagePermissionsEqualLists(t, "state", p.lists(p.resType, c.state), map[string][]string{"read.roles": {"Admin"}})
}

func TestPagePermissionsResource_UnconfiguredProvider(t *testing.T) {
	r := &pagePermissionsResource{}
	var diags diag.Diagnostics
	if !r.notConfigured(&diags) || !diags.HasError() {
		t.Fatal("a resource without a client must report an error, not panic")
	}
}

// V-U15: a PATCH 404 on a page whose permissions exist names a principal Port cannot resolve.
func TestPagePermissionsResource_PrincipalNotFound(t *testing.T) {
	// Any extra retry would sleep for an hour, so the test hangs instead of passing by waiting.
	timeout, delay, maxWait := pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait
	pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait = time.Hour, time.Hour, time.Hour
	t.Cleanup(func() {
		pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait = timeout, delay, maxWait
	})
	const message = `Team with identifier "tf-x" was not found`
	teamNotFound := func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
		if r.Method != http.MethodPatch {
			return 0, "", nil, false
		}
		return http.StatusNotFound, `{"ok":false,"error":"not_found","message":"Team with identifier \"tf-x\" was not found"}`,
			map[string]string{"X-Trace-Id": "t1"}, true
	}
	count := func(fake *testPagePermissionsFake, method string) int {
		n := 0
		for _, m := range fake.methods() {
			if m == method {
				n++
			}
		}
		return n
	}
	checkDiag := func(t *testing.T, diags []*tfprotov6.Diagnostic, wantPath string) {
		t.Helper()
		if d := testPagePermissionsDiag(diags, tfprotov6.DiagnosticSeverityError, "Page not found"); len(d) != 0 {
			t.Fatalf("an existing page is never reported as not found: %v", testPagePermissionsSummaries(diags))
		}
		d := testPagePermissionsDiag(diags, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")
		if len(d) != 1 || d[0].Attribute == nil || d[0].Attribute.String() != wantPath {
			t.Fatalf("want one \"Invalid page permissions\" error at %s, got %v", wantPath, testPagePermissionsSummaries(diags))
		}
		if !strings.Contains(d[0].Detail, message) || !strings.Contains(d[0].Detail, "t1") || !strings.Contains(d[0].Detail, "team identifier") {
			t.Fatalf("detail must carry Port's message, the trace id and the identifier note: %s", d[0].Detail)
		}
	}

	t.Run("create", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		fake.override = teamNotFound
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		resp := c.applyConfig(p.resource(testPagePermissionsConfig("example-page", nil, map[string][]string{"teams": {"tf-x"}})))
		if got := count(fake, "PATCH"); got != 2 {
			t.Fatalf("want 2 PATCH, got %d (%s)", got, testPagePermissionsMethods(fake))
		}
		if got := count(fake, "GET"); got != 1 {
			t.Fatalf("want 1 GET, got %d (%s)", got, testPagePermissionsMethods(fake))
		}
		checkDiag(t, resp.Diagnostics, `AttributeName("update").AttributeName("teams")`)
		if resp.NewState != nil && !p.isNull(resp.NewState) {
			t.Fatal("no state may be written")
		}
	})

	t.Run("update keeps the prior state and record", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		testPagePermissionsNoErrors(t, "create", c.applyConfig(p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Admin"}}, nil))).Diagnostics)
		priorState, priorPrivate := c.state, c.private
		fake.reset()
		fake.override = teamNotFound
		resp := c.applyConfig(p.resource(testPagePermissionsConfig("example-page",
			map[string][]string{"roles": {"Admin"}}, map[string][]string{"teams": {"tf-x"}})))
		checkDiag(t, resp.Diagnostics, `AttributeName("update").AttributeName("teams")`)
		testPagePermissionsStatesEqual(t, p, "state after the failed update", priorState, resp.NewState)
		if string(resp.Private) != string(priorPrivate) {
			t.Fatalf("private data %q, want %q", resp.Private, priorPrivate)
		}
		if got := count(fake, "PATCH"); got != 2 {
			t.Fatalf("want 2 PATCH, got %d", got)
		}
	})

	t.Run("a page that became visible in between succeeds", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
			if r.Method == http.MethodPatch && n == 1 {
				return http.StatusNotFound, `{"ok":false,"error":"not_found","message":"not yet"}`, nil, true
			}
			return 0, "", nil, false
		}
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		testPagePermissionsNoErrors(t, "create", c.applyConfig(p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Admin"}}, nil))).Diagnostics)
		if got := testPagePermissionsMethods(fake); got != "PATCH,GET,PATCH" {
			t.Fatalf("requests %s", got)
		}
		testPagePermissionsEqualLists(t, "state", p.lists(p.resType, c.state), map[string][]string{"read.roles": {"Admin"}})
	})

	t.Run("the confirming GET fails", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage("example-page", nil)
		fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
			if r.Method == http.MethodPatch {
				return http.StatusNotFound, `{"ok":false,"error":"not_found","message":"x"}`, nil, true
			}
			return http.StatusInternalServerError, `{"ok":false,"error":"boom","message":"boom"}`, nil, true
		}
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		resp := c.applyConfig(p.resource(testPagePermissionsConfig("example-page", map[string][]string{"roles": {"Admin"}}, nil)))
		d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Creating page permissions")
		if len(d) != 1 || !strings.Contains(d[0].Detail, "500") {
			t.Fatalf("want a general error with status 500, got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		if got := count(fake, "PATCH"); got != 1 {
			t.Fatalf("no further PATCH after a failed confirmation, got %d", got)
		}
	})
}
