// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/provider/validate"
)

const blueprintPermissionsUsersDescription = "Emails of users who are allowed to perform the action. Each item must be non-empty. " +
	"Default value: `[]`."

const blueprintPermissionsRolesDescription = "Roles that are allowed to perform the action. Each item must be non-empty. " +
	"Default value: `[]`."

const blueprintPermissionsTeamsDescription = "Teams that are allowed to perform the action. Each item must be non-empty. " +
	"Default value: `[]`."

const blueprintPermissionsOwnedByTeamDescription = "Whether to determine access by team ownership instead of roles or direct assignment. " +
	"When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`."

const blueprintPermissionsReadOwnedByTeamDescription = "Whether to determine access by team ownership instead of roles or direct assignment. " +
	"When `true`, every user can perform the action on entities that belong to their teams. " +
	"When omitted, Port decides the value and Terraform stores what Port returns."

const blueprintPermissionsPolicyDescription = "JSON Entities query that limits which entities the action applies to. " +
	"Use `jsonencode()` to build it. Must be a JSON object with `combinator` (`and` or `or`) and `rules`; " +
	"each rule uses the keys and operators of one rule type in the Port Entities query, " +
	"and a nested group has the same shape. Port evaluates it, so a property or relation that does not exist fails at apply. " +
	"Key order and whitespace do not matter."

const blueprintPermissionsKeysDescription = "Keys must match `^[A-Za-z0-9@_=\\-]+$` and be at most 100 characters; a key starting with `$` is rejected."

const blueprintPermissionsAssigneeSentence = "Who is allowed to perform the action: users, roles and teams, or the owning team."

const blueprintPermissionsDocsLink = "https://docs.port.io/context-lake/consuming-the-lake/govern-data-access/examples/"

const blueprintPermissionsResourceDescription = "Manages the [catalog permissions](" + blueprintPermissionsDocsLink + ") of a Port blueprint: " +
	"who can read, register, update and unregister its entities, and who can update individual properties and relations. " +
	"To read the permissions without managing them, use the `port_blueprint_permissions` data source.\n\n" +
	"-> **Note:** A blueprint has permissions from the moment it is created, so Create takes over the keys this resource models " +
	"and overwrites them; it never fails because permissions already exist. Use one `port_blueprint_permissions` resource per blueprint: " +
	"two resources for the same blueprint overwrite each other.\n\n" +
	"~> **Note:** Changing `blueprint_identifier` replaces the resource.\n\n" +
	"~> **Note:** Destroying this resource removes it from Terraform state only. Port has no API to delete permissions " +
	"or reset them to defaults, so they stay in Port as last applied, and Terraform shows a warning.\n\n" +
	"-> **Note:** `entities.read` is optional because Port returns a default when it was never set. Terraform keeps Port's value in state; " +
	"removing `read` from the configuration stops managing it and leaves Port's value as it is.\n\n" +
	"-> **Note:** Port merges `update_properties` and `update_relations` by key, so Terraform writes only the keys declared here. " +
	"A key removed from the configuration is reset to an entry with no users, roles or teams, which is Port's default, " +
	"but only when this resource wrote that key earlier (it records them in private state). " +
	"Keys set elsewhere (for example in the Port UI) are never sent, and a refresh never adds them to state. " +
	"Import reads the existing entries that have users, roles or teams into state: those the configuration does not declare show as a one-time difference and are not written. " +
	"Entries Port adds for the blueprint's own properties and relations with no users, roles or teams are Port's default and are not stored unless declared.\n\n" +
	"-> **Note:** This resource does not manage `readProperties` (property-level read restrictions) and never sends it.\n\n" +
	"-> **Note:** Port validates users, roles, teams, property keys, relation keys and `policy` rules when it receives them. " +
	"A value that does not exist fails at apply with an error on `entities`, not at plan.\n\n" +
	"-> **Note:** Reading permissions needs the `read:blueprints` scope. The Port API declares no scope for updating them.\n\n" +
	"-> **Note:** `users`, `roles` and `teams` are sets, so their order does not matter. " +
	"Resource identity needs Terraform 1.12.0 or later; import by ID works on older versions."

const blueprintPermissionsDataSourceDescription = "Provides details about the [catalog permissions](" + blueprintPermissionsDocsLink + ") of a Port blueprint. " +
	"To manage the permissions, use the `port_blueprint_permissions` resource.\n\n" +
	"-> **Note:** The data source fails when no blueprint has the given identifier. Reading needs the `read:blueprints` scope."

func blueprintPermissionsEmptySet() defaults.Set {
	return setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{}))
}

