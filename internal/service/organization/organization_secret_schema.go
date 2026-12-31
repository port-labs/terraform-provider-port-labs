// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var organizationSecretNamePattern = regexp.MustCompile(`^[A-Za-z0-9-_]*$`)

func organizationSecretNameValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthBetween(1, 100),
		stringvalidator.RegexMatches(organizationSecretNamePattern, "must contain only letters, digits, - and _"),
	}
}

func organizationSecretResourceSchema() schema.Schema {
	doc := "Manages a Port organization secret. To read its metadata, use the [`port_organization_secret` data source](https://registry.terraform.io/providers/port-experimental/port/latest/docs/data-sources/organization_secret)." +
		"\n\n-> **Note:** The value is write-only: it is never stored in state or plan, and Port never returns it, so Terraform cannot detect a change made in Port. To rotate it, change `secret_value_wo` and increment `secret_value_wo_version`. Supply the value from an ephemeral source so it does not persist anywhere." +
		"\n\n-> **Note:** The resource owns the whole secret, so it has no keys that other tools manage. After an import nothing is sent to Port until `secret_value_wo` and a changed `secret_value_wo_version` are configured." +
		"\n\n-> **Note:** Requires Terraform v1.12.0 or later (resource identity) and the API scopes `create:secrets`, `read:secrets`, `update:secrets` and `delete:secrets`." +
		"\n\n~> **Note:** Changing `secret_name` replaces the organization secret." +
		"\n\n~> **Note:** These fail at apply, not at plan: a name that already exists (import it instead of creating it), a value larger than Port's 1 MiB request limit, and any other rejection by Port." +
		"\n\n!> **Note:** Destroying the resource deletes the secret in Port. Integrations that reference it by name lose it."
	return schema.Schema{
		Description:         doc,
		MarkdownDescription: doc,
		Version:             0,
		Attributes: map[string]schema.Attribute{
			"secret_name": schema.StringAttribute{
				Description:         "Name of the organization secret. Must be 1 to 100 characters: letters, digits, `-` and `_`. Changing this replaces the organization secret.",
				MarkdownDescription: "Name of the organization secret. Must be 1 to 100 characters: letters, digits, `-` and `_`. Changing this replaces the organization secret.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          organizationSecretNameValidators(),
			},
			"secret_value_wo": schema.StringAttribute{
				Description:         "Value of the organization secret. Required when the secret is created. Write-only: Terraform never stores it in state. Increment secret_value_wo_version to send a new value.",
				MarkdownDescription: "Value of the organization secret. Required when the secret is created. Write-only: Terraform never stores it in state. Increment secret_value_wo_version to send a new value.",
				Optional:            true,
				WriteOnly:           true,
			},
			"secret_value_wo_version": schema.Int64Attribute{
				Description:         "Version of `secret_value_wo`. Change it to send the current `secret_value_wo` to Port.",
				MarkdownDescription: "Version of `secret_value_wo`. Change it to send the current `secret_value_wo` to Port.",
				Optional:            true,
			},
			"description": schema.StringAttribute{
				Description:         "Description of the organization secret. Must be 1 to 200 characters.",
				MarkdownDescription: "Description of the organization secret. Must be 1 to 200 characters.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 200)},
			},
			"created_at": schema.StringAttribute{
				Description:         "Time the organization secret was created, in RFC 3339 format.",
				MarkdownDescription: "Time the organization secret was created, in RFC 3339 format.",
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				Description:         "Time the organization secret was last updated, in RFC 3339 format.",
				MarkdownDescription: "Time the organization secret was last updated, in RFC 3339 format.",
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
			},
		},
	}
}

func organizationSecretDataSourceSchema() dschema.Schema {
	doc := "Provides details about a Port organization secret. The value is never returned."
	return dschema.Schema{
		Description:         doc,
		MarkdownDescription: doc,
		Attributes: map[string]dschema.Attribute{
			"secret_name": dschema.StringAttribute{
				Description:         "Name of the organization secret to look up. Must be 1 to 100 characters: letters, digits, `-` and `_`.",
				MarkdownDescription: "Name of the organization secret to look up. Must be 1 to 100 characters: letters, digits, `-` and `_`.",
				Required:            true,
				Validators:          organizationSecretNameValidators(),
			},
			"description": dschema.StringAttribute{
				Description:         "Description of the organization secret. Must be 1 to 200 characters.",
				MarkdownDescription: "Description of the organization secret. Must be 1 to 200 characters.",
				Computed:            true,
			},
			"created_at": dschema.StringAttribute{
				Description:         "Time the organization secret was created, in RFC 3339 format.",
				MarkdownDescription: "Time the organization secret was created, in RFC 3339 format.",
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
			},
			"updated_at": dschema.StringAttribute{
				Description:         "Time the organization secret was last updated, in RFC 3339 format.",
				MarkdownDescription: "Time the organization secret was last updated, in RFC 3339 format.",
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
			},
		},
	}
}

func organizationSecretIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Version: 0,
		Attributes: map[string]identityschema.Attribute{
			"secret_name": identityschema.StringAttribute{
				Description:       "Name of the organization secret.",
				RequiredForImport: true,
			},
		},
	}
}
