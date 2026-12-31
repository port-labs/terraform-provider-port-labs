// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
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

// Acceptance tests of port_scorecard_group. They run only on CodeBuild (TF_ACC=1) against a live Port organization
// that has scorecard groups enabled. Fixtures go through the ticket's own API client (portclient), never through other
// port_* resources.

const scorecardGroupAccResource = "port_scorecard_group.test"

// testAccScorecardGroupPreCheck fails, never skips, when the organization cannot list scorecard groups: enabling
// groups is an irreversible organization-wide admin step that Terraform and the tests never perform.
func testAccScorecardGroupPreCheck(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// The list is built from the groups and their member scorecards, so while another test creates or deletes a
	// group it can answer 404 "Entity with identifier <blueprint>_<group> was not found". Retry before concluding
	// that groups are not enabled.
	var raw []byte
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		raw, err = portacctest.NewPortClient().Do(ctx, http.MethodGet, "/v1/scorecard-groups", nil)
		if err == nil || ctx.Err() != nil {
			break
		}
		time.Sleep(3 * time.Second)
	}
	if err != nil {
		t.Fatalf("GET /v1/scorecard-groups failed (%v). The test organization must have scorecard groups enabled: an organization admin runs POST /v1/scorecards/enable-groups once (irreversible), then re-run the tests", err)
	}
	t.Logf("GET /v1/scorecard-groups answered 2xx (%d bytes): scorecard groups are enabled", len(raw))
}

func testAccScorecardGroupPreChecks(t *testing.T) func() {
	return func() {
		portacctest.PreCheck(t)
		testAccScorecardGroupPreCheck(t)
	}
}

// ---- fixtures ----

// testAccScorecardGroupFixtures are the disposable blueprints (and anything else a test adds) of one test.
type testAccScorecardGroupFixtures struct {
	BlueprintA string
	BlueprintB string

	mu       sync.Mutex
	groups   []string
	cleanups []func(ctx context.Context)
	setups   []func(t *testing.T)
	done     bool
}

func testAccScorecardGroupDo(ctx context.Context, method, path string, body any) ([]byte, error) {
	return portacctest.NewPortClient().Do(ctx, method, path, body)
}

func testAccScorecardGroupMustDo(t *testing.T, method, path string, body any) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	raw, err := testAccScorecardGroupDo(ctx, method, path, body)
	if err != nil {
		t.Fatalf("fixture call %s %s failed: %v", method, path, err)
	}
	return raw
}

func testAccScorecardGroupBlueprintBody(identifier string) map[string]any {
	return map[string]any{
		"identifier": identifier,
		"title":      identifier,
		"icon":       "Microservice",
		"schema": map[string]any{
			"properties": map[string]any{
				"environment": map[string]any{"type": "string", "title": "Environment"},
			},
			"required": []string{},
		},
		"mirrorProperties":      map[string]any{},
		"calculationProperties": map[string]any{},
		"relations":             map[string]any{},
	}
}

// testAccScorecardGroupNewFixtures names two catalog blueprints. Nothing is created before the PreCheck of the test
// runs (preCheck), so a run without TF_ACC never calls Port.
func testAccScorecardGroupNewFixtures() *testAccScorecardGroupFixtures {
	suffix := acctest.RandInt()
	return &testAccScorecardGroupFixtures{
		BlueprintA: fmt.Sprintf("tf-acc-sg-%d-a", suffix),
		BlueprintB: fmt.Sprintf("tf-acc-sg-%d-b", suffix),
	}
}

// onSetup registers extra fixture creation that runs after the blueprints exist.
func (fx *testAccScorecardGroupFixtures) onSetup(f func(t *testing.T)) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	fx.setups = append(fx.setups, f)
}

// preCheck is the PreCheck of a test: the shared acceptance pre-check, the scorecard group pre-check, then the
// fixtures. Each created fixture gets its cleanup at once.
func (fx *testAccScorecardGroupFixtures) preCheck(t *testing.T) func() {
	return func() {
		portacctest.PreCheck(t)
		testAccScorecardGroupPreCheck(t)
		t.Cleanup(fx.remove)
		for _, identifier := range []string{fx.BlueprintA, fx.BlueprintB} {
			testAccScorecardGroupMustDo(t, http.MethodPost, "/v1/blueprints", testAccScorecardGroupBlueprintBody(identifier))
			fx.addCleanup(func(ctx context.Context) {
				_, _ = testAccScorecardGroupDo(ctx, http.MethodDelete, "/v1/blueprints/"+url.PathEscape(identifier), nil)
			})
			testAccScorecardGroupWaitFor(t, "/v1/blueprints/"+url.PathEscape(identifier))
		}
		fx.mu.Lock()
		setups := append([]func(t *testing.T){}, fx.setups...)
		fx.mu.Unlock()
		for _, setup := range setups {
			setup(t)
		}
	}
}

// testAccScorecardGroupWaitFor polls a GET until it answers 2xx, so a test never races the creation of a fixture.
func testAccScorecardGroupWaitFor(t *testing.T, path string) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 30; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_, lastErr = testAccScorecardGroupDo(ctx, http.MethodGet, path, nil)
		cancel()
		if lastErr == nil {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("fixture %s was not readable: %v", path, lastErr)
}

// testAccScorecardGroupResolveTeamEntity polls the _team entities until one titled with the team name exists and
// returns its identifier.
func testAccScorecardGroupResolveTeamEntity(t *testing.T, teamName string) string {
	t.Helper()
	query := map[string]any{
		"query": map[string]any{
			"combinator": "and",
			"rules":      []any{map[string]any{"property": "$title", "operator": "=", "value": teamName}},
		},
		"include": []string{"$identifier", "$title"},
	}
	var lastErr error
	for attempt := 0; attempt < 30; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		raw, err := testAccScorecardGroupDo(ctx, http.MethodPost, "/v1/blueprints/_team/entities/search", query)
		cancel()
		if err == nil {
			var out struct {
				Entities []struct {
					Identifier string `json:"identifier"`
				} `json:"entities"`
			}
			if err = json.Unmarshal(raw, &out); err == nil && len(out.Entities) == 1 {
				return out.Entities[0].Identifier
			}
			if err == nil {
				err = fmt.Errorf("found %d _team entities titled %q", len(out.Entities), teamName)
			}
		}
		lastErr = err
		time.Sleep(time.Second)
	}
	t.Fatalf("the _team entity of team %q was not found: %v", teamName, lastErr)
	return ""
}

func (fx *testAccScorecardGroupFixtures) addCleanup(f func(ctx context.Context)) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	fx.cleanups = append(fx.cleanups, f)
}

// track registers a group identifier that the test creates out of band, so cleanup removes it.
func (fx *testAccScorecardGroupFixtures) track(identifier string) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	fx.groups = append(fx.groups, identifier)
}

// remove deletes groups created out of band and every fixture, newest first. 404 answers are ignored.
func (fx *testAccScorecardGroupFixtures) remove() {
	fx.mu.Lock()
	if fx.done {
		fx.mu.Unlock()
		return
	}
	fx.done = true
	groups := append([]string(nil), fx.groups...)
	cleanups := append([]func(context.Context){}, fx.cleanups...)
	fx.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, identifier := range groups {
		_ = portacctest.NewPortClient().DeleteScorecardGroup(ctx, identifier)
	}
	for i := len(cleanups) - 1; i >= 0; i-- {
		cleanups[i](ctx)
	}
}

// testAccCheckScorecardGroupDestroy expects every port_scorecard_group of the state to be gone from Port, then
// removes the fixtures of the test.
func testAccCheckScorecardGroupDestroy(fx *testAccScorecardGroupFixtures) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		defer fx.remove()
		ctx := context.Background()
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "port_scorecard_group" {
				continue
			}
			identifier := rs.Primary.Attributes["identifier"]
			_, err := portacctest.NewPortClient().GetScorecardGroup(ctx, identifier)
			if err == nil {
				return fmt.Errorf("port_scorecard_group %q still exists in Port", identifier)
			}
			if !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("checking port_scorecard_group %q: %w", identifier, err)
			}
		}
		return nil
	}
}

func testAccScorecardGroupImportID(resourceName string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource %s not found in the state", resourceName)
		}
		return rs.Primary.Attributes["identifier"], nil
	}
}

// ---- configuration builders ----

