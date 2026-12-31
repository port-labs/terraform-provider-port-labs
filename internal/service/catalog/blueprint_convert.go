// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// The five documents whose keys are partly owned by other writers, and the three that are owned whole.
type blueprintDocument string

const (
	blueprintSchemaKind      blueprintDocument = "schema"
	blueprintRelationsKind   blueprintDocument = "relations"
	blueprintMirrorKind      blueprintDocument = "mirror_properties"
	blueprintCalculationKind blueprintDocument = "calculation_properties"
	blueprintAggregationKind blueprintDocument = "aggregation_properties"
	blueprintOwnershipKind   blueprintDocument = "ownership"
	blueprintChangelogKind   blueprintDocument = "changelog_destination"
)

// blueprintDefaultOwnershipTitle is the title Port gives the ownership property when none is set (spec).
const blueprintDefaultOwnershipTitle = "Owning teams"

// blueprintValues is the state of a blueprint as read from the API. Create, Read, Update, Import, the data source
// and the list resource all produce it through flattenBlueprint.
type blueprintValues struct {
	AggregationProperties jsontypes.Normalized
	CalculationProperties jsontypes.Normalized
	ChangelogDestination  jsontypes.Normalized
	CreatedAt             timetypes.RFC3339
	CreatedBy             types.String
	Description           types.String
	Icon                  types.String
	Identifier            types.String
	IncludeInGlobalSearch types.Bool
	MirrorProperties      jsontypes.Normalized
	Ownership             jsontypes.Normalized
	Relations             jsontypes.Normalized
	Schema                jsontypes.Normalized
	Title                 types.String
	UpdatedAt             timetypes.RFC3339
	UpdatedBy             types.String
}

// blueprintReference holds the document values already in the plan or state. A document that Port returns in
// another but equivalent form keeps its reference text, so a configured `required = false` or an empty object does
// not come back as a different value.
type blueprintReference struct {
	CalculationProperties jsontypes.Normalized
	ChangelogDestination  jsontypes.Normalized
	MirrorProperties      jsontypes.Normalized
	Ownership             jsontypes.Normalized
	Relations             jsontypes.Normalized
	Schema                jsontypes.Normalized
}

func blueprintReferenceOf(model blueprintResourceModel) blueprintReference {
	return blueprintReference{
		CalculationProperties: model.CalculationProperties,
		ChangelogDestination:  model.ChangelogDestination,
		MirrorProperties:      model.MirrorProperties,
		Ownership:             model.Ownership,
		Relations:             model.Relations,
		Schema:                model.Schema,
	}
}

func blueprintNullReference() blueprintReference {
	null := jsontypes.NewNormalizedNull()
	return blueprintReference{
		CalculationProperties: null, ChangelogDestination: null, MirrorProperties: null,
		Ownership: null, Relations: null, Schema: null,
	}
}

// blueprintOwnership lists the keys this resource owns in each shared map. A nil set means ownership is unknown,
// which is the state after import: every key the API returns is read, and none is sent.
type blueprintOwnership struct {
	SchemaProperties      map[string]bool
	Relations             map[string]bool
	MirrorProperties      map[string]bool
	CalculationProperties map[string]bool
}

