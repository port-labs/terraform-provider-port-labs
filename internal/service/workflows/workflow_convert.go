// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// workflowUnknown marks an unknown value in a configuration tree. Plan-time validators skip it; expansion rejects it.
type workflowUnknown struct{}

func (f workflowField) twinned() workflowField { f.twin = true; return f }

func workflowIsJQObject(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return false
	}
	_, ok = m["jqQuery"].(string)
	return ok
}

// ---- attr.Value <-> plain tree (nil, string, int64, float64, bool, []any, map[string]any)

func workflowValueToTree(v attr.Value) any {
	if v == nil || v.IsNull() {
		return nil
	}
	if v.IsUnknown() {
		return workflowUnknown{}
	}
	ctx := context.Background()
	switch x := v.(type) {
	case basetypes.StringValuable:
		s, _ := x.ToStringValue(ctx)
		return s.ValueString()
	case basetypes.Int64Valuable:
		n, _ := x.ToInt64Value(ctx)
		return n.ValueInt64()
	case basetypes.Float64Valuable:
		n, _ := x.ToFloat64Value(ctx)
		return n.ValueFloat64()
	case basetypes.BoolValuable:
		b, _ := x.ToBoolValue(ctx)
		return b.ValueBool()
	case basetypes.ListValue:
		out := make([]any, 0, len(x.Elements()))
		for _, e := range x.Elements() {
			out = append(out, workflowValueToTree(e))
		}
		return out
	case basetypes.MapValue:
		out := make(map[string]any, len(x.Elements()))
		for k, e := range x.Elements() {
			out[k] = workflowValueToTree(e)
		}
		return out
	case basetypes.ObjectValue:
		out := make(map[string]any, len(x.Attributes()))
		for k, e := range x.Attributes() {
			out[k] = workflowValueToTree(e)
		}
		return out
	}
	return nil
}

func workflowTreeToValue(t attr.Type, v any) (attr.Value, error) {
	switch tt := t.(type) {
	case basetypes.StringType:
		if v == nil {
			return types.StringNull(), nil
		}
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("expected a string, got %T", v)
		}
		return types.StringValue(s), nil
	case jsontypes.NormalizedType:
		if v == nil {
			return jsontypes.NewNormalizedNull(), nil
		}
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("expected JSON text, got %T", v)
		}
		return jsontypes.NewNormalizedValue(s), nil
	case basetypes.Int64Type:
		if v == nil {
			return types.Int64Null(), nil
		}
		n, ok := v.(int64)
		if !ok {
			return nil, fmt.Errorf("expected an integer, got %T", v)
		}
		return types.Int64Value(n), nil
	case basetypes.Float64Type:
		if v == nil {
			return types.Float64Null(), nil
		}
		n, ok := v.(float64)
		if !ok {
			return nil, fmt.Errorf("expected a number, got %T", v)
		}
		return types.Float64Value(n), nil
	case basetypes.BoolType:
		if v == nil {
			return types.BoolNull(), nil
		}
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("expected a boolean, got %T", v)
		}
		return types.BoolValue(b), nil
	case basetypes.ListType:
		if v == nil {
			return types.ListNull(tt.ElemType), nil
		}
		items, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("expected a list, got %T", v)
		}
		elems := make([]attr.Value, len(items))
		for i, item := range items {
			e, err := workflowTreeToValue(tt.ElemType, item)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			elems[i] = e
		}
		list, diags := types.ListValue(tt.ElemType, elems)
		if diags.HasError() {
			return nil, fmt.Errorf("building list: %s", diags[0].Detail())
		}
		return list, nil
	case basetypes.MapType:
		if v == nil {
			return types.MapNull(tt.ElemType), nil
		}
		items, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected a map, got %T", v)
		}
		elems := make(map[string]attr.Value, len(items))
		for k, item := range items {
			e, err := workflowTreeToValue(tt.ElemType, item)
			if err != nil {
				return nil, fmt.Errorf("[%q]: %w", k, err)
			}
			elems[k] = e
		}
		m, diags := types.MapValue(tt.ElemType, elems)
		if diags.HasError() {
			return nil, fmt.Errorf("building map: %s", diags[0].Detail())
		}
		return m, nil
	case basetypes.ObjectType:
		if v == nil {
			return types.ObjectNull(tt.AttrTypes), nil
		}
		items, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected an object, got %T", v)
		}
		attrs := make(map[string]attr.Value, len(tt.AttrTypes))
		for name, at := range tt.AttrTypes {
			e, err := workflowTreeToValue(at, items[name])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			attrs[name] = e
		}
		obj, diags := types.ObjectValue(tt.AttrTypes, attrs)
		if diags.HasError() {
			return nil, fmt.Errorf("building object: %s", diags[0].Detail())
		}
		return obj, nil
	}
	return nil, fmt.Errorf("unsupported type %T", t)
}

