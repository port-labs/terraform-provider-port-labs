// SPDX-License-Identifier: MPL-2.0

package pages

import (
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
)

const folderResourceDescription = "Manages a folder in a Port sidebar. To read an existing folder, see the [`port_folder` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/folder).\n\n" +
	"~> **Note:** Changing `identifier` or `sidebar` replaces the folder. Folders whose `parent` names the old identifier are not rewritten. Every other argument updates the folder in place.\n\n" +
	"-> **Note:** `after` is stored in the Terraform state only when the configuration sets it, because other folders and pages change the position of a folder. After an import, a configuration that sets `after` shows one update that sends the same value again.\n\n" +
	"-> **Note:** On import, Terraform reads the title, icon and parent of the folder. It does not store `after`, because the position of a folder depends on other folders and pages, so Terraform owns it only when the configuration sets it. A title, icon or parent that the imported folder has and the configuration leaves unset shows as a change on the next plan.\n\n" +
	"-> **Note:** Creating, changing and deleting folders requires a Port credential with the `create:pages`, `update:pages` and `delete:pages` scopes.\n\n" +
	"-> **Note:** Port has no endpoint that reads one folder, so every refresh reads the whole sidebar and large sidebars read slowly. A `parent` or `after` that names a missing folder, and a `sidebar` that does not exist, fail at apply and not at plan.\n\n" +
	"-> **Note:** Importing with the `identity` attribute needs Terraform v1.12.0 or later. This provider has no list resource for folders in 3.0.0.\n\n" +
	"!> **Note:** Destroying this resource deletes the folder for the whole organization, together with every page and sub-folder inside it. Move anything you want to keep out of the folder first."

const folderDataSourceDescription = "Provides details about a folder in a Port sidebar. To manage a folder, see the [`port_folder` resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/resources/folder).\n\n" +
	"-> **Note:** Port has no endpoint that reads one folder, so this data source reads the whole sidebar. It reports `after` as Port returns it."

const folderIdentifierRule = "Must be non-empty and use only letters, digits and the characters `@`, `_`, `=` and `-`."

const folderIdentifierDescription = "Identifier of the folder. " + folderIdentifierRule + " Changing this replaces the folder."
const folderTitleDescription = "Title of the folder. Must be non-empty."
const folderParentDescription = "Identifier of the parent folder that holds this folder. " + folderIdentifierRule + " Must differ from `identifier`. The parent must exist in the same sidebar."
const folderAfterDescription = "Identifier of the sibling folder that this folder is placed after. " + folderIdentifierRule + " Must differ from `identifier`. Terraform stores it only when the configuration sets it."
const folderIconDescription = "Name of the icon of the folder. Must be non-empty."
const folderSidebarDescription = "Identifier of the sidebar that holds the folder. Must be non-empty. Default value: `catalog`. Changing this replaces the folder."

const folderIdentityIdentifierDescription = "Identifier of the folder."
const folderIdentitySidebarDescription = "Identifier of the sidebar that holds the folder."

func folderIdentifierValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(folderIdentifierPattern,
			"must be non-empty and use only letters, digits and the characters @, _, = and -"),
	}
}

func folderResourceSchema() schema.Schema {
	return schema.Schema{
		Description:         folderResourceDescription,
		MarkdownDescription: folderResourceDescription,
		Version:             0,
		Attributes: map[string]schema.Attribute{
			"identifier": schema.StringAttribute{
				Description:         folderIdentifierDescription,
				MarkdownDescription: folderIdentifierDescription,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          folderIdentifierValidators(),
			},
			"title": schema.StringAttribute{
				Description:         folderTitleDescription,
				MarkdownDescription: folderTitleDescription,
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"parent": schema.StringAttribute{
				Description:         folderParentDescription,
				MarkdownDescription: folderParentDescription,
				Optional:            true,
				Validators:          folderIdentifierValidators(),
			},
			"after": schema.StringAttribute{
				Description:         folderAfterDescription,
				MarkdownDescription: folderAfterDescription,
				Optional:            true,
				Validators:          folderIdentifierValidators(),
			},
			"icon": schema.StringAttribute{
				Description:         folderIconDescription,
				MarkdownDescription: folderIconDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"sidebar": schema.StringAttribute{
				Description:         folderSidebarDescription,
				MarkdownDescription: folderSidebarDescription,
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(folderDefaultSidebar),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func folderIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Version: 0,
		Attributes: map[string]identityschema.Attribute{
			"sidebar": identityschema.StringAttribute{
				Description:       folderIdentitySidebarDescription,
				RequiredForImport: true,
			},
			"identifier": identityschema.StringAttribute{
				Description:       folderIdentityIdentifierDescription,
				RequiredForImport: true,
			},
		},
	}
}

func folderDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		Description:         folderDataSourceDescription,
		MarkdownDescription: folderDataSourceDescription,
		Attributes: map[string]dschema.Attribute{
			"identifier": dschema.StringAttribute{
				Description:         "Identifier of the folder to read. " + folderIdentifierRule,
				MarkdownDescription: "Identifier of the folder to read. " + folderIdentifierRule,
				Required:            true,
				Validators:          folderIdentifierValidators(),
			},
			"sidebar": dschema.StringAttribute{
				Description:         "Identifier of the sidebar that holds the folder. Must be non-empty. Default value: `catalog`.",
				MarkdownDescription: "Identifier of the sidebar that holds the folder. Must be non-empty. Default value: `catalog`.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"title": dschema.StringAttribute{
				Description:         "Title of the folder.",
				MarkdownDescription: "Title of the folder.",
				Computed:            true,
			},
			"parent": dschema.StringAttribute{
				Description:         "Identifier of the parent folder that holds this folder. Null when the folder is not nested.",
				MarkdownDescription: "Identifier of the parent folder that holds this folder. Null when the folder is not nested.",
				Computed:            true,
			},
			"after": dschema.StringAttribute{
				Description:         "Identifier of the sibling folder that this folder is placed after, as Port returns it. Null when Port returns none.",
				MarkdownDescription: "Identifier of the sibling folder that this folder is placed after, as Port returns it. Null when Port returns none.",
				Computed:            true,
			},
			"icon": dschema.StringAttribute{
				Description:         "Name of the icon of the folder. Null when the folder has none.",
				MarkdownDescription: "Name of the icon of the folder. Null when the folder has none.",
				Computed:            true,
			},
		},
	}
}
