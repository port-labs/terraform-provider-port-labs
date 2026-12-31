// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// ---------------------------------------------------------------------------------------------------------- expand

// webhookQueryValue sends a query-object string (a JSON object with combinator or rules) as the decoded object and any
// other string as a string.
func webhookQueryValue(value string) any {
	if _, isQuery := webhookQueryObject(value); isQuery {
		var decoded any
		if err := json.Unmarshal([]byte(value), &decoded); err == nil {
			return decoded
		}
	}
	return value
}

func webhookSetString(body map[string]any, key string, value types.String) {
	if webhookKnown(value) {
		body[key] = value.ValueString()
	}
}

// webhookExpandMappings builds the mappings array of a write from a known list. Null values are left out.
func webhookExpandMappings(ctx context.Context, list types.List) ([]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := []any{}
	if !webhookKnown(list) {
		return out, diags
	}
	var mappings []webhookMappingModel
	diags.Append(list.ElementsAs(ctx, &mappings, false)...)
	if diags.HasError() {
		return out, diags
	}
	for _, mapping := range mappings {
		item := map[string]any{}
		webhookSetString(item, "blueprint", mapping.Blueprint)
		webhookSetString(item, "filter", mapping.Filter)
		webhookSetString(item, "itemsToParse", mapping.ItemsToParse)
		if webhookKnown(mapping.Operation) {
			var operation webhookOperationModel
			diags.Append(mapping.Operation.As(ctx, &operation, basetypes.ObjectAsOptions{})...)
			op := map[string]any{}
			webhookSetString(op, "type", operation.Type)
			if webhookKnown(operation.DeleteDependents) {
				op["deleteDependents"] = operation.DeleteDependents.ValueBool()
			}
			item["operation"] = op
		}
		if webhookKnown(mapping.Entity) {
			var entity webhookEntityModel
			diags.Append(mapping.Entity.As(ctx, &entity, basetypes.ObjectAsOptions{})...)
			item["entity"] = webhookExpandEntity(ctx, entity, &diags)
		}
		out = append(out, item)
	}
	return out, diags
}

func webhookExpandEntity(ctx context.Context, entity webhookEntityModel, diags *diag.Diagnostics) map[string]any {
	out := map[string]any{}
	if webhookKnown(entity.Identifier) {
		out["identifier"] = webhookQueryValue(entity.Identifier.ValueString())
	}
	webhookSetString(out, "title", entity.Title)
	webhookSetString(out, "icon", entity.Icon)
	if webhookKnown(entity.Team) {
		out["team"] = webhookQueryValue(entity.Team.ValueString())
	}
	if webhookKnown(entity.Properties) {
		properties := map[string]string{}
		diags.Append(entity.Properties.ElementsAs(ctx, &properties, false)...)
		out["properties"] = properties
	}
	if webhookKnown(entity.Relations) {
		relations := map[string]string{}
		diags.Append(entity.Relations.ElementsAs(ctx, &relations, false)...)
		decoded := make(map[string]any, len(relations))
		for key, value := range relations {
			decoded[key] = webhookQueryValue(value)
		}
		out["relations"] = decoded
	}
	return out
}

// webhookSecurityParts returns the security model of a plan or state value and whether it is set.
func webhookSecurityParts(ctx context.Context, security types.Object) (webhookSecurityModel, bool, diag.Diagnostics) {
	var model webhookSecurityModel
	if !webhookKnown(security) {
		return model, false, nil
	}
	diags := security.As(ctx, &model, basetypes.ObjectAsOptions{})
	return model, !diags.HasError(), diags
}

// webhookConfigSecret returns the write-only secret of a configuration's security object (null when none is set).
func webhookConfigSecret(security types.Object) types.String {
	if webhookKnown(security) {
		if secret, ok := security.Attributes()["secret_wo"].(basetypes.StringValue); ok {
			return secret
		}
	}
	return types.StringNull()
}

