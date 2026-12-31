// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/provider/validate"
)

var blueprintExtensionIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/-]+$`)

var blueprintExtensionRequiredPropertyPattern = regexp.MustCompile(`^[A-Za-z0-9@_=\\-]+$`)

const blueprintExtensionResourceDescription = "Manages properties, relations, mirror properties, calculation properties, required property names, " +
	"and the global search setting of an existing blueprint that Terraform does not create, such as a system blueprint " +
	"(`_user`, `_team`) or a blueprint created by an integration. The resource writes only the keys named in its " +
	"configuration and never creates, replaces, or deletes the blueprint.\n\n" +
	"~> **Note:** Port-managed keys of a system blueprint cannot be changed. Setting one fails at apply and names the key. " +
	"A key that already exists on the blueprint and is not managed by this resource also fails at apply unless `force` is `true`.\n\n" +
	"!> **Note:** Removing a property or relation from the configuration, or destroying the resource, removes it from the blueprint " +
	"and deletes the property values on every entity. Changing the `type` of a property or the `union` of a relation fails at plan: " +
	"remove the key in one apply and add it in the next.\n\n" +
	"~> **Note:** Use `port_blueprint` with its own inline attributes for a blueprint that Terraform creates, `port_blueprint_relation` " +
	"for a relation of a blueprint managed by `port_blueprint`, and `port_aggregation_properties` for aggregation properties. " +
	"Do not manage the same key with two resources. This resource extends the `_team` and `_scorecard` system blueprints but never their entities, " +
	"which belong to `port_team` and `port_scorecard`.\n\n" +
	"-> **Note:** Destroy resets only the keys this resource manages (set to `null` in Port) and never deletes the blueprint. " +
	"Keys that other tools own are never read into state and never sent. A name left in `schema.required` after its property is removed " +
	"stays in Port, because Port merges that array and cannot remove a name from it; a warning names it.\n\n" +
	"-> **Note:** After an import, the first plan records the keys in your configuration that already exist in Port as managed, so a later " +
	"change or destroy resets them. Keys that exist in Port but not in the configuration are never sent, not even as `null`, and leave state on the first apply. " +
	"A destroy that follows an import without any apply cannot rely on that record: it removes the resource from state, leaves the keys in Port, and warns naming them.\n\n" +
	"-> **Note:** Reading needs the `read:blueprints` scope. The Port API declares no write scope for blueprints. " +
	"Resource identity needs Terraform v1.12.0 or later."

const blueprintExtensionDataSourceDescription = "Provides details about the properties, relations, mirror properties, calculation properties, " +
	"required property names, and global search setting of an existing blueprint, excluding the keys Port manages on a system blueprint. " +
	"The data source fails when the blueprint does not exist."

const blueprintExtensionIdentifierDescription = "Identifier of the existing blueprint to extend. Changing this replaces the blueprint extension. " +
	"Uses letters, digits, and the characters `@_.+:\\/-`, is 1 to 100 characters long, and is not `.` or `..`."

const blueprintExtensionDataSourceIdentifierDescription = "Identifier of the blueprint to read. " +
	"Uses letters, digits, and the characters `@_.+:\\/-`, is 1 to 100 characters long, and is not `.` or `..`."

const blueprintExtensionKeyRule = "Keys use letters, digits, and the characters `@_=-` and are at most 100 characters long. " +
	"Every value is an object; null values are rejected, so omit a key to remove it. " +
	"Port merges the fields of an existing entry and cannot clear one, so removing a field from an entry (for example `description`) is rejected at plan time; set a new value, or remove the key in one apply and add it again in the next."

const blueprintExtensionPropertiesDescription = "JSON document of the properties to add to the blueprint, keyed by property identifier. " +
	"Use jsonencode() to build it. Each value is a property definition in the Port API shape with a required `type` (`string`, `number`, `boolean`, `object`, or `array`), " +
	"an optional `format` (`date-time`, `url`, `email`, `idn-email`, `ipv4`, `ipv6`, `markdown`, `yaml`, `user`, `blueprints`, `team`, `timer`, `duration`, `proto`, `labeled-url`, or `label`), " +
	"and an optional `title` of at most 100 characters. " + blueprintExtensionKeyRule

const blueprintExtensionRequiredPropertiesDescription = "Names of the properties from `properties` that entities must set. " +
	"Contains at least one name; each name is a key of `properties`, uses letters, digits, and the characters `@_=-`, and is 1 to 100 characters long. " +
	"Required names that Port manages on a system blueprint are kept. " +
	"Port has no per-name update for the required list, so this resource sends the complete list; another tool that changes it at the same moment can lose that change. " +
	"Port merges the list and rejects a null for it, so a name cannot be removed while its property stays: the plan fails with `Required name cannot be removed in place`; remove the property in the same apply instead, and Port can keep the name in its list."

const blueprintExtensionRelationsDescription = "JSON document of the relations to add to the blueprint, keyed by relation identifier. " +
	"Use jsonencode() to build it. Each value needs `target` (blueprint identifier), `required`, and `many`, and may set `title` (at most 100 characters), `description`, `type`, and `union` (needs `many` to be `true`). " +
	blueprintExtensionKeyRule

const blueprintExtensionMirrorPropertiesDescription = "JSON document of the mirror properties to add to the blueprint, keyed by mirror property identifier. " +
	"Use jsonencode() to build it. Each value needs a dotted `path` such as `team.name` and may set a `title` of at most 100 characters. " +
	blueprintExtensionKeyRule

const blueprintExtensionCalculationPropertiesDescription = "JSON document of the calculation properties to add to the blueprint, keyed by calculation property identifier. " +
	"Use jsonencode() to build it. Each value needs `calculation` and `type` (`string`, `number`, `boolean`, `object`, or `array`) and may set " +
	"`title` (at most 100 characters), `description`, `icon`, `format` (`date-time`, `url`, `email`, `idn-email`, `ipv4`, `ipv6`, `markdown`, `yaml`, `user`, `team`, `duration`, `proto`, `labeled-url`, or `label`), `dateFormat`, `spec`, `specAuthentication`, `labelConfig`, `colorized`, `colors`, and `items`. " +
	blueprintExtensionKeyRule

const blueprintExtensionIncludeInGlobalSearchDescription = "Whether to include the entities of the blueprint in global search. " +
	"When set, this resource manages the setting; removing it from the configuration clears the override in Port."

const blueprintExtensionForceDescription = "Whether to take over keys that already exist on the blueprint and are not managed by this resource. " +
	"Without it, such a key fails at apply. Terraform stores the value only; Port does not return it. Keys that Port manages on a system blueprint can never be taken over."

const blueprintExtensionDataSourcePropertiesDescription = "JSON document of the properties of the blueprint, keyed by property identifier, without the keys Port manages on a system blueprint."

const blueprintExtensionDataSourceRequiredPropertiesDescription = "Names of the required properties of the blueprint, without the names Port manages on a system blueprint."

const blueprintExtensionDataSourceRelationsDescription = "JSON document of the relations of the blueprint, keyed by relation identifier, without the keys Port manages on a system blueprint."

const blueprintExtensionDataSourceMirrorPropertiesDescription = "JSON document of the mirror properties of the blueprint, keyed by mirror property identifier, without the keys Port manages on a system blueprint."

const blueprintExtensionDataSourceCalculationPropertiesDescription = "JSON document of the calculation properties of the blueprint, keyed by calculation property identifier, without the keys Port manages on a system blueprint."

const blueprintExtensionDataSourceIncludeInGlobalSearchDescription = "Whether the entities of the blueprint are included in global search."

const blueprintExtensionIdentityDescription = "Identifier of the blueprint that is extended."

func blueprintExtensionResourceSchema() schema.Schema {
	return schema.Schema{
		Version:             0,
		Description:         blueprintExtensionResourceDescription,
		MarkdownDescription: blueprintExtensionResourceDescription,
		Attributes: map[string]schema.Attribute{
			"identifier": schema.StringAttribute{
				Description:         blueprintExtensionIdentifierDescription,
				MarkdownDescription: blueprintExtensionIdentifierDescription,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(blueprintExtensionIdentifierPattern, "must use letters, digits, and the characters @_.+:\\/-"),
					stringvalidator.NoneOf(".", ".."),
				},
			},
			"properties": schema.StringAttribute{
				Description:         blueprintExtensionPropertiesDescription,
				MarkdownDescription: blueprintExtensionPropertiesDescription,
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{validate.BlueprintExtensionPropertiesJSON{}},
			},
			"required_properties": schema.SetAttribute{
				Description:         blueprintExtensionRequiredPropertiesDescription,
				MarkdownDescription: blueprintExtensionRequiredPropertiesDescription,
				Optional:            true,
				ElementType:         types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(
						stringvalidator.LengthBetween(1, 100),
						stringvalidator.RegexMatches(blueprintExtensionRequiredPropertyPattern, "must use letters, digits, and the characters @_=-"),
					),
				},
			},
			"relations": schema.StringAttribute{
				Description:         blueprintExtensionRelationsDescription,
				MarkdownDescription: blueprintExtensionRelationsDescription,
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{validate.BlueprintExtensionRelationsJSON{}},
			},
			"mirror_properties": schema.StringAttribute{
				Description:         blueprintExtensionMirrorPropertiesDescription,
				MarkdownDescription: blueprintExtensionMirrorPropertiesDescription,
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{validate.BlueprintExtensionMirrorPropertiesJSON{}},
			},
			"calculation_properties": schema.StringAttribute{
				Description:         blueprintExtensionCalculationPropertiesDescription,
				MarkdownDescription: blueprintExtensionCalculationPropertiesDescription,
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{validate.BlueprintExtensionCalculationPropertiesJSON{}},
			},
			"include_in_global_search": schema.BoolAttribute{
				Description:         blueprintExtensionIncludeInGlobalSearchDescription,
				MarkdownDescription: blueprintExtensionIncludeInGlobalSearchDescription,
				Optional:            true,
			},
			"force": schema.BoolAttribute{
				Description:         blueprintExtensionForceDescription,
				MarkdownDescription: blueprintExtensionForceDescription,
				Optional:            true,
			},
		},
	}
}

func blueprintExtensionIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				Description:       blueprintExtensionIdentityDescription,
				RequiredForImport: true,
			},
		},
	}
}

func blueprintExtensionDataSourceSchema() datasourceschema.Schema {
	return datasourceschema.Schema{
		Description:         blueprintExtensionDataSourceDescription,
		MarkdownDescription: blueprintExtensionDataSourceDescription,
		Attributes: map[string]datasourceschema.Attribute{
			"identifier": datasourceschema.StringAttribute{
				Description:         blueprintExtensionDataSourceIdentifierDescription,
				MarkdownDescription: blueprintExtensionDataSourceIdentifierDescription,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(blueprintExtensionIdentifierPattern, "must use letters, digits, and the characters @_.+:\\/-"),
					stringvalidator.NoneOf(".", ".."),
				},
			},
			"properties": datasourceschema.StringAttribute{
				Description:         blueprintExtensionDataSourcePropertiesDescription,
				MarkdownDescription: blueprintExtensionDataSourcePropertiesDescription,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"required_properties": datasourceschema.SetAttribute{
				Description:         blueprintExtensionDataSourceRequiredPropertiesDescription,
				MarkdownDescription: blueprintExtensionDataSourceRequiredPropertiesDescription,
				Computed:            true,
				ElementType:         types.StringType,
			},
			"relations": datasourceschema.StringAttribute{
				Description:         blueprintExtensionDataSourceRelationsDescription,
				MarkdownDescription: blueprintExtensionDataSourceRelationsDescription,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"mirror_properties": datasourceschema.StringAttribute{
				Description:         blueprintExtensionDataSourceMirrorPropertiesDescription,
				MarkdownDescription: blueprintExtensionDataSourceMirrorPropertiesDescription,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"calculation_properties": datasourceschema.StringAttribute{
				Description:         blueprintExtensionDataSourceCalculationPropertiesDescription,
				MarkdownDescription: blueprintExtensionDataSourceCalculationPropertiesDescription,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"include_in_global_search": datasourceschema.BoolAttribute{
				Description:         blueprintExtensionDataSourceIncludeInGlobalSearchDescription,
				MarkdownDescription: blueprintExtensionDataSourceIncludeInGlobalSearchDescription,
				Computed:            true,
			},
		},
	}
}
