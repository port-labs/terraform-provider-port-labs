// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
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

const mcpServerResourceDescription = "Manages an MCP server connector in Port, the connection to an external Model Context Protocol server that Port AI and the Port MCP server can use. " +
	"To read an existing connector, see the [`port_mcp_server` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/mcp_server). " +
	"Learn more about connectors in the [Port documentation](https://docs.port.io/agent-management/mcp-connectors).\n\n" +
	"-> **Note:** Creating, changing and deleting MCP servers requires a Port credential with the Admin or `_mcp_server-moderator` role.\n\n" +
	"~> **Note:** Changing `identifier` replaces the MCP server. Every other argument updates it in place.\n\n" +
	"~> **Note:** `headers`, `oauth_config.client_id` and `oauth_config.client_secret` are stored in the Terraform state in plain text, even though Terraform hides them in plans and logs. " +
	"Prefer references to organization secrets, such as `{{ .secrets[\"NAME\"] }}`, and create those secrets with the `port_organization_secret` resource.\n\n" +
	"-> **Note:** `allowed_tools`, `exposed` and `oauth_config.grant_type` have defaults in Port. Removing them from the configuration keeps their last value instead of resetting it.\n\n" +
	"-> **Note:** This resource manages the connector definition only. It does not manage per-user connections or OAuth consent.\n\n" +
	"!> **Note:** Destroying this resource deletes the connector for the whole organization.\n\n" +
	"-> **Note:** `_mcp_server` is a Port system blueprint. Use this resource, not `port_entity`, to manage its entities; other system blueprints with a dedicated resource, such as `port_team` and `port_scorecard`, are managed by that resource. Import an existing connector by its identifier; the identity import form needs Terraform v1.12.0 or later."

const mcpServerDataSourceDescription = "Provides details about an MCP server connector in Port. " +
	"To manage a connector, see the [`port_mcp_server` resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/resources/mcp_server). " +
	"The data source does not expose `headers`, `oauth_config.client_id` or `oauth_config.client_secret`."

const mcpServerIdentifierDescription = "Identifier of the MCP server, which is also its entity identifier in the `_mcp_server` blueprint. " +
	"Must be 1 to 1000 characters long and use only letters, digits and the characters `@_.+:\\/='-`. The values `.` and `..` are not allowed. " +
	"Changing this replaces the MCP server."

const mcpServerIdentifierDataSourceDescription = "Identifier of the MCP server to read, which is also its entity identifier in the `_mcp_server` blueprint. " +
	"Must be 1 to 1000 characters long and use only letters, digits and the characters `@_.+:\\/='-`. The values `.` and `..` are not allowed."

const mcpServerURLDescription = "URL of the MCP server, for example `https://mcp.example.com/mcp`. Must be an absolute URL with a scheme and a host."

const mcpServerTitleDescription = "Title of the MCP server in Port. Must be non-empty."

const mcpServerIconDescription = "Icon of the MCP server, as a Port icon name. Must be non-empty."

const mcpServerTeamsDescription = "Identifiers of the teams that own the MCP server. Must contain at least one team. " +
	"Port matches each value against the identifier of a team, which it derives from the team name: the team `my-team` has the identifier `my_team`. " +
	"Each value must be at least 2 characters long, must not start or end with whitespace and must not contain `;`, `#`, `/` or `?`."

const mcpServerDescriptionDescription = "Description of the MCP server. Must be non-empty."

const mcpServerAllowedToolsDescription = "Regular expression patterns for the tool names Port allows from the MCP server. Each pattern must be non-empty. " +
	"Port stores an empty set when you omit it, and keeps the last value when you remove it from the configuration."

const mcpServerExposedDescription = "Whether to make the MCP server available as a connector in the Port UI, Port AI and the Port MCP server. " +
	"Port stores `false` when you omit it, and keeps the last value when you remove it from the configuration."

const mcpServerHeadersDescription = "HTTP headers Port sends to the MCP server, keyed by header name. Must contain at least one header, and every header name and value must be non-empty. " +
	"Use a `{{ .secrets[\"NAME\"] }}` reference to an organization secret for credentials. Sensitive."

const mcpServerOAuthConfigDescription = "OAuth settings Port uses to connect to the MCP server. Set at least one of `client_id`, `client_secret`, `scope` and `grant_type`."

const mcpServerClientIDDescription = "OAuth client ID. Must be non-empty. Use a `{{ .secrets[\"NAME\"] }}` reference to an organization secret for credentials. Sensitive."

