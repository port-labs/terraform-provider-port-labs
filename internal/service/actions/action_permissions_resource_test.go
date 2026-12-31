// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"testing"

	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// TestActionPermissionsRegistration checks that the resource and the data source register themselves and that no
// list resource does.
func TestActionPermissionsRegistration(t *testing.T) {
	if _, ok := framework.RegisteredResources[testActionPermissionsType]; !ok {
		t.Error("the resource is not registered")
	}
	if _, ok := framework.RegisteredDataSources[testActionPermissionsType]; !ok {
		t.Error("the data source is not registered")
	}
	if _, ok := framework.RegisteredListResources[testActionPermissionsType]; ok {
		t.Error("no list resource may be registered: standards section 22 excludes it")
	}
	if v := actionPermissionsResourceSchema().Version; v != 0 {
		t.Errorf("schema version %d, want 0", v)
	}
	schema := actionPermissionsResourceSchema()
	if !schema.Attributes["action_identifier"].IsRequired() {
		t.Error("action_identifier must be required")
	}
	// C3: no child is Computed, so nothing promises a value Port may change.
	for _, side := range []string{"execute", "approve"} {
		if schema.Attributes[side].IsComputed() || !schema.Attributes[side].IsOptional() {
			t.Errorf("%s must be optional and not computed", side)
		}
	}
}

func TestActionPermissionsIdentityIsSetOnEveryWrite(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, map[string]any{"roles": []string{"Admin"}}, nil))
	created := c.applyConfig(config)
	testActionPermissionsNoErrors(t, "create", created.Diagnostics)
	if created.NewIdentity == nil {
		t.Fatal("Create must set the identity")
	}
	update := p.resource(testActionPermissionsConfig(testActionPermissionsAction, map[string]any{"roles": []string{"Member"}}, nil))
	updated := c.applyConfig(update)
	testActionPermissionsNoErrors(t, "update", updated.Diagnostics)
	if updated.NewIdentity == nil {
		t.Fatal("Update must set the identity")
	}
	if c.refresh().NewIdentity == nil {
		t.Fatal("Read must set the identity")
	}
	// Import by ID and by identity both set the state identifier, the id and the identity.
	for _, byIdentity := range []bool{false, true} {
		imported := p.core()
		imported.importAction(testActionPermissionsAction, byIdentity)
		m := p.model(imported.state)
		if m.ActionIdentifier.ValueString() != testActionPermissionsAction || m.ID.ValueString() != testActionPermissionsAction || imported.identity == nil {
			t.Fatalf("import (identity %t): %+v", byIdentity, m)
		}
	}
}

func TestActionPermissionsDataSource(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, testActionPermissionsSeed(t))
	p := newTestActionPermissionsProbe(t, fake)
	read := func(id string) *tfprotov6.ReadDataSourceResponse {
		resp, err := p.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
			TypeName: testActionPermissionsType, Config: p.dynamic(p.dsType, map[string]any{"action_identifier": id}),
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := read(testActionPermissionsAction)
	testActionPermissionsNoErrors(t, "read", resp.Diagnostics)
	testActionPermissionsEqualKeys(t, "data source", testActionPermissionsKeys(t, p.dsType, resp.State), testActionPermissionsAllKeysWant())
	if got := testActionPermissionsMethods(fake); got != "GET" {
		t.Fatalf("the data source sends one GET, got %s", got)
	}

	// Keys Port leaves out are empty lists, false and a null policy, never missing objects.
	fake.addAction("empty-action", nil)
	resp = read("empty-action")
	testActionPermissionsNoErrors(t, "read empty", resp.Diagnostics)
	want := map[string]any{
		"execute.users": []string{}, "execute.roles": []string{}, "execute.teams": []string{}, "execute.owned_by_team": false,
		"approve.users": []string{}, "approve.roles": []string{}, "approve.teams": []string{},
	}
	testActionPermissionsEqualKeys(t, "empty data source", testActionPermissionsKeys(t, p.dsType, resp.State), want)

	// A missing action is an error, not an empty object.
	fake.reset()
	resp = read("missing-action")
	errs := testActionPermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Action not found")
	if len(errs) != 1 || !strings.Contains(errs[0].Detail, "missing-action") {
		t.Fatalf("want one not-found error naming the action, got %v", testActionPermissionsSummaries(resp.Diagnostics))
	}
	if got := testActionPermissionsMethods(fake); got != "GET" {
		t.Fatalf("a 404 must not be retried, got %s", got)
	}

	// Another error is reported with its status.
	fake.override = func(r testActionPermissionsRequest, n int) (int, string, map[string]string, bool) {
		return http.StatusForbidden, `{"ok":false,"message":"no access"}`, nil, true
	}
	resp = read(testActionPermissionsAction)
	if len(testActionPermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Reading port_action_permissions ("+testActionPermissionsAction+")")) != 1 {
		t.Fatalf("want one error, got %v", testActionPermissionsSummaries(resp.Diagnostics))
	}
}

