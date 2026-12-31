// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	blueprintExtensionSectionProperties = "properties"
	blueprintExtensionSectionRelations  = "relations"
	blueprintExtensionSectionMirror     = "mirror_properties"
	blueprintExtensionSectionCalculated = "calculation_properties"
)

var blueprintExtensionSections = []string{
	blueprintExtensionSectionProperties,
	blueprintExtensionSectionRelations,
	blueprintExtensionSectionMirror,
	blueprintExtensionSectionCalculated,
}

// blueprintExtensionDocs is the owned slice of a blueprint: the entries per section, the required property names and
// the global search override. It is the one shape plan, state and the remote blueprint are converted to.
type blueprintExtensionDocs struct {
	sections              map[string]map[string]any
	required              []string
	includeInGlobalSearch *bool
}

func newBlueprintExtensionDocs() blueprintExtensionDocs {
	d := blueprintExtensionDocs{sections: map[string]map[string]any{}}
	for _, s := range blueprintExtensionSections {
		d.sections[s] = map[string]any{}
	}
	return d
}

func (d blueprintExtensionDocs) section(name string) map[string]any {
	if d.sections == nil || d.sections[name] == nil {
		return map[string]any{}
	}
	return d.sections[name]
}

// blueprintExtensionOwned is the set of keys this resource manages, kept in private state.
type blueprintExtensionOwned struct {
	Sections              map[string][]string `json:"sections"`
	Required              []string            `json:"required_properties"`
	IncludeInGlobalSearch bool                `json:"include_in_global_search"`
}

func (o blueprintExtensionOwned) has(section, key string) bool {
	for _, k := range o.Sections[section] {
		if k == key {
			return true
		}
	}
	return false
}

func blueprintExtensionOwnedFromDocs(d blueprintExtensionDocs) blueprintExtensionOwned {
	o := blueprintExtensionOwned{Sections: map[string][]string{}, Required: sortedCopy(d.required)}
	for _, s := range blueprintExtensionSections {
		keys := make([]string, 0, len(d.section(s)))
		for k := range d.section(s) {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		o.Sections[s] = keys
	}
	o.IncludeInGlobalSearch = d.includeInGlobalSearch != nil
	return o
}

// blueprintExtensionDocsIntersection keeps the keys configured and already in state. After an import the state holds
// what Port returned, so these are the keys the configuration claims; a configured key that is not in state yet stays
// subject to the conflict check on its first write.
func blueprintExtensionDocsIntersection(plan, state blueprintExtensionDocs) blueprintExtensionDocs {
	out := newBlueprintExtensionDocs()
	for _, s := range blueprintExtensionSections {
		for key, entry := range plan.section(s) {
			if _, ok := state.section(s)[key]; ok {
				out.sections[s][key] = entry
			}
		}
	}
	for _, name := range plan.required {
		if containsString(state.required, name) {
			out.required = append(out.required, name)
		}
	}
	if plan.includeInGlobalSearch != nil && state.includeInGlobalSearch != nil {
		out.includeInGlobalSearch = plan.includeInGlobalSearch
	}
	return out
}

// blueprintExtensionKeyList names every key in docs, sorted, for diagnostics.
func blueprintExtensionKeyList(d blueprintExtensionDocs) []string {
	var out []string
	for _, s := range blueprintExtensionSections {
		for _, key := range sortedMapKeys(d.section(s)) {
			out = append(out, blueprintExtensionKeyRef{section: s, key: key}.String())
		}
	}
	for _, name := range sortedCopy(d.required) {
		out = append(out, fmt.Sprintf("required property %q", name))
	}
	if d.includeInGlobalSearch != nil {
		out = append(out, "include_in_global_search")
	}
	return out
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

// uniqueSortedCopy drops repeated names: Port merges `schema.required` by index, which can leave one name twice.
func uniqueSortedCopy(in []string) []string {
	out := []string{}
	for _, name := range sortedCopy(in) {
		if len(out) == 0 || out[len(out)-1] != name {
			out = append(out, name)
		}
	}
	return out
}

func sameStringSet(a, b []string) bool {
	return reflect.DeepEqual(sortedCopy(a), sortedCopy(b))
}

// parseBlueprintExtensionDocument decodes one section document; numbers keep their literal form.
func parseBlueprintExtensionDocument(raw string) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	doc, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("value must be a JSON object")
	}
	return doc, nil
}

