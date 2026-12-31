// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// Keys Port manages and the provider neither sends nor stores: the group of a scorecard and the scorecard of a rule.
const (
	scorecardManagedRelation     = "group"
	scorecardRuleManagedRelation = "scorecard"
)

type scorecardAPIRule struct {
	Identifier  string          `json:"identifier"`
	Title       string          `json:"title"`
	Description *string         `json:"description"`
	Level       string          `json:"level"`
	Query       json.RawMessage `json:"query"`
	Properties  json.RawMessage `json:"properties"`
	Relations   json.RawMessage `json:"relations"`
}

type scorecardAPIQuery struct {
	Combinator string            `json:"combinator"`
	Conditions []json.RawMessage `json:"conditions"`
}

type scorecardAPILevel struct {
	Title string `json:"title"`
	Color string `json:"color"`
}

func scorecardKnown(value attr.Value) bool { return !value.IsNull() && !value.IsUnknown() }

func scorecardDecodeJSON(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	err := decoder.Decode(&value)
	return value, err
}

// scorecardSemanticEqual compares two JSON documents by value.
func scorecardSemanticEqual(a, b string) bool {
	left, errLeft := scorecardDecodeJSON([]byte(a))
	right, errRight := scorecardDecodeJSON([]byte(b))
	return errLeft == nil && errRight == nil && reflect.DeepEqual(left, right)
}

// scorecardCompact is the canonical text of a JSON document: compact, keys sorted, and escaped the way Terraform's
// jsonencode() escapes it, so a condition built with jsonencode() and one read back from Port are the same string.
func scorecardCompact(raw json.RawMessage) string {
	decoded, err := scorecardDecodeJSON(raw)
	if err != nil {
		return string(raw)
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return string(raw)
	}
	return string(encoded)
}

// scorecardCustomRaw is the JSON object of a configured properties or relations attribute, or {} when it is not
// configured: an omitted key is cleared by PUT, so the empty object is sent explicitly. A key Port manages is dropped.
func scorecardCustomRaw(value jsontypes.Normalized, managed string) json.RawMessage {
	fields := map[string]json.RawMessage{}
	if scorecardKnown(value) {
		if err := json.Unmarshal([]byte(value.ValueString()), &fields); err != nil || fields == nil {
			fields = map[string]json.RawMessage{}
		}
	}
	if managed != "" {
		delete(fields, managed)
	}
	encoded, _ := json.Marshal(fields)
	return encoded
}

func scorecardQueryRaw(ctx context.Context, query types.Object, diags *diag.Diagnostics) map[string]any {
	var model scorecardQueryModel
	diags.Append(query.As(ctx, &model, basetypes.ObjectAsOptions{})...)
	var conditions []jsontypes.Normalized
	diags.Append(model.Conditions.ElementsAs(ctx, &conditions, false)...)
	raws := make([]json.RawMessage, 0, len(conditions))
	for _, condition := range conditions {
		raws = append(raws, json.RawMessage(condition.ValueString()))
	}
	return map[string]any{"combinator": model.Combinator.ValueString(), "conditions": raws}
}

func scorecardLevelsRaw(ctx context.Context, levels types.List, diags *diag.Diagnostics) []map[string]string {
	var models []scorecardLevelModel
	diags.Append(levels.ElementsAs(ctx, &models, false)...)
	out := make([]map[string]string, 0, len(models))
	for _, level := range models {
		out = append(out, map[string]string{"title": level.Title.ValueString(), "color": level.Color.ValueString()})
	}
	return out
}

// scorecardPriorRuleDescriptions returns the identifiers of the rules whose prior state holds a non-empty description.
func scorecardPriorRuleDescriptions(ctx context.Context, prior *scorecardModel) map[string]bool {
	out := map[string]bool{}
	if prior == nil || !scorecardKnown(prior.Rules) {
		return out
	}
	var rules []scorecardRuleModel
	if d := prior.Rules.ElementsAs(ctx, &rules, false); d.HasError() {
		return out
	}
	for _, rule := range rules {
		if scorecardKnown(rule.Identifier) && scorecardKnown(rule.Description) && rule.Description.ValueString() != "" {
			out[rule.Identifier.ValueString()] = true
		}
	}
	return out
}

