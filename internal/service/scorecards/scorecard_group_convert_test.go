// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// testScorecardGroupModelOf builds the resource model from a configuration written as nested Go values. Missing
// attributes are null.
func testScorecardGroupModelOf(t *testing.T, attrs map[string]any) scorecardGroupModel {
	t.Helper()
	ctx := context.Background()
	schema := scorecardGroupResourceSchema()
	raw := testScorecardGroupValue(t, schema.Type().TerraformType(ctx), attrs)
	var model scorecardGroupModel
	if diags := (tfsdk.Plan{Raw: raw, Schema: schema}).Get(ctx, &model); diags.HasError() {
		t.Fatalf("reading the model: %v", diags)
	}
	return model
}

// testScorecardGroupModelGo turns a model back into nested Go values.
func testScorecardGroupModelGo(t *testing.T, model scorecardGroupModel) map[string]any {
	t.Helper()
	ctx := context.Background()
	schema := scorecardGroupResourceSchema()
	state := tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}
	if diags := state.Set(ctx, &model); diags.HasError() {
		t.Fatalf("writing the model: %v", diags)
	}
	out, ok := testScorecardGroupGo(t, state.Raw).(map[string]any)
	if !ok {
		t.Fatal("the model is not an object")
	}
	return out
}

func testScorecardGroupResponse(t *testing.T, body string) *portclient.ScorecardGroup {
	t.Helper()
	var group portclient.ScorecardGroup
	if err := json.Unmarshal([]byte(body), &group); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return &group
}

func testScorecardGroupProject(t *testing.T, body string, ref *scorecardGroupModel, mode scorecardGroupProjectMode) map[string]any {
	t.Helper()
	model, diags := projectScorecardGroup(context.Background(), flattenScorecardGroup(testScorecardGroupResponse(t, body)), ref, mode, false)
	if diags.HasError() {
		t.Fatalf("projecting %s: %v", body, diags)
	}
	return testScorecardGroupModelGo(t, model)
}

func testScorecardGroupExpectAttrs(t *testing.T, got, want map[string]any, names ...string) {
	t.Helper()
	for _, name := range names {
		g, w := testScorecardGroupNormalize(got[name]), testScorecardGroupNormalize(want[name])
		if !reflect.DeepEqual(g, w) {
			gj, _ := json.Marshal(g)
			wj, _ := json.Marshal(w)
			t.Errorf("%s differs:\n got:  %s\n want: %s", name, gj, wj)
		}
	}
}

const (
	testScorecardGroupRuleOneJSON = `{"identifier":"r1","title":"Rule r1","level":"Basic","query":{"combinator":"and","conditions":[{"property":"owner","operator":"isNotEmpty"}]}}`
	testScorecardGroupRuleTwoJSON = `{"identifier":"r2","title":"Rule r2","level":"Gold","query":{"combinator":"and","conditions":[{"property":"tier","operator":"=","value":"gold"}]}}`
	testScorecardGroupLevelsJSON  = `"levels":[{"title":"Basic","color":"blue"},{"title":"Gold","color":"gold"}]`
)

func testScorecardGroupTwoRules() []any {
	return []any{
		testScorecardGroupRule("r1", "Basic", testScorecardGroupOwnerCondition),
		testScorecardGroupRule("r2", "Gold", testScorecardGroupTierCondition),
	}
}

