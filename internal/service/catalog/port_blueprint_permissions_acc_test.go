// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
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
	blueprintPermissionsAccResource   = "port_blueprint_permissions.test"
	blueprintPermissionsAccDataSource = "data.port_blueprint_permissions.test"
	blueprintPermissionsAccTimeout    = 5 * time.Minute
)

func testAccBlueprintPermissionsPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	if os.Getenv("PORT_TOKEN") == "" && (os.Getenv("PORT_CLIENT_ID") == "" || os.Getenv("PORT_CLIENT_SECRET") == "") {
		t.Skip("Port credentials missing: set PORT_CLIENT_ID and PORT_CLIENT_SECRET or PORT_TOKEN")
	}
}

func testAccBlueprintPermissionsClient() *portclient.Client {
	baseURL := os.Getenv("PORT_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.port.io"
	}
	return portclient.NewClient(baseURL, os.Getenv("PORT_CLIENT_ID"), os.Getenv("PORT_CLIENT_SECRET"), os.Getenv("PORT_TOKEN"))
}

var testAccBlueprintPermissionsFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"port": providerserver.NewProtocol6WithError(framework.New("3.0.0")()),
}

// testAccBlueprintPermissionsSetupFixture creates the blueprint the permissions belong to through the ticket's
// own client. Cleanup is registered before the first request and again in CheckDestroy.
func testAccBlueprintPermissionsSetupFixture(t *testing.T) *blueprintPermissionsFixture {
	t.Helper()
	testAccBlueprintPermissionsPreCheck(t)

	fixture := newBlueprintPermissionsFixture(acctest.RandomWithPrefix("tf-acc-blueprint-permissions"))
	c := testAccBlueprintPermissionsClient()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), blueprintPermissionsAccTimeout)
		defer cancel()
		if err := testAccDeleteBlueprintPermissionsFixture(ctx, c, fixture); err != nil {
			t.Logf("cleaning up fixture %q: %v", fixture.BlueprintIdentifier, err)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), blueprintPermissionsAccTimeout)
	defer cancel()
	if err := testAccCreateBlueprintPermissionsFixture(ctx, c, fixture); err != nil {
		t.Fatalf("creating the blueprint fixture: %v", err)
	}
	return fixture
}

// testAccCheckBlueprintPermissionsDestroy removes the fixture blueprint, then proves with the production finder
// that no permissions can be read for it any more (permissions never outlive their blueprint).
func testAccCheckBlueprintPermissionsDestroy(fixture *blueprintPermissionsFixture) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), blueprintPermissionsAccTimeout)
		defer cancel()
		c := testAccBlueprintPermissionsClient()
		if fixture != nil {
			if err := testAccDeleteBlueprintPermissionsFixture(ctx, c, fixture); err != nil {
				return err
			}
		}
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "port_blueprint_permissions" {
				continue
			}
			identifier := rs.Primary.Attributes["blueprint_identifier"]
			_, err := c.GetBlueprintPermissions(ctx, identifier)
			if err == nil {
				return fmt.Errorf("port_blueprint_permissions %q can still be read after its blueprint was deleted", identifier)
			}
			if !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("checking port_blueprint_permissions %q: %w", identifier, err)
			}
		}
		return nil
	}
}

// testAccDeleteBlueprintPermissions deletes the blueprint out of band; its permissions go with it.
func testAccDeleteBlueprintPermissions(t *testing.T, fixture *blueprintPermissionsFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), blueprintPermissionsAccTimeout)
	defer cancel()
	if err := testAccDeleteBlueprintPermissionsFixture(ctx, testAccBlueprintPermissionsClient(), fixture); err != nil {
		t.Fatalf("deleting blueprint %q out of band: %v", fixture.BlueprintIdentifier, err)
	}
}

// testAccCheckBlueprintPermissionsInPort reads the permissions straight from Port and runs check on them.
func testAccCheckBlueprintPermissionsInPort(fixture *blueprintPermissionsFixture, check func(*portclient.BlueprintPermissionsDocument) error) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), blueprintPermissionsAccTimeout)
		defer cancel()
		document, err := testAccBlueprintPermissionsClient().GetBlueprintPermissions(ctx, fixture.BlueprintIdentifier)
		if err != nil {
			return err
		}
		return check(document)
	}
}

const testAccBlueprintPermissionsMetadata = `
    update_metadata_properties = {
      icon       = { roles = ["Admin"] }
      title      = { roles = ["Admin"] }
      team       = { roles = ["Admin"] }
      identifier = { roles = ["Admin"] }
    }`

