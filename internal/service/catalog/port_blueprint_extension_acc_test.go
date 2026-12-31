// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"regexp"
	"strings"
	"testing"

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

func testAccBlueprintExtensionIdentityCheck(identifier string) statecheck.StateCheck {
	return statecheck.ExpectIdentity(blueprintExtensionAccResourceName, map[string]knownvalue.Check{
		"identifier": knownvalue.StringExact(identifier),
	})
}

// G2, G3: Port answers 404 on the structure endpoint for a custom blueprint, and the entries Port returns flatten to
// the configured text, so the second plan is empty and import verifies.
func TestAccPortBlueprintExtension_basic(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, nil)
	name := blueprintExtensionAccResourceName

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, testAccBlueprintExtensionHasProperty("nickname", false)),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintExtensionBasicConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(name, tfjsonpath.New("properties"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(name, tfjsonpath.New("required_properties"), knownvalue.SetSizeExact(1)),
					statecheck.ExpectKnownValue(name, tfjsonpath.New("mirror_properties"), knownvalue.Null()),
					testAccBlueprintExtensionIdentityCheck(identifier),
				},
				Check: testAccCheckBlueprintExtensionRemote(identifier, func(bp *portclient.BlueprintExtensionBlueprint) error {
					if len(bp.Properties) != 2 || len(bp.Relations) != 1 || len(bp.Required) != 1 {
						return fmt.Errorf("unexpected remote blueprint: %d properties, %d relations, %d required", len(bp.Properties), len(bp.Relations), len(bp.Required))
					}
					return nil
				}),
			},
			{
				ResourceName:                         name,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				// force is a provider-only flag: Port never returns it.
				ImportStateVerifyIgnore: []string{"force"},
			},
			{
				ResourceName:    name,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   identifier,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    name,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

// G4: Port rejects a nested null ("must be string"), so a nested field is changed, never cleared; a dropped key is removed.
func TestAccPortBlueprintExtension_update(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, nil)
	name := blueprintExtensionAccResourceName

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, testAccBlueprintExtensionHasProperty("nickname", false)),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintExtensionBasicConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testAccBlueprintExtensionUpdatedConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, tfjsonpath.New("include_in_global_search"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(name, tfjsonpath.New("required_properties"), knownvalue.SetSizeExact(2)),
					testAccBlueprintExtensionIdentityCheck(identifier),
				},
				Check: testAccCheckBlueprintExtensionRemote(identifier, func(bp *portclient.BlueprintExtensionBlueprint) error {
					if _, ok := bp.Properties["age"]; ok {
						return fmt.Errorf("a property dropped from the configuration must be removed")
					}
					nickname, _ := bp.Properties["nickname"].(map[string]any)
					if nickname["description"] != "Public handle" || nickname["title"] != "Handle" {
						return fmt.Errorf("the changed nested fields must be updated, got %v", nickname)
					}
					if bp.IncludeInGlobalSearch == nil || *bp.IncludeInGlobalSearch {
						return fmt.Errorf("include_in_global_search must be false")
					}
					return nil
				}),
			},
			{
				Config:      strings.Replace(testAccBlueprintExtensionUpdatedConfig(identifier), `, description = "Public handle"`, "", 1),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Nested field cannot be removed in place`),
			},
		},
	})
}

// The blueprint disappears out of band: Read warns, removes state and the next plan creates the extension again.
func TestAccPortBlueprintExtension_disappears(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, nil)
	name := blueprintExtensionAccResourceName

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, nil),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintExtensionBasicConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
				},
			},
			{
				PreConfig: func() { testAccDeleteBlueprintExtension(t, identifier) },
				Config:    testAccBlueprintExtensionBasicConfig(identifier),
				PlanOnly:  true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate),
					},
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccPortBlueprintExtensionDataSource_basic(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, nil)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, testAccBlueprintExtensionHasProperty("nickname", false)),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintExtensionDataSourceConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(blueprintExtensionAccResourceName, plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(blueprintExtensionAccDataSourceName, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(blueprintExtensionAccDataSourceName, tfjsonpath.New("properties"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(blueprintExtensionAccDataSourceName, tfjsonpath.New("required_properties"), knownvalue.SetSizeExact(1)),
					statecheck.ExpectKnownValue(blueprintExtensionAccDataSourceName, tfjsonpath.New("relations"), knownvalue.Null()),
				},
			},
		},
	})
}

func TestAccPortBlueprintExtensionDataSource_notFound(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "port" {}

data "port_blueprint_extension" "test" {
  identifier = "tf-acc-bpext-does-not-exist"
}
`,
				ExpectError: regexp.MustCompile(`Blueprint not found`),
			},
		},
	})
}