// flattenBlueprint converts an API blueprint into state values. It keeps only owned keys when ownership is known,
// and omits the nulls, empty maps and defaults Port adds on its own.
func flattenBlueprint(record *portclient.BlueprintRecord, owned blueprintOwnership, ref blueprintReference) (blueprintValues, diag.Diagnostics) {
	var diags diag.Diagnostics
	values := blueprintValues{
		CreatedAt:             timetypes.NewRFC3339Null(),
		CreatedBy:             blueprintOptionalString(record.CreatedBy),
		Description:           blueprintOptionalString(record.Description),
		Icon:                  blueprintOptionalString(record.Icon),
		Identifier:            types.StringValue(record.Identifier),
		IncludeInGlobalSearch: types.BoolPointerValue(record.IncludeInGlobalSearch),
		Title:                 types.StringNull(),
		UpdatedAt:             timetypes.NewRFC3339Null(),
		UpdatedBy:             blueprintOptionalString(record.UpdatedBy),
	}
	if record.Title != nil {
		values.Title = types.StringValue(*record.Title)
	}
	values.CreatedAt = blueprintTime(record.CreatedAt, &diags)
	values.UpdatedAt = blueprintTime(record.UpdatedAt, &diags)

	schemaTree, err := blueprintSchemaTree(record.Schema, owned.SchemaProperties)
	if err != nil {
		diags.AddError("Reading blueprint schema", err.Error())
		return values, diags
	}
	relations, err := blueprintMapTree(record.Relations, owned.Relations)
	if err != nil {
		diags.AddError("Reading blueprint relations", err.Error())
		return values, diags
	}
	mirror, err := blueprintMapTree(record.MirrorProperties, owned.MirrorProperties)
	if err != nil {
		diags.AddError("Reading blueprint mirror properties", err.Error())
		return values, diags
	}
	calculation, err := blueprintMapTree(record.CalculationProperties, owned.CalculationProperties)
	if err != nil {
		diags.AddError("Reading blueprint calculation properties", err.Error())
		return values, diags
	}
	aggregation, err := blueprintMapTree(record.AggregationProperties, nil)
	if err != nil {
		diags.AddError("Reading blueprint aggregation properties", err.Error())
		return values, diags
	}
	ownership, err := blueprintTree(record.Ownership)
	if err != nil {
		diags.AddError("Reading blueprint ownership", err.Error())
		return values, diags
	}
	changelog, err := blueprintTree(record.ChangelogDestination)
	if err != nil {
		diags.AddError("Reading blueprint changelog destination", err.Error())
		return values, diags
	}

	values.Schema = blueprintDocumentValue(blueprintSchemaKind, schemaTree, ref.Schema)
	values.Relations = blueprintDocumentValue(blueprintRelationsKind, relations, ref.Relations)
	values.MirrorProperties = blueprintDocumentValue(blueprintMirrorKind, mirror, ref.MirrorProperties)
	values.CalculationProperties = blueprintDocumentValue(blueprintCalculationKind, calculation, ref.CalculationProperties)
	values.AggregationProperties = blueprintDocumentValue(blueprintAggregationKind, aggregation, jsontypes.NewNormalizedNull())
	values.Ownership = blueprintDocumentValue(blueprintOwnershipKind, ownership, ref.Ownership)
	values.ChangelogDestination = blueprintDocumentValue(blueprintChangelogKind, changelog, ref.ChangelogDestination)
	return values, diags
}

func blueprintOptionalString(value *string) types.String {
	if value == nil || *value == "" {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func blueprintTime(value *string, diags *diag.Diagnostics) timetypes.RFC3339 {
	if value == nil || *value == "" {
		return timetypes.NewRFC3339Null()
	}
	parsed, timeDiags := timetypes.NewRFC3339Value(*value)
	diags.Append(timeDiags...)
	return parsed
}

// blueprintTree decodes a raw JSON document; a missing or null document is nil.
func blueprintTree(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, fmt.Errorf("decoding document: %w", err)
	}
	return tree, nil
}

func blueprintMapTree(raw json.RawMessage, owned map[string]bool) (any, error) {
	tree, err := blueprintTree(raw)
	if err != nil || tree == nil {
		return nil, err
	}
	object, ok := tree.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected a JSON object, got %T", tree)
	}
	return blueprintFilterKeys(object, owned), nil
}

// blueprintFilterKeys keeps the owned keys; a nil owned set keeps every key.
func blueprintFilterKeys(object map[string]any, owned map[string]bool) map[string]any {
	if owned == nil {
		return object
	}
	kept := make(map[string]any, len(object))
	for key, value := range object {
		if owned[key] {
			kept[key] = value
		}
	}
	return kept
}

