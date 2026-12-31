// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	testAccActionPermissionsAddress    = "port_action_permissions.test"
	testAccActionPermissionsDataSource = "data.port_action_permissions.test"
	testAccActionPermissionsPrefix     = "tf-acc-action-permissions"
)

// Fixtures (a blueprint, an action, a team) are set up through the ticket's own client, never through another
// resource of the provider. Every fixture is removed again with t.Cleanup, which runs in reverse order: the
// action first, then the blueprint, then the team.

// testAccActionPermissionsFixture is the blueprint and the DAY-2 action of one test. RequiredApproval makes the
// action one that needs manual approval, the only kind of action for which the approve side of the permissions
// means anything (Port documents approve as relevant only when manual approval is enabled).
type testAccActionPermissionsFixture struct {
	Blueprint        string
	Action           string
	RequiredApproval bool
}

func testAccActionPermissionsNewFixture() testAccActionPermissionsFixture {
	return testAccActionPermissionsFixture{
		Blueprint: acctest.RandomWithPrefix(testAccActionPermissionsPrefix),
		Action:    acctest.RandomWithPrefix(testAccActionPermissionsPrefix),
	}
}

// testAccActionPermissionsTeamName returns a team name that is also the identifier of the team's entity in the _team
// blueprint. The tests that are not about the team identifier use it, so that a name never differs from its
// identifier there; TestAccPortActionPermissions_teamIdentifier covers the difference. Port derives that identifier from the name by replacing hyphens with underscores, and an object that
// names a team is checked against the identifier (the smoke run of a sibling ticket failed on a hyphenated team
// name). A name of lowercase letters, digits and underscores is its own identifier, so the permissions can neither
// be refused nor read back under another spelling.
func testAccActionPermissionsTeamName() string {
	return fmt.Sprintf("tf_acc_ap_team_%d", acctest.RandInt())
}

// testAccActionPermissionsWait polls until check succeeds, so that a test never uses a fixture before Port serves it.
func testAccActionPermissionsWait(t *testing.T, what string, check func() error) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			testAccActionPermissionsFatalf(t, "%s is not readable after a minute: %v", what, err)
		}
		time.Sleep(time.Second)
	}
}

// testAccActionPermissionsCall sends one request that builds a fixture and repeats it for up to a minute while Port
// refuses it. Port serves a new blueprint or team from several services that catch up at different times, so a
// request that names an object created a moment ago can be refused once and accepted a second later. A repeat that
// finds the object already there (HTTP 409) means an earlier attempt took effect. The test fails with the last
// answer of Port when the minute passes.
func testAccActionPermissionsCall(t *testing.T, what, method, path string, body any) {
	t.Helper()
	client := portacctest.NewPortClient()
	deadline := time.Now().Add(time.Minute)
	for attempt := 1; ; attempt++ {
		_, err := client.Do(context.Background(), method, path, body)
		if err == nil || (attempt > 1 && errors.Is(err, portclient.ErrConflict)) {
			return
		}
		if time.Now().After(deadline) {
			testAccActionPermissionsFatalf(t, "%s: Port refused it %d times in a minute: %v", what, attempt, err)
		}
		time.Sleep(time.Second)
	}
}

// testAccActionPermissionsRemove repeats a deletion for up to two minutes: Port refuses to delete a blueprint or a
// team that is still in use while it finishes deleting the objects that used it. A missing object counts as deleted.
func testAccActionPermissionsRemove(t *testing.T, what, path string) {
	t.Helper()
	client := portacctest.NewPortClient()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		_, err := client.Do(context.Background(), http.MethodDelete, path, nil)
		if err == nil || errors.Is(err, portclient.ErrNotFound) {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("deleting %s: %v", what, err)
			return
		}
		time.Sleep(2 * time.Second)
	}
}

// testAccActionPermissionsCreateBlueprint creates a blueprint without properties and waits until Port serves it.
func testAccActionPermissionsCreateBlueprint(t *testing.T, identifier string) {
	t.Helper()
	path := "/v1/blueprints/" + url.PathEscape(identifier)
	body := map[string]any{
		"identifier": identifier, "title": "Action permissions fixture",
		"schema": map[string]any{"properties": map[string]any{}},
	}
	testAccActionPermissionsCall(t, "creating blueprint fixture "+identifier, http.MethodPost, "/v1/blueprints", body)
	t.Cleanup(func() { testAccActionPermissionsRemove(t, "blueprint fixture "+identifier, path) })
	testAccActionPermissionsWait(t, "blueprint "+identifier, func() error {
		_, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, path, nil)
		return err
	})
}

// testAccActionPermissionsCreateAction creates a DAY-2 self-service action with a webhook invocation. It does not
// wait for the action to be readable: the first permissions request must meet a fresh action. DAY-2 is what
// makes owned_by_team relevant.
func testAccActionPermissionsCreateAction(t *testing.T, fixture testAccActionPermissionsFixture) {
	t.Helper()
	body := map[string]any{
		"identifier": fixture.Action,
		"title":      "Action permissions fixture",
		"icon":       "Default",
		"trigger": map[string]any{
			"type":                "self-service",
			"operation":           "DAY-2",
			"blueprintIdentifier": fixture.Blueprint,
			"userInputs":          map[string]any{"properties": map[string]any{}, "required": []string{}, "order": []string{}},
		},
		"invocationMethod": map[string]any{"type": "WEBHOOK", "url": "https://example.com/tf-acc-webhook"},
		"requiredApproval": fixture.RequiredApproval,
	}
	testAccActionPermissionsCall(t, "creating action fixture "+fixture.Action, http.MethodPost, "/v1/actions", body)
	t.Cleanup(func() { testAccActionPermissionsDeleteAction(t, fixture.Action) })
}

