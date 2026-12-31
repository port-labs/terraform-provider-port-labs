// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// scorecardGroupQuery, scorecardGroupRule, scorecardGroupMember, scorecardGroupLevel and scorecardGroupValues are
// the canonical, framework-free form of a group. Both the Port response and the Terraform plan or state are
// converted to this form before they are compared or projected.
type scorecardGroupQuery struct {
	Combinator string
	Conditions []json.RawMessage
}

type scorecardGroupRule struct {
	Identifier  string
	Title       string
	Description string
	Level       string
	Query       scorecardGroupQuery
	Properties  map[string]json.RawMessage
	Relations   map[string]json.RawMessage
}

type scorecardGroupMember struct {
	Filter *scorecardGroupQuery
	Rules  []scorecardGroupRule
}

type scorecardGroupLevel struct {
	Title string
	Color string
}

type scorecardGroupValues struct {
	Identifier          string
	Title               string
	Levels              []scorecardGroupLevel
	Shared              bool
	Members             map[string]*scorecardGroupMember
	GroupProperties     map[string]json.RawMessage
	ScorecardProperties map[string]json.RawMessage
	GroupRelations      map[string]json.RawMessage
	ScorecardRelations  map[string]json.RawMessage
	CreatedAt           *string
	CreatedBy           *string
	UpdatedAt           *string
	UpdatedBy           *string
}

// flattenScorecardGroup is the one flatten of Create, Read, Update, Import and the data source. Whatever shape
// Port answers with, it produces a member map keyed by blueprint.
func flattenScorecardGroup(group *portclient.ScorecardGroup) *scorecardGroupValues {
	values := &scorecardGroupValues{
		Identifier:          group.Identifier,
		Title:               group.Title,
		Members:             map[string]*scorecardGroupMember{},
		GroupProperties:     group.GroupProperties,
		ScorecardProperties: group.ScorecardProperties,
		GroupRelations:      group.GroupRelations,
		ScorecardRelations:  group.ScorecardRelations,
		CreatedAt:           scorecardGroupText(group.CreatedAt),
		CreatedBy:           scorecardGroupText(group.CreatedBy),
		UpdatedAt:           scorecardGroupText(group.UpdatedAt),
		UpdatedBy:           scorecardGroupText(group.UpdatedBy),
	}
	for _, level := range group.Levels {
		values.Levels = append(values.Levels, scorecardGroupLevel{Title: level.Title, Color: level.Color})
	}
	if len(group.Scorecards) > 0 {
		for blueprint, member := range group.Scorecards {
			flat := &scorecardGroupMember{}
			if member != nil {
				flat.Filter = flattenScorecardGroupQuery(member.Filter)
				flat.Rules = flattenScorecardGroupRules(member.Rules)
			}
			values.Members[blueprint] = flat
		}
		return values
	}
	values.Shared = true
	for _, blueprint := range group.Blueprints {
		values.Members[blueprint] = &scorecardGroupMember{
			Filter: flattenScorecardGroupQuery(group.Filters[blueprint]),
			Rules:  flattenScorecardGroupRules(group.Rules),
		}
	}
	return values
}

func scorecardGroupText(text *portclient.ScorecardGroupText) *string {
	if text == nil || *text == "" {
		return nil
	}
	value := string(*text)
	return &value
}

func flattenScorecardGroupQuery(query *portclient.ScorecardGroupQuery) *scorecardGroupQuery {
	if query == nil {
		return nil
	}
	return &scorecardGroupQuery{Combinator: query.Combinator, Conditions: query.Conditions}
}

func flattenScorecardGroupRules(rules []portclient.ScorecardGroupRule) []scorecardGroupRule {
	out := make([]scorecardGroupRule, 0, len(rules))
	for _, rule := range rules {
		flat := scorecardGroupRule{
			Identifier: rule.Identifier,
			Title:      rule.Title,
			Level:      rule.Level,
			Query:      scorecardGroupQuery{Combinator: rule.Query.Combinator, Conditions: rule.Query.Conditions},
			Properties: rule.Properties,
			Relations:  rule.Relations,
		}
		if rule.Description != nil {
			flat.Description = string(*rule.Description)
		}
		out = append(out, flat)
	}
	return out
}