// webhookSecurityLockedFields returns the non-secret security settings (as attribute names) that differ between plan and
// state while a Terraform-managed secret stays in place: both security objects are set, and the planned
// secret_wo_version is known, non-null and equal to the state value. Rewriting security in that case would either drop
// the stored secret or re-send it without a counter change, so the resource asks for a new secret_wo_version instead.
func webhookSecurityLockedFields(ctx context.Context, plan, state types.Object) ([]string, diag.Diagnostics) {
	planned, planSet, diags := webhookSecurityParts(ctx, plan)
	prior, stateSet, d := webhookSecurityParts(ctx, state)
	diags.Append(d...)
	if diags.HasError() || !planSet || !stateSet || !webhookKnown(planned.SecretWoVersion) || !planned.SecretWoVersion.Equal(prior.SecretWoVersion) {
		return nil, diags
	}
	var changed []string
	for _, field := range []struct {
		name         string
		plan, before types.String
	}{
		{"signature_header_name", planned.SignatureHeaderName, prior.SignatureHeaderName},
		{"signature_algorithm", planned.SignatureAlgorithm, prior.SignatureAlgorithm},
		{"signature_prefix", planned.SignaturePrefix, prior.SignaturePrefix},
		{"request_identifier_path", planned.RequestIdentifierPath, prior.RequestIdentifierPath},
	} {
		if !field.plan.IsUnknown() && !field.plan.Equal(field.before) {
			changed = append(changed, field.name)
		}
	}
	return changed, diags
}

func webhookSecurityBody(model webhookSecurityModel) map[string]any {
	nullable := func(value types.String) any {
		if webhookKnown(value) {
			return value.ValueString()
		}
		return nil
	}
	return map[string]any{
		"signatureHeaderName":   nullable(model.SignatureHeaderName),
		"signatureAlgorithm":    nullable(model.SignatureAlgorithm),
		"signaturePrefix":       nullable(model.SignaturePrefix),
		"requestIdentifierPath": nullable(model.RequestIdentifierPath),
	}
}

// webhookExpandCreate builds the POST body: every configured key, nulls left out. enabled is sent as the API's own
// default (true) when it is not configured, because the spec requires it on create. The identifier is sent only when it
// is configured. The secret is sent only when a write-only value is configured.
func webhookExpandCreate(ctx context.Context, plan webhookModel, secret types.String) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{"title": plan.Title.ValueString(), "enabled": true}
	if webhookKnown(plan.Enabled) {
		body["enabled"] = plan.Enabled.ValueBool()
	}
	webhookSetString(body, "identifier", plan.Identifier)
	webhookSetString(body, "description", plan.Description)
	webhookSetString(body, "icon", plan.Icon)
	webhookSetString(body, "integrationType", plan.IntegrationType)
	if webhookKnown(plan.Mappings) {
		mappings, d := webhookExpandMappings(ctx, plan.Mappings)
		diags.Append(d...)
		body["mappings"] = mappings
	}
	security, set, d := webhookSecurityParts(ctx, plan.Security)
	diags.Append(d...)
	if set {
		object := map[string]any{}
		for key, value := range webhookSecurityBody(security) {
			if value != nil {
				object[key] = value
			}
		}
		if webhookKnown(secret) {
			object["secret"] = secret.ValueString()
		}
		body["security"] = object
	}
	return body, diags
}

// webhookExpandPatch builds the PATCH body: a top-level key is sent only when its planned value differs from state,
// except enabled, which accompanies every non-empty body (see the end of the function).
// A write that does not touch security never carries the secret. When security is written it is written complete, and
// the body has a secret key only when the planned secret_wo_version differs from the state value: the configured secret,
// or null when the secret and its counter were removed. A non-secret security change at an unchanged non-null counter is
// refused by webhookSecurityLockedFields before this function is called, because Port's merge of a nested object is
// undocumented and the secret must not be re-sent without a counter change.
func webhookExpandPatch(ctx context.Context, plan, state webhookModel, secret types.String) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{}
	if !plan.Title.Equal(state.Title) && webhookKnown(plan.Title) {
		body["title"] = plan.Title.ValueString()
	}
	for key, pair := range map[string][2]types.String{"description": {plan.Description, state.Description}, "icon": {plan.Icon, state.Icon}} {
		if pair[0].Equal(pair[1]) || pair[0].IsUnknown() {
			continue
		}
		if pair[0].IsNull() {
			body[key] = ""
		} else {
			body[key] = pair[0].ValueString()
		}
	}
	if webhookKnown(plan.Enabled) && !plan.Enabled.Equal(state.Enabled) {
		body["enabled"] = plan.Enabled.ValueBool()
	}
	if webhookKnown(plan.IntegrationType) && !plan.IntegrationType.Equal(state.IntegrationType) {
		body["integrationType"] = plan.IntegrationType.ValueString()
	}
	if !plan.Mappings.Equal(state.Mappings) {
		mappings, d := webhookExpandMappings(ctx, plan.Mappings)
		diags.Append(d...)
		body["mappings"] = mappings
	}
	if !plan.Security.Equal(state.Security) {
		security, set, d := webhookSecurityParts(ctx, plan.Security)
		diags.Append(d...)
		prior, _, d := webhookSecurityParts(ctx, state.Security)
		diags.Append(d...)
		if !set {
			object := webhookSecurityBody(webhookSecurityModel{})
			if webhookKnown(prior.SecretWoVersion) {
				object["secret"] = nil
			}
			body["security"] = object
		} else {
			object := webhookSecurityBody(security)
			if !security.SecretWoVersion.Equal(prior.SecretWoVersion) {
				if webhookKnown(secret) {
					object["secret"] = secret.ValueString()
				} else {
					object["secret"] = nil
				}
			}
			body["security"] = object
		}
	}
	// Port applies the spec default (enabled: true) to a PATCH that omits enabled, so a write of any other key would
	// re-enable a disabled webhook. Every PATCH that is sent therefore carries the effective enabled value.
	if _, sent := body["enabled"]; len(body) > 0 && !sent {
		switch {
		case webhookKnown(plan.Enabled):
			body["enabled"] = plan.Enabled.ValueBool()
		case webhookKnown(state.Enabled):
			body["enabled"] = state.Enabled.ValueBool()
		}
	}
	return body, diags
}

