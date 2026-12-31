// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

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
	testAccPortAggregationPropertiesResource   = "port_aggregation_properties.test"
	testAccPortAggregationPropertiesDataSource = "data.port_aggregation_properties.test"
)

// testAccAggregationPropertiesFixtures are the blueprints a test needs: the source blueprint that holds the
// aggregation properties, a target blueprint related to it (relation parent, properties size and name), and
// one unrelated blueprint. They are created through the ticket's own client, never through port_blueprint
// . Port requires the target of an aggregation to be related to the source.
type testAccAggregationPropertiesFixtures struct {
	source    string
	target    string
	unrelated string
}

func testAccAggregationPropertiesName(kind string) string {
	return acctest.RandomWithPrefix("tf-acc-agg-" + kind)
}

var testAccAggregationPropertiesTransient = regexp.MustCompile(`HTTP (429|5[0-9][0-9])`)

// testAccAggregationPropertiesRetry runs fn and retries a rate-limited (429) or transient (5xx) answer, so a
// fixture survives a Port blip.
func testAccAggregationPropertiesRetry(fn func() error) error {
	var err error
	for attempt := 1; attempt <= 6; attempt++ {
		err = fn()
		if err == nil || !testAccAggregationPropertiesTransient.MatchString(err.Error()) {
			return err
		}
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	return err
}

// testAccAggregationPropertiesNewFixtures creates the source, then the target, relates them and waits until the
// relation reads back. One cleanup removes every aggregation key of the source first, then the target,
// then the source, so Port does not refuse the deletes.
func testAccAggregationPropertiesNewFixtures(t *testing.T) testAccAggregationPropertiesFixtures {
	t.Helper()
	portacctest.PreCheck(t)
	c := portacctest.NewPortClient()
	ctx := context.Background()
	fixtures := testAccAggregationPropertiesFixtures{
		source:    testAccAggregationPropertiesName("source"),
		target:    testAccAggregationPropertiesName("target"),
		unrelated: testAccAggregationPropertiesName("other"),
	}
	t.Cleanup(func() { testAccAggregationPropertiesRemoveFixtures(t, c, fixtures) })
	for _, identifier := range []string{fixtures.source, fixtures.target, fixtures.unrelated} {
		if err := testAccAggregationPropertiesRetry(func() error { return c.CreateBlueprint(ctx, identifier, identifier) }); err != nil {
			t.Fatalf("creating blueprint %q: %v", identifier, err)
		}
		if err := c.AggregationPropertiesFixtureWaitBlueprint(ctx, identifier, 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if err := testAccAggregationPropertiesRetry(func() error {
		return c.AggregationPropertiesFixtureRelate(ctx, fixtures.source, fixtures.target)
	}); err != nil {
		t.Fatalf("relating %q to %q: %v", fixtures.target, fixtures.source, err)
	}
	if err := c.AggregationPropertiesFixtureReady(ctx, fixtures.target, 20*time.Second); err != nil {
		t.Fatal(err)
	}
	return fixtures
}

func testAccAggregationPropertiesRemoveFixtures(t *testing.T, c *portclient.Client, fixtures testAccAggregationPropertiesFixtures) {
	t.Helper()
	ctx := context.Background()
	if stored, err := c.GetAggregationProperties(ctx, fixtures.source); err == nil && len(stored) > 0 {
		clear := map[string]*portclient.AggregationProperty{}
		for key := range stored {
			clear[key] = nil
		}
		if _, err := c.PatchAggregationProperties(ctx, fixtures.source, clear); err != nil {
			t.Errorf("clearing the aggregation properties of %q: %v", fixtures.source, err)
		}
	}
	for _, identifier := range []string{fixtures.target, fixtures.unrelated, fixtures.source} {
		if err := testAccAggregationPropertiesRetry(func() error { return c.DeleteBlueprint(ctx, identifier) }); err != nil {
			t.Errorf("deleting blueprint %q: %v", identifier, err)
		}
	}
}

// testAccWriteAggregationProperty writes a key as another tool would, with a PATCH of that key only, and waits
// until it reads back.
func testAccWriteAggregationProperty(t *testing.T, blueprint, key string, property portclient.AggregationProperty) {
	t.Helper()
	c := portacctest.NewPortClient()
	ctx := context.Background()
	if err := testAccAggregationPropertiesRetry(func() error {
		_, err := c.PatchAggregationProperties(ctx, blueprint, map[string]*portclient.AggregationProperty{key: &property})
		return err
	}); err != nil {
		t.Fatalf("writing aggregation property %q out of band: %v", key, err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		stored, err := c.GetAggregationProperties(ctx, blueprint)
		if err == nil {
			if _, ok := stored[key]; ok {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("aggregation property %q did not read back: %v", key, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// testAccRemoveAggregationProperties nulls keys out of band through the ticket's client.
func testAccRemoveAggregationProperties(t *testing.T, blueprint string, keys ...string) {
	t.Helper()
	body := map[string]*portclient.AggregationProperty{}
	for _, key := range keys {
		body[key] = nil
	}
	if err := testAccAggregationPropertiesRetry(func() error {
		_, err := portacctest.NewPortClient().PatchAggregationProperties(context.Background(), blueprint, body)
		return err
	}); err != nil {
		t.Fatalf("removing aggregation properties out of band: %v", err)
	}
}

func testAccForeignAggregationProperty(target string) portclient.AggregationProperty {
	return portclient.AggregationProperty{
		Title:           "Set elsewhere",
		Target:          target,
		CalculationSpec: portclient.AggregationCalculationSpec{Func: "count", CalculationBy: "entities"},
	}
}

// testAccCheckAggregationPropertiesStored asserts, through the ticket's client, that each listed key holds
// exactly the listed fields (no stale averageOf, query, pathFilter, icon or description from an earlier
// method) and that the absent keys are not stored. measureTimeBy is compared only when the want sets it,
// because Port fills it when it is omitted.
func testAccCheckAggregationPropertiesStored(blueprint string, want map[string]portclient.AggregationProperty, absent ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		stored, err := portacctest.NewPortClient().GetAggregationProperties(context.Background(), blueprint)
		if err != nil {
			return fmt.Errorf("reading blueprint %q: %w", blueprint, err)
		}
		for key, expected := range want {
			got, ok := stored[key]
			if !ok {
				return fmt.Errorf("aggregation property %q is not stored on %q (stored: %v)", key, blueprint, testAccAggregationPropertiesKeys(stored))
			}
			if expected.CalculationSpec.MeasureTimeBy == "" {
				got.CalculationSpec.MeasureTimeBy = ""
			}
			if !reflect.DeepEqual(testAccAggregationPropertiesWire(got), testAccAggregationPropertiesWire(expected)) {
				return fmt.Errorf("aggregation property %q stored as %s, want exactly %s",
					key, testAccAggregationPropertiesJSON(got), testAccAggregationPropertiesJSON(expected))
			}
		}
		for _, key := range absent {
			if _, ok := stored[key]; ok {
				return fmt.Errorf("aggregation property %q is still stored on %q", key, blueprint)
			}
		}
		return nil
	}
}

func testAccAggregationPropertiesKeys(stored map[string]portclient.AggregationProperty) []string {
	keys := make([]string, 0, len(stored))
	for key := range stored {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func testAccAggregationPropertiesJSON(property portclient.AggregationProperty) string {
	raw, _ := json.Marshal(property)
	return string(raw)
}

func testAccAggregationPropertiesWire(property portclient.AggregationProperty) map[string]any {
	var out map[string]any
	_ = json.Unmarshal([]byte(testAccAggregationPropertiesJSON(property)), &out)
	return out
}

// testAccCheckPortAggregationPropertiesDestroy proves the owned keys are gone and the blueprint, and every key
// listed in kept, is still there: destroy never deletes the blueprint or another writer's key.
func testAccCheckPortAggregationPropertiesDestroy(blueprint string, owned []string, kept ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		stored, err := portacctest.NewPortClient().GetAggregationProperties(context.Background(), blueprint)
		if errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("blueprint %q was deleted; destroy must only remove the owned keys", blueprint)
		}
		if err != nil {
			return fmt.Errorf("reading blueprint %q: %w", blueprint, err)
		}
		for _, key := range owned {
			if _, ok := stored[key]; ok {
				return fmt.Errorf("aggregation property %q still exists on %q after destroy", key, blueprint)
			}
		}
		for _, key := range kept {
			if _, ok := stored[key]; !ok {
				return fmt.Errorf("aggregation property %q was removed from %q: destroy must keep keys it does not own", key, blueprint)
			}
		}
		return nil
	}
}

// testAccAggregationPropertiesStringOrNull accepts a string or null: Port fills measureTimeBy for an average,
// and the provider stores whatever it returns.
type testAccAggregationPropertiesStringOrNull struct{}

func (testAccAggregationPropertiesStringOrNull) CheckValue(other any) error {
	if other == nil {
		return nil
	}
	if _, ok := other.(string); ok {
		return nil
	}
	return fmt.Errorf("expected a string or null, got %T", other)
}

func (testAccAggregationPropertiesStringOrNull) String() string { return "string or null" }

// ---- configuration ----

const (
	testAccAggMethodCount    = "{ count_entities = true }"
	testAccAggMethodDistinct = `{ count_distinct = { property = "name" } }`
	testAccAggMethodAvgDay   = `{ average_entities = { average_of = "day" } }`
	testAccAggMethodSum      = `{ aggregate_by_property = { func = "sum", property = "size" } }`
)

// testAccAggProp renders one element of properties; extra holds optional attributes, one per line.
func testAccAggProp(key, title, target, method string, extra ...string) string {
	return fmt.Sprintf("    %q = {\n      title  = %q\n      target = %q\n      method = %s\n%s    }\n",
		key, title, target, method, testAccAggIndent(extra))
}

func testAccAggIndent(lines []string) string {
	var out strings.Builder
	for _, line := range lines {
		out.WriteString("      " + line + "\n")
	}
	return out.String()
}

const testAccAggQuery = `query = jsonencode({ combinator = "and", rules = [{ property = "name", operator = "=", value = "x" }] })`

func testAccAggPathFilter(from string) string {
	return fmt.Sprintf(`path_filter = [{ path = ["parent"], from_blueprint = %q }]`, from)
}

// testAccAggregationPropertiesDataConfig is a configuration with only the data source, for a blueprint
// identifier given literally.
func testAccAggregationPropertiesDataConfig(blueprint string) string {
	return fmt.Sprintf(`
provider "port" {}

data "port_aggregation_properties" "test" {
  blueprint = %q
}
`, blueprint)
}

func testAccPortAggregationPropertiesConfig(blueprint, extra string, properties ...string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_aggregation_properties" "test" {
  blueprint = %q
%s  properties = {
%s  }
}
`, blueprint, extra, strings.Join(properties, ""))
}

func testAccPortAggregationPropertiesIdentityChecks(blueprint string) statecheck.StateCheck {
	return statecheck.ExpectIdentity(testAccPortAggregationPropertiesResource, map[string]knownvalue.Check{
		"blueprint": knownvalue.StringExact(blueprint),
	})
}

func testAccAggCountWant(title, target string) portclient.AggregationProperty {
	return portclient.AggregationProperty{Title: title, Target: target, CalculationSpec: portclient.AggregationCalculationSpec{Func: "count", CalculationBy: "entities"}}
}

func testAccAggSumWant(title, target, function string) portclient.AggregationProperty {
	return portclient.AggregationProperty{Title: title, Target: target, CalculationSpec: portclient.AggregationCalculationSpec{Func: function, CalculationBy: "property", Property: "size"}}
}

func testAccAggQueryWant() json.RawMessage {
	return json.RawMessage(`{"combinator":"and","rules":[{"operator":"=","property":"name","value":"x"}]}`)
}

func testAccAggPathFilterWant(from string) []portclient.AggregationPathFilter {
	return []portclient.AggregationPathFilter{{Path: []string{"parent"}, FromBlueprint: &from}}
}

// ---- tests ----

func TestAccPortAggregationProperties_basic(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	keys := []string{"total", "average", "sum"}
	config := testAccPortAggregationPropertiesConfig(fixtures.source, "",
		testAccAggProp("total", "Total", fixtures.target, testAccAggMethodCount),
		testAccAggProp("average", "Average", fixtures.target, testAccAggMethodAvgDay),
		testAccAggProp("sum", "Sum", fixtures.target, testAccAggMethodSum, testAccAggQuery, testAccAggPathFilter(fixtures.target)),
	)
	averagePath := tfjsonpath.New("properties").AtMapKey("average").AtMapKey("method").AtMapKey("average_entities").AtMapKey("measure_time_by")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, keys),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortAggregationPropertiesResource, averagePath, testAccAggregationPropertiesStringOrNull{}),
					statecheck.ExpectKnownValue(testAccPortAggregationPropertiesResource, tfjsonpath.New("properties").AtMapKey("total").AtMapKey("icon"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccPortAggregationPropertiesResource, tfjsonpath.New("properties").AtMapKey("sum").AtMapKey("method").AtMapKey("aggregate_by_property").AtMapKey("func"), knownvalue.StringExact("sum")),
					testAccPortAggregationPropertiesIdentityChecks(fixtures.source),
				},
				Check: testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{
					"total": testAccAggCountWant("Total", fixtures.target),
					"average": {Title: "Average", Target: fixtures.target, CalculationSpec: portclient.AggregationCalculationSpec{
						Func: "average", CalculationBy: "entities", AverageOf: "day"}},
					"sum": func() portclient.AggregationProperty {
						p := testAccAggSumWant("Sum", fixtures.target, "sum")
						p.Query = testAccAggQueryWant()
						p.PathFilter = testAccAggPathFilterWant(fixtures.target)
						return p
					}(),
				}),
			},
			{
				ResourceName:                         testAccPortAggregationPropertiesResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        fixtures.source,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "blueprint",
				// force is a provider-only flag Port never returns, so Import cannot read it back.
				ImportStateVerifyIgnore: []string{"force"},
			},
			{
				ResourceName:    testAccPortAggregationPropertiesResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   fixtures.source,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionNoop),
					},
				},
			},
			{
				ResourceName:    testAccPortAggregationPropertiesResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionNoop),
					},
				},
			},
		},
	})
}

func TestAccPortAggregationProperties_update(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	target := fixtures.target
	allKeys := []string{"ka", "kb", "kc", "kmin", "kmax", "kavg"}

	richA := func(title string) string {
		return testAccAggProp("ka", title, target, testAccAggMethodCount,
			`icon = "Metric"`, `description = "Counts the children"`, testAccAggQuery, testAccAggPathFilter(target))
	}
	kb := testAccAggProp("kb", "B", target, `{ average_by_property = { property = "size", average_of = "week", measure_time_by = "$updatedAt" } }`)

	richWant := func(title string) portclient.AggregationProperty {
		icon, description := "Metric", "Counts the children"
		p := testAccAggCountWant(title, target)
		p.Icon, p.Description = &icon, &description
		p.Query = testAccAggQueryWant()
		p.PathFilter = testAccAggPathFilterWant(target)
		return p
	}
	kbWant := portclient.AggregationProperty{Title: "B", Target: target, CalculationSpec: portclient.AggregationCalculationSpec{
		Func: "average", CalculationBy: "property", Property: "size", AverageOf: "week", MeasureTimeBy: "$updatedAt"}}
	kcWant := portclient.AggregationProperty{Title: "C", Target: target, CalculationSpec: portclient.AggregationCalculationSpec{
		Func: "countDistinct", CalculationBy: "entities", Property: "name"}}

	step := func(config string, action plancheck.ResourceActionType, check resource.TestCheckFunc) resource.TestStep {
		return resource.TestStep{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, action)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: check,
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, allKeys),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			// 1: two keys; A carries every optional field.
			step(testAccPortAggregationPropertiesConfig(fixtures.source, "", richA("A"), kb), plancheck.ResourceActionCreate,
				testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{"ka": richWant("A"), "kb": kbWant})),
			// 2: a title change on A.
			step(testAccPortAggregationPropertiesConfig(fixtures.source, "", richA("A renamed"), kb), plancheck.ResourceActionUpdate,
				testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{"ka": richWant("A renamed"), "kb": kbWant})),
			// 3: A switches method, C is added with count_distinct, B is removed.
			step(testAccPortAggregationPropertiesConfig(fixtures.source, "",
				testAccAggProp("ka", "A renamed", target, `{ aggregate_by_property = { func = "median", property = "size" } }`,
					`icon = "Metric"`, `description = "Counts the children"`, testAccAggQuery, testAccAggPathFilter(target)),
				testAccAggProp("kc", "C", target, testAccAggMethodDistinct),
			), plancheck.ResourceActionUpdate,
				testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{
					"ka": func() portclient.AggregationProperty {
						p := richWant("A renamed")
						p.CalculationSpec = portclient.AggregationCalculationSpec{Func: "median", CalculationBy: "property", Property: "size"}
						return p
					}(),
					"kc": kcWant,
				}, "kb")),
			// 4: A loses icon, description, query and path_filter.
			step(testAccPortAggregationPropertiesConfig(fixtures.source, "",
				testAccAggProp("ka", "A renamed", target, `{ aggregate_by_property = { func = "median", property = "size" } }`),
				testAccAggProp("kc", "C", target, testAccAggMethodDistinct),
			), plancheck.ResourceActionUpdate,
				testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{
					"ka": testAccAggSumWant("A renamed", target, "median"),
					"kc": kcWant,
				})),
			// 5: min, max and an average with measure_time_by.
			step(testAccPortAggregationPropertiesConfig(fixtures.source, "",
				testAccAggProp("kmin", "Min", target, `{ aggregate_by_property = { func = "min", property = "size" } }`),
				testAccAggProp("kmax", "Max", target, `{ aggregate_by_property = { func = "max", property = "size" } }`),
				testAccAggProp("kavg", "Avg", target, `{ average_entities = { average_of = "month", measure_time_by = "$updatedAt" } }`),
			), plancheck.ResourceActionUpdate,
				testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{
					"kmin": testAccAggSumWant("Min", target, "min"),
					"kmax": testAccAggSumWant("Max", target, "max"),
					"kavg": {Title: "Avg", Target: target, CalculationSpec: portclient.AggregationCalculationSpec{
						Func: "average", CalculationBy: "entities", AverageOf: "month", MeasureTimeBy: "$updatedAt"}},
				}, "ka", "kc")),
		},
	})
}

func TestAccPortAggregationProperties_disappears(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	config := testAccPortAggregationPropertiesConfig(fixtures.source, "",
		testAccAggProp("total", "Total", fixtures.target, testAccAggMethodCount),
		testAccAggProp("sum", "Sum", fixtures.target, testAccAggMethodSum),
	)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, []string{"total", "sum"}),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Every owned key is removed out of band: the refresh drops the resource, the apply restores it.
				PreConfig: func() { testAccRemoveAggregationProperties(t, fixtures.source, "total", "sum") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{
					"total": testAccAggCountWant("Total", fixtures.target),
					"sum":   testAccAggSumWant("Sum", fixtures.target, "sum"),
				}),
			},
		},
	})
}

// TestAccPortAggregationProperties_disappearsBlueprint: the source blueprint is deleted out of band. The
// resource leaves state with a warning (the plan wants to create it again) and destroy succeeds.
func TestAccPortAggregationProperties_disappearsBlueprint(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	config := testAccPortAggregationPropertiesConfig(fixtures.source, "", testAccAggProp("total", "Total", fixtures.target, testAccAggMethodCount))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() {
					c := portacctest.NewPortClient()
					testAccRemoveAggregationProperties(t, fixtures.source, "total")
					if err := testAccAggregationPropertiesRetry(func() error { return c.DeleteBlueprint(context.Background(), fixtures.source) }); err != nil {
						t.Fatalf("deleting the source blueprint out of band: %v", err)
					}
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccPortAggregationProperties_foreignKeysPreserved(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	testAccWriteAggregationProperty(t, fixtures.source, "foreign", testAccForeignAggregationProperty(fixtures.target))
	foreign := map[string]portclient.AggregationProperty{"foreign": testAccForeignAggregationProperty(fixtures.target)}
	withForeign := func(want map[string]portclient.AggregationProperty) map[string]portclient.AggregationProperty {
		for key, value := range foreign {
			want[key] = value
		}
		return want
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, []string{"owned"}, "foreign"),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccPortAggregationPropertiesConfig(fixtures.source, "", testAccAggProp("owned", "Owned", fixtures.target, testAccAggMethodCount)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
				},
				Check: testAccCheckAggregationPropertiesStored(fixtures.source, withForeign(map[string]portclient.AggregationProperty{
					"owned": testAccAggCountWant("Owned", fixtures.target),
				})),
			},
			{
				Config: testAccPortAggregationPropertiesConfig(fixtures.source, "", testAccAggProp("owned", "Owned renamed", fixtures.target, testAccAggMethodCount)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionUpdate)},
				},
				Check: testAccCheckAggregationPropertiesStored(fixtures.source, withForeign(map[string]portclient.AggregationProperty{
					"owned": testAccAggCountWant("Owned renamed", fixtures.target),
				})),
			},
		},
	})
}

func TestAccPortAggregationProperties_conflict(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	testAccWriteAggregationProperty(t, fixtures.source, "existing", testAccForeignAggregationProperty(fixtures.target))
	property := testAccAggProp("existing", "Existing", fixtures.target, testAccAggMethodCount)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, []string{"existing"}),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config:      testAccPortAggregationPropertiesConfig(fixtures.source, "", property),
				ExpectError: regexp.MustCompile(`(?s)already\s+exists.*terraform\s+import\s+port_aggregation_properties`),
			},
			{
				Config: testAccPortAggregationPropertiesConfig(fixtures.source, "  force     = true\n", property),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccCheckAggregationPropertiesStored(fixtures.source, map[string]portclient.AggregationProperty{
					"existing": testAccAggCountWant("Existing", fixtures.target),
				}),
			},
		},
	})
}

func TestAccPortAggregationProperties_destroy(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	testAccWriteAggregationProperty(t, fixtures.source, "sibling", testAccForeignAggregationProperty(fixtures.target))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, []string{"owned"}, "sibling"),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccPortAggregationPropertiesConfig(fixtures.source, "", testAccAggProp("owned", "Owned", fixtures.target, testAccAggMethodCount)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccPortAggregationPropertiesDataSource_basic(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)
	testAccWriteAggregationProperty(t, fixtures.source, "foreign", testAccForeignAggregationProperty(fixtures.target))
	config := testAccPortAggregationPropertiesConfig(fixtures.source, "",
		testAccAggProp("owned", "Owned", fixtures.target, testAccAggMethodAvgDay)) + `
data "port_aggregation_properties" "test" {
  blueprint = port_aggregation_properties.test.blueprint
}
`
	ownedTitle := tfjsonpath.New("properties").AtMapKey("owned").AtMapKey("title")
	foreignTitle := tfjsonpath.New("properties").AtMapKey("foreign").AtMapKey("title")
	ownedMethod := tfjsonpath.New("properties").AtMapKey("owned").AtMapKey("method").AtMapKey("average_entities").AtMapKey("average_of")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, []string{"owned"}, "foreign"),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortAggregationPropertiesResource, plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortAggregationPropertiesDataSource, ownedTitle, knownvalue.StringExact("Owned")),
					statecheck.ExpectKnownValue(testAccPortAggregationPropertiesDataSource, ownedMethod, knownvalue.StringExact("day")),
					statecheck.ExpectKnownValue(testAccPortAggregationPropertiesDataSource, foreignTitle, knownvalue.StringExact("Set elsewhere")),
					statecheck.CompareValuePairs(testAccPortAggregationPropertiesResource, tfjsonpath.New("properties").AtMapKey("owned"),
						testAccPortAggregationPropertiesDataSource, tfjsonpath.New("properties").AtMapKey("owned"), compare.ValuesSame()),
				},
			},
			{
				Config:      testAccAggregationPropertiesDataConfig(testAccAggregationPropertiesName("missing")),
				ExpectError: regexp.MustCompile(`(?s)was\s+not\s+found`),
			},
			{
				Config:      testAccAggregationPropertiesDataConfig(fixtures.unrelated),
				ExpectError: regexp.MustCompile(`(?s)has\s+no\s+aggregation\s+properties`),
			},
		},
	})
}

// TestAccPortAggregationProperties_unrelatedTarget: Port rejects a target that is not related to the source
// blueprint, and the provider shows Port's message. The check depends on another blueprint, so it can
// only happen at apply.
func TestAccPortAggregationProperties_unrelatedTarget(t *testing.T) {
	fixtures := testAccAggregationPropertiesNewFixtures(t)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortAggregationPropertiesDestroy(fixtures.source, []string{"total"}),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config:      testAccPortAggregationPropertiesConfig(fixtures.source, "", testAccAggProp("total", "Total", fixtures.unrelated, testAccAggMethodCount)),
				ExpectError: regexp.MustCompile(`(?is)related`),
			},
		},
	})
}

// TestAccPortAggregationProperties_validation: every plan-time rule fails at plan with its own message. The
// steps need no Port objects, so they use literal identifiers.
func TestAccPortAggregationProperties_validation(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	good := func(extra ...string) string {
		return testAccAggProp("k", "K", "child", testAccAggMethodCount, extra...)
	}
	cases := []struct {
		name       string
		config     string
		expectErr  string
		blueprint  string
		properties []string
	}{
		{"empty properties", "", `(?s)map\s+must\s+contain\s+at\s+least\s+1`, "svc", nil},
		{"invalid key", "", `(?s)Invalid\s+aggregation\s+property\s+key`, "svc", []string{testAccAggProp("a b", "K", "child", testAccAggMethodCount)}},
		{"title too long", "", `(?s)character\s+count\s+must\s+be\s+between\s+1\s+and\s+100`, "svc", []string{testAccAggProp("k", long(101), "child", testAccAggMethodCount)}},
		{"no method", "", `(?s)No\s+attribute\s+specified\s+when\s+one`, "svc", []string{testAccAggProp("k", "K", "child", "{}")}},
		{"two methods", "", `(?s)2\s+attributes\s+specified\s+when\s+one`, "svc", []string{testAccAggProp("k", "K", "child", `{ count_entities = true, count_distinct = { property = "name" } }`)}},
		{"count_entities false", "", `(?s)count_entities\s+=\s+true`, "svc", []string{testAccAggProp("k", "K", "child", "{ count_entities = false }")}},
		{"average_of year", "", `(?s)value\s+must\s+be\s+one\s+of`, "svc", []string{testAccAggProp("k", "K", "child", `{ average_entities = { average_of = "year" } }`)}},
		{"func avg", "", `(?s)value\s+must\s+be\s+one\s+of`, "svc", []string{testAccAggProp("k", "K", "child", `{ aggregate_by_property = { func = "avg", property = "size" } }`)}},
		{"two path_filter items", "", `(?s)at\s+most\s+1\s+elements`, "svc", []string{good(`path_filter = [{ path = ["a"] }, { path = ["b"] }]`)}},
		{"empty path", "", `(?s)path\s+list\s+must\s+contain\s+at\s+least\s+1`, "svc", []string{good(`path_filter = [{ path = [] }]`)}},
		{"query not an object", "", `(?s)must\s+be\s+a\s+JSON\s+object`, "svc", []string{good(`query = "[1]"`)}},
		{"invalid blueprint", "", `(?s)blueprint\s+identifier\s+must\s+not\s+be`, "..", []string{good()}},
		{"invalid target", "", `(?s)blueprint\s+identifier\s+may\s+contain\s+only`, "svc", []string{testAccAggProp("k", "K", "a b", testAccAggMethodCount)}},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{
			Config:      testAccPortAggregationPropertiesConfig(tc.blueprint, tc.config, tc.properties...),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.expectErr),
		})
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    steps,
	})
}