func TestScorecardGroupFlatten_Parity(t *testing.T) {
	sharedPlan := map[string]any{
		"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
		"blueprints": []any{"a", "b"}, "rules": testScorecardGroupTwoRules(),
	}
	shape := []string{"blueprints", "rules", "filters", "scorecards", "levels"}

	t.Run("a shared create response and its GET with reordered rules give the planned state", func(t *testing.T) {
		plan := testScorecardGroupModelOf(t, sharedPlan)
		create := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["b","a"],"rules":[` + testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON + `]}`
		get := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a","b"],"rules":[` + testScorecardGroupRuleTwoJSON + `,` + testScorecardGroupRuleOneJSON + `]}`
		want := testScorecardGroupModelGo(t, plan)
		testScorecardGroupExpectAttrs(t, testScorecardGroupProject(t, create, &plan, scorecardGroupProjectFollow), want, shape...)
		testScorecardGroupExpectAttrs(t, testScorecardGroupProject(t, get, &plan, scorecardGroupProjectFollow), want, shape...)
	})

	t.Run("b a shared answer to a per-blueprint reference keeps the per-blueprint shape", func(t *testing.T) {
		plan := testScorecardGroupModelOf(t, map[string]any{
			"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
			"scorecards": map[string]any{
				"a": map[string]any{"rules": testScorecardGroupTwoRules()},
				"b": map[string]any{"rules": testScorecardGroupTwoRules()},
			},
		})
		answer := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a","b"],"rules":[` + testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON + `]}`
		got := testScorecardGroupProject(t, answer, &plan, scorecardGroupProjectFollow)
		testScorecardGroupExpectAttrs(t, got, testScorecardGroupModelGo(t, plan), shape...)
		if got["blueprints"] != nil || got["rules"] != nil {
			t.Errorf("the shared attributes must stay null, got blueprints=%v rules=%v", got["blueprints"], got["rules"])
		}
	})

	t.Run("c a per-blueprint answer with different rules replaces a shared reference", func(t *testing.T) {
		plan := testScorecardGroupModelOf(t, sharedPlan)
		answer := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"scorecards":{"a":{"rules":[` + testScorecardGroupRuleOneJSON + `]},"b":{"rules":[` + testScorecardGroupRuleTwoJSON + `]}}}`
		got := testScorecardGroupProject(t, answer, &plan, scorecardGroupProjectFollow)
		if got["scorecards"] == nil || got["blueprints"] != nil || got["rules"] != nil {
			t.Fatalf("drift must read as the per-blueprint shape, got %v", got)
		}
		members, _ := got["scorecards"].(map[string]any)
		if len(members) != 2 {
			t.Errorf("want two members, got %v", members)
		}
	})

	t.Run("d every non-empty key Port holds is mirrored, a configured null relation stays null", func(t *testing.T) {
		plan := testScorecardGroupModelOf(t, map[string]any{
			"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
			"blueprints": []any{"a"}, "rules": []any{testScorecardGroupRuleWith("r1", `{"keep":"1"}`, `{"gone":null,"mine":["t1"]}`)},
			"group_properties": `{"keep":1}`,
			"group_relations":  `{"gone":null,"team":"t1"}`,
		})
		ruleJSON := func(rule string) string { return rule }
		answer := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a"],"rules":[` +
			ruleJSON(`{"identifier":"r1","title":"Rule r1","level":"Basic","query":{"combinator":"and","conditions":[{"operator":"isNotEmpty","property":"owner"}]},"properties":{"keep":"1","ext":"x","n":null},"relations":{"mine":["t1"],"$team":["t"],"r":[],"scorecard":["managed"]}}`) +
			`],"groupProperties":{"keep":1,"ext":"x","n":null},"groupRelations":{"team":"t1","$team":["t"],"r":[]},"scorecardRelations":{"group":"g","s":["t"]}}`
		for name, got := range map[string]map[string]any{
			"reference": testScorecardGroupProject(t, answer, &plan, scorecardGroupProjectFollow),
			"import":    testScorecardGroupProject(t, answer, nil, scorecardGroupProjectAll),
		} {
			wantProperties, wantRelations := `{"ext":"x","keep":1}`, `{"$team":["t"],"gone":null,"team":"t1"}`
			if name == "import" {
				wantRelations = `{"$team":["t"],"team":"t1"}`
			}
			testScorecardGroupJSONEqual(t, got["group_properties"].(string), wantProperties)
			testScorecardGroupJSONEqual(t, got["group_relations"].(string), wantRelations)
			testScorecardGroupJSONEqual(t, got["scorecard_relations"].(string), `{"s":["t"]}`)
			if got["scorecard_properties"] != nil {
				t.Errorf("%s: an unset map must stay null, got %v", name, got["scorecard_properties"])
			}
			rules, _ := got["rules"].([]any)
			rule, _ := rules[0].(map[string]any)
			wantRuleRelations := `{"$team":["t"],"gone":null,"mine":["t1"]}`
			if name == "import" {
				wantRuleRelations = `{"$team":["t"],"mine":["t1"]}`
			}
			testScorecardGroupJSONEqual(t, rule["properties"].(string), `{"ext":"x","keep":"1"}`)
			testScorecardGroupJSONEqual(t, rule["relations"].(string), wantRuleRelations)
		}
	})

	// Port returns null (property) or [] (relation) for a custom key nobody set on the group; live Port showed that
	// storing those makes the imported state differ from the state of the create (CodeBuild, jira-TF-59-16).
	t.Run("e import mode stores every key that has a value in the response shape", func(t *testing.T) {
		answer := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a","b"],"rules":[` + testScorecardGroupRuleOneJSON + `],
			"filters":{"a":{"combinator":"and","conditions":[{"property":"p","operator":"isEmpty"}]}},
			"groupProperties":{"x":1},"scorecardProperties":{},"groupRelations":{"$team":["t"]},"scorecardRelations":{"r":null,"s":["t"]}}`
		got := testScorecardGroupProject(t, answer, nil, scorecardGroupProjectAll)
		if got["blueprints"] == nil || got["rules"] == nil || got["filters"] == nil || got["scorecards"] != nil {
			t.Errorf("want the shared shape with filters, got %v", got)
		}
		if got["group_properties"] != `{"x":1}` || got["group_relations"] != `{"$team":["t"]}` || got["scorecard_relations"] != `{"s":["t"]}` {
			t.Errorf("maps are not stored whole: %v %v %v", got["group_properties"], got["group_relations"], got["scorecard_relations"])
		}
		if got["scorecard_properties"] != nil {
			t.Errorf("an empty map must be null, got %v", got["scorecard_properties"])
		}
	})

	t.Run("f an empty reference and an empty response", func(t *testing.T) {
		base := map[string]any{
			"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
			"blueprints": []any{"a"}, "rules": testScorecardGroupTwoRules(),
		}
		withMap := func(value string) *scorecardGroupModel {
			attrs := map[string]any{}
			for k, v := range base {
				attrs[k] = v
			}
			if value != "" {
				attrs["group_properties"] = value
			}
			model := testScorecardGroupModelOf(t, attrs)
			return &model
		}
		empty := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a"],"rules":[` + testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON + `],"groupProperties":{},"scorecardProperties":{}}`
		withKey := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a"],"rules":[` + testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON + `],"groupProperties":{"x":1}}`
		if got := testScorecardGroupProject(t, empty, withMap("{}"), scorecardGroupProjectFollow); got["group_properties"] != "{}" {
			t.Errorf("a configured {} with an empty answer must stay {}, got %v", got["group_properties"])
		}
		got := testScorecardGroupProject(t, empty, withMap(""), scorecardGroupProjectFollow)
		if got["group_properties"] != nil || got["scorecard_properties"] != nil {
			t.Errorf("a null reference with an empty answer must be null, got %v %v", got["group_properties"], got["scorecard_properties"])
		}
		if got := testScorecardGroupProject(t, withKey, withMap(""), scorecardGroupProjectFollow); got["group_properties"] != `{"x":1}` {
			t.Errorf("a null reference with {x:1} must mirror it, got %v", got["group_properties"])
		}
	})

	t.Run("g a null filters reference stays null although Port returns filters", func(t *testing.T) {
		plan := testScorecardGroupModelOf(t, sharedPlan)
		answer := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a","b"],"rules":[` + testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON + `],
			"filters":{"a":{"combinator":"and","conditions":[]}}}`
		got := testScorecardGroupProject(t, answer, &plan, scorecardGroupProjectFollow)
		if got["filters"] != nil {
			t.Errorf("filters must be null, got %v", got["filters"])
		}
	})

	// P2 (Review F-2): Port does not keep the order of rules; no order of the response may change the state.
	t.Run("h the order of the response rules never changes the state", func(t *testing.T) {
		const ruleThreeJSON = `{"identifier":"r3","title":"Rule r3","level":"Gold","query":{"combinator":"and","conditions":[{"property":"owner","operator":"isNotEmpty"}]}}`
		orders := map[string][]string{
			"in order": {testScorecardGroupRuleOneJSON, testScorecardGroupRuleTwoJSON, ruleThreeJSON},
			"reverse":  {ruleThreeJSON, testScorecardGroupRuleTwoJSON, testScorecardGroupRuleOneJSON},
			"rotated":  {testScorecardGroupRuleTwoJSON, ruleThreeJSON, testScorecardGroupRuleOneJSON},
		}
		threeRules := append(testScorecardGroupTwoRules(), testScorecardGroupRule("r3", "Gold", testScorecardGroupOwnerCondition))
		shared := func(rules []string) string {
			return `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a","b"],"rules":[` + strings.Join(rules, ",") + `]}`
		}
		perBlueprint := func(rules []string) string {
			return `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"scorecards":{"a":{"rules":[` + strings.Join(rules, ",") + `]},"b":{"rules":[` + testScorecardGroupRuleOneJSON + `]}}}`
		}
		refs := map[string]map[string]any{
			"shared":        {"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(), "blueprints": []any{"a", "b"}, "rules": threeRules},
			"per-blueprint": {"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(), "scorecards": map[string]any{"a": map[string]any{"rules": threeRules}, "b": map[string]any{"rules": []any{testScorecardGroupRule("r1", "Basic", testScorecardGroupOwnerCondition)}}}},
		}
		answers := map[string]func([]string) string{"shared": shared, "per-blueprint": perBlueprint}
		for shapeName, answer := range answers {
			ref := testScorecardGroupModelOf(t, refs[shapeName])
			for _, mode := range []struct {
				name string
				mode scorecardGroupProjectMode
				ref  *scorecardGroupModel
			}{{"reference", scorecardGroupProjectFollow, &ref}, {"import", scorecardGroupProjectAll, nil}} {
				want := testScorecardGroupProject(t, answer(orders["in order"]), mode.ref, mode.mode)
				for orderName, order := range orders {
					got := testScorecardGroupProject(t, answer(order), mode.ref, mode.mode)
					testScorecardGroupExpectAttrs(t, got, want, "blueprints", "rules", "scorecards")
					if mode.name == "reference" && !reflect.DeepEqual(testScorecardGroupNormalize(got["rules"]), testScorecardGroupNormalize(testScorecardGroupModelGo(t, ref)["rules"])) {
						t.Errorf("%s, %s, %s: the rules must equal the planned rules", shapeName, mode.name, orderName)
					}
				}
			}
		}
	})
}