func workflowAttrType(f workflowField) attr.Type {
	switch f.kind {
	case workflowString:
		return types.StringType
	case workflowInt64:
		return types.Int64Type
	case workflowFloat64:
		return types.Float64Type
	case workflowBool:
		return types.BoolType
	case workflowJSON:
		return jsontypes.NormalizedType{}
	case workflowStringList:
		return types.ListType{ElemType: types.StringType}
	case workflowFloatList:
		return types.ListType{ElemType: types.Float64Type}
	case workflowStringMap:
		return types.MapType{ElemType: types.StringType}
	case workflowMapList:
		return types.ListType{ElemType: types.MapType{ElemType: types.StringType}}
	case workflowObject:
		return workflowObjectType(f.kids)
	case workflowObjectList:
		return types.ListType{ElemType: workflowObjectType(f.kids)}
	case workflowObjectMap:
		return types.MapType{ElemType: workflowObjectType(f.kids)}
	}
	return types.StringType
}

func workflowObjectType(kids []workflowField) types.ObjectType {
	attrs := make(map[string]attr.Type, len(kids))
	for _, k := range kids {
		attrs[k.name] = workflowAttrType(k)
	}
	return types.ObjectType{AttrTypes: attrs}
}

// ---- JSON helpers

func workflowDecodeJSON(text string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func workflowEncodeJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

func workflowJSONEqual(a, b string) bool {
	av, errA := workflowDecodeJSON(a)
	bv, errB := workflowDecodeJSON(b)
	return errA == nil && errB == nil && reflect.DeepEqual(av, bv)
}

// ---- HCL tree -> API

func workflowToAPIObject(kids []workflowField, tf map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(tf))
	for _, k := range kids {
		if k.api == "-" {
			continue
		}
		v, ok := tf[k.name]
		if !ok || v == nil {
			continue
		}
		if _, unknown := v.(workflowUnknown); unknown {
			return nil, fmt.Errorf("%s is not known yet", k.name)
		}
		api, err := workflowToAPIValue(k, v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k.name, err)
		}
		if api == nil {
			continue
		}
		if k.jq {
			api = map[string]any{"jqQuery": api}
		}
		out[k.apiKey()] = api
	}
	return out, nil
}

func workflowToAPIElem(k workflowField, raw any) (any, error) {
	m, _ := raw.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	if k.customTo != nil {
		return k.customTo(m)
	}
	api, err := workflowToAPIObject(k.kids, m)
	if err != nil {
		return nil, err
	}
	if k.objTo != nil {
		if err := k.objTo(api); err != nil {
			return nil, err
		}
	}
	return api, nil
}

