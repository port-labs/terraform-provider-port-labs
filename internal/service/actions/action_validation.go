// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/port-experimental/port_labs_tf_provider/internal/validate"
)

// actionPinnedSpecSHA256 is the sha256 of the Port OpenAPI document the embedded schema was extracted from
// (extract_action_schema.py). TestActionPinnedSchemaCoverage checks the embedded document records it.
const actionPinnedSpecSHA256 = "4987f92b4a61e8af4a9f83e8eda9f6d6929e2a67683bdb523b8d0b83d54123bc"

// actionIdentifierSpecPattern is the identifier pattern of the pinned schema. Go's RE2 has no negative lookahead, so
// it is evaluated as validate.ValidActionIdentifier.
const actionIdentifierSpecPattern = `^(?!\.{1,2}$)[\p{L}0-9@_.+:=-]+$`

//go:embed action_pinned_schema.json
var actionPinnedSchemaJSON []byte

// actionPinnedDoc is the resolved POST and PUT /v1/actions request schema of the pinned Port OpenAPI spec.
type actionPinnedDoc struct {
	Source struct {
		SHA256 string `json:"sha256"`
	} `json:"source"`
	Schema      map[string]any `json:"schema"`
	Definitions map[string]any `json:"definitions"`
}

var actionPinnedOnce = sync.OnceValue(func() *actionPinnedDoc {
	var doc actionPinnedDoc
	dec := json.NewDecoder(bytes.NewReader(actionPinnedSchemaJSON))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		panic(fmt.Sprintf("embedded action schema is invalid: %v", err))
	}
	return &doc
})

var actionPatternCache sync.Map // pattern -> *regexp.Regexp

// actionViolation is one rule a JSON document breaks. Pointer is a JSON pointer into the validated document.
type actionViolation struct {
	Pointer string
	Message string
}

func (v actionViolation) String() string {
	at := v.Pointer
	if at == "" {
		at = "(document root)"
	}
	return fmt.Sprintf("%s: %s", at, v.Message)
}

type actionKeywordHandler func(d *actionPinnedDoc, keyword any, schema map[string]any, inst any, ptr string) []actionViolation

// actionKeywordHandlers is the keyword set of the pinned schema. A keyword of the embedded schema without a
// handler here is reported by TestActionPinnedSchemaCoverage, so a schema update never passes silently.
var actionKeywordHandlers map[string]actionKeywordHandler

// The handlers call Validate, which reads actionKeywordHandlers: filled in init to avoid an initialization cycle.
func init() {
	actionKeywordHandlers = map[string]actionKeywordHandler{
		"type":                 actionKeywordType,
		"enum":                 actionKeywordEnum,
		"required":             actionKeywordRequired,
		"properties":           actionKeywordProperties,
		"additionalProperties": actionKeywordAdditionalProperties,
		"items":                actionKeywordItems,
		"oneOf":                actionKeywordOneOf,
		"anyOf":                actionKeywordAnyOf,
		"allOf":                actionKeywordAllOf,
		"$ref":                 actionKeywordRef,
		"format":               actionKeywordFormat,
		"pattern":              actionKeywordPattern,
		"minLength":            actionKeywordMinLength,
		"maxLength":            actionKeywordMaxLength,
		"propertyNames":        actionKeywordPropertyNames,
		"minItems":             actionKeywordMinItems,
		"minimum":              actionKeywordMinimum,
		"maximum":              actionKeywordMaximum,
		"dependencies":         actionKeywordDependencies,
	}
}

// actionAnnotationKeywords never constrain a value.
var actionAnnotationKeywords = map[string]bool{"default": true}

// actionSchemaDefinition resolves a local `#/definitions/<name>` reference.
func (d *actionPinnedDoc) definition(ref string) (map[string]any, bool) {
	name, ok := strings.CutPrefix(ref, "#/definitions/")
	if !ok {
		return nil, false
	}
	def, ok := d.Definitions[name].(map[string]any)
	return def, ok
}

// schemaAt resolves a JSON pointer (`/properties/trigger/oneOf/0`) against the root schema.
func (d *actionPinnedDoc) schemaAt(pointer string) (map[string]any, error) {
	var node any = d.Schema
	for _, seg := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		if seg == "" {
			continue
		}
		switch n := node.(type) {
		case map[string]any:
			next, ok := n[seg]
			if !ok {
				return nil, fmt.Errorf("pinned action schema has no %q at %q", seg, pointer)
			}
			node = next
		case []any:
			var idx int
			if _, err := fmt.Sscanf(seg, "%d", &idx); err != nil || idx < 0 || idx >= len(n) {
				return nil, fmt.Errorf("pinned action schema has no index %q at %q", seg, pointer)
			}
			node = n[idx]
		default:
			return nil, fmt.Errorf("pinned action schema cannot descend into %q at %q", seg, pointer)
		}
	}
	m, ok := node.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("pinned action schema at %q is not a schema object", pointer)
	}
	return m, nil
}

