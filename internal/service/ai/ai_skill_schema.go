// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const aiSkillResourceDescription = "Manages an AI skill in Port, a reusable set of instructions and supporting files that Port AI, AI agents and coding agents load at runtime. " +
	"To read an existing skill, see the [`port_ai_skill` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/ai_skill). " +
	"Learn more about skills in the [Port documentation](https://docs.port.io/agent-management/skills/overview).\n\n" +
	"-> **Note:** Creating, changing and deleting AI skills requires a Port credential with the Admin or `_ai_skill-moderator` role.\n\n" +
	"-> **Note:** This resource manages one entity of the `_ai_skill` system blueprint and never the blueprint itself. Properties and relations that other tools add to the blueprint are left untouched.\n\n" +
	"~> **Note:** Changing `identifier` replaces the AI skill. Every other argument updates it in place.\n\n" +
	"~> **Note:** Optional arguments that are absent from the configuration are cleared in Port on the next apply, including after an import. " +
	"Add every value you want to keep to the configuration, and read the plan after an import before you apply it.\n\n" +
	"~> **Note:** A skill that a Git integration syncs under the same identifier is overwritten by the next sync. Manage a skill either here or through the integration.\n\n" +
	"-> **Note:** `expose_through_port_ai` and `expose_through_port_mcp` have defaults in Port. Removing them from the configuration keeps their last value instead of resetting it. Set them to `true` to reset them.\n\n" +
	"~> **Note:** The instructions, the files and the metadata are stored in the Terraform state in plain text. Do not put secrets in them.\n\n" +
	"-> **Note:** `_ai_skill` is a Port system blueprint. Use this resource, not `port_entity`, to manage its entities; other system blueprints with a dedicated resource, such as `port_team` and `port_scorecard`, are managed by that resource. Import an existing skill by its identifier; the identity import form needs Terraform v1.12.0 or later.\n\n" +
	"-> **Note:** AI skills are an Open Beta feature of Port, and breaking changes to their data model may occur.\n\n" +
	"!> **Note:** Destroying this resource deletes the AI skill for the whole organization."

const aiSkillDataSourceDescription = "Provides details about an AI skill in Port. " +
	"To manage a skill, see the [`port_ai_skill` resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/resources/ai_skill). " +
	"Learn more about skills in the [Port documentation](https://docs.port.io/agent-management/skills/overview)."

const aiSkillIdentifierDescription = "Identifier of the AI skill, which is also its entity identifier in the `_ai_skill` blueprint. " +
	"Must be 1 to 1000 characters long and use only letters, digits and the characters `@_.+:\\/='-`. The values `.` and `..` are not allowed. " +
	"Changing this replaces the AI skill."

const aiSkillIdentifierDataSourceDescription = "Identifier of the AI skill to read, which is also its entity identifier in the `_ai_skill` blueprint. " +
	"Must be 1 to 1000 characters long and use only letters, digits and the characters `@_.+:\\/='-`. The values `.` and `..` are not allowed."

const aiSkillNameDescription = "Name of the AI skill, which agents use to load it. Must be 1 to 64 characters long and match the pattern `^[a-z0-9]+(-[a-z0-9]+)*$`: lowercase letters and digits, separated by single hyphens. " +
	"Port recommends using the same value as `identifier`."

const aiSkillDescriptionDescription = "Description of the AI skill, which tells agents when to use it. Must be 1 to 1024 characters long."

const aiSkillTitleDescription = "Title of the AI skill in Port. Must be non-empty."

const aiSkillIconDescription = "Icon of the AI skill, as a Port icon name. Must be non-empty."

const aiSkillTeamsDescription = "Identifiers of the teams that own the AI skill. Must contain at least one team. " +
	"Each value must be at least 2 characters long, must not start or end with whitespace and must not contain `;`, `#`, `/` or `?`."

const aiSkillInstructionsDescription = "Instructions of the AI skill, in Markdown: the body of a `SKILL.md` file without its frontmatter. Must be non-empty."

const aiSkillLicenseDescription = "License of the AI skill, for example `Apache-2.0`. Must be non-empty."

const aiSkillCompatibilityDescription = "Environment requirements of the AI skill, such as the products or tools it needs. Must be 1 to 500 characters long."

