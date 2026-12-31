// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/port-experimental/port_labs_tf_provider/internal/provider/validate"
)

const blueprintDocsLinkRelations = "https://docs.port.io/context-lake/data-model/setup-blueprint/relate-blueprints"
const blueprintDocsLinkProperties = "https://docs.port.io/context-lake/data-model/setup-blueprint/properties/overview"
const blueprintDocsLinkMirror = "https://docs.port.io/context-lake/data-model/setup-blueprint/properties/mirror-property/"
const blueprintDocsLinkCalculation = "https://docs.port.io/context-lake/data-model/setup-blueprint/properties/calculation-property/"

const blueprintResourceIdentifierDescription = "Identifier of the blueprint. Changing this replaces the blueprint, which deletes its entities. " +
	"Must be 1 to 100 characters from letters, digits, and `@_.+:\\/-`, and not `.` or `..`. " +
	"Identifiers that start with `_` are Port system blueprints managed by other resources (`port_team`, `port_scorecard`, `port_blueprint_extension`) and are refused."

const blueprintDataSourceIdentifierDescription = "Identifier of the blueprint to read. " +
	"Must be 1 to 100 characters from letters, digits, and `@_.+:\\/-`, and not `.` or `..`."

const blueprintTitleDescription = "Title of the blueprint shown in the Port catalog. Must be 1 to 100 characters."

const blueprintDescriptionDescription = "Description of the blueprint. Must be 1 to 200 characters. Removing it from configuration clears the description."

const blueprintIconDescription = "Icon of the blueprint. Must be non-empty. Removing it from configuration clears the icon."

const blueprintSchemaDescription = "JSON document of the properties this resource owns, with the API fields `properties` and `required`. " +
	"Use jsonencode() to build it. `properties` is required and maps each property identifier (1 to 100 characters from letters, digits, and `@_=-\\`) " +
	"to an object that sets `type` (`string`, `number`, `boolean`, `object`, or `array`) and may set `format`, `title`, `description`, `icon`, and the other property fields; " +
	"`required` lists the identifiers of required properties. Properties Port or other tools add are left as they are. See [properties](" + blueprintDocsLinkProperties + "). " +
	"Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan. " +
	"Port also keeps the `required` entries it has, so removing an identifier from `required` while the property stays fails at plan; remove the property instead."

const blueprintRelationsDescription = "JSON document of the relations this resource owns. Use jsonencode() to build it. " +
	"Each key is a relation identifier (1 to 100 characters from letters, digits, and `@_=-\\`) whose value is an object that sets `target`, the blueprint identifier, " +
	"and may set `required`, `many`, `title`, `description`, `type`, and `union`; `union` needs `many` to be true. " +
	"A target that does not exist is rejected by Port at apply. See [relations](" + blueprintDocsLinkRelations + "). " +
	"Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan."

const blueprintMirrorDescription = "JSON document of the mirror properties this resource owns. Use jsonencode() to build it. " +
	"Each key is a property identifier (1 to 100 characters from letters, digits, and `@_=-\\`) whose value is an object that sets `path`, " +
	"relation identifiers separated by dots that end in a property, and may set `title`. A path Port rejects fails at apply. See [mirror properties](" + blueprintDocsLinkMirror + "). " +
	"Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan."

const blueprintCalculationDescription = "JSON document of the calculation properties this resource owns. Use jsonencode() to build it. " +
	"Each key is a property identifier (1 to 100 characters from letters, digits, and `@_=-\\`) whose value is an object that sets `calculation`, a JQ expression, " +
	"and `type` (`string`, `number`, `boolean`, `object`, or `array`), and may set `format`, `title`, `description`, `icon`, and the other calculation fields. " +
	"See [calculation properties](" + blueprintDocsLinkCalculation + "). " +
	"Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan."