// scorecardExpand builds the complete scorecard body from the plan. Properties and relations are always sent, empty
// when not configured. Levels are sent as planned; when the plan does not know them, the levels of prior state are kept
// so that an unconfigured ladder is preserved, and a create sends none, so Port applies its default levels.
func scorecardExpand(ctx context.Context, plan scorecardModel, prior *scorecardModel) (portclient.ScorecardWrite, diag.Diagnostics) {
	var diags diag.Diagnostics
	var rules []scorecardRuleModel
	diags.Append(plan.Rules.ElementsAs(ctx, &rules, false)...)
	if diags.HasError() {
		return portclient.ScorecardWrite{}, diags
	}
	priorDescriptions := scorecardPriorRuleDescriptions(ctx, prior)
	wireRules := make([]map[string]any, 0, len(rules))
	for _, rule := range rules {
		wire := map[string]any{
			"identifier": rule.Identifier.ValueString(),
			"title":      rule.Title.ValueString(),
			"level":      rule.Level.ValueString(),
			"query":      scorecardQueryRaw(ctx, rule.Query, &diags),
			"properties": scorecardCustomRaw(rule.Properties, ""),
			"relations":  scorecardCustomRaw(rule.Relations, scorecardRuleManagedRelation),
		}
		if scorecardKnown(rule.Description) {
			wire["description"] = rule.Description.ValueString()
		} else if priorDescriptions[rule.Identifier.ValueString()] {
			// Port keeps the stored description of a rule whose description is omitted from the PUT, so removing it
			// from the configuration must send an explicit empty string; the flatten reads that back as null.
			wire["description"] = ""
		}
		wireRules = append(wireRules, wire)
	}
	body := portclient.ScorecardWrite{
		Identifier: plan.Identifier.ValueString(),
		Title:      plan.Title.ValueString(),
		Properties: scorecardCustomRaw(plan.Properties, ""),
		Relations:  scorecardCustomRaw(plan.Relations, scorecardManagedRelation),
	}
	var err error
	if body.Rules, err = json.Marshal(wireRules); err != nil {
		diags.AddError("Encoding scorecard rules", err.Error())
	}
	if scorecardKnown(plan.Filter) {
		if body.Filter, err = json.Marshal(scorecardQueryRaw(ctx, plan.Filter, &diags)); err != nil {
			diags.AddError("Encoding scorecard filter", err.Error())
		}
	}
	levels := plan.Levels
	if !scorecardKnown(levels) && prior != nil {
		levels = prior.Levels
	}
	if scorecardKnown(levels) {
		if body.Levels, err = json.Marshal(scorecardLevelsRaw(ctx, levels, &diags)); err != nil {
			diags.AddError("Encoding scorecard levels", err.Error())
		}
	}
	return body, diags
}

// scorecardPriorConditions returns the conditions of a known query object, or nil.
func scorecardPriorConditions(ctx context.Context, query attr.Value) []jsontypes.Normalized {
	object, ok := query.(types.Object)
	if !ok || !scorecardKnown(object) {
		return nil
	}
	var model scorecardQueryModel
	if diags := object.As(ctx, &model, basetypes.ObjectAsOptions{}); diags.HasError() {
		return nil
	}
	var conditions []jsontypes.Normalized
	if diags := model.Conditions.ElementsAs(ctx, &conditions, false); diags.HasError() {
		return nil
	}
	return conditions
}

func scorecardFlattenQuery(ctx context.Context, rawQuery json.RawMessage, prior []jsontypes.Normalized, diags *diag.Diagnostics) (types.Object, bool) {
	var query scorecardAPIQuery
	if len(rawQuery) == 0 || json.Unmarshal(rawQuery, &query) != nil || (query.Combinator == "" && len(query.Conditions) == 0) {
		return types.ObjectNull(scorecardQueryAttrTypes()), false
	}
	conditions := make([]attr.Value, 0, len(query.Conditions))
	for i, condition := range query.Conditions {
		text := scorecardCompact(condition)
		if i < len(prior) && scorecardKnown(prior[i]) && scorecardSemanticEqual(prior[i].ValueString(), text) {
			conditions = append(conditions, prior[i])
			continue
		}
		conditions = append(conditions, jsontypes.NewNormalizedValue(text))
	}
	list, listDiags := types.ListValue(jsontypes.NormalizedType{}, conditions)
	diags.Append(listDiags...)
	object, objectDiags := types.ObjectValue(scorecardQueryAttrTypes(), map[string]attr.Value{
		"combinator": types.StringValue(query.Combinator),
		"conditions": list,
	})
	diags.Append(objectDiags...)
	return object, true
}

