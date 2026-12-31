// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func searchTestResponse(t *testing.T, body string) *portclient.SearchEntitiesResponse {
	t.Helper()
	var resp portclient.SearchEntitiesResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return &resp
}

// searchTestEntities returns the attribute map of each element of entities.
func searchTestEntities(t *testing.T, result searchResult) []map[string]attr.Value {
	t.Helper()
	if result.Entities.IsNull() || result.Entities.IsUnknown() {
		t.Fatalf("entities = %v, want a known list", result.Entities)
	}
	var out []map[string]attr.Value
	for _, element := range result.Entities.Elements() {
		out = append(out, element.(types.Object).Attributes())
	}
	return out
}

func searchTestString(t *testing.T, v attr.Value) (string, bool) {
	t.Helper()
	switch s := v.(type) {
	case types.String:
		return s.ValueString(), !s.IsNull()
	case jsontypes.Normalized:
		return s.ValueString(), !s.IsNull()
	}
	t.Fatalf("%v is not a string value", v)
	return "", false
}

func searchTestTeams(t *testing.T, v attr.Value) []string {
	t.Helper()
	set := v.(types.Set)
	if set.IsNull() {
		return nil
	}
	var out []string
	for _, element := range set.Elements() {
		out = append(out, element.(types.String).ValueString())
	}
	return out
}

const searchFlattenFixture = `{
  "ok": true,
  "matchingBlueprints": ["zeta", "alpha"],
  "failedBlueprints": [],
  "entities": [
    {"identifier":"b2","blueprint":"zeta","title":"","team":["b","a"],
     "properties":{"z":1.50,"a":null,"e":[],"o":{},"s":"<b>"},
     "relations":{"r1":"x","r2":["y","z"],"r3":{"title":"T","identifier":"i"},"r4":null}},
    {"identifier":"a1","blueprint":"alpha","team":"a","properties":{}},
    {"identifier":"a0","blueprint":"alpha","team":[]},
    {"identifier":"n1","icon":"Icon","properties":null},
    {"identifier":"u1","blueprint":"union","team":{"src":["b","a","a"]}},
    {"identifier":"u2","blueprint":"union","team":{"src":null}},
    {"identifier":"u3","blueprint":"union","team":{"src":[]}},
    {"identifier":"u4","blueprint":"union","team":{"rules":["b","a"]}},
    {"identifier":"u5","blueprint":"union","team":{"combinator":null}}
  ]
}`

