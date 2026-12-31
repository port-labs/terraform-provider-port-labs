// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// webhookModel is shared by the port_webhook resource and data source. The nested objects are types.Object and types.List
// so unknown and null values convert without a pointer model; the data source holds the same shape without the two
// write-only security attributes.
type webhookModel struct {
	Identifier      types.String      `tfsdk:"identifier"`
	Title           types.String      `tfsdk:"title"`
	Description     types.String      `tfsdk:"description"`
	Icon            types.String      `tfsdk:"icon"`
	Enabled         types.Bool        `tfsdk:"enabled"`
	IntegrationType types.String      `tfsdk:"integration_type"`
	Mappings        types.List        `tfsdk:"mappings"`
	Security        types.Object      `tfsdk:"security"`
	WebhookKey      types.String      `tfsdk:"webhook_key"`
	URL             types.String      `tfsdk:"url"`
	CreatedAt       timetypes.RFC3339 `tfsdk:"created_at"`
	CreatedBy       types.String      `tfsdk:"created_by"`
	UpdatedAt       timetypes.RFC3339 `tfsdk:"updated_at"`
	UpdatedBy       types.String      `tfsdk:"updated_by"`
}

// webhookSecurityModel is the resource's security object.
type webhookSecurityModel struct {
	SignatureHeaderName   types.String `tfsdk:"signature_header_name"`
	SignatureAlgorithm    types.String `tfsdk:"signature_algorithm"`
	SignaturePrefix       types.String `tfsdk:"signature_prefix"`
	RequestIdentifierPath types.String `tfsdk:"request_identifier_path"`
	SecretWo              types.String `tfsdk:"secret_wo"`
	SecretWoVersion       types.Int64  `tfsdk:"secret_wo_version"`
}

type webhookMappingModel struct {
	Blueprint    types.String `tfsdk:"blueprint"`
	Filter       types.String `tfsdk:"filter"`
	ItemsToParse types.String `tfsdk:"items_to_parse"`
	Operation    types.Object `tfsdk:"operation"`
	Entity       types.Object `tfsdk:"entity"`
}

type webhookOperationModel struct {
	Type             types.String `tfsdk:"type"`
	DeleteDependents types.Bool   `tfsdk:"delete_dependents"`
}

type webhookEntityModel struct {
	Identifier types.String `tfsdk:"identifier"`
	Title      types.String `tfsdk:"title"`
	Icon       types.String `tfsdk:"icon"`
	Team       types.String `tfsdk:"team"`
	Properties types.Map    `tfsdk:"properties"`
	Relations  types.Map    `tfsdk:"relations"`
}

type webhookIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}

func webhookSecurityAttrTypes(withSecret bool) map[string]attr.Type {
	out := map[string]attr.Type{
		"signature_header_name":   types.StringType,
		"signature_algorithm":     types.StringType,
		"signature_prefix":        types.StringType,
		"request_identifier_path": types.StringType,
	}
	if withSecret {
		out["secret_wo"] = types.StringType
		out["secret_wo_version"] = types.Int64Type
	}
	return out
}

func webhookOperationAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{"type": types.StringType, "delete_dependents": types.BoolType}
}

func webhookEntityAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"identifier": types.StringType,
		"title":      types.StringType,
		"icon":       types.StringType,
		"team":       types.StringType,
		"properties": types.MapType{ElemType: types.StringType},
		"relations":  types.MapType{ElemType: types.StringType},
	}
}

func webhookMappingAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"blueprint":      types.StringType,
		"filter":         types.StringType,
		"items_to_parse": types.StringType,
		"operation":      types.ObjectType{AttrTypes: webhookOperationAttrTypes()},
		"entity":         types.ObjectType{AttrTypes: webhookEntityAttrTypes()},
	}
}

func webhookMappingObjectType() attr.Type {
	return types.ObjectType{AttrTypes: webhookMappingAttrTypes()}
}

// webhookKnown reports whether a value is neither null nor unknown.
func webhookKnown(v attr.Value) bool { return !v.IsNull() && !v.IsUnknown() }
