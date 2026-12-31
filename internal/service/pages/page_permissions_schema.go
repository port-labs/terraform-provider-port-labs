// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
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
	pagePermissionsOpening = "Manages the view and edit permissions of a Port page."

	pagePermissionsIdentifierDescription = "Identifier of the page whose permissions this resource manages. " +
		"Allowed characters are letters, digits and `@_.:/=-`, plus the complete tokens `$team`, `$users`, `$user`, `$AuditLog`, `$run`, `$RunsHistory` and `$home`. " +
		"The value must not be empty, `.` or `..`. Changing this replaces the page permissions."

	pagePermissionsDataSourceIdentifierDescription = "Identifier of the page whose permissions to read. " +
		"Allowed characters are letters, digits and `@_.:/=-`, plus the complete tokens `$team`, `$users`, `$user`, `$AuditLog`, `$run`, `$RunsHistory` and `$home`. " +
		"The value must not be empty, `.` or `..`."

	pagePermissionsIDDescription = "Import ID of the page permissions. The same as `page_identifier`."

	pagePermissionsNullItemNote   = "Each item must not be null."
	pagePermissionsUnconfigNote   = "When not configured, the list is never sent to Port, is not stored in state and keeps its value in Port."
	pagePermissionsAuthoritative  = "When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry."
	pagePermissionsComputedNote   = "Empty when Port returns no entries."
	pagePermissionsReadDescrip    = "Principals that can view the page. Configure only the lists (`users`, `roles` and `teams`) that this resource should own."
	pagePermissionsUpdateDescrip  = "Principals that can edit the page. Configure only the lists (`users`, `roles` and `teams`) that this resource should own."
	pagePermissionsReadDataDescr  = "Principals that can view the page."
	pagePermissionsUpdateDataDesc = "Principals that can edit the page."
)

// pagePermissionsNotes are the notes of the resource page, as {marker, text}. The markers are the DOC-12 formats.
var pagePermissionsNotes = [][2]string{
	{"->", "Port creates the permissions together with the page, so this resource adopts them: the first apply replaces the configured lists and does not check for a conflict."},
	{"~>", "A configured list is authoritative: any entry that is not in it loses access, and `[]` removes every entry. A list that is not configured, or that is removed from the configuration, is never sent and keeps its value in Port."},
	{"->", "On import, Terraform reads every list of the page. After the first apply this resource owns only the lists in the configuration; lists that are not configured drop out of state without a write to Port."},
	{"~>", "Destroy removes the resource from state only and shows a warning: the Port API cannot delete or reset page permissions, so Port keeps the last applied lists."},
	{"~>", "Changing `page_identifier` replaces the resource. The permissions of the old page are not written and stay as they are in Port."},
	{"~>", "Use one resource per page. Two resources for the same page overwrite each other's lists, and Terraform cannot detect this across configurations."},
	{"->", "Writing page permissions requires the Port `Admin` role, see [Port page permissions](https://docs.port.io/interface-builder/port-interface/page/page-permissions/). No OAuth scope is documented for this operation."},
	{"->", "System pages and private pages are untested. Teams are matched by team identifier, not by team name: a team named `my-team` can have the identifier `my_team`. Port may reject users, roles or teams it cannot find (apply reports \"Invalid page permissions\") or drop or normalize them (apply reports \"Port stored different page permissions\")."},
	{"->", "Import by resource identity needs Terraform 1.12 or later."},
}

func pagePermissionsPlainDescription() string {
	text := pagePermissionsOpening
	for _, note := range pagePermissionsNotes {
		text += " " + stripPagePermissionsMarkdown(note[1])
	}
	return text
}

func pagePermissionsMarkdownDescription() string {
	text := pagePermissionsOpening + " Related: the [port_page_permissions data source](../data-sources/page_permissions)."
	for _, note := range pagePermissionsNotes {
		text += "\n\n" + note[0] + " **Note:** " + note[1]
	}
	return text
}

