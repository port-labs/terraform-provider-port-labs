// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func TestScorecardImportIDParser(t *testing.T) {
	good := map[string][2]string{
		"service,quality":         {"service", "quality"},
		"a:b/c,d:e/f":             {"a:b/c", "d:e/f"},
		"bp,id=with'quote":        {"bp", "id=with'quote"},
		"back\\slash,sc\\orecard": {"back\\slash", "sc\\orecard"},
	}
	for id, want := range good {
		blueprint, identifier, err := scorecardParseImportID(id)
		if err != nil || blueprint != want[0] || identifier != want[1] {
			t.Errorf("%q = %q, %q, %v; want %v", id, blueprint, identifier, err, want)
		}
	}
	for _, id := range []string{"", "bp", "bp:sc", "bp,sc,x", ",sc", "bp,", "bp,.."} {
		_, _, err := scorecardParseImportID(id)
		if err == nil || !strings.Contains(err.Error(), "<blueprint>,<identifier>") {
			t.Errorf("%q must be refused with the expected format, got %v", id, err)
		}
	}
}

func TestScorecardImportPrefersIdentity(t *testing.T) {
	h := newScorecardHarness(t)
	identity, err := tfprotov6.NewDynamicValue(h.identity, tftypes.NewValue(h.identity, map[string]tftypes.Value{
		"blueprint":  tftypes.NewValue(tftypes.String, "service"),
		"identifier": tftypes.NewValue(tftypes.String, "quality"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	result, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: scorecardTestType, ID: "this is ignored", Identity: &tfprotov6.ResourceIdentityData{IdentityData: &identity},
	})
	if err != nil {
		t.Fatal(err)
	}
	scorecardNoErrors(t, "identity import", result.Diagnostics)
	if len(result.ImportedResources) != 1 {
		t.Fatalf("imported %d resources", len(result.ImportedResources))
	}
	if blueprint, _ := h.stateString(result.ImportedResources[0].State, "blueprint"); blueprint != "service" {
		t.Errorf("blueprint = %q", blueprint)
	}
	if id, _ := h.stateString(result.ImportedResources[0].State, "identifier"); id != "quality" {
		t.Errorf("identifier = %q", id)
	}
}

func TestScorecardImportRefusesMalformedIDs(t *testing.T) {
	h := newScorecardHarness(t)
	for _, id := range []string{"bp:sc", "bp,sc,x", ",sc", "bp,"} {
		result := h.importByID(id)
		diagnostic := scorecardHasError(result.Diagnostics)
		if diagnostic == nil || !strings.Contains(diagnostic.Detail, "<blueprint>,<identifier>") {
			t.Errorf("%q must be refused, naming the format: %+v", id, result.Diagnostics)
		}
	}
}

func TestScorecardWriteErrorsMapToAttributes(t *testing.T) {
	model := scorecardModel{Blueprint: types.StringValue("service"), Identifier: types.StringValue("quality")}
	paths := func(diags diag.Diagnostics) []string {
		var out []string
		for _, d := range diags {
			if withPath, ok := d.(diag.DiagnosticWithPath); ok {
				out = append(out, withPath.Path().String())
			} else {
				out = append(out, "(no attribute)")
			}
		}
		return out
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"404 points at the blueprint", &portclient.ScorecardAPIError{StatusCode: 404, Message: "missing", TraceID: "t1"}, path.Root("blueprint").String()},
		{"422 with a details path points at its first element", &portclient.ScorecardAPIError{StatusCode: 422, Message: "bad level", DetailsPath: []any{"rules", float64(0), "level"}}, path.Root("rules").String()},
		{"422 with a filter path", &portclient.ScorecardAPIError{StatusCode: 422, Message: "bad", DetailsPath: []any{"filter"}}, path.Root("filter").String()},
		{"422 without details points at the rules", &portclient.ScorecardAPIError{StatusCode: 422, Message: "bad"}, path.Root("rules").String()},
		{"400 with an unknown path points at the rules", &portclient.ScorecardAPIError{StatusCode: 400, Message: "bad", DetailsPath: []any{"nonsense"}}, path.Root("rules").String()},
		{"500 is an error without attribute", &portclient.ScorecardAPIError{StatusCode: 500, Message: "boom"}, "(no attribute)"},
		{"429 is an error without attribute", &portclient.ScorecardAPIError{StatusCode: 429, Message: "slow"}, "(no attribute)"},
		{"a transport error is an error without attribute", errors.New("connection reset"), "(no attribute)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var diags diag.Diagnostics
			scorecardAddWriteError(&diags, "Creating the scorecard", model, tc.err)
			got := paths(diags)
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("diagnostic at %v, want %s", got, tc.want)
			}
			if !strings.Contains(diags[0].Detail(), tc.err.Error()) {
				t.Errorf("the diagnostic must carry Port's message and trace id: %q", diags[0].Detail())
			}
		})
	}
}

