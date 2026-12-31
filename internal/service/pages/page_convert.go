// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"strings"

	timetypes "github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// pageServerMetadataKeys are the keys Port adds to stored widgets and presets.
// They are ignored when comparing a configured object only where the configured
// object (at the same nesting) does not contain them.
var pageServerMetadataKeys = map[string]bool{"id": true, "createdAt": true, "createdBy": true, "updatedAt": true, "updatedBy": true}

// flattenPage maps a GET response onto the resource model. Every non-placement
// field is read from the server on create, read, update and import, so the four
// paths agree. Placement (sidebar, parent, after) is held only when configured.
func flattenPage(ctx context.Context, data map[string]any, prior pageModel) (pageModel, diag.Diagnostics) {
	return flattenPageValues(ctx, data, prior, false)
}

func flattenPageDataSource(ctx context.Context, data map[string]any, prior pageModel) (pageModel, diag.Diagnostics) {
	return flattenPageValues(ctx, data, prior, true)
}

func flattenPageValues(ctx context.Context, data map[string]any, prior pageModel, includePlacement bool) (pageModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	result := prior
	result.Identifier = pageFlattenString(data, "identifier", &diags)
	result.ID = result.Identifier
	result.Type = pageFlattenString(data, "type", &diags)
	if result.Force.IsNull() || result.Force.IsUnknown() {
		result.Force = types.BoolValue(false)
	}
	// managed_fields is never derived from Port: it is copied from the prior
	// state (or plan) and only an apply that claims keys changes it.
	if result.ManagedFields.IsNull() {
		result.ManagedFields = types.ListValueMust(types.StringType, []attr.Value{})
	}
	result.Blueprint = pageFlattenOptionalString(data, "blueprint", prior.Blueprint, &diags)
	result.Title = pageFlattenOptionalString(data, "title", prior.Title, &diags)
	result.Description = pageFlattenOptionalString(data, "description", prior.Description, &diags)
	result.Icon = pageFlattenOptionalString(data, "icon", prior.Icon, &diags)
	result.Sidebar = pageFlattenPlacement(data, "sidebar", prior.Sidebar, includePlacement, &diags)
	result.Parent = pageFlattenPlacement(data, "parent", prior.Parent, includePlacement, &diags)
	result.After = pageFlattenPlacement(data, "after", prior.After, includePlacement, &diags)
	result.Locked = pageFlattenBool(data, "locked", &diags)
	result.Protected = pageFlattenBool(data, "protected", &diags)
	result.RequiredQueryParams = pageFlattenList(ctx, data, "requiredQueryParams", prior.RequiredQueryParams, false, &diags)
	result.Widgets = pageFlattenList(ctx, data, "widgets", prior.Widgets, true, &diags)
	result.PageFilters = pageFlattenList(ctx, data, "pageFilters", prior.PageFilters, true, &diags)
	result.PageFilterPresets = pageFlattenList(ctx, data, "pageFilterPresets", prior.PageFilterPresets, true, &diags)
	result.PageDateFilter = pageFlattenJSON(data, "pageDateFilter", prior.PageDateFilter, &diags)
	result.Visibility = pageFlattenString(data, "visibility", &diags)
	result.ShowInSidebar = pageFlattenBool(data, "showInSidebar", &diags)
	result.Section = pageFlattenString(data, "section", &diags)
	result.Owner = pageFlattenString(data, "owner", &diags)
	result.CreatedBy = pageFlattenString(data, "createdBy", &diags)
	result.UpdatedBy = pageFlattenString(data, "updatedBy", &diags)
	result.CreatedAt = pageFlattenTime(data, "createdAt", &diags)
	result.UpdatedAt = pageFlattenTime(data, "updatedAt", &diags)
	return result, diags
}

func pageFlattenString(data map[string]any, key string, diags *diag.Diagnostics) types.String {
	value, ok := data[key]
	if !ok || value == nil {
		return types.StringNull()
	}
	if s, ok := value.(string); ok {
		return types.StringValue(s)
	}
	diags.AddError("Invalid page response", fmt.Sprintf("%s must be a string, got %T.", key, value))
	return types.StringNull()
}

// A configured empty string is kept when the server omits or empties the key.
func pageFlattenOptionalString(data map[string]any, key string, prior types.String, diags *diag.Diagnostics) types.String {
	result := pageFlattenString(data, key, diags)
	if result.IsNull() && !prior.IsNull() && !prior.IsUnknown() && prior.ValueString() == "" {
		return prior
	}
	return result
}

// Placement is never adopted: it is held only when it was configured (or, for
// the data source, always), because Port may move siblings and parents.
func pageFlattenPlacement(data map[string]any, key string, prior types.String, include bool, diags *diag.Diagnostics) types.String {
	if !include && (prior.IsNull() || prior.IsUnknown()) {
		return types.StringNull()
	}
	return pageFlattenString(data, key, diags)
}

