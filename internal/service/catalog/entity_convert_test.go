// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func entityTestAPI(t *testing.T, text string) *portclient.Entity {
	t.Helper()
	var e portclient.Entity
	if err := json.Unmarshal([]byte(text), &e); err != nil {
		t.Fatal(err)
	}
	return &e
}

func entityTestSet(values ...string) types.Set {
	elems := make([]attr.Value, len(values))
	for i, v := range values {
		elems[i] = types.StringValue(v)
	}
	return types.SetValueMust(types.StringType, elems)
}

func entityTestModel() entityModel {
	return entityModel{
		Blueprint: types.StringValue("bp"), Identifier: types.StringValue("item"),
		Title: types.StringNull(), Icon: types.StringNull(), Teams: types.SetNull(types.StringType),
		Properties: jsontypes.NewNormalizedNull(), Relations: jsontypes.NewNormalizedNull(),
		CreateMissingRelatedEntities: types.BoolNull(), RunID: types.StringNull(),
	}
}

func TestEntityFlatten_Parity(t *testing.T) {
	const create = `{"identifier":"item","title":"T","icon":null,"team":[],"properties":{"tags":[],"meta":{},"x":null,"n":1},"relations":{"r":null,"s":["a"]}}`
	const get = `{"identifier":"item","title":"T","team":null,"properties":{"n":1,"meta":{},"tags":[],"x":null},"relations":{"s":["a"],"r":null}}`
	a, b := flattenEntity(entityTestAPI(t, create)), flattenEntity(entityTestAPI(t, get))
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("flatten(create) = %+v, flatten(get) = %+v", a, b)
	}

	ctx := context.Background()
	// The resource projection keeps a configured empty list and leaves unconfigured keys out.
	prior := entityTestModel()
	prior.Properties = jsontypes.NewNormalizedValue(`{"tags":[]}`)
	owned := entityOwned{V: 1, Properties: []string{"tags"}}
	m, diags := entityOwnedModel(ctx, a, prior, owned)
	if diags.HasError() || m.Properties.ValueString() != `{"tags":[]}` {
		t.Errorf("owned projection = %q (%v)", m.Properties.ValueString(), diags)
	}
	if !m.Title.IsNull() || !m.Teams.IsNull() || !m.Relations.IsNull() {
		t.Errorf("unowned attributes must be null: %+v", m)
	}
	// The import projection leaves out null, empty list and empty object values.
	imp, _ := entityImportModel(ctx, a, entityTestModel())
	if imp.Properties.ValueString() != `{"n":1}` || imp.Relations.ValueString() != `{"s":["a"]}` || !imp.Teams.IsNull() {
		t.Errorf("import projection = %+v", imp)
	}
	// The read-only projection drops only null keys, so a configured empty value stays visible.
	ro, _ := entityDataModelOf(ctx, "bp", a)
	if ro.Properties.ValueString() != `{"meta":{},"n":1,"tags":[]}` || !ro.Icon.IsNull() || !ro.Teams.IsNull() {
		t.Errorf("read-only projection = %+v", ro)
	}
	if empty, _ := entityDataModelOf(ctx, "bp", flattenEntity(entityTestAPI(t, `{"identifier":"item","properties":{"a":null}}`))); !empty.Properties.IsNull() {
		t.Errorf("a projection with no values must be null, not %q", empty.Properties.ValueString())
	}
}

func TestEntityJSONEqual(t *testing.T) {
	eq := func(a, b string, relation bool) bool {
		return entityJSONEqual(json.RawMessage(a), json.RawMessage(b), relation)
	}
	for _, tc := range []struct {
		a, b     string
		relation bool
		want     bool
	}{
		{"1", "1.0", false, true},
		{"1e2", "100", false, true},
		{`{"a":1,"b":[1,2]}`, `{"b":[1,2],"a":1.0}`, false, true},
		{"[1,2]", "[2,1]", false, false},
		{`["a","b"]`, `["b","a"]`, true, true},
		{`["a","b"]`, `["b"]`, true, false},
		{"9223372036854775809", "9223372036854775808", false, false},
		{"9223372036854775809", "9223372036854775809", false, true},
		{`"x"`, `"x"`, false, true},
		{`"x"`, "1", false, false},
		{"null", "null", false, true},
		{"1e999999999", "1e999999998", false, false},
	} {
		if got := eq(tc.a, tc.b, tc.relation); got != tc.want {
			t.Errorf("equal(%s, %s, relation=%t) = %t, want %t", tc.a, tc.b, tc.relation, got, tc.want)
		}
	}
}

