// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"regexp"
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

const testAccPortBlueprintRelationResource = "port_blueprint_relation.test"

// testAccBlueprintRelationFixtures are the blueprints a test needs: the one that holds the relation and the
// targets it points to. They are created through the ticket's own client, never through port_blueprint
// .
type testAccBlueprintRelationFixtures struct {
	source  string
	targets []string
}

func testAccBlueprintRelationName(kind string) string {
	return acctest.RandomWithPrefix("tf-acc-blueprint-relation-" + kind)
}

var testAccBlueprintRelationTransientPattern = regexp.MustCompile(`HTTP (429|5[0-9][0-9])`)

// testAccBlueprintRelationBackoff is the pause before retry n (1-based); a variable so the retry test is fast.
var testAccBlueprintRelationBackoff = func(attempt int) time.Duration { return time.Duration(attempt) * time.Second }

// testAccBlueprintRelationDo sends a request through the shared client and retries a rate-limited (429) or
// transient (5xx, including a failed token exchange) answer, so fixture removal survives a Port blip.
func testAccBlueprintRelationDo(ctx context.Context, c *portclient.Client, method, path string, body any) error {
	var err error
	for attempt := 1; attempt <= 6; attempt++ {
		_, err = c.Do(ctx, method, path, body)
		if err == nil || !testAccBlueprintRelationTransientPattern.MatchString(err.Error()) {
			return err
		}
		time.Sleep(testAccBlueprintRelationBackoff(attempt))
	}
	return err
}

// testAccBlueprintRelationNewFixtures creates the target blueprints first and the source last. Each has a
// t.Cleanup registered right after it is created, so the source is removed before the targets, and the same
// removal runs in CheckDestroy because terraform-plugin-testing skips it when the state is empty.
func testAccBlueprintRelationNewFixtures(t *testing.T, targets int) testAccBlueprintRelationFixtures {
	t.Helper()
	portacctest.PreCheck(t)
	c := portacctest.NewPortClient()
	fixtures := testAccBlueprintRelationFixtures{}
	for i := 0; i < targets; i++ {
		fixtures.targets = append(fixtures.targets, testAccBlueprintRelationName("target"))
		testAccBlueprintRelationCreateBlueprint(t, c, fixtures.targets[i])
	}
	fixtures.source = testAccBlueprintRelationName("source")
	testAccBlueprintRelationCreateBlueprint(t, c, fixtures.source)
	return fixtures
}