func TestSearchFlatten(t *testing.T) {
	result, diags := flattenSearchResponse(context.Background(), searchTestResponse(t, searchFlattenFixture))
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	entities := searchTestEntities(t, result)
	if len(entities) != 9 {
		t.Fatalf("entities = %d, want 9", len(entities))
	}

	// Order: blueprint then identifier, an absent blueprint first.
	var order []string
	for _, e := range entities {
		id, _ := searchTestString(t, e["identifier"])
		order = append(order, id)
	}
	if strings.Join(order, ",") != "n1,a0,a1,u1,u2,u3,u4,u5,b2" {
		t.Errorf("order = %v, want n1,a0,a1,u1,u2,u3,u4,u5,b2", order)
	}

	n1, a0, a1 := entities[0], entities[1], entities[2]
	u1, u2, u3, u4, u5, b2 := entities[3], entities[4], entities[5], entities[6], entities[7], entities[8]

	if _, known := searchTestString(t, n1["blueprint"]); known {
		t.Errorf("n1 blueprint must be null")
	}
	if icon, _ := searchTestString(t, n1["icon"]); icon != "Icon" {
		t.Errorf("n1 icon = %q", icon)
	}
	if _, known := searchTestString(t, n1["title"]); known {
		t.Errorf("an absent title must be null")
	}
	if _, known := searchTestString(t, n1["properties"]); known {
		t.Errorf("null properties must be null")
	}
	if _, known := searchTestString(t, n1["relations"]); known {
		t.Errorf("absent relations must be null")
	}

	if teams := searchTestTeams(t, a0["teams"]); teams != nil {
		t.Errorf("an empty team array must be null, got %v", teams)
	}
	if teams := searchTestTeams(t, a1["teams"]); len(teams) != 1 || teams[0] != "a" {
		t.Errorf("single team string = %v, want [a]", teams)
	}
	if teams := searchTestTeams(t, b2["teams"]); len(teams) != 2 {
		t.Errorf("team array = %v, want two", teams)
	}
	if teams := searchTestTeams(t, u1["teams"]); strings.Join(teams, ",") != "a,b" {
		t.Errorf("union source slice = %v, want [a b]", teams)
	}
	if teams := searchTestTeams(t, u2["teams"]); teams != nil {
		t.Errorf("a null union source slice must be null, got %v", teams)
	}
	if teams := searchTestTeams(t, u3["teams"]); teams != nil {
		t.Errorf("an empty union source slice must be null, got %v", teams)
	}
	if teams := searchTestTeams(t, u4["teams"]); strings.Join(teams, ",") != "a,b" {
		t.Errorf("union source slice keyed rules = %v, want [a b]", teams)
	}
	if teams := searchTestTeams(t, u5["teams"]); teams != nil {
		t.Errorf("a null union source slice keyed combinator must be null, got %v", teams)
	}

	if props, _ := searchTestString(t, a1["properties"]); props != "{}" {
		t.Errorf("empty properties = %q, want {}", props)
	}
	if title, known := searchTestString(t, b2["title"]); !known || title != "" {
		t.Errorf("an empty title must be kept, got %q known=%v", title, known)
	}
	wantProps := `{"e":[],"o":{},"s":"<b>","z":1.50}`
	if props, _ := searchTestString(t, b2["properties"]); props != wantProps {
		t.Errorf("properties = %s, want %s", props, wantProps)
	}
	wantRelations := `{"r1":"x","r2":["y","z"],"r3":{"identifier":"i","title":"T"}}`
	if relations, _ := searchTestString(t, b2["relations"]); relations != wantRelations {
		t.Errorf("relations = %s, want %s", relations, wantRelations)
	}

	for _, e := range entities {
		for name, v := range e {
			if s, ok := v.(types.String); ok && s.ValueString() == "null" {
				t.Errorf("attribute %s holds the string \"null\"", name)
			}
			if s, ok := v.(jsontypes.Normalized); ok && s.ValueString() == "null" {
				t.Errorf("attribute %s holds the string \"null\"", name)
			}
		}
	}

	var blueprints []string
	for _, element := range result.MatchingBlueprints.Elements() {
		blueprints = append(blueprints, element.(types.String).ValueString())
	}
	if strings.Join(blueprints, ",") != "alpha,zeta" {
		t.Errorf("matching_blueprints = %v, want sorted", blueprints)
	}
}

func TestSearchFlatten_Deterministic(t *testing.T) {
	first, diags := flattenSearchResponse(context.Background(), searchTestResponse(t, searchFlattenFixture))
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	second, _ := flattenSearchResponse(context.Background(), searchTestResponse(t, searchFlattenFixture))
	if !first.Entities.Equal(second.Entities) || !first.MatchingBlueprints.Equal(second.MatchingBlueprints) {
		t.Errorf("the same response flattened twice gives different values")
	}

	reordered := `{"ok":true,"matchingBlueprints":["alpha","zeta"],"entities":[
	  {"identifier":"n1","properties":null,"icon":"Icon"},
	  {"team":[],"blueprint":"alpha","identifier":"a0"},
	  {"properties":{},"team":"a","blueprint":"alpha","identifier":"a1"},
	  {"relations":{"r4":null,"r3":{"identifier":"i","title":"T"},"r2":["y","z"],"r1":"x"},"properties":{"s":"<b>","o":{},"e":[],"a":null,"z":1.50},"team":["a","b"],"title":"","blueprint":"zeta","identifier":"b2"},
	  {"team":{"combinator":null},"blueprint":"union","identifier":"u5"},
	  {"team":{"rules":["a","b"]},"blueprint":"union","identifier":"u4"},
	  {"team":{"src":[]},"blueprint":"union","identifier":"u3"},
	  {"team":{"src":null},"blueprint":"union","identifier":"u2"},
	  {"team":{"src":["a","b","b"]},"blueprint":"union","identifier":"u1"}
	]}`
	third, diags := flattenSearchResponse(context.Background(), searchTestResponse(t, reordered))
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if !first.Entities.Equal(third.Entities) {
		t.Errorf("entities differ when the response order and key order differ:\n%v\n%v", first.Entities, third.Entities)
	}
}

