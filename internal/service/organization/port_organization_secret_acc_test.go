// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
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
	organizationSecretAccResource   = "port_organization_secret.test"
	organizationSecretAccDataSource = "data.port_organization_secret.test"
)

// organizationSecretAccIgnore lists what Port never returns, so an imported secret cannot carry it.
var organizationSecretAccIgnore = []string{"secret_value_wo", "secret_value_wo_version"} // write-only value and its counter are never returned by Port

func organizationSecretAccIdentity(name string) statecheck.StateCheck {
	return statecheck.ExpectIdentity(organizationSecretAccResource, map[string]knownvalue.Check{
		"secret_name": knownvalue.StringExact(name),
	})
}

// organizationSecretAccError matches a phrase even when Terraform wraps the error text across lines.
func organizationSecretAccError(phrase string) *regexp.Regexp {
	words := strings.Fields(phrase)
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	return regexp.MustCompile(strings.Join(words, "[\\s│]+"))
}

// organizationSecretAccStableValue remembers the first value it sees for an attribute of the secret and fails when a
// later check, in any step or in the post-apply refresh, sees a different one. statecheck.CompareValue cannot be used:
// it expects exactly one check per registered value, but plugin-testing runs state checks again after the refresh.
type organizationSecretAccStableValue struct {
	path  tfjsonpath.Path
	first any
	seen  bool
}

func (c *organizationSecretAccStableValue) CheckState(_ context.Context, req statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	if req.State == nil || req.State.Values == nil || req.State.Values.RootModule == nil {
		resp.Error = fmt.Errorf("state does not contain a root module")
		return
	}
	for _, r := range req.State.Values.RootModule.Resources {
		if r.Address != organizationSecretAccResource {
			continue
		}
		got, err := tfjsonpath.Traverse(r.AttributeValues, c.path)
		if err != nil {
			resp.Error = err
			return
		}
		if !c.seen {
			c.first, c.seen = got, true
			return
		}
		if !reflect.DeepEqual(c.first, got) {
			resp.Error = fmt.Errorf("%s.%s changed from %v to %v", organizationSecretAccResource, c.path, c.first, got)
		}
		return
	}
	resp.Error = fmt.Errorf("%s not found in state", organizationSecretAccResource)
}

func testAccCheckPortOrganizationSecretDestroy(s *terraform.State) error {
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_organization_secret" {
			continue
		}
		name := rs.Primary.Attributes["secret_name"]
		_, err := c.GetOrganizationSecret(context.Background(), name)
		if err == nil {
			return fmt.Errorf("port_organization_secret %q still exists in Port", name)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking port_organization_secret %q: %w", name, err)
		}
	}
	return nil
}

func testAccDeletePortOrganizationSecret(t *testing.T, name string) {
	t.Helper()
	if err := portacctest.NewPortClient().DeleteOrganizationSecret(context.Background(), name); err != nil {
		t.Fatalf("deleting organization secret %q out of band: %v", name, err)
	}
}

// testAccPortOrganizationSecretConfig renders the resource. An empty value, description or zero version is omitted.
func testAccPortOrganizationSecretConfig(name, value, description string, version int64) string {
	var attrs strings.Builder
	if value != "" {
		fmt.Fprintf(&attrs, "  secret_value_wo         = %q\n", value)
	}
	if version != 0 {
		fmt.Fprintf(&attrs, "  secret_value_wo_version = %d\n", version)
	}
	if description != "" {
		fmt.Fprintf(&attrs, "  description             = %q\n", description)
	}
	return fmt.Sprintf(`
provider "port" {}

resource "port_organization_secret" "test" {
  secret_name = %q
%s}
`, name, attrs.String())
}

func testAccPortOrganizationSecretDataSourceConfig() string {
	return `
data "port_organization_secret" "test" {
  secret_name = port_organization_secret.test.secret_name
}
`
}

func TestAccPortOrganizationSecret_basic(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret")
	config := testAccPortOrganizationSecretConfig(name, "example-value", "", 0)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortOrganizationSecretDestroy,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("secret_name"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("description"), knownvalue.Null()),
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("created_at"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("updated_at"), knownvalue.NotNull()),
					organizationSecretAccIdentity(name),
				},
				Check: resource.TestCheckNoResourceAttr(organizationSecretAccResource, "secret_value_wo"),
			},
			{
				ResourceName:                         organizationSecretAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        name,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "secret_name",
				ImportStateVerifyIgnore:              organizationSecretAccIgnore,
			},
			{
				ResourceName:    organizationSecretAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   name,
				Config:          config,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    organizationSecretAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				Config:          config,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortOrganizationSecret_update(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret")
	sameCreated := statecheck.StateCheck(&organizationSecretAccStableValue{path: tfjsonpath.New("created_at")})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortOrganizationSecretDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccPortOrganizationSecretConfig(name, "value-one", "example one", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("description"), knownvalue.StringExact("example one")),
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("secret_value_wo_version"), knownvalue.Int64Exact(1)),
					organizationSecretAccIdentity(name),
					sameCreated,
				},
				Check: resource.TestCheckNoResourceAttr(organizationSecretAccResource, "secret_value_wo"),
			},
			{
				Config: testAccPortOrganizationSecretConfig(name, "value-one", "example two", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("description"), knownvalue.StringExact("example two")),
					organizationSecretAccIdentity(name),
					sameCreated,
				},
				Check: resource.TestCheckNoResourceAttr(organizationSecretAccResource, "secret_value_wo"),
			},
			{
				Config: testAccPortOrganizationSecretConfig(name, "value-one", "", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("description"), knownvalue.Null()),
					organizationSecretAccIdentity(name),
					sameCreated,
				},
				Check: resource.TestCheckNoResourceAttr(organizationSecretAccResource, "secret_value_wo"),
			},
			{
				Config: testAccPortOrganizationSecretConfig(name, "value-two", "", 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("secret_value_wo_version"), knownvalue.Int64Exact(2)),
					organizationSecretAccIdentity(name),
				},
				Check: resource.TestCheckNoResourceAttr(organizationSecretAccResource, "secret_value_wo"),
			},
			{
				// The value is removed from the configuration while the counter changes: nothing is sent for the value.
				Config: testAccPortOrganizationSecretConfig(name, "", "", 3),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(organizationSecretAccResource, tfjsonpath.New("secret_value_wo_version"), knownvalue.Int64Exact(3)),
					organizationSecretAccIdentity(name),
				},
				Check: resource.TestCheckNoResourceAttr(organizationSecretAccResource, "secret_value_wo"),
			},
		},
	})
}

