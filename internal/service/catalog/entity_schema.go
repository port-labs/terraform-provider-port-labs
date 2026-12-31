// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Attribute descriptions shared by the resource, the data source, the list resource and the identity schema.
const entityBlueprintDescription = "Identifier of the blueprint that holds the entity. Use 1 to 100 characters: letters, digits and the characters `@_.+:\\/-`, but not `.` or `..`. " +
	"A blueprint starting with `_` is a system blueprint: the records of `_team` and `_user` belong to port_team, those of `_scorecard`, `_rule` and `_rule_result` to port_scorecard, " +
	"and port_entity refuses every system blueprint. Changing this replaces the entity."

const entityBlueprintReadDescription = "Identifier of the blueprint that holds the entity. Use 1 to 100 characters: letters, digits and the characters `@_.+:\\/-`, but not `.` or `..`. " +
	"System blueprints (identifiers starting with `_`) can be read."

const entityBlueprintListDescription = "Identifier of the blueprint whose entities to list. Use 1 to 100 characters: letters, digits and the characters `@_.+:\\/-`, but not `.` or `..`. " +
	"A blueprint starting with `_` is a system blueprint, managed by port_team, port_scorecard or Port, and is refused because a listed entity is meant to be imported into port_entity."

const entityIdentifierDescription = "Identifier of the entity. Use 1 to 1000 characters: letters, digits and the characters `@_.+:\\/='-`, but not `.` or `..`. " +
	"When unset, Port generates one. Changing a configured identifier replaces the entity."

const entityIdentifierReadDescription = "Identifier of the entity to read. Use 1 to 1000 characters: letters, digits and the characters `@_.+:\\/='-`, but not `.` or `..`."

const entityTitleDescription = "Title of the entity. Must be non-empty. Terraform manages the title only while it is set; removing it clears the title in Port."

const entityIconDescription = "Icon of the entity. Must be non-empty. Terraform manages the icon only while it is set; removing it clears the icon in Port."

const entityTeamsDescription = "Identifiers of the teams that own the entity: the identifier of each team's entity in the `_team` blueprint, which Port derives from the team name by replacing hyphens with underscores (the team `default-team` is `default_team`). " +
	"Port rejects an identifier that no team has. Each item must be non-empty. Terraform manages the teams only while this attribute is set; removing it clears them in Port."

const entityTeamsReadDescription = "Identifiers of the teams that own the entity (the identifiers of their entities in the `_team` blueprint), null when it has none."

const entityPropertiesDescription = "JSON document of the entity property values, an object keyed by blueprint property identifier. Use jsonencode() to build it. " +
	"Each key uses 1 to 100 characters: letters, digits and `@_=-`. Null values are rejected: omit a key to remove it. " +
	"Terraform manages only the keys you set; keys that other tools set are left untouched. Port checks the values against the blueprint at apply time, not at plan time."

const entityRelationsDescription = "JSON document of the entity relations, an object keyed by blueprint relation identifier. Use jsonencode() to build it. " +
	"Each key uses 1 to 100 characters: letters, digits and `@_=-`. Each value is a target identifier or a list of them (1 to 1000 characters each, with the characters allowed in `identifier`). " +
	"Null values and query objects are rejected. Terraform manages only the keys you set; keys that other tools set are left untouched."

const entityCreateMissingDescription = "Whether to create related entities that do not exist when relations name them. Port creates them empty and Terraform does not manage them. " +
	"Port never returns this value, so Terraform keeps the configured one; it is sent only when `true`."

const entityRunIDDescription = "Identifier of the Port action run that causes the write. Must be non-empty. Port never returns this value, so Terraform keeps the configured one."

const entityResourceDescription = "Manages a Port entity: one record of a blueprint, identified by `blueprint` and `identifier`. See also the `port_entity` data source and the `port_entity` list resource.\n\n" +
	"-> **Note:** Terraform owns the entity it creates and, inside it, only what you configure: `title`, `icon`, `teams` and each key of `properties` and `relations`. " +
	"Keys that other tools (the Port UI, integrations, actions) set are never read into state and never sent, so they survive updates. " +
	"Removing a configured attribute or key from the configuration clears it in Port.\n\n" +
	"~> **Note:** Changing `blueprint` or a configured `identifier` replaces the entity. Creating an entity never overwrites one that exists: apply fails and names the import command.\n\n" +
	"-> **Note:** Destroy deletes only this entity; entities that relate to it are kept. An entity that is already gone counts as deleted.\n\n" +
	"-> **Note:** Import with the resource identity (Terraform 1.12 or later) or the ID `<blueprint>,<identifier>`. After an import Terraform stores every value Port holds, but it owns only the attributes and keys in your configuration after the first apply. " +
	"If the imported entity already equals the configuration there is nothing to apply, so a key another tool adds later appears once as a removal in the next plan; that apply sends nothing for it and records ownership.\n\n" +
	"-> **Note:** The blueprint schema is not fetched at plan time, so a blueprint and its entities can be created in one apply; refresh reads Port. " +
	"A value whose type does not match the blueprint property fails at apply with an error on `properties` or `relations`.\n\n" +
	"~> **Note:** System blueprints, whose identifiers start with `_`, are refused at plan: use `port_team` for `_team` and `_user`, and `port_scorecard` for `_scorecard`, `_rule` and `_rule_result`.\n\n" +
	"~> **Note:** `create_missing_related_entities` creates entities that Terraform does not manage. A create whose outcome is uncertain (a server error or a lost connection) is reported and never retried or adopted: check Port and import the entity if it exists.\n\n" +
	"-> **Note:** Reading needs the `read:entities` scope; the write routes declare no scope in the API contract. List resources need Terraform 1.14 or later."