func testAccScorecardGroupConfig(identifier, title string, attributes ...string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_scorecard_group" "test" {
  identifier = %q
  title      = %q
%s
}
`, identifier, title, strings.Join(attributes, "\n"))
}

func testAccScorecardGroupLevelsHCL(levels ...string) string {
	if len(levels) == 0 {
		levels = []string{"Basic", "blue", "Gold", "gold"}
	}
	var items []string
	for i := 0; i+1 < len(levels); i += 2 {
		items = append(items, fmt.Sprintf("{ title = %q, color = %q }", levels[i], levels[i+1]))
	}
	return "  levels = [" + strings.Join(items, ", ") + "]"
}

func testAccScorecardGroupBlueprintsHCL(blueprints ...string) string {
	quoted := make([]string, 0, len(blueprints))
	for _, blueprint := range blueprints {
		quoted = append(quoted, fmt.Sprintf("%q", blueprint))
	}
	return "  blueprints = [" + strings.Join(quoted, ", ") + "]"
}

// testAccScorecardGroupConditionHCL is a jsonencode condition on the fixture property "environment".
func testAccScorecardGroupConditionHCL(operator, value string) string {
	if value == "" {
		return fmt.Sprintf(`jsonencode({ property = "environment", operator = %q })`, operator)
	}
	return fmt.Sprintf(`jsonencode({ property = "environment", operator = %q, value = %q })`, operator, value)
}

func testAccScorecardGroupRuleHCL(identifier, level, condition string, extra ...string) string {
	return fmt.Sprintf(`{
      identifier = %q
      title      = "Rule %s"
      level      = %q
      query      = { combinator = "and", conditions = [%s] }
%s
    }`, identifier, identifier, level, condition, strings.Join(extra, "\n"))
}

func testAccScorecardGroupRulesHCL(rules ...string) string {
	return "  rules = [\n    " + strings.Join(rules, ",\n    ") + ",\n  ]"
}

func testAccScorecardGroupFilterHCL(condition string) string {
	return fmt.Sprintf(`{ combinator = "and", conditions = [%s] }`, condition)
}

func testAccScorecardGroupFiltersHCL(entries ...string) string {
	return "  filters = {\n    " + strings.Join(entries, "\n    ") + "\n  }"
}

func testAccScorecardGroupSharedAttributes(fx *testAccScorecardGroupFixtures, extra ...string) []string {
	attributes := []string{
		testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB),
		testAccScorecardGroupRulesHCL(testAccScorecardGroupRuleHCL("has-environment", "Gold", testAccScorecardGroupConditionHCL("isNotEmpty", ""))),
	}
	return append(attributes, extra...)
}

func testAccScorecardGroupPerBlueprintAttributes(fx *testAccScorecardGroupFixtures, memberA, memberB string) []string {
	return []string{fmt.Sprintf("  scorecards = {\n    %q = %s\n    %q = %s\n  }", fx.BlueprintA, memberA, fx.BlueprintB, memberB)}
}

func testAccScorecardGroupMemberHCL(filter string, rules ...string) string {
	filterLine := ""
	if filter != "" {
		filterLine = "\n      filter = " + filter
	}
	return fmt.Sprintf("{%s\n      rules = [\n        %s,\n      ]\n    }", filterLine, strings.Join(rules, ",\n        "))
}

// ---- Port reads through the ticket's client ----

func testAccScorecardGroupCheckPort(identifier string, check func(group *portclient.ScorecardGroup) error) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		result, err := portacctest.NewPortClient().GetScorecardGroup(ctx, identifier)
		if err != nil {
			return fmt.Errorf("reading scorecard group %q: %w", identifier, err)
		}
		if result.Group == nil {
			return fmt.Errorf("scorecard group %q was disbanded", identifier)
		}
		return check(result.Group)
	}
}

// testAccScorecardGroupRuleIdentifiers returns the rule identifiers Port stores, sorted: Port does not keep the order
// in which the rules were sent, and rules are a set, so tests compare them as a set.
func testAccScorecardGroupRuleIdentifiers(group *portclient.ScorecardGroup) []string {
	return testAccScorecardGroupSortedRuleIdentifiers(group.Rules)
}

func testAccScorecardGroupSortedRuleIdentifiers(rules []portclient.ScorecardGroupRule) []string {
	var out []string
	for _, rule := range rules {
		out = append(out, rule.Identifier)
	}
	sort.Strings(out)
	return out
}

// testAccScorecardGroupLevelTitles returns the level titles in the order Port returns them (the level ladder).
func testAccScorecardGroupLevelTitles(group *portclient.ScorecardGroup) []string {
	var out []string
	for _, level := range group.Levels {
		out = append(out, level.Title)
	}
	return out
}

// testAccScorecardGroupLogPortOrder logs the order in which Port returns the rules (shared and per member) and the
// levels, so Test can record it (ledger G8, G8.b). It asserts nothing about the rule order.
func testAccScorecardGroupLogPortOrder(t *testing.T, identifier string) resource.TestCheckFunc {
	return testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
		var shared []string
		for _, rule := range group.Rules {
			shared = append(shared, rule.Identifier)
		}
		t.Logf("Port order of shared rules of %s: %v; levels: %v", identifier, shared, testAccScorecardGroupLevelTitles(group))
		for blueprint, member := range group.Scorecards {
			if member == nil {
				continue
			}
			var ids []string
			for _, rule := range member.Rules {
				ids = append(ids, rule.Identifier)
			}
			t.Logf("Port order of the rules of member %s: %v", blueprint, ids)
		}
		return nil
	})
}

func testAccScorecardGroupMemberBlueprints(group *portclient.ScorecardGroup) []string {
	out := append([]string(nil), group.Blueprints...)
	for blueprint := range group.Scorecards {
		out = append(out, blueprint)
	}
	sort.Strings(out)
	return out
}

func testAccScorecardGroupExpectList(what string, got []string, want ...string) error {
	if strings.Join(got, ",") != strings.Join(want, ",") {
		return fmt.Errorf("%s = %v, want %v", what, got, want)
	}
	return nil
}

func testAccScorecardGroupMemberExists(blueprint, groupIdentifier string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	path := fmt.Sprintf("/v1/blueprints/%s/scorecards/%s", url.PathEscape(blueprint), url.PathEscape(blueprint+"_"+groupIdentifier))
	if _, err := testAccScorecardGroupDo(ctx, http.MethodGet, path, nil); err != nil {
		return fmt.Errorf("member scorecard %s_%s of %s: %w", blueprint, groupIdentifier, blueprint, err)
	}
	return nil
}

func testAccScorecardGroupStandaloneExists(blueprint, scorecard string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	path := fmt.Sprintf("/v1/blueprints/%s/scorecards/%s", url.PathEscape(blueprint), url.PathEscape(scorecard))
	_, err := testAccScorecardGroupDo(ctx, http.MethodGet, path, nil)
	if errors.Is(err, portclient.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func testAccScorecardGroupLogGroup(t *testing.T, identifier string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		raw, err := testAccScorecardGroupDo(ctx, http.MethodGet, "/v1/scorecard-groups/"+url.PathEscape(identifier), nil)
		if err != nil {
			return err
		}
		t.Logf("GET /v1/scorecard-groups/%s -> %s", identifier, raw)
		return nil
	}
}

func testAccScorecardGroupBody(identifier, title string, fx *testAccScorecardGroupFixtures, blueprints ...string) map[string]any {
	rule := map[string]any{
		"identifier": "has-environment", "title": "Rule has-environment", "level": "Gold",
		"query": map[string]any{"combinator": "and", "conditions": []any{map[string]any{"property": "environment", "operator": "isNotEmpty"}}},
	}
	if len(blueprints) == 0 {
		blueprints = []string{fx.BlueprintA}
	}
	return map[string]any{
		"identifier": identifier, "title": title,
		"levels":     []any{map[string]any{"title": "Basic", "color": "blue"}, map[string]any{"title": "Gold", "color": "gold"}},
		"blueprints": blueprints,
		"rules":      []any{rule},
	}
}

// ---- tests ----

func TestAccPortScorecardGroup_basic(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	filter := testAccScorecardGroupFiltersHCL(fmt.Sprintf("%q = %s", fx.BlueprintA, testAccScorecardGroupFilterHCL(testAccScorecardGroupConditionHCL("isNotEmpty", ""))))
	config := testAccScorecardGroupConfig(identifier, "ACC basic", testAccScorecardGroupSharedAttributes(fx, filter)...)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(scorecardGroupAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("title"), knownvalue.StringExact("ACC basic")),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("blueprints"), knownvalue.SetExact([]knownvalue.Check{
						knownvalue.StringExact(fx.BlueprintA), knownvalue.StringExact(fx.BlueprintB),
					})),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("rules"), knownvalue.SetSizeExact(1)),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("levels"), knownvalue.NotNull()),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccScorecardGroupLogGroup(t, identifier),
					testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
						if err := testAccScorecardGroupExpectList("blueprints", testAccScorecardGroupMemberBlueprints(group), fx.BlueprintA, fx.BlueprintB); err != nil {
							return err
						}
						for _, blueprint := range []string{fx.BlueprintA, fx.BlueprintB} {
							if err := testAccScorecardGroupMemberExists(blueprint, identifier); err != nil {
								return err
							}
						}
						return nil
					}),
				),
			},
			{
				ResourceName:                         scorecardGroupAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateIdFunc:                    testAccScorecardGroupImportID(scorecardGroupAccResource),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				Config:            config,
				ResourceName:      scorecardGroupAccResource,
				ImportState:       true,
				ImportStateKind:   resource.ImportBlockWithID,
				ImportStateIdFunc: testAccScorecardGroupImportID(scorecardGroupAccResource),
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				Config:          config,
				ResourceName:    scorecardGroupAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortScorecardGroup_update(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	envRule := func(id, level, operator, value string) string {
		return testAccScorecardGroupRuleHCL(id, level, testAccScorecardGroupConditionHCL(operator, value))
	}
	// rule-two has two conditions in every step (G8.b proves whether Port keeps their order and adds no keys).
	ruleTwo := func(level string) string {
		return testAccScorecardGroupRuleHCL("rule-two", level,
			testAccScorecardGroupConditionHCL("=", "production")+", "+testAccScorecardGroupConditionHCL("isNotEmpty", ""))
	}
	filterFor := func(operator, value string) string {
		return testAccScorecardGroupFiltersHCL(fmt.Sprintf("%q = %s", fx.BlueprintA, testAccScorecardGroupFilterHCL(testAccScorecardGroupConditionHCL(operator, value))))
	}
	blueprints := testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB)

	step1 := testAccScorecardGroupConfig(identifier, "ACC update one", testAccScorecardGroupLevelsHCL(), blueprints,
		testAccScorecardGroupRulesHCL(envRule("rule-one", "Gold", "isNotEmpty", ""), ruleTwo("Gold")),
		filterFor("isNotEmpty", ""))
	step2 := testAccScorecardGroupConfig(identifier, "ACC update two", testAccScorecardGroupLevelsHCL("Starter", "green", "Premium", "purple"), blueprints,
		testAccScorecardGroupRulesHCL(envRule("rule-one", "Premium", "=", "staging"), ruleTwo("Premium"), envRule("rule-three", "Premium", "isNotEmpty", "")),
		filterFor("=", "production"))
	step3 := testAccScorecardGroupConfig(identifier, "ACC update two", testAccScorecardGroupLevelsHCL("Starter", "green", "Premium", "purple"), blueprints,
		testAccScorecardGroupRulesHCL(envRule("rule-one", "Premium", "=", "staging"), ruleTwo("Premium"), envRule("rule-three", "Premium", "isNotEmpty", "")))
	// Step 4 lists the rules of step 3 in another order: neither the order of step 3 nor sorted. Rules are a set (plan
	// D24), so the plan is empty and Terraform sends nothing.
	step4 := testAccScorecardGroupConfig(identifier, "ACC update two", testAccScorecardGroupLevelsHCL("Starter", "green", "Premium", "purple"), blueprints,
		testAccScorecardGroupRulesHCL(envRule("rule-three", "Premium", "isNotEmpty", ""), envRule("rule-one", "Premium", "=", "staging"), ruleTwo("Premium")))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: step1,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccScorecardGroupLogPortOrder(t, identifier),
					testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
						if err := testAccScorecardGroupExpectList("levels", testAccScorecardGroupLevelTitles(group), "Basic", "Gold"); err != nil {
							return err
						}
						return testAccScorecardGroupExpectList("rules", testAccScorecardGroupRuleIdentifiers(group), "rule-one", "rule-two")
					}),
				),
			},
			{
				Config: step2,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("title"), knownvalue.StringExact("ACC update two")),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("rules"), knownvalue.SetSizeExact(3)),
				},
				Check: resource.ComposeAggregateTestCheckFunc(testAccScorecardGroupLogPortOrder(t, identifier), testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
					if group.Title != "ACC update two" {
						return fmt.Errorf("title = %q", group.Title)
					}
					var levels []string
					for _, level := range group.Levels {
						levels = append(levels, level.Title+":"+level.Color)
					}
					// Levels are the ladder: Port must return them in the configured order.
					if err := testAccScorecardGroupExpectList("levels", levels, "Starter:green", "Premium:purple"); err != nil {
						return err
					}
					if filter := group.Filters[fx.BlueprintA]; filter == nil || len(filter.Conditions) != 1 || !strings.Contains(string(filter.Conditions[0]), "production") {
						return fmt.Errorf("filter of %s = %+v", fx.BlueprintA, filter)
					}
					return testAccScorecardGroupExpectList("rules", testAccScorecardGroupRuleIdentifiers(group), "rule-one", "rule-three", "rule-two")
				})),
			},
			{
				Config: step3,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("filters"), knownvalue.Null()),
				},
				Check: testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
					if len(group.Filters) != 0 {
						return fmt.Errorf("Port still has filters: %+v", group.Filters)
					}
					return nil
				}),
			},
			{
				Config: step4,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("rules"), knownvalue.SetSizeExact(3)),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccScorecardGroupLogPortOrder(t, identifier),
					testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
						return testAccScorecardGroupExpectList("rules", testAccScorecardGroupRuleIdentifiers(group), "rule-one", "rule-three", "rule-two")
					}),
				),
			},
			// Step 5 (Review F-2): import of the three-rule group, whatever order Port answers with.
			{
				ResourceName:                         scorecardGroupAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateIdFunc:                    testAccScorecardGroupImportID(scorecardGroupAccResource),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			// Step 6 (Review F-2): the import block plans no change for the same configuration.
			{
				Config:            step4,
				ResourceName:      scorecardGroupAccResource,
				ImportState:       true,
				ImportStateKind:   resource.ImportBlockWithID,
				ImportStateIdFunc: testAccScorecardGroupImportID(scorecardGroupAccResource),
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortScorecardGroup_disappears(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	config := testAccScorecardGroupConfig(identifier, "ACC disappears", append([]string{testAccScorecardGroupLevelsHCL()}, testAccScorecardGroupSharedAttributes(fx)...)...)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate)},
				},
			},
			{
				PreConfig: func() {
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					defer cancel()
					if err := portacctest.NewPortClient().DeleteScorecardGroup(ctx, identifier); err != nil {
						t.Fatalf("deleting scorecard group %q out of band: %v", identifier, err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortScorecardGroup_validation(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccScorecardGroupValidationSteps(identifier, fx),
	})
}

func testAccScorecardGroupValidationSteps(identifier string, fx *testAccScorecardGroupFixtures) []resource.TestStep {
	shared := testAccScorecardGroupSharedAttributes(fx)
	rule := func(id, level, condition string) string {
		return testAccScorecardGroupRulesHCL(testAccScorecardGroupRuleHCL(id, level, condition))
	}
	envCondition := testAccScorecardGroupConditionHCL("isNotEmpty", "")
	member := testAccScorecardGroupMemberHCL("", testAccScorecardGroupRuleHCL("has-environment", "Basic", envCondition))
	filter := testAccScorecardGroupFiltersHCL(fmt.Sprintf("%q = %s", fx.BlueprintA, testAccScorecardGroupFilterHCL(envCondition)))
	otherFilter := testAccScorecardGroupFiltersHCL(fmt.Sprintf("%q = %s", fx.BlueprintA+"-missing", testAccScorecardGroupFilterHCL(envCondition)))
	levels := testAccScorecardGroupLevelsHCL()
	build := func(id string, attributes ...string) string {
		return testAccScorecardGroupConfig(id, "ACC validation", attributes...)
	}
	with := func(extra ...string) string {
		return build(identifier, append(append([]string{levels}, shared...), extra...)...)
	}

	return []resource.TestStep{
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Exactly one of these attributes must be configured`),
			Config: with(testAccScorecardGroupPerBlueprintAttributes(fx, member, member)...)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Exactly one of these attributes must be configured`),
			Config: build(identifier)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)cannot be configured together`),
			Config: build(identifier, append(testAccScorecardGroupPerBlueprintAttributes(fx, member, member), filter)...)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)must be configured together`),
			Config: build(identifier, testAccScorecardGroupBlueprintsHCL(fx.BlueprintA))},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Filter for a blueprint that is not in the group`),
			Config: with(otherFilter)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)value must be none of`),
			Config: build("..", append([]string{levels}, shared...)...)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)must contain only letters, digits`),
			Config: build("a b", append([]string{levels}, shared...)...)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)string length must be between 1 and 100`),
			Config: build(strings.Repeat("a", 101), append([]string{levels}, shared...)...)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)value must be one of`),
			Config: build(identifier, append([]string{testAccScorecardGroupLevelsHCL("Basic", "blurple")}, shared...)...)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Duplicate rule identifier`),
			Config: build(identifier, levels, testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB),
				testAccScorecardGroupRulesHCL(testAccScorecardGroupRuleHCL("dup", "Basic", envCondition), testAccScorecardGroupRuleHCL("dup", "Gold", envCondition)))},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Duplicate level title`),
			Config: build(identifier, append([]string{testAccScorecardGroupLevelsHCL("Basic", "blue", "Basic", "gold")}, shared...)...)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Unknown level`),
			Config: build(identifier, levels, testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB), rule("has-environment", "Platinum", envCondition))},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)must contain only letters, digits`),
			Config: build(identifier, levels, testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB), rule("a.b", "Basic", envCondition))},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)operator isEmpty takes no value`),
			Config: build(identifier, levels, testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB),
				rule("has-environment", "Basic", `jsonencode({ property = "environment", operator = "isEmpty", value = 1 })`))},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Invalid JSON String Value`),
			Config: build(identifier, levels, testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB), rule("has-environment", "Basic", `"not json"`))},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Invalid JSON object`),
			Config: with(`  group_properties = jsonencode([1])`)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Key managed by Port`),
			Config: with(`  scorecard_relations = jsonencode({ group = "x" })`)},
		{PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)value must be none of`),
			Config: with(`  convert_from_scorecard = ".."`)},
	}
}

func TestAccPortScorecardGroup_perBlueprint(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	ruleOne := testAccScorecardGroupRuleHCL("rule-one", "Gold", testAccScorecardGroupConditionHCL("isNotEmpty", ""))
	ruleTwo := testAccScorecardGroupRuleHCL("rule-two", "Gold", testAccScorecardGroupConditionHCL("=", "production"))
	ruleThree := testAccScorecardGroupRuleHCL("rule-three", "Gold", testAccScorecardGroupConditionHCL("=", "staging"))
	ruleFour := testAccScorecardGroupRuleHCL("rule-four", "Gold", testAccScorecardGroupConditionHCL("isNotEmpty", ""))
	memberFilter := testAccScorecardGroupFilterHCL(testAccScorecardGroupConditionHCL("isNotEmpty", ""))

	different := testAccScorecardGroupConfig(identifier, "ACC per blueprint", append([]string{testAccScorecardGroupLevelsHCL()},
		testAccScorecardGroupPerBlueprintAttributes(fx,
			testAccScorecardGroupMemberHCL(memberFilter, ruleTwo, ruleOne), testAccScorecardGroupMemberHCL("", ruleFour, ruleThree))...)...)
	equal := testAccScorecardGroupConfig(identifier, "ACC per blueprint", append([]string{testAccScorecardGroupLevelsHCL()},
		testAccScorecardGroupPerBlueprintAttributes(fx, testAccScorecardGroupMemberHCL("", ruleTwo, ruleOne), testAccScorecardGroupMemberHCL("", ruleOne, ruleTwo))...)...)
	shared := testAccScorecardGroupConfig(identifier, "ACC per blueprint", testAccScorecardGroupLevelsHCL(),
		testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB), testAccScorecardGroupRulesHCL(ruleTwo, ruleOne))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: different,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("scorecards"), knownvalue.MapSizeExact(2)),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("blueprints"), knownvalue.Null()),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("rules"), knownvalue.Null()),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccScorecardGroupLogPortOrder(t, identifier),
					testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
						if len(group.Scorecards) != 2 {
							return fmt.Errorf("want one scorecard per blueprint, got %d", len(group.Scorecards))
						}
						// Each member's rules are compared as a set: Port does not keep their order.
						for blueprint, want := range map[string][]string{fx.BlueprintA: {"rule-one", "rule-two"}, fx.BlueprintB: {"rule-four", "rule-three"}} {
							member := group.Scorecards[blueprint]
							if member == nil {
								return fmt.Errorf("member of %s is missing", blueprint)
							}
							if err := testAccScorecardGroupExpectList("rules of "+blueprint, testAccScorecardGroupSortedRuleIdentifiers(member.Rules), want...); err != nil {
								return err
							}
						}
						return nil
					}),
				),
			},
			{
				ResourceName:                         scorecardGroupAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateIdFunc:                    testAccScorecardGroupImportID(scorecardGroupAccResource),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				Config: equal,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("scorecards"), knownvalue.MapSizeExact(2)),
				},
			},
			{
				Config: shared,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("scorecards"), knownvalue.Null()),
					statecheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("blueprints"), knownvalue.SetSizeExact(2)),
				},
			},
		},
	})
}

func TestAccPortScorecardGroup_import(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	extras := testAccScorecardGroupNewCustomFixtures(fx)
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	fx.track(identifier)

	// V-A6: the group is created out of band with two keys in groupProperties, two in its rule's properties and a
	// scorecard property SP on its member scorecards that the configuration never sets. The configuration of step 1
	// equals Port for the maps it sets, so the import plan is Noop (a map it omits is left as Port holds it); step 2
	// drops one key of each map it sets and must clear it in Port, while SP is kept (plan G5.c, Review F-3, O2).
	groupProperties := func(keys ...string) string {
		items := make([]string, 0, len(keys))
		for _, key := range keys {
			items = append(items, fmt.Sprintf("%s = %q", key, map[string]string{extras.Property: "one", extras.SecondProperty: "two"}[key]))
		}
		return "  group_properties = jsonencode({ " + strings.Join(items, ", ") + " })"
	}
	rules := func(keys ...string) string {
		items := make([]string, 0, len(keys))
		for _, key := range keys {
			items = append(items, fmt.Sprintf("%s = %q", key, map[string]string{extras.RuleProperty: "x", extras.RuleProperty2: "y"}[key]))
		}
		extra := "      properties = jsonencode({ " + strings.Join(items, ", ") + " })"
		return testAccScorecardGroupRulesHCL(testAccScorecardGroupRuleHCL("has-environment", "Gold", testAccScorecardGroupConditionHCL("isNotEmpty", ""), extra))
	}
	body := func(attributes ...string) string {
		return testAccScorecardGroupConfig(identifier, "ACC import", append([]string{
			testAccScorecardGroupLevelsHCL(), testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB),
		}, attributes...)...)
	}
	importBlock := fmt.Sprintf(`
