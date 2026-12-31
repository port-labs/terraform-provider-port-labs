// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// workflowSample sets every attribute of the field table (jq twins and the JSON twins of dataset rules excluded: a value
// and its twin are mutually exclusive) so a round trip covers every attribute.
func workflowSample(f workflowField, skip map[string]bool, path string) any {
	switch f.kind {
	case workflowString:
		for _, v := range f.oneOf {
			if f.def != v {
				return v
			}
		}
		return "s-" + f.name
	case workflowInt64:
		n := int64(3)
		switch {
		case f.hasRange:
			n = f.lo + 1
		case f.minInt:
			n = f.lo + 1
		}
		return n
	case workflowFloat64:
		return 1.5
	case workflowBool:
		return f.def != true
	case workflowJSON:
		switch f.jsonKind {
		case workflowJSONBoolObject:
			return "true"
		case workflowJSONSchema:
			return `{"type":"object","properties":{"a":{"type":"string"}}}`
		case workflowJSONObjectArray, workflowJSONObject, workflowJSONAny:
			return `{"k":"v","n":1}`
		}
		return `{"k":"v"}`
	case workflowStringList:
		return []any{"a-" + f.name, "b-" + f.name}
	case workflowFloatList:
		return []any{1.5, 2.5}
	case workflowStringMap:
		return map[string]any{"k1": "v1", "k2": "v2"}
	case workflowMapList:
		return []any{map[string]any{"k": "v"}}
	case workflowObject:
		return workflowSampleObject(f.kids, skip, path+"."+f.name)
	case workflowObjectList:
		o := workflowSampleObject(f.kids, skip, path+"."+f.name)
		if id, ok := o["identifier"]; ok {
			o["identifier"] = fmt.Sprint(id) + "-" + f.name
		}
		return []any{o}
	case workflowObjectMap:
		return map[string]any{"in-" + f.name: workflowSampleObject(f.kids, skip, path+"."+f.name)}
	}
	return nil
}

func workflowSampleObject(kids []workflowField, skip map[string]bool, path string) map[string]any {
	o := map[string]any{}
	isRule, isContext := false, false
	for _, k := range kids {
		isRule = isRule || k.name == "property_json"
		isContext = isContext || k.name == "user_input"
	}
	for _, k := range kids {
		if isContext && (k.name == "user_input" || k.name == "visible") {
			// a context sends only the key of its own "on" value
			o[k.name] = nil
			continue
		}
		if isRule {
			// a dataset rule has either a property or property_json, and either a value or value_json
			jsonTwin := k.name == "property_json" || k.name == "value_json"
			plainTwin := k.name == "property" || k.name == "value"
			if (skip["json_twins"] && plainTwin) || (!skip["json_twins"] && jsonTwin) {
				o[k.name] = nil
				continue
			}
		}
		if strings.HasSuffix(k.name, "_jq_query") || skip[path+"."+k.name] || skip[k.name] {
			o[k.name] = nil
			continue
		}
		o[k.name] = workflowSample(k, skip, path)
	}
	return o
}

func workflowTestModel(t *testing.T, tree map[string]any) *workflowResourceModel {
	t.Helper()
	m := &workflowResourceModel{
		Identifier: types.StringValue("wf-test"),
		Title:      types.StringNull(), Icon: types.StringNull(), Description: types.StringNull(), Category: types.StringNull(),
		AllowAnyoneToViewRuns: types.BoolNull(),
	}
	for name, target := range map[string]*types.List{"node": &m.Node, "connections": &m.Connections} {
		v, err := workflowTreeToValue(workflowAttrType(workflowSpecField(name)), tree[name])
		if err != nil {
			t.Fatalf("building %s: %v", name, err)
		}
		*target = v.(types.List)
	}
	for name, target := range map[string]*types.String{"title": &m.Title, "icon": &m.Icon, "description": &m.Description, "category": &m.Category} {
		if s, ok := tree[name].(string); ok {
			*target = types.StringValue(s)
		}
	}
	return m
}

// workflowServerEcho turns a request body into the Workflow the server answers with, decoding numbers like the client.
func workflowServerEcho(t *testing.T, body map[string]any) *portclient.Workflow {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var wf portclient.Workflow
	if err := dec.Decode(&wf); err != nil {
		t.Fatal(err)
	}
	for _, n := range wf.Nodes {
		workflowDropItemsDefault(n)
	}
	return &wf
}

// workflowDropItemsDefault mimics Port, which keeps the default list of an array input on the property and drops a
// `default` sent inside its `items` (live TestAccPortWorkflow_update: items.default came back null).
func workflowDropItemsDefault(v any) {
	switch x := v.(type) {
	case map[string]any:
		if x["type"] == "array" {
			if items, ok := x["items"].(map[string]any); ok {
				delete(items, "default")
			}
		}
		for _, e := range x {
			workflowDropItemsDefault(e)
		}
	case []any:
		for _, e := range x {
			workflowDropItemsDefault(e)
		}
	}
}