const blueprintOwnershipDescription = "JSON document of how entities of the blueprint get their owning teams. Use jsonencode() to build it. " +
	"`type` is `Direct` or `Inherited`; `Inherited` requires `path`, the relations that lead to a blueprint with `Direct` ownership, and `Direct` does not allow it. " +
	"`title` is at most 100 characters. Removing the document from configuration resets the ownership to `Direct` with the default title. " +
	"Port's PATCH rejects a null for a nested field, so ownership cannot go from `Inherited` to `Direct` in place (it would drop `path`): change `path` and `title` in place, " +
	"or replace the blueprint with `terraform apply -replace=port_blueprint.<name>`, which deletes its entities."

const blueprintChangelogDescription = "JSON document of where the changelog of the blueprint is sent. Use jsonencode() to build it. " +
	"`type` is `WEBHOOK` or `KAFKA`; `WEBHOOK` requires `url` and may set `agent`, and `KAFKA` allows no other key. " +
	"Port cannot remove a destination once it is set, so removing it from configuration fails at plan. " +
	"Port's PATCH rejects a null for a nested field, so it cannot switch between `WEBHOOK` and `KAFKA` or lose `url` or `agent` in place: change the `url` and `agent` values in place, " +
	"or replace the blueprint with `terraform apply -replace=port_blueprint.<name>`, which deletes its entities."

const blueprintIncludeInGlobalSearchDescription = "Whether to include the entities of the blueprint in global search. It overrides the organization setting; " +
	"removing it from configuration clears the override."

const blueprintCreateCatalogPageDescription = "Whether to create a catalog page for the blueprint under Interface. It is sent on create only, and Port never returns it. Default value: `false`."

const blueprintAllowPropertyTypeChangeDescription = "Whether to allow a change of a property `type` in `schema`. Changing the type of a property deletes its values on every entity, " +
	"so the change is rejected at plan unless this is `true`. It is a provider-only setting that Port never returns; omitting it is the same as `false`."

const blueprintForceDescription = "Whether to adopt configured keys that already exist in Port and are not managed by this resource. " +
	"By default, such a key fails the apply, naming the key. With `true`, the configured definition is merged over the existing one and the key becomes managed by this resource. " +
	"It is a provider-only setting that Port never returns; omitting it is the same as `false`."

const blueprintOwnershipNote = "~> **Note:** Changing `identifier` replaces the blueprint, and Port deletes its entities with it. Every other argument updates in place.\n\n" +
	"!> **Note:** Removing a property, mirror property, calculation property, or relation from configuration deletes its values on every entity, and so does changing a property `type`. " +
	"A `type` change needs `allow_property_type_change = true`. The same applies to renaming a key, which is a removal plus an addition.\n\n" +
	"-> **Note:** This resource owns only the keys it configures. A property, relation, mirror property, or calculation property that another tool adds (an integration, the Port UI) stays in Port and never enters state. " +
	"A configured key that already exists in Port and is not managed by this resource fails at apply, naming the key, unless `force` is `true`, which adopts it. " +
	"Removing a configured key from configuration removes it from Port. Destroying the resource deletes the blueprint, together with the keys other tools added.\n\n" +
	"-> **Note:** After import, no key is owned yet. The first apply records the keys in configuration as owned, and keys that are not in configuration drop out of state without being sent to Port.\n\n" +
	"-> **Note:** `aggregation_properties` belong to `port_aggregation_properties`, and permissions to `port_blueprint_permissions`. " +
	"A relation can be configured here or in `port_blueprint_relation`, never both for one key; use the relation resource when two blueprints point at each other.\n\n" +
	"-> **Note:** Identifiers that start with `_` are Port system blueprints and are refused at plan. " +
	"Use `port_team` for teams, `port_scorecard` for scorecards, and `port_blueprint_extension` for other system blueprints.\n\n" +
	"~> **Note:** Destroy fails while the blueprint has entities and never deletes them. Delete the entities first. " +
	"A relation target or a mirror property path that Port rejects, and a `schema` that does not match the entities, fail at apply and not at plan.\n\n" +
	"-> **Note:** Reading needs the `read:blueprints` scope. Identity needs Terraform v1.12.0 or later."

