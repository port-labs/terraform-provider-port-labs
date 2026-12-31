// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"regexp"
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

const testAccPortBlueprintResource = "port_blueprint.test"

func testAccBlueprintName(prefix string) string {
	return strings.ToLower(prefix + "-" + acctest.RandString(8))
}

// testAccBlueprintFixtureCreate creates a blueprint a test needs with the ticket's own client, never through
// another resource, and removes it again in t.Cleanup. CheckDestroy removes it too, because
// terraform-plugin-testing skips CheckDestroy when the state is empty.
func testAccBlueprintFixtureCreate(t *testing.T, identifier string, properties map[string]any) {
	t.Helper()
	c := portacctest.NewPortClient()
	body := map[string]any{
		"identifier": identifier,
		"title":      "Fixture " + identifier,
		"schema":     map[string]any{"properties": properties},
	}
	t.Cleanup(func() {
		if err := c.RemoveBlueprintFixture(context.Background(), identifier); err != nil {
			t.Errorf("%v", err)
		}
	})
	if err := c.PostBlueprintFixture(context.Background(), body); err != nil {
		t.Fatalf("creating fixture blueprint %q: %v", identifier, err)
	}
}

func testAccBlueprintFixtureEnvironment(t *testing.T, identifier string) {
	t.Helper()
	testAccBlueprintFixtureCreate(t, identifier, map[string]any{
		"region": map[string]any{"type": "string", "title": "Region"},
	})
}

func testAccBlueprintFixturePatch(t *testing.T, identifier string, body map[string]any) {
	t.Helper()
	if err := portacctest.NewPortClient().PatchBlueprintFixture(context.Background(), identifier, body); err != nil {
		t.Fatalf("changing blueprint %q the way another writer would: %v", identifier, err)
	}
}

// testAccCheckPortBlueprintGone proves every port_blueprint in state is gone, through the production finder.
func testAccCheckPortBlueprintGone() func(*terraform.State) error {
	return func(s *terraform.State) error {
		c := portacctest.NewPortClient()
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "port_blueprint" {
				continue
			}
			identifier := rs.Primary.Attributes["identifier"]
			_, err := c.GetBlueprintRecord(context.Background(), identifier)
			if err == nil {
				return fmt.Errorf("port_blueprint %q still exists", identifier)
			}
			if !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("checking port_blueprint %q: %w", identifier, err)
			}
		}
		return nil
	}
}

// testAccCheckPortBlueprintDestroy proves every port_blueprint is gone, then removes the fixtures of the test.
func testAccCheckPortBlueprintDestroy(fixtures ...string) func(*terraform.State) error {
	gone := testAccCheckPortBlueprintGone()
	return func(s *terraform.State) error {
		if err := gone(s); err != nil {
			return err
		}
		c := portacctest.NewPortClient()
		for _, identifier := range fixtures {
			if err := c.RemoveBlueprintFixture(context.Background(), identifier); err != nil {
				return err
			}
		}
		return nil
	}
}

// testAccCheckPortBlueprintPortHas reads the blueprint from Port and runs check on it.
func testAccCheckPortBlueprintPortHas(identifier string, check func(*portclient.BlueprintRecord) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		record, err := portacctest.NewPortClient().GetBlueprintRecord(context.Background(), identifier)
		if err != nil {
			return err
		}
		return check(record)
	}
}

func testAccPortBlueprintConfig(identifier, attributes string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint" "test" {
  identifier = %q
%s}
`, identifier, attributes)
}

func testAccPortBlueprintBasicConfig(identifier string) string {
	return testAccPortBlueprintConfig(identifier, `  title       = "Basic"
  description = "Basic blueprint"
  icon        = "Microservice"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
      version = {
        type  = "string"
        title = "Version"
      }
    }
    required = ["name"]
  })
`)
}

func testAccPortBlueprintDataSourceConfig(identifier string) string {
	return testAccPortBlueprintBasicConfig(identifier) + `
data "port_blueprint" "test" {
  identifier = port_blueprint.test.identifier
}
`
}

func testAccPortBlueprintListConfig(includeResource bool) string {
	return fmt.Sprintf(`
provider "port" {}