// Mirror and calculation properties round-trip through the shared flatten.
func TestAccPortBlueprintExtension_derivedProperties(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, nil)
	name := blueprintExtensionAccResourceName

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, testAccBlueprintExtensionHasProperty("nickname", false)),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintExtensionDerivedConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, tfjsonpath.New("mirror_properties"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(name, tfjsonpath.New("calculation_properties"), knownvalue.NotNull()),
				},
			},
			{
				ResourceName:                         name,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				// force is a provider-only flag: Port never returns it.
				ImportStateVerifyIgnore: []string{"force"},
			},
		},
	})
}

// G1: Port-managed required names survive and names are added; Port merges the list, so dropping one is a plan error.
func TestAccPortBlueprintExtension_requiredProperties(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, map[string]any{
		"properties": map[string]any{"base": map[string]any{"type": "string"}},
		"required":   []string{"base"},
	})
	name := blueprintExtensionAccResourceName
	withRequired := func(required string) string {
		return testAccBlueprintExtensionSingleConfig(identifier, required)
	}
	twoProperties := func(required string) string {
		return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = %q
  properties = jsonencode({
    mine  = { type = "string", title = "Mine" }
    extra = { type = "string", title = "Extra" }
  })
  required_properties = %s
}
`, identifier, required)
	}
	hasRequired := func(want ...string) func(*portclient.BlueprintExtensionBlueprint) error {
		return func(bp *portclient.BlueprintExtensionBlueprint) error {
			if !sameStringSet(bp.Required, want) {
				return fmt.Errorf("remote required = %v, want %v", bp.Required, want)
			}
			return nil
		}
	}
	keepsBase := func(bp *portclient.BlueprintExtensionBlueprint) error {
		if !containsString(bp.Required, "base") {
			return fmt.Errorf("remote required = %v, the Port-managed name base must survive", bp.Required)
		}
		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, keepsBase),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: withRequired("\n  required_properties = [\"mine\"]"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, tfjsonpath.New("required_properties"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("mine")})),
				},
				Check: testAccCheckBlueprintExtensionRemote(identifier, hasRequired("base", "mine")),
			},
			{
				Config: twoProperties(`["mine", "extra"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckBlueprintExtensionRemote(identifier, hasRequired("base", "mine", "extra")),
			},
			{
				// Port merges schema.required and rejects null for it: a name cannot leave the list while its property stays.
				Config:      twoProperties(`["mine"]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("Required name cannot be removed in place"),
			},
		},
	})
}

// C19: a key another tool owns survives updates, never enters state and survives destroy.
func TestAccPortBlueprintExtension_foreignKeysPreserved(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, map[string]any{
		"properties": map[string]any{"foreign": map[string]any{"type": "number"}},
	})
	name := blueprintExtensionAccResourceName

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: testAccCheckBlueprintExtensionDestroy(identifier, func(bp *portclient.BlueprintExtensionBlueprint) error {
			if err := testAccBlueprintExtensionHasProperty("foreign", true)(bp); err != nil {
				return err
			}
			return testAccBlueprintExtensionHasProperty("late", true)(bp)
		}),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintExtensionSingleConfig(identifier, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckBlueprintExtensionStateExcludes(name, "properties", "foreign"),
					testAccCheckBlueprintExtensionRemote(identifier, testAccBlueprintExtensionHasProperty("foreign", true)),
				),
			},
			{
				PreConfig: func() {
					testAccPatchBlueprintExtensionFixture(t, identifier, map[string]any{
						"schema": map[string]any{"properties": map[string]any{"late": map[string]any{"type": "boolean"}}},
					})
				},
				Config: testAccBlueprintExtensionSingleConfig(identifier, "\n  include_in_global_search = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckBlueprintExtensionStateExcludes(name, "properties", "foreign"),
					testAccCheckBlueprintExtensionStateExcludes(name, "properties", "late"),
					testAccCheckBlueprintExtensionRemote(identifier, testAccBlueprintExtensionHasProperty("late", true)),
				),
			},
		},
	})
}

// C19 conflict: an existing key that is not managed fails at apply naming the key, and force = true adopts it.
func TestAccPortBlueprintExtension_conflict(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, map[string]any{
		"properties": map[string]any{"mine": map[string]any{"type": "string", "title": "Pre-existing"}},
	})
	name := blueprintExtensionAccResourceName

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, testAccBlueprintExtensionHasProperty("mine", false)),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config:      testAccBlueprintExtensionSingleConfig(identifier, ""),
				ExpectError: regexp.MustCompile(`Key already exists on the blueprint`),
			},
			{
				Config: testAccBlueprintExtensionSingleConfig(identifier, "\n  force = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, tfjsonpath.New("force"), knownvalue.Bool(true)),
					testAccBlueprintExtensionIdentityCheck(identifier),
				},
			},
		},
	})
}

// C19 destroy: only the owned keys are reset; the blueprint and the foreign keys stay.
func TestAccPortBlueprintExtension_destroy(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, map[string]any{
		"properties": map[string]any{"foreign": map[string]any{"type": "number"}},
	})
	name := blueprintExtensionAccResourceName
	config := testAccBlueprintExtensionSingleConfig(identifier, "\n  include_in_global_search = true")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: testAccCheckBlueprintExtensionDestroy(identifier, func(bp *portclient.BlueprintExtensionBlueprint) error {
			if err := testAccBlueprintExtensionHasProperty("mine", false)(bp); err != nil {
				return err
			}
			return testAccBlueprintExtensionHasProperty("foreign", true)(bp)
		}),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
				},
			},
			{
				// Out of band, the owned property is already gone when destroy sends null for it.
				PreConfig: func() {
					testAccPatchBlueprintExtensionFixture(t, identifier, map[string]any{
						"schema": map[string]any{"properties": map[string]any{"mine": nil}},
					})
				},
				Config:  config,
				Destroy: true,
			},
		},
	})
}

// C19 import: nothing is managed after an import; the first apply manages only the configured keys.
func TestAccPortBlueprintExtension_importOwnership(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, map[string]any{
		"properties": map[string]any{
			"mine":    map[string]any{"type": "string", "title": "Mine"},
			"foreign": map[string]any{"type": "number"},
		},
	})
	name := blueprintExtensionAccResourceName
	config := testAccBlueprintExtensionSingleConfig(identifier, "")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: testAccCheckBlueprintExtensionDestroy(identifier, func(bp *portclient.BlueprintExtensionBlueprint) error {
			if err := testAccBlueprintExtensionHasProperty("mine", false)(bp); err != nil {
				return err
			}
			return testAccBlueprintExtensionHasProperty("foreign", true)(bp)
		}),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       name,
				ImportState:        true,
				ImportStateKind:    resource.ImportCommandWithID,
				ImportStateId:      identifier,
				ImportStatePersist: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckBlueprintExtensionStateExcludes(name, "properties", "foreign"),
					testAccCheckBlueprintExtensionRemote(identifier, testAccBlueprintExtensionHasProperty("foreign", true)),
				),
			},
			{
				PreConfig: func() {
					testAccPatchBlueprintExtensionFixture(t, identifier, map[string]any{
						"schema": map[string]any{"properties": map[string]any{"later": map[string]any{"type": "boolean"}}},
					})
				},
				Config:   config,
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A system blueprint is extended with a uniquely named property that is removed again on destroy.
func TestAccPortBlueprintExtension_systemBlueprint(t *testing.T) {
	portacctest.PreCheck(t)
	key := fmt.Sprintf("tf_acc_%s", acctest.RandStringFromCharSet(10, acctest.CharSetAlpha))
	name := blueprintExtensionAccResourceName
	config := fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = "_user"
  properties = jsonencode({
    %s = { type = "string", title = "Terraform acceptance" }
  })
}
`, key)
	t.Cleanup(func() {
		_, _ = portacctest.NewPortClient().PatchBlueprintExtensionBlueprint(context.Background(), "_user", map[string]any{
			"schema": map[string]any{"properties": map[string]any{key: nil}},
		})
	})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			remote, err := testAccBlueprintExtensionRemote(context.Background(), "_user")
			if err != nil {
				return err
			}
			return testAccBlueprintExtensionHasProperty(key, false)(remote)
		},
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccBlueprintExtensionIdentityCheck("_user"),
				},
				Check: testAccCheckBlueprintExtensionRemote("_user", testAccBlueprintExtensionHasProperty(key, true)),
			},
		},
	})
}