func blueprintPermissionsAssigneeAttributes(withPolicy bool) map[string]rschema.Attribute {
	attrs := map[string]rschema.Attribute{
		"users": rschema.SetAttribute{
			Description:         blueprintPermissionsUsersDescription,
			MarkdownDescription: blueprintPermissionsUsersDescription,
			ElementType:         types.StringType,
			Optional:            true,
			Computed:            true,
			Default:             blueprintPermissionsEmptySet(),
			Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
		},
		"roles": rschema.SetAttribute{
			Description:         blueprintPermissionsRolesDescription,
			MarkdownDescription: blueprintPermissionsRolesDescription,
			ElementType:         types.StringType,
			Optional:            true,
			Computed:            true,
			Default:             blueprintPermissionsEmptySet(),
			Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
		},
		"teams": rschema.SetAttribute{
			Description:         blueprintPermissionsTeamsDescription,
			MarkdownDescription: blueprintPermissionsTeamsDescription,
			ElementType:         types.StringType,
			Optional:            true,
			Computed:            true,
			Default:             blueprintPermissionsEmptySet(),
			Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
		},
		"owned_by_team": rschema.BoolAttribute{
			Description:         blueprintPermissionsOwnedByTeamDescription,
			MarkdownDescription: blueprintPermissionsOwnedByTeamDescription,
			Optional:            true,
			Computed:            true,
			Default:             booldefault.StaticBool(false),
		},
	}
	if withPolicy {
		attrs["policy"] = rschema.StringAttribute{
			Description:         blueprintPermissionsPolicyDescription,
			MarkdownDescription: blueprintPermissionsPolicyDescription,
			CustomType:          jsontypes.NormalizedType{},
			Optional:            true,
			Validators:          []validator.String{validate.BlueprintPermissionsPolicy()},
		}
	}
	return attrs
}

func blueprintPermissionsAssigneeObject(description string, withPolicy bool, required bool) rschema.SingleNestedAttribute {
	var planModifiers []planmodifier.Object
	if !required {
		// Port's own value for an unconfigured object never changes on our writes; without this the children's
		// Default replaces the stored value in the plan and marks the whole object unknown.
		planModifiers = append(planModifiers, objectplanmodifier.UseStateForUnknown())
	}
	attributes := blueprintPermissionsAssigneeAttributes(withPolicy)
	if !required {
		// Port returned `ownedByTeam: true` for `read` where the plan said false, with
		// and without a provider default. The plan therefore never promises a value for an unset flag: it is unknown
		// and takes what Port returns.
		attributes["owned_by_team"] = rschema.BoolAttribute{
			Description:         blueprintPermissionsReadOwnedByTeamDescription,
			MarkdownDescription: blueprintPermissionsReadOwnedByTeamDescription,
			Optional:            true,
			Computed:            true,
		}
	}
	return rschema.SingleNestedAttribute{
		PlanModifiers:       planModifiers,
		Description:         description + " " + blueprintPermissionsAssigneeSentence,
		MarkdownDescription: description + " " + blueprintPermissionsAssigneeSentence,
		Required:            required,
		Optional:            !required,
		Computed:            !required,
		Attributes:          attributes,
	}
}

func blueprintPermissionsAssigneeMap(description string) rschema.MapNestedAttribute {
	return rschema.MapNestedAttribute{
		Description:         description + " " + blueprintPermissionsKeysDescription,
		MarkdownDescription: description + " " + blueprintPermissionsKeysDescription,
		Optional:            true,
		NestedObject:        rschema.NestedAttributeObject{Attributes: blueprintPermissionsAssigneeAttributes(false)},
		Validators: []validator.Map{
			mapvalidator.KeysAre(validate.BlueprintPermissionsKey()),
		},
	}
}