func workflowToAPIValue(k workflowField, v any) (any, error) {
	switch k.kind {
	case workflowString, workflowBool, workflowInt64, workflowFloat64:
		return v, nil
	case workflowJSON:
		text, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("expected JSON text, got %T", v)
		}
		decoded, err := workflowDecodeJSON(text)
		if err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		return decoded, nil
	case workflowStringList, workflowFloatList, workflowMapList:
		items, _ := v.([]any)
		if len(items) == 0 {
			return nil, nil
		}
		return items, nil
	case workflowStringMap:
		m, _ := v.(map[string]any)
		if len(m) == 0 {
			return nil, nil
		}
		return m, nil
	case workflowObject:
		return workflowToAPIElem(k, v)
	case workflowObjectList:
		items, _ := v.([]any)
		if len(items) == 0 {
			return nil, nil
		}
		out := make([]any, len(items))
		for i, item := range items {
			e, err := workflowToAPIElem(k, item)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out[i] = e
		}
		return out, nil
	case workflowObjectMap:
		items, _ := v.(map[string]any)
		if len(items) == 0 {
			return nil, nil
		}
		out := make(map[string]any, len(items))
		for name, item := range items {
			e, err := workflowToAPIElem(k, item)
			if err != nil {
				return nil, fmt.Errorf("[%q]: %w", name, err)
			}
			out[name] = e
		}
		return out, nil
	}
	return nil, fmt.Errorf("unsupported kind %d", k.kind)
}

// ---- API -> HCL tree

func workflowFromAPIObject(kids []workflowField, api map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(kids))
	for _, k := range kids {
		if k.api == "-" {
			continue
		}
		raw, ok := api[k.apiKey()]
		if !ok || raw == nil {
			out[k.name] = nil
			continue
		}
		switch {
		case k.jq:
			m, isMap := raw.(map[string]any)
			q, _ := m["jqQuery"].(string)
			if !isMap || q == "" {
				out[k.name] = nil
				continue
			}
			out[k.name] = q
			continue
		case k.twin && workflowIsJQObject(raw):
			out[k.name] = nil
			continue
		}
		v, err := workflowFromAPIValue(k, raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k.name, err)
		}
		out[k.name] = v
	}
	return out, nil
}

func workflowFromAPIElem(k workflowField, raw any) (map[string]any, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected an object, got %T", raw)
	}
	if k.customFrom != nil {
		return k.customFrom(m)
	}
	cp := make(map[string]any, len(m))
	for key, v := range m {
		cp[key] = v
	}
	if k.objFrom != nil {
		if err := k.objFrom(cp); err != nil {
			return nil, err
		}
	}
	return workflowFromAPIObject(k.kids, cp)
}

func workflowFromAPIValue(k workflowField, raw any) (any, error) {
	switch k.kind {
	case workflowString:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("expected a string, got %T", raw)
		}
		return s, nil
	case workflowBool:
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("expected a boolean, got %T", raw)
		}
		return b, nil
	case workflowInt64:
		return workflowInt64Of(raw)
	case workflowFloat64:
		return workflowFloat64Of(raw)
	case workflowJSON:
		text, err := workflowEncodeJSON(raw)
		if err != nil {
			return nil, err
		}
		return text, nil
	case workflowStringList:
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("expected a list, got %T", raw)
		}
		out := make([]any, len(items))
		for i, item := range items {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("[%d]: expected a string, got %T", i, item)
			}
			out[i] = s
		}
		return out, nil
	case workflowFloatList:
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("expected a list, got %T", raw)
		}
		out := make([]any, len(items))
		for i, item := range items {
			n, err := workflowFloat64Of(item)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out[i] = n
		}
		return out, nil
	case workflowStringMap:
		items, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected a map, got %T", raw)
		}
		out := make(map[string]any, len(items))
		for key, item := range items {
			if item == nil {
				continue
			}
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("[%q]: expected a string, got %T", key, item)
			}
			out[key] = s
		}
		return out, nil
	case workflowMapList:
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("expected a list, got %T", raw)
		}
		out := make([]any, len(items))
		for i, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("[%d]: expected a map, got %T", i, item)
			}
			conv := make(map[string]any, len(m))
			for key, v := range m {
				if s, ok := v.(string); ok {
					conv[key] = s
				}
			}
			out[i] = conv
		}
		return out, nil
	case workflowObject:
		return workflowFromAPIElem(k, raw)
	case workflowObjectList:
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("expected a list, got %T", raw)
		}
		out := make([]any, len(items))
		for i, item := range items {
			e, err := workflowFromAPIElem(k, item)
			if err != nil {
				var unsupported *workflowUnsupportedNodeError
				if errors.As(err, &unsupported) {
					return nil, err
				}
				if m, isMap := item.(map[string]any); isMap {
					if id, isString := m["identifier"].(string); isString {
						return nil, fmt.Errorf("[%d] (identifier %q): %w", i, id, err)
					}
				}
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out[i] = e
		}
		return out, nil
	case workflowObjectMap:
		items, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected an object, got %T", raw)
		}
		out := make(map[string]any, len(items))
		for name, item := range items {
			e, err := workflowFromAPIElem(k, item)
			if err != nil {
				return nil, fmt.Errorf("[%q]: %w", name, err)
			}
			out[name] = e
		}
		return out, nil
	}
	return nil, fmt.Errorf("unsupported kind %d", k.kind)
}

