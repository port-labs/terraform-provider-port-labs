// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const scorecardRichConfig = `{
  "blueprint": "service",
  "identifier": "quality",
  "title": "Quality",
  "filter": {"combinator": "or", "conditions": ["{\"operator\":\"in\",\"property\":\"tier\",\"value\":[\"gold\",\"silver\"]}"]},
  "rules": [
    {"identifier": "alpha", "title": "Alpha", "description": "First", "level": "Gold",
     "query": {"combinator": "and", "conditions": ["{\"operator\":\"isNotEmpty\",\"property\":\"$team\"}", "{\"operator\":\"contains\",\"property\":\"name\",\"value\":\"svc\"}"]}},
    {"identifier": "beta", "title": "Beta", "level": "Silver",
     "query": {"combinator": "or", "conditions": ["{\"not\":true,\"operator\":\"isEmpty\",\"relation\":\"owner\"}"]}}
  ]
}`

// scorecardReorder is the answer of a Port that returns the rules in another order and adds a default.
func scorecardReorder(card map[string]any) map[string]any {
	if rules, ok := card["rules"].([]any); ok && len(rules) > 1 {
		reversed := make([]any, len(rules))
		for i, rule := range rules {
			reversed[len(rules)-1-i] = rule
		}
		card["rules"] = reversed
	}
	return card
}

func TestReviewScorecard_CreateReadParity(t *testing.T) {
	typ := newScorecardHarness(t).resourceType()
	for _, tc := range []struct {
		name          string
		view          func(map[string]any) map[string]any
		importMatches bool
	}{
		{"Port keeps the order of the rules", nil, true},
		{"Port reorders the rules", scorecardReorder, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newScorecardHarness(t)
			h.port.setView(tc.view)
			created := h.create(scorecardRichConfig)
			read := h.read(created.NewState, created.NewIdentity)
			createdState, err := created.NewState.Unmarshal(typ)
			if err != nil {
				t.Fatal(err)
			}
			readState, err := read.NewState.Unmarshal(typ)
			if err != nil {
				t.Fatal(err)
			}
			if !readState.Equal(createdState) {
				t.Fatalf("Read state differs from Create state:\n%s\n%s", readState, createdState)
			}
			imported := h.importByID("service,quality")
			scorecardNoErrors(t, "import", imported.Diagnostics)
			if len(imported.ImportedResources) != 1 {
				t.Fatalf("import returned %d resources", len(imported.ImportedResources))
			}
			fromImport := h.read(imported.ImportedResources[0].State, imported.ImportedResources[0].Identity)
			importState, err := fromImport.NewState.Unmarshal(typ)
			if err != nil {
				t.Fatal(err)
			}
			if tc.importMatches && !importState.Equal(createdState) {
				t.Fatalf("Import and Read state differs from Create state:\n%s\n%s", importState, createdState)
			}
			if !tc.importMatches {
				// Without a prior order, Import reports the rules in the order Port returns them.
				rules := h.fields(fromImport.NewState, typ)["rules"]
				var elements []tftypes.Value
				if err := rules.As(&elements); err != nil || len(elements) != 2 {
					t.Fatalf("imported rules: %v, %v", rules, err)
				}
			}
			levels := h.fields(created.NewState, typ)["levels"]
			var elements []tftypes.Value
			if err := levels.As(&elements); err != nil || len(elements) != 4 {
				t.Fatalf("the server default levels must be in state, got %v (%v)", levels, err)
			}
			log := h.port.log()
			if len(log) != 4 || log[0].method != "POST" || log[1].method != "GET" || log[2].method != "GET" || log[3].method != "GET" {
				t.Fatalf("expected POST then three GETs, got %+v", log)
			}
		})
	}
}

func TestReviewScorecard_EmptyServerValues(t *testing.T) {
	h := newScorecardHarness(t)
	h.port.setView(func(card map[string]any) map[string]any {
		card["filter"] = nil
		card["properties"] = map[string]any{}
		card["relations"] = map[string]any{"$team": []any{}, "group": nil}
		if rules, ok := card["rules"].([]any); ok {
			for _, rule := range rules {
				fields := rule.(map[string]any)
				fields["description"] = ""
				fields["properties"] = map[string]any{}
				fields["relations"] = map[string]any{"scorecard": "quality", "$team": []any{}}
			}
		}
		return card
	})
	typ := h.resourceType()
	state := h.create(scorecardMinimalConfig).NewState
	fields := h.fields(state, typ)
	for _, name := range []string{"filter", "properties", "relations"} {
		if !fields[name].IsNull() {
			t.Errorf("%s must be null, got %v", name, fields[name])
		}
	}
	var rules []tftypes.Value
	if err := fields["rules"].As(&rules); err != nil || len(rules) != 1 {
		t.Fatalf("rules: %v, %v", fields["rules"], err)
	}
	var rule map[string]tftypes.Value
	if err := rules[0].As(&rule); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"description", "properties", "relations"} {
		if !rule[name].IsNull() {
			t.Errorf("rule %s must be null, got %v", name, rule[name])
		}
	}
	read := h.read(state, nil)
	if text := read.NewState; text == nil {
		t.Fatal("read returned no state")
	}
	if encoded := string(scorecardMustJSON(t, h.fields(read.NewState, typ)["relations"])); strings.Contains(encoded, "{}") || strings.Contains(encoded, "null\"") {
		t.Errorf("relations must not be an empty object or the string null: %s", encoded)
	}
}

func scorecardMustJSON(t *testing.T, value tftypes.Value) []byte {
	t.Helper()
	encoded, err := json.Marshal(value.String())
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestReviewScorecard_VolatileValues(t *testing.T) {
	h := newScorecardHarness(t)
	created := h.create(scorecardMinimalConfig)
	typ := h.resourceType()
	before := h.fields(created.NewState, typ)
	changed := strings.Replace(scorecardMinimalConfig, `"title":"Quality"`, `"title":"Quality v2"`, 1)
	planned := h.plan(created.NewState, created.NewIdentity, changed)
	after := h.fields(planned.PlannedState, typ)
	for _, name := range []string{"updated_at", "updated_by", "levels"} {
		if after[name].IsKnown() {
			t.Errorf("%s changes on write or is not configured, so the plan must not promise it: %v", name, after[name])
		}
	}
	for _, name := range []string{"created_at", "created_by"} {
		if !after[name].Equal(before[name]) {
			t.Errorf("%s never changes after create and must be kept in the plan: %v vs %v", name, after[name], before[name])
		}
	}
	unchanged := h.plan(created.NewState, created.NewIdentity, scorecardMinimalConfig)
	if !h.fields(unchanged.PlannedState, typ)["updated_at"].Equal(before["updated_at"]) {
		t.Error("a plan without changes must keep updated_at")
	}
}

func TestReviewScorecard_NotFound(t *testing.T) {
	h := newScorecardHarness(t)
	created := h.create(scorecardMinimalConfig)
	if created.NewIdentity == nil {
		t.Fatal("create must return the identity")
	}
	h.port.setMissing(true)
	read := h.read(created.NewState, created.NewIdentity)
	null, err := read.NewState.IsNull()
	if err != nil || !null {
		t.Fatalf("a 404 read must remove the state: %v, %v", read.NewState, err)
	}
	warned := false
	for _, d := range read.Diagnostics {
		warned = warned || d.Severity == tfprotov6.DiagnosticSeverityWarning
	}
	if !warned {
		t.Error("a 404 read must warn")
	}
	if read.NewIdentity == nil {
		t.Fatal("a 404 read lost the identity")
	}
	identity, err := read.NewIdentity.IdentityData.Unmarshal(h.identity)
	if err != nil {
		t.Fatal(err)
	}
	var parts map[string]tftypes.Value
	if err := identity.As(&parts); err != nil {
		t.Fatal(err)
	}
	var blueprint, identifier string
	if err := parts["blueprint"].As(&blueprint); err != nil || blueprint != "service" {
		t.Fatalf("identity blueprint = %q, %v", blueprint, err)
	}
	if err := parts["identifier"].As(&identifier); err != nil || identifier != "quality" {
		t.Fatalf("identity identifier = %q, %v", identifier, err)
	}
	deleted, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: scorecardTestType, PriorState: created.NewState, PlannedState: h.value("null"), Config: h.value("null"), PlannedIdentity: created.NewIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}
	scorecardNoErrors(t, "delete of a scorecard that is gone", deleted.Diagnostics)
	source, err := os.ReadFile("scorecard_resource.go")
	if err != nil {
		t.Fatal(err)
	}
	_, deleteBody, _ := strings.Cut(string(source), "func (r *scorecardResource) Delete")
	deleteBody, _, _ = strings.Cut(deleteBody, "\nfunc ")
	if strings.Contains(deleteBody, "RemoveResource") {
		t.Error("Delete must not remove the resource from state itself")
	}
}

func TestReviewScorecard_WriteBody(t *testing.T) {
	h := newScorecardHarness(t)
	created := h.create(scorecardRichConfig)
	log := h.port.log()
	if len(log) != 2 || log[0].method != "POST" || log[1].method != "GET" {
		t.Fatalf("create must be POST then GET, got %+v", log)
	}
	post := log[0]
	if post.path != "/v1/blueprints/service/scorecards" || post.query != "" {
		t.Fatalf("POST goes to %q with query %q", post.path, post.query)
	}
	wantPost := `{"identifier":"quality","title":"Quality","properties":{},"relations":{},
	  "filter":{"combinator":"or","conditions":[{"property":"tier","operator":"in","value":["gold","silver"]}]},
	  "rules":[
	   {"identifier":"alpha","title":"Alpha","description":"First","level":"Gold","properties":{},"relations":{},
	    "query":{"combinator":"and","conditions":[{"property":"$team","operator":"isNotEmpty"},{"property":"name","operator":"contains","value":"svc"}]}},
	   {"identifier":"beta","title":"Beta","level":"Silver","properties":{},"relations":{},
	    "query":{"combinator":"or","conditions":[{"relation":"owner","operator":"isEmpty","not":true}]}}]}`
	scorecardSameJSON(t, "POST body", post.body, wantPost)
	if _, ok := post.body["levels"]; ok {
		t.Error("an unconfigured ladder must not be sent on create")
	}

	h.port.reset()
	changed := strings.Replace(scorecardRichConfig, `"title": "Quality"`, `"title": "Quality v2"`, 1)
	h.update(created, changed)
	log = h.port.log()
	if len(log) != 2 || log[0].method != "PUT" || log[1].method != "GET" {
		t.Fatalf("update must be PUT then GET with no GET before the PUT, got %+v", log)
	}
	if log[0].path != "/v1/blueprints/service/scorecards/quality" || log[0].query != "" {
		t.Fatalf("PUT goes to %q with query %q", log[0].path, log[0].query)
	}
	put := log[0].body
	if put["title"] != "Quality v2" {
		t.Errorf("PUT title: %v", put["title"])
	}
	if levels, ok := put["levels"].([]any); !ok || len(levels) != 4 {
		t.Errorf("PUT must keep the levels of prior state when they are not configured: %v", put["levels"])
	}
	for _, key := range []string{"createdAt", "createdBy", "updatedAt", "updatedBy"} {
		if _, ok := put[key]; ok {
			t.Errorf("PUT must not send %s", key)
		}
	}

	h.port.reset()
	noChange := h.plan(created.NewState, created.NewIdentity, scorecardRichConfig)
	if len(h.port.log()) != 0 {
		t.Fatalf("planning sends no request: %+v", h.port.log())
	}
	typ := h.resourceType()
	if !h.fields(noChange.PlannedState, typ)["title"].Equal(h.fields(created.NewState, typ)["title"]) {
		t.Error("an unchanged configuration must plan no change")
	}
	for _, request := range h.port.log() {
		if strings.Contains(request.path, "scorecard-groups") || strings.Contains(request.path, "enable-groups") {
			t.Errorf("the provider must never touch scorecard groups: %s", request.path)
		}
	}
}

func scorecardSameJSON(t *testing.T, name string, got map[string]any, want string) {
	t.Helper()
	var expected map[string]any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		gotJSON, _ := json.Marshal(got)
		t.Fatalf("%s = %s\nwant %s", name, gotJSON, want)
	}
}

func TestReviewScorecard_MinimalConfig(t *testing.T) {
	h := newScorecardHarness(t)
	created := h.create(scorecardMinimalConfig)
	if title, ok := h.stateString(created.NewState, "title"); !ok || title != "Quality" {
		t.Fatalf("title = %q, %v", title, ok)
	}
	config := h.value(`{"blueprint":"service","identifier":"quality"}`)
	valid, err := h.server.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{TypeName: scorecardTestType, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	scorecardNoErrors(t, "data source validate", valid.Diagnostics)
	read, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: scorecardTestType, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	scorecardNoErrors(t, "data source read", read.Diagnostics)
	data := h.fields(read.State, h.schema.DataSourceSchemas[scorecardTestType].ValueType())
	var title string
	if err := data["title"].As(&title); err != nil || title != "Quality" {
		t.Fatalf("data source title = %q, %v", title, err)
	}
}

func TestScorecardCreatedButUnreadableIsTrackedAsIdentityOnlyState(t *testing.T) {
	h := newScorecardHarness(t)
	h.port.setMissing(true)
	plan := h.plan(nil, nil, scorecardMinimalConfig)
	result := h.apply(nil, scorecardMinimalConfig, plan)
	if scorecardHasError(result.Diagnostics) == nil {
		t.Fatal("a create that cannot be read back must fail")
	}
	if result.NewState == nil || result.NewIdentity == nil {
		t.Fatal("the created scorecard must stay tracked")
	}
	fields := h.fields(result.NewState, h.resourceType())
	if id, ok := h.stateString(result.NewState, "identifier"); !ok || id != "quality" {
		t.Fatalf("identifier = %q", id)
	}
	for _, name := range []string{"title", "rules", "levels", "created_at", "updated_at"} {
		if !fields[name].IsNull() {
			t.Errorf("%s must not be copied from the plan into a partial state: %v", name, fields[name])
		}
	}
}

func TestScorecardCreateRefusesAnExistingScorecard(t *testing.T) {
	h := newScorecardHarness(t)
	h.port.seed("service", map[string]any{"identifier": "quality", "title": "Somebody else's", "rules": []any{}})
	plan := h.plan(nil, nil, scorecardMinimalConfig)
	result := h.apply(nil, scorecardMinimalConfig, plan)
	diagnostic := scorecardHasError(result.Diagnostics)
	if diagnostic == nil || !strings.Contains(diagnostic.Summary+diagnostic.Detail, "already exists") || !strings.Contains(diagnostic.Detail, "service,quality") {
		t.Fatalf("want an already-exists error with the import hint, got %+v", result.Diagnostics)
	}
	if result.NewState != nil {
		if null, _ := result.NewState.IsNull(); !null {
			t.Error("a refused create must leave no state")
		}
	}
}

// TestScorecardPlanIsEmptyWhenNothingChanged covers a configuration that omits `levels`: Terraform proposes null for
// them, and the plan must still equal state, or every apply is followed by a non-empty plan.
func TestScorecardPlanIsEmptyWhenNothingChanged(t *testing.T) {
	h := newScorecardHarness(t)
	created := h.create(scorecardMinimalConfig)
	typ := h.resourceType()

	unchanged := h.plan(created.NewState, created.NewIdentity, scorecardMinimalConfig)
	planned, err := unchanged.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	prior, err := created.NewState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	if !planned.Equal(prior) {
		t.Fatalf("planned state differs from state although nothing changed: planned %s, state %s", planned, prior)
	}

	changed := strings.Replace(scorecardMinimalConfig, `"title":"Quality"`, `"title":"Quality v2"`, 1)
	plan := h.plan(created.NewState, created.NewIdentity, changed)
	fields := h.fields(plan.PlannedState, typ)
	if fields["updated_at"].IsKnown() || fields["updated_by"].IsKnown() {
		t.Fatalf("a changed scorecard must plan its audit attributes as unknown: updated_at=%s updated_by=%s", fields["updated_at"], fields["updated_by"])
	}
}
