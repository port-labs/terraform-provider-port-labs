// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// port_system_blueprint was removed in 3.0.0. It stays registered as a
// schema-only placeholder so that a 2.x configuration or state fails with a pointer to the replacement,
// port_blueprint_extension, instead of Terraform's "unsupported resource type". Nothing here reads or writes
// Port: there is no client, no Configure and no request of any kind.

var (
	_ resource.Resource                = (*systemBlueprintTombstoneResource)(nil)
	_ resource.ResourceWithImportState = (*systemBlueprintTombstoneResource)(nil)
)

const (
	systemBlueprintTombstoneSummary = "port_system_blueprint was removed in 3.0.0"
	systemBlueprintTombstoneDetail  = "Use port_blueprint_extension to extend a system or integration-created blueprint (same identifier). " +
		"Migration steps: the 3.0.0 upgrade guide (guides/3.0-upgrade) in the provider documentation. " +
		"To drop an existing port_system_blueprint from state without changing Port, run terraform state rm or add a removed block " +
		"with lifecycle { destroy = false }. data.port_system_blueprint never existed and is not added."
)

func init() {
	framework.RegisterResource("port_system_blueprint", NewSystemBlueprintTombstoneResource)
}

// NewSystemBlueprintTombstoneResource returns the placeholder for the removed 2.x resource.
func NewSystemBlueprintTombstoneResource() resource.Resource {
	return &systemBlueprintTombstoneResource{}
}

type systemBlueprintTombstoneResource struct{}

func (r *systemBlueprintTombstoneResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_system_blueprint"
}

func (r *systemBlueprintTombstoneResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = systemBlueprintTombstoneSchema()
}

// Create, Update, Read, Delete and ImportState each add the same single error and touch nothing else: no state
// write (so Create and Import store nothing and Update, Read and Delete keep the prior state), no RemoveResource
// (a silent removal is the 2.x Delete no-op this tombstone replaces) and no request to Port.

func (r *systemBlueprintTombstoneResource) Create(_ context.Context, _ resource.CreateRequest, resp *resource.CreateResponse) {
	addSystemBlueprintTombstoneError(&resp.Diagnostics)
}

func (r *systemBlueprintTombstoneResource) Read(_ context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	addSystemBlueprintTombstoneError(&resp.Diagnostics)
}

func (r *systemBlueprintTombstoneResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	addSystemBlueprintTombstoneError(&resp.Diagnostics)
}

func (r *systemBlueprintTombstoneResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	addSystemBlueprintTombstoneError(&resp.Diagnostics)
}

func (r *systemBlueprintTombstoneResource) ImportState(_ context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	addSystemBlueprintTombstoneError(&resp.Diagnostics)
}

func addSystemBlueprintTombstoneError(diags *diag.Diagnostics) {
	diags.AddError(systemBlueprintTombstoneSummary, systemBlueprintTombstoneDetail)
}

// tombstoneText is the description of every attribute, nested ones included (Description and MarkdownDescription
// are the same text). It names what 2.x used the attribute for and says the placeholder ignores it.
func tombstoneText(what string) string {
	return what + ". Accepted only so 2.x configuration validates; ignored."
}

func tombstoneStringAttribute(what string, required bool) schema.StringAttribute {
	return schema.StringAttribute{Required: required, Optional: !required, Description: tombstoneText(what), MarkdownDescription: tombstoneText(what)}
}

func tombstoneBoolAttribute(what string) schema.BoolAttribute {
	return schema.BoolAttribute{Optional: true, Description: tombstoneText(what), MarkdownDescription: tombstoneText(what)}
}

func tombstoneInt64Attribute(what string) schema.Int64Attribute {
	return schema.Int64Attribute{Optional: true, Description: tombstoneText(what), MarkdownDescription: tombstoneText(what)}
}

func tombstoneFloat64Attribute(what string) schema.Float64Attribute {
	return schema.Float64Attribute{Optional: true, Description: tombstoneText(what), MarkdownDescription: tombstoneText(what)}
}

func tombstoneListAttribute(what string, elem attr.Type) schema.ListAttribute {
	return schema.ListAttribute{Optional: true, ElementType: elem, Description: tombstoneText(what), MarkdownDescription: tombstoneText(what)}
}

func tombstoneMapAttribute(what string, elem attr.Type) schema.MapAttribute {
	return schema.MapAttribute{Optional: true, ElementType: elem, Description: tombstoneText(what), MarkdownDescription: tombstoneText(what)}
}