func TestScorecardGroupBody_Levels(t *testing.T) {
	ctx := context.Background()
	unknownLevels := map[string]any{
		"identifier": "g", "title": "G", "levels": testScorecardGroupUnknown{},
		"blueprints": []any{"b", "a"}, "rules": testScorecardGroupTwoRules(),
	}
	knownLevels := map[string]any{
		"identifier": "g", "title": "G", "levels": []any{map[string]any{"title": "Only", "color": "red"}},
		"blueprints": []any{"a"}, "rules": []any{testScorecardGroupRule("r1", "Only", testScorecardGroupOwnerCondition)},
	}
	prior := testScorecardGroupModelOf(t, map[string]any{
		"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
		"blueprints": []any{"a"}, "rules": testScorecardGroupTwoRules(),
	})

	plan := testScorecardGroupModelOf(t, unknownLevels)
	created, diags := buildScorecardGroupBody(ctx, &plan, nil, scorecardGroupOwnership{})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if _, has := created["levels"]; has {
		t.Errorf("create with unknown levels must send no levels key: %v", created["levels"])
	}
	if got := created["blueprints"]; !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("blueprints must be sorted, got %v", got)
	}

	updated, diags := buildScorecardGroupBody(ctx, &plan, &prior, scorecardGroupOwnership{})
	if diags.HasError() {
		t.Fatal(diags)
	}
	wantLevels := []map[string]string{{"title": "Basic", "color": "blue"}, {"title": "Gold", "color": "gold"}}
	if !reflect.DeepEqual(updated["levels"], wantLevels) {
		t.Errorf("update with unknown levels must send the prior levels, got %v", updated["levels"])
	}

	known := testScorecardGroupModelOf(t, knownLevels)
	withKnown, diags := buildScorecardGroupBody(ctx, &known, &prior, scorecardGroupOwnership{})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if !reflect.DeepEqual(withKnown["levels"], []map[string]string{{"title": "Only", "color": "red"}}) {
		t.Errorf("known levels must be sent as planned, got %v", withKnown["levels"])
	}
}