func blueprintPermissionsResourceSchema() rschema.Schema {
	return rschema.Schema{
		Version:             0,
		Description:         "Manages the catalog permissions of a Port blueprint.",
		MarkdownDescription: blueprintPermissionsResourceDescription,
		Attributes: map[string]rschema.Attribute{
			"blueprint_identifier": rschema.StringAttribute{
				Description: "Identifier of the blueprint whose permissions are managed. Must be 1 to 100 characters from letters, " +
					"digits and `@_.+:\\/-`, and not `.` or `..`. Changing this replaces the resource.",
				MarkdownDescription: "Identifier of the blueprint whose permissions are managed. Must be 1 to 100 characters from letters, " +
					"digits and `@_.+:\\/-`, and not `.` or `..`. Changing this replaces the resource.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{validate.BlueprintIdentifier()},
			},
			"entities": rschema.SingleNestedAttribute{
				Description: "Permissions on the entities of the blueprint: who can read, register, update and unregister them, " +
					"and who can update individual properties and relations.",
				MarkdownDescription: "Permissions on the entities of the blueprint: who can read, register, update and unregister them, " +
					"and who can update individual properties and relations.",
				Required: true,
				Attributes: map[string]rschema.Attribute{
					"read": blueprintPermissionsAssigneeObject(
						"Permissions to read entities. Port returns its own value when this is omitted, and Terraform keeps it in state "+
							"without managing it; removing it from configuration stops managing it.", true, false),
					"register":   blueprintPermissionsAssigneeObject("Permissions to register entities.", true, true),
					"unregister": blueprintPermissionsAssigneeObject("Permissions to unregister entities.", true, true),
					"update":     blueprintPermissionsAssigneeObject("Permissions to update entities.", true, true),
					"update_metadata_properties": rschema.SingleNestedAttribute{
						Description: "Permissions to update the metadata properties of entities (`$icon`, `$title`, `$team` and `$identifier`). " +
							"Terraform attribute names cannot start with `$`, so the four keys have their own attributes here.",
						MarkdownDescription: "Permissions to update the metadata properties of entities (`$icon`, `$title`, `$team` and `$identifier`). " +
							"Terraform attribute names cannot start with `$`, so the four keys have their own attributes here.",
						Required: true,
						Attributes: map[string]rschema.Attribute{
							"icon":       blueprintPermissionsAssigneeObject("Permissions to update the `$icon` metadata property.", false, true),
							"title":      blueprintPermissionsAssigneeObject("Permissions to update the `$title` metadata property.", false, true),
							"team":       blueprintPermissionsAssigneeObject("Permissions to update the `$team` metadata property.", false, true),
							"identifier": blueprintPermissionsAssigneeObject("Permissions to update the `$identifier` metadata property.", false, true),
						},
					},
					"update_properties": blueprintPermissionsAssigneeMap(
						"Permissions to update individual properties of entities, by property key. Terraform writes only the keys declared here; " +
							"a key removed from the configuration is reset to an entry with no users, roles or teams."),
					"update_relations": blueprintPermissionsAssigneeMap(
						"Permissions to update individual relations of entities, by relation key. Terraform writes only the keys declared here; " +
							"a key removed from the configuration is reset to an entry with no users, roles or teams."),
				},
			},
		},
	}
}

func blueprintPermissionsDataSourceSchema() dschema.Schema {
	resourceSchema := blueprintPermissionsResourceSchema()
	attributes := blueprintPermissionsDataSourceAttributes(resourceSchema.Attributes)
	attributes["blueprint_identifier"] = dschema.StringAttribute{
		Description:         "Identifier of the blueprint whose permissions are read. The data source fails when no blueprint has this identifier.",
		MarkdownDescription: "Identifier of the blueprint whose permissions are read. The data source fails when no blueprint has this identifier.",
		Required:            true,
	}
	return dschema.Schema{
		Description:         "Provides details about the catalog permissions of a Port blueprint.",
		MarkdownDescription: blueprintPermissionsDataSourceDescription,
		Attributes:          attributes,
	}
}

// blueprintPermissionsDataSourceAttributes derives the data source attributes from the resource schema, so the
// two never drift. Every attribute is Computed.
func blueprintPermissionsDataSourceAttributes(in map[string]rschema.Attribute) map[string]dschema.Attribute {
	out := make(map[string]dschema.Attribute, len(in))
	for name, attribute := range in {
		switch typed := attribute.(type) {
		case rschema.StringAttribute:
			out[name] = dschema.StringAttribute{
				Description:         typed.Description,
				MarkdownDescription: typed.MarkdownDescription,
				CustomType:          typed.CustomType,
				Computed:            true,
			}
		case rschema.BoolAttribute:
			out[name] = dschema.BoolAttribute{
				Description:         typed.Description,
				MarkdownDescription: typed.MarkdownDescription,
				Computed:            true,
			}
		case rschema.SetAttribute:
			out[name] = dschema.SetAttribute{
				Description:         typed.Description,
				MarkdownDescription: typed.MarkdownDescription,
				ElementType:         typed.ElementType,
				Computed:            true,
			}
		case rschema.SingleNestedAttribute:
			out[name] = dschema.SingleNestedAttribute{
				Description:         typed.Description,
				MarkdownDescription: typed.MarkdownDescription,
				Attributes:          blueprintPermissionsDataSourceAttributes(typed.Attributes),
				Computed:            true,
			}
		case rschema.MapNestedAttribute:
			out[name] = dschema.MapNestedAttribute{
				Description:         typed.Description,
				MarkdownDescription: typed.MarkdownDescription,
				NestedObject: dschema.NestedAttributeObject{
					Attributes: blueprintPermissionsDataSourceAttributes(typed.NestedObject.Attributes),
				},
				Computed: true,
			}
		default:
			panic("port_blueprint_permissions: no data source mapping for attribute " + name)
		}
	}
	return out
}