func pageFlattenBool(data map[string]any, key string, diags *diag.Diagnostics) types.Bool {
	value, ok := data[key]
	if !ok || value == nil {
		return types.BoolNull()
	}
	if b, ok := value.(bool); ok {
		return types.BoolValue(b)
	}
	diags.AddError("Invalid page response", fmt.Sprintf("%s must be a boolean, got %T.", key, value))
	return types.BoolNull()
}

func pageFlattenTime(data map[string]any, key string, diags *diag.Diagnostics) timetypes.RFC3339 {
	value := pageFlattenString(data, key, diags)
	if value.IsNull() {
		return timetypes.NewRFC3339Null()
	}
	result, err := timetypes.NewRFC3339Value(value.ValueString())
	if err != nil {
		diags.AddError("Invalid page response", fmt.Sprintf("%s must be an RFC3339 timestamp: %s", key, err))
		return timetypes.NewRFC3339Null()
	}
	return result
}

func pageFlattenJSON(data map[string]any, key string, prior types.String, diags *diag.Diagnostics) types.String {
	value, ok := data[key]
	if !ok || value == nil {
		return types.StringNull()
	}
	object, ok := value.(map[string]any)
	if !ok {
		diags.AddError("Invalid page response", fmt.Sprintf("%s must be an object, got %T.", key, value))
		return types.StringNull()
	}
	if len(object) == 0 && (prior.IsNull() || prior.IsUnknown()) {
		return types.StringNull()
	}
	return pageFlattenJSONValue(key, value, prior, diags)
}

// pageFlattenJSONValue keeps the configured string when the server object equals
// it apart from server-generated metadata the configuration does not contain.
func pageFlattenJSONValue(key string, value any, prior types.String, diags *diag.Diagnostics) types.String {
	encoded, err := json.Marshal(value)
	if err != nil {
		diags.AddError("Invalid page response", fmt.Sprintf("Cannot encode %s: %s", key, err))
		return types.StringNull()
	}
	if !prior.IsNull() && !prior.IsUnknown() {
		old, oldErr := pageDecodeJSONValue(prior.ValueString())
		current, currentErr := pageDecodeJSONValue(string(encoded))
		if oldErr == nil && currentErr == nil && old != nil && pageJSONConfigEqual(old, current) {
			return prior
		}
	}
	return types.StringValue(string(encoded))
}