func sortedScorecardGroupMembers(members map[string]*scorecardGroupMember) []string {
	keys := make([]string, 0, len(members))
	for key := range members {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// scorecardGroupCanonicalRules renders a member's rules as one JSON document keyed by rule identifier, so members
// can be compared regardless of rule order.
func scorecardGroupCanonicalRules(rules []scorecardGroupRule) []byte {
	byIdentifier := map[string]any{}
	for _, rule := range rules {
		byIdentifier[rule.Identifier] = scorecardGroupRuleJSON(rule)
	}
	out, _ := json.Marshal(byIdentifier)
	return out
}

func scorecardGroupRuleJSON(rule scorecardGroupRule) map[string]any {
	out := map[string]any{
		"identifier": rule.Identifier,
		"title":      rule.Title,
		"level":      rule.Level,
		"query":      scorecardGroupQueryJSON(&rule.Query),
	}
	if rule.Description != "" {
		out["description"] = rule.Description
	}
	if len(rule.Properties) > 0 {
		out["properties"] = rule.Properties
	}
	if len(rule.Relations) > 0 {
		out["relations"] = rule.Relations
	}
	return out
}

func scorecardGroupQueryJSON(query *scorecardGroupQuery) map[string]any {
	conditions := query.Conditions
	if conditions == nil {
		conditions = []json.RawMessage{}
	}
	return map[string]any{"combinator": query.Combinator, "conditions": conditions}
}

// scorecardGroupMembersShareRules reports whether every member has semantically equal rules, the condition under
// which Port answers with the shared shape.
func scorecardGroupMembersShareRules(members map[string]*scorecardGroupMember) bool {
	var first []byte
	for _, blueprint := range sortedScorecardGroupMembers(members) {
		canonical := scorecardGroupCanonicalRules(members[blueprint].Rules)
		if first == nil {
			first = canonical
			continue
		}
		if !scorecardGroupJSONSemanticallyEqual(first, canonical) {
			return false
		}
	}
	return true
}

// ---- reference (the plan or the prior state the projection follows) ----

type scorecardGroupRefMember struct {
	rules     []scorecardGroupRuleModel
	hasFilter bool
	filter    *scorecardGroupQueryModel
}

type scorecardGroupReference struct {
	shared            bool
	rules             []scorecardGroupRuleModel
	filtersConfigured bool
	filters           map[string]scorecardGroupQueryModel
	members           map[string]scorecardGroupRefMember
	model             *scorecardGroupModel
}

func scorecardGroupReferenceFromModel(ctx context.Context, model *scorecardGroupModel) (*scorecardGroupReference, diag.Diagnostics) {
	var diags diag.Diagnostics
	ref := &scorecardGroupReference{model: model, members: map[string]scorecardGroupRefMember{}, filters: map[string]scorecardGroupQueryModel{}}
	known := func(v attr.Value) bool { return !v.IsNull() && !v.IsUnknown() }
	if known(model.Scorecards) {
		var members map[string]scorecardGroupMemberModel
		diags.Append(model.Scorecards.ElementsAs(ctx, &members, false)...)
		for blueprint, member := range members {
			refMember := scorecardGroupRefMember{hasFilter: member.Filter != nil, filter: member.Filter}
			if known(member.Rules) {
				diags.Append(member.Rules.ElementsAs(ctx, &refMember.rules, false)...)
			}
			ref.members[blueprint] = refMember
		}
		return ref, diags
	}
	ref.shared = known(model.Blueprints)
	if known(model.Rules) {
		diags.Append(model.Rules.ElementsAs(ctx, &ref.rules, false)...)
	}
	if known(model.Filters) {
		ref.filtersConfigured = true
		diags.Append(model.Filters.ElementsAs(ctx, &ref.filters, false)...)
	}
	return ref, diags
}

// rulesFor returns the reference rules of one member: its own in the per-blueprint shape, the shared ones otherwise.
func (r *scorecardGroupReference) rulesFor(blueprint string) []scorecardGroupRuleModel {
	if r == nil {
		return nil
	}
	if !r.shared {
		if member, ok := r.members[blueprint]; ok {
			return member.rules
		}
	}
	return r.rules
}

func (r *scorecardGroupReference) filterConfigured(blueprint string) bool {
	if r == nil {
		return false
	}
	if r.shared {
		return r.filtersConfigured
	}
	if r.members != nil {
		if member, ok := r.members[blueprint]; ok {
			return member.hasFilter
		}
	}
	return r.filtersConfigured
}

type scorecardGroupProjectMode int

const (
	// scorecardGroupProjectFollow follows the reference (plan after a write, prior state on Read).
	scorecardGroupProjectFollow scorecardGroupProjectMode = iota
	// scorecardGroupProjectAll stores everything Port returns, in the shape Port uses (import and data source).
	scorecardGroupProjectAll
)

// projectScorecardGroup turns the canonical response into Terraform state. It keeps the shape of the reference,
// stores only the keys the reference configures, and keeps the reference's own JSON text where it is semantically
// equal, so the plan stays stable.
func projectScorecardGroup(ctx context.Context, values *scorecardGroupValues, ref *scorecardGroupModel, mode scorecardGroupProjectMode, afterWrite bool) (scorecardGroupModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	all := mode == scorecardGroupProjectAll || ref == nil
	var reference *scorecardGroupReference
	if !all {
		var refDiags diag.Diagnostics
		reference, refDiags = scorecardGroupReferenceFromModel(ctx, ref)
		diags.Append(refDiags...)
		if diags.HasError() {
			return scorecardGroupModel{}, diags
		}
	}

	shared := values.Shared
	if !all {
		shared = reference.shared
		if !reference.shared && len(reference.members) == 0 && ref.Scorecards.IsNull() {
			shared = values.Shared
		}
	}
	if shared && !scorecardGroupMembersShareRules(values.Members) {
		shared = false
	}

	out := scorecardGroupModel{
		Identifier:           types.StringValue(values.Identifier),
		Title:                types.StringValue(values.Title),
		ConvertFromScorecard: types.StringNull(),
	}
	if ref != nil {
		out.ConvertFromScorecard = ref.ConvertFromScorecard
		if values.Identifier == "" {
			out.Identifier = ref.Identifier
		}
	}

	// levels
	if len(values.Levels) == 0 {
		out.Levels = types.ListNull(scorecardGroupLevelObjectType())
	} else {
		levels := make([]scorecardGroupLevelModel, 0, len(values.Levels))
		for _, level := range values.Levels {
			levels = append(levels, scorecardGroupLevelModel{Title: types.StringValue(level.Title), Color: types.StringValue(level.Color)})
		}
		list, listDiags := types.ListValueFrom(ctx, scorecardGroupLevelObjectType(), levels)
		diags.Append(listDiags...)
		out.Levels = list
	}

	// members
	out.Blueprints = types.SetNull(types.StringType)
	out.Rules = types.SetNull(scorecardGroupRuleObjectType())
	out.Filters = types.MapNull(scorecardGroupQueryObjectType())
	out.Scorecards = types.MapNull(scorecardGroupMemberObjectType())
	memberKeys := sortedScorecardGroupMembers(values.Members)

	if shared {
		if len(memberKeys) > 0 {
			set, setDiags := types.SetValueFrom(ctx, types.StringType, memberKeys)
			diags.Append(setDiags...)
			out.Blueprints = set
			rules, ruleDiags := projectScorecardGroupRules(ctx, values.Members[memberKeys[0]].Rules, reference.rulesFor(memberKeys[0]))
			diags.Append(ruleDiags...)
			ruleSet, ruleSetDiags := types.SetValueFrom(ctx, scorecardGroupRuleObjectType(), rules)
			diags.Append(ruleSetDiags...)
			out.Rules = ruleSet
		}
		filters := map[string]scorecardGroupQueryModel{}
		for _, blueprint := range memberKeys {
			filter := values.Members[blueprint].Filter
			if filter == nil {
				continue
			}
			model, filterDiags := projectScorecardGroupQuery(ctx, filter, scorecardGroupRefFilter(reference, blueprint))
			diags.Append(filterDiags...)
			filters[blueprint] = *model
		}
		switch {
		case all && len(filters) > 0, !all && reference.filtersConfigured:
			filterMap, mapDiags := types.MapValueFrom(ctx, scorecardGroupQueryObjectType(), filters)
			diags.Append(mapDiags...)
			out.Filters = filterMap
		}
	} else if len(memberKeys) > 0 {
		members := map[string]scorecardGroupMemberModel{}
		for _, blueprint := range memberKeys {
			member := values.Members[blueprint]
			rules, ruleDiags := projectScorecardGroupRules(ctx, member.Rules, reference.rulesFor(blueprint))
			diags.Append(ruleDiags...)
			set, setDiags := types.SetValueFrom(ctx, scorecardGroupRuleObjectType(), rules)
			diags.Append(setDiags...)
			projected := scorecardGroupMemberModel{Rules: set}
			if member.Filter != nil && (all || reference.filterConfigured(blueprint)) {
				model, filterDiags := projectScorecardGroupQuery(ctx, member.Filter, scorecardGroupRefFilter(reference, blueprint))
				diags.Append(filterDiags...)
				projected.Filter = model
			}
			members[blueprint] = projected
		}
		memberMap, mapDiags := types.MapValueFrom(ctx, scorecardGroupMemberObjectType(), members)
		diags.Append(mapDiags...)
		out.Scorecards = memberMap
	}

	// property and relation maps: every non-empty key Port holds is mirrored; the reference only decides the
	// text and the keys a configuration sets to null
	null := jsontypes.NewNormalizedNull()
	refGroupProperties, refScorecardProperties, refGroupRelations, refScorecardRelations := null, null, null, null
	if !all {
		refGroupProperties, refScorecardProperties = ref.GroupProperties, ref.ScorecardProperties
		refGroupRelations, refScorecardRelations = ref.GroupRelations, ref.ScorecardRelations
	}
	out.GroupProperties = projectScorecardGroupJSONMap(refGroupProperties, values.GroupProperties, "")
	out.ScorecardProperties = projectScorecardGroupJSONMap(refScorecardProperties, values.ScorecardProperties, "")
	out.GroupRelations = projectScorecardGroupJSONMap(refGroupRelations, values.GroupRelations, "")
	out.ScorecardRelations = projectScorecardGroupJSONMap(refScorecardRelations, values.ScorecardRelations, "group")

	// audit attributes: known values only
	out.CreatedAt = scorecardGroupTimestamp(values.CreatedAt, ref, afterWrite, func(m *scorecardGroupModel) timetypes.RFC3339 { return m.CreatedAt })
	out.UpdatedAt = scorecardGroupTimestamp(values.UpdatedAt, ref, false, func(m *scorecardGroupModel) timetypes.RFC3339 { return m.UpdatedAt })
	out.CreatedBy = scorecardGroupAuditText(values.CreatedBy, ref, afterWrite, func(m *scorecardGroupModel) types.String { return m.CreatedBy })
	out.UpdatedBy = scorecardGroupAuditText(values.UpdatedBy, ref, false, func(m *scorecardGroupModel) types.String { return m.UpdatedBy })
	return out, diags
}

func scorecardGroupTimestamp(value *string, ref *scorecardGroupModel, keepPlanned bool, get func(*scorecardGroupModel) timetypes.RFC3339) timetypes.RFC3339 {
	if value != nil {
		if parsed, diags := timetypes.NewRFC3339Value(*value); !diags.HasError() {
			return parsed
		}
		return timetypes.NewRFC3339Null()
	}
	if keepPlanned && ref != nil {
		if planned := get(ref); !planned.IsNull() && !planned.IsUnknown() {
			return planned
		}
	}
	return timetypes.NewRFC3339Null()
}

func scorecardGroupAuditText(value *string, ref *scorecardGroupModel, keepPlanned bool, get func(*scorecardGroupModel) types.String) types.String {
	if value != nil {
		return types.StringValue(*value)
	}
	if keepPlanned && ref != nil {
		if planned := get(ref); !planned.IsNull() && !planned.IsUnknown() {
			return planned
		}
	}
	return types.StringNull()
}

func scorecardGroupRefFilter(ref *scorecardGroupReference, blueprint string) *scorecardGroupQueryModel {
	if ref == nil {
		return nil
	}
	if ref.shared {
		if filter, ok := ref.filters[blueprint]; ok {
			return &filter
		}
		return nil
	}
	if member, ok := ref.members[blueprint]; ok && member.filter != nil {
		return member.filter
	}
	if filter, ok := ref.filters[blueprint]; ok {
		return &filter
	}
	return nil
}

func projectScorecardGroupQuery(ctx context.Context, query *scorecardGroupQuery, ref *scorecardGroupQueryModel) (*scorecardGroupQueryModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	var refConditions types.List
	if ref != nil {
		refConditions = ref.Conditions
	}
	conditions := projectScorecardGroupConditions(ctx, query.Conditions, refConditions)
	list, listDiags := types.ListValueFrom(ctx, jsontypes.NormalizedType{}, conditions)
	diags.Append(listDiags...)
	return &scorecardGroupQueryModel{Combinator: types.StringValue(query.Combinator), Conditions: list}, diags
}

func projectScorecardGroupConditions(ctx context.Context, conditions []json.RawMessage, ref types.List) []jsontypes.Normalized {
	var refTexts []jsontypes.Normalized
	if !ref.IsNull() && !ref.IsUnknown() {
		_ = ref.ElementsAs(ctx, &refTexts, false)
	}
	used := make([]bool, len(refTexts))
	out := make([]jsontypes.Normalized, 0, len(conditions))
	for _, condition := range conditions {
		text := compactScorecardGroupJSON(condition)
		chosen := jsontypes.NewNormalizedValue(text)
		for i, candidate := range refTexts {
			if used[i] || candidate.IsNull() || candidate.IsUnknown() {
				continue
			}
			if scorecardGroupJSONSemanticallyEqual([]byte(candidate.ValueString()), []byte(text)) {
				used[i] = true
				chosen = candidate
				break
			}
		}
		out = append(out, chosen)
	}
	return out
}

// compactScorecardGroupJSON returns the canonical text of a JSON value: compact, object keys sorted at every depth,
// numbers kept as written. It is the text Terraform's jsonencode produces, so a value read from Port (whose key order
// is not stable) equals the text of the same value in configuration, which ImportStateVerify compares as strings.
func compactScorecardGroupJSON(raw []byte) string {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return compactScorecardGroupJSONFallback(raw)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return compactScorecardGroupJSONFallback(raw)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return compactScorecardGroupJSONFallback(raw)
	}
	return string(canonical)
}

func compactScorecardGroupJSONFallback(raw []byte) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

// scorecardGroupEmptyMapValue reports a map value that carries no setting: Port returns null for a custom property
// and [] for a custom relation that nobody set on the group.
func scorecardGroupEmptyMapValue(value json.RawMessage) bool {
	switch compactScorecardGroupJSON(value) {
	case "null", "[]":
		return true
	}
	return false
}

// projectScorecardGroupRules converts a member's response rules. Rules are a set: Port does not keep the order in
// which they are sent, so the response rules are matched to the reference rules by identifier only and no order is
// imposed. The rule maps mirror every non-empty key Port holds; a reference rule only supplies the JSON
// text and the keys the configuration sets to null.
func projectScorecardGroupRules(ctx context.Context, rules []scorecardGroupRule, refRules []scorecardGroupRuleModel) ([]scorecardGroupRuleModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	refByIdentifier := map[string]scorecardGroupRuleModel{}
	for _, refRule := range refRules {
		refByIdentifier[refRule.Identifier.ValueString()] = refRule
	}
	out := make([]scorecardGroupRuleModel, 0, len(rules))
	for _, rule := range rules {
		refRule, hasRef := refByIdentifier[rule.Identifier]
		var refQuery *scorecardGroupQueryModel
		properties, relations := jsontypes.NewNormalizedNull(), jsontypes.NewNormalizedNull()
		if hasRef {
			refQuery = refRule.Query
			properties, relations = refRule.Properties, refRule.Relations
		}
		query, queryDiags := projectScorecardGroupQuery(ctx, &rule.Query, refQuery)
		diags.Append(queryDiags...)
		model := scorecardGroupRuleModel{
			Identifier:  types.StringValue(rule.Identifier),
			Title:       types.StringValue(rule.Title),
			Description: types.StringNull(),
			Level:       types.StringValue(rule.Level),
			Query:       query,
			Properties:  projectScorecardGroupJSONMap(properties, rule.Properties, ""),
			Relations:   projectScorecardGroupJSONMap(relations, rule.Relations, "scorecard"),
		}
		if rule.Description != "" {
			model.Description = types.StringValue(rule.Description)
		}
		out = append(out, model)
	}
	return out, diags
}

// projectScorecardGroupJSONMap projects one JSON map. The result holds (a) every key of the reference
// map that Port holds, with Port's value; (b) every key the reference sets to null that Port lacks or holds empty, as
// null; (c) every other key Port holds with a non-empty value (null and [] are what Port returns for a custom
// property or relation nobody set). managed is a key Port manages itself (group in scorecardRelations, scorecard in a
// rule's relations): it is never stored, because the validators forbid it in configuration and storing it would plan
// its removal forever. An empty result is {} when the reference is a null-free {} and null otherwise. The reference
// text is kept where it is semantically equal.
func projectScorecardGroupJSONMap(ref jsontypes.Normalized, response map[string]json.RawMessage, managed string) jsontypes.Normalized {
	var configured map[string]json.RawMessage
	refKnown := !ref.IsNull() && !ref.IsUnknown()
	if refKnown {
		if err := json.Unmarshal([]byte(ref.ValueString()), &configured); err != nil {
			configured, refKnown = nil, false
		}
	}
	kept := map[string]json.RawMessage{}
	for key, value := range configured {
		held, ok := response[key]
		switch {
		case ok && scorecardGroupEmptyMapValue(held) && bytes.Equal(bytes.TrimSpace(value), []byte("null")):
			kept[key] = json.RawMessage("null")
		case ok:
			kept[key] = json.RawMessage(compactScorecardGroupJSON(held))
		case bytes.Equal(bytes.TrimSpace(value), []byte("null")):
			kept[key] = json.RawMessage("null")
		}
	}
	for key, value := range response {
		if _, configuredKey := configured[key]; configuredKey || key == managed || scorecardGroupEmptyMapValue(value) {
			continue
		}
		kept[key] = json.RawMessage(compactScorecardGroupJSON(value))
	}
	if len(kept) == 0 {
		if refKnown && configured != nil && len(configured) == 0 {
			return ref
		}
		return jsontypes.NewNormalizedNull()
	}
	text, _ := json.Marshal(kept)
	if refKnown && scorecardGroupJSONSemanticallyEqual([]byte(ref.ValueString()), text) {
		return ref
	}
	return jsontypes.NewNormalizedValue(string(text))
}

// ---- ownership ----

// scorecardGroupOwnership says which of the six JSON maps Terraform owns. A top-level map is owned exactly when the
// configuration sets it (a configured {} included); every rule's properties and relations are owned, because Port
// clears a rule map that an update leaves out. An owned map is sent as planned and Port replaces it whole, an
// unowned map is never sent. The plan cannot tell the two apart (an unset map is planned with the prior value), so
// Create and Update read the configuration.
type scorecardGroupOwnership struct {
	GroupProperties     bool
	ScorecardProperties bool
	GroupRelations      bool
	ScorecardRelations  bool
	// RuleProperties and RuleRelations hold the owned rule maps, keyed by scorecardGroupRuleKey.
	RuleProperties map[string]bool
	RuleRelations  map[string]bool
}

// scorecardGroupRuleKey names one rule of one container: member is the blueprint of a per-blueprint member, and
// empty for the shared rules.
func scorecardGroupRuleKey(member, identifier string) string {
	return member + "\x00" + identifier
}

func scorecardGroupKnownValue(v attr.Value) bool { return !v.IsNull() && !v.IsUnknown() }

// scorecardGroupRuleContainers lists the rules of a model by container: the shared rules under the empty key, the
// rules of each member under its blueprint.
func scorecardGroupRuleContainers(ctx context.Context, model *scorecardGroupModel) (map[string][]scorecardGroupRuleModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := map[string][]scorecardGroupRuleModel{}
	if scorecardGroupKnownValue(model.Scorecards) {
		var members map[string]scorecardGroupMemberModel
		diags.Append(model.Scorecards.ElementsAs(ctx, &members, false)...)
		for blueprint, member := range members {
			if !scorecardGroupKnownValue(member.Rules) {
				continue
			}
			var rules []scorecardGroupRuleModel
			diags.Append(member.Rules.ElementsAs(ctx, &rules, false)...)
			out[blueprint] = rules
		}
		return out, diags
	}
	if scorecardGroupKnownValue(model.Rules) {
		var rules []scorecardGroupRuleModel
		diags.Append(model.Rules.ElementsAs(ctx, &rules, false)...)
		out[""] = rules
	}
	return out, diags
}

// scorecardGroupOwnershipFromConfig reads the ownership from the configuration (known at apply): the four top-level
// maps by whether the configuration sets them, and both maps of every configured rule.
func scorecardGroupOwnershipFromConfig(ctx context.Context, config *scorecardGroupModel) (scorecardGroupOwnership, diag.Diagnostics) {
	own := scorecardGroupOwnership{
		GroupProperties:     !config.GroupProperties.IsNull(),
		ScorecardProperties: !config.ScorecardProperties.IsNull(),
		GroupRelations:      !config.GroupRelations.IsNull(),
		ScorecardRelations:  !config.ScorecardRelations.IsNull(),
		RuleProperties:      map[string]bool{},
		RuleRelations:       map[string]bool{},
	}
	containers, diags := scorecardGroupRuleContainers(ctx, config)
	for member, rules := range containers {
		for _, rule := range rules {
			// Port clears a rule map that an update leaves out), so a rule's
			// maps are owned whether or not the configuration sets them: an unset map is planned null, sent as
			// absent, and the state mirrors what Port then holds.
			key := scorecardGroupRuleKey(member, rule.Identifier.ValueString())
			own.RuleProperties[key] = true
			own.RuleRelations[key] = true
		}
	}
	return own, diags
}

// scorecardGroupMapTopLevel lists the four top-level maps of a model with their request keys, attribute names and
// ownership.
type scorecardGroupMapField struct {
	key       string
	attribute string
	owned     bool
	value     jsontypes.Normalized
}

func scorecardGroupMapFields(model *scorecardGroupModel, own scorecardGroupOwnership) []scorecardGroupMapField {
	return []scorecardGroupMapField{
		{scorecardGroupMapGroupProperties, "group_properties", own.GroupProperties, model.GroupProperties},
		{scorecardGroupMapScorecardProperties, "scorecard_properties", own.ScorecardProperties, model.ScorecardProperties},
		{scorecardGroupMapGroupRelations, "group_relations", own.GroupRelations, model.GroupRelations},
		{scorecardGroupMapScorecardRelations, "scorecard_relations", own.ScorecardRelations, model.ScorecardRelations},
	}
}

// mapScorecardGroupRuleSets calls fn with the rules of every container of the model (the shared rules, or each
// member's). When fn reports a change it has made to the rules, the model gets the rebuilt set.
func mapScorecardGroupRuleSets(ctx context.Context, model *scorecardGroupModel, fn func(member string, rules []scorecardGroupRuleModel) bool) diag.Diagnostics {
	var diags diag.Diagnostics
	if scorecardGroupKnownValue(model.Scorecards) {
		var members map[string]scorecardGroupMemberModel
		diags.Append(model.Scorecards.ElementsAs(ctx, &members, false)...)
		if diags.HasError() {
			return diags
		}
		changed := false
		for blueprint, member := range members {
			if !scorecardGroupKnownValue(member.Rules) {
				continue
			}
			var rules []scorecardGroupRuleModel
			diags.Append(member.Rules.ElementsAs(ctx, &rules, false)...)
			if diags.HasError() {
				return diags
			}
			if !fn(blueprint, rules) {
				continue
			}
			set, setDiags := types.SetValueFrom(ctx, scorecardGroupRuleObjectType(), rules)
			diags.Append(setDiags...)
			if setDiags.HasError() {
				return diags
			}
			member.Rules = set
			members[blueprint] = member
			changed = true
		}
		if changed {
			out, mapDiags := types.MapValueFrom(ctx, scorecardGroupMemberObjectType(), members)
			diags.Append(mapDiags...)
			if !mapDiags.HasError() {
				model.Scorecards = out
			}
		}
		return diags
	}
	if scorecardGroupKnownValue(model.Rules) {
		var rules []scorecardGroupRuleModel
		diags.Append(model.Rules.ElementsAs(ctx, &rules, false)...)
		if diags.HasError() {
			return diags
		}
		if fn("", rules) {
			set, setDiags := types.SetValueFrom(ctx, scorecardGroupRuleObjectType(), rules)
			diags.Append(setDiags...)
			if !setDiags.HasError() {
				model.Rules = set
			}
		}
	}
	return diags
}

// scorecardGroupMaskUnowned returns a copy of the model with every map the configuration does not own set to null,
// so two models can be compared on the owned maps only.
func scorecardGroupMaskUnowned(ctx context.Context, model scorecardGroupModel, own scorecardGroupOwnership) scorecardGroupModel {
	null := jsontypes.NewNormalizedNull()
	if !own.GroupProperties {
		model.GroupProperties = null
	}
	if !own.ScorecardProperties {
		model.ScorecardProperties = null
	}
	if !own.GroupRelations {
		model.GroupRelations = null
	}
	if !own.ScorecardRelations {
		model.ScorecardRelations = null
	}
	_ = mapScorecardGroupRuleSets(ctx, &model, func(member string, rules []scorecardGroupRuleModel) bool {
		changed := false
		for i := range rules {
			key := scorecardGroupRuleKey(member, rules[i].Identifier.ValueString())
			if !own.RuleProperties[key] {
				rules[i].Properties = null
				changed = true
			}
			if !own.RuleRelations[key] {
				rules[i].Relations = null
				changed = true
			}
		}
		return changed
	})
	return model
}

// ---- request body ----

// buildScorecardGroupBody builds the complete group definition from the plan. prior (the state the plan was
// made against; nil on create) supplies the levels when the plan leaves them unknown on an update. On create an
// unknown level list is omitted and Port applies its default. An owned map (own) is sent as planned, exactly, and
// Port replaces the whole map; an unowned map is never sent. No null is added for a key the plan removes:
// leaving it out of the sent map clears it.
func buildScorecardGroupBody(ctx context.Context, plan *scorecardGroupModel, prior *scorecardGroupModel, own scorecardGroupOwnership) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{
		"identifier": plan.Identifier.ValueString(),
		"title":      plan.Title.ValueString(),
	}

	levels := plan.Levels
	if (levels.IsNull() || levels.IsUnknown()) && prior != nil {
		levels = prior.Levels
	}
	if !levels.IsNull() && !levels.IsUnknown() {
		var models []scorecardGroupLevelModel
		diags.Append(levels.ElementsAs(ctx, &models, false)...)
		list := make([]map[string]string, 0, len(models))
		for _, level := range models {
			list = append(list, map[string]string{"title": level.Title.ValueString(), "color": level.Color.ValueString()})
		}
		body["levels"] = list
	}

	if !plan.Scorecards.IsNull() && !plan.Scorecards.IsUnknown() {
		var members map[string]scorecardGroupMemberModel
		diags.Append(plan.Scorecards.ElementsAs(ctx, &members, false)...)
		out := map[string]any{}
		for blueprint, member := range members {
			rules, ruleDiags := scorecardGroupRulesBody(ctx, member.Rules, own, blueprint)
			diags.Append(ruleDiags...)
			entry := map[string]any{"rules": rules}
			if member.Filter != nil {
				entry["filter"] = scorecardGroupQueryBody(ctx, member.Filter)
			}
			out[blueprint] = entry
		}
		body["scorecards"] = out
	} else {
		var blueprints []string
		diags.Append(plan.Blueprints.ElementsAs(ctx, &blueprints, false)...)
		sort.Strings(blueprints)
		body["blueprints"] = blueprints
		rules, ruleDiags := scorecardGroupRulesBody(ctx, plan.Rules, own, "")
		diags.Append(ruleDiags...)
		body["rules"] = rules
		if !plan.Filters.IsNull() && !plan.Filters.IsUnknown() {
			var filters map[string]scorecardGroupQueryModel
			diags.Append(plan.Filters.ElementsAs(ctx, &filters, false)...)
			out := map[string]any{}
			for blueprint := range filters {
				filter := filters[blueprint]
				out[blueprint] = scorecardGroupQueryBody(ctx, &filter)
			}
			body["filters"] = out
		}
	}

	for _, field := range scorecardGroupMapFields(plan, own) {
		if value, ok := scorecardGroupMapBody(field.value, field.owned); ok {
			body[field.key] = value
		}
	}
	return body, diags
}