// blueprintSchemaTree reads the schema object, keeping the owned properties and the required entries that name them.
func blueprintSchemaTree(raw json.RawMessage, owned map[string]bool) (any, error) {
	tree, err := blueprintTree(raw)
	if err != nil {
		return nil, err
	}
	object, _ := tree.(map[string]any)
	properties, _ := object["properties"].(map[string]any)
	result := map[string]any{"properties": blueprintFilterKeys(blueprintNonNil(properties), owned)}
	if required, ok := object["required"].([]any); ok {
		kept := []any{}
		for _, item := range required {
			name, isString := item.(string)
			if isString && (owned == nil || owned[name]) {
				kept = append(kept, name)
			}
		}
		if len(kept) > 0 {
			result["required"] = kept
		}
	}
	return result, nil
}

func blueprintNonNil(object map[string]any) map[string]any {
	if object == nil {
		return map[string]any{}
	}
	return object
}

// blueprintCanonical removes what Port adds on its own: nulls, an empty `required` list, a relation's
// `required: false` and `many: false`, and the default ownership title.
func blueprintCanonical(kind blueprintDocument, tree any) any {
	tree = blueprintDropNulls(tree)
	object, ok := tree.(map[string]any)
	if !ok {
		return tree
	}
	switch kind {
	case blueprintSchemaKind:
		if required, isList := object["required"].([]any); isList && len(required) == 0 {
			delete(object, "required")
		}
		if properties, isObject := object["properties"].(map[string]any); isObject {
			blueprintDropEmptyText(properties)
		}
	case blueprintRelationsKind:
		blueprintDropEmptyText(object)
		for _, value := range object {
			if definition, isObject := value.(map[string]any); isObject {
				for _, field := range []string{"required", "many"} {
					if flag, isBool := definition[field].(bool); isBool && !flag {
						delete(definition, field)
					}
				}
			}
		}
	case blueprintOwnershipKind:
		if object["title"] == blueprintDefaultOwnershipTitle {
			delete(object, "title")
		}
	case blueprintMirrorKind, blueprintCalculationKind:
		blueprintDropEmptyText(object)
	case blueprintAggregationKind, blueprintChangelogKind:
	default:
		panic(fmt.Sprintf("unhandled blueprint document kind %q", kind))
	}
	return object
}

// blueprintDropEmptyText removes the "" that clears a text field of a definition (title, description, icon): Port
// stores the clearing value, and a definition without the field means the same.
func blueprintDropEmptyText(definitions map[string]any) {
	for _, value := range definitions {
		definition, isObject := value.(map[string]any)
		if !isObject {
			continue
		}
		for field := range blueprintClearableText {
			if text, isText := definition[field].(string); isText && text == "" {
				delete(definition, field)
			}
		}
	}
}

func blueprintDropNulls(tree any) any {
	switch typed := tree.(type) {
	case map[string]any:
		cleaned := make(map[string]any, len(typed))
		for key, value := range typed {
			if value == nil {
				continue
			}
			cleaned[key] = blueprintDropNulls(value)
		}
		return cleaned
	case []any:
		cleaned := make([]any, 0, len(typed))
		for _, value := range typed {
			cleaned = append(cleaned, blueprintDropNulls(value))
		}
		return cleaned
	}
	return tree
}

// blueprintEmptyDocument is the value of a document that says nothing: the state keeps it as null.
func blueprintEmptyDocument(kind blueprintDocument) any {
	switch kind {
	case blueprintSchemaKind:
		return nil
	case blueprintOwnershipKind:
		return map[string]any{"type": "Direct"}
	case blueprintRelationsKind, blueprintMirrorKind, blueprintCalculationKind, blueprintAggregationKind:
		return map[string]any{}
	case blueprintChangelogKind:
		return nil
	default:
		panic(fmt.Sprintf("unhandled blueprint document kind %q", kind))
	}
}