const aiSkillAllowedToolsDescription = "Tools the AI skill may use, as one space-delimited string. Must be non-empty."

const aiSkillMetadataDescription = "JSON document of additional metadata for the AI skill, as an object with at least one key. Use jsonencode() to build it."

const aiSkillFilesDescription = "Supporting files of the AI skill, in the order Port stores them. Must contain at least one file."

const aiSkillFilePathDescription = "Path of the file inside the skill, for example `references/REFERENCE.md`. Must be non-empty."

const aiSkillFileContentDescription = "Text content of the file. Can be empty."

const aiSkillExposePortAIDescription = "Whether to expose the AI skill to Port AI. " +
	"Port stores `true` when you omit it, and keeps the last value when you remove it from the configuration."

const aiSkillExposePortMCPDescription = "Whether to expose the AI skill through the Port MCP server. " +
	"Port stores `true` when you omit it, and keeps the last value when you remove it from the configuration."

const aiSkillIdentityDescription = "Identifier of the AI skill."

var aiSkillTeamNameMessage = "must be at least 2 characters, must not start or end with whitespace and must not contain ';', '#', '/' or '?'"

func aiSkillResourceSchema(ctx context.Context) schema.Schema {
	return schema.Schema{
		Version:             0,
		Description:         aiSkillResourceDescription,
		MarkdownDescription: aiSkillResourceDescription,
		Attributes: map[string]schema.Attribute{
			"identifier": schema.StringAttribute{
				Description:         aiSkillIdentifierDescription,
				MarkdownDescription: aiSkillIdentifierDescription,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{aiSkillIdentifierValidator{}},
			},
			"name": schema.StringAttribute{
				Description:         aiSkillNameDescription,
				MarkdownDescription: aiSkillNameDescription,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 64),
					stringvalidator.RegexMatches(aiSkillNamePattern, "must contain only lowercase letters and digits, separated by single hyphens"),
				},
			},
			"description": schema.StringAttribute{
				Description:         aiSkillDescriptionDescription,
				MarkdownDescription: aiSkillDescriptionDescription,
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 1024)},
			},
			"title": schema.StringAttribute{
				Description:         aiSkillTitleDescription,
				MarkdownDescription: aiSkillTitleDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"icon": schema.StringAttribute{
				Description:         aiSkillIconDescription,
				MarkdownDescription: aiSkillIconDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"teams": schema.SetAttribute{
				Description:         aiSkillTeamsDescription,
				MarkdownDescription: aiSkillTeamsDescription,
				ElementType:         types.StringType,
				Optional:            true,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.RegexMatches(aiSkillTeamNamePattern, aiSkillTeamNameMessage)),
				},
			},
			"instructions": schema.StringAttribute{
				Description:         aiSkillInstructionsDescription,
				MarkdownDescription: aiSkillInstructionsDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"license": schema.StringAttribute{
				Description:         aiSkillLicenseDescription,
				MarkdownDescription: aiSkillLicenseDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"compatibility": schema.StringAttribute{
				Description:         aiSkillCompatibilityDescription,
				MarkdownDescription: aiSkillCompatibilityDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 500)},
			},
			"allowed_tools": schema.StringAttribute{
				Description:         aiSkillAllowedToolsDescription,
				MarkdownDescription: aiSkillAllowedToolsDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"metadata": schema.StringAttribute{
				Description:         aiSkillMetadataDescription,
				MarkdownDescription: aiSkillMetadataDescription,
				CustomType:          jsontypes.NormalizedType{},
				Optional:            true,
				Validators:          []validator.String{aiSkillMetadataValidator{}},
			},
			"files": schema.ListNestedAttribute{
				Description:         aiSkillFilesDescription,
				MarkdownDescription: aiSkillFilesDescription,
				Optional:            true,
				Validators:          []validator.List{listvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"path": schema.StringAttribute{
							Description:         aiSkillFilePathDescription,
							MarkdownDescription: aiSkillFilePathDescription,
							Required:            true,
							Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
						},
						"content": schema.StringAttribute{
							Description:         aiSkillFileContentDescription,
							MarkdownDescription: aiSkillFileContentDescription,
							Required:            true,
						},
					},
				},
			},
			"expose_through_port_ai": schema.BoolAttribute{
				Description:         aiSkillExposePortAIDescription,
				MarkdownDescription: aiSkillExposePortAIDescription,
				Optional:            true,
				Computed:            true,
			},
			"expose_through_port_mcp": schema.BoolAttribute{
				Description:         aiSkillExposePortMCPDescription,
				MarkdownDescription: aiSkillExposePortMCPDescription,
				Optional:            true,
				Computed:            true,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func aiSkillIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Version: 0,
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				Description:       aiSkillIdentityDescription,
				RequiredForImport: true,
			},
		},
	}
}