// scorecardGroupMapBody is the value of one JSON map of a write: the planned value, exactly, when the map is owned
// and planned; otherwise the map is not sent.
func scorecardGroupMapBody(value jsontypes.Normalized, owned bool) (json.RawMessage, bool) {
	if !owned || value.IsNull() || value.IsUnknown() {
		return nil, false
	}
	return json.RawMessage(value.ValueString()), true
}

// scorecardGroupRulesBody builds the rules of a write, sorted by identifier. The properties and relations of a rule
// are sent when the configuration owns them; a rule's unowned map is left out of the rule object.
func scorecardGroupRulesBody(ctx context.Context, set types.Set, own scorecardGroupOwnership, member string) ([]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := []any{}
	if set.IsNull() || set.IsUnknown() {
		return out, diags
	}
	var rules []scorecardGroupRuleModel
	diags.Append(set.ElementsAs(ctx, &rules, false)...)
	// Port ignores the order of rules; sending them sorted keeps the request body deterministic.
	sort.Slice(rules, func(i, j int) bool { return rules[i].Identifier.ValueString() < rules[j].Identifier.ValueString() })
	for _, rule := range rules {
		entry := map[string]any{
			"identifier": rule.Identifier.ValueString(),
			"title":      rule.Title.ValueString(),
			"level":      rule.Level.ValueString(),
		}
		if rule.Query != nil {
			entry["query"] = scorecardGroupQueryBody(ctx, rule.Query)
		}
		if !rule.Description.IsNull() && !rule.Description.IsUnknown() {
			entry["description"] = rule.Description.ValueString()
		}
		key := scorecardGroupRuleKey(member, rule.Identifier.ValueString())
		if value, ok := scorecardGroupMapBody(rule.Properties, own.RuleProperties[key]); ok {
			entry["properties"] = value
		}
		if value, ok := scorecardGroupMapBody(rule.Relations, own.RuleRelations[key]); ok {
			entry["relations"] = value
		}
		out = append(out, entry)
	}
	return out, diags
}

