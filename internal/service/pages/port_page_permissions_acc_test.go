// SPDX-License-Identifier: MPL-2.0

package pages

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
	testAccPagePermissionsAddress    = "port_page_permissions.test"
	testAccPagePermissionsDataSource = "data.port_page_permissions.test"
	testAccPagePermissionsPrefix     = "tf-acc-page-permissions"
)

// Fixtures (pages, a team, a user) are set up through the ticket's own client, never through another resource
// of the provider. Every page fixture is removed again with t.Cleanup.

func testAccPagePermissionsDashboardWidget() map[string]any {
	return map[string]any{
		"id": "dashboardWidget", "type": "dashboard-widget",
		"layout": []any{map[string]any{"height": 400, "columns": []any{map[string]any{"id": "welcome", "size": 12}}}},
		"widgets": []any{map[string]any{
			"id": "welcome", "type": "markdown", "title": "Fixture", "source": "custom", "markdown": "Acceptance fixture",
		}},
	}
}

// testAccPagePermissionsCreatePage creates a dashboard page and waits until Port returns it. It polls the page
// itself, never its permissions, so that the first permissions request still meets a fresh page.
func testAccPagePermissionsCreatePage(t *testing.T, identifier string) {
	t.Helper()
	client := portacctest.NewPortClient()
	ctx := context.Background()
	body := map[string]any{
		"identifier": identifier, "type": "dashboard", "title": "Page permissions fixture",
		"widgets": []any{testAccPagePermissionsDashboardWidget()},
	}
	// Port can answer the create with not found while other test packages change the organization at the same
	// time, so the create is retried for a short, bounded time before the test fails.
	var createErr error
	for attempt := 0; attempt < 10; attempt++ {
		if _, createErr = client.Do(ctx, http.MethodPost, "/v1/pages", body); createErr == nil || !errors.Is(createErr, portclient.ErrNotFound) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if createErr != nil {
		t.Fatalf("creating page fixture %q: %v", identifier, createErr)
	}
	t.Cleanup(func() { testAccPagePermissionsDeletePage(t, identifier) })
	path := "/v1/pages/" + url.PathEscape(identifier)
	for attempt := 0; attempt < 60; attempt++ {
		if _, err := client.Do(ctx, http.MethodGet, path, nil); err == nil {
			return
		} else if !errors.Is(err, portclient.ErrNotFound) {
			t.Fatalf("reading page fixture %q: %v", identifier, err)
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("page fixture %q was not readable after 60 s", identifier)
}

func testAccPagePermissionsDeletePage(t *testing.T, identifier string) {
	t.Helper()
	_, err := portacctest.NewPortClient().Do(context.Background(), http.MethodDelete, "/v1/pages/"+url.PathEscape(identifier), nil)
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		t.Errorf("deleting page fixture %q: %v", identifier, err)
	}
}

// testAccPagePermissionsTeamName returns a fresh team name that uses underscores, never hyphens. Port keeps every
// team as a _team entity whose identifier replaces "-" with "_" (observed: team "default-team" is entity
// "default_team"), and PATCH /v1/pages/{id}/permissions looks a listed team up by that identifier: a run with a
// hyphenated team name answered 404 "Team with identifier "tf-acc-page-permissions-N" was not found" for its whole
// 2 min retry although GET /v1/teams/{name} returned the team. With an underscored name, name and identifier are equal.
func testAccPagePermissionsTeamName() string {
	return strings.ReplaceAll(acctest.RandomWithPrefix(testAccPagePermissionsPrefix), "-", "_")
}

func testAccPagePermissionsCreateTeam(t *testing.T, name string) {
	t.Helper()
	client := portacctest.NewPortClient()
	if _, err := client.Do(context.Background(), http.MethodPost, "/v1/teams", map[string]any{"name": name}); err != nil {
		t.Fatalf("creating team fixture %q: %v", name, err)
	}
	t.Cleanup(func() {
		_, err := client.Do(context.Background(), http.MethodDelete, "/v1/teams/"+url.PathEscape(name), nil)
		if err != nil && !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("deleting team fixture %q: %v", name, err)
		}
	})
	// Readiness: the team must be readable by name before a permission list names it.
	ready := false
	for attempt := 0; attempt < 60 && !ready; attempt++ {
		_, err := client.Do(context.Background(), http.MethodGet, "/v1/teams/"+url.PathEscape(name), nil)
		switch {
		case err == nil:
			ready = true
		case errors.Is(err, portclient.ErrNotFound):
			time.Sleep(time.Second)
		default:
			t.Fatalf("reading team fixture %q: %v", name, err)
		}
	}
	if !ready {
		t.Fatalf("team fixture %q was not readable after 60 s", name)
	}
	// Port also keeps every team as a _team catalog entity whose identifier replaces "-" with "_"
	// (observed: team "tf-acc-x" is entity "tf_acc_x"). Waiting for it is best effort: it is logged, never fatal.
	entity := strings.ReplaceAll(name, "-", "_")
	for attempt := 0; attempt < 30; attempt++ {
		if _, err := client.Do(context.Background(), http.MethodGet, "/v1/blueprints/_team/entities/"+url.PathEscape(entity), nil); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
	t.Logf("team %q has no _team entity %q after 30 s; continuing", name, entity)
}

// testAccPagePermissionsUserEmail returns the email of an existing user. There is always one: no user is a failure.
func testAccPagePermissionsUserEmail(t *testing.T) string {
	t.Helper()
	raw, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, "/v1/users", nil)
	if err != nil {
		t.Fatalf("listing users: %v", err)
	}
	var users struct {
		Users []struct {
			Email  string `json:"email"`
			Status string `json:"status"`
			Type   string `json:"type"`
		} `json:"users"`
	}
	if err := json.Unmarshal(raw, &users); err != nil {
		t.Fatalf("decoding users: %v", err)
	}
	// Prefer an active person: invited users and service accounts are not principals a page is shared with.
	active := func(status string) bool { return strings.EqualFold(status, "ACTIVE") }
	for _, user := range users.Users {
		if user.Email != "" && active(user.Status) && !strings.EqualFold(user.Type, "SERVICE_ACCOUNT") &&
			!strings.HasSuffix(user.Email, "@serviceaccounts.getport.io") {
			return user.Email
		}
	}
	for _, user := range users.Users {
		if user.Email != "" && active(user.Status) {
			return user.Email
		}
	}
	for _, user := range users.Users {
		if user.Email != "" {
			return user.Email
		}
	}
	t.Fatal("the organization has no user with an email address")
	return ""
}

// testAccPagePermissionsPatch writes lists out of band, as another writer would.
func testAccPagePermissionsPatch(t *testing.T, page string, patch portclient.PagePermissionsPatch) {
	t.Helper()
	client := portacctest.NewPortClient()
	var err error
	for attempt := 0; attempt < 30; attempt++ {
		if _, err = client.PatchPagePermissions(context.Background(), page, patch); err == nil || !errors.Is(err, portclient.ErrNotFound) {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		t.Fatalf("writing permissions of page %q out of band: %v", page, err)
	}
}

// testAccPagePermissionsLogDefaults logs the lists of a fresh page. It is evidence for the documentation, not an
// assertion: Port is not required to answer a read before the first write, so it waits briefly and never fails.
func testAccPagePermissionsLogDefaults(t *testing.T, page string) {
	t.Helper()
	for attempt := 0; attempt < 15; attempt++ {
		lists, err := testAccPagePermissionsLists(page)
		if err == nil {
			t.Logf("default permissions of a new dashboard page %q: %v", page, lists)
			return
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			t.Logf("default permissions of page %q could not be read: %v", page, err)
			return
		}
		time.Sleep(time.Second)
	}
	t.Logf("default permissions of page %q: Port answered 404 for 15 s before the first write", page)
}

func testAccPagePermissionsSorted(entries []string) []string {
	out := append([]string{}, entries...)
	sort.Strings(out)
	return out
}

// testAccPagePermissionsLists returns the six lists of a page as scope.list -> sorted entries; a missing list is empty.
func testAccPagePermissionsLists(page string) (map[string][]string, error) {
	permissions, err := portacctest.NewPortClient().GetPagePermissions(context.Background(), page)
	if err != nil {
		return nil, err
	}
	values := flattenPagePermissions(permissions)
	out := map[string][]string{}
	for _, scope := range pagePermissionsScopeNames {
		for _, list := range pagePermissionsListNames {
			out[scope+"."+list] = testAccPagePermissionsSorted(values.scope(scope).list(list))
		}
	}
	return out, nil
}

// testAccPagePermissionsDiff returns "" when the named lists of the page in Port equal want, else the first difference.
func testAccPagePermissionsDiff(page string, want map[string][]string) (string, error) {
	got, err := testAccPagePermissionsLists(page)
	if err != nil {
		return "", err
	}
	keys := make([]string, 0, len(want))
	for key := range want {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.Join(got[key], "|") != strings.Join(testAccPagePermissionsSorted(want[key]), "|") {
			return fmt.Sprintf("page %q %s is %v in Port, want %v", page, key, got[key], want[key]), nil
		}
	}
	return "", nil
}

// testAccPagePermissionsCheckLists asserts the named lists of the page in Port. Port may answer a read slightly
// behind the write it follows (permissions are created asynchronously, port-api section 10), so a difference is
// re-read for up to 30 s; the lists must equal the expectation by then.
func testAccPagePermissionsCheckLists(page string, want map[string][]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var diff string
		for attempt := 0; attempt < 30; attempt++ {
			var err error
			diff, err = testAccPagePermissionsDiff(page, want)
			if err != nil && !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("reading permissions of page %q: %w", page, err)
			}
			if err == nil && diff == "" {
				return nil
			}
			if err != nil {
				diff = fmt.Sprintf("permissions of page %q: %v", page, err)
			}
			time.Sleep(time.Second)
		}
		return errors.New(diff)
	}
}

