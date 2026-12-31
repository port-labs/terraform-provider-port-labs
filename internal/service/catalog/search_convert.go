// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// searchModel is the configuration and the state of the port_search data source.
type searchModel struct {
	Combinator                  types.String         `tfsdk:"combinator"`
	Rules                       jsontypes.Normalized `tfsdk:"rules"`
	Include                     types.List           `tfsdk:"include"`
	Exclude                     types.List           `tfsdk:"exclude"`
	ExcludeCalculatedProperties types.Bool           `tfsdk:"exclude_calculated_properties"`
	AttachTitleToRelation       types.Bool           `tfsdk:"attach_title_to_relation"`
	MatchingBlueprints          types.List           `tfsdk:"matching_blueprints"`
	Entities                    types.List           `tfsdk:"entities"`
}

// searchEntityModel is one element of entities.
type searchEntityModel struct {
	Identifier types.String         `tfsdk:"identifier"`
	Blueprint  types.String         `tfsdk:"blueprint"`
	Title      types.String         `tfsdk:"title"`
	Icon       types.String         `tfsdk:"icon"`
	Teams      types.Set            `tfsdk:"teams"`
	Properties jsontypes.Normalized `tfsdk:"properties"`
	Relations  jsontypes.Normalized `tfsdk:"relations"`
}

// searchResult is the flattened response: the two computed attributes.
type searchResult struct {
	Entities           types.List
	MatchingBlueprints types.List
}

func searchEntityAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"identifier": types.StringType,
		"blueprint":  types.StringType,
		"title":      types.StringType,
		"icon":       types.StringType,
		"teams":      types.SetType{ElemType: types.StringType},
		"properties": jsontypes.NormalizedType{},
		"relations":  jsontypes.NormalizedType{},
	}
}

func searchEntityObjectType() types.ObjectType {
	return types.ObjectType{AttrTypes: searchEntityAttrTypes()}
}

// searchRequestFromModel builds the API request from the configuration.
func searchRequestFromModel(ctx context.Context, model searchModel) (portclient.SearchEntitiesRequest, diag.Diagnostics) {
	var diags diag.Diagnostics
	req := portclient.SearchEntitiesRequest{
		Combinator: model.Combinator.ValueString(),
		Rules:      json.RawMessage(model.Rules.ValueString()),
	}
	if !model.Include.IsNull() && !model.Include.IsUnknown() {
		diags.Append(model.Include.ElementsAs(ctx, &req.Include, false)...)
	}
	if !model.Exclude.IsNull() && !model.Exclude.IsUnknown() {
		diags.Append(model.Exclude.ElementsAs(ctx, &req.Exclude, false)...)
	}
	if !model.ExcludeCalculatedProperties.IsNull() && !model.ExcludeCalculatedProperties.IsUnknown() {
		value := model.ExcludeCalculatedProperties.ValueBool()
		req.ExcludeCalculatedProperties = &value
	}
	if !model.AttachTitleToRelation.IsNull() && !model.AttachTitleToRelation.IsUnknown() {
		value := model.AttachTitleToRelation.ValueBool()
		req.AttachTitleToRelation = &value
	}
	return req, diags
}

// searchSortableEntity keeps the sort keys next to the flattened entity.
type searchSortableEntity struct {
	model      searchEntityModel
	blueprint  *string
	identifier *string
}