func testAccBlueprintRelationCreateBlueprint(t *testing.T, c *portclient.Client, identifier string) {
	t.Helper()
	ctx := context.Background()
	body := map[string]any{
		"identifier": identifier,
		"title":      identifier,
		"schema":     map[string]any{"properties": map[string]any{}, "required": []string{}},
	}
	if err := testAccBlueprintRelationDo(ctx, c, http.MethodPost, "/v1/blueprints", body); err != nil {
		t.Fatalf("creating blueprint %q: %v", identifier, err)
	}
	t.Cleanup(func() {
		err := testAccBlueprintRelationDo(context.Background(), c, http.MethodDelete, "/v1/blueprints/"+url.PathEscape(identifier), nil)
		if err != nil && !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("deleting blueprint %q: %v", identifier, err)
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, err := c.Do(ctx, http.MethodGet, "/v1/blueprints/"+url.PathEscape(identifier), nil)
		if err == nil {
			return
		}
		if !errors.Is(err, portclient.ErrNotFound) || time.Now().After(deadline) {
			t.Fatalf("waiting for blueprint %q to be readable: %v", identifier, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// testAccBlueprintRelationRemoveFixtures deletes the source, then the targets. Not-found is success.
func testAccBlueprintRelationRemoveFixtures(ctx context.Context, c *portclient.Client, fixtures testAccBlueprintRelationFixtures) error {
	for _, identifier := range append([]string{fixtures.source}, fixtures.targets...) {
		err := testAccBlueprintRelationDo(ctx, c, http.MethodDelete, "/v1/blueprints/"+url.PathEscape(identifier), nil)
		if err != nil && !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("removing fixture blueprint %q: %w", identifier, err)
		}
	}
	return nil
}

// testAccCheckPortBlueprintRelationGone proves every port_blueprint_relation in state is gone, through the
// production finder.
func testAccCheckPortBlueprintRelationGone() func(*terraform.State) error {
	return func(s *terraform.State) error {
		c := portacctest.NewPortClient()
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "port_blueprint_relation" {
				continue
			}
			blueprint, identifier := rs.Primary.Attributes["blueprint"], rs.Primary.Attributes["identifier"]
			_, err := c.GetBlueprintRelation(context.Background(), blueprint, identifier)
			if err == nil {
				return fmt.Errorf("port_blueprint_relation %q still exists on blueprint %q", identifier, blueprint)
			}
			if !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("checking port_blueprint_relation %q: %w", identifier, err)
			}
		}
		return nil
	}
}

func testAccCheckPortBlueprintRelationDestroy(fixtures testAccBlueprintRelationFixtures) func(*terraform.State) error {
	gone := testAccCheckPortBlueprintRelationGone()
	return func(s *terraform.State) error {
		if err := gone(s); err != nil {
			return err
		}
		return testAccBlueprintRelationRemoveFixtures(context.Background(), portacctest.NewPortClient(), fixtures)
	}
}

// testAccDeletePortBlueprintRelation removes the relation key out of band through the ticket's client.
func testAccDeletePortBlueprintRelation(t *testing.T, blueprint, identifier string) {
	t.Helper()
	if err := portacctest.NewPortClient().RemoveBlueprintRelation(context.Background(), blueprint, identifier); err != nil {
		t.Fatalf("deleting relation %q out of band: %v", identifier, err)
	}
}

// testAccWritePortBlueprintRelation writes a relation as another tool would, with a PATCH of that key only.
func testAccWritePortBlueprintRelation(t *testing.T, blueprint, identifier, target string) {
	t.Helper()
	c := portacctest.NewPortClient()
	body := portclient.BlueprintRelationPatchBody(identifier, &portclient.BlueprintRelationInput{Target: target})
	if err := testAccBlueprintRelationDo(context.Background(), c, http.MethodPatch, "/v1/blueprints/"+url.PathEscape(blueprint), body); err != nil {
		t.Fatalf("writing relation %q out of band: %v", identifier, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, err := c.GetBlueprintRelation(context.Background(), blueprint, identifier)
		if err == nil {
			return
		}
		if !errors.Is(err, portclient.ErrNotFound) || time.Now().After(deadline) {
			t.Fatalf("waiting for relation %q to be readable: %v", identifier, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func testAccBlueprintRelationExists(blueprint, identifier string) error {
	_, err := portacctest.NewPortClient().GetBlueprintRelation(context.Background(), blueprint, identifier)
	return err
}

func testAccPortBlueprintRelationConfig(blueprint, identifier, target, extra string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_relation" "test" {
  blueprint  = %q
  identifier = %q
  target     = %q
%s}
`, blueprint, identifier, target, extra)
}

func testAccPortBlueprintRelationFullConfig(blueprint, identifier, target, title, description string, many, required bool) string {
	return testAccPortBlueprintRelationConfig(blueprint, identifier, target, fmt.Sprintf(
		"  title       = %q\n  description = %q\n  many        = %t\n  required    = %t\n", title, description, many, required))
}

func testAccPortBlueprintRelationDataSourceConfig(blueprint, identifier, target string) string {
	return testAccPortBlueprintRelationFullConfig(blueprint, identifier, target, "Owner", "Who owns it", true, false) + `
data "port_blueprint_relation" "test" {
  blueprint  = port_blueprint_relation.test.blueprint
  identifier = port_blueprint_relation.test.identifier
}
`
}

func TestAccPortBlueprintRelation_basic(t *testing.T) {
	fixtures := testAccBlueprintRelationNewFixtures(t, 1)
	identifier := testAccBlueprintRelationName("owner")
	importID := fixtures.source + "," + identifier

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintRelationDestroy(fixtures),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortBlueprintRelationConfig(fixtures.source, identifier, fixtures.targets[0], ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("target"), knownvalue.StringExact(fixtures.targets[0])),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("many"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("required"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("title"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("description"), knownvalue.Null()),
					statecheck.ExpectIdentity(testAccPortBlueprintRelationResource, map[string]knownvalue.Check{
						"blueprint":  knownvalue.StringExact(fixtures.source),
						"identifier": knownvalue.StringExact(identifier),
					}),
				},
			},
			{
				ResourceName:                         testAccPortBlueprintRelationResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        importID,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				// force is a provider-only flag Port never returns, so Import cannot read it back.
				ImportStateVerifyIgnore: []string{"force"},
			},
			{
				ResourceName:    testAccPortBlueprintRelationResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   importID,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionNoop),
					},
				},
			},
			{
				ResourceName:    testAccPortBlueprintRelationResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionNoop),
					},
				},
			},
		},
	})
}

func TestAccPortBlueprintRelation_update(t *testing.T) {
	fixtures := testAccBlueprintRelationNewFixtures(t, 2)
	identifier := testAccBlueprintRelationName("owner")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintRelationDestroy(fixtures),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortBlueprintRelationFullConfig(fixtures.source, identifier, fixtures.targets[0], "Before", "Before description", true, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Port rejects many = true with required = true, so the update flips both to the other valid pair.
				Config: testAccPortBlueprintRelationFullConfig(fixtures.source, identifier, fixtures.targets[1], "After", "After description", false, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionUpdate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("target"), knownvalue.StringExact(fixtures.targets[1])),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("title"), knownvalue.StringExact("After")),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("description"), knownvalue.StringExact("After description")),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("many"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(testAccPortBlueprintRelationResource, tfjsonpath.New("required"), knownvalue.Bool(true)),
				},
			},
		},
	})
}

func TestAccPortBlueprintRelation_disappears(t *testing.T) {
	fixtures := testAccBlueprintRelationNewFixtures(t, 1)
	identifier := testAccBlueprintRelationName("owner")
	config := testAccPortBlueprintRelationConfig(fixtures.source, identifier, fixtures.targets[0], "")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintRelationDestroy(fixtures),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
				},
			},
			{
				PreConfig: func() { testAccDeletePortBlueprintRelation(t, fixtures.source, identifier) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// TestAccPortBlueprintRelation_foreignKeysPreserved: a relation another tool writes to the blueprint survives an
// update and the destroy of this resource.
func TestAccPortBlueprintRelation_foreignKeysPreserved(t *testing.T) {
	fixtures := testAccBlueprintRelationNewFixtures(t, 1)
	identifier := testAccBlueprintRelationName("owner")
	foreign := testAccBlueprintRelationName("foreign")
	t.Cleanup(func() {
		if err := testAccBlueprintRelationExists(fixtures.source, foreign); err != nil {
			t.Errorf("relation written outside Terraform did not survive destroy: %v", err)
		}
	})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintRelationGone(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortBlueprintRelationFullConfig(fixtures.source, identifier, fixtures.targets[0], "Owned", "Before", false, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
				},
			},
			{
				PreConfig: func() { testAccWritePortBlueprintRelation(t, fixtures.source, foreign, fixtures.targets[0]) },
				Config:    testAccPortBlueprintRelationFullConfig(fixtures.source, identifier, fixtures.targets[0], "Owned", "After", false, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionUpdate),
					},
				},
				Check: func(_ *terraform.State) error {
					if err := testAccBlueprintRelationExists(fixtures.source, foreign); err != nil {
						return fmt.Errorf("relation written outside Terraform was removed by the update: %w", err)
					}
					return nil
				},
			},
		},
	})
}

// TestAccPortBlueprintRelation_conflict: Create never takes over a relation key that already exists. It fails
// naming the key and the import command, and succeeds with force = true.
func TestAccPortBlueprintRelation_conflict(t *testing.T) {
	fixtures := testAccBlueprintRelationNewFixtures(t, 1)
	identifier := testAccBlueprintRelationName("owner")
	testAccWritePortBlueprintRelation(t, fixtures.source, identifier, fixtures.targets[0])

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintRelationDestroy(fixtures),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config:      testAccPortBlueprintRelationConfig(fixtures.source, identifier, fixtures.targets[0], ""),
				ExpectError: regexp.MustCompile(`(?s)already.+exists`),
			},
			{
				Config: testAccPortBlueprintRelationConfig(fixtures.source, identifier, fixtures.targets[0], "  force      = true\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// TestAccPortBlueprintRelation_destroy: destroy removes only this relation. The blueprint and a sibling relation
// written outside Terraform survive. The survival check runs in a t.Cleanup registered after
// the fixtures, so it executes before they are removed.
func TestAccPortBlueprintRelation_destroy(t *testing.T) {
	fixtures := testAccBlueprintRelationNewFixtures(t, 1)
	identifier := testAccBlueprintRelationName("owner")
	sibling := testAccBlueprintRelationName("sibling")
	testAccWritePortBlueprintRelation(t, fixtures.source, sibling, fixtures.targets[0])
	t.Cleanup(func() {
		if err := testAccBlueprintRelationExists(fixtures.source, sibling); err != nil {
			t.Errorf("sibling relation or blueprint did not survive destroy: %v", err)
		}
	})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintRelationGone(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortBlueprintRelationConfig(fixtures.source, identifier, fixtures.targets[0], ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

func TestAccPortBlueprintRelationDataSource_basic(t *testing.T) {
	fixtures := testAccBlueprintRelationNewFixtures(t, 1)
	identifier := testAccBlueprintRelationName("owner")
	const data = "data.port_blueprint_relation.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortBlueprintRelationDestroy(fixtures),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.RequireAbove(tfversion.Version1_12_0),
		},
		Steps: []resource.TestStep{
			{
				Config: testAccPortBlueprintRelationDataSourceConfig(fixtures.source, identifier, fixtures.targets[0]),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortBlueprintRelationResource, plancheck.ResourceActionCreate),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(data, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(data, tfjsonpath.New("target"), knownvalue.StringExact(fixtures.targets[0])),
					statecheck.ExpectKnownValue(data, tfjsonpath.New("title"), knownvalue.StringExact("Owner")),
					statecheck.ExpectKnownValue(data, tfjsonpath.New("many"), knownvalue.Bool(true)),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(data, "target", testAccPortBlueprintRelationResource, "target"),
					resource.TestCheckResourceAttrPair(data, "title", testAccPortBlueprintRelationResource, "title"),
					resource.TestCheckResourceAttrPair(data, "description", testAccPortBlueprintRelationResource, "description"),
					resource.TestCheckResourceAttrPair(data, "many", testAccPortBlueprintRelationResource, "many"),
					resource.TestCheckResourceAttrPair(data, "required", testAccPortBlueprintRelationResource, "required"),
				),
			},
		},
	})
}

// TestAccPortBlueprintRelation_validation has one ExpectError step per validator. The
// cases are shared with TestBlueprintRelationValidatorsRejectInvalidConfig, which proves each pattern against
// the provider's own diagnostics.
func TestAccPortBlueprintRelation_validation(t *testing.T) {
	portacctest.PreCheck(t)

	steps := make([]resource.TestStep, 0, len(blueprintRelationValidationCases))
	for _, c := range blueprintRelationValidationCases {
		values := map[string]string{"blueprint": "example-service", "identifier": "owner", "target": "example-team"}
		extra := ""
		if _, isBase := values[c.attribute]; isBase {
			values[c.attribute] = c.value
		} else {
			extra = fmt.Sprintf("  %s = %q\n", c.attribute, c.value)
		}
		steps = append(steps, resource.TestStep{
			Config:      testAccPortBlueprintRelationConfig(values["blueprint"], values["identifier"], values["target"], extra),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(c.pattern),
		})
	}
	steps = append(steps, resource.TestStep{
		Config:      testAccPortBlueprintRelationConfig("example-service", "owner", "example-team", "  many     = true\n  required = true\n"),
		PlanOnly:    true,
		ExpectError: regexp.MustCompile("Invalid Attribute Combination"),
	})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps:                    steps,
	})
}