// scorecardCustomObject is the object of a custom properties or relations value without the key Port manages and
// without the keys that carry no value (null and empty lists): Port adds and drops those on its own.
func scorecardCustomObject(raw []byte, managed string) map[string]any {
	decoded, err := scorecardDecodeJSON(raw)
	fields, ok := decoded.(map[string]any)
	if err != nil || !ok {
		return map[string]any{}
	}
	delete(fields, managed)
	for key, value := range fields {
		if list, isList := value.([]any); value == nil || (isList && len(list) == 0) {
			delete(fields, key)
		}
	}
	return fields
}

func scorecardFlattenCustom(raw json.RawMessage, prior jsontypes.Normalized, managed string) jsontypes.Normalized {
	fromAPI := scorecardCustomObject(raw, managed)
	priorKnown := scorecardKnown(prior)
	var fromPrior map[string]any
	if priorKnown {
		fromPrior = scorecardCustomObject([]byte(prior.ValueString()), "")
	}
	if len(fromAPI) == 0 {
		switch {
		case !priorKnown:
			return jsontypes.NewNormalizedNull()
		case len(fromPrior) == 0:
			return prior
		default:
			return jsontypes.NewNormalizedValue("{}")
		}
	}
	if priorKnown && reflect.DeepEqual(fromAPI, fromPrior) {
		return prior
	}
	encoded, _ := json.Marshal(fromAPI)
	return jsontypes.NewNormalizedValue(string(encoded))
}

// scorecardFlatten is the one conversion of a Port scorecard into state, shared by Create, Read, Update, Import, the
// data source and the list resource. prior is the plan or state the values are compared with; nil means none.
func scorecardFlatten(ctx context.Context, card *portclient.Scorecard, blueprint types.String, prior *scorecardModel) (scorecardModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	if prior == nil {
		prior = &scorecardModel{}
	}
	state := scorecardModel{
		Blueprint:  blueprint,
		Identifier: types.StringValue(card.Identifier),
		Title:      types.StringValue(card.Title),
		Properties: scorecardFlattenCustom(card.Properties, prior.Properties, ""),
		Relations:  scorecardFlattenCustom(card.Relations, prior.Relations, scorecardManagedRelation),
		CreatedBy:  scorecardText(card.CreatedBy),
		UpdatedBy:  scorecardText(card.UpdatedBy),
	}
	state.CreatedAt = scorecardTime(card.CreatedAt, "created_at", &diags)
	state.UpdatedAt = scorecardTime(card.UpdatedAt, "updated_at", &diags)
	state.Rules = scorecardFlattenRules(ctx, card.Rules, prior.Rules, &diags)
	state.Filter = scorecardFlattenFilter(ctx, card.Filter, prior.Filter, &diags)
	state.Levels = scorecardFlattenLevels(card.Levels, &diags)
	return state, diags
}

// scorecardTime converts an audit timestamp. The spec does not declare these fields, so an unexpected format is an
// error diagnostic naming the field, never a panic.
func scorecardTime(value *string, field string, diags *diag.Diagnostics) timetypes.RFC3339 {
	if value == nil {
		return timetypes.NewRFC3339Null()
	}
	parsed, timeDiags := timetypes.NewRFC3339Value(*value)
	if timeDiags.HasError() {
		diags.AddError("Unexpected scorecard "+field, "Port returned "+field+" "+*value+", which is not an RFC3339 timestamp.")
		return timetypes.NewRFC3339Null()
	}
	return parsed
}