func blueprintExtensionNormalized(m *blueprintExtensionModel, section string) jsontypes.Normalized {
	switch section {
	case blueprintExtensionSectionProperties:
		return m.Properties
	case blueprintExtensionSectionRelations:
		return m.Relations
	case blueprintExtensionSectionMirror:
		return m.MirrorProperties
	case blueprintExtensionSectionCalculated:
		return m.CalculationProperties
	default:
		return jsontypes.NewNormalizedNull()
	}
}

// blueprintExtensionDocsFromValues converts the configured attribute values to docs. Null and unknown attributes are
// empty.
func blueprintExtensionDocsFromValues(values map[string]jsontypes.Normalized, required types.Set, include types.Bool) (blueprintExtensionDocs, diag.Diagnostics) {
	var diags diag.Diagnostics
	d := newBlueprintExtensionDocs()
	for _, s := range blueprintExtensionSections {
		v := values[s]
		if v.IsNull() || v.IsUnknown() {
			continue
		}
		doc, err := parseBlueprintExtensionDocument(v.ValueString())
		if err != nil {
			diags.AddError("Invalid "+s+" document", err.Error())
			continue
		}
		d.sections[s] = doc
	}
	if !required.IsNull() && !required.IsUnknown() {
		var names []string
		for _, e := range required.Elements() {
			if str, ok := e.(types.String); ok && !str.IsNull() && !str.IsUnknown() {
				names = append(names, str.ValueString())
			}
		}
		d.required = sortedCopy(names)
	}
	if !include.IsNull() && !include.IsUnknown() {
		b := include.ValueBool()
		d.includeInGlobalSearch = &b
	}
	return d, diags
}

func (m *blueprintExtensionModel) docs() (blueprintExtensionDocs, diag.Diagnostics) {
	values := map[string]jsontypes.Normalized{}
	for _, s := range blueprintExtensionSections {
		values[s] = blueprintExtensionNormalized(m, s)
	}
	return blueprintExtensionDocsFromValues(values, m.RequiredProperties, m.IncludeInGlobalSearch)
}