func workflowInt64Of(raw any) (int64, error) {
	switch n := raw.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, nil
		}
		f, err := n.Float64()
		if err != nil {
			return 0, err
		}
		return int64(f), nil
	case int64:
		return n, nil
	case int:
		return int64(n), nil
	case float64:
		return int64(n), nil
	case string:
		return strconv.ParseInt(n, 10, 64)
	}
	return 0, fmt.Errorf("expected an integer, got %T", raw)
}

func workflowFloat64Of(raw any) (float64, error) {
	switch n := raw.(type) {
	case json.Number:
		return n.Float64()
	case float64:
		return n, nil
	case int64:
		return float64(n), nil
	case int:
		return float64(n), nil
	}
	return 0, fmt.Errorf("expected a number, got %T", raw)
}

// ---- prior-aware normalisation: one rule set for Create, Read, Update, Import, the data source and list

func workflowIsEmpty(k workflowField, v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		if k.kind == workflowJSON {
			return x == "" || x == "{}" || x == "[]" || x == "null"
		}
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func workflowHasContent(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	case map[string]any:
		for _, e := range x {
			if workflowHasContent(e) {
				return true
			}
		}
		return false
	}
	return true
}

func workflowDefaultEqual(v, def any) bool {
	switch d := def.(type) {
	case string:
		s, ok := v.(string)
		return ok && s == d
	case bool:
		b, ok := v.(bool)
		return ok && b == d
	case int64:
		n, ok := v.(int64)
		return ok && n == d
	case float64:
		n, ok := v.(float64)
		return ok && n == d
	}
	return false
}

func workflowElemKey(m map[string]any, names []string) string {
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = fmt.Sprint(m[name])
	}
	return strings.Join(parts, "\x00")
}

// workflowCanonKey is the sort key of an element of a canonical list: the key attributes in order, a null
// string as "" and a null or false flag before true. Port's own order is never relied on.
func workflowCanonKey(m map[string]any, names []string) []string {
	parts := make([]string, len(names))
	for i, name := range names {
		switch v := m[name].(type) {
		case nil:
			parts[i] = ""
		case bool:
			if v {
				parts[i] = "1"
			} else {
				parts[i] = "0"
			}
		default:
			parts[i] = fmt.Sprint(v)
		}
	}
	return parts
}