// ---------------------------------------------------------------------------------------------------------- flatten

// webhookOptionalString maps an optional string Port returns: absent or null is null, an empty string is null unless
// the prior value was the empty string.
func webhookOptionalString(value *string, prior types.String) types.String {
	if value == nil {
		return types.StringNull()
	}
	if *value == "" && (!webhookKnown(prior) || prior.ValueString() != "") {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func webhookRawString(raw json.RawMessage) *string {
	var value string
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}

func webhookRawBool(raw json.RawMessage) *bool {
	var value bool
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}

// webhookCanonicalJSON is json.Marshal on purpose: sorted keys and HTML-escaped <, > and & are byte-identical to
// Terraform jsonencode(), so an imported value plans empty against a jsonencode() configuration.
func webhookCanonicalJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func webhookRawIsNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || string(trimmed) == "null"
}

// webhookQueryText maps a string-or-object value Port returns. A string stays a string. An object (or any other JSON
// value) keeps the prior text when it decodes to an equal value and is otherwise written as canonical JSON, so the
// text a user built with jsonencode() survives key-order and spacing changes.
func webhookQueryText(raw json.RawMessage, prior types.String) types.String {
	if webhookRawIsNull(raw) {
		return types.StringNull()
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return types.StringValue(text)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return types.StringNull()
	}
	if webhookKnown(prior) {
		var priorDecoded any
		if json.Unmarshal([]byte(prior.ValueString()), &priorDecoded) == nil && reflect.DeepEqual(priorDecoded, decoded) {
			return prior
		}
	}
	return types.StringValue(webhookCanonicalJSON(decoded))
}

func webhookFlattenOperation(raw json.RawMessage) types.Object {
	null := types.ObjectNull(webhookOperationAttrTypes())
	if webhookRawIsNull(raw) {
		return null
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return webhookObject(webhookOperationAttrTypes(), map[string]attr.Value{"type": types.StringValue(text), "delete_dependents": types.BoolNull()})
	}
	var wire struct {
		Type             json.RawMessage `json:"type"`
		DeleteDependents json.RawMessage `json:"deleteDependents"`
	}
	if json.Unmarshal(raw, &wire) != nil {
		return null
	}
	operationType, dependents := types.StringNull(), types.BoolNull()
	if value := webhookRawString(wire.Type); value != nil {
		operationType = types.StringValue(*value)
	}
	if value := webhookRawBool(wire.DeleteDependents); value != nil {
		dependents = types.BoolValue(*value)
	}
	return webhookObject(webhookOperationAttrTypes(), map[string]attr.Value{"type": operationType, "delete_dependents": dependents})
}

// webhookObject builds an object whose attributes match types; it cannot fail for the fixed shapes used here.
func webhookObject(attrTypes map[string]attr.Type, values map[string]attr.Value) types.Object {
	object, diags := types.ObjectValue(attrTypes, values)
	if diags.HasError() {
		return types.ObjectNull(attrTypes)
	}
	return object
}

// webhookFlattenStringMap maps an object of strings or query objects. Absent or empty is null unless the prior value was
// an empty map. asQuery selects query-object semantics for the values; otherwise a non-string value is canonical JSON.
func webhookFlattenStringMap(raw json.RawMessage, prior types.Map, asQuery bool) types.Map {
	nullMap := types.MapNull(types.StringType)
	var wire map[string]json.RawMessage
	if webhookRawIsNull(raw) || json.Unmarshal(raw, &wire) != nil || len(wire) == 0 {
		if webhookKnown(prior) && len(prior.Elements()) == 0 {
			return types.MapValueMust(types.StringType, map[string]attr.Value{})
		}
		return nullMap
	}
	priorElements := map[string]attr.Value{}
	if webhookKnown(prior) {
		priorElements = prior.Elements()
	}
	values := make(map[string]attr.Value, len(wire))
	for key, value := range wire {
		priorText := types.StringNull()
		if p, ok := priorElements[key].(basetypes.StringValue); ok {
			priorText = p
		}
		var text types.String
		if asQuery {
			text = webhookQueryText(value, priorText)
		} else {
			text = webhookPropertyText(value)
		}
		values[key] = text
	}
	return types.MapValueMust(types.StringType, values)
}

func webhookPropertyText(raw json.RawMessage) types.String {
	if webhookRawIsNull(raw) {
		return types.StringNull()
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return types.StringValue(text)
	}
	var decoded any
	if json.Unmarshal(raw, &decoded) != nil {
		return types.StringNull()
	}
	return types.StringValue(webhookCanonicalJSON(decoded))
}

func webhookFlattenEntity(raw json.RawMessage, prior webhookEntityModel) types.Object {
	var wire map[string]json.RawMessage
	if webhookRawIsNull(raw) || json.Unmarshal(raw, &wire) != nil {
		return types.ObjectNull(webhookEntityAttrTypes())
	}
	return webhookObject(webhookEntityAttrTypes(), map[string]attr.Value{
		"identifier": webhookQueryText(wire["identifier"], prior.Identifier),
		"title":      webhookOptionalString(webhookRawString(wire["title"]), prior.Title),
		"icon":       webhookOptionalString(webhookRawString(wire["icon"]), prior.Icon),
		"team":       webhookQueryText(wire["team"], prior.Team),
		"properties": webhookFlattenStringMap(wire["properties"], prior.Properties, false),
		"relations":  webhookFlattenStringMap(wire["relations"], prior.Relations, true),
	})
}

// webhookFlattenMappings maps the mappings array of Port. Items are aligned to the prior list by index. Absent or
// empty is null unless the prior list was empty.
func webhookFlattenMappings(ctx context.Context, raw json.RawMessage, prior types.List) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	nullList := types.ListNull(webhookMappingObjectType())
	var items []map[string]json.RawMessage
	if webhookRawIsNull(raw) || json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		if webhookKnown(prior) && len(prior.Elements()) == 0 {
			return types.ListValueMust(webhookMappingObjectType(), []attr.Value{}), diags
		}
		return nullList, diags
	}
	var priorMappings []webhookMappingModel
	if webhookKnown(prior) {
		diags.Append(prior.ElementsAs(ctx, &priorMappings, false)...)
		if diags.HasError() {
			return nullList, diags
		}
	}
	elements := make([]attr.Value, 0, len(items))
	for i, item := range items {
		var priorMapping webhookMappingModel
		var priorEntity webhookEntityModel
		if i < len(priorMappings) {
			priorMapping = priorMappings[i]
			if webhookKnown(priorMapping.Entity) {
				diags.Append(priorMapping.Entity.As(ctx, &priorEntity, basetypes.ObjectAsOptions{})...)
			}
		}
		blueprint := types.StringNull()
		if value := webhookRawString(item["blueprint"]); value != nil {
			blueprint = types.StringValue(*value)
		}
		elements = append(elements, webhookObject(webhookMappingAttrTypes(), map[string]attr.Value{
			"blueprint":      blueprint,
			"filter":         webhookOptionalString(webhookRawString(item["filter"]), priorMapping.Filter),
			"items_to_parse": webhookOptionalString(webhookRawString(item["itemsToParse"]), priorMapping.ItemsToParse),
			"operation":      webhookFlattenOperation(item["operation"]),
			"entity":         webhookFlattenEntity(item["entity"], priorEntity),
		}))
	}
	list, d := types.ListValue(webhookMappingObjectType(), elements)
	diags.Append(d...)
	return list, diags
}