func testAccBlueprintPermissionsConfig(blueprint string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_permissions" "test" {
  blueprint_identifier = %q

  entities = {
    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }
%s
  }
}
`, blueprint, testAccBlueprintPermissionsMetadata)
}

// testAccBlueprintPermissionsUpdatedConfig changes every updatable attribute of the basic configuration.
func testAccBlueprintPermissionsUpdatedConfig(fixture *blueprintPermissionsFixture) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_permissions" "test" {
  blueprint_identifier = %q

  entities = {
    read = {
      roles = ["Admin", "Member"]
    }
    register = {
      roles         = ["Admin"]
      owned_by_team = true
    }
    unregister = { roles = ["Admin", "Member"] }
    update     = { roles = ["Admin"] }
    update_metadata_properties = {
      icon       = { roles = ["Member"] }
      title      = { roles = ["Member"] }
      team       = { roles = ["Admin", "Member"] }
      identifier = { roles = ["Admin"], owned_by_team = true }
    }
    update_properties = {
      %s = { roles = ["Admin"] }
    }
    update_relations = {
      %s = { roles = ["Member"] }
    }
  }
}
`, fixture.BlueprintIdentifier, fixture.PropertyKey, fixture.RelationKey)
}

func testAccBlueprintPermissionsKeysConfig(fixture *blueprintPermissionsFixture, withKeys bool) string {
	keys := ""
	if withKeys {
		keys = fmt.Sprintf(`
    update_properties = {
      %s = { roles = ["Admin"] }
    }
    update_relations = {
      %s = { roles = ["Admin"] }
    }`, fixture.PropertyKey, fixture.RelationKey)
	}
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_permissions" "test" {
  blueprint_identifier = %q

  entities = {
    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }
%s%s
  }
}
`, fixture.BlueprintIdentifier, testAccBlueprintPermissionsMetadata, keys)
}

func testAccBlueprintPermissionsPolicyConfig(blueprint string, withPolicy bool) string {
	policy := ""
	if withPolicy {
		policy = fmt.Sprintf(`
      policy = jsonencode({
        combinator = "and"
        rules = [
          { property = "$blueprint", operator = "=", value = %q },
        ]
      })`, blueprint)
	}
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_permissions" "test" {
  blueprint_identifier = %q

  entities = {
    read = {
      roles = ["Admin", "Member"]%s
    }
    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }
%s
  }
}
`, blueprint, policy, testAccBlueprintPermissionsMetadata)
}

func testAccBlueprintPermissionsDataSourceConfig(blueprint string) string {
	return testAccBlueprintPermissionsConfig(blueprint) + `
data "port_blueprint_permissions" "test" {
  blueprint_identifier = port_blueprint_permissions.test.blueprint_identifier
}
`
}

