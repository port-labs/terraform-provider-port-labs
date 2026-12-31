// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// ---- flatten: the one response -> state path ----

func aggregationPropertiesOptionalString(value *string) types.String {
	if value == nil || *value == "" {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func aggregationPropertiesNonEmptyString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

// aggregationPropertiesCanonicalJSON returns the compact form of a JSON document with object keys sorted, the
// form Terraform's jsonencode writes, so a configuration written with jsonencode equals what is read back.
func aggregationPropertiesCanonicalJSON(raw []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return "", err
	}
	out, err := json.Marshal(decoded)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// aggregationPropertiesFlattenProperty maps one stored aggregation property to its state object. The
// response-only `type` never reaches state; absent optional fields become a known null. A
// calculationSpec outside the five supported methods is an error naming it.
func aggregationPropertiesFlattenProperty(property portclient.AggregationProperty) (types.Object, error) {
	method, err := aggregationPropertiesFlattenMethod(property.CalculationSpec)
	if err != nil {
		return types.ObjectNull(aggregationPropertiesPropertyType().AttrTypes), err
	}

	query := jsontypes.NewNormalizedNull()
	if trimmed := strings.TrimSpace(string(property.Query)); trimmed != "" && trimmed != "null" {
		canonical, canonErr := aggregationPropertiesCanonicalJSON(property.Query)
		if canonErr != nil {
			return types.ObjectNull(aggregationPropertiesPropertyType().AttrTypes), fmt.Errorf("decoding query: %w", canonErr)
		}
		query = jsontypes.NewNormalizedValue(canonical)
	}

	pathFilter := types.ListNull(aggregationPropertiesPathFilterType())
	if len(property.PathFilter) > 0 {
		elements := make([]attr.Value, 0, len(property.PathFilter))
		for _, entry := range property.PathFilter {
			path := make([]attr.Value, 0, len(entry.Path))
			for _, step := range entry.Path {
				path = append(path, types.StringValue(step))
			}
			pathValue, diags := types.ListValue(types.StringType, path)
			if diags.HasError() {
				return types.ObjectNull(aggregationPropertiesPropertyType().AttrTypes), diagsError(diags)
			}
			object, diags := types.ObjectValue(aggregationPropertiesPathFilterType().AttrTypes, map[string]attr.Value{
				"path":           pathValue,
				"from_blueprint": aggregationPropertiesOptionalString(entry.FromBlueprint),
			})
			if diags.HasError() {
				return types.ObjectNull(aggregationPropertiesPropertyType().AttrTypes), diagsError(diags)
			}
			elements = append(elements, object)
		}
		list, diags := types.ListValue(aggregationPropertiesPathFilterType(), elements)
		if diags.HasError() {
			return types.ObjectNull(aggregationPropertiesPropertyType().AttrTypes), diagsError(diags)
		}
		pathFilter = list
	}

	object, diags := types.ObjectValue(aggregationPropertiesPropertyType().AttrTypes, map[string]attr.Value{
		"title":       aggregationPropertiesNonEmptyString(property.Title),
		"icon":        aggregationPropertiesOptionalString(property.Icon),
		"description": aggregationPropertiesOptionalString(property.Description),
		"target":      types.StringValue(property.Target),
		"query":       query,
		"path_filter": pathFilter,
		"method":      method,
	})
	if diags.HasError() {
		return types.ObjectNull(aggregationPropertiesPropertyType().AttrTypes), diagsError(diags)
	}
	return object, nil
}

func diagsError(diags diag.Diagnostics) error {
	var messages []string
	for _, d := range diags.Errors() {
		messages = append(messages, d.Summary()+": "+d.Detail())
	}
	return errors.New(strings.Join(messages, "; "))
}

func aggregationPropertiesFlattenMethod(spec portclient.AggregationCalculationSpec) (types.Object, error) {
	null := map[string]attr.Value{
		"count_entities":        types.BoolNull(),
		"count_distinct":        types.ObjectNull(aggregationPropertiesCountDistinctType().AttrTypes),
		"average_entities":      types.ObjectNull(aggregationPropertiesAverageEntitiesType().AttrTypes),
		"average_by_property":   types.ObjectNull(aggregationPropertiesAverageByPropertyType().AttrTypes),
		"aggregate_by_property": types.ObjectNull(aggregationPropertiesAggregateByPropertyType().AttrTypes),
	}
	var diags diag.Diagnostics
	switch {
	case spec.Func == "count" && spec.CalculationBy == "entities":
		null["count_entities"] = types.BoolValue(true)
	case spec.Func == "countDistinct" && spec.CalculationBy == "entities":
		null["count_distinct"], diags = types.ObjectValue(aggregationPropertiesCountDistinctType().AttrTypes, map[string]attr.Value{
			"property": aggregationPropertiesNonEmptyString(spec.Property),
		})
	case spec.Func == "average" && spec.CalculationBy == "entities":
		null["average_entities"], diags = types.ObjectValue(aggregationPropertiesAverageEntitiesType().AttrTypes, map[string]attr.Value{
			"average_of":      aggregationPropertiesNonEmptyString(spec.AverageOf),
			"measure_time_by": aggregationPropertiesNonEmptyString(spec.MeasureTimeBy),
		})
	case spec.Func == "average" && spec.CalculationBy == "property":
		null["average_by_property"], diags = types.ObjectValue(aggregationPropertiesAverageByPropertyType().AttrTypes, map[string]attr.Value{
			"property":        aggregationPropertiesNonEmptyString(spec.Property),
			"average_of":      aggregationPropertiesNonEmptyString(spec.AverageOf),
			"measure_time_by": aggregationPropertiesNonEmptyString(spec.MeasureTimeBy),
		})
	case (spec.Func == "sum" || spec.Func == "min" || spec.Func == "max" || spec.Func == "median") && spec.CalculationBy == "property":
		null["aggregate_by_property"], diags = types.ObjectValue(aggregationPropertiesAggregateByPropertyType().AttrTypes, map[string]attr.Value{
			"func":     types.StringValue(spec.Func),
			"property": aggregationPropertiesNonEmptyString(spec.Property),
		})
	default:
		return types.ObjectNull(aggregationPropertiesMethodType().AttrTypes),
			fmt.Errorf("unsupported calculationSpec func=%q, calculationBy=%q", spec.Func, spec.CalculationBy)
	}
	if diags.HasError() {
		return types.ObjectNull(aggregationPropertiesMethodType().AttrTypes), diagsError(diags)
	}
	object, diags := types.ObjectValue(aggregationPropertiesMethodType().AttrTypes, null)
	if diags.HasError() {
		return types.ObjectNull(aggregationPropertiesMethodType().AttrTypes), diagsError(diags)
	}
	return object, nil
}

// aggregationPropertiesFlattenKeys flattens the named keys of a stored blueprint into the properties map.
// Keys missing from stored are skipped (the caller decides what that means). With strict set, a key that
// cannot be flattened is an error; without it the key is skipped with a warning, which is how an imported
// blueprint with an unsupported key about which the configuration says nothing is read.
func aggregationPropertiesFlattenKeys(blueprint string, stored map[string]portclient.AggregationProperty, keys []string, strict bool) (types.Map, diag.Diagnostics) {
	var diags diag.Diagnostics
	elements := map[string]attr.Value{}
	for _, key := range keys {
		property, ok := stored[key]
		if !ok {
			continue
		}
		object, err := aggregationPropertiesFlattenProperty(property)
		if err != nil {
			if strict {
				diags.AddError("Reading aggregation properties", fmt.Sprintf("blueprint %q, key %q: %s", blueprint, key, err))
			} else {
				diags.AddWarning("Aggregation property skipped", fmt.Sprintf("blueprint %q, key %q: %s. The key is not managed by this provider and is left alone.", blueprint, key, err))
			}
			continue
		}
		elements[key] = object
	}
	if diags.HasError() {
		return types.MapNull(aggregationPropertiesPropertyType()), diags
	}
	value, mapDiags := types.MapValue(aggregationPropertiesPropertyType(), elements)
	diags.Append(mapDiags...)
	return value, diags
}

func aggregationPropertiesStoredKeys(stored map[string]portclient.AggregationProperty) []string {
	keys := make([]string, 0, len(stored))
	for key := range stored {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ---- expand: configuration -> request ----

type aggregationPropertiesStringValue interface {
	IsNull() bool
	IsUnknown() bool
	ValueString() string
}

// aggregationPropertiesString returns the value and whether it is known and non-null.
func aggregationPropertiesString(attrs map[string]attr.Value, name string) (string, bool) {
	value, ok := attrs[name].(aggregationPropertiesStringValue)
	if !ok || value.IsNull() || value.IsUnknown() {
		return "", false
	}
	return value.ValueString(), true
}

func aggregationPropertiesOptionalPointer(attrs map[string]attr.Value, name string) *string {
	if value, ok := aggregationPropertiesString(attrs, name); ok {
		return &value
	}
	return nil
}

func aggregationPropertiesObjectAttr(attrs map[string]attr.Value, name string) (map[string]attr.Value, bool) {
	object, ok := attrs[name].(types.Object)
	if !ok || object.IsNull() || object.IsUnknown() {
		return nil, false
	}
	return object.Attributes(), true
}

// aggregationPropertiesExpandProperty builds the whole wire object from a configuration element: title,
// target and calculationSpec are always set; every other field only when configured. measureTimeBy is sent
// only when configured: an unknown or null value is left for Port to choose.
func aggregationPropertiesExpandProperty(object types.Object) (portclient.AggregationProperty, error) {
	var property portclient.AggregationProperty
	if object.IsNull() || object.IsUnknown() {
		return property, errors.New("the property is not known")
	}
	attrs := object.Attributes()
	property.Title, _ = aggregationPropertiesString(attrs, "title")
	property.Target, _ = aggregationPropertiesString(attrs, "target")
	property.Icon = aggregationPropertiesOptionalPointer(attrs, "icon")
	property.Description = aggregationPropertiesOptionalPointer(attrs, "description")

	if query, ok := aggregationPropertiesString(attrs, "query"); ok {
		property.Query = json.RawMessage(query)
	}
	if list, ok := attrs["path_filter"].(types.List); ok && !list.IsNull() && !list.IsUnknown() {
		for _, element := range list.Elements() {
			entry, ok := element.(types.Object)
			if !ok || entry.IsNull() || entry.IsUnknown() {
				return property, errors.New("path_filter is not known")
			}
			entryAttrs := entry.Attributes()
			filter := portclient.AggregationPathFilter{FromBlueprint: aggregationPropertiesOptionalPointer(entryAttrs, "from_blueprint")}
			pathList, ok := entryAttrs["path"].(types.List)
			if !ok || pathList.IsNull() || pathList.IsUnknown() {
				return property, errors.New("path_filter.path is not known")
			}
			for _, step := range pathList.Elements() {
				value, ok := step.(types.String)
				if !ok || value.IsNull() || value.IsUnknown() {
					return property, errors.New("path_filter.path is not known")
				}
				filter.Path = append(filter.Path, value.ValueString())
			}
			property.PathFilter = append(property.PathFilter, filter)
		}
	}

	methodAttrs, ok := aggregationPropertiesObjectAttr(attrs, "method")
	if !ok {
		return property, errors.New("method is not known")
	}
	spec, err := aggregationPropertiesExpandMethod(methodAttrs)
	if err != nil {
		return property, err
	}
	property.CalculationSpec = spec
	return property, nil
}

func aggregationPropertiesExpandMethod(attrs map[string]attr.Value) (portclient.AggregationCalculationSpec, error) {
	if count, ok := attrs["count_entities"].(types.Bool); ok && !count.IsNull() && !count.IsUnknown() && count.ValueBool() {
		return portclient.AggregationCalculationSpec{Func: "count", CalculationBy: "entities"}, nil
	}
	if variant, ok := aggregationPropertiesObjectAttr(attrs, "count_distinct"); ok {
		property, _ := aggregationPropertiesString(variant, "property")
		return portclient.AggregationCalculationSpec{Func: "countDistinct", CalculationBy: "entities", Property: property}, nil
	}
	if variant, ok := aggregationPropertiesObjectAttr(attrs, "average_entities"); ok {
		averageOf, _ := aggregationPropertiesString(variant, "average_of")
		measure, _ := aggregationPropertiesString(variant, "measure_time_by")
		return portclient.AggregationCalculationSpec{Func: "average", CalculationBy: "entities", AverageOf: averageOf, MeasureTimeBy: measure}, nil
	}
	if variant, ok := aggregationPropertiesObjectAttr(attrs, "average_by_property"); ok {
		property, _ := aggregationPropertiesString(variant, "property")
		averageOf, _ := aggregationPropertiesString(variant, "average_of")
		measure, _ := aggregationPropertiesString(variant, "measure_time_by")
		return portclient.AggregationCalculationSpec{Func: "average", CalculationBy: "property", Property: property, AverageOf: averageOf, MeasureTimeBy: measure}, nil
	}
	if variant, ok := aggregationPropertiesObjectAttr(attrs, "aggregate_by_property"); ok {
		function, _ := aggregationPropertiesString(variant, "func")
		property, _ := aggregationPropertiesString(variant, "property")
		return portclient.AggregationCalculationSpec{Func: function, CalculationBy: "property", Property: property}, nil
	}
	return portclient.AggregationCalculationSpec{}, errors.New("no method is set")
}

// aggregationPropertiesExpandMap expands every element of a configuration map. The elements are the
// configuration, so measureTimeBy is present only when the user set it.
func aggregationPropertiesExpandMap(properties types.Map) (map[string]portclient.AggregationProperty, error) {
	if properties.IsNull() || properties.IsUnknown() {
		return nil, errors.New("properties is not known")
	}
	out := map[string]portclient.AggregationProperty{}
	for key, element := range properties.Elements() {
		object, ok := element.(types.Object)
		if !ok {
			return nil, fmt.Errorf("properties[%q] is not an object", key)
		}
		property, err := aggregationPropertiesExpandProperty(object)
		if err != nil {
			return nil, fmt.Errorf("properties[%q]: %w", key, err)
		}
		out[key] = property
	}
	return out, nil
}

// ---- delta: what to send ----

// aggregationPropertiesWireMap is the canonical JSON form of a property, as a generic map, so two properties
// compare by content.
func aggregationPropertiesWireMap(property portclient.AggregationProperty) map[string]any {
	raw, err := json.Marshal(property)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

// aggregationPropertiesStripMeasure drops calculationSpec.measureTimeBy from old when new does not set it: it is
// filled by Port, and the user not setting it means it is not compared and not removed.
func aggregationPropertiesStripMeasure(old, updated map[string]any) {
	oldSpec, ok := old["calculationSpec"].(map[string]any)
	if !ok {
		return
	}
	newSpec, _ := updated["calculationSpec"].(map[string]any)
	if _, set := newSpec["measureTimeBy"]; !set {
		delete(oldSpec, "measureTimeBy")
	}
}

// aggregationPropertiesRemovalPaths lists the JSON paths present in old and absent in updated, recursing
// through objects and through arrays element by element. A deep merge cannot remove them, so a key whose update
// has a removal path is replaced in two writes.
func aggregationPropertiesRemovalPaths(old, updated any, prefix string) []string {
	var out []string
	switch o := old.(type) {
	case map[string]any:
		n, _ := updated.(map[string]any)
		for key, oldValue := range o {
			next := key
			if prefix != "" {
				next = prefix + "." + key
			}
			newValue, ok := n[key]
			if !ok {
				out = append(out, next)
				continue
			}
			out = append(out, aggregationPropertiesRemovalPaths(oldValue, newValue, next)...)
		}
	case []any:
		n, _ := updated.([]any)
		for index, oldValue := range o {
			next := fmt.Sprintf("%s[%d]", prefix, index)
			if index >= len(n) {
				out = append(out, next)
				continue
			}
			out = append(out, aggregationPropertiesRemovalPaths(oldValue, n[index], next)...)
		}
	}
	sort.Strings(out)
	return out
}

// aggregationPropertiesDiff compares the stored form of a key (old) with the form to write (updated).
func aggregationPropertiesDiff(old, updated portclient.AggregationProperty) (changed bool, removal []string) {
	oldMap, newMap := aggregationPropertiesWireMap(old), aggregationPropertiesWireMap(updated)
	aggregationPropertiesStripMeasure(oldMap, newMap)
	return !reflect.DeepEqual(oldMap, newMap), aggregationPropertiesRemovalPaths(oldMap, newMap, "")
}

type aggregationPropertiesStep map[string]*portclient.AggregationProperty

// aggregationPropertiesBuildSteps turns the keys to set and to remove into the PATCH bodies. Without a removal
// path it is one body. When a key that exists today loses a field, that key is first removed and then set whole
// : the result holds exactly the configured fields whether Port merges deeply or replaces. existing maps a
// key to the form stored today, for the keys to set that exist.
func aggregationPropertiesBuildSteps(set map[string]portclient.AggregationProperty, existing map[string]portclient.AggregationProperty, remove []string) []aggregationPropertiesStep {
	var replace []string
	for key, updated := range set {
		old, ok := existing[key]
		if !ok {
			continue
		}
		if _, removal := aggregationPropertiesDiff(old, updated); len(removal) > 0 {
			replace = append(replace, key)
		}
	}
	sort.Strings(replace)

	final := aggregationPropertiesStep{}
	for key, value := range set {
		final[key] = &value
	}
	for _, key := range remove {
		final[key] = nil
	}
	var steps []aggregationPropertiesStep
	if len(replace) > 0 {
		first := aggregationPropertiesStep{}
		for _, key := range replace {
			first[key] = nil
		}
		steps = append(steps, first)
	}
	if len(final) > 0 {
		steps = append(steps, final)
	}
	return steps
}

// aggregationPropertiesStepApplied reports whether stored shows the effect of the step: every key it set holds
// the sent fields and every key it removed is absent.
func aggregationPropertiesStepApplied(step aggregationPropertiesStep, stored map[string]portclient.AggregationProperty) bool {
	for key, sent := range step {
		current, present := stored[key]
		if sent == nil {
			if present {
				return false
			}
			continue
		}
		if !present {
			return false
		}
		if changed, removal := aggregationPropertiesDiff(current, *sent); changed || len(removal) > 0 {
			return false
		}
	}
	return true
}

func aggregationPropertiesKeys(value map[string]portclient.AggregationProperty) []string {
	return aggregationPropertiesStoredKeys(value)
}

// ---- errors ----

func aggregationPropertiesAPIError(err error) (*portclient.AggregationPropertiesAPIError, bool) {
	var apiErr *portclient.AggregationPropertiesAPIError
	return apiErr, errors.As(err, &apiErr)
}

func aggregationPropertiesSummary(action, blueprint string) string {
	return fmt.Sprintf("%s port_aggregation_properties (%s)", action, blueprint)
}

// aggregationPropertiesWriteDiagnostics maps a failed write to diagnostics. A 404 names the blueprint; a 400 or
// 422 whose message names one of the configured keys names that key; everything else is resource level. Every
// diagnostic carries Port's message and trace id.
func aggregationPropertiesWriteDiagnostics(diags *diag.Diagnostics, summary string, err error, keys []string) {
	apiErr, ok := aggregationPropertiesAPIError(err)
	if !ok {
		diags.AddError(summary, err.Error())
		return
	}
	switch apiErr.StatusCode {
	case http.StatusNotFound:
		diags.AddAttributeError(path.Root("blueprint"), summary, apiErr.Error())
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		sorted := append([]string{}, keys...)
		sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
		for _, key := range sorted {
			if strings.Contains(apiErr.Message, key) {
				diags.AddAttributeError(path.Root("properties").AtMapKey(key), summary, apiErr.Error())
				return
			}
		}
		diags.AddError(summary, apiErr.Error())
	default:
		diags.AddError(summary, apiErr.Error())
	}
}

func aggregationPropertiesImportCommand(blueprint string) string {
	return "terraform import port_aggregation_properties.<name> " + blueprint
}

func aggregationPropertiesConflictDetail(key, blueprint string) string {
	return fmt.Sprintf("Aggregation property %q already exists on blueprint %q and is not managed by this resource. "+
		"Import it instead: %s (the configuration must name the keys to manage). Set force = true to take it over.",
		key, blueprint, aggregationPropertiesImportCommand(blueprint))
}