func aiSkillDataSourceSchema() dsschema.Schema {
	return dsschema.Schema{
		Description:         aiSkillDataSourceDescription,
		MarkdownDescription: aiSkillDataSourceDescription,
		Attributes: map[string]dsschema.Attribute{
			"identifier": dsschema.StringAttribute{
				Description:         aiSkillIdentifierDataSourceDescription,
				MarkdownDescription: aiSkillIdentifierDataSourceDescription,
				Required:            true,
				Validators:          []validator.String{aiSkillIdentifierValidator{}},
			},
			"name": dsschema.StringAttribute{
				Description:         "Name of the AI skill.",
				MarkdownDescription: "Name of the AI skill.",
				Computed:            true,
			},
			"description": dsschema.StringAttribute{
				Description:         "Description of the AI skill.",
				MarkdownDescription: "Description of the AI skill.",
				Computed:            true,
			},
			"title": dsschema.StringAttribute{
				Description:         "Title of the AI skill in Port.",
				MarkdownDescription: "Title of the AI skill in Port.",
				Computed:            true,
			},
			"icon": dsschema.StringAttribute{
				Description:         "Icon of the AI skill, as a Port icon name.",
				MarkdownDescription: "Icon of the AI skill, as a Port icon name.",
				Computed:            true,
			},
			"teams": dsschema.SetAttribute{
				Description:         "Identifiers of the teams that own the AI skill.",
				MarkdownDescription: "Identifiers of the teams that own the AI skill.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"instructions": dsschema.StringAttribute{
				Description:         "Instructions of the AI skill, in Markdown.",
				MarkdownDescription: "Instructions of the AI skill, in Markdown.",
				Computed:            true,
			},
			"license": dsschema.StringAttribute{
				Description:         "License of the AI skill.",
				MarkdownDescription: "License of the AI skill.",
				Computed:            true,
			},
			"compatibility": dsschema.StringAttribute{
				Description:         "Environment requirements of the AI skill.",
				MarkdownDescription: "Environment requirements of the AI skill.",
				Computed:            true,
			},
			"allowed_tools": dsschema.StringAttribute{
				Description:         "Tools the AI skill may use, as one space-delimited string.",
				MarkdownDescription: "Tools the AI skill may use, as one space-delimited string.",
				Computed:            true,
			},
			"metadata": dsschema.StringAttribute{
				Description:         "JSON document of additional metadata for the AI skill.",
				MarkdownDescription: "JSON document of additional metadata for the AI skill.",
				CustomType:          jsontypes.NormalizedType{},
				Computed:            true,
			},
			"files": dsschema.ListNestedAttribute{
				Description:         "Supporting files of the AI skill, in the order Port stores them.",
				MarkdownDescription: "Supporting files of the AI skill, in the order Port stores them.",
				Computed:            true,
				NestedObject: dsschema.NestedAttributeObject{
					Attributes: map[string]dsschema.Attribute{
						"path": dsschema.StringAttribute{
							Description:         "Path of the file inside the skill.",
							MarkdownDescription: "Path of the file inside the skill.",
							Computed:            true,
						},
						"content": dsschema.StringAttribute{
							Description:         "Text content of the file.",
							MarkdownDescription: "Text content of the file.",
							Computed:            true,
						},
					},
				},
			},
			"expose_through_port_ai": dsschema.BoolAttribute{
				Description:         "Whether the AI skill is exposed to Port AI.",
				MarkdownDescription: "Whether the AI skill is exposed to Port AI.",
				Computed:            true,
			},
			"expose_through_port_mcp": dsschema.BoolAttribute{
				Description:         "Whether the AI skill is exposed through the Port MCP server.",
				MarkdownDescription: "Whether the AI skill is exposed through the Port MCP server.",
				Computed:            true,
			},
		},
	}
}