// pageJSONConfigEqual reports whether the server value equals the configured
// value, ignoring only server metadata keys absent from the configured object.
func pageJSONConfigEqual(config, server any) bool {
	switch left := config.(type) {
	case map[string]any:
		right, ok := server.(map[string]any)
		if !ok {
			return false
		}
		for key := range right {
			if _, configured := left[key]; !configured && !pageServerMetadataKeys[key] {
				return false
			}
		}
		for key, value := range left {
			other, exists := right[key]
			if !exists || !pageJSONConfigEqual(value, other) {
				return false
			}
		}
		return true
	case []any:
		right, ok := server.([]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for i := range left {
			if !pageJSONConfigEqual(left[i], right[i]) {
				return false
			}
		}
		return true
	default:
		return pageJSONEqual(config, server)
	}
}

// pageNestedEqual compares a nested attribute value with the stored one the same
// way flatten does, so a configured value that Port reports with extra metadata
// is not a change.
func pageNestedEqual(before, after attr.Value) bool {
	if before.Equal(after) {
		return true
	}
	switch left := before.(type) {
	case types.String:
		right, ok := after.(types.String)
		return ok && pageJSONStringsEqual(right, left)
	case types.List:
		right, ok := after.(types.List)
		if !ok || left.IsNull() || right.IsNull() || left.IsUnknown() || right.IsUnknown() || len(left.Elements()) != len(right.Elements()) {
			return false
		}
		for i := range left.Elements() {
			a, aok := right.Elements()[i].(types.String)
			b, bok := left.Elements()[i].(types.String)
			if !aok || !bok || !pageJSONStringsEqual(a, b) {
				return false
			}
		}
		return true
	}
	return false
}

func pageJSONStringsEqual(config, stored types.String) bool {
	if config.IsNull() || stored.IsNull() || config.IsUnknown() || stored.IsUnknown() {
		return false
	}
	want, err := pageDecodeJSONValue(config.ValueString())
	if err != nil {
		return false
	}
	got, err := pageDecodeJSONValue(stored.ValueString())
	return err == nil && pageJSONConfigEqual(want, got)
}

// Compare JSON numbers without converting them to float64, preserving large
// integers and treating equivalent representations as equal.
func pageJSONEqual(a, b any) bool {
	switch left := a.(type) {
	case json.Number:
		right, ok := b.(json.Number)
		if !ok {
			return false
		}
		x, xok := new(big.Rat).SetString(string(left))
		y, yok := new(big.Rat).SetString(string(right))
		return xok && yok && x.Cmp(y) == 0
	case []any:
		right, ok := b.([]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for i := range left {
			if !pageJSONEqual(left[i], right[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		right, ok := b.(map[string]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for key, value := range left {
			other, exists := right[key]
			if !exists || !pageJSONEqual(value, other) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

func pageDecodeJSONValue(input string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing JSON")
	}
	return value, nil
}

func pageFlattenList(ctx context.Context, data map[string]any, key string, prior types.List, objects bool, diags *diag.Diagnostics) types.List {
	unconfigured := prior.IsNull() || prior.IsUnknown()
	value, ok := data[key]
	if !ok || value == nil {
		// A configured empty list is kept when the server omits it.
		if !unconfigured && len(prior.Elements()) == 0 {
			return prior
		}
		return types.ListNull(types.StringType)
	}
	items, ok := value.([]any)
	if !ok {
		diags.AddError("Invalid page response", fmt.Sprintf("%s must be an array, got %T.", key, value))
		return types.ListNull(types.StringType)
	}
	if len(items) == 0 {
		if unconfigured {
			return types.ListNull(types.StringType)
		}
		if len(prior.Elements()) == 0 {
			return prior
		}
	}
	result := make([]types.String, 0, len(items))
	for i, item := range items {
		if objects {
			old := types.StringNull()
			if !unconfigured && i < len(prior.Elements()) {
				if s, ok := prior.Elements()[i].(types.String); ok {
					old = s
				}
			}
			result = append(result, pageFlattenJSONValue(fmt.Sprintf("%s[%d]", key, i), item, old, diags))
		} else if s, ok := item.(string); ok {
			result = append(result, types.StringValue(s))
		} else {
			diags.AddError("Invalid page response", fmt.Sprintf("%s[%d] must be a string, got %T.", key, i, item))
			return types.ListNull(types.StringType)
		}
	}
	list, listDiags := types.ListValueFrom(ctx, types.StringType, result)
	diags.Append(listDiags...)
	return list
}

// expandPage emits configured request keys only; it never includes provider-only
// force or response-only fields, and does not infer a PATCH or a safe clearing.
func expandPage(ctx context.Context, model pageModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := make(map[string]any)
	for key, value := range map[string]types.String{
		"identifier": model.Identifier, "type": model.Type, "blueprint": model.Blueprint,
		"title": model.Title, "description": model.Description, "icon": model.Icon,
		"sidebar": model.Sidebar, "parent": model.Parent, "after": model.After,
		"visibility": model.Visibility, "section": model.Section,
	} {
		if !value.IsNull() && !value.IsUnknown() {
			body[key] = value.ValueString()
		}
	}
	for key, value := range map[string]types.Bool{"locked": model.Locked, "showInSidebar": model.ShowInSidebar} {
		if !value.IsNull() && !value.IsUnknown() {
			body[key] = value.ValueBool()
		}
	}
	for key, item := range map[string]struct {
		value types.List
		json  bool
	}{
		"requiredQueryParams": {model.RequiredQueryParams, false},
		"widgets":             {model.Widgets, true},
		"pageFilters":         {model.PageFilters, true},
		"pageFilterPresets":   {model.PageFilterPresets, true},
	} {
		if item.value.IsNull() || item.value.IsUnknown() {
			continue
		}
		var values []types.String
		diags.Append(item.value.ElementsAs(ctx, &values, false)...)
		items := make([]any, 0, len(values))
		for i, value := range values {
			if value.IsNull() || value.IsUnknown() {
				diags.AddError("Invalid page configuration", fmt.Sprintf("%s[%d] must be a known non-null string.", key, i))
				continue
			}
			if item.json {
				decoded, err := pageDecodeJSONValue(value.ValueString())
				object, ok := decoded.(map[string]any)
				if err != nil || !ok || object == nil {
					diags.AddError("Invalid page configuration", fmt.Sprintf("%s[%d] must be a JSON object.", key, i))
					continue
				}
				items = append(items, object)
			} else {
				items = append(items, value.ValueString())
			}
		}
		body[key] = items
	}
	if !model.PageDateFilter.IsNull() && !model.PageDateFilter.IsUnknown() {
		decoded, err := pageDecodeJSONValue(model.PageDateFilter.ValueString())
		object, ok := decoded.(map[string]any)
		if err != nil || !ok || object == nil {
			diags.AddError("Invalid page configuration", "page_date_filter must be a JSON object.")
		} else {
			body["pageDateFilter"] = object
		}
	}
	return body, diags
}
