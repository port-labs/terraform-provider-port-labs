// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/boolvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// The action schema is described once, as a tree of actionField values (action_spec.go). The resource schema, the data
// source schema, the expand (Terraform value to Port request body) and the flatten (Port response to Terraform value)
// all walk that tree, so the resource, the data source and the list resource cannot drift apart.

type actionKind int

const (
	actionKindString actionKind = iota
	actionKindBool
	// actionKindJSON is a jsontypes.Normalized attribute holding API-shaped JSON.
	actionKindJSON
	// actionKindBoolString is a string that is sent as a JSON boolean when it is exactly "true" or "false".
	actionKindBoolString
	actionKindStringList
	actionKindStringMap
	actionKindJSONMap
	actionKindObject
	actionKindObjectList
	actionKindObjectMap
	// actionKindUnion is an object with one named variant per wire type; exactly one variant is set.
	actionKindUnion
)

type actionField struct {
	TF       string
	API      string
	Kind     actionKind
	Required bool
	Computed bool // Optional+Computed
	Desc     string

	// Fields are the attributes of an object, of each element of an object list or map, or the variants of a union.
	Fields []*actionField
	// Variant is the wire value of the discriminator for a union variant (a variant of kind actionKindBool is a bare boolean).
	Variant string
	// Const are wire keys that every value of this object carries and that carry no attribute (automation condition type JQ).
	Const map[string]any
	// Pointer is the JSON pointer into the pinned request schema that validates a JSON attribute (or each map element).
	Pointer string
	// Closed lists the only values a response may carry for a string whose value selects behavior (the event type); any
	// other value fails the flatten instead of reaching state.
	Closed []string

	StringValidators []validator.String
	ListValidators   []validator.List
	MapValidators    []validator.Map
	ObjectValidators []validator.Object
}

type actionOpt func(*actionField)

func actionReq() actionOpt { return func(f *actionField) { f.Required = true } }

func actionComputed() actionOpt { return func(f *actionField) { f.Computed = true } }

func actionVariant(v string) actionOpt { return func(f *actionField) { f.Variant = v } }

func actionConst(c map[string]any) actionOpt { return func(f *actionField) { f.Const = c } }

func actionPointer(p string) actionOpt { return func(f *actionField) { f.Pointer = p } }

func actionClosed(values []string) actionOpt { return func(f *actionField) { f.Closed = values } }

func actionStrVal(v ...validator.String) actionOpt {
	return func(f *actionField) { f.StringValidators = append(f.StringValidators, v...) }
}

func actionListVal(v ...validator.List) actionOpt {
	return func(f *actionField) { f.ListValidators = append(f.ListValidators, v...) }
}

func actionMapVal(v ...validator.Map) actionOpt {
	return func(f *actionField) { f.MapValidators = append(f.MapValidators, v...) }
}

func actionNew(kind actionKind, tf, api, desc string, opts []actionOpt, fields []*actionField) *actionField {
	f := &actionField{TF: tf, API: api, Kind: kind, Desc: desc, Fields: fields}
	for _, o := range opts {
		o(f)
	}
	return f
}

func actionString(tf, api, desc string, opts ...actionOpt) *actionField {
	return actionNew(actionKindString, tf, api, desc, opts, nil)
}

func actionBool(tf, api, desc string, opts ...actionOpt) *actionField {
	return actionNew(actionKindBool, tf, api, desc, opts, nil)
}

func actionJSON(tf, api, desc string, opts ...actionOpt) *actionField {
	return actionNew(actionKindJSON, tf, api, desc, opts, nil)
}

func actionBoolString(tf, api, desc string, opts ...actionOpt) *actionField {
	return actionNew(actionKindBoolString, tf, api, desc, opts, nil)
}

func actionStringList(tf, api, desc string, opts ...actionOpt) *actionField {
	return actionNew(actionKindStringList, tf, api, desc, opts, nil)
}

func actionStringMap(tf, api, desc string, opts ...actionOpt) *actionField {
	return actionNew(actionKindStringMap, tf, api, desc, opts, nil)
}