func TestScorecardGroupMismatch(t *testing.T) {
	ctx := context.Background()
	attrs := map[string]any{
		"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
		"blueprints": []any{"a"}, "rules": testScorecardGroupTwoRules(),
		"group_properties": `{"configured":1}`,
	}
	plan := testScorecardGroupModelOf(t, attrs)
	own := testScorecardGroupOwn(t, attrs)
	// Port drops the configured group_properties key.
	answer := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a"],"rules":[` + testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON + `],"groupProperties":{}}`
	stored, diags := projectScorecardGroup(ctx, flattenScorecardGroup(testScorecardGroupResponse(t, answer)), &plan, scorecardGroupProjectFollow, true)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got := scorecardGroupMismatches(&plan, &stored); !reflect.DeepEqual(got, []string{"group_properties"}) {
		t.Fatalf("mismatches = %v, want [group_properties]", got)
	}
	var errs diag.Diagnostics
	addScorecardGroupMismatchErrors(ctx, &errs, &plan, &stored, nil, own)
	if len(errs.Errors()) != 1 {
		t.Fatalf("want one error, got %v", errs)
	}
	if !strings.Contains(errs.Errors()[0].Detail(), "group_properties") {
		t.Errorf("the error must name the attribute: %s", errs.Errors()[0].Detail())
	}
	if stored.GroupProperties.ValueString() == plan.GroupProperties.ValueString() {
		t.Errorf("the state must hold the response projection, got %s", stored.GroupProperties.ValueString())
	}

	// An equal answer has no mismatch, and an unknown planned value is never compared.
	equal := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a"],"rules":[` + testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON + `],"groupProperties":{"configured":1}}`
	good, _ := projectScorecardGroup(ctx, flattenScorecardGroup(testScorecardGroupResponse(t, equal)), &plan, scorecardGroupProjectFollow, true)
	if got := scorecardGroupMismatches(&plan, &good); len(got) != 0 {
		t.Errorf("no mismatch expected, got %v", got)
	}
}

// testScorecardGroupOwn derives the ownership of a configuration written as nested Go values.
func testScorecardGroupOwn(t *testing.T, attrs map[string]any) scorecardGroupOwnership {
	t.Helper()
	config := testScorecardGroupModelOf(t, attrs)
	own, diags := scorecardGroupOwnershipFromConfig(context.Background(), &config)
	if diags.HasError() {
		t.Fatalf("reading the ownership: %v", diags)
	}
	return own
}

const testScorecardGroupSharedAnswerHead = `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a"]`

// testScorecardGroupRuleJSONWith is the response JSON of a shared rule with the given extra members (properties,
// relations).
func testScorecardGroupRuleJSONWith(identifier, extra string) string {
	rule := `{"identifier":"` + identifier + `","title":"Rule ` + identifier + `","level":"Basic","query":{"combinator":"and","conditions":[{"operator":"isNotEmpty","property":"owner"}]}`
	if extra != "" {
		rule += "," + extra
	}
	return rule + "}"
}

// testScorecardGroupReconcile runs the response check of a write: plan and prior are configurations written as
// nested Go values (prior nil on create), config sets the ownership, answer is the group Port returns.
func testScorecardGroupReconcile(t *testing.T, planAttrs, priorAttrs, configAttrs map[string]any, answer string) (diag.Diagnostics, scorecardGroupModel) {
	t.Helper()
	ctx := context.Background()
	plan := testScorecardGroupModelOf(t, planAttrs)
	var prior *scorecardGroupModel
	if priorAttrs != nil {
		p := testScorecardGroupModelOf(t, priorAttrs)
		prior = &p
	}
	next, diags := projectScorecardGroup(ctx, flattenScorecardGroup(testScorecardGroupResponse(t, answer)), &plan, scorecardGroupProjectFollow, true)
	if diags.HasError() {
		t.Fatal(diags)
	}
	var out diag.Diagnostics
	reconcileScorecardGroupMaps(ctx, &out, &plan, prior, testScorecardGroupOwn(t, configAttrs), &next)
	return out, next
}

func testScorecardGroupErrorAt(diags diag.Diagnostics, attribute string) string {
	for _, d := range diags.Errors() {
		if withPath, ok := d.(diag.DiagnosticWithPath); ok && withPath.Path().String() == attribute {
			return d.Summary() + ": " + d.Detail()
		}
	}
	return ""
}

