// SPDX-License-Identifier: MPL-2.0

package pages

import (
	timetypes "github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/provider/validate"
)

// One statement per topic, worded the same in the schema, the generated docs and
// the breaking-change fragment.
const (
	pageUnconfiguredNote = "When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource."
	pageNestedNote       = "Can be set only when this resource creates the page, including a replacement, or must equal Port's current value; any other change is refused at plan."
	pageFilterNote       = "Page filters are not supported in 3.0.0: Port's pinned schema requires a query on each filter and gives query objects an empty allOf intersection, so any filter object is refused at plan. Manage page filters in the Port UI."
	pageIdentifierNote   = "Page identifier: nonempty ASCII letters, digits, `_`, `@`, `.`, `:`, `/`, backslash, `=`, or `-`, and complete system tokens `$team`, `$users`, `$user`, `$AuditLog`, `$run`, `$RunsHistory`, or `$home` at a word boundary. The values `.` and `..` are invalid. Changing it replaces the page."
	pageBlueprintNote    = "Referenced blueprint identifier, 1–100 characters, excluding `.` and `..`; letters, digits and `@_.+:\\/-` are allowed. "
	pageWidgetsNote      = "Ordered list of JSON widget objects. " + pageDashboardNote + " Each item must be non-null and match a supported strict Port page widget variant; the deprecated line chart is rejected. Dashboard child widget IDs must be unique and each referenced once in the layout. Rows have a minimum height of 400 pixels and at most four columns; column widths are whole numbers from 3 to 12 and must sum to 12 per row. Port-generated keys `id`, `createdAt`, `createdBy`, `updatedAt` and `updatedBy` that you do not configure are ignored when comparing. " + pageWidgetIDNote + " "
	pageWidgetIDNote     = "Give each top-level widget an `id`. Port generates one when it is missing; after an import of such a page the first plan also shows the `widgets` text change, and that apply writes nothing. Add the `id` when the page is created or imported; adding it later to a page in state is a nested change and is refused."
	pagePlacementNote    = "Held in state only when configured, so a configured value on an imported page appears in the first plan beside the `managed_fields` claim; the first apply claims it without a write when it equals Port's value."
	pageDashboardNote    = "Port requires `title` and `widgets` for `type = \"dashboard\"`; an empty `widgets` list is accepted."
	pageManagedNote      = "Page fields this resource manages, as sorted Terraform attribute names. Pages that this resource creates list their configured fields. After import the list is empty; the first apply records the configured fields, with no write when Port's value already matches and a write when Port has no value. A configured field that is not listed and whose Port value differs fails with 'Page field owned by another writer' unless `force = true`. Read never changes it."
)

const pageResourceDescription = "Manages a Port page. Import an existing page before managing its fields. Fields that are not configured are shown as Port reports them and are never sent, changed, removed or owned by this resource. Updates use PATCH for changed configured scalar fields. Nested fields can be set only when this resource creates the page, including a replacement after an identifier change, or must equal Port's current value; sidebar can be set only when this resource creates the page and is refused on imported pages; other in-place changes and removals of owned fields are refused. Pages that Port creates (types home and entity, and $home) must be imported, not created, and are retained on destroy. After import, the first apply records the configured fields in managed_fields, with no write when Port's value already matches; a configured field that is not recorded and differs from Port fails at apply unless force is set. Port requires title and widgets for type = \"dashboard\"; an empty widgets list is accepted. Page filters are not supported in 3.0.0. Identifier changes replace the page. Referenced objects are checked by Port at apply. Page date-filter visibility is not managed."

const pageResourceMarkdownDescription = "Manages a Port page. Identifier changes replace the page; supported scalar changes update it in place. Referenced objects are checked by Port at apply. Page date-filter visibility is not managed.\n\n" +
	"-> **Note:** Import existing pages before managing configured fields. Fields that are not configured are shown as Port reports them and are never sent, changed, removed or owned by this resource. Pages that Port creates (types `home` and `entity`, and `$home`) must be imported, not created.\n\n" +
	"~> **Note:** Updates use PATCH for changed configured scalar fields. Nested fields can be set only when this resource creates the page, including a replacement after an identifier change, or must equal Port's current value; `sidebar` can be set only when this resource creates the page and is refused on imported pages; other in-place changes and removals of owned fields are refused. After import, the first apply records the configured fields in `managed_fields`, with no write when Port's value already matches; a configured field that is not recorded and differs from Port fails at apply unless `force` is set. Page filters are not supported in 3.0.0. Imported or Port-created pages are retained on destroy, with a warning when managed values remain.\n\n" +
	"~> **Note:** " + pageDashboardNote + "\n\n" +
	"!> **Note:** Destroying a page created by this resource deletes the page and its contents.\n\n" +
	"Related: the [port_page data source](../data-sources/page), [port_folder](folder) for `parent` and [port_blueprint](blueprint) for `blueprint`."