func scorecardGroupQueryBody(ctx context.Context, query *scorecardGroupQueryModel) map[string]any {
	conditions := []json.RawMessage{}
	if !query.Conditions.IsNull() && !query.Conditions.IsUnknown() {
		var texts []jsontypes.Normalized
		_ = query.Conditions.ElementsAs(ctx, &texts, false)
		for _, text := range texts {
			conditions = append(conditions, json.RawMessage(text.ValueString()))
		}
	}
	return map[string]any{"combinator": query.Combinator.ValueString(), "conditions": conditions}
}

// scorecardGroupBodiesEqual compares two request bodies semantically.
func scorecardGroupBodiesEqual(a, b map[string]any) bool {
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return scorecardGroupJSONSemanticallyEqual(left, right)
}

// ---- response check ----

const scorecardGroupMismatchSummary = "Port stored a different scorecard group configuration"

// scorecardGroupClearedValue reports a map value that means the key is cleared: null, [], {} or "".
func scorecardGroupClearedValue(value json.RawMessage) bool {
	switch compactScorecardGroupJSON(value) {
	case "null", "[]", "{}", "\"\"":
		return true
	}
	return false
}

func scorecardGroupParseJSONMap(value jsontypes.Normalized) map[string]json.RawMessage {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value.ValueString()), &keys); err != nil {
		return nil
	}
	return keys
}