func testAccActionPermissionsDeleteAction(t *testing.T, identifier string) {
	t.Helper()
	testAccActionPermissionsRemove(t, "action fixture "+identifier, "/v1/actions/"+url.PathEscape(identifier))
}

func testAccActionPermissionsCreateFixture(t *testing.T) testAccActionPermissionsFixture {
	t.Helper()
	fixture := testAccActionPermissionsNewFixture()
	testAccActionPermissionsCreateBlueprint(t, fixture.Blueprint)
	testAccActionPermissionsCreateAction(t, fixture)
	return fixture
}

// testAccActionPermissionsCreateApprovalFixture is the fixture of the tests that write the approve side: the same
// blueprint and DAY-2 action, with manual approval enabled.
func testAccActionPermissionsCreateApprovalFixture(t *testing.T) testAccActionPermissionsFixture {
	t.Helper()
	fixture := testAccActionPermissionsNewFixture()
	fixture.RequiredApproval = true
	testAccActionPermissionsCreateBlueprint(t, fixture.Blueprint)
	testAccActionPermissionsCreateAction(t, fixture)
	return fixture
}

// testAccActionPermissionsCreateTeam creates a team and waits until Port serves the team and its _team entity: a
// write that names the team is checked against the entity, which can appear after the team does.
func testAccActionPermissionsCreateTeam(t *testing.T, name string) {
	t.Helper()
	testAccActionPermissionsCall(t, "creating team fixture "+name, http.MethodPost, "/v1/teams", map[string]any{"name": name})
	t.Cleanup(func() {
		testAccActionPermissionsRemove(t, "team fixture "+name, "/v1/teams/"+url.PathEscape(name))
		// Port can keep the team's entity after the team is gone. Removing it is best effort.
		_, _ = portacctest.NewPortClient().Do(context.Background(), http.MethodDelete, "/v1/blueprints/_team/entities/"+url.PathEscape(name), nil)
	})
	testAccActionPermissionsWait(t, "team "+name, func() error {
		_, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, "/v1/teams/"+url.PathEscape(name), nil)
		return err
	})
	testAccActionPermissionsWait(t, "team entity "+name, func() error {
		_, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, "/v1/blueprints/_team/entities/"+url.PathEscape(name), nil)
		return err
	})
}

// testAccActionPermissionsWaitReadable waits until Port returns the permissions of the action. Only helpers that
// write permissions in setup call it; the tests of the first apply do not.
func testAccActionPermissionsWaitReadable(t *testing.T, action string) {
	t.Helper()
	for attempt := 0; attempt < 60; attempt++ {
		_, err := portacctest.NewPortClient().GetActionPermissions(context.Background(), action)
		if err == nil {
			return
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			t.Fatalf("reading the permissions of action %q: %v", action, err)
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("the permissions of action %q were not readable after 60 s", action)
}

// testAccActionPermissionsPatch writes keys out of band, as another writer would.
func testAccActionPermissionsPatch(t *testing.T, action string, patch portclient.ActionPermissionsPatch) {
	t.Helper()
	testAccActionPermissionsWaitReadable(t, action)
	if err := portacctest.NewPortClient().PatchActionPermissions(context.Background(), action, patch); err != nil {
		t.Fatalf("writing the permissions of action %q out of band: %v", action, err)
	}
}

func testAccActionPermissionsSorted(entries []string) []string {
	out := append([]string{}, entries...)
	sort.Strings(out)
	return out
}

// testAccActionPermissionsValues returns every key of the action in Port as "side.attribute" -> value: lists as
// sorted []string, owned_by_team as bool, policy as a compact string ("" when none).
func testAccActionPermissionsValues(action string) (map[string]any, error) {
	permissions, err := portacctest.NewPortClient().GetActionPermissions(context.Background(), action)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, entry := range []struct {
		name string
		side portclient.ActionPermissionsSide
	}{{"execute", permissions.Execute}, {"approve", permissions.Approve}} {
		out[entry.name+".users"] = testAccActionPermissionsSorted(entry.side.Users)
		out[entry.name+".roles"] = testAccActionPermissionsSorted(entry.side.Roles)
		out[entry.name+".teams"] = testAccActionPermissionsSorted(entry.side.Teams)
		policy := actionPermissionsPolicyValue(entry.side.Policy)
		out[entry.name+".policy"] = policy.ValueString()
	}
	out["execute.owned_by_team"] = permissions.Execute.OwnedByTeam
	return out, nil
}

// testAccActionPermissionsCheckValues asserts the named keys of the action in Port. A policy is compared by its
// semantic value.
func testAccActionPermissionsCheckValues(action string, want map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := testAccActionPermissionsValues(action)
		if err != nil {
			return fmt.Errorf("reading permissions of action %q: %w", action, err)
		}
		for key, expected := range want {
			actual := got[key]
			if list, ok := expected.([]string); ok {
				expected = testAccActionPermissionsSorted(list)
			}
			if text, ok := expected.(string); ok && strings.HasSuffix(key, ".policy") && text != "" {
				expected = actionPermissionsPolicyValue([]byte(text)).ValueString()
			}
			if fmt.Sprint(actual) != fmt.Sprint(expected) {
				return fmt.Errorf("action %q %s is %v in Port, want %v", action, key, actual, expected)
			}
		}
		return nil
	}
}

// testAccCheckActionPermissionsDestroy is the finder of the ticket. Destroy removes state only, so the permissions
// and the action must still be readable afterwards: the values as last applied are still in Port.
func testAccCheckActionPermissionsDestroy(s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_action_permissions" {
			continue
		}
		action := rs.Primary.Attributes["action_identifier"]
		if action == "" {
			return errors.New("action_identifier missing from state")
		}
		if _, err := portacctest.NewPortClient().GetActionPermissions(context.Background(), action); err != nil {
			return fmt.Errorf("the permissions of action %q must remain readable after destroy: %w", action, err)
		}
	}
	return nil
}

