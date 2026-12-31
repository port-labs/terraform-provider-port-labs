// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	testAccSearchAddress = "data.port_search.test"

	// testAccSearchPolls and testAccSearchPollInterval bound the wait for Port's search index.
	testAccSearchPolls        = 30
	testAccSearchPollInterval = 2 * time.Second
)

// testAccSearchFixture names the blueprint and the two entities one test creates through Port's API.
type testAccSearchFixture struct {
	blueprint string
	idA, idB  string
	nameA     string
	nameB     string
}

func testAccSearchNewFixture() testAccSearchFixture {
	blueprint := acctest.RandomWithPrefix("tf-acc-search")
	return testAccSearchFixture{
		blueprint: blueprint,
		idA:       blueprint + "-ent-a",
		idB:       blueprint + "-ent-b",
		nameA:     "Alpha " + blueprint,
		nameB:     "Beta " + blueprint,
	}
}

func (f testAccSearchFixture) rules() string {
	return fmt.Sprintf(`[{"property":"$blueprint","operator":"=","value":%q}]`, f.blueprint)
}

// testAccSearchSetup creates the fixture through the ticket's own client and waits until it is searchable. Every
// object registers its removal right after it is created (entities are removed before the blueprint).
func testAccSearchSetup(t *testing.T, f testAccSearchFixture) {
	t.Helper()
	ctx := context.Background()
	c := portacctest.NewPortClient()

	blueprint := map[string]any{
		"identifier": f.blueprint,
		"title":      f.blueprint,
		"schema": map[string]any{
			"properties": map[string]any{"name": map[string]any{"type": "string", "title": "Name"}},
		},
	}
	if _, err := c.Do(ctx, http.MethodPost, "/v1/blueprints", blueprint); err != nil {
		t.Fatalf("creating blueprint %q: %v", f.blueprint, err)
	}
	t.Cleanup(func() {
		if _, err := c.Do(context.Background(), http.MethodDelete, "/v1/blueprints/"+url.PathEscape(f.blueprint), nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("deleting blueprint %q: %v", f.blueprint, err)
		}
	})

	for _, entity := range []struct{ id, name string }{{f.idA, f.nameA}, {f.idB, f.nameB}} {
		body := map[string]any{
			"identifier": entity.id,
			"title":      entity.name,
			"properties": map[string]any{"name": entity.name},
		}
		if _, err := c.Do(ctx, http.MethodPost, "/v1/blueprints/"+url.PathEscape(f.blueprint)+"/entities", body); err != nil {
			t.Fatalf("creating entity %q: %v", entity.id, err)
		}
		id := entity.id
		t.Cleanup(func() {
			path := "/v1/blueprints/" + url.PathEscape(f.blueprint) + "/entities/" + url.PathEscape(id)
			if _, err := c.Do(context.Background(), http.MethodDelete, path, nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
				t.Errorf("deleting entity %q: %v", id, err)
			}
		})
	}

	testAccSearchWaitVisible(t, c, f)
}

// testAccSearchWaitVisible polls the search route until both entities are returned. A route that Port answers
// as missing or unsupported fails the test with the G1 message, so the work item can return to Triage.
func testAccSearchWaitVisible(t *testing.T, c *portclient.Client, f testAccSearchFixture) {
	t.Helper()
	var last string
	for poll := 0; poll < testAccSearchPolls; poll++ {
		resp, err := c.SearchEntities(context.Background(), portclient.SearchEntitiesRequest{
			Combinator: "and",
			Rules:      json.RawMessage(f.rules()),
		})
		var apiErr *portclient.SearchAPIError
		switch {
		case errors.As(err, &apiErr) && testAccSearchRouteMissing(apiErr):
			t.Fatalf("G1: POST /v1/entities/search not supported live: %d %s %s", apiErr.StatusCode, apiErr.Message, apiErr.TraceID)
		case err != nil:
			last = err.Error()
		case resp.Entities != nil:
			seen := map[string]bool{}
			for _, entity := range *resp.Entities {
				var identifier string
				_ = json.Unmarshal(entity.Identifier, &identifier)
				seen[identifier] = true
			}
			if seen[f.idA] && seen[f.idB] {
				return
			}
			last = fmt.Sprintf("%d entities visible", len(*resp.Entities))
		}
		time.Sleep(testAccSearchPollInterval)
	}
	t.Fatalf("G6: entities of blueprint %q were not searchable after %d polls (%s)", f.blueprint, testAccSearchPolls, last)
}

func testAccSearchRouteMissing(e *portclient.SearchAPIError) bool {
	if e.StatusCode == http.StatusGone || e.StatusCode == http.StatusMethodNotAllowed || e.StatusCode == http.StatusNotImplemented {
		return true
	}
	message := strings.ToLower(e.Message)
	return e.StatusCode == http.StatusNotFound || strings.Contains(message, "not supported") || strings.Contains(message, "unsupported")
}

func testAccSearchConfig(blueprint string, extraRules ...string) string {
	rules := []string{fmt.Sprintf(`{ property = "$blueprint", operator = "=", value = %q }`, blueprint)}
	rules = append(rules, extraRules...)
	return fmt.Sprintf(`
provider "port" {}

data "port_search" "test" {
  combinator = "and"
  rules      = jsonencode([%s])
}
`, strings.Join(rules, ", "))
}