func pageStringAttr(description string, validators ...validator.String) rschema.StringAttribute {
	return rschema.StringAttribute{Description: description, MarkdownDescription: description, Optional: true, Computed: true, Validators: validators}
}

func pageBoolAttr(description string) rschema.BoolAttribute {
	return rschema.BoolAttribute{Description: description, MarkdownDescription: description, Optional: true, Computed: true}
}

func pageListAttr(description string, validators ...validator.List) rschema.ListAttribute {
	return rschema.ListAttribute{Description: description, MarkdownDescription: description, Optional: true, Computed: true, ElementType: types.StringType, Validators: append([]validator.List{listvalidator.NoNullValues()}, validators...)}
}

func pageOptionalString(description string) rschema.StringAttribute {
	return rschema.StringAttribute{Description: description, MarkdownDescription: description, Optional: true}
}

func pageComputedString(description string) rschema.StringAttribute {
	return rschema.StringAttribute{Description: description, MarkdownDescription: description, Computed: true}
}

func pageComputedTime(description string) rschema.StringAttribute {
	return rschema.StringAttribute{Description: description, MarkdownDescription: description, Computed: true, CustomType: timetypes.RFC3339Type{}}
}

func pageResourceSchema() rschema.Schema {
	return rschema.Schema{
		Description: pageResourceDescription, MarkdownDescription: pageResourceMarkdownDescription,
		Version: 0,
		Attributes: map[string]rschema.Attribute{
			"identifier": rschema.StringAttribute{
				Description: pageIdentifierNote, MarkdownDescription: pageIdentifierNote,
				Required: true, Validators: []validator.String{pageIdentifierValidator()},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"id": rschema.StringAttribute{Description: "Import ID; the same as identifier.", MarkdownDescription: "Import ID; the same as identifier.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"type": rschema.StringAttribute{
				Description: "Page type: `run`, `user`, `team`, `entity`, `users-and-teams`, `runs-history`, `audit-log`, `blueprint-entities`, `dashboard`, or `home`. Creating a page of type `home` or `entity` is refused; import it instead. Changing the type is refused. " + pageDashboardNote, MarkdownDescription: "Page type: `run`, `user`, `team`, `entity`, `users-and-teams`, `runs-history`, `audit-log`, `blueprint-entities`, `dashboard`, or `home`. Creating a page of type `home` or `entity` is refused; import it instead. Changing the type is refused. " + pageDashboardNote,
				Required: true, Validators: []validator.String{stringvalidator.OneOf("run", "user", "team", "entity", "users-and-teams", "runs-history", "audit-log", "blueprint-entities", "dashboard", "home")},
			},
			"force":                 rschema.BoolAttribute{Description: "Whether to take over a configured scalar field that is not in managed_fields and whose Port value differs. Provider-only and never sent to Port; defaults to false.", MarkdownDescription: "Whether to take over a configured scalar field that is not in `managed_fields` and whose Port value differs. Provider-only and never sent to Port; defaults to false.", Optional: true, Computed: true},
			"managed_fields":        rschema.ListAttribute{Description: pageManagedNote, MarkdownDescription: pageManagedNote, Computed: true, ElementType: types.StringType},
			"blueprint":             pageStringAttr(pageBlueprintNote+pageUnconfiguredNote, validate.BlueprintIdentifier()),
			"title":                 pageStringAttr("Human-readable page title. Port requires `title` for `type = \"dashboard\"`. " + pageUnconfiguredNote),
			"description":           pageStringAttr("Human-readable page description. " + pageUnconfiguredNote),
			"icon":                  pageStringAttr("Icon name shown in Port. " + pageUnconfiguredNote),
			"sidebar":               pageOptionalString("Sidebar identifier. It can be set only when this resource creates the page, including a replacement. A configured sidebar on an imported page is refused at plan, because PATCH does not accept it."),
			"parent":                pageOptionalString("Parent folder or page identifier. " + pagePlacementNote),
			"after":                 pageOptionalString("Sibling identifier to order this page after. " + pagePlacementNote + " Sibling changes can move the page."),
			"locked":                pageBoolAttr("Whether to lock the page. " + pageUnconfiguredNote),
			"protected":             rschema.BoolAttribute{Description: "Whether Port protects the page. Read-only: Port manages this value and it is never sent.", MarkdownDescription: "Whether Port protects the page. Read-only: Port manages this value and it is never sent.", Computed: true},
			"required_query_params": pageListAttr("URL query parameter names required by the page. Each item must be non-null. " + pageNestedNote + " PATCH does not accept this field. " + pageUnconfiguredNote),
			"widgets":               pageListAttr(pageWidgetsNote+pageNestedNote+" "+pageUnconfiguredNote, listvalidator.ValueStringsAre(pageJSONValidator("widgets"))),
			"visibility":            pageStringAttr("Page visibility: `private` or `org`. Port's documented default is `org`. "+pageUnconfiguredNote, stringvalidator.OneOf("private", "org")),
			"page_filters":          pageListAttr("Ordered list of JSON filter objects. "+pageFilterNote+" Only an empty list is accepted. "+pageUnconfiguredNote, listvalidator.ValueStringsAre(pageJSONValidator("page_filters"))),
			"page_filter_presets":   pageListAttr("Ordered list of JSON filter preset objects; each item must be non-null and match the strict Port preset schema, including nested filters and date filter. A preset whose filters contain a query is refused. "+pageFilterNote+" "+pageNestedNote+" "+pageUnconfiguredNote, listvalidator.ValueStringsAre(pageJSONValidator("page_filter_presets"))),
			"page_date_filter":      pageStringAttr("JSON date filter object with a required `range`: `quickRange`, `fixed`, `since`, `last`, `next`, or `periodToDate`. Only the keys and values allowed by the Port date filter schema are accepted. "+pageNestedNote+" "+pageUnconfiguredNote, pageJSONValidator("page_date_filter")),
			"show_in_sidebar":       pageBoolAttr("Whether to show the page in its sidebar. Port's documented default is true. " + pageUnconfiguredNote),
			"section":               pageStringAttr("Page section: `software_catalog` or `organization`. Port's documented default is `software_catalog`. "+pageUnconfiguredNote, stringvalidator.OneOf("software_catalog", "organization")),
			"owner":                 pageComputedString("Page owner returned by Port, if available."),
			"created_at":            pageComputedTime("RFC3339 creation timestamp, if returned by Port."),
			"created_by":            pageComputedString("Creator returned by Port, if available."),
			"updated_at":            pageComputedTime("RFC3339 last update timestamp, if returned by Port."),
			"updated_by":            pageComputedString("Last updater returned by Port, if available."),
		},
	}
}

func pageDataSourceSchema() dschema.Schema {
	// Reuse descriptions and types, but expose only identifier as input.
	attributes := make(map[string]dschema.Attribute)
	for name, attribute := range pageResourceSchema().Attributes {
		if name == "force" || name == "managed_fields" {
			continue
		}
		switch a := attribute.(type) {
		case rschema.StringAttribute:
			value := dschema.StringAttribute{Description: a.Description, MarkdownDescription: a.MarkdownDescription, CustomType: a.CustomType, Computed: true}
			if name == "identifier" {
				value.Required = true
				value.Computed = false
				value.Validators = []validator.String{pageIdentifierValidator()}
			}
			attributes[name] = value
		case rschema.BoolAttribute:
			attributes[name] = dschema.BoolAttribute{Description: a.Description, MarkdownDescription: a.MarkdownDescription, Computed: true}
		case rschema.ListAttribute:
			attributes[name] = dschema.ListAttribute{Description: a.Description, MarkdownDescription: a.MarkdownDescription, ElementType: a.ElementType, Computed: true}
		}
	}
	return dschema.Schema{Description: "Provides details about a Port page by identifier. Related: the [port_page resource](../resources/page).", MarkdownDescription: "Provides details about a Port page by identifier. Related: the [port_page resource](../resources/page).", Attributes: attributes}
}