func actionJSONMap(tf, api, desc string, opts ...actionOpt) *actionField {
	return actionNew(actionKindJSONMap, tf, api, desc, opts, nil)
}

func actionObject(tf, api, desc string, fields []*actionField, opts ...actionOpt) *actionField {
	return actionNew(actionKindObject, tf, api, desc, opts, fields)
}

func actionObjectList(tf, api, desc string, fields []*actionField, opts ...actionOpt) *actionField {
	return actionNew(actionKindObjectList, tf, api, desc, opts, fields)
}

func actionObjectMap(tf, api, desc string, fields []*actionField, opts ...actionOpt) *actionField {
	return actionNew(actionKindObjectMap, tf, api, desc, opts, fields)
}

func actionUnion(tf, api, desc string, variants []*actionField, opts ...actionOpt) *actionField {
	return actionNew(actionKindUnion, tf, api, desc, opts, variants)
}

// ---- attribute types and null values

func (f *actionField) elementObjectType() types.ObjectType {
	attrs := make(map[string]attr.Type, len(f.Fields))
	for _, c := range f.Fields {
		attrs[c.TF] = c.attrType()
	}
	return types.ObjectType{AttrTypes: attrs}
}

func (f *actionField) attrType() attr.Type {
	switch f.Kind {
	case actionKindString, actionKindBoolString:
		return types.StringType
	case actionKindBool:
		return types.BoolType
	case actionKindJSON:
		return jsontypes.NormalizedType{}
	case actionKindStringList:
		return types.ListType{ElemType: types.StringType}
	case actionKindStringMap:
		return types.MapType{ElemType: types.StringType}
	case actionKindJSONMap:
		return types.MapType{ElemType: jsontypes.NormalizedType{}}
	case actionKindObject, actionKindUnion:
		return f.elementObjectType()
	case actionKindObjectList:
		return types.ListType{ElemType: f.elementObjectType()}
	case actionKindObjectMap:
		return types.MapType{ElemType: f.elementObjectType()}
	}
	panic(fmt.Sprintf("action field %s has unknown kind %d", f.TF, f.Kind))
}

func (f *actionField) nullValue() attr.Value {
	switch f.Kind {
	case actionKindString, actionKindBoolString:
		return types.StringNull()
	case actionKindBool:
		return types.BoolNull()
	case actionKindJSON:
		return jsontypes.NewNormalizedNull()
	case actionKindStringList:
		return types.ListNull(types.StringType)
	case actionKindStringMap:
		return types.MapNull(types.StringType)
	case actionKindJSONMap:
		return types.MapNull(jsontypes.NormalizedType{})
	case actionKindObject, actionKindUnion:
		return types.ObjectNull(f.elementObjectType().AttrTypes)
	case actionKindObjectList:
		return types.ListNull(f.elementObjectType())
	case actionKindObjectMap:
		return types.MapNull(f.elementObjectType())
	}
	panic(fmt.Sprintf("action field %s has unknown kind %d", f.TF, f.Kind))
}

// ---- schemas

func (f *actionField) unionSiblings(self *actionField) []path.Expression {
	var out []path.Expression
	for _, v := range f.Fields {
		if v != self {
			out = append(out, path.MatchRoot(f.TF).AtName(v.TF))
		}
	}
	return out
}

func (f *actionField) resourceChildren() map[string]rschema.Attribute {
	out := make(map[string]rschema.Attribute, len(f.Fields))
	for _, c := range f.Fields {
		if f.Kind == actionKindUnion {
			out[c.TF] = c.resourceVariantAttribute(f.unionSiblings(c))
			continue
		}
		out[c.TF] = c.resourceAttribute()
	}
	return out
}