func testAccBlueprintPermissionsInvalidConfig(blueprint, registerExtra, entitiesExtra string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_permissions" "test" {
  blueprint_identifier = %q

  entities = {
    register   = { roles = ["Member"]%s }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }
%s%s
  }
}
`, blueprint, registerExtra, testAccBlueprintPermissionsMetadata, entitiesExtra)
}

func blueprintPermissionsAccEntities(attribute string) tfjsonpath.Path {
	return tfjsonpath.New("entities").AtMapKey(attribute)
}

func TestAccPortBlueprintPermissions_basic(t *testing.T) {
	fixture := testAccBlueprintPermissionsSetupFixture(t)
	name := blueprintPermissionsAccResource

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(fixture),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintPermissionsConfig(fixture.BlueprintIdentifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, tfjsonpath.New("blueprint_identifier"), knownvalue.StringExact(fixture.BlueprintIdentifier)),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("register").AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Member")})),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("register").AtMapKey("users"), knownvalue.SetSizeExact(0)),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("register").AtMapKey("owned_by_team"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("read"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update_properties"), knownvalue.Null()),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update_relations"), knownvalue.Null()),
					statecheck.ExpectIdentity(name, map[string]knownvalue.Check{
						"blueprint_identifier": knownvalue.StringExact(fixture.BlueprintIdentifier),
					}),
				},
			},
			{
				ResourceName:                         name,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        fixture.BlueprintIdentifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "blueprint_identifier",
			},
			{
				ResourceName:    name,
				Config:          testAccBlueprintPermissionsConfig(fixture.BlueprintIdentifier),
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   fixture.BlueprintIdentifier,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    name,
				Config:          testAccBlueprintPermissionsConfig(fixture.BlueprintIdentifier),
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    name,
				ImportState:     true,
				ImportStateKind: resource.ImportCommandWithID,
				ImportStateId:   "not a blueprint,identifier",
				ExpectError:     regexp.MustCompile(`(?s)expected.*the.*blueprint.*identifier`),
			},
		},
	})
}

func TestAccPortBlueprintPermissions_update(t *testing.T) {
	fixture := testAccBlueprintPermissionsSetupFixture(t)
	name := blueprintPermissionsAccResource

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(fixture),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintPermissionsConfig(fixture.BlueprintIdentifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(name, map[string]knownvalue.Check{
						"blueprint_identifier": knownvalue.StringExact(fixture.BlueprintIdentifier),
					}),
				},
			},
			{
				Config: testAccBlueprintPermissionsUpdatedConfig(fixture),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("read").AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Admin"), knownvalue.StringExact("Member")})),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("register").AtMapKey("owned_by_team"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update").AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Admin")})),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update_metadata_properties").AtMapKey("identifier").AtMapKey("owned_by_team"),
						knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update_properties").AtMapKey(fixture.PropertyKey).AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Admin")})),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update_relations").AtMapKey(fixture.RelationKey).AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Member")})),
					statecheck.ExpectIdentity(name, map[string]knownvalue.Check{
						"blueprint_identifier": knownvalue.StringExact(fixture.BlueprintIdentifier),
					}),
				},
			},
		},
	})
}

func TestAccPortBlueprintPermissions_disappears(t *testing.T) {
	fixture := testAccBlueprintPermissionsSetupFixture(t)
	name := blueprintPermissionsAccResource
	config := testAccBlueprintPermissionsConfig(fixture.BlueprintIdentifier)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(fixture),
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
			},
			{
				PreConfig:          func() { testAccDeleteBlueprintPermissions(t, fixture) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccPortBlueprintPermissionsDataSource_basic(t *testing.T) {
	fixture := testAccBlueprintPermissionsSetupFixture(t)
	name := blueprintPermissionsAccResource

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(fixture),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintPermissionsDataSourceConfig(fixture.BlueprintIdentifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(blueprintPermissionsAccDataSource, tfjsonpath.New("blueprint_identifier"),
						knownvalue.StringExact(fixture.BlueprintIdentifier)),
					statecheck.ExpectKnownValue(blueprintPermissionsAccDataSource, blueprintPermissionsAccEntities("register").AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Member")})),
					statecheck.ExpectKnownValue(blueprintPermissionsAccDataSource, blueprintPermissionsAccEntities("unregister").AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Admin")})),
					statecheck.ExpectKnownValue(blueprintPermissionsAccDataSource,
						blueprintPermissionsAccEntities("update_metadata_properties").AtMapKey("icon").AtMapKey("roles"),
						knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("Admin")})),
					statecheck.ExpectKnownValue(blueprintPermissionsAccDataSource, blueprintPermissionsAccEntities("read"), knownvalue.NotNull()),
				},
			},
		},
	})
}

// TestAccPortBlueprintPermissions_removeMapKeys answers ledger G1: dropping every key of update_properties and
// update_relations from the configuration resets their Port entries to the default (Port merges the maps by key).
func TestAccPortBlueprintPermissions_removeMapKeys(t *testing.T) {
	fixture := testAccBlueprintPermissionsSetupFixture(t)
	name := blueprintPermissionsAccResource

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(fixture),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintPermissionsKeysConfig(fixture, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckBlueprintPermissionsInPort(fixture, func(document *portclient.BlueprintPermissionsDocument) error {
					if _, ok := document.Entities.UpdateProperties[fixture.PropertyKey]; !ok {
						return fmt.Errorf("updateProperties lacks %q after apply: %v", fixture.PropertyKey, document.Entities.UpdateProperties)
					}
					if _, ok := document.Entities.UpdateRelations[fixture.RelationKey]; !ok {
						return fmt.Errorf("updateRelations lacks %q after apply: %v", fixture.RelationKey, document.Entities.UpdateRelations)
					}
					return nil
				}),
			},
			{
				Config: testAccBlueprintPermissionsKeysConfig(fixture, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update_properties"), knownvalue.Null()),
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("update_relations"), knownvalue.Null()),
				},
				Check: testAccCheckBlueprintPermissionsInPort(fixture, func(document *portclient.BlueprintPermissionsDocument) error {
					// Port lists an entry for every property and relation of the blueprint, so a removed key stays
					// listed; it must be reset to the default entry with no users, roles or teams.
					if entry, ok := document.Entities.UpdateProperties[fixture.PropertyKey]; ok && !blueprintPermissionsAssigneeIsEmpty(entry) {
						return fmt.Errorf("updateProperties still holds %q after it left the configuration: %+v", fixture.PropertyKey, entry)
					}
					if entry, ok := document.Entities.UpdateRelations[fixture.RelationKey]; ok && !blueprintPermissionsAssigneeIsEmpty(entry) {
						return fmt.Errorf("updateRelations still holds %q after it left the configuration: %+v", fixture.RelationKey, entry)
					}
					return nil
				}),
			},
		},
	})
}

// TestAccPortBlueprintPermissions_readPropertiesPreserved answers ledger G2: a PATCH of the managed children
// leaves readProperties, which another writer set, untouched.
func TestAccPortBlueprintPermissions_readPropertiesPreserved(t *testing.T) {
	fixture := testAccBlueprintPermissionsSetupFixture(t)
	name := blueprintPermissionsAccResource

	seedCtx, cancel := context.WithTimeout(context.Background(), blueprintPermissionsAccTimeout)
	defer cancel()
	if err := testAccSeedBlueprintPermissionsReadProperties(seedCtx, testAccBlueprintPermissionsClient(), fixture); err != nil {
		t.Fatalf("seeding readProperties: %v", err)
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(fixture),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintPermissionsConfig(fixture.BlueprintIdentifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckBlueprintPermissionsInPort(fixture, func(document *portclient.BlueprintPermissionsDocument) error {
					if _, ok := document.Entities.ReadProperties[fixture.PropertyKey]; !ok {
						return fmt.Errorf("readProperties lost %q after the apply: %v", fixture.PropertyKey, document.Entities.ReadProperties)
					}
					return nil
				}),
			},
			{
				Config: testAccBlueprintPermissionsUpdatedConfig(fixture),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckBlueprintPermissionsInPort(fixture, func(document *portclient.BlueprintPermissionsDocument) error {
					if _, ok := document.Entities.ReadProperties[fixture.PropertyKey]; !ok {
						return fmt.Errorf("readProperties lost %q after the update: %v", fixture.PropertyKey, document.Entities.ReadProperties)
					}
					return nil
				}),
			},
		},
	})
}

// TestAccPortBlueprintPermissions_policy answers ledger G5: a policy round-trips with an empty plan, and
// removing it from the configuration clears it in Port.
func TestAccPortBlueprintPermissions_policy(t *testing.T) {
	fixture := testAccBlueprintPermissionsSetupFixture(t)
	name := blueprintPermissionsAccResource

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(fixture),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccBlueprintPermissionsPolicyConfig(fixture.BlueprintIdentifier, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("read").AtMapKey("policy"), knownvalue.NotNull()),
				},
			},
			{
				Config: testAccBlueprintPermissionsPolicyConfig(fixture.BlueprintIdentifier, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(name, blueprintPermissionsAccEntities("read").AtMapKey("policy"), knownvalue.Null()),
				},
				Check: testAccCheckBlueprintPermissionsInPort(fixture, func(document *portclient.BlueprintPermissionsDocument) error {
					if read := document.Entities.Read; read != nil && len(read.Policy) > 0 && string(read.Policy) != "null" && string(read.Policy) != "{}" {
						return fmt.Errorf("read.policy still set in Port after removal: %s", read.Policy)
					}
					return nil
				}),
			},
		},
	})
}

// TestAccPortBlueprintPermissions_validation has one ExpectError step per validator and plan-time check.
func TestAccPortBlueprintPermissions_validation(t *testing.T) {
	testAccBlueprintPermissionsPreCheck(t)
	const blueprint = "tf-acc-blueprint-permissions-validation"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccBlueprintPermissionsPreCheck(t) },
		ProtoV6ProviderFactories: testAccBlueprintPermissionsFactories,
		CheckDestroy:             testAccCheckBlueprintPermissionsDestroy(nil),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config:      testAccBlueprintPermissionsInvalidConfig("bad blueprint!", "", ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid blueprint identifier`),
			},
			{
				Config: testAccBlueprintPermissionsInvalidConfig(blueprint, "", `
    update_properties = {
      "$icon" = { roles = ["Admin"] }
    }`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`update_metadata_properties`),
			},
			{
				Config: testAccBlueprintPermissionsInvalidConfig(blueprint, "", `
    update_relations = {
      "not valid" = { roles = ["Admin"] }
    }`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid permissions key`),
			},
			{
				Config:      testAccBlueprintPermissionsInvalidConfig(blueprint, `, users = [""]`, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)string.*length.*at.*least`),
			},
			{
				Config:      testAccBlueprintPermissionsInvalidConfig(blueprint, `, policy = "{not json"`, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid JSON String Value`),
			},
			{
				Config:      testAccBlueprintPermissionsInvalidConfig(blueprint, `, policy = jsonencode({ combinator = "xor", rules = [] })`, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid permissions policy`),
			},
			{
				Config:      testAccBlueprintPermissionsInvalidConfig(blueprint, `, policy = jsonencode({ combinator = "and", rules = [{ property = "p", operator = "isEmpty", value = "x" }] })`, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid permissions policy`),
			},
		},
	})
}