func scorecardText(value *string) types.String {
	if value == nil {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func scorecardFlattenFilter(ctx context.Context, raw json.RawMessage, prior types.Object, diags *diag.Diagnostics) types.Object {
	object, present := scorecardFlattenQuery(ctx, raw, scorecardPriorConditions(ctx, prior), diags)
	if !present {
		return types.ObjectNull(scorecardQueryAttrTypes())
	}
	return object
}

func scorecardFlattenLevels(raw json.RawMessage, diags *diag.Diagnostics) types.List {
	elementType := types.ObjectType{AttrTypes: scorecardLevelAttrTypes()}
	var levels []scorecardAPILevel
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" || json.Unmarshal(raw, &levels) != nil {
		return types.ListNull(elementType)
	}
	values := make([]attr.Value, 0, len(levels))
	for _, level := range levels {
		object, objectDiags := types.ObjectValue(scorecardLevelAttrTypes(), map[string]attr.Value{
			"title": types.StringValue(level.Title),
			"color": types.StringValue(level.Color),
		})
		diags.Append(objectDiags...)
		values = append(values, object)
	}
	list, listDiags := types.ListValue(elementType, values)
	diags.Append(listDiags...)
	return list
}

// scorecardFlattenRules keeps the order of the prior rules (Port may reorder), appends rules the prior does not know
// in server order, and keeps what the prior holds when it equals what Port returns in other words.
func scorecardFlattenRules(ctx context.Context, raw json.RawMessage, prior types.List, diags *diag.Diagnostics) types.List {
	elementType := types.ObjectType{AttrTypes: scorecardRuleAttrTypes()}
	var apiRules []scorecardAPIRule
	if len(raw) > 0 && json.Unmarshal(raw, &apiRules) != nil {
		diags.AddError("Reading scorecard rules", "Port returned rules that are not a list of rule objects.")
		return types.ListNull(elementType)
	}
	priorByID := map[string]scorecardRuleModel{}
	var priorOrder []string
	if scorecardKnown(prior) {
		var priorRules []types.Object
		if d := prior.ElementsAs(ctx, &priorRules, false); !d.HasError() {
			for _, object := range priorRules {
				var rule scorecardRuleModel
				if !scorecardKnown(object) || object.As(ctx, &rule, basetypes.ObjectAsOptions{}).HasError() || !scorecardKnown(rule.Identifier) {
					continue
				}
				priorByID[rule.Identifier.ValueString()] = rule
				priorOrder = append(priorOrder, rule.Identifier.ValueString())
			}
		}
	}
	ordered := make([]scorecardAPIRule, 0, len(apiRules))
	used := make([]bool, len(apiRules))
	for _, id := range priorOrder {
		for i, rule := range apiRules {
			if !used[i] && rule.Identifier == id {
				used[i] = true
				ordered = append(ordered, rule)
				break
			}
		}
	}
	for i, rule := range apiRules {
		if !used[i] {
			ordered = append(ordered, rule)
		}
	}
	values := make([]attr.Value, 0, len(ordered))
	for _, rule := range ordered {
		priorRule, hasPrior := priorByID[rule.Identifier]
		query, _ := scorecardFlattenQuery(ctx, rule.Query, scorecardPriorConditions(ctx, priorRule.Query), diags)
		description := types.StringNull()
		if rule.Description != nil && *rule.Description != "" {
			description = types.StringValue(*rule.Description)
		} else if hasPrior && scorecardKnown(priorRule.Description) && priorRule.Description.ValueString() == "" {
			description = priorRule.Description
		}
		object, objectDiags := types.ObjectValue(scorecardRuleAttrTypes(), map[string]attr.Value{
			"identifier":  types.StringValue(rule.Identifier),
			"title":       types.StringValue(rule.Title),
			"description": description,
			"level":       types.StringValue(rule.Level),
			"query":       query,
			"properties":  scorecardFlattenCustom(rule.Properties, priorRule.Properties, ""),
			"relations":   scorecardFlattenCustom(rule.Relations, priorRule.Relations, scorecardRuleManagedRelation),
		})
		diags.Append(objectDiags...)
		values = append(values, object)
	}
	list, listDiags := types.ListValue(elementType, values)
	diags.Append(listDiags...)
	return list
}

// scorecardIdentityOnlyModel is the state recorded when a scorecard was created but could not be read back: the
// identity only, so Terraform tracks the object and replaces it on the next apply. No plan value is copied into it.
func scorecardIdentityOnlyModel(blueprint, identifier types.String) scorecardModel {
	return scorecardModel{
		Blueprint:  blueprint,
		Identifier: identifier,
		Title:      types.StringNull(),
		Rules:      types.ListNull(types.ObjectType{AttrTypes: scorecardRuleAttrTypes()}),
		Filter:     types.ObjectNull(scorecardQueryAttrTypes()),
		Levels:     types.ListNull(types.ObjectType{AttrTypes: scorecardLevelAttrTypes()}),
		Properties: jsontypes.NewNormalizedNull(),
		Relations:  jsontypes.NewNormalizedNull(),
		CreatedAt:  timetypes.NewRFC3339Null(),
		CreatedBy:  types.StringNull(),
		UpdatedAt:  timetypes.NewRFC3339Null(),
		UpdatedBy:  types.StringNull(),
	}
}