// Validate checks inst (decoded JSON, numbers as json.Number) against schema and returns every rule it breaks.
func (d *actionPinnedDoc) Validate(schema map[string]any, inst any, ptr string) []actionViolation {
	var out []actionViolation
	keywords := make([]string, 0, len(schema))
	for k := range schema {
		keywords = append(keywords, k)
	}
	sort.Strings(keywords)
	for _, k := range keywords {
		if actionAnnotationKeywords[k] {
			continue
		}
		h, ok := actionKeywordHandlers[k]
		if !ok {
			out = append(out, actionViolation{Pointer: ptr, Message: fmt.Sprintf("the pinned schema uses the unsupported keyword %q", k)})
			continue
		}
		out = append(out, h(d, schema[k], schema, inst, ptr)...)
	}
	return out
}

// unsupportedKeywords walks every schema node reachable from the root and reports each keyword without a handler.
func (d *actionPinnedDoc) unsupportedKeywords() []string {
	seen := map[string]bool{}
	visitedRefs := map[string]bool{}
	var walk func(n any)
	walk = func(n any) {
		m, ok := n.(map[string]any)
		if !ok {
			return
		}
		for k := range m {
			if _, ok := actionKeywordHandlers[k]; !ok && !actionAnnotationKeywords[k] {
				seen[k] = true
			}
		}
		if props, ok := m["properties"].(map[string]any); ok {
			for _, v := range props {
				walk(v)
			}
		}
		for _, k := range []string{"items", "additionalProperties", "propertyNames"} {
			walk(m[k])
		}
		for _, k := range []string{"oneOf", "anyOf", "allOf"} {
			if list, ok := m[k].([]any); ok {
				for _, v := range list {
					walk(v)
				}
			}
		}
		if deps, ok := m["dependencies"].(map[string]any); ok {
			for _, v := range deps {
				walk(v)
			}
		}
		if ref, ok := m["$ref"].(string); ok && !visitedRefs[ref] {
			visitedRefs[ref] = true
			if def, ok := d.definition(ref); ok {
				walk(def)
			} else {
				seen["$ref:"+ref] = true
			}
		}
	}
	walk(d.Schema)
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// patterns returns every pattern of the schema (for the coverage test: each must compile or be the identifier lookahead).
func (d *actionPinnedDoc) patterns() []string {
	set := map[string]bool{}
	var walk func(n any)
	walk = func(n any) {
		switch v := n.(type) {
		case map[string]any:
			if p, ok := v["pattern"].(string); ok {
				set[p] = true
			}
			for _, c := range v {
				walk(c)
			}
		case []any:
			for _, c := range v {
				walk(c)
			}
		}
	}
	walk(d.Schema)
	walk(d.Definitions)
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func actionJSONType(inst any) string {
	switch v := inst.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number:
		return "number"
	case float64:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func actionIsInteger(inst any) bool {
	switch v := inst.(type) {
	case json.Number:
		_, err := v.Int64()
		return err == nil
	case float64:
		return v == float64(int64(v))
	}
	return false
}

func actionNumber(inst any) (float64, bool) {
	switch v := inst.(type) {
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case float64:
		return v, true
	}
	return 0, false
}

func actionChild(ptr, key string) string {
	key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	return ptr + "/" + key
}

func actionKeywordType(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	var allowed []string
	switch t := kw.(type) {
	case string:
		allowed = []string{t}
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok {
				allowed = append(allowed, s)
			}
		}
	}
	got := actionJSONType(inst)
	for _, a := range allowed {
		if a == got || (a == "integer" && actionIsInteger(inst)) || (a == "number" && got == "number") {
			return nil
		}
	}
	return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must be of type %s, got %s", strings.Join(allowed, " or "), got)}}
}

func actionKeywordEnum(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	list, _ := kw.([]any)
	for _, x := range list {
		if reflect.DeepEqual(x, inst) {
			return nil
		}
	}
	allowed := make([]string, 0, len(list))
	for _, x := range list {
		allowed = append(allowed, fmt.Sprintf("%v", x))
	}
	return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must be one of: %s", strings.Join(allowed, ", "))}}
}

func actionKeywordRequired(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	obj, ok := inst.(map[string]any)
	if !ok {
		return nil
	}
	list, _ := kw.([]any)
	var out []actionViolation
	for _, x := range list {
		name, _ := x.(string)
		if _, present := obj[name]; !present {
			out = append(out, actionViolation{Pointer: ptr, Message: fmt.Sprintf("missing required property %q", name)})
		}
	}
	return out
}

func actionKeywordProperties(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	obj, ok := inst.(map[string]any)
	if !ok {
		return nil
	}
	props, _ := kw.(map[string]any)
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []actionViolation
	for _, k := range keys {
		if sub, ok := props[k].(map[string]any); ok {
			out = append(out, d.Validate(sub, obj[k], actionChild(ptr, k))...)
		}
	}
	return out
}

func actionKeywordAdditionalProperties(d *actionPinnedDoc, kw any, schema map[string]any, inst any, ptr string) []actionViolation {
	obj, ok := inst.(map[string]any)
	if !ok {
		return nil
	}
	props, _ := schema["properties"].(map[string]any)
	keys := make([]string, 0, len(obj))
	for k := range obj {
		if _, declared := props[k]; !declared {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []actionViolation
	switch rule := kw.(type) {
	case bool:
		if !rule {
			for _, k := range keys {
				out = append(out, actionViolation{Pointer: actionChild(ptr, k), Message: "property is not allowed here"})
			}
		}
	case map[string]any:
		for _, k := range keys {
			out = append(out, d.Validate(rule, obj[k], actionChild(ptr, k))...)
		}
	}
	return out
}

func actionKeywordItems(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	list, ok := inst.([]any)
	sub, isSchema := kw.(map[string]any)
	if !ok || !isSchema {
		return nil
	}
	var out []actionViolation
	for i, item := range list {
		out = append(out, d.Validate(sub, item, actionChild(ptr, fmt.Sprint(i)))...)
	}
	return out
}

// actionBranches validates inst against each branch and returns the violations per branch.
func actionBranches(d *actionPinnedDoc, kw any, inst any, ptr string) [][]actionViolation {
	list, _ := kw.([]any)
	out := make([][]actionViolation, 0, len(list))
	for _, b := range list {
		sub, _ := b.(map[string]any)
		out = append(out, d.Validate(sub, inst, ptr))
	}
	return out
}

func actionClosest(branches [][]actionViolation) []actionViolation {
	best := -1
	for i, b := range branches {
		if best < 0 || len(b) < len(branches[best]) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return branches[best]
}

// actionNoMatch reports why none of the branches matched: what the closest branch finds wrong, which names the exact
// pointer, or the plain statement when that branch finds nothing to name.
func actionNoMatch(ptr, message string, branches [][]actionViolation) []actionViolation {
	if closest := actionClosest(branches); len(closest) > 0 {
		return closest
	}
	return []actionViolation{{Pointer: ptr, Message: message}}
}

func actionKeywordOneOf(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	branches := actionBranches(d, kw, inst, ptr)
	matches := 0
	for _, b := range branches {
		if len(b) == 0 {
			matches++
		}
	}
	switch {
	case matches == 1:
		return nil
	case matches > 1:
		return []actionViolation{{Pointer: ptr, Message: "matches more than one allowed variant; it must match exactly one"}}
	}
	return actionNoMatch(ptr, "does not match any allowed variant", branches)
}

func actionKeywordAnyOf(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	branches := actionBranches(d, kw, inst, ptr)
	for _, b := range branches {
		if len(b) == 0 {
			return nil
		}
	}
	return actionNoMatch(ptr, "does not match any allowed form", branches)
}

func actionKeywordAllOf(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	var out []actionViolation
	for _, b := range actionBranches(d, kw, inst, ptr) {
		out = append(out, b...)
	}
	return out
}

func actionKeywordRef(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	ref, _ := kw.(string)
	def, ok := d.definition(ref)
	if !ok {
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("the pinned schema references the unknown definition %q", ref)}}
	}
	return d.Validate(def, inst, ptr)
}

func actionKeywordFormat(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	s, ok := inst.(string)
	if !ok {
		return nil
	}
	switch kw {
	case "uri":
		u, err := url.Parse(s)
		if err != nil || u.Scheme == "" {
			return []actionViolation{{Pointer: ptr, Message: "must be an absolute URI such as https://example.com/path"}}
		}
	case "date-time":
		if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
			return []actionViolation{{Pointer: ptr, Message: "must be an RFC 3339 date-time"}}
		}
	default:
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("the pinned schema uses the unsupported format %v", kw)}}
	}
	return nil
}