func tombstoneSingleAttribute(what string, attrs map[string]schema.Attribute) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Optional: true, Attributes: attrs, Description: tombstoneText(what), MarkdownDescription: tombstoneText(what)}
}

func tombstoneMapNestedAttribute(what string, attrs map[string]schema.Attribute) schema.MapNestedAttribute {
	return schema.MapNestedAttribute{
		Optional:            true,
		NestedObject:        schema.NestedAttributeObject{Attributes: attrs},
		Description:         tombstoneText(what),
		MarkdownDescription: tombstoneText(what),
	}
}

// tombstoneProperty adds the metadata every 2.x property bucket shared (title, icon, required, description).
func tombstoneProperty(attrs map[string]schema.Attribute) map[string]schema.Attribute {
	attrs["title"] = tombstoneStringAttribute("Title of the property", false)
	attrs["icon"] = tombstoneStringAttribute("Icon of the property", false)
	attrs["required"] = tombstoneBoolAttribute("Whether to mark the property as required")
	attrs["description"] = tombstoneStringAttribute("Description of the property", false)
	return attrs
}

func tombstoneSpecAuthentication(what string) schema.SingleNestedAttribute {
	return tombstoneSingleAttribute(what, map[string]schema.Attribute{
		"client_id":         tombstoneStringAttribute("Client ID of the spec authentication", true),
		"token_url":         tombstoneStringAttribute("Token URL of the spec authentication", true),
		"authorization_url": tombstoneStringAttribute("Authorization URL of the spec authentication", true),
	})
}