const mcpServerClientKeyDescription = "OAuth client secret. Must be non-empty. Use a `{{ .secrets[\"NAME\"] }}` reference to an organization secret for credentials. Sensitive."

const mcpServerScopeDescription = "OAuth scope Port requests from the MCP server. Must be non-empty."

const mcpServerGrantTypeDescription = "OAuth grant type. Allowed values are `authorization_code` and `client_credentials`. " +
	"Port uses `authorization_code` when you omit it, and keeps the last value when you remove it from the configuration."

const mcpServerCreatedAtDescription = "Timestamp when the MCP server was created, in RFC 3339 format."

const mcpServerCreatedByDescription = "Port user or service account that created the MCP server."

const mcpServerUpdatedAtDescription = "Timestamp when the MCP server was last updated, in RFC 3339 format."

const mcpServerUpdatedByDescription = "Port user or service account that last updated the MCP server."

const mcpServerIdentityDescription = "Identifier of the MCP server."

func mcpServerResourceSchema(ctx context.Context) schema.Schema {
	return schema.Schema{
		Version:             0,
		Description:         mcpServerResourceDescription,
		MarkdownDescription: mcpServerResourceDescription,
		Attributes: map[string]schema.Attribute{
			"identifier": schema.StringAttribute{
				Description:         mcpServerIdentifierDescription,
				MarkdownDescription: mcpServerIdentifierDescription,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{mcpServerIdentifierValidator{}},
			},
			"url": schema.StringAttribute{
				Description:         mcpServerURLDescription,
				MarkdownDescription: mcpServerURLDescription,
				Required:            true,
				Validators:          []validator.String{mcpServerURLValidator{}},
			},
			"title": schema.StringAttribute{
				Description:         mcpServerTitleDescription,
				MarkdownDescription: mcpServerTitleDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"icon": schema.StringAttribute{
				Description:         mcpServerIconDescription,
				MarkdownDescription: mcpServerIconDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"teams": schema.SetAttribute{
				Description:         mcpServerTeamsDescription,
				MarkdownDescription: mcpServerTeamsDescription,
				ElementType:         types.StringType,
				Optional:            true,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.RegexMatches(mcpServerTeamNamePattern, "must be at least 2 characters, must not start or end with whitespace and must not contain ';', '#', '/' or '?'")),
				},
			},
			"description": schema.StringAttribute{
				Description:         mcpServerDescriptionDescription,
				MarkdownDescription: mcpServerDescriptionDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"allowed_tools": schema.SetAttribute{
				Description:         mcpServerAllowedToolsDescription,
				MarkdownDescription: mcpServerAllowedToolsDescription,
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
			},
			"exposed": schema.BoolAttribute{
				Description:         mcpServerExposedDescription,
				MarkdownDescription: mcpServerExposedDescription,
				Optional:            true,
				Computed:            true,
			},
			"headers": schema.MapAttribute{
				Description:         mcpServerHeadersDescription,
				MarkdownDescription: mcpServerHeadersDescription,
				ElementType:         types.StringType,
				Optional:            true,
				Sensitive:           true,
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					mapvalidator.KeysAre(stringvalidator.LengthAtLeast(1)),
					mapvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"oauth_config": schema.SingleNestedAttribute{
				Description:         mcpServerOAuthConfigDescription,
				MarkdownDescription: mcpServerOAuthConfigDescription,
				Optional:            true,
				Validators:          []validator.Object{mcpServerOAuthConfigValidator{}},
				Attributes: map[string]schema.Attribute{
					"client_id": schema.StringAttribute{
						Description:         mcpServerClientIDDescription,
						MarkdownDescription: mcpServerClientIDDescription,
						Optional:            true,
						Sensitive:           true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"client_secret": schema.StringAttribute{
						Description:         mcpServerClientKeyDescription,
						MarkdownDescription: mcpServerClientKeyDescription,
						Optional:            true,
						Sensitive:           true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"scope": schema.StringAttribute{
						Description:         mcpServerScopeDescription,
						MarkdownDescription: mcpServerScopeDescription,
						Optional:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"grant_type": schema.StringAttribute{
						Description:         mcpServerGrantTypeDescription,
						MarkdownDescription: mcpServerGrantTypeDescription,
						Optional:            true,
						Computed:            true,
						Validators:          []validator.String{stringvalidator.OneOf("authorization_code", "client_credentials")},
					},
				},
			},
			"created_at": schema.StringAttribute{
				Description:         mcpServerCreatedAtDescription,
				MarkdownDescription: mcpServerCreatedAtDescription,
				CustomType:          timetypes.RFC3339Type{},
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_by": schema.StringAttribute{
				Description:         mcpServerCreatedByDescription,
				MarkdownDescription: mcpServerCreatedByDescription,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				Description:         mcpServerUpdatedAtDescription,
				MarkdownDescription: mcpServerUpdatedAtDescription,
				CustomType:          timetypes.RFC3339Type{},
				Computed:            true,
			},
			"updated_by": schema.StringAttribute{
				Description:         mcpServerUpdatedByDescription,
				MarkdownDescription: mcpServerUpdatedByDescription,
				Computed:            true,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func mcpServerIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Version: 0,
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				Description:       mcpServerIdentityDescription,
				RequiredForImport: true,
			},
		},
	}
}

func mcpServerDataSourceSchema() dsschema.Schema {
	return dsschema.Schema{
		Description:         mcpServerDataSourceDescription,
		MarkdownDescription: mcpServerDataSourceDescription,
		Attributes: map[string]dsschema.Attribute{
			"identifier": dsschema.StringAttribute{
				Description:         mcpServerIdentifierDataSourceDescription,
				MarkdownDescription: mcpServerIdentifierDataSourceDescription,
				Required:            true,
				Validators:          []validator.String{mcpServerIdentifierValidator{}},
			},
			"url": dsschema.StringAttribute{
				Description:         "URL of the MCP server.",
				MarkdownDescription: "URL of the MCP server.",
				Computed:            true,
			},
			"title": dsschema.StringAttribute{
				Description:         "Title of the MCP server in Port.",
				MarkdownDescription: "Title of the MCP server in Port.",
				Computed:            true,
			},
			"icon": dsschema.StringAttribute{
				Description:         "Icon of the MCP server, as a Port icon name.",
				MarkdownDescription: "Icon of the MCP server, as a Port icon name.",
				Computed:            true,
			},
			"teams": dsschema.SetAttribute{
				Description:         "Identifiers of the teams that own the MCP server.",
				MarkdownDescription: "Identifiers of the teams that own the MCP server.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"description": dsschema.StringAttribute{
				Description:         "Description of the MCP server.",
				MarkdownDescription: "Description of the MCP server.",
				Computed:            true,
			},
			"allowed_tools": dsschema.SetAttribute{
				Description:         "Regular expression patterns for the tool names Port allows from the MCP server.",
				MarkdownDescription: "Regular expression patterns for the tool names Port allows from the MCP server.",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"exposed": dsschema.BoolAttribute{
				Description:         "Whether the MCP server is available as a connector in the Port UI, Port AI and the Port MCP server.",
				MarkdownDescription: "Whether the MCP server is available as a connector in the Port UI, Port AI and the Port MCP server.",
				Computed:            true,
			},
			"oauth_config": dsschema.SingleNestedAttribute{
				Description:         "OAuth settings Port uses to connect to the MCP server, without credentials.",
				MarkdownDescription: "OAuth settings Port uses to connect to the MCP server, without credentials.",
				Computed:            true,
				Attributes: map[string]dsschema.Attribute{
					"scope": dsschema.StringAttribute{
						Description:         "OAuth scope Port requests from the MCP server.",
						MarkdownDescription: "OAuth scope Port requests from the MCP server.",
						Computed:            true,
					},
					"grant_type": dsschema.StringAttribute{
						Description:         "OAuth grant type, `authorization_code` or `client_credentials`.",
						MarkdownDescription: "OAuth grant type, `authorization_code` or `client_credentials`.",
						Computed:            true,
					},
				},
			},
			"created_at": dsschema.StringAttribute{
				Description:         mcpServerCreatedAtDescription,
				MarkdownDescription: mcpServerCreatedAtDescription,
				CustomType:          timetypes.RFC3339Type{},
				Computed:            true,
			},
			"created_by": dsschema.StringAttribute{
				Description:         mcpServerCreatedByDescription,
				MarkdownDescription: mcpServerCreatedByDescription,
				Computed:            true,
			},
			"updated_at": dsschema.StringAttribute{
				Description:         mcpServerUpdatedAtDescription,
				MarkdownDescription: mcpServerUpdatedAtDescription,
				CustomType:          timetypes.RFC3339Type{},
				Computed:            true,
			},
			"updated_by": dsschema.StringAttribute{
				Description:         mcpServerUpdatedByDescription,
				MarkdownDescription: mcpServerUpdatedByDescription,
				Computed:            true,
			},
		},
	}
}