// scorecardGroupMismatches names the root attributes where the planned (known) value differs from what Port stored.
// Only the maps the configuration owns are compared: an unowned map is checked by reconcileScorecardGroupMaps.
func scorecardGroupMismatches(plan, stored *scorecardGroupModel) []string {
	type pair struct {
		name         string
		planned, got attr.Value
	}
	pairs := []pair{
		{"title", plan.Title, stored.Title},
		{"levels", plan.Levels, stored.Levels},
		{"blueprints", plan.Blueprints, stored.Blueprints},
		{"rules", plan.Rules, stored.Rules},
		{"filters", plan.Filters, stored.Filters},
		{"scorecards", plan.Scorecards, stored.Scorecards},
		{"group_properties", plan.GroupProperties, stored.GroupProperties},
		{"scorecard_properties", plan.ScorecardProperties, stored.ScorecardProperties},
		{"group_relations", plan.GroupRelations, stored.GroupRelations},
		{"scorecard_relations", plan.ScorecardRelations, stored.ScorecardRelations},
	}
	var names []string
	for _, p := range pairs {
		if p.planned.IsUnknown() {
			continue
		}
		if !p.planned.Equal(p.got) {
			names = append(names, p.name)
		}
	}
	return names
}

// addScorecardGroupMismatchErrors raises one attribute error for every attribute where Port stored something other
// than the plan. plan and stored are compared on the owned maps only (own); prior is the state the plan was made
// against (nil on create) and tells a key Port kept from a key Port added.
func addScorecardGroupMismatchErrors(ctx context.Context, diags *diag.Diagnostics, plan, stored, prior *scorecardGroupModel, own scorecardGroupOwnership) {
	maskedPlan := scorecardGroupMaskUnowned(ctx, *plan, own)
	maskedStored := scorecardGroupMaskUnowned(ctx, *stored, own)
	for _, name := range scorecardGroupMismatches(&maskedPlan, &maskedStored) {
		detail := fmt.Sprintf("The configured value of %s differs from what Port stored.", name)
		if keys := scorecardGroupMismatchedKeys(ctx, name, &maskedPlan, &maskedStored, prior); len(keys) > 0 {
			detail += " " + strings.Join(keys, " ")
		}
		detail += " Port may normalize, drop or reject values. Run terraform plan to see the stored value, and adjust the configuration to what Port keeps."
		diags.AddAttributeError(path.Root(name), scorecardGroupMismatchSummary, detail)
	}
}

