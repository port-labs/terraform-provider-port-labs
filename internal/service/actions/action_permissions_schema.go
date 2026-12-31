// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// One statement per topic, worded the same in the schema, the generated docs and the breaking-change fragment.
const (
	actionPermissionsOpening = "Manages the execute and approve permissions of a Port action."

	actionPermissionsIdentifierDescription = "Identifier of the action whose permissions this resource manages. " +
		"Allowed characters are letters, digits and `@_.+:=-`. The value must not be empty, `.` or `..`. " +
		"Changing this replaces the resource and does not change the permissions of the old action."

	actionPermissionsDataSourceIdentifierDescription = "Identifier of the action whose permissions to read. " +
		"Allowed characters are letters, digits and `@_.+:=-`. The value must not be empty, `.` or `..`."

	actionPermissionsIDDescription = "Import ID of the action permissions. The same as `action_identifier`."

	actionPermissionsEmptyItemNote  = "Each entry must not be empty."
	actionPermissionsUnconfigNote   = "When not configured, the key is not managed: it is not stored in state and keeps its value in Port."
	actionPermissionsAuthoritative  = "When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry."
	actionPermissionsComputedNote   = "Empty when Port returns no entries."
	actionPermissionsObjectRule     = "When set, at least one attribute must be set. An empty object is rejected at plan."
	actionPermissionsExecuteDescrip = "Who can execute the action. Configure only the keys that this resource should own. " + actionPermissionsObjectRule
	actionPermissionsApproveDescrip = "Who can approve the action. Configure only the keys that this resource should own. " + actionPermissionsObjectRule
	actionPermissionsExecuteData    = "Who can execute the action."
	actionPermissionsApproveData    = "Who can approve the action."

	actionPermissionsOwnedByTeamDescription = "Whether to let any member of the team that the entity belongs to execute the action. Only relevant for DAY-2 and DELETE actions. " + actionPermissionsUnconfigNote
	actionPermissionsOwnedByTeamDataSource  = "Whether any member of the team that the entity belongs to can execute the action. Only relevant for DAY-2 and DELETE actions. `false` when Port returns no value."
)

// actionPermissionsPolicyDescription describes a policy attribute.
func actionPermissionsPolicyDescription(verb string) string {
	return "Dynamic permissions policy that decides who can " + verb + " the action, as a JSON string, for example from `jsonencode()`. " +
		"The value must be a JSON object with exactly the keys `queries` and `conditions`. " +
		"`queries` is an object of at least one Entities query, and each query is an object with `combinator` (`and` or `or`) and `rules` (an array). " +
		"`conditions` is an array of at least one non-empty JQ expression that resolves to a boolean. " +
		"Key order and whitespace do not matter. Removing the attribute from the configuration clears the policy in Port. " +
		actionPermissionsUnconfigNote
}

func actionPermissionsPolicyDataDescription(verb string) string {
	return "Dynamic permissions policy that decides who can " + verb + " the action, as a JSON string. Null when the action has no policy."
}