// testAccSearchValidationConfig builds a configuration from raw HCL expressions for the validation steps.
func testAccSearchValidationConfig(combinator, rules, extra string) string {
	return fmt.Sprintf(`
provider "port" {}

data "port_search" "test" {
  combinator = %s
  rules      = %s
%s}
`, combinator, rules, extra)
}

// testAccSearchBlueprintCheck passes when every entity's blueprint is the fixture blueprint or null, and logs which
// (G4: whether Port's response carries the blueprint).
type testAccSearchBlueprintCheck struct {
	t         *testing.T
	blueprint string
}

func (c testAccSearchBlueprintCheck) CheckState(_ context.Context, req statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	for _, r := range req.State.Values.RootModule.Resources {
		if r.Address != testAccSearchAddress {
			continue
		}
		entities, _ := r.AttributeValues["entities"].([]any)
		for i, e := range entities {
			entity, _ := e.(map[string]any)
			switch value := entity["blueprint"].(type) {
			case nil:
				c.t.Logf("G4: entities[%d].blueprint is null (Port's response omits it)", i)
			case string:
				if value != c.blueprint {
					resp.Error = fmt.Errorf("entities[%d].blueprint = %q, want %q or null", i, value, c.blueprint)
					return
				}
				c.t.Logf("G4: entities[%d].blueprint is set", i)
			default:
				resp.Error = fmt.Errorf("entities[%d].blueprint has unexpected type %T", i, value)
				return
			}
		}
		return
	}
	resp.Error = fmt.Errorf("%s not found in state", testAccSearchAddress)
}

func TestAccPortSearch_basic(t *testing.T) {
	fixture := testAccSearchNewFixture()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			testAccSearchSetup(t, fixture)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccSearchConfig(fixture.blueprint),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities"), knownvalue.ListSizeExact(2)),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortSearchDataSource_basic(t *testing.T) {
	fixture := testAccSearchNewFixture()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			testAccSearchSetup(t, fixture)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccSearchConfig(fixture.blueprint),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities"), knownvalue.ListSizeExact(2)),
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities").AtSliceIndex(0).AtMapKey("identifier"), knownvalue.StringExact(fixture.idA)),
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities").AtSliceIndex(1).AtMapKey("identifier"), knownvalue.StringExact(fixture.idB)),
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities").AtSliceIndex(0).AtMapKey("title"), knownvalue.StringExact(fixture.nameA)),
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities").AtSliceIndex(1).AtMapKey("title"), knownvalue.StringExact(fixture.nameB)),
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities").AtSliceIndex(0).AtMapKey("properties"),
						knownvalue.StringExact(fmt.Sprintf(`{"name":%q}`, fixture.nameA))),
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities").AtSliceIndex(1).AtMapKey("properties"),
						knownvalue.StringExact(fmt.Sprintf(`{"name":%q}`, fixture.nameB))),
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("matching_blueprints"),
						knownvalue.ListPartial(map[int]knownvalue.Check{0: knownvalue.StringExact(fixture.blueprint)})),
					testAccSearchBlueprintCheck{t: t, blueprint: fixture.blueprint},
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortSearchDataSource_noMatch(t *testing.T) {
	fixture := testAccSearchNewFixture()
	absent := acctest.RandomWithPrefix("tf-acc-search-absent")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			testAccSearchSetup(t, fixture)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccSearchConfig(fixture.blueprint, fmt.Sprintf(`{ property = "$identifier", operator = "=", value = %q }`, absent)),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccSearchAddress, tfjsonpath.New("entities"), knownvalue.ListSizeExact(0)),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortSearchDataSource_validation(t *testing.T) {
	validRules := `jsonencode([{ property = "$blueprint", operator = "=", value = "service" }])`
	steps := []struct {
		name   string
		config string
		expect string
	}{
		{"combinator", testAccSearchValidationConfig(`"xor"`, validRules, ""), `(?s)must\s+be\s+one\s+of`},
		{"rules not json", testAccSearchValidationConfig(`"and"`, `"not json"`, ""), `(?s)Invalid\s+JSON\s+String\s+Value`},
		{"rules not an array", testAccSearchValidationConfig(`"and"`, `"{}"`, ""), `(?s)rules\s+must\s+be\s+a\s+JSON\s+array`},
		{"unknown operator", testAccSearchValidationConfig(`"and"`, `jsonencode([{ property = "a", operator = "like", value = "b" }])`, ""), `(?s)unknown\s+operator`},
		{"missing key", testAccSearchValidationConfig(`"and"`, `jsonencode([{ property = "a", operator = "=" }])`, ""), `(?s)missing\s+required\s+key`},
		{"extra key", testAccSearchValidationConfig(`"and"`, `jsonencode([{ property = "a", operator = "=", value = "b", extra = 1 }])`, ""), `(?s)unexpected\s+key`},
		{"bad nested group", testAccSearchValidationConfig(`"and"`, `jsonencode([{ combinator = "xor", rules = [] }])`, ""), `(?s)combinator\s+must\s+be`},
		{"empty include", testAccSearchValidationConfig(`"and"`, validRules, "  include = []\n"), `(?s)at\s+least\s+1`},
		{"empty exclude element", testAccSearchValidationConfig(`"and"`, validRules, `  exclude = [""]`+"\n"), `(?s)at\s+least\s+1`},
	}

	var testSteps []resource.TestStep
	for _, s := range steps {
		testSteps = append(testSteps, resource.TestStep{
			Config:      s.config,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(s.expect),
		})
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps:                    testSteps,
	})
}