// C10: plan-time rules that need the prior state fail at plan, before anything is written.
func TestAccPortBlueprintExtension_planTimeRules(t *testing.T) {
	identifier := testAccBlueprintExtensionFixture(t, nil)
	name := blueprintExtensionAccResourceName
	config := func(propertyType string, union bool) string {
		return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = %q
  properties = jsonencode({
    value = { type = %q }
  })
  relations = jsonencode({
    link = { target = "_team", required = false, many = true, union = %t }
  })
}
`, identifier, propertyType, union)
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintExtensionDestroy(identifier, testAccBlueprintExtensionHasProperty("value", false)),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config("string", false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
				},
			},
			{
				Config:      config("number", false),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Property type cannot change in place`),
			},
			{
				Config:      config("string", true),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Relation union cannot change after create`),
			},
		},
	})
}

// C10: every validator rejects at plan; nothing is sent to Port.
func TestAccPortBlueprintExtension_validation(t *testing.T) {
	portacctest.PreCheck(t)
	config := func(attributes string) string {
		return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = "tf-acc-bpext-validation"
%s
}
`, attributes)
	}
	step := func(attributes, pattern string) resource.TestStep {
		return resource.TestStep{
			Config:      config(attributes),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(pattern),
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			step(`  properties = "{not json"`, `Invalid JSON String Value`),
			step(`  properties = jsonencode({ a = { title = "no type" } })`, `Invalid properties entry`),
			step(`  properties = jsonencode({ "bad key" = { type = "string" } })`, `Invalid properties key`),
			step(`  properties = jsonencode({ a = null })`, `Invalid properties entry`),
			step(`  relations = jsonencode({ a = { required = false, many = false } })`, `Invalid relations entry`),
			step(`  mirror_properties = jsonencode({ a = { title = "no path" } })`, `Invalid mirror_properties entry`),
			step(`  calculation_properties = jsonencode({ a = { type = "string" } })`, `Invalid calculation_properties entry`),
			step(`  required_properties = []`, `Invalid Attribute Value`),
			step("  properties = jsonencode({ a = { type = \"string\" } })\n  required_properties = [\"b\"]", `Required property is not managed`),
			step("  properties = jsonencode({ a = { type = \"string\" } })\n  relations = jsonencode({ a = { target = \"_team\", required = false, many = false } })", `Key used in two sections`),
		},
	})
}