// webhookFlattenSecurity maps the security object of Port. Port returns only the non-secret settings; the counter of the
// write-only secret is provider-only and is kept from the prior value. An object with no setting is null unless the
// prior object was set.
func webhookFlattenSecurity(raw json.RawMessage, prior types.Object, withSecret bool) types.Object {
	attrTypes := webhookSecurityAttrTypes(withSecret)
	var wire struct {
		SignatureHeaderName   json.RawMessage `json:"signatureHeaderName"`
		SignatureAlgorithm    json.RawMessage `json:"signatureAlgorithm"`
		SignaturePrefix       json.RawMessage `json:"signaturePrefix"`
		RequestIdentifierPath json.RawMessage `json:"requestIdentifierPath"`
	}
	if !webhookRawIsNull(raw) {
		_ = json.Unmarshal(raw, &wire) // a security value that is not an object carries no setting
	}
	priorAttrs := map[string]attr.Value{}
	if webhookKnown(prior) {
		priorAttrs = prior.Attributes()
	}
	field := func(name string, raw json.RawMessage) types.String {
		priorText, _ := priorAttrs[name].(basetypes.StringValue)
		return webhookOptionalString(webhookRawString(raw), priorText)
	}
	values := map[string]attr.Value{
		"signature_header_name":   field("signature_header_name", wire.SignatureHeaderName),
		"signature_algorithm":     field("signature_algorithm", wire.SignatureAlgorithm),
		"signature_prefix":        field("signature_prefix", wire.SignaturePrefix),
		"request_identifier_path": field("request_identifier_path", wire.RequestIdentifierPath),
	}
	empty := true
	for _, value := range values {
		if !value.IsNull() {
			empty = false
		}
	}
	if empty && !webhookKnown(prior) {
		return types.ObjectNull(attrTypes)
	}
	if withSecret {
		values["secret_wo"] = types.StringNull()
		version, ok := priorAttrs["secret_wo_version"].(basetypes.Int64Value)
		if !ok || version.IsUnknown() {
			version = types.Int64Null()
		}
		values["secret_wo_version"] = version
	}
	return webhookObject(attrTypes, values)
}