// resourceVariantAttribute is a union member: optional, and exactly one member is configured (the validator sits
// on each variant with its sibling paths, never on the wrapper).
func (f *actionField) resourceVariantAttribute(siblings []path.Expression) rschema.Attribute {
	if f.Kind == actionKindBool {
		return rschema.BoolAttribute{
			Optional:            true,
			Description:         f.Desc,
			MarkdownDescription: f.Desc,
			Validators:          []validator.Bool{boolvalidator.ExactlyOneOf(siblings...)},
		}
	}
	return rschema.SingleNestedAttribute{
		Optional:            true,
		Description:         f.Desc,
		MarkdownDescription: f.Desc,
		Attributes:          f.resourceChildren(),
		Validators:          append([]validator.Object{objectvalidator.ExactlyOneOf(siblings...)}, f.ObjectValidators...),
	}
}

func (f *actionField) resourceAttribute() rschema.Attribute {
	required := f.Required
	optional := !f.Required
	switch f.Kind {
	case actionKindString, actionKindBoolString:
		return rschema.StringAttribute{Required: required, Optional: optional, Computed: f.Computed, Description: f.Desc, MarkdownDescription: f.Desc, Validators: f.StringValidators}
	case actionKindBool:
		return rschema.BoolAttribute{Required: required, Optional: optional, Description: f.Desc, MarkdownDescription: f.Desc}
	case actionKindJSON:
		validators := append([]validator.String{}, f.StringValidators...)
		if f.Pointer != "" {
			validators = append(validators, actionJSONValidator{Pointer: f.Pointer})
		}
		return rschema.StringAttribute{CustomType: jsontypes.NormalizedType{}, Required: required, Optional: optional, Description: f.Desc, MarkdownDescription: f.Desc, Validators: validators}
	case actionKindStringList:
		return rschema.ListAttribute{ElementType: types.StringType, Required: required, Optional: optional, Description: f.Desc, MarkdownDescription: f.Desc, Validators: f.ListValidators}
	case actionKindStringMap:
		return rschema.MapAttribute{ElementType: types.StringType, Required: required, Optional: optional, Description: f.Desc, MarkdownDescription: f.Desc, Validators: f.MapValidators}
	case actionKindJSONMap:
		validators := append([]validator.Map{}, f.MapValidators...)
		if f.Pointer != "" {
			validators = append(validators, mapvalidator.ValueStringsAre(actionJSONValidator{Pointer: f.Pointer}))
		}
		return rschema.MapAttribute{ElementType: jsontypes.NormalizedType{}, Required: required, Optional: optional, Description: f.Desc, MarkdownDescription: f.Desc, Validators: validators}
	case actionKindObject, actionKindUnion:
		return rschema.SingleNestedAttribute{
			Required: required, Optional: optional || f.Computed, Computed: f.Computed,
			Description: f.Desc, MarkdownDescription: f.Desc,
			Attributes: f.resourceChildren(), Validators: f.ObjectValidators,
		}
	case actionKindObjectList:
		return rschema.ListNestedAttribute{
			Required: required, Optional: optional, Description: f.Desc, MarkdownDescription: f.Desc,
			NestedObject: rschema.NestedAttributeObject{Attributes: f.resourceChildren()}, Validators: f.ListValidators,
		}
	case actionKindObjectMap:
		return rschema.MapNestedAttribute{
			Required: required, Optional: optional, Description: f.Desc, MarkdownDescription: f.Desc,
			NestedObject: rschema.NestedAttributeObject{Attributes: f.resourceChildren()}, Validators: f.MapValidators,
		}
	}
	panic(fmt.Sprintf("action field %s has unknown kind %d", f.TF, f.Kind))
}

func (f *actionField) dataSourceChildren() map[string]dschema.Attribute {
	out := make(map[string]dschema.Attribute, len(f.Fields))
	for _, c := range f.Fields {
		out[c.TF] = c.dataSourceAttribute()
	}
	return out
}