import {
  to = port_scorecard_group.test
  identity = {
    identifier = %q
  }
}
`, identifier)
	both := importBlock + body(rules(extras.RuleProperty, extras.RuleProperty2), groupProperties(extras.Property, extras.SecondProperty))
	reduced := body(rules(extras.RuleProperty), groupProperties(extras.Property))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					defer cancel()
					group := testAccScorecardGroupBody(identifier, "ACC import", fx, fx.BlueprintA, fx.BlueprintB)
					group["groupProperties"] = map[string]any{extras.Property: "one", extras.SecondProperty: "two"}
					group["scorecardProperties"] = map[string]any{extras.Property: "keep"}
					group["rules"].([]any)[0].(map[string]any)["properties"] = map[string]any{extras.RuleProperty: "x", extras.RuleProperty2: "y"}
					if _, err := portacctest.NewPortClient().CreateScorecardGroup(ctx, group); err != nil {
						t.Fatalf("creating scorecard group %q out of band: %v", identifier, err)
					}
				},
				Config: both,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionNoop)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(scorecardGroupAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
				},
			},
			{
				// The import block is gone (the resource is managed now); the configuration drops one key of each map.
				Config: reduced,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
					testAccScorecardGroupLogMaps(t, "import step 2", group)
					if value, ok := group.GroupProperties[extras.SecondProperty]; ok && string(value) != "null" {
						return fmt.Errorf("groupProperties[%s] = %s, want it cleared", extras.SecondProperty, value)
					}
					if value, ok := group.GroupProperties[extras.Property]; !ok || string(value) != `"one"` {
						return fmt.Errorf("groupProperties[%s] = %s, want the key that stays configured to be kept", extras.Property, value)
					}
					if value, ok := group.ScorecardProperties[extras.Property]; !ok || string(value) != `"keep"` {
						return fmt.Errorf("scorecardProperties[%s] = %s, want the map the configuration never sets to be kept", extras.Property, value)
					}
					return testAccScorecardGroupCheckRuleProperties(group, "has-environment", extras.RuleProperty, extras.RuleProperty2, `"x"`)
				}),
			},
		},
	})
}

// TestAccPortScorecardGroup_importUnconfiguredKey is V-A14 (P5, SoW Rev3 A15, A17, ledger G5.d): the group is created
// out of band with two keys in groupProperties, two in its rule's properties and a scorecard property SP that the
// configuration never sets. The configuration sets one key of each of the two maps it owns. Import stores every key,
// so the first plan shows the other key of each owned map as removed and the first apply clears it in Port; the
// configured keys stay, and SP, in a map the configuration does not set, is kept. A custom key stands in for $team,
// which the test organisation's _scorecard_group cannot hold (Port 404, no _owning_teams relation); the code path is
// the same.
func TestAccPortScorecardGroup_importUnconfiguredKey(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	extras := testAccScorecardGroupNewCustomFixtures(fx)
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	fx.track(identifier)

	groupProperties := fmt.Sprintf("jsonencode({ %s = %q })", extras.Property, "one")
	ruleProperties := fmt.Sprintf("      properties = jsonencode({ %s = %q })", extras.RuleProperty, "x")
	rules := testAccScorecardGroupRulesHCL(testAccScorecardGroupRuleHCL("has-environment", "Gold", testAccScorecardGroupConditionHCL("isNotEmpty", ""), ruleProperties))
	config := fmt.Sprintf(`