// V-U14: the check that follows a write, owned and unowned maps.
func TestScorecardGroupMismatch_Reconcile(t *testing.T) {
	base := func(extra map[string]any) map[string]any {
		attrs := map[string]any{
			"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
			"blueprints": []any{"a"}, "rules": []any{testScorecardGroupRule("r1", "Basic", testScorecardGroupOwnerCondition)},
		}
		for k, v := range extra {
			attrs[k] = v
		}
		return attrs
	}
	answer := func(extra string) string {
		return testScorecardGroupSharedAnswerHead + "," + extra + `,"rules":[` + testScorecardGroupRuleJSONWith("r1", "") + "]}"
	}
	const summary = "Port stored a different scorecard group configuration"

	t.Run("an owned map: a key Port did not keep", func(t *testing.T) {
		attrs := base(map[string]any{"group_properties": `{"a":1,"ghost":2}`})
		diags, state := testScorecardGroupReconcile(t, attrs, nil, attrs, answer(`"groupProperties":{"a":1}`))
		detail := testScorecardGroupErrorAt(diags, "group_properties")
		if !strings.Contains(detail, summary) || !strings.Contains(detail, `Port did not keep key "ghost" in group_properties.`) || strings.Contains(detail, `"a"`) {
			t.Errorf("detail %q", detail)
		}
		if state.GroupProperties.ValueString() != `{"a":1}` {
			t.Errorf("state = %s, want the projection", state.GroupProperties.ValueString())
		}
	})
	t.Run("an owned map: a key Port stored with another value", func(t *testing.T) {
		attrs := base(map[string]any{"group_properties": `{"a":1}`})
		diags, _ := testScorecardGroupReconcile(t, attrs, nil, attrs, answer(`"groupProperties":{"a":2}`))
		if detail := testScorecardGroupErrorAt(diags, "group_properties"); !strings.Contains(detail, `Port stored another value for key "a" in group_properties.`) {
			t.Errorf("detail %q", detail)
		}
	})
	t.Run("an owned map: a key Port kept that the plan removes", func(t *testing.T) {
		attrs := base(map[string]any{"group_properties": `{"a":1}`})
		prior := base(map[string]any{"group_properties": `{"a":1,"b":2}`})
		diags, state := testScorecardGroupReconcile(t, attrs, prior, attrs, answer(`"groupProperties":{"a":1,"b":2}`))
		if detail := testScorecardGroupErrorAt(diags, "group_properties"); !strings.Contains(detail, `Port kept key "b" in group_properties, which the plan removes.`) {
			t.Errorf("detail %q", detail)
		}
		if state.GroupProperties.ValueString() != `{"a":1,"b":2}` {
			t.Errorf("the state must keep the key so the next plan shows the removal: %s", state.GroupProperties.ValueString())
		}
	})
	t.Run("an owned map: a key Port added", func(t *testing.T) {
		attrs := base(map[string]any{"group_properties": `{"a":1}`})
		diags, _ := testScorecardGroupReconcile(t, attrs, nil, attrs, answer(`"groupProperties":{"a":1,"d":"z"}`))
		if detail := testScorecardGroupErrorAt(diags, "group_properties"); !strings.Contains(detail, `Port added key "d" to group_properties, which the configuration does not set.`) {
			t.Errorf("detail %q", detail)
		}
	})
	t.Run("a null relation Port cleared and an empty answer are no mismatch", func(t *testing.T) {
		attrs := base(map[string]any{"group_relations": `{"gone":null}`})
		diags, _ := testScorecardGroupReconcile(t, attrs, nil, attrs, answer(`"groupRelations":{"gone":[]}`))
		if diags.HasError() {
			t.Errorf("unexpected %v", diags)
		}
	})
	t.Run("an owned rule map names the rule", func(t *testing.T) {
		ruleAttrs := func(properties string) map[string]any {
			return base(map[string]any{"rules": []any{testScorecardGroupRuleWith("r1", properties, "")}})
		}
		plan, prior := ruleAttrs(`{"x":"1"}`), ruleAttrs(`{"x":"1","y":"2"}`)
		diags, _ := testScorecardGroupReconcile(t, plan, prior, plan, testScorecardGroupSharedAnswerHead+`,"rules":[`+testScorecardGroupRuleJSONWith("r1", `"properties":{"x":"1","y":"2"}`)+"]}")
		detail := testScorecardGroupErrorAt(diags, "rules")
		if !strings.Contains(detail, `Port kept key "y" in rules rule "r1" properties, which the plan removes.`) {
			t.Errorf("detail %q", detail)
		}
	})
	t.Run("an unowned map Port cleared although it was not sent", func(t *testing.T) {
		unset := base(nil)
		planned := base(map[string]any{"group_properties": `{"ext":"x"}`}) // planned with the prior value
		diags, state := testScorecardGroupReconcile(t, planned, planned, unset, answer(`"groupProperties":{}`))
		detail := testScorecardGroupErrorAt(diags, "group_properties")
		if !strings.Contains(detail, `Port removed key "ext" from group_properties, although the configuration does not set group_properties and Terraform did not send it.`) {
			t.Errorf("detail %q", detail)
		}
		if !state.GroupProperties.IsNull() {
			t.Errorf("state = %s, want the projection", state.GroupProperties)
		}
	})
	t.Run("an unowned map planned unknown that Port cleared is caught against the prior state", func(t *testing.T) {
		unset := base(nil)
		planned := base(map[string]any{"group_properties": testScorecardGroupUnknown{}})
		prior := base(map[string]any{"group_properties": `{"ext":"x"}`})
		diags, _ := testScorecardGroupReconcile(t, planned, prior, unset, answer(`"groupProperties":{}`))
		if detail := testScorecardGroupErrorAt(diags, "group_properties"); !strings.Contains(detail, `Port removed key "ext"`) {
			t.Errorf("detail %q", detail)
		}
	})
	t.Run("an unowned map that gains a key keeps the planned value", func(t *testing.T) {
		unset := base(nil)
		planned := base(map[string]any{"group_properties": `{"ext":"x"}`})
		diags, state := testScorecardGroupReconcile(t, planned, planned, unset, answer(`"groupProperties":{"ext":"x","later":"y"}`))
		if len(diags) != 0 {
			t.Errorf("unexpected %v", diags)
		}
		if state.GroupProperties.ValueString() != `{"ext":"x"}` {
			t.Errorf("state = %s, want the planned value", state.GroupProperties.ValueString())
		}
	})
	t.Run("an unowned map planned unknown takes the projection", func(t *testing.T) {
		unset := base(nil)
		planned := base(map[string]any{"group_properties": testScorecardGroupUnknown{}})
		diags, state := testScorecardGroupReconcile(t, planned, nil, unset, answer(`"groupProperties":{"ext":"x"}`))
		if len(diags) != 0 {
			t.Errorf("unexpected %v", diags)
		}
		if state.GroupProperties.ValueString() != `{"ext":"x"}` {
			t.Errorf("state = %s, want the projection", state.GroupProperties.ValueString())
		}
	})
	t.Run("a rule map the configuration leaves out is owned: Port clearing it is the plan", func(t *testing.T) {
		// Live run jira-TF-59-66: Port clears a rule map that an update leaves out, so the plan shows
		// the removal and the state takes the empty answer.
		planned := base(map[string]any{"rules": []any{testScorecardGroupRuleWith("r1", "", "")}})
		prior := base(map[string]any{"rules": []any{testScorecardGroupRuleWith("r1", `{"d":"1"}`, "")}})
		diags, state := testScorecardGroupReconcile(t, planned, prior, planned, testScorecardGroupSharedAnswerHead+`,"rules":[`+testScorecardGroupRuleJSONWith("r1", "")+"]}")
		if len(diags) != 0 {
			t.Errorf("unexpected %v", diags)
		}
		if got := state.Rules.String(); strings.Contains(got, `"d"`) {
			t.Errorf("the state must not hold the cleared key: %s", got)
		}
	})
	t.Run("a rule map the configuration leaves out: a key Port keeps is named", func(t *testing.T) {
		planned := base(map[string]any{"rules": []any{testScorecardGroupRuleWith("r1", "", "")}})
		prior := base(map[string]any{"rules": []any{testScorecardGroupRuleWith("r1", `{"d":"1"}`, "")}})
		diags, _ := testScorecardGroupReconcile(t, planned, prior, planned, testScorecardGroupSharedAnswerHead+`,"rules":[`+testScorecardGroupRuleJSONWith("r1", `"properties":{"d":"1"}`)+"]}")
		if detail := testScorecardGroupErrorAt(diags, "rules"); !strings.Contains(detail, `Port kept key "d" in rules rule "r1" properties, which the plan removes.`) {
			t.Errorf("detail %q", detail)
		}
	})
}