// TestActionPermissionsTeamsAreTeamIdentifiers (TF-46 Review F1, G7): Port resolves a team by the identifier of its
// _team entity, which can differ from the team name, so every description of a teams attribute says so and none says
// "by name".
func TestActionPermissionsTeamsAreTeamIdentifiers(t *testing.T) {
	check := func(where, description string) {
		t.Helper()
		if !strings.Contains(description, "by team identifier") || !strings.Contains(description, "_team") || strings.Contains(description, "by name") {
			t.Errorf("%s teams description must say 'by team identifier' and name the _team entity, got %q", where, description)
		}
	}
	resourceSchema := actionPermissionsResourceSchema()
	for _, side := range []string{"execute", "approve"} {
		rs, ok := resourceSchema.Attributes[side].(rschema.SingleNestedAttribute)
		if !ok {
			t.Fatalf("resource %s is not a nested attribute", side)
		}
		check("resource "+side, rs.Attributes["teams"].GetDescription())
		check("resource "+side+" (markdown)", rs.Attributes["teams"].GetMarkdownDescription())
		ds, ok := actionPermissionsDataSourceSchema().Attributes[side].(dschema.SingleNestedAttribute)
		if !ok {
			t.Fatalf("data source %s is not a nested attribute", side)
		}
		check("data source "+side, ds.Attributes["teams"].GetDescription())
		check("data source "+side+" (markdown)", ds.Attributes["teams"].GetMarkdownDescription())
	}
	if !strings.Contains(resourceSchema.MarkdownDescription, "not by team name") {
		t.Error("the resource notes must state that teams are matched by team identifier, not by team name")
	}
}

// TestActionPermissionsTeamNotFound (TF-46 Review F1): Port answers 404 for a team it cannot resolve. With a team in
// the write, the diagnostic must not claim only that the action is missing: it names the team identifier rule.
func TestActionPermissionsTeamNotFound(t *testing.T) {
	notFound := &portclient.ActionPermissionsError{StatusCode: http.StatusNotFound, Message: "Team with identifier \"my-team\" was not found"}
	withTeams := portclient.ActionPermissionsPatch{Execute: &portclient.ActionPermissionsSidePatch{Teams: portclient.ActionPermissionsList([]string{"my-team"})}}
	withRoles := portclient.ActionPermissionsPatch{Execute: &portclient.ActionPermissionsSidePatch{Roles: portclient.ActionPermissionsList([]string{"Admin"})}}

	var diags diag.Diagnostics
	actionPermissionsAddAPIError(&diags, "Updating", "some-action", &withTeams, notFound)
	if len(diags) != 1 || diags[0].Summary() != "Action or team not found" || !strings.Contains(diags[0].Detail(), "_team entity") ||
		!strings.Contains(diags[0].Detail(), "my-team") || !strings.Contains(diags[0].Detail(), "some-action") {
		t.Fatalf("a 404 for a write with teams must name the team identifier rule and Port's message, got %v", diags)
	}

	diags = nil
	actionPermissionsAddAPIError(&diags, "Updating", "some-action", &withRoles, notFound)
	if len(diags) != 1 || diags[0].Summary() != "Action not found" {
		t.Fatalf("a 404 for a write without teams stays 'Action not found', got %v", diags)
	}
}

// TestActionPermissionsAccTeamName: the acceptance fixtures name teams by a value that is also the identifier of the
// team's entity. Port derives that identifier by replacing hyphens with underscores, so a name of lowercase letters,
// digits and underscores is its own identifier and cannot be refused or read back under another spelling.
func TestActionPermissionsAccTeamName(t *testing.T) {
	name := testAccActionPermissionsTeamName()
	if name == "" || strings.ContainsAny(name, "-. ") || name != strings.ToLower(name) {
		t.Errorf("team name %q must be lowercase letters, digits and underscores, so it is its own _team identifier", name)
	}
	if other := testAccActionPermissionsTeamName(); other == name {
		t.Errorf("two team names are equal: %q", name)
	}
}