func TestSearchFlatten_NumbersAndHTMLAreKept(t *testing.T) {
	resp := searchTestResponse(t, `{"ok":true,"entities":[{"identifier":"x","properties":{"big":12345678901234567890,"html":"<a href=\"x\">&</a>","nested":{"b":1,"a":null}}}]}`)
	result, diags := flattenSearchResponse(context.Background(), resp)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	props, _ := searchTestString(t, searchTestEntities(t, result)[0]["properties"])
	want := `{"big":12345678901234567890,"html":"<a href=\"x\">&</a>","nested":{"a":null,"b":1}}`
	if props != want {
		t.Errorf("properties = %s, want %s", props, want)
	}
}

func TestSearchFlatten_ResultSemantics(t *testing.T) {
	t.Run("no entities", func(t *testing.T) {
		result, diags := flattenSearchResponse(context.Background(), searchTestResponse(t, `{"ok":true,"entities":[]}`))
		if diags.HasError() {
			t.Fatalf("flatten: %v", diags)
		}
		if result.Entities.IsNull() || len(result.Entities.Elements()) != 0 {
			t.Errorf("entities = %v, want an empty list", result.Entities)
		}
		if result.MatchingBlueprints.IsNull() || len(result.MatchingBlueprints.Elements()) != 0 {
			t.Errorf("matching_blueprints = %v, want an empty list", result.MatchingBlueprints)
		}
	})

	t.Run("duplicates are kept", func(t *testing.T) {
		resp := searchTestResponse(t, `{"ok":true,"entities":[{"identifier":"a","blueprint":"b"},{"identifier":"a","blueprint":"b"},{"identifier":"c","blueprint":"b"}]}`)
		result, diags := flattenSearchResponse(context.Background(), resp)
		if diags.HasError() {
			t.Fatalf("flatten: %v", diags)
		}
		if n := len(result.Entities.Elements()); n != 3 {
			t.Errorf("entities = %d, want 3", n)
		}
	})

	errorCases := map[string]struct {
		body string
		want []string
	}{
		"failed blueprints":       {`{"ok":true,"entities":[],"failedBlueprints":["x","y"]}`, []string{"x", "y"}},
		"ok false":                {`{"ok":false,"entities":[]}`, []string{"ok = true"}},
		"ok missing":              {`{"entities":[]}`, []string{"ok = true"}},
		"entities missing":        {`{"ok":true}`, []string{"no entities"}},
		"entities null":           {`{"ok":true,"entities":null}`, []string{"no entities"}},
		"team of the wrong kind":  {`{"ok":true,"entities":[{"identifier":"a","team":5}]}`, []string{"Entity 0", "team"}},
		"team element not text":   {`{"ok":true,"entities":[{"identifier":"a","team":[1]}]}`, []string{"team"}},
		"team query form":         {`{"ok":true,"entities":[{"identifier":"a","team":{"combinator":"and","rules":[]}}]}`, []string{"Entity 0", "search query"}},
		"team slice query form":   {`{"ok":true,"entities":[{"identifier":"a","team":{"src":{"combinator":"and","rules":[]}}}]}`, []string{"Entity 0", "search query"}},
		"team empty object":       {`{"ok":true,"entities":[{"identifier":"a","team":{}}]}`, []string{"Entity 0", "unexpected shape"}},
		"team two slices":         {`{"ok":true,"entities":[{"identifier":"a","team":{"a":["x"],"b":["y"]}}]}`, []string{"Entity 0", "unexpected shape"}},
		"team array with null":    {`{"ok":true,"entities":[{"identifier":"a","team":["a",null]}]}`, []string{"Entity 0", "unexpected shape"}},
		"team slice is text":      {`{"ok":true,"entities":[{"identifier":"a","team":{"src":"a"}}]}`, []string{"Entity 0", "unexpected shape"}},
		"team combinator only":    {`{"ok":true,"entities":[{"identifier":"a","team":{"combinator":"and"}}]}`, []string{"Entity 0", "unexpected shape"}},
		"team rules with null":    {`{"ok":true,"entities":[{"identifier":"a","team":{"rules":["a",null]}}]}`, []string{"Entity 0", "unexpected shape"}},
		"team slice other object": {`{"ok":true,"entities":[{"identifier":"a","team":{"src":{"x":1}}}]}`, []string{"Entity 0", "unexpected shape"}},
		"team slice has null":     {`{"ok":true,"entities":[{"identifier":"a","team":{"src":["a",null]}}]}`, []string{"Entity 0", "unexpected shape"}},
		"properties is a list":    {`{"ok":true,"entities":[{"identifier":"a","properties":[]}]}`, []string{"properties", "JSON object"}},
		"relations is a string":   {`{"ok":true,"entities":[{"identifier":"a","relations":"x"}]}`, []string{"relations", "JSON object"}},
		"identifier not text":     {`{"ok":true,"entities":[{"identifier":7}]}`, []string{"identifier"}},
		"title not text":          {`{"ok":true,"entities":[{"identifier":"a","title":{}}]}`, []string{"title"}},
	}
	for name, tt := range errorCases {
		t.Run(name, func(t *testing.T) {
			_, diags := flattenSearchResponse(context.Background(), searchTestResponse(t, tt.body))
			if !diags.HasError() {
				t.Fatalf("expected an error for %s", tt.body)
			}
			text := diags.Errors()[0].Summary() + " " + diags.Errors()[0].Detail()
			for _, want := range tt.want {
				if !strings.Contains(text, want) {
					t.Errorf("error %q lacks %q", text, want)
				}
			}
		})
	}
}

