// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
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

const serviceAccountResourceDescription = "Manages a Port service account, a non-human user that integrations and automation use to call Port's API. " +
	"To read an existing service account, see the [`port_service_account` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/service_account). " +
	"Learn more about service accounts in the [Port documentation](https://docs.port.io/platform-administration/users-and-teams/manage-users-teams/#service-accounts).\n\n" +
	"-> **Note:** A service account is a user entity of Port's built-in `_user` blueprint with `port_type` `Service Account`, created through the entities API. Use this resource, not `port_entity`, to manage it.\n\n" +
	"~> **Note:** Port returns the client ID and the client secret once, when it creates the service account. Terraform keeps the client ID in `client_id`, which is not a secret, and is null after an import or when Port returned no credentials. Terraform never stores the client secret in the state or the plan, never shows it and never logs it.\n\n" +
	"-> **Note:** With `credentials_secret_name` set, the provider writes the client ID and the client secret at creation to two organization secrets, `<name>_client_id` and `<name>_client_secret`, checks that they obtain an access token, and then discards them. The apply fails before it creates anything if either secret already exists.\n\n" +
	"~> **Note:** Organization secret values are write-only: Port never returns them, so neither this provider nor any other Terraform resource or data source can read them back. Use them from Port, for example as `{{ .secrets[\"<name>_client_secret\"] }}` in workflow nodes, automations and action payloads, in MCP connector settings and in Port-hosted integrations.\n\n" +
	"~> **Note:** Without `credentials_secret_name`, Terraform discards the client secret: the resource creates an account Terraform cannot authenticate as. To get credentials for it, create the service account outside Terraform (through Port's API or UI), keep the credentials Port returns, and import it, or generate new credentials for it outside Terraform.\n\n" +
	"~> **Note:** `credentials_secret_name` is used only at creation. Adding, changing or removing it replaces the service account, so the old account and its credentials stop working and new secrets are written. With `create_before_destroy`, use a new name.\n\n" +
	"-> **Note:** If writing the secrets or the access token check fails after the service account was created, the provider deletes the secrets it wrote, disables and deletes the service account, and saves nothing. If that cleanup fails, the service account is saved as tainted and the error names what to remove.\n\n" +
	"-> **Note:** Terraform does not read the secrets back, so a secret changed or deleted outside Terraform is not detected. Do not manage the same secret names with `port_organization_secret`.\n\n" +
	"-> **Note:** The identifier must end with `@serviceaccounts.getport.io` and must be lower case.\n\n" +
	"-> **Note:** `title`, `port_role` and `moderated_blueprints` that you remove from the configuration keep their last value in Port.\n\n" +
	"-> **Note:** A `Moderator` must moderate at least one blueprint. Set `moderated_blueprints`, for example `[\"_scorecard\"]`, which gives the service account the `_scorecard-moderator` role, together with `port_role = \"Moderator\"`. Port refuses a Moderator without one, and the provider shows Port's error unchanged. Terraform does not check this at plan time. `moderated_blueprints` cannot be set to an empty list.\n\n" +
	"-> **Note:** `status` is read-only. It is `Active` at creation, and Terraform does not re-activate a disabled service account.\n\n" +
	"-> **Note:** Teams, relations and other properties that `port_team`, integrations, the Port UI or other tools set are never read or changed, including after an import.\n\n" +
	"-> **Note:** Import accepts only service accounts, never other users. An imported service account has no `credentials_secret_name`, and destroying it never deletes a secret this resource did not write. The identity import form needs Terraform v1.12.0 or later.\n\n" +
	"~> **Note:** Changing `identifier` replaces the service account, and the credentials of the old account stop working.\n\n" +
	"-> **Note:** The Port credential that Terraform uses needs permission to create and delete users, and, with `credentials_secret_name`, to read, create and delete organization secrets.\n\n" +
	"!> **Note:** Destroying this resource first sets `status` to `Disabled`, then deletes the hand-off secrets it wrote, then deletes the service account for the whole organization. Port then revokes the account's credentials, so they can no longer be used to request a new access token. An access token issued before the destroy may stay valid until it expires. Do not manage the service account that the provider itself authenticates with. Learn more about [organization secrets](https://docs.port.io/platform-administration/secrets-management/port-secrets/)."

const serviceAccountDataSourceDescription = "Provides details about a Port service account. " +
	"To manage a service account, see the [`port_service_account` resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/resources/service_account). " +
	"Learn more about service accounts in the [Port documentation](https://docs.port.io/platform-administration/users-and-teams/manage-users-teams/#service-accounts)."

const serviceAccountIdentifierDescription = "Identifier of the service account, which is also its entity identifier in the `_user` blueprint. " +
	"Must be 1 to 1000 characters long, use only letters, digits and the characters `@_.+:\\/='-`, contain exactly one `@`, end with `@serviceaccounts.getport.io` and have no upper-case letter. The values `.` and `..` are not allowed. " +
	"Changing this replaces the service account."