// F-10 (SoW A7): for each of the six JSON maps the mismatch detail names every configured key that Port dropped or
// changed, and no key that Port kept.
func TestScorecardGroupMismatch_NamesKeysOfSixJSONMaps(t *testing.T) {
	ctx := context.Background()
	attrs := map[string]any{
		"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
		"blueprints": []any{"a"}, "rules": testScorecardGroupTwoRules(),
		"group_properties":     `{"kept":1,"ghost_gp":2,"changed_gp":3}`,
		"scorecard_properties": `{"ghost_sp":1}`,
		"group_relations":      `{"ghost_gr":["t"]}`,
		"scorecard_relations":  `{"ghost_sr":["t"]}`,
	}
	plan := testScorecardGroupModelOf(t, attrs)
	answer := `{"identifier":"g","title":"G",` + testScorecardGroupLevelsJSON + `,"blueprints":["a"],"rules":[` +
		testScorecardGroupRuleOneJSON + `,` + testScorecardGroupRuleTwoJSON +
		`],"groupProperties":{"kept":1,"changed_gp":4},"scorecardProperties":{},"groupRelations":{},"scorecardRelations":{}}`
	stored, diags := projectScorecardGroup(ctx, flattenScorecardGroup(testScorecardGroupResponse(t, answer)), &plan, scorecardGroupProjectFollow, true)
	if diags.HasError() {
		t.Fatal(diags)
	}
	var errs diag.Diagnostics
	addScorecardGroupMismatchErrors(ctx, &errs, &plan, &stored, nil, testScorecardGroupOwn(t, attrs))
	detail := map[string]string{}
	for _, d := range errs.Errors() {
		attribute := d.(diag.DiagnosticWithPath).Path().String()
		detail[attribute] = d.Detail()
	}
	for attribute, want := range map[string]string{
		"group_properties":     `Port did not keep key "ghost_gp" in group_properties.`,
		"scorecard_properties": `Port did not keep key "ghost_sp" in scorecard_properties.`,
		"group_relations":      `Port did not keep key "ghost_gr" in group_relations.`,
		"scorecard_relations":  `Port did not keep key "ghost_sr" in scorecard_relations.`,
	} {
		if !strings.Contains(detail[attribute], want) {
			t.Errorf("%s: detail %q lacks %q", attribute, detail[attribute], want)
		}
	}
	if !strings.Contains(detail["group_properties"], `Port stored another value for key "changed_gp" in group_properties.`) {
		t.Errorf("a changed key must be named: %s", detail["group_properties"])
	}
	if strings.Contains(detail["group_properties"], `"kept"`) {
		t.Errorf("a kept key must not be named: %s", detail["group_properties"])
	}
}

// F-10: the properties and relations of a rule, in the shared rules and in a member scorecard, are named by rule.
func TestScorecardGroupMapKeyIssues_RuleMaps(t *testing.T) {
	rule := func(identifier, properties, relations string) scorecardGroupRuleModel {
		return scorecardGroupRuleModel{
			Identifier: types.StringValue(identifier),
			Properties: jsontypes.NewNormalizedValue(properties),
			Relations:  jsontypes.NewNormalizedValue(relations),
		}
	}
	planned := []scorecardGroupRuleModel{rule("r1", `{"p":"x","ghost_rp":1}`, `{"ghost_rr":["t"],"cleared":[]}`)}
	stored := []scorecardGroupRuleModel{rule("r1", `{"p":"x"}`, `{}`)}
	issues := strings.Join(scorecardGroupRuleKeyIssues("rules", planned, stored, nil), "\n")
	for _, want := range []string{
		`Port did not keep key "ghost_rp" in rules rule "r1" properties.`,
		`Port did not keep key "ghost_rr" in rules rule "r1" relations.`,
	} {
		if !strings.Contains(issues, want) {
			t.Errorf("issues %q lack %q", issues, want)
		}
	}
	if strings.Contains(issues, "cleared") || strings.Contains(issues, `"p"`) {
		t.Errorf("a kept key and a cleared configured key must not be named: %s", issues)
	}
}

