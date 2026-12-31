---
page_title: "Port: port_page"
subcategory: "Pages"
description: |-
  Manages a Port page. Identifier changes replace the page; supported scalar changes update it in place. Referenced objects are checked by Port at apply. Page date-filter visibility is not managed.
  -> Note: Import existing pages before managing configured fields. Fields that are not configured are shown as Port reports them and are never sent, changed, removed or owned by this resource. Pages that Port creates (types home and entity, and $home) must be imported, not created.
  ~> Note: Updates use PATCH for changed configured scalar fields. Nested fields can be set only when this resource creates the page, including a replacement after an identifier change, or must equal Port's current value; sidebar can be set only when this resource creates the page and is refused on imported pages; other in-place changes and removals of owned fields are refused. After import, the first apply records the configured fields in managed_fields, with no write when Port's value already matches; a configured field that is not recorded and differs from Port fails at apply unless force is set. Page filters are not supported in 3.0.0. Imported or Port-created pages are retained on destroy, with a warning when managed values remain.
  ~> Note: Port requires title and widgets for type = "dashboard"; an empty widgets list is accepted.
  !> Note: Destroying a page created by this resource deletes the page and its contents.
  Related: the port_page data source ../data-sources/page, port_folder folder for parent and port_blueprint blueprint for blueprint.
---

# Resource: port_page

Manages a Port page. Identifier changes replace the page; supported scalar changes update it in place. Referenced objects are checked by Port at apply. Page date-filter visibility is not managed.

-> **Note:** Import existing pages before managing configured fields. Fields that are not configured are shown as Port reports them and are never sent, changed, removed or owned by this resource. Pages that Port creates (types `home` and `entity`, and `$home`) must be imported, not created.

~> **Note:** Updates use PATCH for changed configured scalar fields. Nested fields can be set only when this resource creates the page, including a replacement after an identifier change, or must equal Port's current value; `sidebar` can be set only when this resource creates the page and is refused on imported pages; other in-place changes and removals of owned fields are refused. After import, the first apply records the configured fields in `managed_fields`, with no write when Port's value already matches; a configured field that is not recorded and differs from Port fails at apply unless `force` is set. Page filters are not supported in 3.0.0. Imported or Port-created pages are retained on destroy, with a warning when managed values remain.

~> **Note:** Port requires `title` and `widgets` for `type = "dashboard"`; an empty `widgets` list is accepted.

!> **Note:** Destroying a page created by this resource deletes the page and its contents.

Related: the [port_page data source](../data-sources/page), [port_folder](folder) for `parent` and [port_blueprint](blueprint) for `blueprint`.

## Example Usage

### Basic Usage

```terraform
# Port requires title and widgets for a dashboard page: this is the minimum dashboard.
resource "port_page" "example" {
  identifier = "example-page"
  type       = "dashboard"
  title      = "Example page"

  widgets = [
    jsonencode({
      id     = "dashboardWidget"
      type   = "dashboard-widget"
      layout = [{ height = 400, columns = [{ id = "welcome", size = 12 }] }]
      widgets = [{
        id       = "welcome"
        type     = "markdown"
        title    = "Welcome"
        source   = "custom"
        markdown = "Hello"
      }]
    })
  ]
}
```

### Imported-Page

```terraform
# Import an existing Port-created home page before managing its fields.
import {
  to = port_page.example
  id = "$home"
}

resource "port_page" "example" {
  identifier = "$home"
  type       = "home"
  title      = "Home"

  # The first apply after import records title in managed_fields. force is needed only
  # when Port already holds a different title and this configuration should replace it.
  force = true
}
```

### Parent

```terraform
# Create this folder in Port before applying the page.
resource "port_page" "example" {
  identifier = "example-nested-page"
  type       = "dashboard"
  title      = "Nested dashboard"
  parent     = "existing-folder"

  widgets = [
    jsonencode({
      id     = "dashboardWidget"
      type   = "dashboard-widget"
      layout = [{ height = 400, columns = [{ id = "welcome", size = 12 }] }]
      widgets = [{
        id       = "welcome"
        type     = "markdown"
        title    = "Welcome"
        source   = "custom"
        markdown = "Hello"
      }]
    })
  ]
}
```

### Widgets