import {
  to = port_scorecard_group.test
  identity = {
    identifier = %q
  }
}
`, identifier) + testAccScorecardGroupConfig(identifier, "ACC import unconfigured", testAccScorecardGroupLevelsHCL(),
		testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB), rules, "  group_properties = "+groupProperties)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					defer cancel()
					group := testAccScorecardGroupBody(identifier, "ACC import unconfigured", fx, fx.BlueprintA, fx.BlueprintB)
					group["groupProperties"] = map[string]any{extras.Property: "one", extras.SecondProperty: "two"}
					group["scorecardProperties"] = map[string]any{extras.Property: "keep"}
					group["rules"].([]any)[0].(map[string]any)["properties"] = map[string]any{extras.RuleProperty: "x", extras.RuleProperty2: "y"}
					if _, err := portacctest.NewPortClient().CreateScorecardGroup(ctx, group); err != nil {
						t.Fatalf("creating scorecard group %q out of band: %v", identifier, err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate),
						// The planned value is the configuration: the second key is shown removed, never hidden.
						plancheck.ExpectKnownValue(scorecardGroupAccResource, tfjsonpath.New("group_properties"),
							knownvalue.StringExact(fmt.Sprintf(`{"%s":"one"}`, extras.Property))),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(scorecardGroupAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
				},
				Check: testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
					testAccScorecardGroupLogMaps(t, "import unconfigured key", group)
					if value, ok := group.ScorecardProperties[extras.Property]; !ok || string(value) != `"keep"` {
						return fmt.Errorf("scorecardProperties[%s] = %s, want the map the configuration never sets to be kept", extras.Property, value)
					}
					if value, ok := group.GroupProperties[extras.SecondProperty]; ok && string(value) != "null" {
						return fmt.Errorf("groupProperties[%s] = %s, want the imported key that the configuration omits to be cleared", extras.SecondProperty, value)
					}
					if value, ok := group.GroupProperties[extras.Property]; !ok || string(value) != `"one"` {
						return fmt.Errorf("groupProperties[%s] = %s, want the configured key to be kept", extras.Property, value)
					}
					return testAccScorecardGroupCheckRuleProperties(group, "has-environment", extras.RuleProperty, extras.RuleProperty2, `"x"`)
				}),
			},
		},
	})
}

// testAccScorecardGroupCheckRuleProperties checks the properties of one rule in Port: the cleared key is absent or
// null and the kept key still holds its value.
func testAccScorecardGroupCheckRuleProperties(group *portclient.ScorecardGroup, identifier, kept, cleared, keptValue string) error {
	for _, rule := range group.Rules {
		if rule.Identifier != identifier {
			continue
		}
		if value, ok := rule.Properties[cleared]; ok && string(value) != "null" {
			return fmt.Errorf("rule %s properties[%s] = %s, want it cleared", identifier, cleared, value)
		}
		if value, ok := rule.Properties[kept]; !ok || string(value) != keptValue {
			return fmt.Errorf("rule %s properties[%s] = %s, want %s kept", identifier, kept, value, keptValue)
		}
		return nil
	}
	return fmt.Errorf("rule %s is not in the group: %v", identifier, testAccScorecardGroupRuleIdentifiers(group))
}

// testAccScorecardGroupRemovesKeyCheck is a plan check for V-A7: the planned change of the resource removes one key
// from one of the six JSON maps. The change's Before holds the key and its After equals the configured JSON without it.
type testAccScorecardGroupRemovesKeyCheck struct {
	address   string
	attribute string // the JSON map attribute: group_properties, ..., or properties / relations of a rule
	rule      string // the identifier of the rule when the map is a rule's, empty for a top-level map
	key       string
	want      string // the configured JSON the planned map must equal
}

// testAccScorecardGroupPlanRemovesKey returns the plan check of V-A7 for one key.
func testAccScorecardGroupPlanRemovesKey(address, attribute, rule, key string, want map[string]any) plancheck.PlanCheck {
	raw, err := json.Marshal(want)
	if err != nil {
		panic(err)
	}
	return testAccScorecardGroupRemovesKeyCheck{address: address, attribute: attribute, rule: rule, key: key, want: string(raw)}
}

func (c testAccScorecardGroupRemovesKeyCheck) value(object map[string]any) (map[string]any, error) {
	holder := object
	if c.rule != "" {
		holder = nil
		rules, _ := object["rules"].([]any)
		for _, item := range rules {
			if rule, ok := item.(map[string]any); ok && rule["identifier"] == c.rule {
				holder = rule
			}
		}
		if holder == nil {
			return nil, fmt.Errorf("rule %q is not in %v", c.rule, object["rules"])
		}
	}
	text, ok := holder[c.attribute].(string)
	if !ok {
		return nil, fmt.Errorf("%s is %v, want a JSON string", c.attribute, holder[c.attribute])
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return nil, fmt.Errorf("%s is not a JSON object: %w", c.attribute, err)
	}
	return out, nil
}

func (c testAccScorecardGroupRemovesKeyCheck) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	for _, change := range req.Plan.ResourceChanges {
		if change.Address != c.address || change.Change == nil {
			continue
		}
		beforeObject, _ := change.Change.Before.(map[string]any)
		afterObject, _ := change.Change.After.(map[string]any)
		before, err := c.value(beforeObject)
		if err != nil {
			resp.Error = fmt.Errorf("before: %w", err)
			return
		}
		after, err := c.value(afterObject)
		if err != nil {
			resp.Error = fmt.Errorf("after: %w", err)
			return
		}
		if _, ok := before[c.key]; !ok {
			resp.Error = fmt.Errorf("the prior %s lacks %s, so the plan cannot remove it: %v", c.attribute, c.key, before)
			return
		}
		var want map[string]any
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			resp.Error = err
			return
		}
		if _, ok := after[c.key]; ok || !reflect.DeepEqual(after, want) {
			resp.Error = fmt.Errorf("the planned %s is %v, want exactly the configuration %s (%s shown removed)", c.attribute, after, c.want, c.key)
		}
		return
	}
	resp.Error = fmt.Errorf("the plan has no change for %s", c.address)
}

// testAccScorecardGroupOutOfBand writes keys into the maps of a group through the API, the way another tool does: the
// group is read, the keys are merged into the six maps of the shared shape and the whole definition is sent again.
// Values are JSON text. ruleProperties go to the rule has-environment.
func testAccScorecardGroupOutOfBand(t *testing.T, identifier string, groupProperties, groupRelations, ruleProperties map[string]string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := portacctest.NewPortClient()
	result, err := c.GetScorecardGroup(ctx, identifier)
	if err != nil || result.Group == nil {
		t.Fatalf("reading scorecard group %q: %v", identifier, err)
	}
	group := result.Group
	merge := func(existing map[string]json.RawMessage, add map[string]string) map[string]json.RawMessage {
		for key, value := range add {
			existing = mergeScorecardGroupAccValues(existing, key, value)
		}
		return existing
	}
	rules := make([]portclient.ScorecardGroupRule, 0, len(group.Rules))
	for _, rule := range group.Rules {
		if rule.Identifier == "has-environment" {
			rule.Properties = merge(rule.Properties, ruleProperties)
		}
		rules = append(rules, rule)
	}
	body := map[string]any{
		"identifier": group.Identifier, "title": group.Title, "levels": group.Levels,
		"blueprints": group.Blueprints, "rules": rules,
		"groupProperties":     merge(group.GroupProperties, groupProperties),
		"scorecardProperties": group.ScorecardProperties,
		"scorecardRelations":  group.ScorecardRelations,
		"groupRelations":      merge(group.GroupRelations, groupRelations),
	}
	if _, err := c.PutScorecardGroup(ctx, identifier, body); err != nil {
		t.Fatalf("writing keys out of band: %v", err)
	}
	t.Logf("wrote out of band: groupProperties %v, groupRelations %v, rule properties %v", groupProperties, groupRelations, ruleProperties)
}

// testAccScorecardGroupMapHolds reports whether a map of Port holds a key with a value (not absent, null or empty).
func testAccScorecardGroupMapHolds(m map[string]json.RawMessage, key string) bool {
	value, ok := m[key]
	switch strings.TrimSpace(string(value)) {
	case "null", "[]", "{}", "":
		return false
	}
	return ok
}

// testAccScorecardGroupRuleMaps returns the properties and relations Port holds for the rule has-environment.
func testAccScorecardGroupRuleMaps(group *portclient.ScorecardGroup) (properties, relations map[string]json.RawMessage) {
	for _, rule := range group.Rules {
		if rule.Identifier == "has-environment" {
			return rule.Properties, rule.Relations
		}
	}
	return nil, nil
}

// testAccScorecardGroupExpectKeys fails unless every held key is held and every cleared key is cleared.
func testAccScorecardGroupExpectKeys(where string, m map[string]json.RawMessage, held, cleared []string) error {
	for _, key := range held {
		if !testAccScorecardGroupMapHolds(m, key) {
			return fmt.Errorf("%s: Port does not hold %s, want it kept: %s", where, key, testAccScorecardGroupRawMap(m))
		}
	}
	for _, key := range cleared {
		if testAccScorecardGroupMapHolds(m, key) {
			return fmt.Errorf("%s: Port still holds %s = %s, want it cleared", where, key, m[key])
		}
	}
	return nil
}

func testAccScorecardGroupRawMap(m map[string]json.RawMessage) string {
	raw, _ := json.Marshal(m)
	return string(raw)
}

// testAccScorecardGroupLogMaps logs the six maps as Port holds them, for the ledger evidence of G5.b and G5.e.
func testAccScorecardGroupLogMaps(t *testing.T, step string, group *portclient.ScorecardGroup) {
	t.Helper()
	ruleProperties, ruleRelations := testAccScorecardGroupRuleMaps(group)
	t.Logf("%s: Port holds groupProperties=%s scorecardProperties=%s groupRelations=%s scorecardRelations=%s rule properties=%s rule relations=%s",
		step, testAccScorecardGroupRawMap(group.GroupProperties), testAccScorecardGroupRawMap(group.ScorecardProperties),
		testAccScorecardGroupRawMap(group.GroupRelations), testAccScorecardGroupRawMap(group.ScorecardRelations),
		testAccScorecardGroupRawMap(ruleProperties), testAccScorecardGroupRawMap(ruleRelations))
}

// TestAccPortScorecardGroup_customValues is V-A7 (P5, SoW Rev3 A7, A16, A17, ledger G5, G5.b, G5.e). The six JSON maps
// follow the ownership rule: a map the configuration sets is owned whole, so a key it does not set is shown in the plan
// as removed and removed by the apply; a map it does not set is left as Port holds it.
//
// Names: the group maps use properties GP1, GP2, X and relations GR, XR on _scorecard_group; the scorecard maps use SP
// and SR on _scorecard; the rule maps use RP, RP2, RPX and RR on _rule. X, XR and RPX are the keys another tool writes.
func TestAccPortScorecardGroup_customValues(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	extras := testAccScorecardGroupNewCustomFixtures(fx)
	gp1, gp2, x := extras.Property, extras.SecondProperty, extras.ExtraProperty
	gr, xr := extras.Relation, extras.ExtraRelation
	sp, sr := extras.Property, extras.Relation
	rp, rp2, rpx, rr := extras.RuleProperty, extras.RuleProperty2, extras.RuleExtraProperty, extras.RuleRelation
	team := extras.Team

	str := func(key, value string) string { return fmt.Sprintf("%s = %q", key, value) }
	rel := func(key string) string { return fmt.Sprintf("%s = [%q]", key, team) }
	object := func(items ...string) string { return "jsonencode({ " + strings.Join(items, ", ") + " })" }
	conditionHCL := testAccScorecardGroupConditionHCL("isNotEmpty", "")
	blueprints := testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB)
	levels := testAccScorecardGroupLevelsHCL()

	// values is what one step configures; an empty field leaves the attribute out.
	type values struct {
		title                                                             string
		groupProperties, scorecardProperties                              string
		groupRelations, scorecardRelations, ruleProperties, ruleRelations string
	}
	config := func(v values) string {
		var ruleExtras []string
		if v.ruleProperties != "" {
			ruleExtras = append(ruleExtras, "      properties = "+v.ruleProperties)
		}
		if v.ruleRelations != "" {
			ruleExtras = append(ruleExtras, "      relations  = "+v.ruleRelations)
		}
		attributes := []string{levels, blueprints,
			testAccScorecardGroupRulesHCL(testAccScorecardGroupRuleHCL("has-environment", "Gold", conditionHCL, ruleExtras...))}
		for _, item := range [][2]string{
			{"group_properties", v.groupProperties}, {"scorecard_properties", v.scorecardProperties},
			{"group_relations", v.groupRelations}, {"scorecard_relations", v.scorecardRelations},
		} {
			if item[1] != "" {
				attributes = append(attributes, "  "+item[0]+" = "+item[1])
			}
		}
		return testAccScorecardGroupConfig(identifier, v.title, attributes...)
	}

	step1 := values{
		title:           "ACC custom",
		groupProperties: object(str(gp1, "group"), str(gp2, "second")), scorecardProperties: object(str(sp, "scorecard")),
		groupRelations: object(rel(gr)), scorecardRelations: object(rel(sr)),
		ruleProperties: object(str(rp, "rule"), str(rp2, "rule-second")), ruleRelations: object(rel(rr)),
	}
	step2 := step1
	step2.title = "ACC custom 2"
	step3 := step2
	step3.groupProperties = object(str(gp1, "group"), str(gp2, "second"), str(x, "out-of-band"))
	step4 := step3
	step4.groupProperties = object(str(gp1, "group"), str(x, "out-of-band"))
	step4.ruleProperties = object(str(rp, "rule"))
	step5 := step4
	step5.scorecardRelations, step5.ruleRelations = "", ""
	step6 := step5
	step6.title = "ACC custom 3"
	step7 := step6
	step7.scorecardRelations = object()
	step8 := step7
	step8.groupProperties = object("tf_acc_unknown_property_key = 1")

	check := func(step string, f func(group *portclient.ScorecardGroup) error) resource.TestCheckFunc {
		return testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
			testAccScorecardGroupLogMaps(t, step, group)
			return f(group)
		})
	}
	// keys checks the six maps at once: held and cleared are lists of "map:key".
	keys := func(held, cleared []string) func(group *portclient.ScorecardGroup) error {
		return func(group *portclient.ScorecardGroup) error {
			ruleProperties, ruleRelations := testAccScorecardGroupRuleMaps(group)
			maps := map[string]map[string]json.RawMessage{
				"groupProperties": group.GroupProperties, "scorecardProperties": group.ScorecardProperties,
				"groupRelations": group.GroupRelations, "scorecardRelations": group.ScorecardRelations,
				"ruleProperties": ruleProperties, "ruleRelations": ruleRelations,
			}
			for _, list := range []struct {
				names []string
				kept  bool
			}{{held, true}, {cleared, false}} {
				for _, name := range list.names {
					mapName, key, _ := strings.Cut(name, ":")
					var err error
					if list.kept {
						err = testAccScorecardGroupExpectKeys(mapName, maps[mapName], []string{key}, nil)
					} else {
						err = testAccScorecardGroupExpectKeys(mapName, maps[mapName], nil, []string{key})
					}
					if err != nil {
						return err
					}
				}
			}
			return nil
		}
	}
	const ruleID = "has-environment"
	groupProperties2 := map[string]any{gp1: "group", gp2: "second"}
	groupRelations1 := map[string]any{gr: []string{team}}
	ruleProperties2 := map[string]any{rp: "rule", rp2: "rule-second"}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				// Step 1: every map is set, so the group is created with them and the state equals the configuration.
				Config: config(step1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: check("step 1", keys([]string{
					"groupProperties:" + gp1, "groupProperties:" + gp2, "scorecardProperties:" + sp, "groupRelations:" + gr,
					"scorecardRelations:" + sr, "ruleProperties:" + rp, "ruleProperties:" + rp2, "ruleRelations:" + rr,
				}, nil)),
			},
			{
				// Step 2: another tool adds X, XR and RPX. The maps are owned whole, so the plan of a title change
				// shows each of them removed and the apply clears them (G5.b (c), (f)).
				PreConfig: func() {
					testAccScorecardGroupOutOfBand(t, identifier,
						map[string]string{x: `"out-of-band"`}, map[string]string{xr: fmt.Sprintf("[%q]", team)}, map[string]string{rpx: `"out-of-band"`})
				},
				Config: config(step2),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate),
						testAccScorecardGroupPlanRemovesKey(scorecardGroupAccResource, "group_properties", "", x, groupProperties2),
						testAccScorecardGroupPlanRemovesKey(scorecardGroupAccResource, "group_relations", "", xr, groupRelations1),
						testAccScorecardGroupPlanRemovesKey(scorecardGroupAccResource, "properties", ruleID, rpx, ruleProperties2),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: check("step 2", keys([]string{
					"groupProperties:" + gp1, "groupProperties:" + gp2, "groupRelations:" + gr, "scorecardProperties:" + sp,
					"scorecardRelations:" + sr, "ruleProperties:" + rp, "ruleProperties:" + rp2, "ruleRelations:" + rr,
				}, []string{"groupProperties:" + x, "groupRelations:" + xr, "ruleProperties:" + rpx})),
			},
			{
				// Step 3: X is written again and the configuration now sets it with that value: nothing to do.
				PreConfig: func() {
					testAccScorecardGroupOutOfBand(t, identifier, map[string]string{x: `"out-of-band"`}, nil, nil)
				},
				Config: config(step3),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: check("step 3", keys([]string{"groupProperties:" + x, "groupProperties:" + gp1, "groupProperties:" + gp2}, nil)),
			},
			{
				// Step 4: dropping GP2 and RP2 from maps the configuration sets clears them; the rest is kept.
				Config: config(step4),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: check("step 4", keys([]string{
					"groupProperties:" + gp1, "groupProperties:" + x, "scorecardProperties:" + sp, "groupRelations:" + gr,
					"scorecardRelations:" + sr, "ruleProperties:" + rp, "ruleRelations:" + rr,
				}, []string{"groupProperties:" + gp2, "ruleProperties:" + rp2})),
			},
			{
				// Step 5: removing scorecard_relations stops managing it: Port still holds SR. A rule's
				// maps are always owned (Port clears a rule map that an update leaves out, observed in jira-TF-59-66),
				// so removing the rule relations from the configuration is a planned removal that clears RR.
				Config: config(step5),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: check("step 5", keys([]string{"scorecardRelations:" + sr, "ruleProperties:" + rp}, []string{"ruleRelations:" + rr})),
			},
			{
				// Step 6: an update that does not set scorecard_relations leaves it as Port holds it. A
				// PUT that cleared it would fail this step with the D16 tripwire, which names the key.
				Config: config(step6),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: check("step 6", keys([]string{"scorecardRelations:" + sr, "ruleProperties:" + rp}, []string{"ruleRelations:" + rr})),
			},
			{
				// Step 7: an empty object clears the map.
				Config: config(step7),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: check("step 7", keys([]string{"groupRelations:" + gr, "ruleProperties:" + rp},
					[]string{"scorecardRelations:" + sr, "ruleRelations:" + rr})),
			},
			{
				// Step 8: live Port answers 2xx to a property key that does not exist on _scorecard_group and drops
				// it (observed in jira-TF-59-54), so the provider's response check fails the apply and names the
				// attribute and the key.
				Config:      config(step8),
				ExpectError: regexp.MustCompile(`(?s)Port stored a different scorecard group configuration.*tf_acc_unknown_property_key`),
			},
		},
	})
}

// testAccScorecardGroupCustom names the custom properties, relations and team that customValues adds to the system
// blueprints _scorecard_group, _scorecard and _rule. Every name is unique to the test.
type testAccScorecardGroupCustom struct {
	Property     string
	Relation     string
	RuleProperty string
	RuleRelation string
	// RuleProperty2 and RuleRelation2 are a second pair on _rule: the configuration sets RuleProperty2 and later
	// removes it, to prove that a removed key of a rule's properties is cleared.
	RuleProperty2 string
	RuleRelation2 string
	// RuleExtraProperty and RuleExtraRelation are a third pair on _rule that no configuration sets: the test writes
	// RuleExtraProperty out of band to prove that a map the configuration owns whole is cleared of it.
	RuleExtraProperty string
	RuleExtraRelation string
	// TeamName is the name of the team (the key of the teams API). Team is the identifier of its _team entity,
	// which Port derives from the name (dashes become underscores); every relation and the $team key use it.
	TeamName string
	Team     string
	// ExtraProperty and ExtraRelation are custom keys of _scorecard_group that no configuration sets: the test
	// writes them out of band to prove that a map the configuration owns whole is cleared of them. They stand in for
	// $team, which this organisation's _scorecard_group blueprint cannot take (Port answers 404 because the
	// blueprint has no _owning_teams relation).
	ExtraProperty string
	ExtraRelation string
	// SecondProperty is a second custom key of _scorecard_group that the configuration sets and later removes, to
	// prove that a key left out of a map the configuration sets is cleared.
	SecondProperty string
	SecondRelation string
}

func testAccScorecardGroupNewCustomFixtures(fx *testAccScorecardGroupFixtures) testAccScorecardGroupCustom {
	suffix := acctest.RandInt()
	custom := testAccScorecardGroupCustom{
		Property:      fmt.Sprintf("tf_acc_sg_prop_%d", suffix),
		Relation:      fmt.Sprintf("tf_acc_sg_rel_%d", suffix),
		RuleProperty:  fmt.Sprintf("tf_acc_sg_rule_prop_%d", suffix),
		RuleRelation:  fmt.Sprintf("tf_acc_sg_rule_rel_%d", suffix),
		RuleProperty2: fmt.Sprintf("tf_acc_sg_rule_prop2_%d", suffix),
		RuleRelation2: fmt.Sprintf("tf_acc_sg_rule_rel2_%d", suffix),

		RuleExtraProperty: fmt.Sprintf("tf_acc_sg_rule_extra_prop_%d", suffix),
		RuleExtraRelation: fmt.Sprintf("tf_acc_sg_rule_extra_rel_%d", suffix),
		// A name of lowercase letters, digits and underscores is its own entity identifier, so the configuration
		// can name the entity before it exists; the setup proves that against Port.
		TeamName: fmt.Sprintf("tf_acc_sg_team_%d", suffix),
		Team:     fmt.Sprintf("tf_acc_sg_team_%d", suffix),

		ExtraProperty: fmt.Sprintf("tf_acc_sg_extra_prop_%d", suffix),
		ExtraRelation: fmt.Sprintf("tf_acc_sg_extra_rel_%d", suffix),

		SecondProperty: fmt.Sprintf("tf_acc_sg_second_prop_%d", suffix),
		SecondRelation: fmt.Sprintf("tf_acc_sg_second_rel_%d", suffix),
	}
	fx.onSetup(func(t *testing.T) {
		testAccScorecardGroupMustDo(t, http.MethodPost, "/v1/teams", map[string]any{"name": custom.TeamName, "description": "scorecard group acceptance test"})
		fx.addCleanup(func(ctx context.Context) {
			_, _ = testAccScorecardGroupDo(ctx, http.MethodDelete, "/v1/teams/"+url.PathEscape(custom.TeamName), nil)
		})
		// The team is an entity of _team whose identifier Port derives from the team name and writes
		// asynchronously. A relation to a missing entity is rejected with 404, so read the identifier back by the
		// entity title (the team name) and fail when it differs from the one the configuration uses.
		if got := testAccScorecardGroupResolveTeamEntity(t, custom.TeamName); got != custom.Team {
			t.Fatalf("the _team entity of team %q has identifier %q, but the configuration relates to %q", custom.TeamName, got, custom.Team)
		}
		testAccScorecardGroupExtendBlueprint(t, fx, "_scorecard_group", custom.Property, custom.Relation)
		testAccScorecardGroupExtendBlueprint(t, fx, "_scorecard_group", custom.ExtraProperty, custom.ExtraRelation)
		testAccScorecardGroupExtendBlueprint(t, fx, "_scorecard_group", custom.SecondProperty, custom.SecondRelation)
		testAccScorecardGroupExtendBlueprint(t, fx, "_scorecard", custom.Property, custom.Relation)
		testAccScorecardGroupExtendBlueprint(t, fx, "_rule", custom.RuleProperty, custom.RuleRelation)
		testAccScorecardGroupExtendBlueprint(t, fx, "_rule", custom.RuleProperty2, custom.RuleRelation2)
		testAccScorecardGroupExtendBlueprint(t, fx, "_rule", custom.RuleExtraProperty, custom.RuleExtraRelation)
	})
	return custom
}

// testAccScorecardGroupExtendBlueprint adds a string property and a relation to _team to a system blueprint and
// removes both at the end of the test. It uses PATCH, which merges the delta onto the current blueprint and cannot
// touch Port-managed fields: a GET then PUT of a whole system blueprint races with the other tests of the package,
// whose groups add level titles to the Port-managed enum of _rule.level, and Port answers 422
// protected_blueprint_violation for a stale copy (or silently reverts the other tests' additions).
func testAccScorecardGroupExtendBlueprint(t *testing.T, fx *testAccScorecardGroupFixtures, blueprint, property, relation string) {
	t.Helper()
	path := "/v1/blueprints/" + url.PathEscape(blueprint)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	add := map[string]any{
		"schema": map[string]any{"properties": map[string]any{
			property: map[string]any{"type": "string", "title": property},
		}},
		"relations": map[string]any{
			relation: map[string]any{"title": relation, "target": "_team", "required": false, "many": true},
		},
	}
	if _, err := testAccScorecardGroupDo(ctx, http.MethodPatch, path, add); err != nil {
		t.Fatalf("adding %s and %s to %s: %v", property, relation, blueprint, err)
	}
	fx.addCleanup(func(ctx context.Context) {
		remove := map[string]any{
			"schema":    map[string]any{"properties": map[string]any{property: nil}},
			"relations": map[string]any{relation: nil},
		}
		_, _ = testAccScorecardGroupDo(ctx, http.MethodPatch, path, remove)
	})
}

func mergeScorecardGroupAccValues(existing map[string]json.RawMessage, key, value string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range existing {
		out[k] = v
	}
	out[key] = json.RawMessage(value)
	return out
}

func TestAccPortScorecardGroup_convertFromScorecard(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	scorecard := acctest.RandomWithPrefix("tf-acc-sg-source")
	fx.onSetup(func(t *testing.T) {
		testAccScorecardGroupMustDo(t, http.MethodPost, "/v1/blueprints/"+url.PathEscape(fx.BlueprintA)+"/scorecards", map[string]any{
			"identifier": scorecard,
			"title":      "ACC source scorecard",
			"levels":     []any{map[string]any{"title": "Basic", "color": "blue"}, map[string]any{"title": "Gold", "color": "gold"}},
			"rules": []any{map[string]any{
				"identifier": "has-environment", "title": "Rule has-environment", "level": "Gold",
				"query": map[string]any{"combinator": "and", "conditions": []any{map[string]any{"property": "environment", "operator": "isNotEmpty"}}},
			}},
		})
		fx.addCleanup(func(ctx context.Context) {
			testAccScorecardGroupDeleteStandalone(ctx, fx.BlueprintA, scorecard)
		})
	})

	base := append([]string{testAccScorecardGroupLevelsHCL()}, testAccScorecardGroupSharedAttributes(fx)...)
	convert := func(source string) string {
		return testAccScorecardGroupConfig(identifier, "ACC convert", append(append([]string{}, base...), fmt.Sprintf("  convert_from_scorecard = %q", source))...)
	}
	plain := testAccScorecardGroupConfig(identifier, "ACC convert", base...)
	missing := convert(scorecard) + fmt.Sprintf(`