func blueprintExtensionRemoteDocs(bp *portclient.BlueprintExtensionBlueprint) blueprintExtensionDocs {
	d := newBlueprintExtensionDocs()
	if bp == nil {
		return d
	}
	d.sections[blueprintExtensionSectionProperties] = nonNilMap(bp.Properties)
	d.sections[blueprintExtensionSectionRelations] = nonNilMap(bp.Relations)
	d.sections[blueprintExtensionSectionMirror] = nonNilMap(bp.MirrorProperties)
	d.sections[blueprintExtensionSectionCalculated] = nonNilMap(bp.CalculationProperties)
	d.required = uniqueSortedCopy(bp.Required)
	d.includeInGlobalSearch = bp.IncludeInGlobalSearch
	return d
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// pruneBlueprintExtensionValue drops the null, `{}` and `[]` values Port adds on its own.
func pruneBlueprintExtensionValue(v any) (any, bool) {
	switch t := v.(type) {
	case nil:
		return nil, false
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			if p, keep := pruneBlueprintExtensionValue(e); keep {
				out[k] = p
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	case []any:
		if len(t) == 0 {
			return nil, false
		}
		out := make([]any, len(t))
		for i, e := range t {
			p, keep := pruneBlueprintExtensionValue(e)
			if !keep {
				p = e
			}
			out[i] = p
		}
		return out, true
	default:
		return v, true
	}
}

func pruneBlueprintExtensionEntry(entry any) map[string]any {
	p, keep := pruneBlueprintExtensionValue(entry)
	if !keep {
		return map[string]any{}
	}
	m, ok := p.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return m
}

func blueprintExtensionValuesEqual(a, b any) bool {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, e := range av {
			o, present := bv[k]
			if !present || !blueprintExtensionValuesEqual(e, o) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !blueprintExtensionValuesEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case json.Number:
		bn, ok := b.(json.Number)
		if !ok {
			return false
		}
		if av == bn {
			return true
		}
		af, aerr := strconv.ParseFloat(string(av), 64)
		bf, berr := strconv.ParseFloat(string(bn), 64)
		return aerr == nil && berr == nil && af == bf
	default:
		return reflect.DeepEqual(a, b)
	}
}

// blueprintExtensionSubset reports whether every value of the configured entry is in the remote entry. Fields Port
// adds on its own (defaults) are not a difference; a configured empty string or `false` may be absent remotely
// (Port omits `union: false`).
func blueprintExtensionSubset(config, remote any) bool {
	cm, ok := config.(map[string]any)
	if !ok {
		return blueprintExtensionValuesEqual(config, remote)
	}
	rm, ok := remote.(map[string]any)
	if !ok {
		return false
	}
	for k, cv := range cm {
		if cv == nil || cv == "" {
			continue
		}
		pruned, keep := pruneBlueprintExtensionValue(cv)
		if !keep {
			continue
		}
		rv, present := rm[k]
		if !present && pruned == false {
			continue
		}
		if !present || !blueprintExtensionSubset(pruned, rv) {
			return false
		}
	}
	return true
}

// flattenBlueprintExtension is the one conversion of a remote blueprint to the managed slice. It serves Create, Read,
// Update, Import and the data source. A nil owned set returns every key Port does not manage (import and data
// source); otherwise only owned keys. An entry whose configured fields are all in the remote entry keeps the
// configured text, so defaults Port adds never show as a difference.
func flattenBlueprintExtension(remote, structure blueprintExtensionDocs, owned *blueprintExtensionOwned, prior blueprintExtensionDocs) blueprintExtensionDocs {
	out := newBlueprintExtensionDocs()
	for _, s := range blueprintExtensionSections {
		for key, entry := range remote.section(s) {
			if _, protected := structure.section(s)[key]; protected {
				continue
			}
			if owned != nil && !owned.has(s, key) {
				continue
			}
			remoteEntry := pruneBlueprintExtensionEntry(entry)
			if configured, ok := prior.section(s)[key]; ok {
				if blueprintExtensionSubset(pruneBlueprintExtensionEntry(configured), remoteEntry) {
					out.sections[s][key] = configured
					continue
				}
			}
			out.sections[s][key] = remoteEntry
		}
	}
	protectedRequired := map[string]bool{}
	for _, name := range structure.required {
		protectedRequired[name] = true
	}
	for _, name := range remote.required {
		if protectedRequired[name] {
			continue
		}
		if owned != nil && !containsString(owned.Required, name) {
			continue
		}
		out.required = append(out.required, name)
	}
	out.required = sortedCopy(out.required)
	if owned == nil || owned.IncludeInGlobalSearch {
		out.includeInGlobalSearch = remote.includeInGlobalSearch
	}
	return out
}

func containsString(list []string, v string) bool {
	for _, e := range list {
		if e == v {
			return true
		}
	}
	return false
}

func blueprintExtensionSectionValue(doc map[string]any, prior jsontypes.Normalized) (jsontypes.Normalized, error) {
	if len(doc) > 0 {
		raw, err := json.Marshal(doc)
		if err != nil {
			return jsontypes.NewNormalizedNull(), err
		}
		return jsontypes.NewNormalizedValue(string(raw)), nil
	}
	if !prior.IsNull() && !prior.IsUnknown() {
		if priorDoc, err := parseBlueprintExtensionDocument(prior.ValueString()); err == nil && len(priorDoc) == 0 {
			return prior, nil
		}
	}
	return jsontypes.NewNormalizedNull(), nil
}

func blueprintExtensionRequiredValue(ctx context.Context, names []string) (types.Set, diag.Diagnostics) {
	if len(names) == 0 {
		return types.SetNull(types.StringType), nil
	}
	return types.SetValueFrom(ctx, types.StringType, names)
}

func blueprintExtensionBoolValue(b *bool) types.Bool {
	if b == nil {
		return types.BoolNull()
	}
	return types.BoolValue(*b)
}

// blueprintExtensionAttributes are the attribute values both the resource and the data source set from the docs.
type blueprintExtensionAttributes struct {
	sections map[string]jsontypes.Normalized
	required types.Set
	include  types.Bool
}

func blueprintExtensionAttributesFromDocs(ctx context.Context, flat blueprintExtensionDocs, prior map[string]jsontypes.Normalized) (blueprintExtensionAttributes, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := blueprintExtensionAttributes{sections: map[string]jsontypes.Normalized{}}
	for _, s := range blueprintExtensionSections {
		v, err := blueprintExtensionSectionValue(flat.section(s), prior[s])
		if err != nil {
			diags.AddError("Encoding "+s, err.Error())
		}
		out.sections[s] = v
	}
	required, d := blueprintExtensionRequiredValue(ctx, flat.required)
	diags.Append(d...)
	out.required = required
	out.include = blueprintExtensionBoolValue(flat.includeInGlobalSearch)
	return out, diags
}

func (m *blueprintExtensionModel) apply(a blueprintExtensionAttributes) {
	m.Properties = a.sections[blueprintExtensionSectionProperties]
	m.Relations = a.sections[blueprintExtensionSectionRelations]
	m.MirrorProperties = a.sections[blueprintExtensionSectionMirror]
	m.CalculationProperties = a.sections[blueprintExtensionSectionCalculated]
	m.RequiredProperties = a.required
	m.IncludeInGlobalSearch = a.include
}

func (m *blueprintExtensionDataSourceModel) apply(a blueprintExtensionAttributes) {
	m.Properties = a.sections[blueprintExtensionSectionProperties]
	m.Relations = a.sections[blueprintExtensionSectionRelations]
	m.MirrorProperties = a.sections[blueprintExtensionSectionMirror]
	m.CalculationProperties = a.sections[blueprintExtensionSectionCalculated]
	m.RequiredProperties = a.required
	m.IncludeInGlobalSearch = a.include
}

// flattenBlueprintExtensionIntoModel writes the managed slice of the remote blueprint into the resource model, keeping
// configured text where it is equal. Create, Read, Update and Import all end here.
func flattenBlueprintExtensionIntoModel(ctx context.Context, remote, structure *portclient.BlueprintExtensionBlueprint, owned *blueprintExtensionOwned, model *blueprintExtensionModel) diag.Diagnostics {
	prior, diags := model.docs()
	if diags.HasError() {
		return diags
	}
	flat := flattenBlueprintExtension(blueprintExtensionRemoteDocs(remote), blueprintExtensionRemoteDocs(structure), owned, prior)
	priorValues := map[string]jsontypes.Normalized{}
	for _, s := range blueprintExtensionSections {
		priorValues[s] = blueprintExtensionNormalized(model, s)
	}
	attrs, d := blueprintExtensionAttributesFromDocs(ctx, flat, priorValues)
	diags.Append(d...)
	if diags.HasError() {
		return diags
	}
	model.apply(attrs)
	return diags
}

func copyBlueprintExtensionValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = copyBlueprintExtensionValue(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = copyBlueprintExtensionValue(e)
		}
		return out
	default:
		return v
	}
}