func TestScorecardConflictDiagnosticNamesImportCommand(t *testing.T) {
	h := newScorecardHarness(t)
	h.port.seed("service", map[string]any{"identifier": "quality", "title": "Other", "rules": []any{}})
	result := h.apply(nil, scorecardMinimalConfig, h.plan(nil, nil, scorecardMinimalConfig))
	diagnostic := scorecardHasError(result.Diagnostics)
	if diagnostic == nil || diagnostic.Attribute == nil || !strings.Contains(diagnostic.Detail, "terraform import port_scorecard.<name> \"service,quality\"") {
		t.Fatalf("want an identifier attribute error with the import command, got %+v", result.Diagnostics)
	}
	if got := diagnostic.Attribute.String(); !strings.Contains(got, "identifier") {
		t.Errorf("the error must point at identifier: %s", got)
	}
}

// scorecardPlanModel decodes a configuration through the real schema, the way the framework hands a plan to Create.
func scorecardPlanModel(t *testing.T, config string, unknown ...string) scorecardModel {
	t.Helper()
	ctx := context.Background()
	schema := scorecardResourceSchema()
	typ := schema.Type().TerraformType(ctx)
	decoded, err := (&tfprotov6.DynamicValue{JSON: []byte(config)}).Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]tftypes.Value
	if err := decoded.As(&fields); err != nil {
		t.Fatal(err)
	}
	attrTypes := typ.(tftypes.Object).AttributeTypes
	for _, name := range unknown {
		fields[name] = tftypes.NewValue(attrTypes[name], tftypes.UnknownValue)
	}
	var model scorecardModel
	plan := tfsdk.Plan{Schema: schema, Raw: tftypes.NewValue(typ, fields)}
	if diags := plan.Get(ctx, &model); diags.HasError() {
		t.Fatal(diags)
	}
	return model
}

const scorecardCustomConfig = `{
  "blueprint": "service", "identifier": "quality", "title": "Quality",
  "properties": "{\"tier\":\"gold\"}",
  "relations": "{\"owner\":\"team-a\",\"group\":\"g\"}",
  "filter": {"combinator": "and", "conditions": ["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]},
  "levels": [{"title": "Gold", "color": "gold"}],
  "rules": [{"identifier": "a", "title": "A", "level": "Gold", "description": "d",
    "properties": "{\"p\":1}", "relations": "{\"r\":[\"x\"],\"scorecard\":\"s\"}",
    "query": {"combinator": "or", "conditions": ["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]}}]
}`