// flattenSearchResponse is the one place that turns a search response into state. Read and every unit test use it.
// A response that is not a complete success (ok is not true, no entities, a failed blueprint) is an error.
func flattenSearchResponse(ctx context.Context, resp *portclient.SearchEntitiesResponse) (searchResult, diag.Diagnostics) {
	var diags diag.Diagnostics
	if resp == nil {
		diags.AddError("Unexpected search response", "Port returned no search result.")
		return searchResult{}, diags
	}
	if !resp.OK {
		diags.AddError("Unexpected search response", searchWithTrace("Port did not answer the search with ok = true.", resp.TraceID))
		return searchResult{}, diags
	}
	if resp.Entities == nil {
		diags.AddError("Unexpected search response", searchWithTrace("The search response has no entities list.", resp.TraceID))
		return searchResult{}, diags
	}
	if len(resp.FailedBlueprints) != 0 {
		diags.AddError(
			"Search failed for some blueprints",
			searchWithTrace(fmt.Sprintf("Port could not search these blueprints: %s. Fix the blueprints or narrow rules so they are not searched.",
				strings.Join(resp.FailedBlueprints, ", ")), resp.TraceID),
		)
		return searchResult{}, diags
	}

	sortable := make([]searchSortableEntity, 0, len(*resp.Entities))
	for i, entity := range *resp.Entities {
		item, err := flattenSearchEntity(entity)
		if err != nil {
			diags.AddError("Unexpected search response", searchWithTrace(fmt.Sprintf("Entity %d of the result: %s.", i, err), resp.TraceID))
			return searchResult{}, diags
		}
		sortable = append(sortable, item)
	}
	sort.SliceStable(sortable, func(a, b int) bool {
		if c := searchCompareOptional(sortable[a].blueprint, sortable[b].blueprint); c != 0 {
			return c < 0
		}
		return searchCompareOptional(sortable[a].identifier, sortable[b].identifier) < 0
	})
	models := make([]searchEntityModel, 0, len(sortable))
	for _, item := range sortable {
		models = append(models, item.model)
	}

	entities, entityDiags := types.ListValueFrom(ctx, searchEntityObjectType(), models)
	diags.Append(entityDiags...)

	blueprints := append([]string{}, resp.MatchingBlueprints...)
	sort.Strings(blueprints)
	matching, matchingDiags := types.ListValueFrom(ctx, types.StringType, blueprints)
	diags.Append(matchingDiags...)

	return searchResult{Entities: entities, MatchingBlueprints: matching}, diags
}

func searchWithTrace(message, traceID string) string {
	if traceID == "" {
		return message
	}
	return message + " (trace_id=" + traceID + ")"
}

// searchCompareOptional orders absent values before present ones.
func searchCompareOptional(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return strings.Compare(*a, *b)
}

func flattenSearchEntity(entity portclient.SearchEntity) (searchSortableEntity, error) {
	var out searchSortableEntity

	identifier, err := searchOptionalString(entity.Identifier, "identifier")
	if err != nil {
		return out, err
	}
	blueprint, err := searchOptionalString(entity.Blueprint, "blueprint")
	if err != nil {
		return out, err
	}
	title, err := searchOptionalString(entity.Title, "title")
	if err != nil {
		return out, err
	}
	icon, err := searchOptionalString(entity.Icon, "icon")
	if err != nil {
		return out, err
	}
	teams, err := searchTeams(entity.Team)
	if err != nil {
		return out, err
	}
	properties, err := searchCanonicalObject(entity.Properties, "properties")
	if err != nil {
		return out, err
	}
	relations, err := searchCanonicalObject(entity.Relations, "relations")
	if err != nil {
		return out, err
	}

	out.identifier = identifier
	out.blueprint = blueprint
	out.model = searchEntityModel{
		Identifier: searchNullableString(identifier),
		Blueprint:  searchNullableString(blueprint),
		Title:      searchNullableString(title),
		Icon:       searchNullableString(icon),
		Teams:      teams,
		Properties: properties,
		Relations:  relations,
	}
	return out, nil
}