func blueprintResourceSchema() schema.Schema {
	return schema.Schema{
		Description: "Manages a Port blueprint: the data model of one kind of catalog entity.",
		MarkdownDescription: "Manages a Port blueprint: the data model of one kind of catalog entity. " +
			"Update sends only the keys that changed, so keys other tools add are kept. To read a blueprint, see the `port_blueprint` data source; " +
			"see the [API reference](https://docs.port.io/api-reference/create-a-blueprint).\n\n" + blueprintOwnershipNote,
		Attributes: map[string]schema.Attribute{
			"allow_property_type_change": schema.BoolAttribute{
				Description:         blueprintAllowPropertyTypeChangeDescription,
				MarkdownDescription: blueprintAllowPropertyTypeChangeDescription,
				Optional:            true,
			},
			"calculation_properties": schema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         blueprintCalculationDescription,
				MarkdownDescription: blueprintCalculationDescription,
				Optional:            true,
				Validators:          []validator.String{validate.BlueprintDocument(validate.BlueprintCalculationPropertiesDocument)},
			},
			"changelog_destination": schema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         blueprintChangelogDescription,
				MarkdownDescription: blueprintChangelogDescription,
				Optional:            true,
				Validators:          []validator.String{validate.BlueprintDocument(validate.BlueprintChangelogDestinationDocument)},
			},
			"create_catalog_page": schema.BoolAttribute{
				Description:         blueprintCreateCatalogPageDescription,
				MarkdownDescription: blueprintCreateCatalogPageDescription,
				Optional:            true,
			},
			"created_at": schema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         "Time the blueprint was created, in RFC 3339 format.",
				MarkdownDescription: "Time the blueprint was created, in RFC 3339 format.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_by": schema.StringAttribute{
				Description:         "User or credential that created the blueprint.",
				MarkdownDescription: "User or credential that created the blueprint.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"description": schema.StringAttribute{
				Description:         blueprintDescriptionDescription,
				MarkdownDescription: blueprintDescriptionDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 200)},
			},
			"force": schema.BoolAttribute{
				Description:         blueprintForceDescription,
				MarkdownDescription: blueprintForceDescription,
				Optional:            true,
			},
			"icon": schema.StringAttribute{
				Description:         blueprintIconDescription,
				MarkdownDescription: blueprintIconDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"identifier": schema.StringAttribute{
				Description:         blueprintResourceIdentifierDescription,
				MarkdownDescription: blueprintResourceIdentifierDescription,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					validate.BlueprintIdentifier(),
					validate.BlueprintOwnedIdentifier(),
				},
			},
			"include_in_global_search": schema.BoolAttribute{
				Description:         blueprintIncludeInGlobalSearchDescription,
				MarkdownDescription: blueprintIncludeInGlobalSearchDescription,
				Optional:            true,
			},
			"mirror_properties": schema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         blueprintMirrorDescription,
				MarkdownDescription: blueprintMirrorDescription,
				Optional:            true,
				Validators:          []validator.String{validate.BlueprintDocument(validate.BlueprintMirrorPropertiesDocument)},
			},
			"ownership": schema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         blueprintOwnershipDescription,
				MarkdownDescription: blueprintOwnershipDescription,
				Optional:            true,
				Validators:          []validator.String{validate.BlueprintDocument(validate.BlueprintOwnershipDocument)},
			},
			"relations": schema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         blueprintRelationsDescription,
				MarkdownDescription: blueprintRelationsDescription,
				Optional:            true,
				Validators:          []validator.String{validate.BlueprintDocument(validate.BlueprintRelationsDocument)},
			},
			"schema": schema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         blueprintSchemaDescription,
				MarkdownDescription: blueprintSchemaDescription,
				Required:            true,
				Validators:          []validator.String{validate.BlueprintDocument(validate.BlueprintSchemaDocument)},
			},
			"title": schema.StringAttribute{
				Description:         blueprintTitleDescription,
				MarkdownDescription: blueprintTitleDescription,
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"updated_at": schema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         "Time the blueprint was last updated, in RFC 3339 format. It changes on every write.",
				MarkdownDescription: "Time the blueprint was last updated, in RFC 3339 format. It changes on every write.",
				Computed:            true,
			},
			"updated_by": schema.StringAttribute{
				Description:         "User or credential that last updated the blueprint. It changes on every write.",
				MarkdownDescription: "User or credential that last updated the blueprint. It changes on every write.",
				Computed:            true,
			},
		},
	}
}

func blueprintDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		Description: "Provides details about a Port blueprint, looked up by its identifier.",
		MarkdownDescription: "Provides details about a Port blueprint, looked up by its identifier. The read fails when the blueprint does not exist. " +
			"Every key of the blueprint is returned, including keys other tools added and system blueprints such as `_user`. " +
			"To manage a blueprint, see the `port_blueprint` resource.",
		Attributes: map[string]dschema.Attribute{
			"aggregation_properties": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of the aggregation properties of the blueprint. Managed by `port_aggregation_properties`.",
				MarkdownDescription: "JSON document of the aggregation properties of the blueprint. Managed by `port_aggregation_properties`.",
				Computed:            true,
			},
			"calculation_properties": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of every calculation property of the blueprint.",
				MarkdownDescription: "JSON document of every calculation property of the blueprint.",
				Computed:            true,
			},
			"changelog_destination": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of where the changelog of the blueprint is sent.",
				MarkdownDescription: "JSON document of where the changelog of the blueprint is sent.",
				Computed:            true,
			},
			"created_at": dschema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         "Time the blueprint was created, in RFC 3339 format.",
				MarkdownDescription: "Time the blueprint was created, in RFC 3339 format.",
				Computed:            true,
			},
			"created_by": dschema.StringAttribute{
				Description:         "User or credential that created the blueprint.",
				MarkdownDescription: "User or credential that created the blueprint.",
				Computed:            true,
			},
			"description": dschema.StringAttribute{
				Description:         "Description of the blueprint.",
				MarkdownDescription: "Description of the blueprint.",
				Computed:            true,
			},
			"icon": dschema.StringAttribute{
				Description:         "Icon of the blueprint.",
				MarkdownDescription: "Icon of the blueprint.",
				Computed:            true,
			},
			"identifier": dschema.StringAttribute{
				Description:         blueprintDataSourceIdentifierDescription,
				MarkdownDescription: blueprintDataSourceIdentifierDescription,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					validate.BlueprintIdentifier(),
				},
			},
			"include_in_global_search": dschema.BoolAttribute{
				Description:         "Whether the entities of the blueprint are included in global search.",
				MarkdownDescription: "Whether the entities of the blueprint are included in global search.",
				Computed:            true,
			},
			"mirror_properties": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of every mirror property of the blueprint.",
				MarkdownDescription: "JSON document of every mirror property of the blueprint.",
				Computed:            true,
			},
			"ownership": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of how entities of the blueprint get their owning teams.",
				MarkdownDescription: "JSON document of how entities of the blueprint get their owning teams.",
				Computed:            true,
			},
			"relations": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of every relation of the blueprint.",
				MarkdownDescription: "JSON document of every relation of the blueprint.",
				Computed:            true,
			},
			"schema": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of every property of the blueprint, with the API fields `properties` and `required`.",
				MarkdownDescription: "JSON document of every property of the blueprint, with the API fields `properties` and `required`.",
				Computed:            true,
			},
			"title": dschema.StringAttribute{
				Description:         "Title of the blueprint.",
				MarkdownDescription: "Title of the blueprint.",
				Computed:            true,
			},
			"updated_at": dschema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         "Time the blueprint was last updated, in RFC 3339 format.",
				MarkdownDescription: "Time the blueprint was last updated, in RFC 3339 format.",
				Computed:            true,
			},
			"updated_by": dschema.StringAttribute{
				Description:         "User or credential that last updated the blueprint.",
				MarkdownDescription: "User or credential that last updated the blueprint.",
				Computed:            true,
			},
		},
	}
}

func blueprintIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				Description:       "Identifier of the blueprint.",
				RequiredForImport: true,
			},
		},
	}
}