func (f *actionField) dataSourceAttribute() dschema.Attribute {
	switch f.Kind {
	case actionKindString, actionKindBoolString:
		return dschema.StringAttribute{Computed: true, Description: f.Desc, MarkdownDescription: f.Desc}
	case actionKindBool:
		return dschema.BoolAttribute{Computed: true, Description: f.Desc, MarkdownDescription: f.Desc}
	case actionKindJSON:
		return dschema.StringAttribute{CustomType: jsontypes.NormalizedType{}, Computed: true, Description: f.Desc, MarkdownDescription: f.Desc}
	case actionKindStringList:
		return dschema.ListAttribute{ElementType: types.StringType, Computed: true, Description: f.Desc, MarkdownDescription: f.Desc}
	case actionKindStringMap:
		return dschema.MapAttribute{ElementType: types.StringType, Computed: true, Description: f.Desc, MarkdownDescription: f.Desc}
	case actionKindJSONMap:
		return dschema.MapAttribute{ElementType: jsontypes.NormalizedType{}, Computed: true, Description: f.Desc, MarkdownDescription: f.Desc}
	case actionKindObject, actionKindUnion:
		return dschema.SingleNestedAttribute{Computed: true, Description: f.Desc, MarkdownDescription: f.Desc, Attributes: f.dataSourceChildren()}
	case actionKindObjectList:
		return dschema.ListNestedAttribute{Computed: true, Description: f.Desc, MarkdownDescription: f.Desc, NestedObject: dschema.NestedAttributeObject{Attributes: f.dataSourceChildren()}}
	case actionKindObjectMap:
		return dschema.MapNestedAttribute{Computed: true, Description: f.Desc, MarkdownDescription: f.Desc, NestedObject: dschema.NestedAttributeObject{Attributes: f.dataSourceChildren()}}
	}
	panic(fmt.Sprintf("action field %s has unknown kind %d", f.TF, f.Kind))
}

// ---- expand: Terraform value -> Port request value

// actionExpandState records what expand could not turn into a request value. A body that was built while something was
// unknown or not valid JSON is incomplete, so it is never validated as a whole (unknown is not invalid).
type actionExpandState struct {
	incomplete bool
}