list "port_blueprint" "test" {
  provider         = port
  include_resource = %t
}
`, includeResource)
}

func testAccBlueprintTestCase(identifier string, fixtures []string, steps []resource.TestStep) resource.TestCase {
	return resource.TestCase{
		PreCheck:                 func() {},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintDestroy(append([]string{identifier}, fixtures...)...),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: steps,
	}
}

func testAccBlueprintIdentityCheck(identifier string) statecheck.StateCheck {
	return statecheck.ExpectIdentity(testAccPortBlueprintResource, map[string]knownvalue.Check{
		"identifier": knownvalue.StringExact(identifier),
	})
}

func testAccPortBlueprintImportSteps(identifier string) []resource.TestStep {
	return []resource.TestStep{
		{
			ResourceName:                         testAccPortBlueprintResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateId:                        identifier,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
			// Provider-only settings: Port never returns them, so Import cannot read them back.
			ImportStateVerifyIgnore: []string{"create_catalog_page", "allow_property_type_change", "force"},
		},
		{
			ResourceName:    testAccPortBlueprintResource,
			ImportState:     true,
			ImportStateKind: resource.ImportBlockWithID,
			ImportStateId:   identifier,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionNoop),
				},
			},
		},
		{
			ResourceName:    testAccPortBlueprintResource,
			ImportState:     true,
			ImportStateKind: resource.ImportBlockWithResourceIdentity,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionNoop),
				},
			},
		},
	}
}

func TestAccPortBlueprint_basic(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")

	steps := []resource.TestStep{
		{
			Config: testAccPortBlueprintBasicConfig(identifier),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionCreate),
				},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(testAccPortBlueprintResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(testAccPortBlueprintResource, tfjsonpath.New("title"), knownvalue.StringExact("Basic")),
				statecheck.ExpectKnownValue(testAccPortBlueprintResource, tfjsonpath.New("created_at"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(testAccPortBlueprintResource, tfjsonpath.New("updated_at"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(testAccPortBlueprintResource, tfjsonpath.New("relations"), knownvalue.Null()),
				statecheck.ExpectKnownValue(testAccPortBlueprintResource, tfjsonpath.New("ownership"), knownvalue.Null()),
				testAccBlueprintIdentityCheck(identifier),
			},
		},
	}
	steps = append(steps, testAccPortBlueprintImportSteps(identifier)...)

	resource.Test(t, testAccBlueprintTestCase(identifier, nil, steps))
}

func testAccPortBlueprintUpdateConfig(identifier, environment string, step int) string {
	switch step {
	case 1:
		return testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  title                    = "Before"
  description              = "Before description"
  icon                     = "Microservice"
  include_in_global_search = true
  schema = jsonencode({
    properties = {
      name = {
        type        = "string"
        title       = "Name"
        description = "Name of the service"
        icon        = "Github"
      }
      legacy = {
        type  = "string"
        title = "Legacy"
      }
    }
  })
  relations = jsonencode({
    environment = {
      target = %[1]q
      title  = "Environment"
    }
  })
  mirror_properties = jsonencode({
    region = {
      path  = "environment.region"
      title = "Region"
    }
  })
  calculation_properties = jsonencode({
    label = {
      calculation = ".identifier"
      type        = "string"
    }
  })
  ownership = jsonencode({
    type  = "Direct"
    title = "Before owners"
  })
  changelog_destination = jsonencode({
    type = "KAFKA"
  })
`, environment))
	case 2:
		return testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  title                    = "After"
  description              = "After description"
  icon                     = "Cloud"
  include_in_global_search = false
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Service name"
      }
      size = {
        type  = "number"
        title = "Size"
      }
    }
    required = ["name"]
  })
  relations = jsonencode({
    environment = {
      target = %[1]q
      title  = "Runs in"
    }
  })
  mirror_properties = jsonencode({
    region = {
      path  = "environment.region"
      title = "Deployment region"
    }
  })
  calculation_properties = jsonencode({
    label = {
      calculation = ".title"
      type        = "string"
    }
  })
  ownership = jsonencode({
    type  = "Direct"
    title = "After owners"
  })
  changelog_destination = jsonencode({
    type = "WEBHOOK"
    url  = "https://example.com/blueprint-changelog"
  })
`, environment))
	default:
		return testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  title = "Cleared"
  schema = jsonencode({
    properties = {
      name = {
        type = "string"
      }
      size = {
        type  = "number"
        title = "Size"
      }
    }
    required = ["name"]
  })
  relations = jsonencode({
    environment = {
      target = %[1]q
      title  = "Runs in"
    }
  })
  mirror_properties = jsonencode({
    region = {
      path  = "environment.region"
      title = "Deployment region"
    }
  })
  changelog_destination = jsonencode({
    type = "WEBHOOK"
    url  = "https://example.com/blueprint-changelog"
  })
`, environment))
	}
}