func TestEntityRebuildOwned(t *testing.T) {
	server := map[string]json.RawMessage{"a": json.RawMessage("1.0"), "b": json.RawMessage("null"), "c": json.RawMessage(`"changed"`), "d": json.RawMessage("[]"), "foreign": json.RawMessage("1")}
	prior := jsontypes.NewNormalizedValue(`{"a":1,"b":"x","c":"old","d":[],"e":[],"f":"gone"}`)
	got := entityRebuildOwned(server, []string{"a", "b", "c", "d", "e", "f"}, prior, false)
	// a keeps the configured text, b (null) and f (absent) drop, c shows drift, d and e keep the empty list.
	if want := `{"a":1,"c":"changed","d":[],"e":[]}`; got.ValueString() != want {
		t.Errorf("rebuilt = %s, want %s", got.ValueString(), want)
	}
	if got := entityRebuildOwned(server, []string{}, jsontypes.NewNormalizedValue("{}"), false); got.ValueString() != "{}" {
		t.Errorf("configured {} rebuilt as %q", got.ValueString())
	}
}

func TestEntityUpdateBody(t *testing.T) {
	ctx := context.Background()
	state := entityTestModel()
	state.Title = types.StringValue("old")
	state.Teams = entityTestSet("a")
	state.Properties = jsontypes.NewNormalizedValue(`{"p":1,"q":2,"foreign":9}`)
	state.Relations = jsontypes.NewNormalizedValue(`{"r":["x","y"]}`)

	plan := state
	plan.Properties = jsontypes.NewNormalizedValue(`{"p":1.0,"q":3}`)
	plan.Relations = jsontypes.NewNormalizedValue(`{"r":["y","x"]}`)
	body, sent, diags := entityUpdateBody(ctx, plan, state, nil)
	raw, _ := json.Marshal(body)
	if diags.HasError() || string(raw) != `{"properties":{"q":3}}` || len(sent) != 1 || sent[0] != "properties" {
		t.Errorf("body = %s sent=%v (%v); only a changed configured key is sent, foreign never", raw, sent, diags)
	}

	// With a record, removing what was owned clears it; unowned state is left alone.
	cleared := entityTestModel()
	prev := &entityOwned{V: 1, Title: true, Teams: true, Properties: []string{"p", "q"}, Relations: []string{"r"}}
	body, _, _ = entityUpdateBody(ctx, cleared, state, prev)
	raw, _ = json.Marshal(body)
	if want := `{"properties":{"p":null,"q":null},"relations":{"r":null},"team":[],"title":null}`; string(raw) != want {
		t.Errorf("clear body = %s, want %s", raw, want)
	}
	body, _, _ = entityUpdateBody(ctx, cleared, state, nil)
	if len(body) != 0 {
		t.Errorf("without a record nothing was owned, so nothing is cleared: %v", body)
	}

	// A provider-only change sends nothing.
	only := state
	only.RunID = types.StringValue("run")
	if body, _, _ := entityUpdateBody(ctx, only, state, &entityOwned{V: 1, Title: true, Teams: true}); len(body) != 0 {
		t.Errorf("body = %v", body)
	}
}

func TestEntityOwnedRecord(t *testing.T) {
	plan := entityTestModel()
	plan.Title = types.StringValue("T")
	plan.Properties = jsontypes.NewNormalizedValue(`{"b":1,"a":2}`)
	plan.Relations = jsontypes.NewNormalizedValue("{}")
	got := entityOwnedFromPlan(plan)
	if !got.Title || got.Icon || got.Teams || !reflect.DeepEqual(got.Properties, []string{"a", "b"}) || got.Relations == nil || len(got.Relations) != 0 {
		t.Errorf("record = %+v", got)
	}
	union := entityOwnedUnion(got, entityOwned{V: 1, Icon: true, Properties: []string{"c"}})
	if !union.Title || !union.Icon || !reflect.DeepEqual(union.Properties, []string{"a", "b", "c"}) || union.Relations == nil {
		t.Errorf("union = %+v", union)
	}
	var back entityOwned
	if err := json.Unmarshal(entityEncodeOwned(got), &back); err != nil || !reflect.DeepEqual(back, got) {
		t.Errorf("round trip = %+v, %v", back, err)
	}
	if entityOwnedFromPlan(entityTestModel()).Properties != nil {
		t.Error("an unconfigured attribute owns no keys")
	}
}