func blueprintExtensionPatchSection(body map[string]any, section string) map[string]any {
	target := body
	key := ""
	switch section {
	case blueprintExtensionSectionProperties:
		schemaBody, ok := body["schema"].(map[string]any)
		if !ok {
			schemaBody = map[string]any{}
			body["schema"] = schemaBody
		}
		target, key = schemaBody, "properties"
	case blueprintExtensionSectionRelations:
		key = "relations"
	case blueprintExtensionSectionMirror:
		key = "mirrorProperties"
	case blueprintExtensionSectionCalculated:
		key = "calculationProperties"
	default:
		return nil
	}
	existing, ok := target[key].(map[string]any)
	if !ok {
		existing = map[string]any{}
		target[key] = existing
	}
	return existing
}

// buildBlueprintExtensionPatch builds the one sparse PATCH body: the configured entries that changed against the prior
// state, `null` for keys no longer configured, and the complete required array only when this resource's names
// changed. Port merges nested fields and rejects a nested `null` ("must be string"), so a field dropped from an entry
// is never sent; the plan refuses that change first. Port also rejects `schema` without `schema.properties`, so the
// required array travels with `properties` (empty when no property changed). An empty body means nothing to send.
func buildBlueprintExtensionPatch(plan, state blueprintExtensionDocs, priorOwned blueprintExtensionOwned, remote blueprintExtensionDocs) map[string]any {
	body := map[string]any{}
	for _, s := range blueprintExtensionSections {
		for key, entry := range plan.section(s) {
			planned, _ := copyBlueprintExtensionValue(entry).(map[string]any)
			if planned == nil {
				planned = map[string]any{}
			}
			if priorEntry, inState := state.section(s)[key]; inState {
				if blueprintExtensionValuesEqual(pruneBlueprintExtensionEntry(entry), pruneBlueprintExtensionEntry(priorEntry)) {
					continue
				}
			}
			blueprintExtensionPatchSection(body, s)[key] = planned
		}
		for _, key := range priorOwned.Sections[s] {
			if _, still := plan.section(s)[key]; !still {
				blueprintExtensionPatchSection(body, s)[key] = nil
			}
		}
	}

	requiredChanged := !sameStringSet(plan.required, priorOwned.Required) ||
		(len(plan.required) > 0 && !sameStringSet(plan.required, state.required))
	if requiredChanged {
		array := []string{}
		for _, name := range remote.required {
			if !containsString(priorOwned.Required, name) {
				array = append(array, name)
			}
		}
		for _, name := range plan.required {
			if !containsString(array, name) {
				array = append(array, name)
			}
		}
		schemaBody, ok := body["schema"].(map[string]any)
		if !ok {
			schemaBody = map[string]any{}
			body["schema"] = schemaBody
		}
		schemaBody["required"] = array
		if _, ok := schemaBody["properties"]; !ok {
			schemaBody["properties"] = map[string]any{}
		}
	}

	switch {
	case plan.includeInGlobalSearch != nil:
		if !priorOwned.IncludeInGlobalSearch || state.includeInGlobalSearch == nil || *state.includeInGlobalSearch != *plan.includeInGlobalSearch {
			body["includeInGlobalSearch"] = *plan.includeInGlobalSearch
		}
	case priorOwned.IncludeInGlobalSearch:
		body["includeInGlobalSearch"] = nil
	}
	return body
}