// Port returns the keys of a condition in an order of its own, and a custom property or relation nobody set as null
// or []. Importing must store the canonical text of the JSON (ImportStateVerify compares the text with the state
// written after the create) and no empty setting.
func TestScorecardGroupProject_ImportCanonicalJSONAndEmptyKeys(t *testing.T) {
	body := `{"identifier":"grp","title":"G","blueprints":["a","b"],
		"rules":[{"identifier":"r","title":"R","level":"Gold",
			"query":{"combinator":"and","conditions":[{"value":"production","operator":"=","property":"environment","extra":{"z":1,"a":[2,{"y":1.50,"b":null}]}}]},
			"properties":{"custom":"x","unset":null},"relations":{"team":[],"owner":["t1"]}}],
		"groupProperties":{"prop":null},"groupRelations":{"rel":[]},
		"scorecardProperties":{"prop":"v","other":null},"scorecardRelations":{"rel":["t1"]}}`
	got := testScorecardGroupProject(t, body, nil, scorecardGroupProjectAll)

	if v, ok := got["group_properties"]; ok && v != nil {
		t.Errorf("group_properties = %v, want null: its only key is empty", v)
	}
	if v, ok := got["group_relations"]; ok && v != nil {
		t.Errorf("group_relations = %v, want null: its only key is empty", v)
	}
	if want := `{"prop":"v"}`; got["scorecard_properties"] != want {
		t.Errorf("scorecard_properties = %v, want %s", got["scorecard_properties"], want)
	}
	if want := `{"rel":["t1"]}`; got["scorecard_relations"] != want {
		t.Errorf("scorecard_relations = %v, want %s", got["scorecard_relations"], want)
	}
	rules, _ := got["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("rules = %v", got["rules"])
	}
	rule, _ := rules[0].(map[string]any)
	if want := `{"custom":"x"}`; rule["properties"] != want {
		t.Errorf("rule properties = %v, want %s", rule["properties"], want)
	}
	if want := `{"owner":["t1"]}`; rule["relations"] != want {
		t.Errorf("rule relations = %v, want %s", rule["relations"], want)
	}
	query, _ := rule["query"].(map[string]any)
	conditions, _ := query["conditions"].([]any)
	if len(conditions) != 1 {
		t.Fatalf("conditions = %v", query["conditions"])
	}
	want := `{"extra":{"a":[2,{"b":null,"y":1.50}],"z":1},"operator":"=","property":"environment","value":"production"}`
	if conditions[0] != want {
		t.Errorf("condition = %v, want %s", conditions[0], want)
	}
}

// testScorecardGroupRuleWith is a rule with its properties and relations maps (JSON text; empty text leaves the
// attribute null).
func testScorecardGroupRuleWith(identifier, properties, relations string) map[string]any {
	rule := testScorecardGroupRule(identifier, "Basic", testScorecardGroupSortedOwnerCondition)
	if properties != "" {
		rule["properties"] = properties
	}
	if relations != "" {
		rule["relations"] = relations
	}
	return rule
}