resource "port_scorecard_group" "missing" {
  identifier             = %q
  title                  = "ACC missing source"
  convert_from_scorecard = "tf-acc-sg-missing-source"
%s
}
`, identifier+"-missing", strings.Join(append([]string{testAccScorecardGroupLevelsHCL()}, testAccScorecardGroupSharedAttributes(fx)...), "\n"))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: convert(scorecard),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error {
						exists, err := testAccScorecardGroupStandaloneExists(fx.BlueprintA, scorecard)
						if err != nil || !exists {
							return fmt.Errorf("the source scorecard %s must keep its identifier (exists=%v): %w", scorecard, exists, err)
						}
						return testAccScorecardGroupMemberExists(fx.BlueprintB, identifier)
					},
					testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
						return testAccScorecardGroupExpectList("blueprints", testAccScorecardGroupMemberBlueprints(group), fx.BlueprintA, fx.BlueprintB)
					}),
				),
			},
			{
				Config: convert("another-source"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccScorecardGroupCheckPort(identifier, func(group *portclient.ScorecardGroup) error {
					return testAccScorecardGroupExpectList("blueprints", testAccScorecardGroupMemberBlueprints(group), fx.BlueprintA, fx.BlueprintB)
				}),
			},
			{
				ResourceName:                         scorecardGroupAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateIdFunc:                    testAccScorecardGroupImportID(scorecardGroupAccResource),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				ImportStateVerifyIgnore:              []string{"convert_from_scorecard"}, // create-time selector, never returned
			},
			{
				Config: plain,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config:      missing,
				ExpectError: regexp.MustCompile(`(?s)convert_from_scorecard|Port rejected the scorecard group`),
			},
		},
	})
}

func TestAccPortScorecardGroup_shrink(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	both := testAccScorecardGroupConfig(identifier, "ACC shrink", append([]string{testAccScorecardGroupLevelsHCL()}, testAccScorecardGroupSharedAttributes(fx)...)...)
	one := testAccScorecardGroupConfig(identifier, "ACC shrink", testAccScorecardGroupLevelsHCL(),
		testAccScorecardGroupBlueprintsHCL(fx.BlueprintA),
		testAccScorecardGroupRulesHCL(testAccScorecardGroupRuleHCL("has-environment", "Gold", testAccScorecardGroupConditionHCL("isNotEmpty", ""))))
	remaining := fx.BlueprintA + "_" + identifier

	// Port either disbands a group that shrinks to one blueprint (the API spec) or keeps it (the docs page). A probe
	// group tells which one this organization does before the steps run, so exactly one branch of the steps runs.
	probeDisbands := false
	fx.onSetup(func(t *testing.T) {
		probeDisbands = testAccScorecardGroupProbeDisband(t, fx, identifier+"-probe")
		t.Logf("a probe group shrunk to one blueprint was disbanded: %v", probeDisbands)
		// After a disband the remaining member is a standalone scorecard that blocks the next create; remove it.
		fx.addCleanup(func(ctx context.Context) { testAccScorecardGroupDeleteStandalone(ctx, fx.BlueprintA, remaining) })
	})

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: both,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate)},
				},
			},
			{
				// Port disbands the group: the refresh after the apply removes it from the state.
				SkipFunc: func() (bool, error) { return !probeDisbands, nil },
				Config:   one,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
				},
				ExpectNonEmptyPlan: true,
				Check:              testAccScorecardGroupExpectShrink(t, identifier, true),
			},
			{
				// Port keeps the group with one member: the plan stays empty.
				SkipFunc: func() (bool, error) { return probeDisbands, nil },
				Config:   one,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccScorecardGroupExpectShrink(t, identifier, false),
			},
			{
				// Port disbanded the group: the standalone scorecard blocks a re-create.
				SkipFunc: func() (bool, error) { return !probeDisbands, nil },
				Config:   one,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(scorecardGroupAccResource, plancheck.ResourceActionCreate),
					},
				},
				ExpectError: regexp.MustCompile("(?s)" + regexp.QuoteMeta(remaining) + "|Scorecard group already exists|Port rejected the scorecard group"),
			},
		},
	})
}

// testAccScorecardGroupProbeDisband creates a group on both fixture blueprints, shrinks it to one blueprint and
// reports whether Port disbanded it. The probe group and its remains are removed at the end of the test.
func testAccScorecardGroupProbeDisband(t *testing.T, fx *testAccScorecardGroupFixtures, identifier string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c := portacctest.NewPortClient()
	fx.track(identifier)
	fx.addCleanup(func(ctx context.Context) {
		testAccScorecardGroupDeleteStandalone(ctx, fx.BlueprintA, fx.BlueprintA+"_"+identifier)
	})
	if _, err := c.CreateScorecardGroup(ctx, testAccScorecardGroupBody(identifier, "ACC shrink probe", fx, fx.BlueprintA, fx.BlueprintB)); err != nil {
		t.Fatalf("creating the probe group: %v", err)
	}
	result, err := c.PutScorecardGroup(ctx, identifier, testAccScorecardGroupBody(identifier, "ACC shrink probe", fx, fx.BlueprintA))
	if err != nil && !errors.Is(err, portclient.ErrScorecardGroupUnusableBody) {
		t.Fatalf("shrinking the probe group: %v", err)
	}
	if err == nil && result.Disbanded {
		return true
	}
	_, getErr := c.GetScorecardGroup(ctx, identifier)
	return errors.Is(getErr, portclient.ErrNotFound)
}

// testAccScorecardGroupExpectShrink reads Port after the shrink step, logs what happened and fails when it differs
// from what the probe group did.
func testAccScorecardGroupExpectShrink(t *testing.T, identifier string, wantDisbanded bool) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		result, err := portacctest.NewPortClient().GetScorecardGroup(ctx, identifier)
		disbanded := errors.Is(err, portclient.ErrNotFound) || (err == nil && result.Group == nil)
		if err != nil && !disbanded {
			return err
		}
		t.Logf("after the shrink to one blueprint Port disbanded the group: %v", disbanded)
		if disbanded != wantDisbanded {
			return fmt.Errorf("Port disbanded the group = %v, but the probe group behaved the other way", disbanded)
		}
		return nil
	}
}

// testAccScorecardGroupDeleteStandalone removes a standalone scorecard; an answer of 404 or any error is ignored.
func testAccScorecardGroupDeleteStandalone(ctx context.Context, blueprint, scorecard string) {
	path := fmt.Sprintf("/v1/blueprints/%s/scorecards/%s", url.PathEscape(blueprint), url.PathEscape(scorecard))
	_, _ = testAccScorecardGroupDo(ctx, http.MethodDelete, path, nil)
}

func TestAccPortScorecardGroupDataSource_basic(t *testing.T) {
	fx := testAccScorecardGroupNewFixtures()
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	rules := testAccScorecardGroupRulesHCL(
		testAccScorecardGroupRuleHCL("rule-two", "Gold", testAccScorecardGroupConditionHCL("=", "production")),
		testAccScorecardGroupRuleHCL("rule-one", "Gold", testAccScorecardGroupConditionHCL("isNotEmpty", "")))
	config := testAccScorecardGroupConfig(identifier, "ACC data source", testAccScorecardGroupLevelsHCL(), testAccScorecardGroupBlueprintsHCL(fx.BlueprintA, fx.BlueprintB), rules) + `
