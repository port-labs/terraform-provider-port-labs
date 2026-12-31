// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// A workflowField describes one Terraform attribute or block of port_workflow once. The same table drives the
// resource schema, the data source schema (by conversion), the HCL to API expansion, the API to HCL flatten and the
// plan-time validators, so the three trees cannot diverge.
type workflowKind int

const (
	workflowString workflowKind = iota
	workflowInt64
	workflowFloat64
	workflowBool
	workflowJSON       // JSON text (jsontypes.Normalized)
	workflowStringList // list(string)
	workflowFloatList  // list(number)
	workflowStringMap  // map(string)
	workflowMapList    // list(map(string))
	workflowObject     // single nested block or attribute
	workflowObjectList // list nested block or attribute
	workflowObjectMap  // map nested attribute
)

// JSON kinds a workflowJSON attribute may be restricted to.
const (
	workflowJSONAny         = ""
	workflowJSONObject      = "object"
	workflowJSONObjectArray = "object_or_array"
	workflowJSONBoolObject  = "boolean_or_object"
	workflowJSONSchema      = "schema"
)

type workflowField struct {
	name string
	api  string // API key; "" = workflowLowerCamel(name); "-" = not sent to the API
	kind workflowKind
	desc string

	block      bool // render as a block (workflowObject, workflowObjectList) instead of a nested attribute
	force      bool // an object that is always present when the API returns it (node type blocks)
	req        bool // schema Required (only for top-level attributes, list block children and nested attribute children)
	presentReq bool // Optional in the schema, required while the enclosing block is set
	jq         bool // the API value is {"jqQuery": <value>}
	twin       bool // a sibling jq attribute shares the API key
	def        any  // value Port fills in by default; flatten maps it to null when the prior value is null
	keyed      []string
	canon      bool // a top-level list that has no configuration to follow (import, data source, list) is sorted by its key

	oneOf     []string
	minLen    int
	maxLen    int
	pattern   *regexp.Regexp
	patternTx string
	hasRange  bool
	lo, hi    int64
	minInt    bool
	maxItems  int
	jsonKind  string
	mapKeyNot []string

	kids []workflowField
	// objVals are extra object validators (cross-attribute rules of the block).
	objVals []workflowRule

	// conversion hooks on API level maps (API keys). objTo runs after the generic expansion of the children and
	// objFrom before the generic flatten; customTo and customFrom replace the generic conversion of the whole value.
	objTo      func(api map[string]any) error
	objFrom    func(api map[string]any) error
	customTo   func(tf map[string]any) (any, error)
	customFrom func(api any) (map[string]any, error)
	// norm runs after the generic normalisation of an object: v is the new value, p the prior one (nil when null).
	norm func(v, p map[string]any)
}

func workflowLowerCamel(name string) string {
	parts := strings.Split(name, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

func (f workflowField) apiKey() string {
	if f.api != "" {
		return f.api
	}
	return workflowLowerCamel(f.name)
}

// ---- constructors and chainable modifiers

func workflowStr(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowString, desc: desc}
}
func workflowInt(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowInt64, desc: desc}
}
func workflowNum(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowFloat64, desc: desc}
}
func workflowFlag(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowBool, desc: desc}
}
func workflowStrs(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowStringList, desc: desc}
}
func workflowNums(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowFloatList, desc: desc}
}
func workflowStrMap(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowStringMap, desc: desc}
}
func workflowMapsList(name, desc string) workflowField {
	return workflowField{name: name, kind: workflowMapList, desc: desc}
}
func workflowJSONField(name, desc, kind string) workflowField {
	return workflowField{name: name, kind: workflowJSON, desc: desc, jsonKind: kind}
}
func workflowObj(name, desc string, kids ...workflowField) workflowField {
	return workflowField{name: name, kind: workflowObject, desc: desc, kids: kids}
}
func workflowObjs(name, desc string, kids ...workflowField) workflowField {
	return workflowField{name: name, kind: workflowObjectList, desc: desc, kids: kids}
}
func workflowObjMap(name, desc string, kids ...workflowField) workflowField {
	return workflowField{name: name, kind: workflowObjectMap, desc: desc, kids: kids}
}