func actionKeywordPattern(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	s, ok := inst.(string)
	pattern, _ := kw.(string)
	if !ok {
		return nil
	}
	if pattern == actionIdentifierSpecPattern {
		if !validate.ValidActionIdentifier(s) {
			return []actionViolation{{Pointer: ptr, Message: "must match the Port action identifier grammar (letters, digits and @_.+:=-, never . or .. alone)"}}
		}
		return nil
	}
	re, ok := actionPatternCache.Load(pattern)
	if !ok {
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("the pinned schema pattern %q is not supported: %v", pattern, err)}}
		}
		re, _ = actionPatternCache.LoadOrStore(pattern, compiled)
	}
	if !re.(*regexp.Regexp).MatchString(s) {
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must match the pattern %s", pattern)}}
	}
	return nil
}

func actionKeywordMinLength(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	s, ok := inst.(string)
	n, nok := actionNumber(kw)
	if ok && nok && utf8.RuneCountInString(s) < int(n) {
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must be at least %d characters", int(n))}}
	}
	return nil
}

func actionKeywordMaxLength(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	s, ok := inst.(string)
	n, nok := actionNumber(kw)
	if ok && nok && utf8.RuneCountInString(s) > int(n) {
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must be at most %d characters", int(n))}}
	}
	return nil
}