data "port_scorecard_group" "test" {
  identifier = port_scorecard_group.test.identifier
}
`
	const dataSource = "data.port_scorecard_group.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 fx.preCheck(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScorecardGroupDestroy(fx),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.CompareValuePairs(dataSource, tfjsonpath.New("title"), scorecardGroupAccResource, tfjsonpath.New("title"), compare.ValuesSame()),
					statecheck.CompareValuePairs(dataSource, tfjsonpath.New("blueprints"), scorecardGroupAccResource, tfjsonpath.New("blueprints"), compare.ValuesSame()),
					statecheck.CompareValuePairs(dataSource, tfjsonpath.New("rules"), scorecardGroupAccResource, tfjsonpath.New("rules"), compare.ValuesSame()),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("rules"), knownvalue.SetSizeExact(2)),
					statecheck.CompareValuePairs(dataSource, tfjsonpath.New("levels"), scorecardGroupAccResource, tfjsonpath.New("levels"), compare.ValuesSame()),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("title"), knownvalue.StringExact("ACC data source")),
				},
			},
		},
	})
}

func TestAccPortScorecardGroupDataSource_notFound(t *testing.T) {
	missing := acctest.RandomWithPrefix("tf-acc-scorecard-group-missing")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 testAccScorecardGroupPreChecks(t),
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "port" {}

data "port_scorecard_group" "test" {
  identifier = %q
}
`, missing),
				ExpectError: regexp.MustCompile(`Scorecard group not found`),
			},
		},
	})
}