func searchNullableString(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

func searchIsAbsent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// searchOptionalString reads a string field; absent and null are nil, an empty string is kept.
func searchOptionalString(raw json.RawMessage, field string) (*string, error) {
	if searchIsAbsent(raw) {
		return nil, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("%s is not a string", field)
	}
	return &value, nil
}

// searchTeams reads team: a string, an array of strings, or a union source slice (a one-key object whose value is
// an array of strings or null, returned for blueprints with ownership.union, whatever the key is called). The result is a sorted, de-duplicated
// set; absent, null, an empty array and a null or empty slice are null. The input-only search-query forms and every
// other shape are errors.
func searchTeams(raw json.RawMessage) (types.Set, error) {
	null := types.SetNull(types.StringType)
	if searchIsAbsent(raw) {
		return null, nil
	}
	var names []string
	switch bytes.TrimSpace(raw)[0] {
	case '"':
		var single string
		if err := json.Unmarshal(raw, &single); err != nil {
			return null, errSearchTeamShape
		}
		names = []string{single}
	case '[':
		var err error
		if names, err = searchTeamNames(raw); err != nil {
			return null, err
		}
	case '{':
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err != nil {
			return null, errSearchTeamShape
		}
		if searchIsSearchQuery(object) {
			return null, errSearchTeamQuery
		}
		if len(object) != 1 {
			return null, errSearchTeamShape
		}
		for _, slice := range object {
			if searchIsAbsent(slice) {
				return null, nil
			}
			if bytes.TrimSpace(slice)[0] == '{' {
				var inner map[string]json.RawMessage
				if err := json.Unmarshal(slice, &inner); err == nil && searchIsSearchQuery(inner) {
					return null, errSearchTeamQuery
				}
				return null, errSearchTeamShape
			}
			if bytes.TrimSpace(slice)[0] != '[' {
				return null, errSearchTeamShape
			}
			var err error
			if names, err = searchTeamNames(slice); err != nil {
				return null, err
			}
		}
	default:
		return null, errSearchTeamShape
	}
	if len(names) == 0 {
		return null, nil
	}
	sort.Strings(names)
	names = slices.Compact(names)
	elements := make([]attr.Value, 0, len(names))
	for _, name := range names {
		elements = append(elements, types.StringValue(name))
	}
	set, diags := types.SetValue(types.StringType, elements)
	if diags.HasError() {
		return null, errors.New("building team set")
	}
	return set, nil
}

var (
	errSearchTeamShape = errors.New("team has an unexpected shape: it is not a string, an array of strings or a union source slice of team identifiers")
	errSearchTeamQuery = errors.New("team is a search query, not team identifiers; set exclude = [\"team\"] to skip the field")
)

// searchIsSearchQuery reports whether an object is the input-only search-query form (the "Additional query" form,
// which requires both the combinator and the rules key). One key alone can be a union source slice named like it.
func searchIsSearchQuery(object map[string]json.RawMessage) bool {
	_, combinator := object["combinator"]
	_, rules := object["rules"]
	return combinator && rules
}

// searchTeamNames decodes an array whose elements must all be strings; null and other kinds are errors.
func searchTeamNames(raw json.RawMessage) ([]string, error) {
	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil {
		return nil, errSearchTeamShape
	}
	names := make([]string, 0, len(elements))
	for _, element := range elements {
		trimmed := bytes.TrimSpace(element)
		if len(trimmed) == 0 || trimmed[0] != '"' {
			return nil, errSearchTeamShape
		}
		var name string
		if err := json.Unmarshal(trimmed, &name); err != nil {
			return nil, errSearchTeamShape
		}
		names = append(names, name)
	}
	return names, nil
}

// searchCanonicalObject returns the JSON object with its null-valued keys dropped, keys sorted at every level,
// numbers kept as Port wrote them and no HTML escaping. Absent and null are null; an object left with no keys is
// "{}"; an empty array or an empty object inside a value is data and stays.
func searchCanonicalObject(raw json.RawMessage, field string) (jsontypes.Normalized, error) {
	if searchIsAbsent(raw) {
		return jsontypes.NewNormalizedNull(), nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return jsontypes.NewNormalizedNull(), fmt.Errorf("%s is not valid JSON", field)
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return jsontypes.NewNormalizedNull(), fmt.Errorf("%s is not a JSON object", field)
	}
	for key, value := range object {
		if value == nil {
			delete(object, key)
		}
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(object); err != nil {
		return jsontypes.NewNormalizedNull(), fmt.Errorf("encoding %s: %w", field, err)
	}
	return jsontypes.NewNormalizedValue(strings.TrimSuffix(buf.String(), "\n")), nil
}