// TestAccPortBlueprint_update changes every updatable attribute, then clears the optional ones. It proves that a
// PATCH of changed keys updates in place, that a dropped nested field is removed and that description,
// icon and ownership can be cleared; changelog_destination cannot, and says so at plan.
func TestAccPortBlueprint_update(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	environment := testAccBlueprintName("tf-acc-blueprint-env")
	testAccBlueprintFixtureEnvironment(t, environment)

	step := func(n int, action plancheck.ResourceActionType, checks ...statecheck.StateCheck) resource.TestStep {
		return resource.TestStep{
			Config: testAccPortBlueprintUpdateConfig(identifier, environment, n),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, action)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: checks,
		}
	}
	known := func(attribute string, value knownvalue.Check) statecheck.StateCheck {
		return statecheck.ExpectKnownValue(testAccPortBlueprintResource, tfjsonpath.New(attribute), value)
	}

	first := step(1, plancheck.ResourceActionCreate, known("title", knownvalue.StringExact("Before")))
	second := step(2, plancheck.ResourceActionUpdate,
		known("title", knownvalue.StringExact("After")),
		known("description", knownvalue.StringExact("After description")),
		known("icon", knownvalue.StringExact("Cloud")),
		known("include_in_global_search", knownvalue.Bool(false)),
		testAccBlueprintIdentityCheck(identifier),
	)
	second.Check = testAccCheckPortBlueprintPortHas(identifier, func(record *portclient.BlueprintRecord) error {
		for _, want := range []string{`"size"`, `"Servicename"`, `"Runsin"`, `WEBHOOK`} {
			joined := string(record.Schema) + string(record.Relations) + string(record.ChangelogDestination)
			if !strings.Contains(strings.ReplaceAll(joined, " ", ""), want) {
				return fmt.Errorf("blueprint %s does not contain %s", identifier, want)
			}
		}
		if strings.Contains(string(record.Schema), "legacy") {
			return fmt.Errorf("the dropped property legacy is still in the schema: %s", record.Schema)
		}
		return nil
	})
	third := step(3, plancheck.ResourceActionUpdate,
		known("title", knownvalue.StringExact("Cleared")),
		known("description", knownvalue.Null()),
		known("icon", knownvalue.Null()),
		known("ownership", knownvalue.Null()),
		known("calculation_properties", knownvalue.Null()),
		known("include_in_global_search", knownvalue.Null()),
	)
	third.Check = testAccCheckPortBlueprintPortHas(identifier, func(record *portclient.BlueprintRecord) error {
		if record.Description != nil && *record.Description != "" {
			return fmt.Errorf("description = %q, want it cleared", *record.Description)
		}
		if strings.Contains(string(record.Schema), "Github") || strings.Contains(string(record.Schema), "Name of the service") {
			return fmt.Errorf("the nested fields dropped from property name are still set: %s", record.Schema)
		}
		return nil
	})

	changelogRemoved := resource.TestStep{
		Config: strings.Replace(testAccPortBlueprintUpdateConfig(identifier, environment, 3), `  changelog_destination = jsonencode({
    type = "WEBHOOK"
    url  = "https://example.com/blueprint-changelog"
  })
`, "", 1),
		PlanOnly:    true,
		ExpectError: regexp.MustCompile(`(?s)cannot\s+remove\s+a\s+changelog\s+destination`),
	}

	resource.Test(t, testAccBlueprintTestCase(identifier, []string{environment}, []resource.TestStep{first, second, third, changelogRemoved}))
}

func TestAccPortBlueprint_disappears(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	config := testAccPortBlueprintBasicConfig(identifier)

	resource.Test(t, testAccBlueprintTestCase(identifier, nil, []resource.TestStep{
		{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionCreate),
				},
			},
		},
		{
			Config: config,
			PreConfig: func() {
				if err := portacctest.NewPortClient().DeleteBlueprintRecord(context.Background(), identifier); err != nil {
					t.Fatalf("deleting blueprint out of band: %v", err)
				}
			},
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionCreate),
				},
			},
		},
	}))
}

func TestAccPortBlueprintDataSource_basic(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	const data = "data.port_blueprint.test"

	resource.Test(t, testAccBlueprintTestCase(identifier, nil, []resource.TestStep{
		{
			Config: testAccPortBlueprintDataSourceConfig(identifier),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionCreate),
				},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(data, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("title"), knownvalue.StringExact("Basic")),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("description"), knownvalue.StringExact("Basic blueprint")),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("created_at"), knownvalue.NotNull()),
				statecheck.CompareValuePairs(data, tfjsonpath.New("schema"), testAccPortBlueprintResource, tfjsonpath.New("schema"),
					compare.ValuesSame()),
			},
		},
	}))
}