// scorecardGroupMismatchedKeys names every key of the six JSON maps (group_properties, scorecard_properties,
// group_relations, scorecard_relations and the properties and relations of each rule) that Port dropped, changed,
// kept after the plan removed it or added, one sentence per key, so that a typo or a property missing on the system
// blueprint is found without a plan. It returns nothing for an attribute that holds no JSON map.
func scorecardGroupMismatchedKeys(ctx context.Context, name string, plan, stored, prior *scorecardGroupModel) []string {
	priorMap := func(get func(*scorecardGroupModel) jsontypes.Normalized) jsontypes.Normalized {
		if prior == nil {
			return jsontypes.NewNormalizedNull()
		}
		return get(prior)
	}
	switch name {
	case "group_properties":
		return scorecardGroupMapKeyIssues(name, plan.GroupProperties, stored.GroupProperties, priorMap(func(m *scorecardGroupModel) jsontypes.Normalized { return m.GroupProperties }))
	case "scorecard_properties":
		return scorecardGroupMapKeyIssues(name, plan.ScorecardProperties, stored.ScorecardProperties, priorMap(func(m *scorecardGroupModel) jsontypes.Normalized { return m.ScorecardProperties }))
	case "group_relations":
		return scorecardGroupMapKeyIssues(name, plan.GroupRelations, stored.GroupRelations, priorMap(func(m *scorecardGroupModel) jsontypes.Normalized { return m.GroupRelations }))
	case "scorecard_relations":
		return scorecardGroupMapKeyIssues(name, plan.ScorecardRelations, stored.ScorecardRelations, priorMap(func(m *scorecardGroupModel) jsontypes.Normalized { return m.ScorecardRelations }))
	case "rules", "scorecards":
		planned, planDiags := scorecardGroupRuleContainers(ctx, plan)
		got, gotDiags := scorecardGroupRuleContainers(ctx, stored)
		if planDiags.HasError() || gotDiags.HasError() {
			return nil
		}
		var before map[string][]scorecardGroupRuleModel
		if prior != nil {
			var priorDiags diag.Diagnostics
			before, priorDiags = scorecardGroupRuleContainers(ctx, prior)
			if priorDiags.HasError() {
				before = nil
			}
		}
		containers := make([]string, 0, len(planned))
		for member := range planned {
			containers = append(containers, member)
		}
		sort.Strings(containers)
		var issues []string
		for _, member := range containers {
			label := "rules"
			if member != "" {
				label = fmt.Sprintf("scorecards[%q].rules", member)
			}
			if (name == "rules") != (member == "") {
				continue
			}
			issues = append(issues, scorecardGroupRuleKeyIssues(label, planned[member], got[member], before[member])...)
		}
		return issues
	}
	return nil
}