// stripPagePermissionsMarkdown removes code spans and the link markup, for the plain-text description.
func stripPagePermissionsMarkdown(s string) string {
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

func pagePermissionsListAttribute(description string) rschema.SetAttribute {
	return rschema.SetAttribute{
		Description:         description,
		MarkdownDescription: description,
		Optional:            true,
		ElementType:         types.StringType,
		Validators:          []validator.Set{setvalidator.NoNullValues()},
	}
}

func pagePermissionsScopeAttributes(verb string) map[string]rschema.Attribute {
	tail := " " + pagePermissionsNullItemNote + " " + pagePermissionsAuthoritative + " " + pagePermissionsUnconfigNote
	return map[string]rschema.Attribute{
		"users": pagePermissionsListAttribute("Users, as email addresses, that can " + verb + " the page." + tail),
		"roles": pagePermissionsListAttribute("Roles, such as `Admin` or `Member`, that can " + verb + " the page." + tail),
		"teams": pagePermissionsListAttribute("Teams that can " + verb + " the page, by team identifier (the identifier of the team's `_team` entity, which can differ from the team name)." + tail),
	}
}

func pagePermissionsResourceSchema() rschema.Schema {
	return rschema.Schema{
		Description:         pagePermissionsPlainDescription(),
		MarkdownDescription: pagePermissionsMarkdownDescription(),
		Version:             0,
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Description:         pagePermissionsIDDescription,
				MarkdownDescription: pagePermissionsIDDescription,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"page_identifier": rschema.StringAttribute{
				Description:         pagePermissionsIdentifierDescription,
				MarkdownDescription: pagePermissionsIdentifierDescription,
				Required:            true,
				Validators:          []validator.String{pagePermissionsIdentifierValidator{}},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"read": rschema.SingleNestedAttribute{
				Description:         pagePermissionsReadDescrip,
				MarkdownDescription: pagePermissionsReadDescrip,
				Optional:            true,
				Attributes:          pagePermissionsScopeAttributes("view"),
			},
			"update": rschema.SingleNestedAttribute{
				Description:         pagePermissionsUpdateDescrip,
				MarkdownDescription: pagePermissionsUpdateDescrip,
				Optional:            true,
				Attributes:          pagePermissionsScopeAttributes("edit"),
			},
		},
	}
}

func pagePermissionsComputedList(description string) dschema.SetAttribute {
	return dschema.SetAttribute{
		Description:         description,
		MarkdownDescription: description,
		Computed:            true,
		ElementType:         types.StringType,
	}
}

func pagePermissionsDataScopeAttributes(verb string) map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"users": pagePermissionsComputedList("Users, as email addresses, that can " + verb + " the page. " + pagePermissionsComputedNote),
		"roles": pagePermissionsComputedList("Roles that can " + verb + " the page. " + pagePermissionsComputedNote),
		"teams": pagePermissionsComputedList("Teams that can " + verb + " the page, by team identifier (the identifier of the team's `_team` entity). " + pagePermissionsComputedNote),
	}
}

func pagePermissionsDataSourceSchema() dschema.Schema {
	const description = "Provides details about the view and edit permissions of a Port page."
	return dschema.Schema{
		Description:         description,
		MarkdownDescription: description + " Related: the [port_page_permissions resource](../resources/page_permissions).",
		Attributes: map[string]dschema.Attribute{
			"id": dschema.StringAttribute{
				Description:         pagePermissionsIDDescription,
				MarkdownDescription: pagePermissionsIDDescription,
				Computed:            true,
			},
			"page_identifier": dschema.StringAttribute{
				Description:         pagePermissionsDataSourceIdentifierDescription,
				MarkdownDescription: pagePermissionsDataSourceIdentifierDescription,
				Required:            true,
				Validators:          []validator.String{pagePermissionsIdentifierValidator{}},
			},
			"read": dschema.SingleNestedAttribute{
				Description:         pagePermissionsReadDataDescr,
				MarkdownDescription: pagePermissionsReadDataDescr,
				Computed:            true,
				Attributes:          pagePermissionsDataScopeAttributes("view"),
			},
			"update": dschema.SingleNestedAttribute{
				Description:         pagePermissionsUpdateDataDesc,
				MarkdownDescription: pagePermissionsUpdateDataDesc,
				Computed:            true,
				Attributes:          pagePermissionsDataScopeAttributes("edit"),
			},
		},
	}
}

func pagePermissionsIdentitySchema() identityschema.Schema {
	const description = "Identifier of the page whose permissions this resource manages."
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"page_identifier": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       description,
			},
		},
	}
}
