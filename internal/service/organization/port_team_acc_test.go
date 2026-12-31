// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const testAccPortTeamResource = "port_team.test"

// testAccTeamUsers returns n active, non-SSO users of the acceptance organization, read-only, sorted by e-mail.
// Service accounts named tf-probe-sa-* are skipped: the port_service_account acceptance tests create and delete them in
// parallel, so one listed here can be gone by the time a team refers to it. A persistent service account such as
// tf-acc-fixture-member@serviceaccounts.getport.io can stand in for a second member.
// The tests never invite a user and never touch existing teams. Fewer users than needed fails the test: the
// organization must provide them, so a missing prerequisite is never reported as a pass.
func testAccTeamUsers(t *testing.T, n int) []string {
	t.Helper()
	portacctest.PreCheck(t)
	raw, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet,
		"/v1/users?fields=email&fields=status&fields=managedByScim", nil)
	if err != nil {
		t.Fatalf("reading users for the port_team acceptance tests: %v", err)
	}
	var body struct {
		Users []struct {
			Email         string `json:"email"`
			Status        string `json:"status"`
			ManagedByScim bool   `json:"managedByScim"`
		} `json:"users"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decoding users: %v", err)
	}
	var emails []string
	for _, u := range body.Users {
		if u.Email != "" && strings.EqualFold(u.Status, "Active") && !u.ManagedByScim &&
			!strings.HasPrefix(strings.ToLower(u.Email), "tf-probe-sa-") {
			emails = append(emails, u.Email)
		}
	}
	slices.Sort(emails)
	if len(emails) < n {
		t.Fatalf("the port_team acceptance tests need %d active, non-SCIM users in the organization, found %d (plan prerequisite P2)", n, len(emails))
	}
	return emails[:n]
}

func testAccTeamName() string { return acctest.RandomWithPrefix("tf-acc-team") }

func testAccTeamList(users []string) string {
	quoted := make([]string, 0, len(users))
	for _, u := range users {
		quoted = append(quoted, fmt.Sprintf("%q", u))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// testAccPortTeamConfig renders one port_team. description "" omits it; users nil omits it and a non-nil empty slice sets [].
func testAccPortTeamConfig(name, description string, users []string) string {
	attrs := ""
	if description != "" {
		attrs += fmt.Sprintf("\n  description = %q", description)
	}
	if users != nil {
		attrs += "\n  users       = " + testAccTeamList(users)
	}
	return fmt.Sprintf(`
provider "port" {}

resource "port_team" "test" {
  name = %q%s
}
`, name, attrs)
}

func testAccPortTeamListConfig(includeResource bool) string {
	// The provider block comes from the config of the previous (apply) step, which shares the working directory.
	return fmt.Sprintf(`
list "port_team" "test" {
  provider         = port
  include_resource = %t
}
`, includeResource)
}

// testAccCheckPortTeamDestroy expects every team of the state, and the extra names, to be gone from Port.
func testAccCheckPortTeamDestroy(extra ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		names := slices.Clone(extra)
		for _, rs := range s.RootModule().Resources {
			if rs.Type == "port_team" {
				names = append(names, rs.Primary.Attributes["name"])
			}
		}
		c := portacctest.NewPortClient()
		for _, name := range names {
			if name == "" {
				continue
			}
			_, err := c.GetTeam(context.Background(), name)
			if err == nil {
				return fmt.Errorf("port_team %q still exists in Port", name)
			}
			if !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("checking port_team %q: %w", name, err)
			}
		}
		return nil
	}
}

// testAccCheckPortTeamMembers reads the team out of band and compares its members and description.
func testAccCheckPortTeamMembers(name string, wantMembers []string, wantDescription string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		team, err := portacctest.NewPortClient().GetTeam(context.Background(), name)
		if err != nil {
			return fmt.Errorf("reading team %q: %w", name, err)
		}
		got := slices.Clone(team.Users)
		slices.Sort(got)
		want := slices.Clone(wantMembers)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return fmt.Errorf("team %q members in Port = %v, want %v", name, got, want)
		}
		if team.Description != wantDescription {
			return fmt.Errorf("team %q description in Port = %q, want %q", name, team.Description, wantDescription)
		}
		return nil
	}
}

func testAccCreateTeamOutOfBand(t *testing.T, body map[string]any) string {
	t.Helper()
	name, _ := body["name"].(string)
	c := portacctest.NewPortClient()
	if _, err := c.CreateTeam(context.Background(), body); err != nil {
		t.Fatalf("creating team %q out of band: %v", name, err)
	}
	t.Cleanup(func() { _ = c.DeleteTeam(context.Background(), name) })
	return name
}

func testAccDeleteTeamOutOfBand(t *testing.T, name string) {
	t.Helper()
	if err := portacctest.NewPortClient().DeleteTeam(context.Background(), name); err != nil && !errors.Is(err, portclient.ErrNotFound) {
		t.Fatalf("deleting team %q out of band: %v", name, err)
	}
}

func testAccTeamUsersCheck(users ...string) statecheck.StateCheck {
	checks := make([]knownvalue.Check, 0, len(users))
	for _, u := range users {
		checks = append(checks, knownvalue.StringExact(u))
	}
	return statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("users"), knownvalue.SetExact(checks))
}

func testAccTeamListIdentity(name string) map[string]knownvalue.Check {
	return map[string]knownvalue.Check{"name": knownvalue.StringExact(name)}
}

func TestAccPortTeam_basic(t *testing.T) {
	users := testAccTeamUsers(t, 1)
	name := testAccTeamName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortTeamConfig(name, "", nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("name"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("description"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("users"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("created_at"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("updated_at"), knownvalue.NotNull()),
					statecheck.ExpectIdentity(testAccPortTeamResource, testAccTeamListIdentity(name)),
				},
			},
			{
				Config: testAccPortTeamConfig(name, "Platform team", users),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("description"), knownvalue.StringExact("Platform team")),
					testAccTeamUsersCheck(users...),
				},
			},
			{
				ResourceName:                         testAccPortTeamResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        name,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
			},
			{
				ResourceName:    testAccPortTeamResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   name,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    testAccPortTeamResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortTeam_update(t *testing.T) {
	users := testAccTeamUsers(t, 2)
	name := testAccTeamName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortTeamConfig(name, "one", users[:1]),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckPortTeamMembers(name, users[:1], "one"),
			},
			{
				Config: testAccPortTeamConfig(name, "two", users),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("description"), knownvalue.StringExact("two")),
					testAccTeamUsersCheck(users...),
				},
				Check: testAccCheckPortTeamMembers(name, users, "two"),
			},
			{
				// The description is removed and every member cleared (G6: null and [] clear in Port).
				Config: testAccPortTeamConfig(name, "", []string{}),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("description"), knownvalue.Null()),
					testAccTeamUsersCheck(),
				},
				Check: testAccCheckPortTeamMembers(name, nil, ""),
			},
			{
				// users removed from configuration: Terraform stops managing members and sends no member change.
				Config: testAccPortTeamConfig(name, "", nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("users"), knownvalue.Null()),
				},
				Check: testAccCheckPortTeamMembers(name, nil, ""),
			},
		},
	})
}

func TestAccPortTeam_disappears(t *testing.T) {
	portacctest.PreCheck(t)
	name := testAccTeamName()
	config := testAccPortTeamConfig(name, "ACC disappears", nil)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() { testAccDeleteTeamOutOfBand(t, name) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A second out-of-band delete: the final destroy of a missing team must still succeed.
				PreConfig:          func() { testAccDeleteTeamOutOfBand(t, name) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccPortTeam_nameReplace(t *testing.T) {
	portacctest.PreCheck(t)
	first, second := testAccTeamName(), testAccTeamName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(first, second),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortTeamConfig(first, "ACC replace", nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testAccPortTeamConfig(second, "ACC replace", nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(_ *terraform.State) error {
					c := portacctest.NewPortClient()
					_, err := c.GetTeam(context.Background(), first)
					if err == nil {
						return fmt.Errorf("the old team %q still exists", first)
					}
					if !errors.Is(err, portclient.ErrNotFound) {
						return fmt.Errorf("reading the old team %q: %w", first, err)
					}
					if _, err := c.GetTeam(context.Background(), second); err != nil {
						return fmt.Errorf("the new team %q was not created: %w", second, err)
					}
					return nil
				},
			},
		},
	})
}

func TestAccPortTeam_usersReadParity(t *testing.T) {
	users := testAccTeamUsers(t, 1)
	name := testAccTeamName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortTeamConfig(name, "", users),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{testAccTeamUsersCheck(users...)},
				Check:             testAccCheckPortTeamMembers(name, users, ""),
			},
		},
	})
}

func TestAccPortTeam_foreignUsersPreserved(t *testing.T) {
	users := testAccTeamUsers(t, 1)
	name := testAccTeamName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortTeamConfig(name, "before", nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A member added outside Terraform stays, and never appears in state while users is unset.
				PreConfig: func() {
					if _, err := portacctest.NewPortClient().PatchTeam(context.Background(), name, map[string]any{"users": users}); err != nil {
						t.Fatalf("adding a member out of band: %v", err)
					}
				},
				Config: testAccPortTeamConfig(name, "after", nil),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortTeamResource, tfjsonpath.New("users"), knownvalue.Null()),
				},
				Check: testAccCheckPortTeamMembers(name, users, "after"),
			},
		},
	})
}

func TestAccPortTeam_existing(t *testing.T) {
	portacctest.PreCheck(t)
	name := testAccCreateTeamOutOfBand(t, map[string]any{"name": testAccTeamName(), "description": "pre-existing"})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config:      testAccPortTeamConfig(name, "from terraform", nil),
				ExpectError: regexp.MustCompile(`(?s)(already\s+exists|may\s+have\s+been\s+created).*import`),
			},
			{
				// The existing team was not touched.
				PreConfig: func() {
					team, err := portacctest.NewPortClient().GetTeam(context.Background(), name)
					if err != nil || team.Description != "pre-existing" {
						t.Fatalf("the existing team was changed: %+v, %v", team, err)
					}
				},
				Config:   "provider \"port\" {}\n",
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortTeam_validation(t *testing.T) {
	portacctest.PreCheck(t)

	cases := []struct {
		label  string
		config string
		want   string
	}{
		{"leading space", testAccPortTeamConfig(" lead", "", nil), `Invalid\s+Attribute\s+Value\s+Match`},
		{"trailing space", testAccPortTeamConfig("trail ", "", nil), `Invalid\s+Attribute\s+Value\s+Match`},
		{"slash", testAccPortTeamConfig("a/b", "", nil), `Invalid\s+Attribute\s+Value\s+Match`},
		{"one character", testAccPortTeamConfig("a", "", nil), `Invalid\s+Attribute\s+Value\s+Match`},
		{"empty description", fmt.Sprintf("provider \"port\" {}\n\nresource \"port_team\" \"test\" {\n  name        = %q\n  description = \"\"\n}\n", testAccTeamName()),
			`must\s+be\s+at\s+least\s+1`},
		{"empty e-mail", testAccPortTeamConfig(testAccTeamName(), "", []string{""}), `must\s+be\s+at\s+least\s+1`},
		{"data source name", "provider \"port\" {}\n\ndata \"port_team\" \"test\" {\n  name = \"a/b\"\n}\n", `Invalid\s+Attribute\s+Value\s+Match`},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{
			Config:      tc.config,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.want),
		})
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: steps,
	})
}

func TestAccPortTeam_importUnconfigured(t *testing.T) {
	users := testAccTeamUsers(t, 1)
	name := testAccCreateTeamOutOfBand(t, map[string]any{"name": testAccTeamName(), "description": "pre-existing", "users": users})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(name),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				// The configuration sets only the name and imports the team: the plan updates it (the description
				// is cleared) and never sends the members it does not manage.
				Config: testAccPortTeamConfig(name, "", nil) + fmt.Sprintf(`
import {
  to = port_team.test
  id = %q
}
`, name),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckPortTeamMembers(name, users, ""),
			},
		},
	})
}

func TestAccPortTeamDataSource_basic(t *testing.T) {
	users := testAccTeamUsers(t, 1)
	name := testAccTeamName()
	config := testAccPortTeamConfig(name, "ACC data source", users) + `
data "port_team" "test" {
  name = port_team.test.name
}
`

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortTeamResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.CompareValuePairs(testAccPortTeamResource, tfjsonpath.New("name"), "data.port_team.test", tfjsonpath.New("name"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccPortTeamResource, tfjsonpath.New("description"), "data.port_team.test", tfjsonpath.New("description"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccPortTeamResource, tfjsonpath.New("provider_name"), "data.port_team.test", tfjsonpath.New("provider_name"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccPortTeamResource, tfjsonpath.New("created_at"), "data.port_team.test", tfjsonpath.New("created_at"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccPortTeamResource, tfjsonpath.New("users"), "data.port_team.test", tfjsonpath.New("users"), compare.ValuesSame()),
				},
			},
			{
				Config:      testAccPortTeamDataSourceMissing(name),
				ExpectError: regexp.MustCompile(`not\s+found`),
			},
		},
	})
}

func testAccPortTeamDataSourceMissing(name string) string {
	return fmt.Sprintf(`
provider "port" {}

data "port_team" "missing" {
  name = %q
}
`, name+"-missing")
}

func TestAccPortTeam_List_basic(t *testing.T) {
	portacctest.PreCheck(t)
	first, second := testAccTeamName(), testAccTeamName()
	config := fmt.Sprintf(`
provider "port" {}

resource "port_team" "first" {
  name        = %q
  description = "Alpha"
}

resource "port_team" "second" {
  name        = %q
  description = "Beta"
}
`, first, second)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(first, second),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("port_team.first", plancheck.ResourceActionCreate)},
				},
			},
			{
				// The organization has other teams: assert membership, not length.
				Query:  true,
				Config: testAccPortTeamListConfig(false),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectIdentity("port_team.test", testAccTeamListIdentity(first)),
					querycheck.ExpectIdentity("port_team.test", testAccTeamListIdentity(second)),
					querycheck.ExpectResourceDisplayName("port_team.test",
						queryfilter.ByResourceIdentity(testAccTeamListIdentity(first)), knownvalue.StringExact(first)),
					querycheck.ExpectResourceDisplayName("port_team.test",
						queryfilter.ByResourceIdentity(testAccTeamListIdentity(second)), knownvalue.StringExact(second)),
				},
			},
		},
	})
}

func TestAccPortTeam_List_includeResource(t *testing.T) {
	portacctest.PreCheck(t)
	first, second := testAccTeamName(), testAccTeamName()
	config := fmt.Sprintf(`
provider "port" {}

resource "port_team" "first" {
  name        = %q
  description = "Alpha"
}

resource "port_team" "second" {
  name        = %q
  description = "Beta"
}
`, first, second)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortTeamDestroy(first, second),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("port_team.first", plancheck.ResourceActionCreate)},
				},
			},
			{
				Query:  true,
				Config: testAccPortTeamListConfig(true),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues("port_team.test",
						queryfilter.ByResourceIdentity(testAccTeamListIdentity(first)),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("name"), KnownValue: knownvalue.StringExact(first)},
							{Path: tfjsonpath.New("description"), KnownValue: knownvalue.StringExact("Alpha")},
							{Path: tfjsonpath.New("users"), KnownValue: knownvalue.Null()},
						}),
					querycheck.ExpectResourceKnownValues("port_team.test",
						queryfilter.ByResourceIdentity(testAccTeamListIdentity(second)),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("name"), KnownValue: knownvalue.StringExact(second)},
							{Path: tfjsonpath.New("description"), KnownValue: knownvalue.StringExact("Beta")},
							{Path: tfjsonpath.New("users"), KnownValue: knownvalue.Null()},
						}),
				},
			},
		},
	})
}