// TestAccPortBlueprint_foreignKeysPreserved: a property, a required entry and a relation another writer adds survive
// an update and never enter state.
func TestAccPortBlueprint_foreignKeysPreserved(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	environment := testAccBlueprintName("tf-acc-blueprint-env")
	testAccBlueprintFixtureEnvironment(t, environment)

	config := func(title string, required string) string {
		return testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  title = %q
  schema = jsonencode({
    properties = {
      name = {
        type = "string"
      }
    }
    %s
  })
`, title, required))
	}
	notInState := func(attribute string, forbidden ...string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttrWith(testAccPortBlueprintResource, attribute, func(value string) error {
			for _, word := range forbidden {
				if strings.Contains(value, word) {
					return fmt.Errorf("%s = %s: a key set outside Terraform entered state", attribute, value)
				}
			}
			return nil
		})
	}

	resource.Test(t, testAccBlueprintTestCase(identifier, []string{environment}, []resource.TestStep{
		{
			Config: config("Mine", ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		{
			PreConfig: func() {
				testAccBlueprintFixturePatch(t, identifier, map[string]any{
					"schema": map[string]any{
						"properties": map[string]any{"foreign": map[string]any{"type": "string", "title": "Foreign"}},
						"required":   []string{"foreign"},
					},
					"relations": map[string]any{"foreign_rel": map[string]any{"target": environment, "required": false, "many": false}},
				})
			},
			Config: config("Renamed", `required = ["name"]`),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				notInState("schema", "foreign"),
				resource.TestCheckNoResourceAttr(testAccPortBlueprintResource, "relations"),
				testAccCheckPortBlueprintPortHas(identifier, func(record *portclient.BlueprintRecord) error {
					schema := string(record.Schema)
					for _, want := range []string{`"foreign"`, `"name"`} {
						if !strings.Contains(schema, want) {
							return fmt.Errorf("schema %s lost %s", schema, want)
						}
					}
					if !strings.Contains(string(record.Relations), "foreign_rel") {
						return fmt.Errorf("the relation another writer added was removed: %s", record.Relations)
					}
					if required := regexp.MustCompile(`"required":\s*\[[^\]]*"foreign"`); !required.MatchString(schema) {
						return fmt.Errorf("the required entry another writer added was lost: %s", schema)
					}
					return nil
				}),
			),
		},
		{
			Config:   config("Renamed", `required = ["name"]`),
			PlanOnly: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
	}))
}

// TestAccPortBlueprint_conflict: a configured relation that another writer already owns fails at apply, naming the
// relation and force; with force = true the key is adopted and the next plan is empty.
func TestAccPortBlueprint_conflict(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	environment := testAccBlueprintName("tf-acc-blueprint-env")
	testAccBlueprintFixtureEnvironment(t, environment)

	conflicting := testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  title = "Basic"
  schema = jsonencode({
    properties = {
      name = {
        type = "string"
      }
    }
    required = ["name"]
  })
  relations = jsonencode({
    shared = {
      target = %q
    }
  })
`, environment))
	forced := testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  force = true
  title = "Basic"
  schema = jsonencode({
    properties = {
      name = {
        type = "string"
      }
    }
    required = ["name"]
  })
  relations = jsonencode({
    shared = {
      target = %q
    }
  })