func webhookTime(value *string, diags *diag.Diagnostics) timetypes.RFC3339 {
	if value == nil || *value == "" {
		return timetypes.NewRFC3339Null()
	}
	parsed, d := timetypes.NewRFC3339Value(*value)
	diags.Append(d...)
	return parsed
}

func webhookNullableString(value *string) types.String {
	if value == nil {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

// webhookFlatten is the one mapping from Port's webhook to the Terraform model, used by Create, Read, Update, import and
// the data source. prior holds what Terraform already knows (nil on a data source); every computed attribute comes out
// known. With withSecret false the security object has no write-only attributes (data source).
func webhookFlatten(ctx context.Context, hook *portclient.Webhook, identifier string, prior *webhookModel, withSecret bool) (webhookModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	if prior == nil {
		prior = &webhookModel{
			Description: types.StringNull(), Icon: types.StringNull(),
			Mappings: types.ListNull(webhookMappingObjectType()),
			Security: types.ObjectNull(webhookSecurityAttrTypes(withSecret)),
		}
	}
	if hook.Identifier != "" {
		identifier = hook.Identifier
	}
	out := webhookModel{
		Identifier:      types.StringValue(identifier),
		Title:           types.StringValue(hook.Title),
		Description:     webhookOptionalString(hook.Description, prior.Description),
		Icon:            webhookOptionalString(hook.Icon, prior.Icon),
		Enabled:         types.BoolNull(),
		IntegrationType: webhookOptionalString(hook.IntegrationType, types.StringNull()),
		WebhookKey:      webhookNullableString(hook.WebhookKey),
		URL:             webhookNullableString(hook.URL),
		CreatedAt:       webhookTime(hook.CreatedAt, &diags),
		CreatedBy:       webhookNullableString(hook.CreatedBy),
		UpdatedAt:       webhookTime(hook.UpdatedAt, &diags),
		UpdatedBy:       webhookNullableString(hook.UpdatedBy),
	}
	if hook.Enabled != nil {
		out.Enabled = types.BoolValue(*hook.Enabled)
	}
	mappings, d := webhookFlattenMappings(ctx, hook.Mappings, prior.Mappings)
	diags.Append(d...)
	out.Mappings = mappings
	out.Security = webhookFlattenSecurity(hook.Security, prior.Security, withSecret)
	return out, diags
}