// actionPermissionsNotes are the notes of the resource page, as {marker, text}. The markers are the DOC-12 formats.
var actionPermissionsNotes = [][2]string{
	{"->", "Port creates the permissions together with the action, so this resource adopts them: the first apply writes the configured keys and does not check for a conflict."},
	{"~>", "Only the keys in the configuration are managed. A key that is not configured, or that is removed from the configuration, keeps its value in Port. Set a list to `[]` to clear it. Removing `policy` clears the policy."},
	{"->", "A write to the `execute` or `approve` side first reads the permissions and then sends that whole side: the configured keys and the values Port holds for the keys that are not configured, so that the write clears none of them. A change that another writer makes to the same side between the read and the write can be lost."},
	{"->", "On import, Terraform reads every key of the action. After the first apply this resource owns only the keys in the configuration; keys that are not configured drop out of state without a write to Port."},
	{"~>", "Destroy removes the resource from state only and shows a warning: the Port API cannot delete or reset action permissions, so Port keeps the values as last applied."},
	{"~>", "Changing `action_identifier` replaces the resource. The permissions of the old action are not written and stay as they are in Port."},
	{"~>", "Use one resource per action. Two resources for the same action overwrite each other's keys, and Terraform cannot detect this across configurations."},
	{"->", "Apply fails when the action does not exist or when Port rejects a value, for example a policy. Reading permissions needs the Port `read:actions` scope and writing them needs `update:actions`."},
	{"->", "Teams are matched by team identifier, not by team name: a team named `my-team` can have the identifier `my_team`. Port may reject a team it cannot find (apply reports \"Action or team not found\" with Port's message) or normalize it (apply reports \"Port stored different action permissions\")."},
	{"->", "This resource manages legacy self-service actions. `execute.owned_by_team` is relevant only for DAY-2 and DELETE actions."},
	{"->", "Import by resource identity needs Terraform 1.12 or later."},
}

func actionPermissionsPlainDescription() string {
	text := actionPermissionsOpening
	for _, note := range actionPermissionsNotes {
		text += " " + stripActionPermissionsMarkdown(note[1])
	}
	return text
}

func actionPermissionsMarkdownDescription() string {
	text := actionPermissionsOpening + " Related: the [port_action_permissions data source](../data-sources/action_permissions)."
	for _, note := range actionPermissionsNotes {
		text += "\n\n" + note[0] + " **Note:** " + note[1]
	}
	return text
}

// stripActionPermissionsMarkdown removes code spans and the link markup, for the plain-text description.
func stripActionPermissionsMarkdown(s string) string {
	out := make([]rune, 0, len(s))
	inLink := false
	for _, r := range s {
		switch r {
		case '`':
		case '[':
		case ']':
			inLink = true
		case '(':
			if !inLink {
				out = append(out, r)
			}
		case ')':
			if inLink {
				inLink = false
			} else {
				out = append(out, r)
			}
		default:
			if !inLink {
				out = append(out, r)
			}
		}
	}
	return string(out)
}

func actionPermissionsListAttribute(description string) rschema.SetAttribute {
	return rschema.SetAttribute{
		Description:         description,
		MarkdownDescription: description,
		Optional:            true,
		ElementType:         types.StringType,
		Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
	}
}

func actionPermissionsPolicyAttribute(verb string) rschema.StringAttribute {
	description := actionPermissionsPolicyDescription(verb)
	return rschema.StringAttribute{
		Description:         description,
		MarkdownDescription: description,
		Optional:            true,
		CustomType:          jsontypes.NormalizedType{},
		Validators:          []validator.String{actionPermissionsPolicyValidator{}},
	}
}

func actionPermissionsSideAttributes(verb string) map[string]rschema.Attribute {
	tail := " " + actionPermissionsEmptyItemNote + " " + actionPermissionsAuthoritative + " " + actionPermissionsUnconfigNote
	return map[string]rschema.Attribute{
		"users":  actionPermissionsListAttribute("Users, as email addresses, that can " + verb + " the action." + tail),
		"roles":  actionPermissionsListAttribute("Roles, such as `Admin` or `Member`, that can " + verb + " the action." + tail),
		"teams":  actionPermissionsListAttribute("Teams whose members can " + verb + " the action, by team identifier (the identifier of the team's `_team` entity, which can differ from the team name)." + tail),
		"policy": actionPermissionsPolicyAttribute(verb),
	}
}