```terraform
resource "port_page" "example" {
  identifier = "example-widget-page"
  type       = "dashboard"
  title      = "Team dashboard"

  widgets = [
    jsonencode({
      id   = "dashboardWidget"
      type = "dashboard-widget"
      layout = [{
        height  = 400
        columns = [{ id = "welcome", size = 12 }]
      }]
      widgets = [{
        id       = "welcome"
        type     = "markdown"
        title    = "Welcome"
        source   = "custom"
        markdown = "Welcome to the team dashboard."
      }]
    })
  ]
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `identifier` (String) Page identifier: nonempty ASCII letters, digits, `_`, `@`, `.`, `:`, `/`, backslash, `=`, or `-`, and complete system tokens `$team`, `$users`, `$user`, `$AuditLog`, `$run`, `$RunsHistory`, or `$home` at a word boundary. The values `.` and `..` are invalid. Changing it replaces the page.
- `type` (String) Page type: `run`, `user`, `team`, `entity`, `users-and-teams`, `runs-history`, `audit-log`, `blueprint-entities`, `dashboard`, or `home`. Creating a page of type `home` or `entity` is refused; import it instead. Changing the type is refused. Port requires `title` and `widgets` for `type = "dashboard"`; an empty `widgets` list is accepted.

### Optional

- `after` (String) Sibling identifier to order this page after. Held in state only when configured, so a configured value on an imported page appears in the first plan beside the `managed_fields` claim; the first apply claims it without a write when it equals Port's value. Sibling changes can move the page.
- `blueprint` (String) Referenced blueprint identifier, 1–100 characters, excluding `.` and `..`; letters, digits and `@_.+:\/-` are allowed. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `description` (String) Human-readable page description. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `force` (Boolean) Whether to take over a configured scalar field that is not in `managed_fields` and whose Port value differs. Provider-only and never sent to Port; defaults to false.
- `icon` (String) Icon name shown in Port. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `locked` (Boolean) Whether to lock the page. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `page_date_filter` (String) JSON date filter object with a required `range`: `quickRange`, `fixed`, `since`, `last`, `next`, or `periodToDate`. Only the keys and values allowed by the Port date filter schema are accepted. Can be set only when this resource creates the page, including a replacement, or must equal Port's current value; any other change is refused at plan. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `page_filter_presets` (List of String) Ordered list of JSON filter preset objects; each item must be non-null and match the strict Port preset schema, including nested filters and date filter. A preset whose filters contain a query is refused. Page filters are not supported in 3.0.0: Port's pinned schema requires a query on each filter and gives query objects an empty allOf intersection, so any filter object is refused at plan. Manage page filters in the Port UI. Can be set only when this resource creates the page, including a replacement, or must equal Port's current value; any other change is refused at plan. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `page_filters` (List of String) Ordered list of JSON filter objects. Page filters are not supported in 3.0.0: Port's pinned schema requires a query on each filter and gives query objects an empty allOf intersection, so any filter object is refused at plan. Manage page filters in the Port UI. Only an empty list is accepted. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `parent` (String) Parent folder or page identifier. Held in state only when configured, so a configured value on an imported page appears in the first plan beside the `managed_fields` claim; the first apply claims it without a write when it equals Port's value.
- `required_query_params` (List of String) URL query parameter names required by the page. Each item must be non-null. Can be set only when this resource creates the page, including a replacement, or must equal Port's current value; any other change is refused at plan. PATCH does not accept this field. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `section` (String) Page section: `software_catalog` or `organization`. Port's documented default is `software_catalog`. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `show_in_sidebar` (Boolean) Whether to show the page in its sidebar. Port's documented default is true. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `sidebar` (String) Sidebar identifier. It can be set only when this resource creates the page, including a replacement. A configured sidebar on an imported page is refused at plan, because PATCH does not accept it.
- `title` (String) Human-readable page title. Port requires `title` for `type = "dashboard"`. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `visibility` (String) Page visibility: `private` or `org`. Port's documented default is `org`. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.
- `widgets` (List of String) Ordered list of JSON widget objects. Port requires `title` and `widgets` for `type = "dashboard"`; an empty `widgets` list is accepted. Each item must be non-null and match a supported strict Port page widget variant; the deprecated line chart is rejected. Dashboard child widget IDs must be unique and each referenced once in the layout. Rows have a minimum height of 400 pixels and at most four columns; column widths are whole numbers from 3 to 12 and must sum to 12 per row. Port-generated keys `id`, `createdAt`, `createdBy`, `updatedAt` and `updatedBy` that you do not configure are ignored when comparing. Give each top-level widget an `id`. Port generates one when it is missing; after an import of such a page the first plan also shows the `widgets` text change, and that apply writes nothing. Add the `id` when the page is created or imported; adding it later to a page in state is a nested change and is refused. Can be set only when this resource creates the page, including a replacement, or must equal Port's current value; any other change is refused at plan. When not configured, the value is shown as Port reports it and is never sent, changed or owned by this resource.

### Read-Only

- `created_at` (String) RFC3339 creation timestamp, if returned by Port.
- `created_by` (String) Creator returned by Port, if available.
- `id` (String) Import ID; the same as identifier.
- `managed_fields` (List of String) Page fields this resource manages, as sorted Terraform attribute names. Pages that this resource creates list their configured fields. After import the list is empty; the first apply records the configured fields, with no write when Port's value already matches and a write when Port has no value. A configured field that is not listed and whose Port value differs fails with 'Page field owned by another writer' unless `force = true`. Read never changes it.
- `owner` (String) Page owner returned by Port, if available.
- `protected` (Boolean) Whether Port protects the page. Read-only: Port manages this value and it is never sent.
- `updated_at` (String) RFC3339 last update timestamp, if returned by Port.
- `updated_by` (String) Last updater returned by Port, if available.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_page.example
  identity = {
    identifier = "example-page"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the page.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_page` by its ID. For example:

```terraform
import {
  to = port_page.example
  id = "example-page"
}
```

Using `terraform import`, import `port_page` by its ID. For example:

```console
% terraform import port_page.example example-page
```