// testAccCheckActionPermissionsDestroyKeeps is the finder plus the values that must still be in Port.
func testAccCheckActionPermissionsDestroyKeeps(action string, want map[string]any) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if err := testAccCheckActionPermissionsDestroy(s); err != nil {
			return err
		}
		return testAccActionPermissionsCheckValues(action, want)(s)
	}
}

// testAccActionPermissionsRaw is an HCL expression that is written as it is.
type testAccActionPermissionsRaw string

func testAccActionPermissionsHCLValue(value any) string {
	switch typed := value.(type) {
	case []string:
		quoted := make([]string, len(typed))
		for i, entry := range typed {
			quoted[i] = fmt.Sprintf("%q", entry)
		}
		return "[" + strings.Join(quoted, ", ") + "]"
	case bool:
		return fmt.Sprintf("%t", typed)
	case testAccActionPermissionsRaw:
		return string(typed)
	default:
		return fmt.Sprintf("%q", typed)
	}
}

func testAccActionPermissionsSideHCL(name string, keys map[string]any) string {
	if keys == nil {
		return ""
	}
	var attributes []string
	for key := range keys {
		attributes = append(attributes, key)
	}
	sort.Strings(attributes)
	var lines []string
	for _, key := range attributes {
		lines = append(lines, fmt.Sprintf("    %s = %s", key, testAccActionPermissionsHCLValue(keys[key])))
	}
	return fmt.Sprintf("  %s = {\n%s\n  }\n", name, strings.Join(lines, "\n"))
}

// testAccActionPermissionsConfig is the configuration of one port_action_permissions resource named test.
func testAccActionPermissionsConfig(action string, execute, approve map[string]any) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_action_permissions" "test" {
  action_identifier = %q
%s%s}
`, action, testAccActionPermissionsSideHCL("execute", execute), testAccActionPermissionsSideHCL("approve", approve))
}

func testAccActionPermissionsDataSourceConfig(action string, execute, approve map[string]any) string {
	return testAccActionPermissionsConfig(action, execute, approve) + `