func TestScorecardExpandSendsTheCompleteObject(t *testing.T) {
	ctx := context.Background()
	plan := scorecardPlanModel(t, scorecardCustomConfig)
	body, diags := scorecardExpand(ctx, plan, nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	encoded, _ := json.Marshal(body)
	var got map[string]any
	_ = json.Unmarshal(encoded, &got)
	for _, key := range []string{"identifier", "title", "rules", "filter", "levels", "properties", "relations"} {
		if _, ok := got[key]; !ok {
			t.Errorf("the body must carry %s: %s", key, encoded)
		}
	}
	relations, _ := got["relations"].(map[string]any)
	if _, sent := relations["group"]; sent || relations["owner"] != "team-a" {
		t.Errorf("the group relation is managed by Port and must never be sent: %v", relations)
	}
	rules, _ := got["rules"].([]any)
	rule, _ := rules[0].(map[string]any)
	ruleRelations, _ := rule["relations"].(map[string]any)
	if _, sent := ruleRelations["scorecard"]; sent || rule["description"] != "d" {
		t.Errorf("the scorecard relation of a rule is managed by Port and must never be sent: %v", rule)
	}
	for _, audit := range []string{"createdAt", "createdBy", "updatedAt", "updatedBy"} {
		if _, ok := got[audit]; ok {
			t.Errorf("audit field %s must not be sent", audit)
		}
	}
}

func TestScorecardExpandSendsExplicitEmptiesAndKeepsTheLadder(t *testing.T) {
	ctx := context.Background()
	config := `{"blueprint":"service","identifier":"quality","title":"Quality","rules":[{"identifier":"a","title":"A","level":"Gold","query":{"combinator":"and","conditions":["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]}}]}`
	prior := scorecardPlanModel(t, scorecardCustomConfig)

	update, diags := scorecardExpand(ctx, scorecardPlanModel(t, config, "levels"), &prior)
	if diags.HasError() {
		t.Fatal(diags)
	}
	encoded, _ := json.Marshal(update)
	var got map[string]any
	_ = json.Unmarshal(encoded, &got)
	if _, ok := got["filter"]; ok {
		t.Errorf("a filter that is not configured must be left out so that the PUT clears it: %s", encoded)
	}
	if got["properties"] == nil || got["relations"] == nil || len(got["properties"].(map[string]any)) != 0 {
		t.Errorf("properties and relations are sent as explicit empty objects: %s", encoded)
	}
	rule := got["rules"].([]any)[0].(map[string]any)
	if rule["properties"] == nil || rule["relations"] == nil {
		t.Errorf("rule properties and relations are sent as explicit empty objects: %s", encoded)
	}
	if levels, _ := got["levels"].([]any); len(levels) != 1 || levels[0].(map[string]any)["title"] != "Gold" {
		t.Errorf("an unconfigured ladder keeps the levels of prior state: %s", encoded)
	}

	create, diags := scorecardExpand(ctx, scorecardPlanModel(t, config, "levels"), nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if len(create.Levels) != 0 {
		t.Errorf("a create without configured levels sends none: %s", create.Levels)
	}
}

func TestScorecardExpandClearsARemovedRuleDescription(t *testing.T) {
	ctx := context.Background()
	prior := scorecardPlanModel(t, scorecardCustomConfig)
	config := `{"blueprint":"service","identifier":"quality","title":"Quality","rules":[{"identifier":"a","title":"A","level":"Gold","query":{"combinator":"and","conditions":["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]}},{"identifier":"b","title":"B","level":"Gold","query":{"combinator":"and","conditions":["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]}}]}`
	plan := scorecardPlanModel(t, config, "levels")

	update, diags := scorecardExpand(ctx, plan, &prior)
	if diags.HasError() {
		t.Fatal(diags)
	}
	var sent []map[string]any
	if err := json.Unmarshal(update.Rules, &sent); err != nil {
		t.Fatal(err)
	}
	if description, present := sent[0]["description"]; !present || description != "" {
		t.Errorf("a rule that had a description and has none now must send an empty one: %v", sent[0])
	}
	if _, present := sent[1]["description"]; present {
		t.Errorf("a rule that never had a description must not send one: %v", sent[1])
	}

	create, diags := scorecardExpand(ctx, plan, nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if strings.Contains(string(create.Rules), "description") {
		t.Errorf("a create sends no description for a rule without one: %s", create.Rules)
	}
}

func scorecardFlattenTestCard(rules, extra string) *portclient.Scorecard {
	card := &portclient.Scorecard{Identifier: "quality", Title: "Quality", Rules: json.RawMessage(rules)}
	if extra != "" {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(extra), &fields); err != nil {
			panic(err)
		}
		card.Properties, card.Relations, card.Filter, card.Levels = fields["properties"], fields["relations"], fields["filter"], fields["levels"]
	}
	return card
}

func scorecardFlattenedRuleIDs(t *testing.T, state scorecardModel) []string {
	t.Helper()
	var ids []string
	for _, element := range state.Rules.Elements() {
		attrs := element.(types.Object).Attributes()
		ids = append(ids, attrs["identifier"].(types.String).ValueString())
	}
	return ids
}

func scorecardFlattenedRule(state scorecardModel, index int) map[string]attr.Value {
	return state.Rules.Elements()[index].(types.Object).Attributes()
}

const scorecardFlattenTestQuery = `"query":{"combinator":"and","conditions":[{"property":"x","operator":"isEmpty"}]}`

func TestScorecardFlattenKeepsTheOrderOfTheConfiguration(t *testing.T) {
	ctx := context.Background()
	prior := scorecardPlanModel(t, `{"blueprint":"service","identifier":"quality","title":"Quality","rules":[
	  {"identifier":"a","title":"A","level":"Gold","query":{"combinator":"and","conditions":["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]}},
	  {"identifier":"b","title":"B","level":"Gold","query":{"combinator":"and","conditions":["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]}},
	  {"identifier":"c","title":"C","level":"Gold","query":{"combinator":"and","conditions":["{\"operator\":\"isEmpty\",\"property\":\"x\"}"]}}]}`)
	rule := func(id string) string {
		return `{"identifier":"` + id + `","title":"T","level":"Gold",` + scorecardFlattenTestQuery + "}"
	}
	card := scorecardFlattenTestCard("["+rule("c")+","+rule("a")+","+rule("d")+","+rule("b")+"]", "")
	state, diags := scorecardFlatten(ctx, card, types.StringValue("service"), &prior)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got := strings.Join(scorecardFlattenedRuleIDs(t, state), ","); got != "a,b,c,d" {
		t.Fatalf("rules = %s, want a,b,c,d: prior order first, new rules after", got)
	}
	noPrior, _ := scorecardFlatten(ctx, card, types.StringValue("service"), nil)
	if got := strings.Join(scorecardFlattenedRuleIDs(t, noPrior), ","); got != "c,a,d,b" {
		t.Fatalf("without a prior the rules keep Port's order, got %s", got)
	}
}

func TestScorecardFlattenOmitsWhatPortAddsOnItsOwn(t *testing.T) {
	ctx := context.Background()
	rules := `[{"identifier":"a","title":"A","description":"","level":"Gold","query":{"combinator":"and","conditions":[{"property":"x","operator":"isEmpty"}]},"properties":{},"relations":{"scorecard":"quality","$team":[]}}]`
	card := scorecardFlattenTestCard(rules, `{"properties":{"a":null},"relations":{"group":"g","$team":[]},"filter":null}`)
	state, diags := scorecardFlatten(ctx, card, types.StringValue("service"), nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if !state.Properties.IsNull() || !state.Relations.IsNull() || !state.Filter.IsNull() {
		t.Errorf("empty server values must be null: %v %v %v", state.Properties, state.Relations, state.Filter)
	}
	rule := scorecardFlattenedRule(state, 0)
	for _, name := range []string{"description", "properties", "relations"} {
		if !rule[name].IsNull() {
			t.Errorf("rule %s must be null, got %v", name, rule[name])
		}
	}
	conditions := rule["query"].(types.Object).Attributes()["conditions"].(types.List).Elements()
	if len(conditions) != 1 || conditions[0].(jsontypes.Normalized).ValueString() != `{"operator":"isEmpty","property":"x"}` {
		t.Errorf("conditions are stored as canonical JSON: %v", conditions)
	}

	configured := scorecardPlanModel(t, `{"blueprint":"service","identifier":"quality","title":"Quality","properties":"{}","rules":[{"identifier":"a","title":"A","description":"","level":"Gold","query":{"combinator":"and","conditions":["{\"property\":\"x\",\"operator\":\"isEmpty\"}"]}}]}`)
	again, _ := scorecardFlatten(ctx, card, types.StringValue("service"), &configured)
	if again.Properties.IsNull() || again.Properties.ValueString() != "{}" {
		t.Errorf("a configured empty object stays as configured, got %v", again.Properties)
	}
	if got := scorecardFlattenedRule(again, 0)["description"]; got.IsNull() || got.(types.String).ValueString() != "" {
		t.Errorf("a configured empty description stays as configured, got %v", got)
	}
	reordered := scorecardFlattenedRule(again, 0)["query"].(types.Object).Attributes()["conditions"].(types.List).Elements()[0].(jsontypes.Normalized).ValueString()
	if reordered != `{"property":"x","operator":"isEmpty"}` {
		t.Errorf("a condition equal to the configured one keeps the configured text, got %s", reordered)
	}
}

func TestScorecardFlattenDropsManagedKeysAndReadsCustomFields(t *testing.T) {
	ctx := context.Background()
	rules := `[{"identifier":"a","title":"A","level":"Gold",` + scorecardFlattenTestQuery + `,"properties":{"p":1},"relations":{"scorecard":"quality","r":["x"]}}]`
	card := scorecardFlattenTestCard(rules, `{"properties":{"tier":"gold"},"relations":{"group":"g","owner":"team-a"}}`)
	state, diags := scorecardFlatten(ctx, card, types.StringValue("service"), nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if state.Relations.ValueString() != `{"owner":"team-a"}` || state.Properties.ValueString() != `{"tier":"gold"}` {
		t.Errorf("scorecard custom fields: %v %v", state.Properties, state.Relations)
	}
	rule := scorecardFlattenedRule(state, 0)
	if rule["relations"].(jsontypes.Normalized).ValueString() != `{"r":["x"]}` || rule["properties"].(jsontypes.Normalized).ValueString() != `{"p":1}` {
		t.Errorf("rule custom fields: %v %v", rule["properties"], rule["relations"])
	}
	semantic := scorecardPlanModel(t, scorecardCustomConfig)
	again, _ := scorecardFlatten(ctx, scorecardFlattenTestCard(rules, `{"properties":{"tier":"gold"},"relations":{"group":"g","owner":"team-a"}}`), types.StringValue("service"), &semantic)
	if again.Properties.ValueString() != semantic.Properties.ValueString() {
		t.Errorf("custom fields equal to the configured ones keep the configured text, got %s", again.Properties.ValueString())
	}
}

func TestScorecardFlattenLevelsAndAuditFields(t *testing.T) {
	ctx := context.Background()
	created, updated := "2026-01-02T03:04:05.000Z", "2026-01-03T03:04:05.000Z"
	by := "someone"
	card := scorecardFlattenTestCard("[]", `{"levels":[{"title":"Z","color":"red"},{"title":"A","color":"blue"}]}`)
	card.CreatedAt, card.UpdatedAt, card.CreatedBy = &created, &updated, &by
	state, diags := scorecardFlatten(ctx, card, types.StringValue("service"), nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	levels := state.Levels.Elements()
	if len(levels) != 2 || levels[0].(types.Object).Attributes()["title"].(types.String).ValueString() != "Z" {
		t.Errorf("levels keep the order Port returns: %v", state.Levels)
	}
	if state.CreatedAt.ValueString() != created || state.UpdatedAt.ValueString() != updated || state.CreatedBy.ValueString() != by || !state.UpdatedBy.IsNull() {
		t.Errorf("audit fields: %v %v %v %v", state.CreatedAt, state.UpdatedAt, state.CreatedBy, state.UpdatedBy)
	}
	bare, _ := scorecardFlatten(ctx, scorecardFlattenTestCard("[]", ""), types.StringValue("service"), nil)
	if !bare.Levels.IsNull() || !bare.CreatedAt.IsNull() || !bare.UpdatedBy.IsNull() {
		t.Errorf("values Port does not return are known nulls: %v %v", bare.Levels, bare.CreatedAt)
	}
}

// An audit timestamp the spec does not declare must give an error diagnostic naming the field, never a panic.
func TestScorecardFlattenReportsAnUnexpectedTimestampAsADiagnostic(t *testing.T) {
	card := scorecardFlattenTestCard("[]", "")
	bad, good := "2026-01-02 03:04:05", "2026-01-02T03:04:05Z"
	card.CreatedAt, card.UpdatedAt = &bad, &good
	_, diags := scorecardFlatten(context.Background(), card, types.StringValue("service"), nil)
	if !diags.HasError() || len(diags.Errors()) != 1 || !strings.Contains(diags.Errors()[0].Summary(), "created_at") {
		t.Fatalf("want one error diagnostic naming created_at, got %v", diags)
	}
	card.CreatedAt, card.UpdatedAt = &good, &bad
	_, diags = scorecardFlatten(context.Background(), card, types.StringValue("service"), nil)
	if !diags.HasError() || !strings.Contains(diags.Errors()[0].Summary(), "updated_at") {
		t.Fatalf("want an error diagnostic naming updated_at, got %v", diags)
	}
}
