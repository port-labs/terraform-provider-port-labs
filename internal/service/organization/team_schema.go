// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// teamNamePattern is the grammar Port declares for a team name: at least 2 characters, no leading or trailing
// whitespace, and none of `;`, `#`, `/`, `?`.
var teamNamePattern = regexp.MustCompile(`^[^;#/\?\s][^;#/\?]*[^;#/\?\s]$`)

const teamNameRuleDescription = " Must be at least 2 characters, must not start or end with whitespace and must not contain " +
	"`;`, `#`, `/` or `?`."

const teamNameRuleMessage = "must be at least 2 characters, must not start or end with whitespace and must not contain ; # / or ?"

const teamResourceNameDescription = "Name of the team. It is the identity of the team and the import key. " +
	"Changing it deletes the team and creates a new one." + teamNameRuleDescription

const teamDescriptionDescription = "Description of the team. Must be non-empty when set; omit it for no description. " +
	"Removing it from configuration clears the description in Port."

const teamUsersDescription = "E-mail addresses of the members of the team. Each e-mail must be non-empty. " +
	"When set, this is the complete member list: Port replaces the current members with it, and `[]` removes every member. " +
	"When omitted, Terraform does not manage membership, and members added in Port or by SSO stay."

const teamProviderNameDescription = "Provider Port reports for the team, for example the identity provider that syncs it. " +
	"Null when Port reports none. The API field is `provider`; the attribute is named `provider_name` because `provider` is reserved in Terraform."

const teamCreatedAtDescription = "Time the team was created, in RFC 3339 format."

const teamUpdatedAtDescription = "Time the team was last updated, in RFC 3339 format."

const teamUsersComputedDescription = "E-mail addresses of every member of the team."

const teamIdentityNameDescription = "Name of the team."

const teamResourceDescription = "Manages a Port team." +
	"\n\n~> **Note:** Changing `name` deletes the team and creates a new one, which removes its members until they are set again." +
	"\n\n~> **Note:** `users` is the complete member list only when it is set. Removing it from configuration stops Terraform " +
	"managing membership and leaves the current members in Port. Set `users = []` to remove every member." +
	"\n\n~> **Note:** Destroy deletes only the team. A team is the same record as a `_team` entity, and Port keeps that entity " +
	"when other objects depend on it, for example scorecard results. Terraform does not delete the entity or its dependents, and destroy warns that it may remain." +
	"\n\n-> **Note:** Manage teams with `port_team`, not with `port_entity` on the `_team` blueprint." +
	"\n\n-> **Note:** Teams synced by SSO (`provider_name` is set) keep the membership of the identity provider unless `users` is set." +
	"\n\n-> **Note:** Importing a team reads its description and members into state, including values that are not set in configuration. " +
	"The first apply adopts the values in your configuration: a description that is not set is cleared, members are left as they are in Port unless `users` is set." +
	"\n\n-> **Note:** Create fails when a team with the name exists, and apply fails for an unknown member e-mail or a missing scope. " +
	"Port credentials need the `create:teams`, `read:teams`, `update:teams` and `delete:teams` scopes." +
	"\n\n-> **Note:** Import by identity requires Terraform 1.12 or later."

func teamStringPlanModifiers() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
}

func teamResourceSchema() schema.Schema {
	return schema.Schema{
		Version:             0,
		Description:         teamResourceDescription,
		MarkdownDescription: teamResourceDescription,
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description:         teamResourceNameDescription,
				MarkdownDescription: teamResourceNameDescription,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.RegexMatches(teamNamePattern, teamNameRuleMessage)},
			},
			"description": schema.StringAttribute{
				Description:         teamDescriptionDescription,
				MarkdownDescription: teamDescriptionDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"users": schema.SetAttribute{
				Description:         teamUsersDescription,
				MarkdownDescription: teamUsersDescription,
				Optional:            true,
				ElementType:         types.StringType,
				Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
			},
			"provider_name": schema.StringAttribute{
				Description:         teamProviderNameDescription,
				MarkdownDescription: teamProviderNameDescription,
				Computed:            true,
				PlanModifiers:       teamStringPlanModifiers(),
			},
			"created_at": schema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         teamCreatedAtDescription,
				MarkdownDescription: teamCreatedAtDescription,
				Computed:            true,
				PlanModifiers:       teamStringPlanModifiers(),
			},
			"updated_at": schema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         teamUpdatedAtDescription,
				MarkdownDescription: teamUpdatedAtDescription,
				Computed:            true,
			},
		},
	}
}

func teamIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Version: 0,
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				Description:       teamIdentityNameDescription,
				RequiredForImport: true,
			},
		},
	}
}

func teamDataSourceSchema() dschema.Schema {
	const description = "Provides details about a Port team: its description, members and timestamps."
	return dschema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]dschema.Attribute{
			"name": dschema.StringAttribute{
				Description:         "Name of the team to look up." + teamNameRuleDescription,
				MarkdownDescription: "Name of the team to look up." + teamNameRuleDescription,
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(teamNamePattern, teamNameRuleMessage)},
			},
			"description": dschema.StringAttribute{
				Description:         "Description of the team. Null when the team has none.",
				MarkdownDescription: "Description of the team. Null when the team has none.",
				Computed:            true,
			},
			"users": dschema.SetAttribute{
				Description:         teamUsersComputedDescription,
				MarkdownDescription: teamUsersComputedDescription,
				Computed:            true,
				ElementType:         types.StringType,
			},
			"provider_name": dschema.StringAttribute{
				Description:         teamProviderNameDescription,
				MarkdownDescription: teamProviderNameDescription,
				Computed:            true,
			},
			"created_at": dschema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         teamCreatedAtDescription,
				MarkdownDescription: teamCreatedAtDescription,
				Computed:            true,
			},
			"updated_at": dschema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         teamUpdatedAtDescription,
				MarkdownDescription: teamUpdatedAtDescription,
				Computed:            true,
			},
		},
	}
}

func teamListConfigSchema() listschema.Schema {
	const description = "Lists Port teams. Reads every team in one request: the route is not paginated. " +
		"Members are not read, so listed resource values leave `users` unset."
	return listschema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes:          map[string]listschema.Attribute{},
	}
}