func (f workflowField) isBlock() workflowField            { f.block = true; return f }
func (f workflowField) forced() workflowField             { f.force = true; return f }
func (f workflowField) required() workflowField           { f.req = true; return f }
func (f workflowField) whenSet() workflowField            { f.presentReq = true; return f }
func (f workflowField) apiName(k string) workflowField    { f.api = k; return f }
func (f workflowField) dflt(v any) workflowField          { f.def = v; return f }
func (f workflowField) keyedBy(k ...string) workflowField { f.keyed = k; return f }
func (f workflowField) canonical() workflowField          { f.canon = true; return f }
func (f workflowField) enum(v ...string) workflowField    { f.oneOf = v; return f }
func (f workflowField) length(lo, hi int) workflowField   { f.minLen, f.maxLen = lo, hi; return f }
func (f workflowField) nonEmpty() workflowField           { f.minLen = 1; return f }
func (f workflowField) size(max int) workflowField        { f.maxItems = max; return f }
func (f workflowField) rangeInt(lo, hi int64) workflowField {
	f.hasRange, f.lo, f.hi = true, lo, hi
	return f
}
func (f workflowField) atLeast(lo int64) workflowField { f.minInt, f.lo = true, lo; return f }
func (f workflowField) matches(re *regexp.Regexp, text string) workflowField {
	f.pattern, f.patternTx = re, text
	return f
}
func (f workflowField) rules(r ...workflowRule) workflowField {
	f.objVals = append(f.objVals, r...)
	return f
}
func (f workflowField) notKeys(k ...string) workflowField { f.mapKeyNot = k; return f }

// jqTwin returns f plus its "<name>_jq_query" sibling, which shares f's API key.
func workflowJQTwin(f workflowField, desc string) []workflowField {
	f.twin = true
	twin := workflowStr(f.name+"_jq_query", desc)
	twin.api = f.apiKey()
	twin.jq = true
	return []workflowField{f, twin}
}

// jqOnly is a jq attribute with no plain sibling.
func workflowJQOnly(name, api, desc string) workflowField {
	f := workflowStr(name, desc)
	f.api = api
	f.jq = true
	return f
}

func workflowFlat(groups ...[]workflowField) []workflowField {
	var out []workflowField
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

func workflowOne(f workflowField) []workflowField { return []workflowField{f} }

func workflowFind(kids []workflowField, name string) *workflowField {
	for i := range kids {
		if kids[i].name == name {
			return &kids[i]
		}
	}
	return nil
}

func workflowUpperSnake(name string) string {
	return strings.Map(func(r rune) rune { return unicode.ToUpper(r) }, name)
}

func workflowCodeList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "`" + v + "`"
	}
	return strings.Join(quoted, ", ")
}

// workflowDescriptionStart drops a leading article so a description starts with a noun or a verb.
func workflowDescriptionStart(text string) string {
	for _, article := range []string{"The ", "A ", "An "} {
		if rest, ok := strings.CutPrefix(text, article); ok && rest != "" {
			return strings.ToUpper(rest[:1]) + rest[1:]
		}
	}
	return text
}

// describe appends the validator sentences to a field description (DOC-10: every validator is stated).
func (f workflowField) describe() string {
	text := workflowDescriptionStart(strings.TrimSpace(f.desc))
	add := func(s string) {
		if text != "" && !strings.HasSuffix(text, ".") && !strings.HasSuffix(text, "!") {
			text += "."
		}
		text += " " + s
	}
	if len(f.oneOf) > 0 {
		add("One of " + workflowCodeList(f.oneOf) + ".")
	}
	switch {
	case f.minLen == 1 && f.maxLen == 0:
		add("Must not be empty.")
	case f.minLen > 0 && f.maxLen > 0:
		add(fmt.Sprintf("Between %d and %d characters.", f.minLen, f.maxLen))
	case f.maxLen > 0:
		add(fmt.Sprintf("At most %d characters.", f.maxLen))
	case f.minLen > 1:
		add(fmt.Sprintf("At least %d characters.", f.minLen))
	}
	if f.pattern != nil {
		add(f.patternTx)
	}
	if f.hasRange {
		add(fmt.Sprintf("Between %d and %d.", f.lo, f.hi))
	} else if f.minInt {
		add(fmt.Sprintf("At least %d.", f.lo))
	}
	if f.maxItems > 0 {
		add(fmt.Sprintf("At most %d items.", f.maxItems))
	}
	switch f.jsonKind {
	case workflowJSONObject:
		add("Must be a JSON encoded object.")
	case workflowJSONObjectArray:
		add("Must be a JSON encoded object or array.")
	case workflowJSONBoolObject:
		add("Must be a JSON encoded boolean or object.")
	case workflowJSONSchema:
		add("Must be a JSON encoded object whose `type` is `object`.")
	default:
		if f.kind == workflowJSON {
			add("Must be valid JSON.")
		}
	}
	if len(f.mapKeyNot) > 0 {
		add("The keys " + workflowCodeList(f.mapKeyNot) + " are reserved and rejected.")
	}
	if f.kind == workflowObject && f.block {
		var req []string
		for _, k := range f.kids {
			if k.presentReq {
				req = append(req, k.name)
			}
		}
		if len(req) > 0 {
			add("When this block is set, " + workflowCodeList(req) + " must be set.")
		}
	}
	for _, r := range f.objVals {
		if r.doc != "" {
			add(r.doc)
		}
	}
	return text
}
