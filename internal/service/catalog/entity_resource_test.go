// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// TestEntityResource_RegisteredOnce proves port_entity is one resource, one data source and one list resource,
// and that the earlier registration is gone (a second framework.RegisterResource call panics at provider start).
func TestEntityResource_RegisteredOnce(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range schemas.Diagnostics {
		t.Errorf("schema diagnostic: %s: %s", d.Summary, d.Detail)
	}
	if schemas.ResourceSchemas["port_entity"] == nil || schemas.DataSourceSchemas["port_entity"] == nil || schemas.ListResourceSchemas["port_entity"] == nil {
		t.Fatal("port_entity must be a resource, a data source and a list resource")
	}
	if schemas.ResourceSchemas["port_entity"].Version != 0 {
		t.Errorf("schema version = %d, want 0", schemas.ResourceSchemas["port_entity"].Version)
	}

	// Only the resource's own file registers it.
	pattern := regexp.MustCompile(`framework.RegisterResource\("port_entity"`)
	var files []string
	err = filepath.Walk(".", func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return walkErr
		}
		raw, readErr := os.ReadFile(path)
		if readErr == nil && pattern.Match(raw) {
			files = append(files, filepath.Base(path))
		}
		return readErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != "entity_resource.go" {
		t.Errorf("framework.RegisterResource(\"port_entity\") appears in %v, want entity_resource.go only", files)
	}
}

// TestEntityResource_NotFoundIdentity: a 404 on Read sets the identity from the prior state, warns naming the
// entity and removes the state.
func TestEntityResource_NotFoundIdentity(t *testing.T) {
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(`{"identifier":"x/y:z"}`)},
		entityExchange{method: "GET", path: "/v1/blueprints/bp/entities/x%2Fy:z", status: 404, body: `{"ok":false}`})
	p := newEntityProto(t, url)
	created := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "x/y:z"}))
	read := p.refresh(created)
	if p.attrs(read.state.val) != nil {
		t.Error("state must be removed")
	}
	if bp, id := p.identityOf(read.state.identity); bp != "bp" || id != "x/y:z" {
		t.Errorf("identity = %q,%q", bp, id)
	}
	if len(read.diags) != 1 || read.diags[0].Severity != tfprotov6.DiagnosticSeverityWarning || !strings.Contains(read.diags[0].Detail, "x/y:z") {
		t.Errorf("diagnostics = %s", entityDiagText(read.diags))
	}
}

// TestEntityResource_ImportByIdentity imports with the resource identity and with an ID; both read the entity.
func TestEntityResource_ImportByIdentity(t *testing.T) {
	const object = `{"identifier":"x/y:z","title":"T"}`
	url, _ := newEntityServer(t,
		entityExchange{method: "GET", path: "/v1/blueprints/a:b/entities/x%2Fy:z", body: entityResp(object)},
		entityExchange{method: "GET", path: "/v1/blueprints/a:b/entities/x%2Fy:z", body: entityResp(object)})
	p := newEntityProto(t, url)
	byIdentity := p.importIdentity("a:b", "x/y:z")
	byID := p.importID("a:b,x/y:z")
	for name, s := range map[string]*entityState{"identity": byIdentity, "id": byID} {
		got := p.attrs(s.val)
		if got["blueprint"] != "a:b" || got["identifier"] != "x/y:z" || got["title"] != "T" {
			t.Errorf("%s: state = %v", name, got)
		}
		if bp, id := p.identityOf(s.identity); bp != "a:b" || id != "x/y:z" {
			t.Errorf("%s: identity = %q,%q", name, bp, id)
		}
	}
}

// TestEntityResource_ReplaceOnKeyChange: a changed blueprint or configured identifier replaces the entity.
func TestEntityResource_ReplaceOnKeyChange(t *testing.T) {
	url, _ := newEntityServer(t, entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(`{"identifier":"item"}`)})
	p := newEntityProto(t, url)
	s0 := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item"}))
	for name, set := range map[string]map[string]any{
		"identifier": {"blueprint": "bp", "identifier": "other"},
		"blueprint":  {"blueprint": "other", "identifier": "item"},
	} {
		plan := p.plan(s0, p.cfg(set))
		p.noErrors(plan.diags)
		if len(plan.replace) != 1 || plan.replace[0].String() != "AttributeName(\""+name+"\")" {
			t.Errorf("changing %s: requires replace = %v", name, plan.replace)
		}
	}
	// An identifier that is not configured never forces a replacement.
	plan := p.plan(s0, p.cfg(map[string]any{"blueprint": "bp"}))
	p.noErrors(plan.diags)
	if len(plan.replace) != 0 {
		t.Errorf("an unset identifier planned a replacement: %v", plan.replace)
	}
}

// TestEntityAccTeamName: the acceptance fixtures name teams by a value that is also the identifier of the team's entity.
// Port derives that identifier by replacing hyphens with underscores, and rejects an entity whose team is not an
// existing _team identifier (the smoke run of TestAccPortEntity_basic failed on a hyphenated team name).
func TestEntityAccTeamName(t *testing.T) {
	name := entityAccTeamName()
	if name == "" || strings.ContainsAny(name, "-. ") || name != strings.ToLower(name) {
		t.Errorf("team name %q must be lowercase letters, digits and underscores, so it is its own _team identifier", name)
	}
	if other := entityAccTeamName(); other == name {
		t.Errorf("two team names are equal: %q", name)
	}
}