// scorecardGroupRuleKeyIssues compares the properties and relations maps of the rules that exist on both sides,
// matched by rule identifier. priorRules are the rules of the state the plan was made against.
func scorecardGroupRuleKeyIssues(label string, plannedRules, storedRules, priorRules []scorecardGroupRuleModel) []string {
	byIdentifier := func(rules []scorecardGroupRuleModel) map[string]scorecardGroupRuleModel {
		out := map[string]scorecardGroupRuleModel{}
		for _, rule := range rules {
			if rule.Identifier.IsNull() || rule.Identifier.IsUnknown() {
				continue
			}
			out[rule.Identifier.ValueString()] = rule
		}
		return out
	}
	planned := byIdentifier(plannedRules)
	storedBy := byIdentifier(storedRules)
	priorBy := byIdentifier(priorRules)
	identifiers := make([]string, 0, len(planned))
	for identifier := range planned {
		identifiers = append(identifiers, identifier)
	}
	sort.Strings(identifiers)
	var issues []string
	for _, identifier := range identifiers {
		stored, ok := storedBy[identifier]
		if !ok {
			continue
		}
		prior := priorBy[identifier]
		rule := planned[identifier]
		issues = append(issues, scorecardGroupMapKeyIssues(fmt.Sprintf("%s rule %q properties", label, identifier), rule.Properties, stored.Properties, prior.Properties)...)
		issues = append(issues, scorecardGroupMapKeyIssues(fmt.Sprintf("%s rule %q relations", label, identifier), rule.Relations, stored.Relations, prior.Relations)...)
	}
	return issues
}