func TestSearchRequestFromModel(t *testing.T) {
	ctx := context.Background()
	include, _ := types.ListValueFrom(ctx, types.StringType, []string{"identifier", "title"})
	model := searchModel{
		Combinator:                  types.StringValue("or"),
		Rules:                       jsontypes.NewNormalizedValue(`[{"property":"a","operator":"isEmpty"}]`),
		Include:                     include,
		Exclude:                     types.ListNull(types.StringType),
		ExcludeCalculatedProperties: types.BoolValue(false),
		AttachTitleToRelation:       types.BoolNull(),
	}
	req, diags := searchRequestFromModel(ctx, model)
	if diags.HasError() {
		t.Fatalf("searchRequestFromModel: %v", diags)
	}
	if req.Combinator != "or" || string(req.Rules) != model.Rules.ValueString() {
		t.Errorf("request = %+v", req)
	}
	if len(req.Include) != 2 || req.Exclude != nil {
		t.Errorf("include = %v, exclude = %v", req.Include, req.Exclude)
	}
	if req.ExcludeCalculatedProperties == nil || *req.ExcludeCalculatedProperties || req.AttachTitleToRelation != nil {
		t.Errorf("booleans = %v, %v", req.ExcludeCalculatedProperties, req.AttachTitleToRelation)
	}
}

func TestSearchDataSource_Registered(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	if len(resp.Diagnostics) != 0 {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	if _, ok := resp.DataSourceSchemas["port_search"]; !ok {
		t.Errorf("port_search is not a registered data source")
	}
	if _, ok := resp.ResourceSchemas["port_search"]; ok {
		t.Errorf("port_search must not be a resource")
	}
	if _, ok := resp.ListResourceSchemas["port_search"]; ok {
		t.Errorf("port_search must not be a list resource")
	}
	if _, ok := resp.EphemeralResourceSchemas["port_search"]; ok {
		t.Errorf("port_search must not be an ephemeral resource")
	}
}