const serviceAccountIdentifierDataSourceDescription = "Identifier of the service account to read, which is also its entity identifier in the `_user` blueprint. " +
	"Must be 1 to 1000 characters long, use only letters, digits and the characters `@_.+:\\/='-`, contain exactly one `@`, end with `@serviceaccounts.getport.io` and have no upper-case letter. The values `.` and `..` are not allowed."

const serviceAccountTitleDescription = "Title of the service account in Port. Must be non-empty. " +
	"Terraform sends no title when you omit it, so Port decides what to store, and it keeps the last value when you remove the title from the configuration."

const serviceAccountPortRoleDescription = "Role of the service account in Port. Must be one of `Admin`, `Admin Readonly`, `Moderator` or `Member`. " +
	"Port uses `Member` when you omit it, and keeps the last value when you remove it from the configuration."

const serviceAccountClientIDDescription = "Client ID of the service account. Port returns it once, in the response that creates the service account, so Terraform keeps it from creation. " +
	"The client ID is not a secret. It is null after an import and when Port returned no credentials at creation. The client secret is never stored."

const serviceAccountModeratedBlueprintsDescription = "Identifiers of the blueprints that the service account moderates, as a set. Required by Port when `port_role` is `Moderator`. " +
	"Must contain at least one element, and no element may be empty. Terraform does not check that the blueprints exist. " +
	"Port keeps the last value when you remove the attribute from the configuration."

const serviceAccountStatusDescription = "Status of the service account in Port, for example `Active` or `Disabled`. " +
	"It is `Active` at creation, and Terraform never changes it afterwards, except that destroy sets it to `Disabled` before it deletes the service account."

const serviceAccountSecretNameDescription = "Base name of the two organization secrets that receive the client ID and the client secret of the service account at creation: `<name>_client_id` and `<name>_client_secret`. " +
	"Must be 1 to 86 characters long and use only letters, digits, `_` and `-`. This is a name, not a secret. " +
	"The apply fails before it creates anything if either secret already exists. Adding, changing or removing it replaces the service account. Destroy deletes the two secrets that this resource wrote."

const serviceAccountIdentityDescription = "Identifier of the service account."

func serviceAccountResourceSchema(ctx context.Context) schema.Schema {
	return schema.Schema{
		Version:             0,
		Description:         serviceAccountResourceDescription,
		MarkdownDescription: serviceAccountResourceDescription,
		Attributes: map[string]schema.Attribute{
			"identifier": schema.StringAttribute{
				Description:         serviceAccountIdentifierDescription,
				MarkdownDescription: serviceAccountIdentifierDescription,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{serviceAccountIdentifierValidator{}},
			},
			"title": schema.StringAttribute{
				Description:         serviceAccountTitleDescription,
				MarkdownDescription: serviceAccountTitleDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"port_role": schema.StringAttribute{
				Description:         serviceAccountPortRoleDescription,
				MarkdownDescription: serviceAccountPortRoleDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.OneOf("Admin", "Admin Readonly", "Moderator", "Member")},
			},
			"moderated_blueprints": schema.SetAttribute{
				Description:         serviceAccountModeratedBlueprintsDescription,
				MarkdownDescription: serviceAccountModeratedBlueprintsDescription,
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"client_id": schema.StringAttribute{
				Description:         serviceAccountClientIDDescription,
				MarkdownDescription: serviceAccountClientIDDescription,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				Description:         serviceAccountStatusDescription,
				MarkdownDescription: serviceAccountStatusDescription,
				Computed:            true,
			},
			"credentials_secret_name": schema.StringAttribute{
				Description:         serviceAccountSecretNameDescription,
				MarkdownDescription: serviceAccountSecretNameDescription,
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{serviceAccountSecretNameValidator{}},
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func serviceAccountIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Version: 0,
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				Description:       serviceAccountIdentityDescription,
				RequiredForImport: true,
			},
		},
	}
}

func serviceAccountDataSourceSchema() dsschema.Schema {
	return dsschema.Schema{
		Description:         serviceAccountDataSourceDescription,
		MarkdownDescription: serviceAccountDataSourceDescription,
		Attributes: map[string]dsschema.Attribute{
			"identifier": dsschema.StringAttribute{
				Description:         serviceAccountIdentifierDataSourceDescription,
				MarkdownDescription: serviceAccountIdentifierDataSourceDescription,
				Required:            true,
				Validators:          []validator.String{serviceAccountIdentifierValidator{}},
			},
			"title": dsschema.StringAttribute{
				Description:         "Title of the service account in Port.",
				MarkdownDescription: "Title of the service account in Port.",
				Computed:            true,
			},
			"port_role": dsschema.StringAttribute{
				Description:         "Role of the service account in Port: `Admin`, `Admin Readonly`, `Moderator` or `Member`.",
				MarkdownDescription: "Role of the service account in Port: `Admin`, `Admin Readonly`, `Moderator` or `Member`.",
				Computed:            true,
			},
			"status": dsschema.StringAttribute{
				Description:         "Status of the service account in Port, for example `Active` or `Disabled`.",
				MarkdownDescription: "Status of the service account in Port, for example `Active` or `Disabled`.",
				Computed:            true,
			},
		},
	}
}