// scorecardGroupMapKeyIssues returns one sentence for every key where the stored JSON object differs from the planned
// one, sorted by key: a planned key the stored object lacks or holds with another value, and a stored key the plan
// does not hold, which Port either kept after the plan removed it (the prior state held it) or added (it did not). A
// planned key that means "cleared" (null, [], {} or "") is satisfied by an absent key.
func scorecardGroupMapKeyIssues(label string, planned, stored, prior jsontypes.Normalized) []string {
	plannedKeys := scorecardGroupParseJSONMap(planned)
	storedKeys := scorecardGroupParseJSONMap(stored)
	priorKeys := scorecardGroupParseJSONMap(prior)
	seen := map[string]bool{}
	var names []string
	for _, keys := range []map[string]json.RawMessage{plannedKeys, storedKeys} {
		for key := range keys {
			if !seen[key] {
				seen[key] = true
				names = append(names, key)
			}
		}
	}
	sort.Strings(names)
	var issues []string
	for _, key := range names {
		plannedValue, inPlan := plannedKeys[key]
		held, inStored := storedKeys[key]
		switch {
		case inPlan && !inStored:
			if scorecardGroupClearedValue(plannedValue) {
				continue
			}
			issues = append(issues, fmt.Sprintf("Port did not keep key %q in %s.", key, label))
		case inPlan && !scorecardGroupJSONSemanticallyEqual(plannedValue, held):
			issues = append(issues, fmt.Sprintf("Port stored another value for key %q in %s.", key, label))
		case !inPlan && inStored:
			if scorecardGroupClearedValue(held) {
				continue
			}
			if _, inPrior := priorKeys[key]; inPrior {
				issues = append(issues, fmt.Sprintf("Port kept key %q in %s, which the plan removes.", key, label))
			} else {
				issues = append(issues, fmt.Sprintf("Port added key %q to %s, which the configuration does not set.", key, label))
			}
		}
	}
	return issues
}

// scorecardGroupDataSourceModelFrom copies a projected group into the data source model.
func scorecardGroupDataSourceModelFrom(m scorecardGroupModel) scorecardGroupDataSourceModel {
	return scorecardGroupDataSourceModel{
		Identifier:          m.Identifier,
		Title:               m.Title,
		Levels:              m.Levels,
		Blueprints:          m.Blueprints,
		Rules:               m.Rules,
		Filters:             m.Filters,
		Scorecards:          m.Scorecards,
		GroupProperties:     m.GroupProperties,
		ScorecardProperties: m.ScorecardProperties,
		GroupRelations:      m.GroupRelations,
		ScorecardRelations:  m.ScorecardRelations,
		CreatedAt:           m.CreatedAt,
		CreatedBy:           m.CreatedBy,
		UpdatedAt:           m.UpdatedAt,
		UpdatedBy:           m.UpdatedBy,
	}
}

// scorecardGroupLostKeys lists, sorted, the keys the prior map held with a value that the next map lacks or holds
// cleared.
func scorecardGroupLostKeys(prior, next jsontypes.Normalized) []string {
	priorKeys := scorecardGroupParseJSONMap(prior)
	nextKeys := scorecardGroupParseJSONMap(next)
	var lost []string
	for key, value := range priorKeys {
		if scorecardGroupClearedValue(value) {
			continue
		}
		held, ok := nextKeys[key]
		if !ok || scorecardGroupClearedValue(held) {
			lost = append(lost, key)
		}
	}
	sort.Strings(lost)
	return lost
}

func scorecardGroupLostKeyDetail(lost []string, label, attribute string) string {
	sentences := make([]string, 0, len(lost))
	for _, key := range lost {
		sentences = append(sentences, fmt.Sprintf("Port removed key %q from %s, although the configuration does not set %s and Terraform did not send it.", key, label, attribute))
	}
	return strings.Join(sentences, " ") + " The state shows what Port holds now."
}

// reconcileScorecardGroupMaps is the check that follows a write which returned a group. next is the
// projection of Port's answer; it becomes the state.
//
// Owned maps: the state keeps Port's truth, and any difference from the plan (a key Port did not keep, stored with
// another value, kept after the plan removed it, or added) raises an error that names the key. The state keeps the
// key, so the next plan shows the removal again: never silent.
//
// Unowned maps (the top-level maps the configuration does not set; Terraform did not send them): when Port removed a
// key the prior state held the error names the key and the state is the projection. Otherwise the
// state keeps the planned value of a map the plan holds, so a key another writer adds later never changes the plan; a
// planned-unknown map takes the projection. A rule's maps are always owned (Port clears a rule map that an update
// leaves out,), so they are checked as owned maps by addScorecardGroupMismatchErrors.
func reconcileScorecardGroupMaps(ctx context.Context, diags *diag.Diagnostics, plan, prior *scorecardGroupModel, own scorecardGroupOwnership, next *scorecardGroupModel) {
	priorModel := scorecardGroupModel{
		GroupProperties:     jsontypes.NewNormalizedNull(),
		ScorecardProperties: jsontypes.NewNormalizedNull(),
		GroupRelations:      jsontypes.NewNormalizedNull(),
		ScorecardRelations:  jsontypes.NewNormalizedNull(),
	}
	if prior != nil {
		priorModel = *prior
	}
	planFields := scorecardGroupMapFields(plan, own)
	priorFields := scorecardGroupMapFields(&priorModel, own)
	nextFields := []*jsontypes.Normalized{&next.GroupProperties, &next.ScorecardProperties, &next.GroupRelations, &next.ScorecardRelations}
	for i, field := range planFields {
		if field.owned {
			continue
		}
		if lost := scorecardGroupLostKeys(priorFields[i].value, *nextFields[i]); len(lost) > 0 {
			diags.AddAttributeError(path.Root(field.attribute), scorecardGroupMismatchSummary, scorecardGroupLostKeyDetail(lost, field.attribute, field.attribute))
			continue
		}
		if scorecardGroupKnownValue(field.value) {
			*nextFields[i] = field.value
		}
	}

	addScorecardGroupMismatchErrors(ctx, diags, plan, next, prior, own)
}