// blueprintDocumentValue turns a document tree into a state value. A document equivalent to the reference keeps the
// reference text; an empty document is null.
func blueprintDocumentValue(kind blueprintDocument, tree any, ref jsontypes.Normalized) jsontypes.Normalized {
	canonical := blueprintCanonical(kind, tree)
	empty := blueprintEmptyDocument(kind)
	isEmpty := canonical == nil || (empty != nil && reflect.DeepEqual(canonical, empty))
	if !ref.IsNull() && !ref.IsUnknown() {
		var refTree any
		if json.Unmarshal([]byte(ref.ValueString()), &refTree) == nil {
			refCanonical := blueprintCanonical(kind, refTree)
			same := reflect.DeepEqual(refCanonical, canonical)
			if isEmpty && empty != nil && reflect.DeepEqual(refCanonical, empty) {
				same = true
			}
			if same {
				return ref
			}
		}
	}
	if isEmpty {
		return jsontypes.NewNormalizedNull()
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(encoded))
}

// blueprintApplyValues copies API values into a resource model. The provider-only settings keep their value.
func blueprintApplyValues(model *blueprintResourceModel, values blueprintValues) {
	model.CalculationProperties = values.CalculationProperties
	model.ChangelogDestination = values.ChangelogDestination
	model.CreatedAt = values.CreatedAt
	model.CreatedBy = values.CreatedBy
	model.Description = values.Description
	model.Icon = values.Icon
	model.Identifier = values.Identifier
	model.IncludeInGlobalSearch = values.IncludeInGlobalSearch
	model.MirrorProperties = values.MirrorProperties
	model.Ownership = values.Ownership
	model.Relations = values.Relations
	model.Schema = values.Schema
	model.Title = values.Title
	model.UpdatedAt = values.UpdatedAt
	model.UpdatedBy = values.UpdatedBy
}

func blueprintDataSourceModelOf(values blueprintValues) blueprintDataSourceModel {
	return blueprintDataSourceModel(values)
}

// ---------------------------------------------------------------------------------------------------- ownership

func blueprintDocumentObject(value jsontypes.Normalized) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	if value.IsNull() || value.IsUnknown() {
		return map[string]any{}, diags
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(value.ValueString()), &object); err != nil || object == nil {
		diags.AddError("Reading JSON document", fmt.Sprintf("value is not a JSON object: %v", err))
		return map[string]any{}, diags
	}
	return object, diags
}

func blueprintSchemaParts(value jsontypes.Normalized) (properties map[string]any, required []string, diags diag.Diagnostics) {
	schemaObject, diags := blueprintDocumentObject(value)
	properties, _ = schemaObject["properties"].(map[string]any)
	properties = blueprintNonNil(properties)
	if list, ok := schemaObject["required"].([]any); ok {
		for _, item := range list {
			if name, isString := item.(string); isString {
				required = append(required, name)
			}
		}
	}
	return properties, required, diags
}

func blueprintKeySet(object map[string]any) map[string]bool {
	keys := make(map[string]bool, len(object))
	for key := range object {
		keys[key] = true
	}
	return keys
}

// blueprintOwnedFromPlan records the configured keys as owned.
func blueprintOwnedFromPlan(plan blueprintResourceModel) (blueprintOwnership, diag.Diagnostics) {
	properties, _, diags := blueprintSchemaParts(plan.Schema)
	relations, relDiags := blueprintDocumentObject(plan.Relations)
	mirror, mirrorDiags := blueprintDocumentObject(plan.MirrorProperties)
	calculation, calcDiags := blueprintDocumentObject(plan.CalculationProperties)
	diags.Append(relDiags...)
	diags.Append(mirrorDiags...)
	diags.Append(calcDiags...)
	return blueprintOwnership{
		SchemaProperties:      blueprintKeySet(properties),
		Relations:             blueprintKeySet(relations),
		MirrorProperties:      blueprintKeySet(mirror),
		CalculationProperties: blueprintKeySet(calculation),
	}, diags
}

// blueprintPriorOwned is blueprintOwnership with nil sets replaced by empty ones: before ownership is recorded
// (after import) nothing is owned, so keys other tools set stay until configuration claims them.
func blueprintPriorOwned(owned blueprintOwnership) blueprintOwnership {
	for _, set := range []*map[string]bool{&owned.SchemaProperties, &owned.Relations, &owned.MirrorProperties, &owned.CalculationProperties} {
		if *set == nil {
			*set = map[string]bool{}
		}
	}
	return owned
}