// V-G3: the default of array items travels on the array property, not inside items.
func TestWorkflowConvert_arrayItemsDefaultOnProperty(t *testing.T) {
	api := map[string]any{"type": "array", "stringItems": map[string]any{"default": []any{"alpha"}, "format": "user"}}
	if err := workflowArrayItemsTo(api); err != nil {
		t.Fatal(err)
	}
	items, _ := api["items"].(map[string]any)
	if _, inItems := items["default"]; inItems {
		t.Fatalf("default sent inside items: %v", api)
	}
	if !reflect.DeepEqual(api["default"], []any{"alpha"}) || items["type"] != "string" || items["format"] != "user" {
		t.Fatalf("unexpected body: %v", api)
	}
	if err := workflowArrayItemsFrom(api); err != nil {
		t.Fatal(err)
	}
	inner, _ := api["stringItems"].(map[string]any)
	if _, left := api["default"]; left || !reflect.DeepEqual(inner["default"], []any{"alpha"}) {
		t.Fatalf("default not read back into string_items: %v", api)
	}
}

func workflowTreeDiff(path string, a, b any, out *[]string) {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			*out = append(*out, fmt.Sprintf("%s: %#v != %#v", path, a, b))
			return
		}
		keys := map[string]bool{}
		for k := range x {
			keys[k] = true
		}
		for k := range y {
			keys[k] = true
		}
		var names []string
		for k := range keys {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			workflowTreeDiff(path+"."+k, x[k], y[k], out)
		}
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			*out = append(*out, fmt.Sprintf("%s: %#v != %#v", path, a, b))
			return
		}
		for i := range x {
			workflowTreeDiff(fmt.Sprintf("%s[%d]", path, i), x[i], y[i], out)
		}
	default:
		if sa, ok := a.(string); ok {
			if sb, ok := b.(string); ok && sa != sb && workflowJSONEqual(sa, sb) {
				return // the same JSON document with another key order
			}
		}
		if !reflect.DeepEqual(a, b) {
			*out = append(*out, fmt.Sprintf("%s: %#v != %#v", path, a, b))
		}
	}
}

func workflowSampleNode(typeName string, skip map[string]bool) map[string]any {
	node := workflowSpecField("node")
	n := workflowSampleObject(node.kids, skip, "node")
	n["identifier"] = "n-" + typeName
	for _, name := range workflowNodeTypeNames {
		if name != typeName {
			n[name] = nil
		}
	}
	return n
}

// V-A12a: one case per node type with every attribute set: model to body to JSON to flatten gives the model back.
func TestWorkflowConvert_everyAttributeRoundTrips(t *testing.T) {
	// An array input has one kind of items: each case keeps one of the three.
	cases := []struct {
		name, typeName string
		skip           map[string]bool
	}{}
	for _, typeName := range workflowNodeTypeNames {
		cases = append(cases, struct {
			name, typeName string
			skip           map[string]bool
		}{typeName, typeName, map[string]bool{"number_items": true, "object_items": true}})
	}
	for _, typeName := range []string{"input", "self_serve_trigger"} {
		cases = append(cases,
			struct {
				name, typeName string
				skip           map[string]bool
			}{typeName + "/json_twins", typeName, map[string]bool{"number_items": true, "object_items": true, "json_twins": true}},
			struct {
				name, typeName string
				skip           map[string]bool
			}{typeName + "/number_items", typeName, map[string]bool{"string_items": true, "object_items": true}},
			struct {
				name, typeName string
				skip           map[string]bool
			}{typeName + "/object_items", typeName, map[string]bool{"string_items": true, "number_items": true}})
	}
	for _, c := range cases {
		typeName, skip := c.typeName, c.skip
		t.Run(c.name, func(t *testing.T) {
			tree := map[string]any{
				"title": "T", "icon": "Bolt", "description": "D", "category": "C",
				"node":        []any{workflowSampleNode(typeName, skip)},
				"connections": []any{},
			}
			m := workflowTestModel(t, tree)
			body, err := workflowExpand(m, false)
			if err != nil {
				t.Fatal(err)
			}
			wf := workflowServerEcho(t, body)
			got, err := workflowFlatten(wf, m)
			if err != nil {
				t.Fatal(err)
			}
			var diffs []string
			workflowTreeDiff("", workflowModelTree(m), workflowModelTree(&got), &diffs)
			if len(diffs) > 0 {
				js, _ := json.MarshalIndent(body, "", " ")
				t.Fatalf("round trip differs:\n%s\nbody: %s", strings.Join(diffs, "\n"), js)
			}
			// An import has no prior: reading it again with itself as the prior must be stable.
			imported, err := workflowFlatten(wf, nil)
			if err != nil {
				t.Fatal(err)
			}
			again, err := workflowFlatten(wf, &imported)
			if err != nil {
				t.Fatal(err)
			}
			diffs = nil
			workflowTreeDiff("", workflowModelTree(&imported), workflowModelTree(&again), &diffs)
			if len(diffs) > 0 {
				t.Fatalf("import then refresh is not stable:\n%s", strings.Join(diffs, "\n"))
			}
		})
	}
}