// expand returns the request value of v and whether it is sent at all: null and unknown values are not sent.
func (f *actionField) expand(v attr.Value, st *actionExpandState) (any, bool) {
	if v == nil || v.IsNull() {
		return nil, false
	}
	if v.IsUnknown() {
		// An Optional+Computed value the plan leaves for Port to fill in is not sent; it is not an unknown definition.
		if !f.Computed {
			st.incomplete = true
		}
		return nil, false
	}
	switch f.Kind {
	case actionKindString:
		s, ok := v.(basetypes.StringValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		return s.ValueString(), true
	case actionKindBoolString:
		s, ok := v.(basetypes.StringValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		switch s.ValueString() {
		case "true":
			return true, true
		case "false":
			return false, true
		}
		return s.ValueString(), true
	case actionKindBool:
		b, ok := v.(basetypes.BoolValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		return b.ValueBool(), true
	case actionKindJSON:
		return actionExpandJSON(v, st)
	case actionKindStringList:
		l, ok := v.(basetypes.ListValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		out := make([]any, 0, len(l.Elements()))
		for _, e := range l.Elements() {
			if s, ok := actionExpandScalar(e, st); ok {
				out = append(out, s)
			}
		}
		return out, true
	case actionKindStringMap:
		m, ok := v.(basetypes.MapValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		out := make(map[string]any, len(m.Elements()))
		for k, e := range m.Elements() {
			if s, ok := actionExpandScalar(e, st); ok {
				out[k] = s
			}
		}
		return out, true
	case actionKindJSONMap:
		m, ok := v.(basetypes.MapValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		out := make(map[string]any, len(m.Elements()))
		for k, e := range m.Elements() {
			if doc, ok := actionExpandJSON(e, st); ok {
				out[k] = doc
			}
		}
		return out, true
	case actionKindObject:
		o, ok := v.(basetypes.ObjectValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		return f.expandObject(o, st), true
	case actionKindUnion:
		o, ok := v.(basetypes.ObjectValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		return f.expandUnion(o, st)
	case actionKindObjectList:
		l, ok := v.(basetypes.ListValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		out := make([]any, 0, len(l.Elements()))
		for _, e := range l.Elements() {
			o, ok := e.(basetypes.ObjectValue)
			if !ok || o.IsNull() || o.IsUnknown() {
				st.incomplete = true
				continue
			}
			out = append(out, f.expandObject(o, st))
		}
		return out, true
	case actionKindObjectMap:
		m, ok := v.(basetypes.MapValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		out := make(map[string]any, len(m.Elements()))
		for k, e := range m.Elements() {
			o, ok := e.(basetypes.ObjectValue)
			if !ok || o.IsNull() || o.IsUnknown() {
				st.incomplete = true
				continue
			}
			out[k] = f.expandObject(o, st)
		}
		return out, true
	}
	return nil, false
}

func actionExpandScalar(v attr.Value, st *actionExpandState) (any, bool) {
	s, ok := v.(basetypes.StringValue)
	if !ok || s.IsNull() || s.IsUnknown() {
		st.incomplete = true
		return nil, false
	}
	return s.ValueString(), true
}

func actionExpandJSON(v attr.Value, st *actionExpandState) (any, bool) {
	s, ok := v.(basetypes.StringValuable)
	if !ok {
		st.incomplete = true
		return nil, false
	}
	sv, diags := s.ToStringValue(context.Background())
	if diags.HasError() || sv.IsNull() || sv.IsUnknown() {
		st.incomplete = true
		return nil, false
	}
	doc, err := actionDecodeJSON(sv.ValueString())
	if err != nil {
		st.incomplete = true
		return nil, false
	}
	return doc, true
}

func (f *actionField) expandObject(o basetypes.ObjectValue, st *actionExpandState) map[string]any {
	out := make(map[string]any, len(f.Fields)+len(f.Const))
	attrs := o.Attributes()
	for _, c := range f.Fields {
		if val, ok := c.expand(attrs[c.TF], st); ok {
			out[c.API] = val
		}
	}
	for k, v := range f.Const {
		out[k] = v
	}
	return out
}

func (f *actionField) expandUnion(o basetypes.ObjectValue, st *actionExpandState) (any, bool) {
	attrs := o.Attributes()
	for _, variant := range f.Fields {
		val := attrs[variant.TF]
		if val == nil || val.IsNull() {
			continue
		}
		if val.IsUnknown() {
			st.incomplete = true
			return nil, false
		}
		if variant.Kind == actionKindBool {
			b, ok := val.(basetypes.BoolValue)
			if !ok {
				st.incomplete = true
				return nil, false
			}
			return b.ValueBool(), true
		}
		vo, ok := val.(basetypes.ObjectValue)
		if !ok {
			st.incomplete = true
			return nil, false
		}
		body := variant.expandObject(vo, st)
		if variant.Variant != "" {
			body["type"] = variant.Variant
		}
		return body, true
	}
	return nil, false
}

// ---- flatten: Port response value -> Terraform value

func actionPriorAttr(prior attr.Value, name string) attr.Value {
	o, ok := prior.(basetypes.ObjectValue)
	if !ok || o.IsNull() || o.IsUnknown() {
		return nil
	}
	return o.Attributes()[name]
}

// actionPriorKept reports whether the prior value is known, not null and for a collection empty. A configured empty
// collection is kept as empty; every other empty value Port returns is an absent value (empty is not null).
func actionPriorEmptyKept(prior attr.Value) bool {
	if prior == nil || prior.IsNull() || prior.IsUnknown() {
		return false
	}
	switch p := prior.(type) {
	case basetypes.ListValue:
		return len(p.Elements()) == 0
	case basetypes.MapValue:
		return len(p.Elements()) == 0
	}
	return false
}

func actionEmptyJSON(raw any) bool {
	switch r := raw.(type) {
	case map[string]any:
		return len(r) == 0
	case []any:
		return len(r) == 0
	}
	return false
}

// actionFlattenJSON stores a JSON document: the prior string when it is semantically equal to the response (so a plan
// with different formatting stays empty), otherwise the canonical encoding of the response. Null, empty objects and
// empty lists Port adds on its own are null, unless the prior value is that same empty document.
func actionFlattenJSON(raw any, prior attr.Value) (jsontypes.Normalized, error) {
	var priorDoc any
	priorKnown := false
	if p, ok := prior.(jsontypes.Normalized); ok && !p.IsNull() && !p.IsUnknown() {
		if doc, err := actionDecodeJSON(p.ValueString()); err == nil {
			priorDoc, priorKnown = doc, true
		}
	}
	if raw == nil {
		if priorKnown && actionEmptyJSON(priorDoc) {
			return prior.(jsontypes.Normalized), nil
		}
		return jsontypes.NewNormalizedNull(), nil
	}
	if priorKnown && reflect.DeepEqual(priorDoc, raw) {
		return prior.(jsontypes.Normalized), nil
	}
	if actionEmptyJSON(raw) {
		return jsontypes.NewNormalizedNull(), nil
	}
	encoded, err := actionMarshalJSON(raw)
	if err != nil {
		return jsontypes.NewNormalizedNull(), err
	}
	return jsontypes.NewNormalizedValue(encoded), nil
}

// flattenAbsent is the value of a collection Port did not return: null, except when the prior value is an empty collection
// the user configured, which stays as written.
func (f *actionField) flattenAbsent(prior attr.Value) attr.Value {
	if actionPriorEmptyKept(prior) {
		return prior
	}
	return f.nullValue()
}

func (f *actionField) flattenError(format string, args ...any) error {
	return fmt.Errorf("%s: %s", f.TF, fmt.Sprintf(format, args...))
}

// flatten turns a Port response value into the Terraform value of f. prior is the value the state or plan holds (nil
// when there is none) and only decides representation: it never fills a value Port did not return.
func (f *actionField) flatten(raw any, prior attr.Value) (attr.Value, error) {
	switch f.Kind {
	case actionKindString:
		if raw == nil {
			return types.StringNull(), nil
		}
		s, ok := raw.(string)
		if !ok {
			return nil, f.flattenError("expected a string, got %T", raw)
		}
		if s == "" {
			return types.StringNull(), nil
		}
		if len(f.Closed) > 0 && !slices.Contains(f.Closed, s) {
			return nil, f.flattenError("unsupported value %q (supported: %s)", s, strings.Join(f.Closed, ", "))
		}
		return types.StringValue(s), nil
	case actionKindBoolString:
		switch r := raw.(type) {
		case nil:
			return types.StringNull(), nil
		case bool:
			return types.StringValue(fmt.Sprintf("%t", r)), nil
		case string:
			if r == "" {
				return types.StringNull(), nil
			}
			return types.StringValue(r), nil
		}
		return nil, f.flattenError("expected a boolean or a string, got %T", raw)
	case actionKindBool:
		if raw == nil {
			return types.BoolNull(), nil
		}
		b, ok := raw.(bool)
		if !ok {
			return nil, f.flattenError("expected a boolean, got %T", raw)
		}
		return types.BoolValue(b), nil
	case actionKindJSON:
		v, err := actionFlattenJSON(raw, prior)
		if err != nil {
			return nil, f.flattenError("%v", err)
		}
		return v, nil
	case actionKindStringList:
		return f.flattenStringList(raw, prior)
	case actionKindStringMap:
		return f.flattenStringMap(raw, prior)
	case actionKindJSONMap:
		return f.flattenJSONMap(raw, prior)
	case actionKindObject:
		return f.flattenObjectValue(raw, prior)
	case actionKindUnion:
		return f.flattenUnion(raw, prior)
	case actionKindObjectList:
		return f.flattenObjectList(raw, prior)
	case actionKindObjectMap:
		return f.flattenObjectMap(raw, prior)
	}
	return nil, f.flattenError("unknown kind")
}

func (f *actionField) flattenStringList(raw any, prior attr.Value) (attr.Value, error) {
	if raw == nil {
		return f.flattenAbsent(prior), nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, f.flattenError("expected a list, got %T", raw)
	}
	if len(list) == 0 {
		if actionPriorEmptyKept(prior) {
			return types.ListValueMust(types.StringType, []attr.Value{}), nil
		}
		return f.nullValue(), nil
	}
	elems := make([]attr.Value, 0, len(list))
	for _, e := range list {
		s, ok := e.(string)
		if !ok {
			return nil, f.flattenError("expected a list of strings, got an element of type %T", e)
		}
		elems = append(elems, types.StringValue(s))
	}
	return types.ListValueMust(types.StringType, elems), nil
}

func (f *actionField) flattenStringMap(raw any, prior attr.Value) (attr.Value, error) {
	if raw == nil {
		return f.flattenAbsent(prior), nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, f.flattenError("expected an object, got %T", raw)
	}
	if len(m) == 0 {
		if actionPriorEmptyKept(prior) {
			return types.MapValueMust(types.StringType, map[string]attr.Value{}), nil
		}
		return f.nullValue(), nil
	}
	elems := make(map[string]attr.Value, len(m))
	for k, e := range m {
		s, ok := e.(string)
		if !ok {
			return nil, f.flattenError("expected string values, got %T for %q", e, k)
		}
		elems[k] = types.StringValue(s)
	}
	return types.MapValueMust(types.StringType, elems), nil
}

func actionPriorMapElement(prior attr.Value, key string) attr.Value {
	m, ok := prior.(basetypes.MapValue)
	if !ok || m.IsNull() || m.IsUnknown() {
		return nil
	}
	return m.Elements()[key]
}

func actionPriorListElement(prior attr.Value, idx int) attr.Value {
	l, ok := prior.(basetypes.ListValue)
	if !ok || l.IsNull() || l.IsUnknown() || idx >= len(l.Elements()) {
		return nil
	}
	return l.Elements()[idx]
}

func (f *actionField) flattenJSONMap(raw any, prior attr.Value) (attr.Value, error) {
	// A Required map is never null (Terraform rejects it): an empty or missing map is the empty map whatever the prior
	// value, so an import and the data source read {} exactly as the configuration wrote it.
	if raw == nil {
		if f.Required {
			return types.MapValueMust(jsontypes.NormalizedType{}, map[string]attr.Value{}), nil
		}
		return f.flattenAbsent(prior), nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, f.flattenError("expected an object, got %T", raw)
	}
	if len(m) == 0 {
		if f.Required || actionPriorEmptyKept(prior) {
			return types.MapValueMust(jsontypes.NormalizedType{}, map[string]attr.Value{}), nil
		}
		return f.nullValue(), nil
	}
	elems := make(map[string]attr.Value, len(m))
	for k, e := range m {
		// An element is always stored: a JSON null or an empty object is a value the user configured, not filler.
		if e == nil {
			return nil, f.flattenError("the value of %q is null", k)
		}
		v, err := actionFlattenJSON(e, actionPriorMapElement(prior, k))
		if err != nil {
			return nil, f.flattenError("%v", err)
		}
		if v.IsNull() {
			encoded, err := actionMarshalJSON(e)
			if err != nil {
				return nil, f.flattenError("%v", err)
			}
			v = jsontypes.NewNormalizedValue(encoded)
		}
		elems[k] = v
	}
	return types.MapValueMust(jsontypes.NormalizedType{}, elems), nil
}

func (f *actionField) flattenObjectFields(raw map[string]any, prior attr.Value) (basetypes.ObjectValue, error) {
	attrTypes := f.elementObjectType().AttrTypes
	values := make(map[string]attr.Value, len(f.Fields))
	for _, c := range f.Fields {
		v, err := c.flatten(raw[c.API], actionPriorAttr(prior, c.TF))
		if err != nil {
			return basetypes.ObjectValue{}, fmt.Errorf("%s.%w", f.TF, err)
		}
		values[c.TF] = v
	}
	obj, diags := types.ObjectValue(attrTypes, values)
	if diags.HasError() {
		return basetypes.ObjectValue{}, f.flattenError("building the object: %v", diags)
	}
	return obj, nil
}

func (f *actionField) flattenObjectValue(raw any, prior attr.Value) (attr.Value, error) {
	if raw == nil {
		return f.nullValue(), nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, f.flattenError("expected an object, got %T", raw)
	}
	for k, want := range f.Const {
		if m[k] != want {
			return nil, f.flattenError("unsupported %s %v (this provider supports %v)", k, m[k], want)
		}
	}
	return f.flattenObjectFields(m, prior)
}

func (f *actionField) flattenUnion(raw any, prior attr.Value) (attr.Value, error) {
	if raw == nil {
		return f.nullValue(), nil
	}
	attrTypes := f.elementObjectType().AttrTypes
	values := make(map[string]attr.Value, len(f.Fields))
	for _, variant := range f.Fields {
		values[variant.TF] = variant.nullValue()
	}
	var selected *actionField
	var selectedValue attr.Value
	switch r := raw.(type) {
	case bool:
		for _, variant := range f.Fields {
			if variant.Kind == actionKindBool {
				selected, selectedValue = variant, types.BoolValue(r)
			}
		}
	case map[string]any:
		typeName, _ := r["type"].(string)
		// A variant without a wire discriminator (required_approval.user_s) is the object a response carries when no
		// discriminated variant matches.
		var fallback *actionField
		for _, variant := range f.Fields {
			if variant.Kind != actionKindObject {
				continue
			}
			switch variant.Variant {
			case "":
				fallback = variant
			case typeName:
				selected = variant
			}
		}
		if selected == nil {
			selected = fallback
		}
		if selected == nil {
			return nil, f.flattenError("unsupported type %q (supported: %s)", typeName, strings.Join(f.variantNames(), ", "))
		}
		obj, err := selected.flattenObjectFields(r, actionPriorAttr(prior, selected.TF))
		if err != nil {
			return nil, fmt.Errorf("%s.%w", f.TF, err)
		}
		selectedValue = obj
	default:
		return nil, f.flattenError("expected an object, got %T", raw)
	}
	if selected == nil {
		return nil, f.flattenError("unsupported value of type %T (supported: %s)", raw, strings.Join(f.variantNames(), ", "))
	}
	values[selected.TF] = selectedValue
	obj, diags := types.ObjectValue(attrTypes, values)
	if diags.HasError() {
		return nil, f.flattenError("building the object: %v", diags)
	}
	return obj, nil
}

func (f *actionField) variantNames() []string {
	names := make([]string, 0, len(f.Fields))
	for _, v := range f.Fields {
		if v.Kind == actionKindBool {
			names = append(names, "boolean")
		} else {
			names = append(names, v.Variant)
		}
	}
	sort.Strings(names)
	return names
}

func (f *actionField) flattenObjectList(raw any, prior attr.Value) (attr.Value, error) {
	if raw == nil {
		return f.flattenAbsent(prior), nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, f.flattenError("expected a list, got %T", raw)
	}
	elemType := f.elementObjectType()
	if len(list) == 0 {
		if actionPriorEmptyKept(prior) {
			return types.ListValueMust(elemType, []attr.Value{}), nil
		}
		return f.nullValue(), nil
	}
	elems := make([]attr.Value, 0, len(list))
	for i, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			return nil, f.flattenError("expected a list of objects, got an element of type %T", e)
		}
		obj, err := f.flattenObjectFields(m, actionPriorListElement(prior, i))
		if err != nil {
			return nil, err
		}
		elems = append(elems, obj)
	}
	return types.ListValueMust(elemType, elems), nil
}

func (f *actionField) flattenObjectMap(raw any, prior attr.Value) (attr.Value, error) {
	if raw == nil {
		return f.flattenAbsent(prior), nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, f.flattenError("expected an object, got %T", raw)
	}
	elemType := f.elementObjectType()
	if len(m) == 0 {
		if actionPriorEmptyKept(prior) {
			return types.MapValueMust(elemType, map[string]attr.Value{}), nil
		}
		return f.nullValue(), nil
	}
	elems := make(map[string]attr.Value, len(m))
	for k, e := range m {
		em, ok := e.(map[string]any)
		if !ok {
			return nil, f.flattenError("expected an object for %q, got %T", k, e)
		}
		obj, err := f.flattenObjectFields(em, actionPriorMapElement(prior, k))
		if err != nil {
			return nil, err
		}
		elems[k] = obj
	}
	return types.MapValueMust(elemType, elems), nil
}