data "port_action_permissions" "test" {
  action_identifier = port_action_permissions.test.action_identifier
}
`
}

// testAccActionPermissionsPolicy is a policy over the fixture blueprint, in the form jsonencode writes it.
func testAccActionPermissionsPolicy(blueprint, condition string) testAccActionPermissionsRaw {
	return testAccActionPermissionsRaw(fmt.Sprintf(`jsonencode({
      queries = {
        search = {
          combinator = "and"
          rules = [{ property = "$blueprint", operator = "=", value = %q }]
        }
      }
      conditions = [%q]
    })`, blueprint, condition))
}

// testAccActionPermissionsPolicyHeredoc is a policy with another key order and other spacing than jsonencode writes.
func testAccActionPermissionsPolicyHeredoc(blueprint, condition string) (hcl testAccActionPermissionsRaw, compact string) {
	body := fmt.Sprintf(`{
  "conditions": [ %q ],
  "queries": { "search": { "rules": [ { "value": %q, "operator": "=", "property": "$blueprint" } ], "combinator": "and" } }
}`, condition, blueprint)
	return testAccActionPermissionsRaw("<<-EOT\n" + body + "\nEOT"), body
}

func testAccActionPermissionsStrings(entries ...string) knownvalue.Check {
	checks := make([]knownvalue.Check, len(entries))
	for i, entry := range entries {
		checks[i] = knownvalue.StringExact(entry)
	}
	return knownvalue.SetExact(checks)
}

func testAccActionPermissionsIdentity(action string) statecheck.StateCheck {
	return statecheck.ExpectIdentity(testAccActionPermissionsAddress, map[string]knownvalue.Check{
		"action_identifier": knownvalue.StringExact(action),
	})
}

func testAccActionPermissionsKnown(check knownvalue.Check, attribute ...string) statecheck.StateCheck {
	path := tfjsonpath.New(attribute[0])
	for _, step := range attribute[1:] {
		path = path.AtMapKey(step)
	}
	return statecheck.ExpectKnownValue(testAccActionPermissionsAddress, path, check)
}

// testAccActionPermissionsDiagnostics reads what Port holds for the fixtures of a test: the permissions of the
// action, the action, the team and its _team entity. It is called while the fixtures still exist (from a cleanup of
// the subtest) and returns the lines for testAccActionPermissionsLogFailure.
func testAccActionPermissionsDiagnostics(action, team string) []string {
	var lines []string
	add := func(label, text string) {
		for _, line := range strings.Split(text, "\n") {
			for len(line) > 240 {
				lines = append(lines, label+" "+line[:240])
				line = line[240:]
			}
			if strings.TrimSpace(line) != "" {
				lines = append(lines, label+" "+line)
			}
		}
	}
	if action == "" {
		return lines
	}
	client := portacctest.NewPortClient()
	paths := []string{"/v1/actions/" + url.PathEscape(action) + "/permissions", "/v1/actions/" + url.PathEscape(action)}
	if team != "" {
		paths = append(paths, "/v1/teams/"+url.PathEscape(team), "/v1/blueprints/_team/entities/"+url.PathEscape(team))
	}
	for _, path := range paths {
		raw, err := client.Do(context.Background(), http.MethodGet, path, nil)
		if err != nil {
			add("GET "+path+" failed:", err.Error())
			continue
		}
		if len(raw) > 700 {
			raw = raw[:700]
		}
		add("GET "+path+" ->", string(raw))
	}
	return lines
}

// testAccActionPermissionsFatals holds the message of a fixture helper that failed the test, by top-level test name.
var testAccActionPermissionsFatals sync.Map

// testAccActionPermissionsFatalf records the message for testAccActionPermissionsLogFailure and fails the test.
func testAccActionPermissionsFatalf(t *testing.T, format string, args ...any) {
	t.Helper()
	message := fmt.Sprintf(format, args...)
	testAccActionPermissionsFatals.Store(strings.SplitN(t.Name(), "/", 2)[0], message)
	t.Fatalf("%s", message)
}

// testAccActionPermissionsLogFailure logs what a failed run knows, in the parent test after its failed subtest: the
// fixture error, the error of the step, the fixtures and the diagnostics read while the fixtures still existed. It
// only logs; it never changes the verdict.
func testAccActionPermissionsLogFailure(t *testing.T, action, team string, stepErr error, diagnostics []string) {
	t.Helper()
	t.Logf("diagnostics: action=%s team=%s", action, team)
	if message, ok := testAccActionPermissionsFatals.Load(t.Name()); ok {
		t.Logf("fixture error: %v", message)
	}
	if stepErr != nil {
		// The provider's mismatch diagnostic names the configured and the returned value. Terraform prints it after
		// the source snippet, where a long log is cut, so it comes first and on its own lines.
		if match := regexp.MustCompile(`(?s)The configured (\S+) is (.*?) but Port returned (.*?)\. Port may reject`).FindStringSubmatch(stepErr.Error()); match != nil {
			compact := func(text string) string { return strings.Join(strings.Fields(text), " ") }
			t.Logf("MISMATCH attribute: %s", match[1])
			t.Logf("MISMATCH configured: %.230s", compact(match[2]))
			t.Logf("MISMATCH returned by Port: %.230s", compact(match[3]))
		}
		for _, line := range strings.Split(stepErr.Error(), "\n") {
			for len(line) > 240 {
				t.Logf("step error: %s", line[:240])
				line = line[240:]
			}
			if strings.TrimSpace(line) != "" {
				t.Logf("step error: %s", line)
			}
		}
	} else {
		t.Logf("diagnostics: no step error was recorded (the failure came from a fixture or a check outside the steps)")
	}
	for _, line := range diagnostics {
		t.Logf("%s", line)
	}
}

// TestAccPortActionPermissions_basic proves G1 (the real bodies, read back equal to the configuration), G4 (unset
// keys read back consistently, import verify with every key), G6 (the first PATCH right after the action was
// created) and G7 for a team whose name is its own _team identifier (a hyphenated name is proven by
// TestAccPortActionPermissions_teamIdentifier).
func TestAccPortActionPermissions_basic(t *testing.T) {
	portacctest.PreCheck(t)
	t.Parallel()
	// The fixtures and the steps run as a subtest: the lines logged after a failed subtest (the error of the step,
	// the permissions of the action as Port holds them) follow the failure in the test output, where the build gate
	// reads its details.
	var (
		stepErr     error
		team        string
		action      string
		diagnostics []string
	)
	passed := t.Run("steps", func(t *testing.T) {
		team = testAccActionPermissionsTeamName()
		testAccActionPermissionsCreateTeam(t, team)
		fixture := testAccActionPermissionsCreateFixture(t) // no readiness wait
		action = fixture.Action
		// Registered after the fixtures, so it runs before they are removed.
		t.Cleanup(func() {
			if t.Failed() {
				diagnostics = testAccActionPermissionsDiagnostics(action, team)
			}
		})

		execute := map[string]any{"roles": []string{"Admin"}, "teams": []string{team}, "users": []string{}, "owned_by_team": true}
		approve := map[string]any{"roles": []string{"Member"}, "teams": []string{}, "users": []string{}}
		resource.Test(t, resource.TestCase{
			ErrorCheck:               func(err error) error { stepErr = err; return err },
			PreCheck:                 func() { portacctest.PreCheck(t) },
			TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
			ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
			CheckDestroy:             testAccCheckActionPermissionsDestroy,
			Steps: []resource.TestStep{
				{
					Config: testAccActionPermissionsConfig(fixture.Action, execute, approve),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						testAccActionPermissionsIdentity(fixture.Action),
						testAccActionPermissionsKnown(knownvalue.StringExact(fixture.Action), "id"),
						testAccActionPermissionsKnown(testAccActionPermissionsStrings("Admin"), "execute", "roles"),
						testAccActionPermissionsKnown(testAccActionPermissionsStrings(team), "execute", "teams"),
						testAccActionPermissionsKnown(knownvalue.SetSizeExact(0), "execute", "users"),
						testAccActionPermissionsKnown(knownvalue.Bool(true), "execute", "owned_by_team"),
						testAccActionPermissionsKnown(knownvalue.Null(), "execute", "policy"),
						testAccActionPermissionsKnown(testAccActionPermissionsStrings("Member"), "approve", "roles"),
						testAccActionPermissionsKnown(knownvalue.SetSizeExact(0), "approve", "teams"),
						testAccActionPermissionsKnown(knownvalue.Null(), "approve", "policy"),
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"execute.roles": []string{"Admin"}, "execute.teams": []string{team}, "execute.users": []string{}, "execute.owned_by_team": true,
						"approve.roles": []string{"Member"}, "approve.teams": []string{}, "approve.users": []string{},
					}),
				},
				{
					ResourceName: testAccActionPermissionsAddress, ImportState: true, ImportStateKind: resource.ImportCommandWithID,
					ImportStateId: fixture.Action, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "action_identifier",
				},
				{
					ResourceName: testAccActionPermissionsAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
					ImportStateId: fixture.Action,
					ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionNoop),
					}},
				},
				{
					ResourceName: testAccActionPermissionsAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
					ImportStateId: fixture.Action,
					ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionNoop),
					}},
				},
			},
		})
	})
	if !passed {
		testAccActionPermissionsLogFailure(t, action, team, stepErr, diagnostics)
	}
}

// testAccActionPermissionsCreateTeamWithIdentifier creates a team under any name, waits until Port serves it and
// returns the identifier of its _team entity: the entity whose title is the team name. For a name with hyphens it
// differs from the name (observed in a sibling ticket: team "default-team" is the entity "default_team").
func testAccActionPermissionsCreateTeamWithIdentifier(t *testing.T, name string) string {
	t.Helper()
	testAccActionPermissionsCall(t, "creating team fixture "+name, http.MethodPost, "/v1/teams", map[string]any{"name": name})
	identifier := ""
	t.Cleanup(func() {
		testAccActionPermissionsRemove(t, "team fixture "+name, "/v1/teams/"+url.PathEscape(name))
		if identifier != "" {
			// Port can keep the team's entity after the team is gone. Removing it is best effort.
			_, _ = portacctest.NewPortClient().Do(context.Background(), http.MethodDelete, "/v1/blueprints/_team/entities/"+url.PathEscape(identifier), nil)
		}
	})
	testAccActionPermissionsWait(t, "team "+name, func() error {
		_, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, "/v1/teams/"+url.PathEscape(name), nil)
		return err
	})
	query := map[string]any{"query": map[string]any{"combinator": "and", "rules": []any{map[string]any{"property": "$title", "operator": "=", "value": name}}}}
	testAccActionPermissionsWait(t, "_team entity of team "+name, func() error {
		raw, err := portacctest.NewPortClient().Do(context.Background(), http.MethodPost, "/v1/blueprints/_team/entities/search", query)
		if err != nil {
			return err
		}
		var found struct {
			Entities []struct {
				Identifier string `json:"identifier"`
			} `json:"entities"`
		}
		if err := json.Unmarshal(raw, &found); err != nil {
			return fmt.Errorf("decoding the _team search: %w", err)
		}
		if len(found.Entities) == 0 || found.Entities[0].Identifier == "" {
			return errors.New("no _team entity yet")
		}
		identifier = found.Entities[0].Identifier
		return nil
	})
	return identifier
}

// testAccActionPermissionsProbeTeams sends one PATCH of execute.teams to the probe action, without any 404 retry, and
// returns the diagnostic the provider must report for the same write: "Action or team not found" for a 404, "Invalid
// action permissions" for 400, 413 and 422, "Port stored different action permissions" for a 200 that stores other
// teams than sent, "" for a 200 that stores them as sent. Any other answer fails the test. Port's answer is logged.
func testAccActionPermissionsProbeTeams(t *testing.T, action string, sent []string) string {
	t.Helper()
	patch := portclient.ActionPermissionsPatch{Execute: &portclient.ActionPermissionsSidePatch{Teams: portclient.ActionPermissionsList(sent)}}
	err := portacctest.NewPortClient().PatchActionPermissions(context.Background(), action, patch)
	var apiErr *portclient.ActionPermissionsError
	switch {
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound:
		t.Logf("probe %v: Port answers HTTP 404, message %q, trace id %q", sent, apiErr.Message, apiErr.TraceID)
		return "Action or team not found"
	case errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusRequestEntityTooLarge || apiErr.StatusCode == http.StatusUnprocessableEntity):
		t.Logf("probe %v: Port answers HTTP %d, message %q, trace id %q", sent, apiErr.StatusCode, apiErr.Message, apiErr.TraceID)
		return "Invalid action permissions"
	case err != nil:
		t.Fatalf("probing Port with teams %v: %v", sent, err)
	}
	values, err := testAccActionPermissionsValues(action)
	if err != nil {
		t.Fatalf("reading the permissions of probe action %q: %v", action, err)
	}
	stored, _ := values["execute.teams"].([]string)
	t.Logf("probe %v: Port answers 200 and stores %v", sent, stored)
	if fmt.Sprint(stored) != fmt.Sprint(testAccActionPermissionsSorted(sent)) {
		return "Port stored different action permissions"
	}
	return ""
}

// TestAccPortActionPermissions_teamIdentifier is the live proof of G7: a team with a hyphenated name against the
// identifier of its _team entity. Port must accept and store the identifier, and the provider must read it back as
// sent. Port's answer to the name is recorded, and the provider must report the matching diagnostic. The teams
// descriptions, the notes and the examples say team identifier because of this test.
func TestAccPortActionPermissions_teamIdentifier(t *testing.T) {
	portacctest.PreCheck(t)
	name := acctest.RandomWithPrefix(testAccActionPermissionsPrefix + "-team")
	identifier := testAccActionPermissionsCreateTeamWithIdentifier(t, name)
	t.Logf("team name %q has _team identifier %q", name, identifier)
	probe := testAccActionPermissionsCreateFixture(t)
	fixture := testAccActionPermissionsCreateFixture(t)
	testAccActionPermissionsWaitReadable(t, probe.Action)

	// The name first, so that the identifier probe leaves the identifier stored. Both probes are sent once: a 404 is
	// an answer, not a propagation race.
	nameAnswer := testAccActionPermissionsProbeTeams(t, probe.Action, []string{name})
	if got := testAccActionPermissionsProbeTeams(t, probe.Action, []string{identifier}); got != "" {
		t.Fatalf("Port must accept the team identifier %q and store it as sent, the provider would report %q", identifier, got)
	}

	steps := []resource.TestStep{{
		Config: testAccActionPermissionsConfig(fixture.Action, map[string]any{"teams": []string{identifier}}, nil),
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
			PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
		},
		ConfigStateChecks: []statecheck.StateCheck{
			testAccActionPermissionsKnown(testAccActionPermissionsStrings(identifier), "execute", "teams"),
		},
		Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{"execute.teams": []string{identifier}}),
	}}
	if name == identifier {
		t.Logf("team name and identifier are equal: no name step")
	} else {
		step := resource.TestStep{
			Config: testAccActionPermissionsConfig(fixture.Action, map[string]any{"teams": []string{name}}, nil),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		}
		if nameAnswer != "" {
			step.ExpectError = regexp.MustCompile(nameAnswer)
			step.ConfigPlanChecks = resource.ConfigPlanChecks{}
		}
		steps = append(steps, step)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckActionPermissionsDestroy,
		Steps:                    steps,
	})
}

// TestAccPortActionPermissions_update proves G3 (a removed list keeps Port's value, [] clears, a removed policy
// clears) and G5 (a policy round-trips under semantic equality), as plan V21 states it: approve.teams is added
// together with changes of the execute side (one PATCH that carries both sides), kept when it is removed from the
// configuration, and cleared with an empty list; approve.users = [] is written. The action needs manual approval:
// the approve side is only meaningful for such an action.
func TestAccPortActionPermissions_update(t *testing.T) {
	portacctest.PreCheck(t)
	t.Parallel()
	// The fixtures and the steps run as a subtest, so that a failure is followed by the error of the step (it holds
	// the value Port returned) and the permissions as Port holds them (see TestAccPortActionPermissions_basic).
	var (
		stepErr     error
		team        string
		action      string
		diagnostics []string
	)
	passed := t.Run("steps", func(t *testing.T) {
		team = testAccActionPermissionsTeamName()
		testAccActionPermissionsCreateTeam(t, team)
		fixture := testAccActionPermissionsCreateApprovalFixture(t)
		action = fixture.Action
		t.Cleanup(func() {
			if t.Failed() {
				diagnostics = testAccActionPermissionsDiagnostics(action, team)
			}
		})
		policy1 := testAccActionPermissionsPolicy(fixture.Blueprint, "true")
		policy2, policy2JSON := testAccActionPermissionsPolicyHeredoc(fixture.Blueprint, "true")

		resource.Test(t, resource.TestCase{
			ErrorCheck:               func(err error) error { stepErr = err; return err },
			PreCheck:                 func() { portacctest.PreCheck(t) },
			TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
			ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
			CheckDestroy:             testAccCheckActionPermissionsDestroy,
			Steps: []resource.TestStep{
				{
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin"}, "policy": policy1},
						map[string]any{"roles": []string{"Admin"}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"execute.roles": []string{"Admin"}, "approve.roles": []string{"Admin"},
						"execute.policy": `{"conditions":["true"],"queries":{"search":{"combinator":"and","rules":[{"operator":"=","property":"$blueprint","value":"` + fixture.Blueprint + `"}]}}}`,
					}),
				},
				{
					// One PATCH that carries both sides. The policy is written in another form (same value): nothing
					// is sent for it.
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin", "Member"}, "policy": policy2, "owned_by_team": false},
						map[string]any{"roles": []string{"Admin"}, "teams": []string{team}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						testAccActionPermissionsKnown(testAccActionPermissionsStrings(team), "approve", "teams"),
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"execute.roles": []string{"Admin", "Member"}, "execute.policy": policy2JSON, "execute.owned_by_team": false,
						"approve.roles": []string{"Admin"}, "approve.teams": []string{team},
					}),
				},
				{
					// Removing a list from the configuration keeps Port's value; removing the policy clears it.
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin", "Member"}, "owned_by_team": false},
						map[string]any{"roles": []string{"Admin"}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						testAccActionPermissionsKnown(knownvalue.Null(), "execute", "policy"),
						testAccActionPermissionsKnown(knownvalue.Null(), "approve", "teams"),
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"execute.policy": "", "approve.teams": []string{team}, "execute.roles": []string{"Admin", "Member"},
					}),
				},
				{
					// An explicit empty users list is written (approve side).
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin", "Member"}, "owned_by_team": false},
						map[string]any{"roles": []string{"Admin"}, "users": []string{}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						testAccActionPermissionsKnown(knownvalue.SetSizeExact(0), "approve", "users"),
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"approve.users": []string{}, "approve.teams": []string{team},
					}),
				},
				{
					// An explicit empty list clears a list that Port holds (approve.teams).
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin", "Member"}, "owned_by_team": false},
						map[string]any{"roles": []string{"Admin"}, "users": []string{}, "teams": []string{}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						testAccActionPermissionsKnown(knownvalue.SetSizeExact(0), "approve", "teams"),
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"approve.teams": []string{}, "approve.users": []string{},
					}),
				},
			},
		})
	})
	if !passed {
		testAccActionPermissionsLogFailure(t, action, team, stepErr, diagnostics)
	}
}

// TestAccPortActionPermissions_approveTeams isolates the write of approve.teams: first by a PATCH that carries the
// approve side only, then by one that carries both sides (the shape that failed in the acceptance run of jira-TF-46-19,
// where Port's read-back of approve.teams was not captured). Each failure is followed by the error of the step, which
// names the value Port returned, and by Port's permissions.
func TestAccPortActionPermissions_approveTeams(t *testing.T) {
	portacctest.PreCheck(t)
	t.Parallel()
	var (
		stepErr     error
		team        string
		action      string
		diagnostics []string
	)
	passed := t.Run("steps", func(t *testing.T) {
		team = testAccActionPermissionsTeamName()
		testAccActionPermissionsCreateTeam(t, team)
		fixture := testAccActionPermissionsCreateApprovalFixture(t)
		action = fixture.Action
		t.Cleanup(func() {
			if t.Failed() {
				diagnostics = testAccActionPermissionsDiagnostics(action, team)
			}
		})

		resource.Test(t, resource.TestCase{
			ErrorCheck:               func(err error) error { stepErr = err; return err },
			PreCheck:                 func() { portacctest.PreCheck(t) },
			TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
			ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
			CheckDestroy:             testAccCheckActionPermissionsDestroy,
			Steps: []resource.TestStep{
				{
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin"}}, map[string]any{"roles": []string{"Admin"}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"execute.roles": []string{"Admin"}, "approve.roles": []string{"Admin"},
					}),
				},
				{
					// The approve side alone.
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin"}},
						map[string]any{"roles": []string{"Admin"}, "teams": []string{team}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						testAccActionPermissionsKnown(testAccActionPermissionsStrings(team), "approve", "teams"),
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"approve.teams": []string{team}, "approve.roles": []string{"Admin"}, "execute.roles": []string{"Admin"},
					}),
				},
				{
					// Both sides in one PATCH: the execute roles change and the approve roles change.
					Config: testAccActionPermissionsConfig(fixture.Action,
						map[string]any{"roles": []string{"Admin", "Member"}},
						map[string]any{"roles": []string{"Admin", "Member"}, "teams": []string{team}}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
						"execute.roles": []string{"Admin", "Member"}, "approve.roles": []string{"Admin", "Member"}, "approve.teams": []string{team},
					}),
				},
			},
		})
	})
	if !passed {
		testAccActionPermissionsLogFailure(t, action, team, stepErr, diagnostics)
	}
}

// TestAccPortActionPermissions_disappears proves that a deleted action removes the resource from state with a
// warning and that the resource is created again once the action exists.
func TestAccPortActionPermissions_disappears(t *testing.T) {
	portacctest.PreCheck(t)
	fixture := testAccActionPermissionsCreateFixture(t)
	config := testAccActionPermissionsConfig(fixture.Action, map[string]any{"roles": []string{"Admin"}}, nil)
	// A refresh step, not a plan-only step: it saves the refreshed state, in which the resource is gone (Read answers
	// 404 with a warning). A plan-only step leaves the resource in state, and once the action exists again the next
	// plan is an update of the permissions Port gave the new action, not a create. Its plan assertion is the
	// RefreshPlanChecks below.
	refreshWithoutAction := resource.TestStep{
		PreConfig:    func() { testAccActionPermissionsDeleteAction(t, fixture.Action) },
		RefreshState: true,
		RefreshPlanChecks: resource.RefreshPlanChecks{
			PostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
		},
		ExpectNonEmptyPlan: true,
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckActionPermissionsDestroy,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			refreshWithoutAction,
			{
				PreConfig: func() { testAccActionPermissionsCreateAction(t, fixture) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccPortActionPermissions_foreignKeysPreserved proves G2: a key that another writer set and the
// configuration does not own is neither wiped by a write nor stored in state.
func TestAccPortActionPermissions_foreignKeysPreserved(t *testing.T) {
	portacctest.PreCheck(t)
	team := testAccActionPermissionsTeamName()
	testAccActionPermissionsCreateTeam(t, team)
	fixture := testAccActionPermissionsCreateFixture(t)
	// A policy that another writer sets: a key the configuration does not own, and the one Port is most likely to
	// clear when a write names its side without it.
	foreignPolicy := `{"queries":{"search":{"combinator":"and","rules":[{"property":"$blueprint","operator":"=","value":"` + fixture.Blueprint + `"}]}},"conditions":["true"]}`

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: testAccCheckActionPermissionsDestroyKeeps(fixture.Action, map[string]any{
			"execute.roles": []string{"Admin", "Member"}, "execute.teams": []string{team},
		}),
		Steps: []resource.TestStep{
			{
				Config: testAccActionPermissionsConfig(fixture.Action, map[string]any{"roles": []string{"Admin"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{"execute.roles": []string{"Admin"}}),
			},
			{
				// Another writer sets execute.teams. The configuration does not own it: the plan is empty, and if
				// that write had wiped execute.roles, the check below would fail (the G2 signal).
				PreConfig: func() {
					testAccActionPermissionsPatch(t, fixture.Action, portclient.ActionPermissionsPatch{
						Execute: &portclient.ActionPermissionsSidePatch{
							Teams:  portclient.ActionPermissionsList([]string{team}),
							Policy: portclient.ActionPermissionsPolicy([]byte(foreignPolicy)),
						},
					})
				},
				Config: testAccActionPermissionsConfig(fixture.Action, map[string]any{"roles": []string{"Admin"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccActionPermissionsKnown(knownvalue.Null(), "execute", "teams"),
				},
				Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
					"execute.roles": []string{"Admin"}, "execute.teams": []string{team}, "execute.policy": foreignPolicy,
				}),
			},
			{
				Config: testAccActionPermissionsConfig(fixture.Action, map[string]any{"roles": []string{"Admin", "Member"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				// The write names the execute side without the foreign teams and policy: both must survive it.
				Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
					"execute.roles": []string{"Admin", "Member"}, "execute.teams": []string{team}, "execute.policy": foreignPolicy,
				}),
			},
		},
	})
}

// TestAccPortActionPermissions_conflict proves that Create over permissions that other writers already changed
// succeeds, writes only the configured keys and leaves every other key as it is (no conflict check, no force). The
// foreign execute.policy is the key Port clears when a write names its side without it: the Create
// must send it back with the configured keys.
func TestAccPortActionPermissions_conflict(t *testing.T) {
	portacctest.PreCheck(t)
	team := testAccActionPermissionsTeamName()
	testAccActionPermissionsCreateTeam(t, team)
	fixture := testAccActionPermissionsCreateFixture(t)
	foreignPolicy := `{"queries":{"search":{"combinator":"and","rules":[{"property":"$blueprint","operator":"=","value":"` + fixture.Blueprint + `"}]}},"conditions":["true"]}`
	testAccActionPermissionsPatch(t, fixture.Action, portclient.ActionPermissionsPatch{
		Execute: &portclient.ActionPermissionsSidePatch{
			Teams:  portclient.ActionPermissionsList([]string{team}),
			Policy: portclient.ActionPermissionsPolicy([]byte(foreignPolicy)),
		},
		Approve: &portclient.ActionPermissionsSidePatch{Roles: portclient.ActionPermissionsList([]string{"Member"})},
	})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckActionPermissionsDestroy,
		Steps: []resource.TestStep{{
			Config: testAccActionPermissionsConfig(fixture.Action, map[string]any{"roles": []string{"Admin"}}, nil),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				testAccActionPermissionsKnown(knownvalue.Null(), "execute", "teams"),
				statecheck.ExpectKnownValue(testAccActionPermissionsAddress, tfjsonpath.New("approve"), knownvalue.Null()),
			},
			Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{
				"execute.roles": []string{"Admin"}, "execute.teams": []string{team}, "execute.policy": foreignPolicy,
				"approve.roles": []string{"Member"},
			}),
		}},
	})
}

// TestAccPortActionPermissions_destroy proves that destroy sends no write: the values as last applied stay in
// Port and the action is untouched (the warning is covered by the NotFound probe).
func TestAccPortActionPermissions_destroy(t *testing.T) {
	portacctest.PreCheck(t)
	fixture := testAccActionPermissionsCreateFixture(t)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: testAccCheckActionPermissionsDestroyKeeps(fixture.Action, map[string]any{
			"execute.roles": []string{"Member"},
		}),
		Steps: []resource.TestStep{{
			Config: testAccActionPermissionsConfig(fixture.Action, map[string]any{"roles": []string{"Member"}}, nil),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: testAccActionPermissionsCheckValues(fixture.Action, map[string]any{"execute.roles": []string{"Member"}}),
		}},
	})
}

// TestAccPortActionPermissions_validation checks that every rule of the plan-time validation fails at plan.
// No step needs an API call.
func TestAccPortActionPermissions_validation(t *testing.T) {
	portacctest.PreCheck(t)
	const action = "tf-acc-action-permissions-validation"
	policy := func(body string) testAccActionPermissionsRaw {
		return testAccActionPermissionsRaw("<<-EOT\n" + body + "\nEOT")
	}
	cases := []struct {
		name    string
		config  string
		pattern string
	}{
		{"identifier", testAccActionPermissionsConfig("not valid/id", nil, nil), "Invalid action identifier"},
		{"empty element", testAccActionPermissionsConfig(action, map[string]any{"roles": []string{"Admin", ""}}, nil), "string length must be at least 1"},
		{"empty execute", testAccActionPermissionsConfig(action, map[string]any{}, nil), "Empty permissions object"},
		{"empty approve", testAccActionPermissionsConfig(action, nil, map[string]any{}), "Empty permissions object"},
		{"invalid JSON", testAccActionPermissionsConfig(action, map[string]any{"policy": "{"}, nil), "Invalid JSON String Value"},
		{"policy not an object", testAccActionPermissionsConfig(action, map[string]any{"policy": policy("[]")}, nil), "Invalid permissions policy"},
		{"policy without queries", testAccActionPermissionsConfig(action, map[string]any{"policy": policy(`{"conditions":["true"]}`)}, nil), "Invalid permissions policy"},
		{"policy without conditions", testAccActionPermissionsConfig(action, nil, map[string]any{"policy": policy(`{"queries":{"q":{"combinator":"and","rules":[]}}}`)}), "Invalid permissions policy"},
		{"policy with empty conditions", testAccActionPermissionsConfig(action, map[string]any{"policy": policy(`{"conditions":[],"queries":{"q":{"combinator":"and","rules":[]}}}`)}, nil), "Invalid permissions policy"},
		{"policy with a bad combinator", testAccActionPermissionsConfig(action, map[string]any{"policy": policy(`{"conditions":["true"],"queries":{"q":{"combinator":"xor","rules":[]}}}`)}, nil), "Invalid permissions policy"},
		{"policy with an unknown operator", testAccActionPermissionsConfig(action, map[string]any{"policy": policy(`{"conditions":["true"],"queries":{"q":{"combinator":"and","rules":[{"operator":"like","property":"a","value":"b"}]}}}`)}, nil), "Invalid permissions policy"},
	}
	steps := make([]resource.TestStep, len(cases))
	for i, tc := range cases {
		steps[i] = resource.TestStep{Config: tc.config, PlanOnly: true, ExpectError: regexp.MustCompile(tc.pattern)}
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckActionPermissionsDestroy,
		Steps:                    steps,
	})
}

func TestAccPortActionPermissionsDataSource_basic(t *testing.T) {
	portacctest.PreCheck(t)
	fixture := testAccActionPermissionsCreateFixture(t)
	execute := map[string]any{"roles": []string{"Admin"}}
	approve := map[string]any{"roles": []string{"Member"}}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckActionPermissionsDestroy,
		Steps: []resource.TestStep{
			{
				// A missing action is an error, not an empty object.
				Config: `
provider "port" {}

data "port_action_permissions" "test" {
  action_identifier = "` + acctest.RandomWithPrefix(testAccActionPermissionsPrefix) + `-missing"
}
`,
				ExpectError: regexp.MustCompile("Action not found"),
			},
			{
				Config: testAccActionPermissionsDataSourceConfig(fixture.Action, execute, approve),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionPermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccActionPermissionsDataSource, tfjsonpath.New("action_identifier"), knownvalue.StringExact(fixture.Action)),
					statecheck.ExpectKnownValue(testAccActionPermissionsDataSource, tfjsonpath.New("execute").AtMapKey("roles"), testAccActionPermissionsStrings("Admin")),
					statecheck.ExpectKnownValue(testAccActionPermissionsDataSource, tfjsonpath.New("approve").AtMapKey("roles"), testAccActionPermissionsStrings("Member")),
				},
			},
		},
	})
}