const entityDataSourceDescription = "Provides details about a Port entity, read by `blueprint` and `identifier`. It fails when the entity does not exist. " +
	"See also the `port_entity` resource.\n\n" +
	"-> **Note:** `properties` and `relations` hold every key Port returns with a value; reading needs the `read:entities` scope."

const entityListResourceDescription = "Lists the entities of a Port blueprint, each with its identity and a display name (the title, else the identifier). " +
	"See also the `port_entity` resource.\n\n" +
	"-> **Note:** The list reads every entity of the blueprint in one call without pagination, so a large blueprint is slow. Reading needs the `read:entities` scope. " +
	"With `include_resource` each result also carries the values for import."

func entityResourceSchema() resourceschema.Schema {
	return resourceschema.Schema{
		Version:             0,
		Description:         entityResourceDescription,
		MarkdownDescription: entityResourceDescription,
		Attributes: map[string]resourceschema.Attribute{
			"blueprint": resourceschema.StringAttribute{
				Required:            true,
				Description:         entityBlueprintDescription,
				MarkdownDescription: entityBlueprintDescription,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{EntityBlueprint{}},
			},
			"identifier": resourceschema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Description:         entityIdentifierDescription,
				MarkdownDescription: entityIdentifierDescription,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()},
				Validators:          []validator.String{EntityIdentifier{}},
			},
			"title": resourceschema.StringAttribute{
				Optional:            true,
				Description:         entityTitleDescription,
				MarkdownDescription: entityTitleDescription,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"icon": resourceschema.StringAttribute{
				Optional:            true,
				Description:         entityIconDescription,
				MarkdownDescription: entityIconDescription,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"teams": resourceschema.SetAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				Description:         entityTeamsDescription,
				MarkdownDescription: entityTeamsDescription,
				Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
			},
			"properties": resourceschema.StringAttribute{
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				Description:         entityPropertiesDescription,
				MarkdownDescription: entityPropertiesDescription,
				Validators:          []validator.String{EntityJSONObject{}},
			},
			"relations": resourceschema.StringAttribute{
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				Description:         entityRelationsDescription,
				MarkdownDescription: entityRelationsDescription,
				Validators:          []validator.String{EntityJSONObject{Relations: true}},
			},
			"create_missing_related_entities": resourceschema.BoolAttribute{
				Optional:            true,
				Description:         entityCreateMissingDescription,
				MarkdownDescription: entityCreateMissingDescription,
			},
			"run_id": resourceschema.StringAttribute{
				Optional:            true,
				Description:         entityRunIDDescription,
				MarkdownDescription: entityRunIDDescription,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func entityIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"blueprint": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       "Identifier of the blueprint that holds the entity.",
			},
			"identifier": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       "Identifier of the entity.",
			},
		},
	}
}

func entityDataSourceSchema() schema.Schema {
	return schema.Schema{
		Description:         entityDataSourceDescription,
		MarkdownDescription: entityDataSourceDescription,
		Attributes: map[string]schema.Attribute{
			"blueprint": schema.StringAttribute{
				Required:            true,
				Description:         entityBlueprintReadDescription,
				MarkdownDescription: entityBlueprintReadDescription,
				Validators:          []validator.String{EntityBlueprint{AllowSystem: true}},
			},
			"identifier": schema.StringAttribute{
				Required:            true,
				Description:         entityIdentifierReadDescription,
				MarkdownDescription: entityIdentifierReadDescription,
				Validators:          []validator.String{EntityIdentifier{}},
			},
			"title": schema.StringAttribute{
				Computed:            true,
				Description:         "Title of the entity, null when it has none.",
				MarkdownDescription: "Title of the entity, null when it has none.",
			},
			"icon": schema.StringAttribute{
				Computed:            true,
				Description:         "Icon of the entity, null when it has none.",
				MarkdownDescription: "Icon of the entity, null when it has none.",
			},
			"teams": schema.SetAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				Description:         entityTeamsReadDescription,
				MarkdownDescription: entityTeamsReadDescription,
			},
			"properties": schema.StringAttribute{
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of the property values Port holds for the entity, without null values. Use jsondecode() to read it.",
				MarkdownDescription: "JSON document of the property values Port holds for the entity, without null values. Use jsondecode() to read it.",
			},
			"relations": schema.StringAttribute{
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of the relations Port holds for the entity, without null values. Use jsondecode() to read it.",
				MarkdownDescription: "JSON document of the relations Port holds for the entity, without null values. Use jsondecode() to read it.",
			},
		},
	}
}

func entityListSchema() listschema.Schema {
	return listschema.Schema{
		Description:         entityListResourceDescription,
		MarkdownDescription: entityListResourceDescription,
		Attributes: map[string]listschema.Attribute{
			"blueprint": listschema.StringAttribute{
				Required:            true,
				Description:         entityBlueprintListDescription,
				MarkdownDescription: entityBlueprintListDescription,
				Validators:          []validator.String{EntityBlueprint{}},
			},
		},
	}
}