// testAccCheckPagePermissionsDestroy is the finder of the ticket: destroy removes state only, so the permissions
// and the page must still be readable afterwards.
func testAccCheckPagePermissionsDestroy(s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_page_permissions" {
			continue
		}
		page := rs.Primary.Attributes["page_identifier"]
		if page == "" {
			return errors.New("page_identifier missing from state")
		}
		if _, err := portacctest.NewPortClient().GetPagePermissions(context.Background(), page); err != nil {
			return fmt.Errorf("the permissions of page %q must remain readable after destroy: %w", page, err)
		}
	}
	return nil
}

// testAccCheckPagePermissionsDestroyKeeps is the finder plus the lists that must still be in Port.
func testAccCheckPagePermissionsDestroyKeeps(page string, want map[string][]string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if err := testAccCheckPagePermissionsDestroy(s); err != nil {
			return err
		}
		return testAccPagePermissionsCheckLists(page, want)(s)
	}
}

func testAccPagePermissionsHCLList(entries []string) string {
	quoted := make([]string, len(entries))
	for i, entry := range entries {
		quoted[i] = fmt.Sprintf("%q", entry)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func testAccPagePermissionsScopeHCL(name string, lists map[string][]string) string {
	if lists == nil {
		return ""
	}
	var lines []string
	for _, list := range pagePermissionsListNames {
		if entries, ok := lists[list]; ok {
			lines = append(lines, fmt.Sprintf("    %s = %s", list, testAccPagePermissionsHCLList(entries)))
		}
	}
	return fmt.Sprintf("  %s = {\n%s\n  }\n", name, strings.Join(lines, "\n"))
}

// testAccPagePermissionsConfig is the configuration of one port_page_permissions resource named test.
func testAccPagePermissionsConfig(page string, read, update map[string][]string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_page_permissions" "test" {
  page_identifier = %q
%s%s}
`, page, testAccPagePermissionsScopeHCL("read", read), testAccPagePermissionsScopeHCL("update", update))
}

func testAccPagePermissionsDataSourceConfig(page string, read map[string][]string) string {
	return testAccPagePermissionsConfig(page, read, nil) + `
data "port_page_permissions" "test" {
  page_identifier = port_page_permissions.test.page_identifier
}
`
}

func testAccPagePermissionsStrings(entries ...string) knownvalue.Check {
	checks := make([]knownvalue.Check, len(entries))
	for i, entry := range entries {
		checks[i] = knownvalue.StringExact(entry)
	}
	return knownvalue.SetExact(checks)
}

func testAccPagePermissionsIdentity(page string) statecheck.StateCheck {
	return statecheck.ExpectIdentity(testAccPagePermissionsAddress, map[string]knownvalue.Check{
		"page_identifier": knownvalue.StringExact(page),
	})
}

func testAccPagePermissionsNull(attribute ...string) statecheck.StateCheck {
	path := tfjsonpath.New(attribute[0])
	for _, step := range attribute[1:] {
		path = path.AtMapKey(step)
	}
	return statecheck.ExpectKnownValue(testAccPagePermissionsAddress, path, knownvalue.Null())
}

func testAccPagePermissionsKnown(check knownvalue.Check, attribute ...string) statecheck.StateCheck {
	path := tfjsonpath.New(attribute[0])
	for _, step := range attribute[1:] {
		path = path.AtMapKey(step)
	}
	return statecheck.ExpectKnownValue(testAccPagePermissionsAddress, path, check)
}

// testAccPagePermissionsLogFailure logs what a failed test run knows: the error of the step, the fixtures and the
// permissions of the page as Port answers now. It only logs; it never changes the verdict.
func testAccPagePermissionsLogFailure(t *testing.T, page, team, user string, stepErr error) {
	t.Helper()
	logLines := func(label, text string) {
		for _, line := range strings.Split(text, "\n") {
			for len(line) > 240 {
				t.Logf("%s %s", label, line[:240])
				line = line[240:]
			}
			if strings.TrimSpace(line) != "" {
				t.Logf("%s %s", label, line)
			}
		}
	}
	t.Logf("diagnostics: page=%s team=%s user=%s", page, team, user)
	if stepErr != nil {
		logLines("step error:", stepErr.Error())
	} else {
		t.Logf("diagnostics: no step error was recorded (the failure came from a check outside the steps)")
	}
	client := portacctest.NewPortClient()
	for _, path := range []string{"/v1/pages/" + url.PathEscape(page) + "/permissions", "/v1/pages/" + url.PathEscape(page)} {
		raw, err := client.Do(context.Background(), http.MethodGet, path, nil)
		if err != nil {
			logLines("GET "+path+" failed:", err.Error())
			continue
		}
		if len(raw) > 600 {
			raw = raw[:600]
		}
		logLines("GET "+path+" ->", string(raw))
	}
}

func TestAccPortPagePermissions_basic(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	team := testAccPagePermissionsTeamName()
	testAccPagePermissionsCreatePage(t, page)
	testAccPagePermissionsCreateTeam(t, team)
	user := testAccPagePermissionsUserEmail(t)
	testAccPagePermissionsLogDefaults(t, page)

	view := map[string][]string{"roles": {"Admin", "Member"}}
	all := map[string][]string{"users": {user}, "roles": {"Admin"}, "teams": {team}}
	step2 := testAccPagePermissionsConfig(page, all, all)
	// The steps run as a subtest: the lines logged after a failed subtest (Terraform's error, the page's permissions
	// as Port holds them) follow the failure in the test output, where the build gate reads its details.
	t.Parallel()
	var stepErr error
	passed := t.Run("steps", func(t *testing.T) {
		resource.Test(t, resource.TestCase{
			ErrorCheck:               func(err error) error { stepErr = err; return err },
			PreCheck:                 func() { portacctest.PreCheck(t) },
			TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
			ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
			CheckDestroy:             testAccCheckPagePermissionsDestroy,
			Steps: []resource.TestStep{
				{
					Config: testAccPagePermissionsConfig(page, view, nil),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						testAccPagePermissionsIdentity(page),
						testAccPagePermissionsKnown(knownvalue.StringExact(page), "id"),
						testAccPagePermissionsKnown(testAccPagePermissionsStrings("Admin", "Member"), "read", "roles"),
						testAccPagePermissionsNull("update"),
					},
					Check: testAccPagePermissionsCheckLists(page, map[string][]string{"read.roles": {"Admin", "Member"}}),
				},
				{
					Config: step2,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionUpdate)},
						PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					},
					Check: testAccPagePermissionsCheckLists(page, map[string][]string{
						"read.users": {user}, "read.roles": {"Admin"}, "read.teams": {team},
						"update.users": {user}, "update.roles": {"Admin"}, "update.teams": {team},
					}),
				},
				{
					ResourceName: testAccPagePermissionsAddress, ImportState: true, ImportStateKind: resource.ImportCommandWithID,
					ImportStateId: page, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "page_identifier",
				},
				{
					ResourceName: testAccPagePermissionsAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
					ImportStateId: page,
					ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionNoop),
					}},
				},
				{
					ResourceName: testAccPagePermissionsAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
					ImportStateId: page,
					ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionNoop),
					}},
				},
			},
		})
	})
	if !passed {
		testAccPagePermissionsLogFailure(t, page, team, user, stepErr)
	}
}

func TestAccPortPagePermissions_update(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	team := testAccPagePermissionsTeamName()
	testAccPagePermissionsCreatePage(t, page)
	testAccPagePermissionsCreateTeam(t, team)
	user := testAccPagePermissionsUserEmail(t)

	before := map[string][]string{"roles": {"Admin"}, "users": {user}}
	after := map[string][]string{"roles": {"Admin", "Member"}, "users": {}, "teams": {team}}
	reordered := map[string][]string{"roles": {"Member", "Admin"}, "users": {}, "teams": {team}}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccPagePermissionsConfig(page, before, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccPagePermissionsCheckLists(page, map[string][]string{"read.roles": {"Admin"}, "read.users": {user}}),
			},
			{
				Config: testAccPagePermissionsConfig(page, after, map[string][]string{"teams": {team}}),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccPagePermissionsCheckLists(page, map[string][]string{
					"read.roles": {"Admin", "Member"}, "read.users": {}, "read.teams": {team}, "update.teams": {team},
				}),
			},
			{
				// Reordered entries are not a change.
				Config:   testAccPagePermissionsConfig(page, reordered, map[string][]string{"teams": {team}}),
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortPagePermissions_import(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	team := testAccPagePermissionsTeamName()
	testAccPagePermissionsCreatePage(t, page)
	testAccPagePermissionsCreateTeam(t, team)
	user := testAccPagePermissionsUserEmail(t)
	testAccPagePermissionsPatch(t, page, portclient.PagePermissionsPatch{
		Read: &portclient.PagePermissionsScopePatch{
			Users: portclient.PagePermissionsList([]string{user}),
			Roles: portclient.PagePermissionsList([]string{"Admin"}),
			Teams: portclient.PagePermissionsList([]string{team}),
		},
		Update: &portclient.PagePermissionsScopePatch{
			Users: portclient.PagePermissionsList([]string{user}),
			Roles: portclient.PagePermissionsList([]string{"Admin"}),
			Teams: portclient.PagePermissionsList([]string{team}),
		},
	})
	untouched := map[string][]string{
		"read.users": {user}, "read.roles": {"Admin"}, "read.teams": {team},
		"update.users": {user}, "update.roles": {"Admin"}, "update.teams": {team},
	}
	config := fmt.Sprintf(`
import {
  to = port_page_permissions.test
  identity = {
    page_identifier = %q
  }
}
`, page) + testAccPagePermissionsConfig(page, map[string][]string{"roles": {"Admin"}}, nil)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroyKeeps(page, untouched),
		Steps: []resource.TestStep{{
			Config: config,
			// The import reads all six lists; the configuration owns one, so the first plan drops the others from state.
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				testAccPagePermissionsIdentity(page),
				testAccPagePermissionsKnown(testAccPagePermissionsStrings("Admin"), "read", "roles"),
				testAccPagePermissionsNull("read", "users"),
				testAccPagePermissionsNull("read", "teams"),
				testAccPagePermissionsNull("update"),
			},
			Check: testAccPagePermissionsCheckLists(page, untouched),
		}},
	})
}

func TestAccPortPagePermissions_foreignKeysPreserved(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	team := testAccPagePermissionsTeamName()
	testAccPagePermissionsCreatePage(t, page)
	testAccPagePermissionsCreateTeam(t, team)
	// Lists another writer owns: this resource never configures them.
	testAccPagePermissionsPatch(t, page, portclient.PagePermissionsPatch{
		Read:   &portclient.PagePermissionsScopePatch{Teams: portclient.PagePermissionsList([]string{team})},
		Update: &portclient.PagePermissionsScopePatch{Roles: portclient.PagePermissionsList([]string{"Member"})},
	})
	foreign := map[string][]string{"read.teams": {team}, "update.roles": {"Member"}}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroyKeeps(page, map[string][]string{"read.teams": {team}, "update.roles": {"Member"}, "read.roles": {"Admin", "Member"}}),
		Steps: []resource.TestStep{
			{
				Config: testAccPagePermissionsConfig(page, map[string][]string{"roles": {"Admin"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccPagePermissionsNull("read", "teams"),
					testAccPagePermissionsNull("update"),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccPagePermissionsCheckLists(page, foreign),
					testAccPagePermissionsCheckLists(page, map[string][]string{"read.roles": {"Admin"}}),
				),
			},
			{
				Config: testAccPagePermissionsConfig(page, map[string][]string{"roles": {"Admin", "Member"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccPagePermissionsCheckLists(page, foreign),
					testAccPagePermissionsCheckLists(page, map[string][]string{"read.roles": {"Admin", "Member"}}),
				),
			},
		},
	})
}

func TestAccPortPagePermissions_emptyList(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	testAccPagePermissionsCreatePage(t, page)
	user := testAccPagePermissionsUserEmail(t)
	// Step 1 writes read.users and read.roles only, so the other four lists as step 1 left them are the ones that
	// step 2 must keep (this needs no read before the first write).
	var untouched map[string][]string
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccPagePermissionsConfig(page, map[string][]string{"users": {user}, "roles": {"Admin"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccPagePermissionsCheckLists(page, map[string][]string{"read.users": {user}, "read.roles": {"Admin"}}),
					func(*terraform.State) error {
						lists, err := testAccPagePermissionsLists(page)
						untouched = lists
						return err
					},
				),
			},
			{
				Config: testAccPagePermissionsConfig(page, map[string][]string{"users": {}, "roles": {"Admin"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccPagePermissionsKnown(knownvalue.SetSizeExact(0), "read", "users"),
				},
				// [] clears the list in Port and leaves the other lists as they were.
				Check: func(s *terraform.State) error {
					return testAccPagePermissionsCheckLists(page, map[string][]string{
						"read.users": {}, "read.roles": {"Admin"}, "read.teams": untouched["read.teams"],
						"update.users": untouched["update.users"], "update.roles": untouched["update.roles"], "update.teams": untouched["update.teams"],
					})(s)
				},
			},
		},
	})
}

func TestAccPortPagePermissions_destroy(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	testAccPagePermissionsCreatePage(t, page)
	user := testAccPagePermissionsUserEmail(t)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroyKeeps(page, map[string][]string{"read.roles": {"Admin"}, "read.users": {user}}),
		Steps: []resource.TestStep{
			{
				Config: testAccPagePermissionsConfig(page, map[string][]string{"roles": {"Admin"}, "users": {user}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A list removed from the configuration is not sent and not reset: Port keeps the user.
				Config: testAccPagePermissionsConfig(page, map[string][]string{"roles": {"Admin"}}, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccPagePermissionsNull("read", "users"),
				},
				Check: testAccPagePermissionsCheckLists(page, map[string][]string{"read.roles": {"Admin"}, "read.users": {user}}),
			},
		},
	})
}

func TestAccPortPagePermissions_disappears(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	testAccPagePermissionsCreatePage(t, page)
	config := testAccPagePermissionsConfig(page, map[string][]string{"roles": {"Admin"}}, nil)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroy,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// The page disappears: Read warns and removes the state, the new Create finds no page and names page_identifier.
				PreConfig: func() { testAccPagePermissionsDeletePage(t, page) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate),
					},
				},
				ExpectError: regexp.MustCompile("Page not found"),
			},
			{
				// The page is created again and the resource follows at once: no 404 may fail the Create.
				PreConfig: func() { testAccPagePermissionsCreatePage(t, page) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortPagePermissions_replace(t *testing.T) {
	portacctest.PreCheck(t)
	first := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	second := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	testAccPagePermissionsCreatePage(t, first)
	testAccPagePermissionsCreatePage(t, second)
	view := map[string][]string{"roles": {"Admin"}}
	var firstLists map[string][]string
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccPagePermissionsConfig(first, view, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error {
					var err error
					firstLists, err = testAccPagePermissionsLists(first)
					return err
				},
			},
			{
				Config: testAccPagePermissionsConfig(second, view, nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccPagePermissionsCheckLists(second, map[string][]string{"read.roles": {"Admin"}}),
					// The old page keeps the lists it had: the replacement writes nothing to it.
					func(s *terraform.State) error { return testAccPagePermissionsCheckLists(first, firstLists)(s) },
				),
			},
		},
	})
}

// testAccPagePermissionsWaitReady polls GET /v1/pages/{id}/permissions of every page until it answers 200. It only
// waits for the page's permissions to exist; it never probes a principal.
func testAccPagePermissionsWaitReady(t *testing.T, pages ...string) {
	t.Helper()
	for _, page := range pages {
		ready := false
		for attempt := 0; attempt < 30 && !ready; attempt++ {
			_, err := portacctest.NewPortClient().GetPagePermissions(context.Background(), page)
			switch {
			case err == nil:
				ready = true
			case errors.Is(err, portclient.ErrNotFound):
				time.Sleep(time.Second)
			default:
				t.Fatalf("reading the permissions of page %q: %v", page, err)
			}
		}
		if !ready {
			t.Fatalf("the permissions of page %q were not readable after 30 s", page)
		}
	}
}

// testAccPagePermissionsProbe sends one PATCH of the given lists to a probe page, without any 404 retry, logs
// Port's answer, and returns the diagnostic the provider must report for the same lists: "Invalid page
// permissions" for 400, 404 and 422, "Port stored different page permissions" for a 200 that stores something
// else, "" for a 200 that stores the lists as sent. Any other answer fails the test.
func testAccPagePermissionsProbe(t *testing.T, label, page string, scope *portclient.PagePermissionsScopePatch, sent []string, stored func(*portclient.PagePermissions) []string) string {
	t.Helper()
	patch := portclient.PagePermissionsPatch{}
	if label == "update" {
		patch.Update = scope
	} else {
		patch.Read = scope
	}
	response, err := portacctest.NewPortClient().PatchPagePermissions(context.Background(), page, patch)
	var apiErr *portclient.PagePermissionsAPIError
	switch {
	case errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusUnprocessableEntity):
		t.Logf("probe %v: Port answers HTTP %d, message %q, trace id %q", sent, apiErr.StatusCode, apiErr.Message, apiErr.TraceID)
		return "Invalid page permissions"
	case err != nil:
		t.Fatalf("probing Port with %v: %v", sent, err)
	}
	got := testAccPagePermissionsSorted(stored(response))
	t.Logf("probe %v: Port answers 200 and stores %v", sent, got)
	if strings.Join(got, "|") != strings.Join(testAccPagePermissionsSorted(sent), "|") {
		return "Port stored different page permissions"
	}
	return ""
}

func TestAccPortPagePermissions_unknownPrincipal(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	probe := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	testAccPagePermissionsCreatePage(t, page)
	testAccPagePermissionsCreatePage(t, probe)
	testAccPagePermissionsWaitReady(t, page, probe)

	// Port's answer to an unknown user decides what the provider must report; the probe records it and
	// is sent once, so a 404 is an answer, never a propagation race.
	unknown := "tf-acc-nonexistent-" + acctest.RandString(8) + "@example.invalid"
	expectError := testAccPagePermissionsProbe(t, "read", probe,
		&portclient.PagePermissionsScopePatch{Users: portclient.PagePermissionsList([]string{unknown})}, []string{unknown},
		func(p *portclient.PagePermissions) []string { return flattenPagePermissions(p).Read.Users })

	step := resource.TestStep{
		Config: testAccPagePermissionsConfig(page, map[string][]string{"users": {unknown}}, nil),
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
			PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
		},
	}
	if expectError != "" {
		step.ExpectError = regexp.MustCompile(expectError)
		step.ConfigPlanChecks = resource.ConfigPlanChecks{}
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroy,
		Steps:                    []resource.TestStep{step},
	})
}

// testAccPagePermissionsTeamIdentifier finds the identifier of the _team entity whose title is the team name.
func testAccPagePermissionsTeamIdentifier(t *testing.T, name string) string {
	t.Helper()
	query := map[string]any{"query": map[string]any{"combinator": "and", "rules": []any{map[string]any{"property": "$title", "operator": "=", "value": name}}}}
	for attempt := 0; attempt < 30; attempt++ {
		raw, err := portacctest.NewPortClient().Do(context.Background(), http.MethodPost, "/v1/blueprints/_team/entities/search", query)
		if err != nil {
			t.Fatalf("searching the _team entity of team %q: %v", name, err)
		}
		var found struct {
			Entities []struct {
				Identifier string `json:"identifier"`
			} `json:"entities"`
		}
		if err := json.Unmarshal(raw, &found); err != nil {
			t.Fatalf("decoding the _team search: %v", err)
		}
		if len(found.Entities) > 0 && found.Entities[0].Identifier != "" {
			return found.Entities[0].Identifier
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("team %q has no _team entity after 30 s", name)
	return ""
}

// TestAccPortPagePermissions_teamIdentifier is the live proof of G5.b: a hyphenated team name against its _team
// identifier. The identifier must be accepted; the answer to the name is recorded and the provider must report the
// matching diagnostic.
func TestAccPortPagePermissions_teamIdentifier(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	probe := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	name := acctest.RandomWithPrefix(testAccPagePermissionsPrefix + "-team")
	testAccPagePermissionsCreatePage(t, page)
	testAccPagePermissionsCreatePage(t, probe)
	testAccPagePermissionsCreateTeam(t, name)
	identifier := testAccPagePermissionsTeamIdentifier(t, name)
	t.Logf("team name %q has _team identifier %q", name, identifier)
	testAccPagePermissionsWaitReady(t, page, probe)

	teams := func(entries ...string) *portclient.PagePermissionsScopePatch {
		return &portclient.PagePermissionsScopePatch{Teams: portclient.PagePermissionsList(entries)}
	}
	stored := func(p *portclient.PagePermissions) []string { return flattenPagePermissions(p).Update.Teams }
	nameAnswer := testAccPagePermissionsProbe(t, "update", probe, teams(name), []string{name}, stored)
	if got := testAccPagePermissionsProbe(t, "update", probe, teams(identifier), []string{identifier}, stored); got != "" {
		t.Fatalf("Port must accept the team identifier %q and store it, the provider would report %q", identifier, got)
	}

	steps := []resource.TestStep{{
		Config: testAccPagePermissionsConfig(page, nil, map[string][]string{"teams": {identifier}}),
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)},
			PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
		},
		ConfigStateChecks: []statecheck.StateCheck{
			testAccPagePermissionsKnown(testAccPagePermissionsStrings(identifier), "update", "teams"),
		},
	}}
	if name == identifier {
		t.Logf("team name and identifier are equal: no name step")
	} else {
		step := resource.TestStep{
			Config: testAccPagePermissionsConfig(page, nil, map[string][]string{"teams": {name}}),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionUpdate)},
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
		CheckDestroy:             testAccCheckPagePermissionsDestroy,
		Steps:                    steps,
	})
}

func TestAccPortPagePermissions_validation(t *testing.T) {
	portacctest.PreCheck(t)
	invalid := func(page string, read map[string][]string, message string) resource.TestStep {
		return resource.TestStep{
			Config:      testAccPagePermissionsConfig(page, read, nil),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(message),
		}
	}
	nullItem := `
provider "port" {}

resource "port_page_permissions" "test" {
  page_identifier = "example-page"
  read = {
    roles = [null]
  }
}
`
	nullUpdateItem := `
provider "port" {}

resource "port_page_permissions" "test" {
  page_identifier = "example-page"
  update = {
    users = ["user@example.com", null]
  }
}
`
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			invalid("..", nil, "Invalid page identifier"),
			invalid("a b", nil, "Invalid page identifier"),
			invalid("$foo", nil, "Invalid page identifier"),
			{Config: nullItem, PlanOnly: true, ExpectError: regexp.MustCompile("Null Set Value")},
			{Config: nullUpdateItem, PlanOnly: true, ExpectError: regexp.MustCompile("Null Set Value")},
		},
	})
}

func TestAccPortPagePermissionsDataSource_basic(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix)
	testAccPagePermissionsCreatePage(t, page)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPagePermissionsDestroy,
		Steps: []resource.TestStep{{
			Config:           testAccPagePermissionsDataSourceConfig(page, map[string][]string{"roles": {"Admin", "Member"}}),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPagePermissionsAddress, plancheck.ResourceActionCreate)}},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(testAccPagePermissionsDataSource, tfjsonpath.New("page_identifier"), knownvalue.StringExact(page)),
				statecheck.ExpectKnownValue(testAccPagePermissionsDataSource, tfjsonpath.New("id"), knownvalue.StringExact(page)),
				statecheck.ExpectKnownValue(testAccPagePermissionsDataSource, tfjsonpath.New("read").AtMapKey("roles"), testAccPagePermissionsStrings("Admin", "Member")),
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet(testAccPagePermissionsDataSource, "read.users.#"),
				resource.TestCheckResourceAttrSet(testAccPagePermissionsDataSource, "read.roles.#"),
				resource.TestCheckResourceAttrSet(testAccPagePermissionsDataSource, "read.teams.#"),
				resource.TestCheckResourceAttrSet(testAccPagePermissionsDataSource, "update.users.#"),
				resource.TestCheckResourceAttrSet(testAccPagePermissionsDataSource, "update.roles.#"),
				resource.TestCheckResourceAttrSet(testAccPagePermissionsDataSource, "update.teams.#"),
			),
		}},
	})
}

func TestAccPortPagePermissionsDataSource_notFound(t *testing.T) {
	portacctest.PreCheck(t)
	page := acctest.RandomWithPrefix(testAccPagePermissionsPrefix) + "-missing"
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
provider "port" {}

data "port_page_permissions" "test" {
  page_identifier = %q
}
`, page),
			ExpectError: regexp.MustCompile("Page not found"),
		}},
	})
}
