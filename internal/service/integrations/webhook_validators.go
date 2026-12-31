// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

var (
	_ validator.String = webhookQueryObjectValidator{}
	_ validator.Object = webhookMappingValidator{}
)

// webhookQueryObject decodes value as a query object: a JSON object that contains a combinator or rules key. Any other
// string (jq text, other JSON) is not one and is never rejected.
func webhookQueryObject(value string) (map[string]json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &object); err != nil || object == nil {
		return nil, false
	}
	_, hasCombinator := object["combinator"]
	_, hasRules := object["rules"]
	return object, hasCombinator || hasRules
}

// webhookCheckQueryObject returns the reason value is a malformed query object, or "" when it is valid or not one.
func webhookCheckQueryObject(value string) string {
	object, isQuery := webhookQueryObject(value)
	if !isQuery {
		return ""
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key != "combinator" && key != "rules" {
			return fmt.Sprintf("the JSON document has the key %q; a query object has exactly the keys \"combinator\" and \"rules\"", key)
		}
	}
	var combinator string
	if raw, ok := object["combinator"]; !ok || json.Unmarshal(raw, &combinator) != nil {
		return "a query object needs the key \"combinator\" with a string value"
	}
	var rules []json.RawMessage
	if raw, ok := object["rules"]; !ok || json.Unmarshal(raw, &rules) != nil || rules == nil {
		return "a query object needs the key \"rules\" with an array value"
	}
	return ""
}

// webhookQueryObjectValidator rejects a JSON document with a combinator or rules key that is not exactly
// {combinator: string, rules: array}. Other values are jq text and are valid.
type webhookQueryObjectValidator struct{}

func (webhookQueryObjectValidator) Description(context.Context) string {
	return "a JSON document with the keys combinator or rules must have exactly the keys combinator (string) and rules (array)"
}

func (v webhookQueryObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (webhookQueryObjectValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !webhookKnown(req.ConfigValue) {
		return
	}
	if reason := webhookCheckQueryObject(req.ConfigValue.ValueString()); reason != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid query object", reason)
	}
}

// webhookMappingValidator checks what only the attributes of one mapping together reveal: delete_dependents belongs to
// the delete operation, and a delete mapping accepts only the identifier of its entity. Unknown values are not checked.
type webhookMappingValidator struct{}

func (webhookMappingValidator) Description(context.Context) string {
	return "delete_dependents is valid only with the delete operation, and a delete mapping accepts only an entity identifier"
}

func (v webhookMappingValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (webhookMappingValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if !webhookKnown(req.ConfigValue) {
		return
	}
	attrs := req.ConfigValue.Attributes()
	operation, ok := attrs["operation"].(basetypes.ObjectValue)
	if !ok || !webhookKnown(operation) {
		return
	}
	opAttrs := operation.Attributes()
	opType, _ := opAttrs["type"].(basetypes.StringValue)
	if dependents, ok := opAttrs["delete_dependents"].(basetypes.BoolValue); ok && webhookKnown(dependents) && webhookKnown(opType) && opType.ValueString() != "delete" {
		resp.Diagnostics.AddAttributeError(req.Path.AtName("operation").AtName("delete_dependents"), "Invalid delete_dependents",
			"delete_dependents is valid only when the operation type is \"delete\".")
	}
	if !webhookKnown(opType) || opType.ValueString() != "delete" {
		return
	}
	entity, ok := attrs["entity"].(basetypes.ObjectValue)
	if !ok || !webhookKnown(entity) {
		return
	}
	entityAttrs := entity.Attributes()
	for _, name := range []string{"title", "icon", "team", "properties", "relations"} {
		value, present := entityAttrs[name]
		if !present || value.IsNull() || value.IsUnknown() {
			continue
		}
		resp.Diagnostics.AddAttributeError(req.Path.AtName("entity").AtName(name), "Invalid delete mapping",
			fmt.Sprintf("A mapping with the \"delete\" operation accepts only an entity identifier, so %q must be omitted.", name))
	}
}