// ---------------------------------------------------------------------------------------------------- writes

// blueprintStringOrEmpty is the PATCH value of a text field: Port rejects null for description and icon, so a
// removed value is cleared with "".
func blueprintStringOrEmpty(value types.String) string {
	if value.IsNull() || value.IsUnknown() {
		return ""
	}
	return value.ValueString()
}

func blueprintBoolOrNull(value types.Bool) any {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	return value.ValueBool()
}

// blueprintRelationWithDefaults adds the `required` and `many` flags the API lists as required, so a relation
// written without them gets Port's default `false` and a dropped `true` is reset.
func blueprintRelationWithDefaults(definition any) any {
	object, ok := definition.(map[string]any)
	if !ok {
		return definition
	}
	filled := maps.Clone(object)
	for _, field := range []string{"required", "many"} {
		if _, set := filled[field]; !set {
			filled[field] = false
		}
	}
	return filled
}

func blueprintDocumentTree(value jsontypes.Normalized) any {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	var tree any
	if err := json.Unmarshal([]byte(value.ValueString()), &tree); err != nil {
		return nil
	}
	return tree
}

// expandBlueprintCreate builds the POST body from the plan. It never sends aggregation properties, which belong
// to port_aggregation_properties. Null and unknown values are left out.
func expandBlueprintCreate(plan blueprintResourceModel) map[string]any {
	body := map[string]any{
		"identifier": plan.Identifier.ValueString(),
		"title":      plan.Title.ValueString(),
		"schema":     blueprintDocumentTree(plan.Schema),
	}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		body["description"] = plan.Description.ValueString()
	}
	if !plan.Icon.IsNull() && !plan.Icon.IsUnknown() {
		body["icon"] = plan.Icon.ValueString()
	}
	if !plan.IncludeInGlobalSearch.IsNull() && !plan.IncludeInGlobalSearch.IsUnknown() {
		body["includeInGlobalSearch"] = plan.IncludeInGlobalSearch.ValueBool()
	}
	if relations, ok := blueprintDocumentTree(plan.Relations).(map[string]any); ok {
		filled := make(map[string]any, len(relations))
		for key, definition := range relations {
			filled[key] = blueprintRelationWithDefaults(definition)
		}
		body["relations"] = filled
	}
	for field, value := range map[string]jsontypes.Normalized{
		"mirrorProperties":      plan.MirrorProperties,
		"calculationProperties": plan.CalculationProperties,
		"ownership":             plan.Ownership,
		"changelogDestination":  plan.ChangelogDestination,
	} {
		if tree := blueprintDocumentTree(value); tree != nil {
			body[field] = tree
		}
	}
	return body
}

// blueprintClearableText names the nested string fields Port accepts as "" and not as null: PATCH rejects null for
// them ("must be string"), so a field dropped from configuration is cleared with an empty string.
var blueprintClearableText = map[string]bool{"title": true, "description": true, "icon": true}

// blueprintMergePatch returns the PATCH value that turns `current` into `desired` under a deep merge. Port's PATCH
// rejects null for a nested field and keeps unsent fields, so a dropped text field is sent as "" and any other
// dropped field is appended to `unsupported`.
func blueprintMergePatch(current, desired any, location string, unsupported *[]string) any {
	currentObject, currentOK := current.(map[string]any)
	desiredObject, desiredOK := desired.(map[string]any)
	if !currentOK || !desiredOK {
		return desired
	}
	patch := make(map[string]any, len(desiredObject))
	for key, value := range desiredObject {
		patch[key] = blueprintMergePatch(currentObject[key], value, location+"."+key, unsupported)
	}
	for _, key := range blueprintSortedKeys(currentObject) {
		if _, kept := desiredObject[key]; kept || currentObject[key] == nil {
			continue
		}
		if _, isText := currentObject[key].(string); isText && blueprintClearableText[key] {
			patch[key] = ""
			continue
		}
		*unsupported = append(*unsupported, location+"."+key)
	}
	return patch
}