type blueprintExtensionKeyRef struct {
	section string
	key     string
}

func (r blueprintExtensionKeyRef) String() string {
	return fmt.Sprintf("%s key %q", r.section, r.key)
}

// blueprintExtensionProtectedKeys returns the configured keys that Port manages on a system blueprint.
func blueprintExtensionProtectedKeys(plan, structure blueprintExtensionDocs) []blueprintExtensionKeyRef {
	var out []blueprintExtensionKeyRef
	for _, s := range blueprintExtensionSections {
		for _, key := range sortedMapKeys(plan.section(s)) {
			if _, protected := structure.section(s)[key]; protected {
				out = append(out, blueprintExtensionKeyRef{section: s, key: key})
			}
		}
	}
	return out
}

// blueprintExtensionConflicts returns the configured keys that exist on the blueprint, are not managed by this
// resource yet and were not loaded into state by an import.
func blueprintExtensionConflicts(plan, state blueprintExtensionDocs, priorOwned blueprintExtensionOwned, remote blueprintExtensionDocs) []blueprintExtensionKeyRef {
	var out []blueprintExtensionKeyRef
	for _, s := range blueprintExtensionSections {
		for _, key := range sortedMapKeys(plan.section(s)) {
			if priorOwned.has(s, key) {
				continue
			}
			if _, inState := state.section(s)[key]; inState {
				continue
			}
			if _, exists := remote.section(s)[key]; exists {
				out = append(out, blueprintExtensionKeyRef{section: s, key: key})
			}
		}
	}
	return out
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// blueprintExtensionPlanProblem is one plan-time finding on an attribute.
type blueprintExtensionPlanProblem struct {
	attribute string
	summary   string
	detail    string
}

// blueprintExtensionPlanChecks holds the cross-attribute rules that need the whole plan and the prior state. The
// nested-field refusal covers only entries this resource owns: before ownership is recorded (the first plan after an
// import) the state holds Port's full entries, not what the configuration set, so nothing is refused.
func blueprintExtensionPlanChecks(plan blueprintExtensionDocs, requiredKnown bool, propertiesKnown bool, state *blueprintExtensionDocs, owned *blueprintExtensionOwned) []blueprintExtensionPlanProblem {
	var problems []blueprintExtensionPlanProblem

	if requiredKnown && propertiesKnown {
		for _, name := range plan.required {
			if _, ok := plan.section(blueprintExtensionSectionProperties)[name]; !ok {
				problems = append(problems, blueprintExtensionPlanProblem{
					attribute: "required_properties",
					summary:   "Required property is not managed by this resource",
					detail:    fmt.Sprintf("%q is not a key of `properties`. List only properties this resource adds.", name),
				})
			}
		}
	}

	seen := map[string]string{}
	for _, s := range blueprintExtensionSections {
		for _, key := range sortedMapKeys(plan.section(s)) {
			if other, dup := seen[key]; dup {
				problems = append(problems, blueprintExtensionPlanProblem{
					attribute: s,
					summary:   "Key used in two sections",
					detail:    fmt.Sprintf("%q is already a key of `%s`. A blueprint keeps one identifier namespace across properties, relations, mirror properties, and calculation properties.", key, other),
				})
				continue
			}
			seen[key] = s
		}
	}

	if state != nil {
		for key, entry := range plan.section(blueprintExtensionSectionProperties) {
			priorEntry, ok := state.section(blueprintExtensionSectionProperties)[key].(map[string]any)
			entryMap, entryOK := entry.(map[string]any)
			if !ok || !entryOK {
				continue
			}
			if priorType, newType := priorEntry["type"], entryMap["type"]; priorType != nil && newType != nil && !blueprintExtensionValuesEqual(priorType, newType) {
				problems = append(problems, blueprintExtensionPlanProblem{
					attribute: blueprintExtensionSectionProperties,
					summary:   "Property type cannot change in place",
					detail:    fmt.Sprintf("Changing the type of property %q deletes its values on every entity. Remove the property in one apply and add it again in the next.", key),
				})
			}
		}
		for _, s := range blueprintExtensionSections {
			for _, key := range sortedMapKeys(plan.section(s)) {
				priorEntry, ok := state.section(s)[key].(map[string]any)
				entryMap, entryOK := plan.section(s)[key].(map[string]any)
				if !ok || !entryOK || owned == nil || !owned.has(s, key) {
					continue
				}
				if dropped := blueprintExtensionDroppedFields(pruneBlueprintExtensionEntry(entryMap), pruneBlueprintExtensionEntry(priorEntry), ""); len(dropped) > 0 {
					problems = append(problems, blueprintExtensionPlanProblem{
						attribute: s,
						summary:   "Nested field cannot be removed in place",
						detail: fmt.Sprintf("Port merges nested fields and rejects a null for them, so %s of %q would stay in Port. Set a new value instead, or remove the key in one apply and add it again in the next.",
							strings.Join(dropped, ", "), key),
					})
				}
			}
		}
		for key, entry := range plan.section(blueprintExtensionSectionRelations) {
			priorEntry, ok := state.section(blueprintExtensionSectionRelations)[key].(map[string]any)
			entryMap, entryOK := entry.(map[string]any)
			if !ok || !entryOK {
				continue
			}
			if !blueprintExtensionValuesEqual(unionOrDefault(priorEntry["union"]), unionOrDefault(entryMap["union"])) {
				problems = append(problems, blueprintExtensionPlanProblem{
					attribute: blueprintExtensionSectionRelations,
					summary:   "Relation union cannot change after create",
					detail:    fmt.Sprintf("Port does not allow changing `union` of relation %q. Remove the relation in one apply and add it again in the next.", key),
				})
			}
		}
	}
	return problems
}

// blueprintExtensionRequiredDropProblems refuses dropping a name from `required_properties` while its property stays:
// Port merges `schema.required` by index and rejects `null` for it, so no PATCH removes the name. Dropping the name
// together with its property is allowed. Only names this resource owns count; without recorded ownership (the first
// plan after an import) none does, so a name Port already required is never refused.
func blueprintExtensionRequiredDropProblems(plan, state blueprintExtensionDocs, owned *blueprintExtensionOwned) []blueprintExtensionPlanProblem {
	var problems []blueprintExtensionPlanProblem
	if owned == nil {
		return nil
	}
	for _, name := range sortedCopy(state.required) {
		if !containsString(owned.Required, name) || containsString(plan.required, name) {
			continue
		}
		if _, kept := plan.section(blueprintExtensionSectionProperties)[name]; !kept {
			continue
		}
		problems = append(problems, blueprintExtensionPlanProblem{
			attribute: "required_properties",
			summary:   "Required name cannot be removed in place",
			detail: fmt.Sprintf("Port merges `schema.required` and offers no way to remove a name from it, so %q would stay required. "+
				"Keep it in `required_properties`, or remove the property %q in the same apply.", name, name),
		})
	}
	return problems
}

func unionOrDefault(v any) any {
	if v == nil {
		return false
	}
	return v
}

// blueprintExtensionDroppedFields lists the paths of the non-default fields the prior entry has and the planned entry
// no longer has.
func blueprintExtensionDroppedFields(planned, prior map[string]any, prefix string) []string {
	var out []string
	for _, field := range sortedMapKeys(prior) {
		priorValue := prior[field]
		if priorValue == nil || priorValue == false || priorValue == "" {
			continue
		}
		name := prefix + field
		plannedValue, present := planned[field]
		if !present {
			out = append(out, name)
			continue
		}
		plannedMap, plannedIsMap := plannedValue.(map[string]any)
		priorMap, priorIsMap := priorValue.(map[string]any)
		if plannedIsMap && priorIsMap {
			out = append(out, blueprintExtensionDroppedFields(plannedMap, priorMap, name+".")...)
		}
	}
	return out
}