`, environment))

	resource.Test(t, testAccBlueprintTestCase(identifier, []string{environment}, []resource.TestStep{
		{
			Config: testAccPortBlueprintBasicConfig(identifier),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionCreate)},
			},
		},
		{
			PreConfig: func() {
				testAccBlueprintFixturePatch(t, identifier, map[string]any{
					"relations": map[string]any{"shared": map[string]any{"target": environment, "required": false, "many": false}},
				})
			},
			Config:      conflicting,
			ExpectError: regexp.MustCompile(`(?s)relation\s+"shared"\s+already\s+exists.*force\s+=\s+true`),
		},
		{
			Config: forced,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		{
			Config:   forced,
			PlanOnly: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
	}))
}

// TestAccPortBlueprint_createConflict: creating a blueprint that already exists fails with an import hint and leaves
// the existing blueprint unchanged.
func TestAccPortBlueprint_createConflict(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	testAccBlueprintFixtureCreate(t, identifier, map[string]any{"existing": map[string]any{"type": "string"}})

	resource.Test(t, testAccBlueprintTestCase(identifier, nil, []resource.TestStep{
		{
			Config:      testAccPortBlueprintBasicConfig(identifier),
			ExpectError: regexp.MustCompile(`terraform\s+import`),
		},
	}))

	record, err := portacctest.NewPortClient().GetBlueprintRecord(context.Background(), identifier)
	if err != nil {
		t.Fatalf("reading the existing blueprint: %v", err)
	}
	if record.Title == nil || !strings.HasPrefix(*record.Title, "Fixture") || !strings.Contains(string(record.Schema), "existing") {
		t.Fatalf("the existing blueprint was changed by the failed create: %+v", record)
	}
}

// TestAccPortBlueprint_propertyTypeChange: a property type change deletes data, so it fails at plan, and applies with
// allow_property_type_change = true.
func TestAccPortBlueprint_propertyTypeChange(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")

	config := func(propertyType, extra string) string {
		return testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  title = "Typed"
%s  schema = jsonencode({
    properties = {
      amount = {
        type  = %q
        title = "Amount"
      }
    }
  })
`, extra, propertyType))
	}

	resource.Test(t, testAccBlueprintTestCase(identifier, nil, []resource.TestStep{
		{
			Config: config("string", ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionCreate)},
			},
		},
		{
			Config:      config("number", ""),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`allow_property_type_change`),
		},
		{
			Config: config("number", "  allow_property_type_change = true\n"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: testAccCheckPortBlueprintPortHas(identifier, func(record *portclient.BlueprintRecord) error {
				if !strings.Contains(strings.ReplaceAll(string(record.Schema), " ", ""), `"type":"number"`) {
					return fmt.Errorf("schema %s did not change the property type", record.Schema)
				}
				return nil
			}),
		},
	}))
}

// TestAccPortBlueprint_importOwnership: after import nothing is owned. The first apply records the configured keys
// and drops the others from state without sending them; they stay in Port.
func TestAccPortBlueprint_importOwnership(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	testAccBlueprintFixtureCreate(t, identifier, map[string]any{
		"name":    map[string]any{"type": "string", "title": "Name"},
		"foreign": map[string]any{"type": "string", "title": "Foreign"},
	})
	config := testAccPortBlueprintConfig(identifier, fmt.Sprintf(`  title = "Fixture %s"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
    }
  })
`, identifier))

	adopt := config + fmt.Sprintf("\nimport {\n  to = port_blueprint.test\n  id = %q\n}\n", identifier)

	resource.Test(t, testAccBlueprintTestCase(identifier, nil, []resource.TestStep{
		{
			Config:             config,
			ResourceName:       testAccPortBlueprintResource,
			ImportState:        true,
			ImportStateKind:    resource.ImportBlockWithID,
			ImportStateId:      identifier,
			ExpectNonEmptyPlan: true,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionUpdate),
				},
			},
		},
		{
			Config: adopt,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortBlueprintResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrWith(testAccPortBlueprintResource, "schema", func(value string) error {
					if strings.Contains(value, "foreign") {
						return fmt.Errorf("schema = %s: a key that is not in configuration stayed in state", value)
					}
					return nil
				}),
				testAccCheckPortBlueprintPortHas(identifier, func(record *portclient.BlueprintRecord) error {
					if !strings.Contains(string(record.Schema), "foreign") {
						return fmt.Errorf("the property that is not in configuration was removed from Port: %s", record.Schema)
					}
					return nil
				}),
			),
		},
	}))
}