// systemBlueprintTombstoneSchema reproduces the 2.x port_system_blueprint attribute tree (upstream f161e7e,
// port/system_blueprint/schema.go and port/blueprint/schema.go): the same names, nesting and element types, so 2.x
// configuration validates and 2.x state decodes. It carries no plan modifier, validator or default, and nothing is
// Computed except id. Required stays Required where 2.x required it.
func systemBlueprintTombstoneSchema() schema.Schema {
	return schema.Schema{
		MarkdownDescription: "Removed in 3.0.0. port_system_blueprint is kept only so that 2.x configurations fail with a clear error: every create, read, update, delete and import returns an error. " +
			"Use [`port_blueprint_extension`](blueprint_extension) to extend a system blueprint such as `_user` or `_team`, or a blueprint an integration created. " +
			"Migration steps: the 3.0.0 upgrade guide, `guides/3.0-upgrade`.\n\n" +
			"~> **Note:** Every operation of this resource returns an error by design.\n\n" +
			"-> **Note:** 2.x destroy never removed the extended keys from Port, and they stay there when the state entry is dropped.\n\n" +
			"-> **Note:** Refresh and destroy of a 2.x state entry return the error too, so run `terraform state rm` or use a `removed` block with `destroy = false` before switching to `port_blueprint_extension`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				Description:         tombstoneText("Identifier of the system blueprint"),
				MarkdownDescription: tombstoneText("Identifier of the system blueprint"),
			},
			"identifier": tombstoneStringAttribute("Identifier of the system blueprint", true),
			"properties": tombstoneSingleAttribute("Properties of the system blueprint", map[string]schema.Attribute{
				"string_props": tombstoneMapNestedAttribute("String properties of the system blueprint", tombstoneProperty(map[string]schema.Attribute{
					"default":     tombstoneStringAttribute("Default of the string property", false),
					"format":      tombstoneStringAttribute("Format of the string property", false),
					"date_format": tombstoneStringAttribute("Display format for date-time string properties", false),
					"min_length":  tombstoneInt64Attribute("Minimum length of the string property"),
					"max_length":  tombstoneInt64Attribute("Maximum length of the string property"),
					"pattern":     tombstoneStringAttribute("Pattern of the string property", false),
					"spec":        tombstoneStringAttribute("Spec of the string property", false),
					"spec_authentication": tombstoneSpecAuthentication(
						"Spec authentication of the string property"),
					"enum":        tombstoneListAttribute("Enum of the string property", types.StringType),
					"enum_colors": tombstoneMapAttribute("Enum colors of the string property", types.StringType),
				})),
				"number_props": tombstoneMapNestedAttribute("Number properties of the system blueprint", tombstoneProperty(map[string]schema.Attribute{
					"default":     tombstoneFloat64Attribute("Default of the number property"),
					"maximum":     tombstoneFloat64Attribute("Maximum of the number property"),
					"minimum":     tombstoneFloat64Attribute("Minimum of the number property"),
					"enum":        tombstoneListAttribute("Enum of the number property", types.Float64Type),
					"enum_colors": tombstoneMapAttribute("Enum colors of the number property", types.StringType),
				})),
				"boolean_props": tombstoneMapNestedAttribute("Boolean properties of the system blueprint", tombstoneProperty(map[string]schema.Attribute{
					"default": tombstoneBoolAttribute("Whether to make the boolean property true by default"),
				})),
				"array_props": tombstoneMapNestedAttribute("Array properties of the system blueprint", tombstoneProperty(map[string]schema.Attribute{
					"min_items": tombstoneInt64Attribute("Minimum number of items of the array property"),
					"max_items": tombstoneInt64Attribute("Maximum number of items of the array property"),
					"string_items": tombstoneSingleAttribute("String items of the array property", map[string]schema.Attribute{
						"format":      tombstoneStringAttribute("Format of the items", false),
						"default":     tombstoneListAttribute("Default of the items", types.StringType),
						"pattern":     tombstoneStringAttribute("Pattern of the string array items", false),
						"enum":        tombstoneListAttribute("Enum of the string array items", types.StringType),
						"enum_colors": tombstoneMapAttribute("Enum colors of the string array items", types.StringType),
					}),
					"number_items": tombstoneSingleAttribute("Number items of the array property", map[string]schema.Attribute{
						"default": tombstoneListAttribute("Default of the items", types.Float64Type),
					}),
					"boolean_items": tombstoneSingleAttribute("Boolean items of the array property", map[string]schema.Attribute{
						"default": tombstoneListAttribute("Default of the items", types.BoolType),
					}),
					"object_items": tombstoneSingleAttribute("Object items of the array property", map[string]schema.Attribute{
						"format":  tombstoneStringAttribute("Format of the object items", false),
						"default": tombstoneListAttribute("Default of the items", types.StringType),
					}),
				})),
				"object_props": tombstoneMapNestedAttribute("Object properties of the system blueprint", tombstoneProperty(map[string]schema.Attribute{
					"spec":    tombstoneStringAttribute("Spec of the object property", false),
					"format":  tombstoneStringAttribute("Format of the object property", false),
					"default": tombstoneStringAttribute("Default of the object property", false),
				})),
			}),
			"relations": tombstoneMapNestedAttribute("Relations of the system blueprint", map[string]schema.Attribute{
				"title":       tombstoneStringAttribute("Title of the relation", false),
				"description": tombstoneStringAttribute("Description of the relation", false),
				"target":      tombstoneStringAttribute("Target blueprint of the relation", true),
				"many":        tombstoneBoolAttribute("Whether to let the relation point to many entities"),
				"required":    tombstoneBoolAttribute("Whether to mark the relation as required"),
			}),
			"mirror_properties": tombstoneMapNestedAttribute("Mirror properties of the system blueprint", map[string]schema.Attribute{
				"path":  tombstoneStringAttribute("Path of the mirror property", true),
				"title": tombstoneStringAttribute("Title of the mirror property", false),
			}),
			"calculation_properties": tombstoneMapNestedAttribute("Calculation properties of the system blueprint", map[string]schema.Attribute{
				"calculation": tombstoneStringAttribute("Calculation of the calculation property", true),
				"type":        tombstoneStringAttribute("Type of the calculation property", true),
				"title":       tombstoneStringAttribute("Title of the calculation property", false),
				"description": tombstoneStringAttribute("Description of the calculation property", false),
				"icon":        tombstoneStringAttribute("Icon of the calculation property", false),
				"format":      tombstoneStringAttribute("Format of the calculation property", false),
				"date_format": tombstoneStringAttribute("Display format for date-time calculation properties", false),
				"colorized":   tombstoneBoolAttribute("Whether to colorize the calculation property"),
				"colors":      tombstoneMapAttribute("Colors of the calculation property", types.StringType),
				"spec":        tombstoneStringAttribute("Spec of the calculation property", false),
				"spec_authentication": tombstoneSpecAuthentication(
					"Spec authentication of the calculation property"),
				"items": tombstoneSingleAttribute("Items of an array calculation property", map[string]schema.Attribute{
					"type":   tombstoneStringAttribute("Type of the items", false),
					"format": tombstoneStringAttribute("Format of the items", false),
				}),
			}),
			"include_in_global_search": tombstoneBoolAttribute("Whether to include the entities of the system blueprint in global search"),
		},
	}
}