// blueprintOwnershipWithDefaults returns the ownership document Port stores for the desired one: Port's default
// title is written out, which is also how an ownership removed from configuration is reset.
func blueprintOwnershipWithDefaults(desired any) any {
	object, ok := desired.(map[string]any)
	if !ok || object == nil {
		return map[string]any{"type": "Direct", "title": blueprintDefaultOwnershipTitle}
	}
	filled := maps.Clone(object)
	if _, set := filled["title"]; !set {
		filled["title"] = blueprintDefaultOwnershipTitle
	}
	return filled
}

// blueprintWrapEntry puts one map entry into the document shape of its kind, so it can be compared canonically.
func blueprintWrapEntry(kind blueprintDocument, definition any) map[string]any {
	if kind == blueprintSchemaKind {
		return map[string]any{"properties": map[string]any{"k": definition}}
	}
	return map[string]any{"k": definition}
}

func blueprintEqual(kind blueprintDocument, a, b any) bool {
	return reflect.DeepEqual(blueprintCanonical(kind, a), blueprintCanonical(kind, b))
}

// blueprintPatchContext carries what Update read from Port before patching: the blueprint as it is now, needed to
// keep other writers' `required` entries when the list changes.
type blueprintPatchContext struct {
	// Current is the blueprint as Port has it now; nil when Update did not need it.
	Current *portclient.BlueprintRecord
}

// blueprintPatchSteps is the outcome of expandBlueprintPatch: one body, or two when a property type changes.
type blueprintPatchSteps struct {
	// Bodies are sent in order, one PATCH each. Empty means nothing changed.
	Bodies []map[string]any
	// NewKeys are configured keys that are neither in state nor owned: they must not exist in Port yet.
	NewKeys []blueprintNewKey
	// NeedsCurrent reports that required entries changed, so foreign ones must be carried over.
	NeedsCurrent bool
	// Unsupported lists changes Port's PATCH cannot make: a nested field other than a text field dropped from a
	// definition, a changelog destination removed, and an entry removed from `schema.required` while its property
	// stays. They are reported at plan and at apply.
	Unsupported []string
}

type blueprintNewKey struct {
	Kind blueprintDocument
	Key  string
}

// blueprintPropertyTypeChanges lists owned properties whose type differs between state and plan.
func blueprintPropertyTypeChanges(plan, state jsontypes.Normalized) []string {
	planProperties, _, _ := blueprintSchemaParts(plan)
	stateProperties, _, _ := blueprintSchemaParts(state)
	var changed []string
	for key, definition := range planProperties {
		previous, ok := stateProperties[key]
		if !ok {
			continue
		}
		if blueprintPropertyType(definition) != blueprintPropertyType(previous) {
			changed = append(changed, key)
		}
	}
	slices.Sort(changed)
	return changed
}

func blueprintPropertyType(definition any) any {
	object, _ := definition.(map[string]any)
	return object["type"]
}