func actionPermissionsResourceSchema() rschema.Schema {
	executeAttributes := actionPermissionsSideAttributes("execute")
	executeAttributes["owned_by_team"] = rschema.BoolAttribute{
		Description:         actionPermissionsOwnedByTeamDescription,
		MarkdownDescription: actionPermissionsOwnedByTeamDescription,
		Optional:            true,
	}
	return rschema.Schema{
		Description:         actionPermissionsPlainDescription(),
		MarkdownDescription: actionPermissionsMarkdownDescription(),
		Version:             0,
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Description:         actionPermissionsIDDescription,
				MarkdownDescription: actionPermissionsIDDescription,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"action_identifier": rschema.StringAttribute{
				Description:         actionPermissionsIdentifierDescription,
				MarkdownDescription: actionPermissionsIdentifierDescription,
				Required:            true,
				Validators:          []validator.String{actionPermissionsIdentifierValidator{}},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"execute": rschema.SingleNestedAttribute{
				Description:         actionPermissionsExecuteDescrip,
				MarkdownDescription: actionPermissionsExecuteDescrip,
				Optional:            true,
				Attributes:          executeAttributes,
				Validators:          []validator.Object{actionPermissionsNonEmptyObjectValidator{}},
			},
			"approve": rschema.SingleNestedAttribute{
				Description:         actionPermissionsApproveDescrip,
				MarkdownDescription: actionPermissionsApproveDescrip,
				Optional:            true,
				Attributes:          actionPermissionsSideAttributes("approve"),
				Validators:          []validator.Object{actionPermissionsNonEmptyObjectValidator{}},
			},
		},
	}
}

func actionPermissionsComputedList(description string) dschema.SetAttribute {
	return dschema.SetAttribute{
		Description:         description,
		MarkdownDescription: description,
		Computed:            true,
		ElementType:         types.StringType,
	}
}

func actionPermissionsDataSideAttributes(verb string) map[string]dschema.Attribute {
	policy := actionPermissionsPolicyDataDescription(verb)
	return map[string]dschema.Attribute{
		"users": actionPermissionsComputedList("Users, as email addresses, that can " + verb + " the action. " + actionPermissionsComputedNote),
		"roles": actionPermissionsComputedList("Roles that can " + verb + " the action. " + actionPermissionsComputedNote),
		"teams": actionPermissionsComputedList("Teams whose members can " + verb + " the action, by team identifier (the identifier of the team's `_team` entity). " + actionPermissionsComputedNote),
		"policy": dschema.StringAttribute{
			Description:         policy,
			MarkdownDescription: policy,
			Computed:            true,
			CustomType:          jsontypes.NormalizedType{},
		},
	}
}

func actionPermissionsDataSourceSchema() dschema.Schema {
	const description = "Provides details about the execute and approve permissions of a Port action."
	executeAttributes := actionPermissionsDataSideAttributes("execute")
	executeAttributes["owned_by_team"] = dschema.BoolAttribute{
		Description:         actionPermissionsOwnedByTeamDataSource,
		MarkdownDescription: actionPermissionsOwnedByTeamDataSource,
		Computed:            true,
	}
	return dschema.Schema{
		Description:         description,
		MarkdownDescription: description + " Related: the [port_action_permissions resource](../resources/action_permissions).",
		Attributes: map[string]dschema.Attribute{
			"action_identifier": dschema.StringAttribute{
				Description:         actionPermissionsDataSourceIdentifierDescription,
				MarkdownDescription: actionPermissionsDataSourceIdentifierDescription,
				Required:            true,
				Validators:          []validator.String{actionPermissionsIdentifierValidator{}},
			},
			"execute": dschema.SingleNestedAttribute{
				Description:         actionPermissionsExecuteData,
				MarkdownDescription: actionPermissionsExecuteData,
				Computed:            true,
				Attributes:          executeAttributes,
			},
			"approve": dschema.SingleNestedAttribute{
				Description:         actionPermissionsApproveData,
				MarkdownDescription: actionPermissionsApproveData,
				Computed:            true,
				Attributes:          actionPermissionsDataSideAttributes("approve"),
			},
		},
	}
}

func actionPermissionsIdentitySchema() identityschema.Schema {
	const description = "Identifier of the action whose permissions this resource manages."
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"action_identifier": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       description,
			},
		},
	}
}