// V-U17: an owned map is sent as planned, exactly, with no null for a key the plan removes; an unowned
// map is never sent, whatever the prior state holds. Expected bodies are written from SoW Rev3 and the plan.
func TestScorecardGroupBody_Ownership(t *testing.T) {
	ctx := context.Background()
	sharedWith := func(extra map[string]any) map[string]any {
		attrs := map[string]any{
			"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
			"blueprints": []any{"a", "b"}, "rules": []any{testScorecardGroupRule("r1", "Basic", testScorecardGroupOwnerCondition)},
		}
		for k, v := range extra {
			attrs[k] = v
		}
		return attrs
	}
	// build returns the body of a write: plan and prior are the planned and prior values, config what the
	// configuration sets (the ownership).
	build := func(t *testing.T, plan, prior, config map[string]any) map[string]any {
		t.Helper()
		p := testScorecardGroupModelOf(t, plan)
		var q *scorecardGroupModel
		if prior != nil {
			m := testScorecardGroupModelOf(t, prior)
			q = &m
		}
		body, diags := buildScorecardGroupBody(ctx, &p, q, testScorecardGroupOwn(t, config))
		if diags.HasError() {
			t.Fatal(diags)
		}
		return body
	}

	cases := []struct {
		name               string
		plan, prior, owned map[string]any
		want               string // groupProperties as JSON, "" when the key is absent
	}{
		{"owned key kept", map[string]any{"group_properties": `{"a":1}`}, sharedWith(map[string]any{"group_properties": `{"a":1}`}), nil, `{"a":1}`},
		{"owned: a prior-only key is left out, never nulled", map[string]any{"group_properties": `{"a":1}`}, sharedWith(map[string]any{"group_properties": `{"a":1,"b":2}`}), nil, `{"a":1}`},
		{"owned empty map clears", map[string]any{"group_properties": `{}`}, sharedWith(map[string]any{"group_properties": `{"x":1}`}), nil, `{}`},
		{"owned configured null value kept", map[string]any{"group_properties": `{"r":null}`}, nil, nil, `{"r":null}`},
		{"unowned map holding the prior value is not sent", map[string]any{"group_properties": `{"a":1}`}, sharedWith(map[string]any{"group_properties": `{"a":1}`}), map[string]any{}, ""},
		{"unowned map planned unknown on create is not sent", map[string]any{"group_properties": testScorecardGroupUnknown{}}, nil, map[string]any{}, ""},
		{"owned on create", map[string]any{"group_properties": `{"a":1}`}, nil, nil, `{"a":1}`},
	}
	for _, c := range cases {
		t.Run("group_properties "+c.name, func(t *testing.T) {
			plan := sharedWith(c.plan)
			config := plan
			if c.owned != nil {
				config = sharedWith(c.owned)
			}
			body := build(t, plan, c.prior, config)
			got, has := body["groupProperties"]
			if c.want == "" {
				if has {
					t.Fatalf("groupProperties must be absent, got %s", testScorecardGroupJSON(t, got))
				}
				return
			}
			if !has {
				t.Fatalf("groupProperties missing, want %s", c.want)
			}
			testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, got), c.want)
		})
	}

	t.Run("each of the four maps follows its own ownership", func(t *testing.T) {
		plan := sharedWith(map[string]any{
			"group_properties": `{"a":1}`, "scorecard_properties": `{"c":1}`, "group_relations": `{"g":["t"]}`, "scorecard_relations": `{"p":["t"]}`,
		})
		config := sharedWith(map[string]any{"group_properties": `{"a":1}`, "scorecard_relations": `{"p":["t"]}`})
		body := build(t, plan, plan, config)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupProperties"]), `{"a":1}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["scorecardRelations"]), `{"p":["t"]}`)
		for _, key := range []string{"scorecardProperties", "groupRelations"} {
			if _, has := body[key]; has {
				t.Errorf("%s is unowned and must be absent: %s", key, testScorecardGroupJSON(t, body))
			}
		}
	})

	ruleOf := func(t *testing.T, body map[string]any, member, identifier string) map[string]any {
		t.Helper()
		var rules []any
		if member == "" {
			rules, _ = body["rules"].([]any)
		} else {
			members, _ := body["scorecards"].(map[string]any)
			entry, _ := members[member].(map[string]any)
			rules, _ = entry["rules"].([]any)
		}
		for _, rule := range rules {
			if entry, _ := rule.(map[string]any); entry["identifier"] == identifier {
				return entry
			}
		}
		t.Fatalf("rule %q not in the body %s", identifier, testScorecardGroupJSON(t, body))
		return nil
	}
	rulesOf := func(properties, relations string, identifiers ...string) []any {
		var out []any
		for _, id := range identifiers {
			out = append(out, testScorecardGroupRuleWith(id, properties, relations))
		}
		return out
	}
	perBlueprint := func(service, team []any) map[string]any {
		return map[string]any{
			"identifier": "g", "title": "G", "levels": testScorecardGroupLevels(),
			"scorecards": map[string]any{"service": map[string]any{"rules": service}, "team": map[string]any{"rules": team}},
		}
	}
	jsonOf := func(t *testing.T, rule map[string]any, key string) string {
		t.Helper()
		value, has := rule[key]
		if !has {
			return ""
		}
		return testScorecardGroupJSON(t, value)
	}

	// Port clears a rule map that an update leaves out), so every rule's maps are
	// owned: a planned map is sent as planned and a map the plan holds as null is left out of the rule, which is
	// how the plan's removal reaches Port.
	t.Run("shared rule maps: always owned, a null map is absent", func(t *testing.T) {
		prior := sharedWith(map[string]any{"rules": rulesOf(`{"x":"1","y":"2"}`, `{"r":["t"]}`, "r1")})
		plan := sharedWith(map[string]any{"rules": rulesOf(`{"x":"1"}`, "", "r1")}) // relations not set: planned null, removed
		rule := ruleOf(t, build(t, plan, prior, plan), "", "r1")
		testScorecardGroupJSONEqual(t, jsonOf(t, rule, "properties"), `{"x":"1"}`)
		if _, has := rule["relations"]; has {
			t.Errorf("a rule relations map planned null must be absent: %s", testScorecardGroupJSON(t, rule))
		}
		kept := sharedWith(map[string]any{"rules": rulesOf(`{"x":"1"}`, `{"r":["t"]}`, "r1")})
		testScorecardGroupJSONEqual(t, jsonOf(t, ruleOf(t, build(t, kept, prior, kept), "", "r1"), "relations"), `{"r":["t"]}`)
	})
	t.Run("per member rule maps: every rule of every member is owned", func(t *testing.T) {
		plan := perBlueprint(rulesOf(`{"x":"1"}`, "", "r1"), rulesOf(`{"x":"1","ext":"2"}`, "", "r1"))
		body := build(t, plan, plan, plan)
		testScorecardGroupJSONEqual(t, jsonOf(t, ruleOf(t, body, "service", "r1"), "properties"), `{"x":"1"}`)
		testScorecardGroupJSONEqual(t, jsonOf(t, ruleOf(t, body, "team", "r1"), "properties"), `{"x":"1","ext":"2"}`)
	})
	t.Run("a rule that is new sends only what the configuration sets", func(t *testing.T) {
		prior := sharedWith(map[string]any{"rules": rulesOf(`{"x":"1","y":"2"}`, "", "r1")})
		plan := sharedWith(map[string]any{"rules": append(rulesOf(`{"x":"1"}`, "", "r1"), testScorecardGroupRuleWith("r2", "", ""))})
		body := build(t, plan, prior, plan)
		if _, has := ruleOf(t, body, "", "r2")["properties"]; has {
			t.Errorf("a new rule with no properties sends none: %s", testScorecardGroupJSON(t, body))
		}
		testScorecardGroupJSONEqual(t, jsonOf(t, ruleOf(t, body, "", "r1"), "properties"), `{"x":"1"}`)
	})
	t.Run("D15: a plan that differs from the prior state only in an unowned map has the same body", func(t *testing.T) {
		config := sharedWith(map[string]any{"group_properties": `{"a":1}`})
		prior := sharedWith(map[string]any{"group_properties": `{"a":1}`, "group_relations": `{"$team":["t"]}`})
		plan := sharedWith(map[string]any{"group_properties": `{"a":1}`, "group_relations": testScorecardGroupUnknown{}})
		own := testScorecardGroupOwn(t, config)
		p, q := testScorecardGroupModelOf(t, plan), testScorecardGroupModelOf(t, prior)
		body, diags := buildScorecardGroupBody(ctx, &p, &q, own)
		priorBody, priorDiags := buildScorecardGroupBody(ctx, &q, &q, own)
		if diags.HasError() || priorDiags.HasError() {
			t.Fatal(diags, priorDiags)
		}
		if !scorecardGroupBodiesEqual(body, priorBody) {
			t.Errorf("bodies differ:\n%s\n%s", testScorecardGroupJSON(t, body), testScorecardGroupJSON(t, priorBody))
		}
	})
}