// expandBlueprintPatch builds the PATCH bodies for an update: only the top-level keys that changed, and inside the
// four maps only the owned keys that changed, `null` for a removed key and for a nested field dropped from a
// definition. Nothing outside configuration is named. It sends no PUT and needs no read-modify-write.
func expandBlueprintPatch(plan, state blueprintResourceModel, priorOwned blueprintOwnership, ctx blueprintPatchContext) (blueprintPatchSteps, diag.Diagnostics) {
	var diags diag.Diagnostics
	var steps blueprintPatchSteps
	owned := blueprintPriorOwned(priorOwned)
	body := map[string]any{}

	if !plan.Title.Equal(state.Title) {
		body["title"] = plan.Title.ValueString()
	}
	if !plan.Description.Equal(state.Description) {
		body["description"] = blueprintStringOrEmpty(plan.Description)
	}
	if !plan.Icon.Equal(state.Icon) {
		body["icon"] = blueprintStringOrEmpty(plan.Icon)
	}
	if !plan.IncludeInGlobalSearch.Equal(state.IncludeInGlobalSearch) {
		body["includeInGlobalSearch"] = blueprintBoolOrNull(plan.IncludeInGlobalSearch)
	}
	for _, field := range []struct {
		name string
		kind blueprintDocument
		plan jsontypes.Normalized
		prev jsontypes.Normalized
	}{
		{"ownership", blueprintOwnershipKind, plan.Ownership, state.Ownership},
		{"changelogDestination", blueprintChangelogKind, plan.ChangelogDestination, state.ChangelogDestination},
	} {
		if field.plan.IsUnknown() {
			continue
		}
		desired, current := blueprintDocumentTree(field.plan), blueprintDocumentTree(field.prev)
		if blueprintEqual(field.kind, desired, current) {
			continue
		}
		if field.kind == blueprintChangelogKind && desired == nil {
			steps.Unsupported = append(steps.Unsupported, "changelog_destination: Port cannot remove a changelog destination once it is set")
			continue
		}
		if field.kind == blueprintOwnershipKind {
			desired = blueprintOwnershipWithDefaults(desired)
		}
		if current == nil {
			body[field.name] = desired
			continue
		}
		body[field.name] = blueprintMergePatch(blueprintCanonical(field.kind, current), desired, field.name, &steps.Unsupported)
	}

	planProperties, planRequired, propDiags := blueprintSchemaParts(plan.Schema)
	diags.Append(propDiags...)
	stateProperties, stateRequired, stateDiags := blueprintSchemaParts(state.Schema)
	diags.Append(stateDiags...)

	typeChanged := blueprintPropertyTypeChanges(plan.Schema, state.Schema)
	propertyPatch, newProperties := blueprintMapPatch(planProperties, stateProperties, owned.SchemaProperties, blueprintSchemaKind, nil, "schema.properties", &steps.Unsupported)
	var removeFirst map[string]any
	for _, key := range typeChanged {
		if removeFirst == nil {
			removeFirst = map[string]any{}
		}
		removeFirst[key] = nil
		propertyPatch[key] = planProperties[key]
	}
	schemaPatch := map[string]any{}
	if len(propertyPatch) > 0 {
		schemaPatch["properties"] = propertyPatch
	}
	if !slices.Equal(blueprintSorted(planRequired), blueprintSorted(stateRequired)) {
		for _, name := range blueprintSorted(stateRequired) {
			if _, stillConfigured := planProperties[name]; stillConfigured && !slices.Contains(planRequired, name) {
				steps.Unsupported = append(steps.Unsupported, "schema.required."+name)
			}
		}
		steps.NeedsCurrent = true
		schemaPatch["required"] = blueprintRequiredPatch(planRequired, planProperties, owned.SchemaProperties, ctx.Current)
	}
	if len(schemaPatch) > 0 {
		if _, hasProperties := schemaPatch["properties"]; !hasProperties {
			schemaPatch["properties"] = map[string]any{}
		}
		body["schema"] = schemaPatch
	}

	for _, field := range []struct {
		name    string
		kind    blueprintDocument
		plan    jsontypes.Normalized
		state   jsontypes.Normalized
		owned   map[string]bool
		prepare func(any) any
	}{
		{"relations", blueprintRelationsKind, plan.Relations, state.Relations, owned.Relations, blueprintRelationWithDefaults},
		{"mirrorProperties", blueprintMirrorKind, plan.MirrorProperties, state.MirrorProperties, owned.MirrorProperties, nil},
		{"calculationProperties", blueprintCalculationKind, plan.CalculationProperties, state.CalculationProperties, owned.CalculationProperties, nil},
	} {
		desired, desiredDiags := blueprintDocumentObject(field.plan)
		current, currentDiags := blueprintDocumentObject(field.state)
		diags.Append(desiredDiags...)
		diags.Append(currentDiags...)
		patch, newKeys := blueprintMapPatch(desired, current, field.owned, field.kind, field.prepare, field.name, &steps.Unsupported)
		if len(patch) > 0 {
			body[field.name] = patch
		}
		for _, key := range newKeys {
			steps.NewKeys = append(steps.NewKeys, blueprintNewKey{Kind: field.kind, Key: key})
		}
	}
	for _, key := range newProperties {
		steps.NewKeys = append(steps.NewKeys, blueprintNewKey{Kind: blueprintSchemaKind, Key: key})
	}

	if removeFirst != nil {
		steps.Bodies = append(steps.Bodies, map[string]any{"schema": map[string]any{"properties": removeFirst}})
	}
	if len(body) > 0 {
		steps.Bodies = append(steps.Bodies, body)
	}
	return steps, diags
}