func TestAccPortOrganizationSecret_replace(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret")
	renamed := acctest.RandomWithPrefix("tf-acc-org-secret")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortOrganizationSecretDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccPortOrganizationSecretConfig(name, "value-one", "", 0),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{organizationSecretAccIdentity(name)},
			},
			{
				Config: testAccPortOrganizationSecretConfig(renamed, "value-one", "", 0),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{organizationSecretAccIdentity(renamed)},
				Check: func(_ *terraform.State) error {
					_, err := portacctest.NewPortClient().GetOrganizationSecret(context.Background(), name)
					if err == nil {
						return fmt.Errorf("the replaced secret %q must be gone from Port", name)
					}
					if !errors.Is(err, portclient.ErrNotFound) {
						return fmt.Errorf("checking the replaced secret %q: %w", name, err)
					}
					return nil
				},
			},
		},
	})
}

func TestAccPortOrganizationSecret_disappears(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret")
	config := testAccPortOrganizationSecretConfig(name, "value-one", "", 0)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortOrganizationSecretDestroy,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() { testAccDeletePortOrganizationSecret(t, name) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A secret that already exists must never be adopted or overwritten: the apply fails and names the import command.
func TestAccPortOrganizationSecret_duplicate(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret")
	const fixtureDescription = "created outside terraform"
	checkFixtureUnchanged := func(_ *terraform.State) error {
		secret, err := portacctest.NewPortClient().GetOrganizationSecret(context.Background(), name)
		if err != nil {
			return fmt.Errorf("the pre-existing secret %q must still exist: %w", name, err)
		}
		if secret.Description == nil || *secret.Description != fixtureDescription {
			return fmt.Errorf("the pre-existing secret %q was overwritten", name)
		}
		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy: func(s *terraform.State) error {
			if err := checkFixtureUnchanged(s); err != nil {
				return err
			}
			return testAccCheckPortOrganizationSecretDestroy(s)
		},
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					c := portacctest.NewPortClient()
					description := fixtureDescription
					if err := c.CreateOrganizationSecret(context.Background(), portclient.OrganizationSecretCreateRequest{
						SecretName: name, SecretValue: "fixture-value", Description: &description,
					}); err != nil {
						t.Fatalf("creating fixture secret %q: %v", name, err)
					}
					t.Cleanup(func() { _ = portacctest.NewPortClient().DeleteOrganizationSecret(context.Background(), name) })
				},
				Config: testAccPortOrganizationSecretConfig(name, "terraform-value", "terraform description", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionCreate)},
				},
				ExpectError: organizationSecretAccError("terraform import port_organization_secret."),
			},
		},
	})
}

func TestAccPortOrganizationSecret_validation(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret")
	step := func(config string, want string) resource.TestStep {
		return resource.TestStep{Config: config, PlanOnly: true, ExpectError: organizationSecretAccError(want)}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			step(testAccPortOrganizationSecretConfig(strings.Repeat("a", 101), "v", "", 0), "string length must be between 1 and 100"),
			step(testAccPortOrganizationSecretConfig("", "v", "", 0), "string length must be between 1 and 100"),
			step(testAccPortOrganizationSecretConfig("bad name!", "v", "", 0), "must contain only letters, digits, - and _"),
			step(testAccPortOrganizationSecretConfig(name, "v", strings.Repeat("d", 201), 0), "string length must be between 1 and 200"),
			step(testAccPortOrganizationSecretConfig(name, "v", "", 0)+"\nresource \"port_organization_secret\" \"empty_description\" {\n  secret_name     = \"x\"\n  secret_value_wo = \"v\"\n  description     = \"\"\n}\n", "string length must be between 1 and 200"),
			step(testAccPortOrganizationSecretConfig(name, "", "", 0), "secret_value_wo is required when creating"),
		},
	})
}

func TestAccPortOrganizationSecretDataSource_basic(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortOrganizationSecretDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccPortOrganizationSecretConfig(name, "ds-value", "for the data source", 1) + testAccPortOrganizationSecretDataSourceConfig(),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(organizationSecretAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(organizationSecretAccDataSource, tfjsonpath.New("secret_name"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(organizationSecretAccDataSource, tfjsonpath.New("description"), knownvalue.StringExact("for the data source")),
					statecheck.CompareValuePairs(organizationSecretAccResource, tfjsonpath.New("created_at"), organizationSecretAccDataSource, tfjsonpath.New("created_at"), compare.ValuesSame()),
					statecheck.CompareValuePairs(organizationSecretAccResource, tfjsonpath.New("updated_at"), organizationSecretAccDataSource, tfjsonpath.New("updated_at"), compare.ValuesSame()),
				},
			},
		},
	})
}

func TestAccPortOrganizationSecretDataSource_notFound(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-org-secret-absent")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "port" {}

data "port_organization_secret" "test" {
  secret_name = %q
}
`, name),
				ExpectError: organizationSecretAccError(name),
			},
		},
	})
}