func workflowCanonLess(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// workflowSortCanonical sorts the maps of a list by the canonical key, keeping the order of equal keys.
func workflowSortCanonical(list []any, keyed []string) {
	sort.SliceStable(list, func(i, j int) bool {
		a, _ := list[i].(map[string]any)
		b, _ := list[j].(map[string]any)
		return workflowCanonLess(workflowCanonKey(a, keyed), workflowCanonKey(b, keyed))
	})
}

// workflowReorder returns the response list in prior order (matched by key), then the unmatched items (in the
// canonical order when canon is set), and the prior element each returned item pairs with.
func workflowReorder(vl, pl []any, keyed []string, canon bool) ([]any, []map[string]any) {
	used := make([]bool, len(vl))
	out := make([]any, 0, len(vl))
	pairs := make([]map[string]any, 0, len(vl))
	for _, praw := range pl {
		pm, _ := praw.(map[string]any)
		if pm == nil {
			continue
		}
		key := workflowElemKey(pm, keyed)
		for i, vraw := range vl {
			vm, _ := vraw.(map[string]any)
			if used[i] || vm == nil || workflowElemKey(vm, keyed) != key {
				continue
			}
			used[i] = true
			out = append(out, vraw)
			pairs = append(pairs, pm)
			break
		}
	}
	var rest []any
	for i, vraw := range vl {
		if !used[i] {
			rest = append(rest, vraw)
		}
	}
	if canon {
		workflowSortCanonical(rest, keyed)
	}
	for _, vraw := range rest {
		out = append(out, vraw)
		pairs = append(pairs, nil)
	}
	return out, pairs
}

func workflowNormalizeObject(kids []workflowField, v, p map[string]any) map[string]any {
	out := make(map[string]any, len(kids))
	for _, k := range kids {
		var pv any
		if p != nil {
			pv = p[k.name]
		}
		out[k.name] = workflowNormalizeValue(k, v[k.name], pv)
	}
	return out
}

func workflowNormalizeElem(k workflowField, vm, pm map[string]any) map[string]any {
	if vm == nil {
		vm = map[string]any{}
	}
	out := workflowNormalizeObject(k.kids, vm, pm)
	if k.norm != nil {
		k.norm(out, pm)
	}
	return out
}

func workflowNormalizeValue(k workflowField, v, p any) any {
	switch k.kind {
	case workflowObject:
		vm, _ := v.(map[string]any)
		pm, _ := p.(map[string]any)
		if vm == nil && pm == nil {
			return nil
		}
		out := workflowNormalizeElem(k, vm, pm)
		if (k.force && vm != nil) || pm != nil || workflowHasContent(out) {
			return out
		}
		return nil
	case workflowObjectList:
		vl, _ := v.([]any)
		pl, _ := p.([]any)
		pairs := make([]map[string]any, len(vl))
		if len(k.keyed) > 0 && len(pl) > 0 {
			vl, pairs = workflowReorder(vl, pl, k.keyed, k.canon)
		} else {
			if k.canon {
				vl = append([]any(nil), vl...)
				workflowSortCanonical(vl, k.keyed)
			}
			for i := range vl {
				if i < len(pl) {
					pairs[i], _ = pl[i].(map[string]any)
				}
			}
		}
		out := make([]any, len(vl))
		for i, e := range vl {
			em, _ := e.(map[string]any)
			out[i] = workflowNormalizeElem(k, em, pairs[i])
		}
		if len(out) == 0 && !k.block && p == nil {
			return nil
		}
		return out
	case workflowObjectMap:
		vm, _ := v.(map[string]any)
		pm, _ := p.(map[string]any)
		out := make(map[string]any, len(vm))
		for name, e := range vm {
			em, _ := e.(map[string]any)
			var pe map[string]any
			if pm != nil {
				pe, _ = pm[name].(map[string]any)
			}
			out[name] = workflowNormalizeElem(k, em, pe)
		}
		if len(out) == 0 && p == nil {
			return nil
		}
		return out
	}
	if workflowIsEmpty(k, v) {
		if p != nil && workflowIsEmpty(k, p) {
			return p
		}
		return nil
	}
	if k.def != nil && p == nil && workflowDefaultEqual(v, k.def) {
		return nil
	}
	if k.kind == workflowJSON && p != nil {
		vs, _ := v.(string)
		ps, _ := p.(string)
		if workflowJSONEqual(vs, ps) {
			return p
		}
	}
	return v
}