// blueprintMapPatch compares the desired and current keys of one map. A changed key is sent as its desired
// definition, with "" for text fields dropped; a key owned before and no longer configured is sent as null.
// It also returns the configured keys that are neither in state nor owned: another writer may hold them.
func blueprintMapPatch(desired, current map[string]any, owned map[string]bool, kind blueprintDocument, prepare func(any) any, location string, unsupported *[]string) (map[string]any, []string) {
	if prepare == nil {
		prepare = func(definition any) any { return definition }
	}
	patch := map[string]any{}
	var newKeys []string
	for _, key := range blueprintSortedKeys(desired) {
		definition := desired[key]
		previous, inState := current[key]
		switch {
		case !inState:
			patch[key] = prepare(definition)
			if !owned[key] {
				newKeys = append(newKeys, key)
			}
		case !blueprintEqual(kind, blueprintWrapEntry(kind, previous), blueprintWrapEntry(kind, definition)):
			patch[key] = blueprintMergePatch(prepare(previous), prepare(definition), location+"."+key, unsupported)
		}
	}
	for key := range owned {
		if _, stillConfigured := desired[key]; stillConfigured {
			continue
		}
		if _, present := current[key]; present {
			patch[key] = nil
		}
	}
	return patch, newKeys
}

// blueprintRequiredPatch builds the new `required` list: the configured entries plus the entries other writers set
// on properties this resource does not own. Without the current blueprint only configured entries are sent.
func blueprintRequiredPatch(configured []string, desiredProperties map[string]any, owned map[string]bool, current *portclient.BlueprintRecord) []string {
	result := slices.Clone(configured)
	if result == nil {
		result = []string{}
	}
	if current != nil {
		if tree, err := blueprintTree(current.Schema); err == nil {
			object, _ := tree.(map[string]any)
			list, _ := object["required"].([]any)
			for _, item := range list {
				name, isString := item.(string)
				if !isString || owned[name] {
					continue
				}
				if _, configuredProperty := desiredProperties[name]; configuredProperty {
					continue
				}
				if !slices.Contains(result, name) {
					result = append(result, name)
				}
			}
		}
	}
	return blueprintSorted(result)
}

func blueprintSorted(values []string) []string {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	return sorted
}

func blueprintSortedKeys(object map[string]any) []string {
	keys := slices.Collect(maps.Keys(object))
	slices.Sort(keys)
	return keys
}

// blueprintHasKey reports whether Port currently holds a key in the document of the given kind.
func blueprintHasKey(record *portclient.BlueprintRecord, key blueprintNewKey) bool {
	var raw json.RawMessage
	switch key.Kind {
	case blueprintSchemaKind:
		tree, _ := blueprintTree(record.Schema)
		object, _ := tree.(map[string]any)
		properties, _ := object["properties"].(map[string]any)
		_, present := properties[key.Key]
		return present
	case blueprintRelationsKind:
		raw = record.Relations
	case blueprintMirrorKind:
		raw = record.MirrorProperties
	case blueprintCalculationKind:
		raw = record.CalculationProperties
	case blueprintAggregationKind, blueprintOwnershipKind, blueprintChangelogKind:
		return false
	default:
		panic(fmt.Sprintf("unhandled blueprint document kind %q", key.Kind))
	}
	tree, _ := blueprintTree(raw)
	object, _ := tree.(map[string]any)
	_, present := object[key.Key]
	return present
}