// TestAccPortBlueprint_validation has one ExpectError step per plan-time rule.
func TestAccPortBlueprint_validation(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccBlueprintName("tf-acc-blueprint")
	const properties = `{ properties = { name = { type = "string" } } }`

	invalid := func(config string, pattern string) resource.TestStep {
		return resource.TestStep{
			Config:      config,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(pattern),
		}
	}
	resourceWith := func(id, title, extra string) string {
		return testAccPortBlueprintConfig(id, fmt.Sprintf("  title  = %q\n  schema = jsonencode(%s)\n%s\n", title, properties, extra))
	}

	resource.Test(t, testAccBlueprintTestCase(identifier, nil, []resource.TestStep{
		invalid(resourceWith("_team", "Team", ""), `(?s)System\s+blueprint\s+identifier`),
		invalid(resourceWith("a,b", "Comma", ""), `(?s)Invalid\s+blueprint\s+identifier`),
		invalid(resourceWith(identifier, "", ""), `(?s)string\s+length\s+must\s+be\s+between`),
		invalid(resourceWith(identifier, "Valid", `  description = ""`), `(?s)string\s+length\s+must\s+be\s+between`),
		invalid(resourceWith(identifier, "Valid", `  icon = ""`), `(?s)string\s+length\s+must\s+be\s+at\s+least`),
		invalid(testAccPortBlueprintConfig(identifier,
			"  title  = \"Valid\"\n  schema = jsonencode({ required = [] })\n"), `(?s)Invalid\s+schema\s+document`),
		invalid(resourceWith(identifier, "Valid",
			`  relations = jsonencode({ env = { many = true } })`), `(?s)Invalid\s+relations\s+document`),
		invalid(resourceWith(identifier, "Valid",
			`  mirror_properties = jsonencode({ region = { title = "Region" } })`), `(?s)Invalid\s+mirror_properties\s+document`),
		invalid(resourceWith(identifier, "Valid",
			`  calculation_properties = jsonencode({ label = { calculation = ".identifier" } })`), `(?s)Invalid\s+calculation_properties\s+document`),
		invalid(resourceWith(identifier, "Valid",
			`  ownership = jsonencode({ type = "Inherited" })`), `(?s)Invalid\s+ownership\s+document`),
		invalid(resourceWith(identifier, "Valid",
			`  changelog_destination = jsonencode({ type = "KAFKA", url = "https://example.com" })`), `(?s)Invalid\s+changelog_destination\s+document`),
	}))
}

func testAccBlueprintListIdentity(identifier string) map[string]knownvalue.Check {
	return map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}
}

func TestAccPortBlueprint_List_basic(t *testing.T) {
	portacctest.PreCheck(t)
	first := testAccBlueprintName("tf-acc-blueprint-a")
	second := testAccBlueprintName("tf-acc-blueprint-b")
	testAccBlueprintFixtureCreate(t, first, map[string]any{"name": map[string]any{"type": "string"}})
	testAccBlueprintFixtureCreate(t, second, map[string]any{"name": map[string]any{"type": "string"}})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() {},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintDestroy(first, second),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		Steps: []resource.TestStep{
			{
				Query:  true,
				Config: testAccPortBlueprintListConfig(false),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLengthAtLeast("port_blueprint.test", 2),
					querycheck.ExpectIdentity("port_blueprint.test", testAccBlueprintListIdentity(first)),
					querycheck.ExpectIdentity("port_blueprint.test", testAccBlueprintListIdentity(second)),
					querycheck.ExpectNoIdentity("port_blueprint.test", testAccBlueprintListIdentity("_user")),
					querycheck.ExpectNoIdentity("port_blueprint.test", testAccBlueprintListIdentity("_team")),
					querycheck.ExpectResourceDisplayName("port_blueprint.test",
						queryfilter.ByResourceIdentity(testAccBlueprintListIdentity(first)), knownvalue.StringExact("Fixture "+first)),
					querycheck.ExpectResourceDisplayName("port_blueprint.test",
						queryfilter.ByResourceIdentity(testAccBlueprintListIdentity(second)), knownvalue.StringExact("Fixture "+second)),
				},
			},
		},
	})
}

func TestAccPortBlueprint_List_includeResource(t *testing.T) {
	portacctest.PreCheck(t)
	first := testAccBlueprintName("tf-acc-blueprint-a")
	second := testAccBlueprintName("tf-acc-blueprint-b")
	testAccBlueprintFixtureCreate(t, first, map[string]any{"name": map[string]any{"type": "string"}})
	testAccBlueprintFixtureCreate(t, second, map[string]any{"name": map[string]any{"type": "string"}})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() {},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintDestroy(first, second),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		Steps: []resource.TestStep{
			{
				Query:  true,
				Config: testAccPortBlueprintListConfig(true),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues("port_blueprint.test",
						queryfilter.ByResourceIdentity(testAccBlueprintListIdentity(first)),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("identifier"), KnownValue: knownvalue.StringExact(first)},
							{Path: tfjsonpath.New("title"), KnownValue: knownvalue.StringExact("Fixture " + first)},
						}),
					querycheck.ExpectResourceKnownValues("port_blueprint.test",
						queryfilter.ByResourceIdentity(testAccBlueprintListIdentity(second)),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("identifier"), KnownValue: knownvalue.StringExact(second)},
							{Path: tfjsonpath.New("title"), KnownValue: knownvalue.StringExact("Fixture " + second)},
						}),
				},
			},
		},
	})
}