func actionKeywordPropertyNames(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	obj, ok := inst.(map[string]any)
	sub, sok := kw.(map[string]any)
	if !ok || !sok {
		return nil
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []actionViolation
	for _, k := range keys {
		for _, v := range d.Validate(sub, k, actionChild(ptr, k)) {
			out = append(out, actionViolation{Pointer: v.Pointer, Message: "the key " + v.Message})
		}
	}
	return out
}

func actionKeywordMinItems(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	list, ok := inst.([]any)
	n, nok := actionNumber(kw)
	if ok && nok && len(list) < int(n) {
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must have at least %d items", int(n))}}
	}
	return nil
}

func actionKeywordMinimum(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	v, vok := actionNumber(inst)
	n, nok := actionNumber(kw)
	if vok && nok && v < n {
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must be at least %v", n)}}
	}
	return nil
}

func actionKeywordMaximum(_ *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	v, vok := actionNumber(inst)
	n, nok := actionNumber(kw)
	if vok && nok && v > n {
		return []actionViolation{{Pointer: ptr, Message: fmt.Sprintf("must be at most %v", n)}}
	}
	return nil
}

func actionKeywordDependencies(d *actionPinnedDoc, kw any, _ map[string]any, inst any, ptr string) []actionViolation {
	obj, ok := inst.(map[string]any)
	deps, dok := kw.(map[string]any)
	if !ok || !dok {
		return nil
	}
	keys := make([]string, 0, len(deps))
	for k := range deps {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []actionViolation
	for _, k := range keys {
		if _, present := obj[k]; !present {
			continue
		}
		switch dep := deps[k].(type) {
		case []any:
			for _, x := range dep {
				name, _ := x.(string)
				if _, has := obj[name]; !has {
					out = append(out, actionViolation{Pointer: ptr, Message: fmt.Sprintf("property %q requires property %q", k, name)})
				}
			}
		case map[string]any:
			out = append(out, d.Validate(dep, inst, ptr)...)
		}
	}
	return out
}

// actionDecodeJSON decodes a JSON document keeping numbers exact.
func actionDecodeJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("unexpected data after the JSON document")
	}
	return v, nil
}

// actionJSONValidator checks a JSON attribute against the pinned request schema at Pointer. It states its
// rule in the attribute description; an unknown or null value is skipped, and a value that is not JSON is left to the
// jsontypes type, which reports it first.
type actionJSONValidator struct {
	Pointer string
}

var _ validator.String = actionJSONValidator{}

func (v actionJSONValidator) Description(_ context.Context) string {
	return "must be JSON that the Port action API accepts for this field (checked at plan against the pinned Port API schema)"
}

func (v actionJSONValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v actionJSONValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	inst, err := actionDecodeJSON(req.ConfigValue.ValueString())
	if err != nil {
		return
	}
	doc := actionPinnedOnce()
	schema, err := doc.schemaAt(v.Pointer)
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid action schema reference", err.Error())
		return
	}
	for _, violation := range doc.Validate(schema, inst, "") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid action JSON value", violation.String())
	}
}
