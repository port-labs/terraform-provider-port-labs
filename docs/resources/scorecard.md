---
page_title: "Port: port_scorecard"
subcategory: "Scorecards"
description: |-
  Manages a Port scorecard of a blueprint, with its rules, levels and filter. To read a scorecard, see the port_scorecard data source https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/scorecard.
  ~> Note: Changing blueprint or identifier replaces the scorecard. Every other attribute is updated in place.
  ~> Note: The resource owns the whole scorecard, including its custom properties and relations and those of its rules. A key that is not in the configuration is cleared on the next update, and the last writer wins because Port has no concurrency token. The group relation of a scorecard and the scorecard relation of a rule are managed by Port and are never set; the provider never enables scorecard groups.
  -> Note: Creating a scorecard whose identifier exists fails instead of adopting it; import it first. Import reads the whole scorecard from Port. Port checks what depends on the blueprint, such as unknown custom keys or condition properties, when the scorecard is applied, not at plan.
  -> Note: Omitting levels stores the default levels of Port. Rule order is significant, and removing filter clears it. Destroying the resource deletes only the scorecard, never its blueprint. Identity import needs Terraform 1.12.0 or later.
  -> Note: To list scorecards, see the port_scorecard list resource https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/list-resources/scorecard, which needs Terraform 1.14.0 or later. Scorecard concepts are in the Port documentation https://docs.port.io/governance/standards-and-compliance/overview.
---

# Resource: port_scorecard

Manages a Port scorecard of a blueprint, with its rules, levels and filter. To read a scorecard, see the [`port_scorecard` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/scorecard).

~> **Note:** Changing `blueprint` or `identifier` replaces the scorecard. Every other attribute is updated in place.

~> **Note:** The resource owns the whole scorecard, including its custom `properties` and `relations` and those of its rules. A key that is not in the configuration is cleared on the next update, and the last writer wins because Port has no concurrency token. The `group` relation of a scorecard and the `scorecard` relation of a rule are managed by Port and are never set; the provider never enables scorecard groups.

-> **Note:** Creating a scorecard whose identifier exists fails instead of adopting it; import it first. Import reads the whole scorecard from Port. Port checks what depends on the blueprint, such as unknown custom keys or condition properties, when the scorecard is applied, not at plan.

-> **Note:** Omitting `levels` stores the default levels of Port. Rule order is significant, and removing `filter` clears it. Destroying the resource deletes only the scorecard, never its blueprint. Identity import needs Terraform 1.12.0 or later.

-> **Note:** To list scorecards, see the [`port_scorecard` list resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/list-resources/scorecard), which needs Terraform 1.14.0 or later. Scorecard concepts are in the [Port documentation](https://docs.port.io/governance/standards-and-compliance/overview).

## Example Usage

### Basic Usage

```terraform
resource "port_scorecard" "example" {
  blueprint  = "example-service"
  identifier = "example-readiness"
  title      = "Example readiness"
  rules = [{
    identifier = "example-owner"
    title      = "Has an owner"
    level      = "Gold"
    query = {
      combinator = "and"
      conditions = [jsonencode({
        property = "$team"
        operator = "isNotEmpty"
      })]
    }
  }]
}
```

### With-Custom-Fields

```terraform
# The _scorecard and _rule blueprints must define the custom property and relation first.
# This resource owns the whole scorecard: custom keys that are not configured here are cleared on the next update.
resource "port_scorecard" "example" {
  blueprint  = "example-service"
  identifier = "example-readiness"
  title      = "Example readiness"

  properties = jsonencode({
    example_tier = "critical"
  })
  relations = jsonencode({
    example_owner = "example-team"
  })

  rules = [{
    identifier = "example-owner"
    title      = "Has an owner"
    level      = "Gold"
    query = {
      combinator = "and"
      conditions = [jsonencode({
        property = "$team"
        operator = "isNotEmpty"
      })]
    }
    properties = jsonencode({
      example_weight = "high"
    })
  }]
}
```

### With-Filter-And-Levels

```terraform
resource "port_scorecard" "example" {
  blueprint  = "example-service"
  identifier = "example-readiness"
  title      = "Example readiness"
  filter = {
    combinator = "and"
    conditions = [jsonencode({
      property = "$team"
      operator = "isNotEmpty"
    })]
  }
  levels = [{
    title = "Ready"
    color = "green"
  }]
  rules = [{
    identifier = "example-owner"
    title      = "Has an owner"
    level      = "Ready"
    query = {
      combinator = "and"
      conditions = [jsonencode({
        property = "$team"
        operator = "isNotEmpty"
      })]
    }
  }]
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `blueprint` (String) Identifier of the blueprint that holds the scorecard. Use 1 to 100 characters: letters, digits, backslash and `@_.+:/-`. It cannot be `.` or `..`. Changing this replaces the scorecard.
- `identifier` (String) Identifier of the scorecard. Use 1 to 100 characters: letters, digits, backslash and `@_.+:/='-`. It cannot be `.` or `..`. Changing this replaces the scorecard.
- `rules` (Attributes List) Rules of the scorecard, in the order Port evaluates them. Items cannot be null. Rule identifiers must be unique, and when `levels` is configured every rule `level` must be one of its titles. (see [below for nested schema](#nestedatt--rules))
- `title` (String) Title of the scorecard.

### Optional

- `filter` (Attributes) Conditions that select the entities the scorecard evaluates. Omit it to evaluate every entity of the blueprint; removing it clears the filter. (see [below for nested schema](#nestedatt--filter))
- `levels` (Attributes List) Levels of the scorecard, from lowest to highest. Items cannot be null and level titles must be unique. Port applies its default levels when this is omitted, and removing it later keeps the current levels. (see [below for nested schema](#nestedatt--levels))
- `properties` (String) Custom properties of the scorecard as a JSON object, built with jsonencode(). Each key must be a property you added to the `_scorecard` blueprint. Keys use letters, digits, backslash and `@_=-`. The resource owns the whole object: keys that are not in the configuration are cleared on the next update.
- `relations` (String) Custom relations of the scorecard as a JSON object, built with jsonencode(). Each key must be a relation you added to the `_scorecard` blueprint, or `$team`. Keys use letters, digits, backslash and `@_=-`, or are `$team`, and the key `group` is managed by Port and cannot be set. Each value is a target identifier, a list of target identifiers or null. The resource owns the whole object: keys that are not in the configuration are cleared on the next update.

### Read-Only

- `created_at` (String) Time the scorecard was created, in RFC3339 format.
- `created_by` (String) Identifier of the user or app that created the scorecard.
- `updated_at` (String) Time the scorecard was last updated, in RFC3339 format.
- `updated_by` (String) Identifier of the user or app that last updated the scorecard.

<a id="nestedatt--rules"></a>
### Nested Schema for `rules`

Required:

- `identifier` (String) Identifier of the rule. Use at most 100 characters: letters, digits, backslash and `@_=-`. Rule identifiers must be unique within the scorecard.
- `level` (String) Title of the level the rule belongs to. It must be one of the levels of the scorecard.
- `query` (Attributes) Query that decides whether an entity passes the rule. (see [below for nested schema](#nestedatt--rules--query))
- `title` (String) Title of the rule.

Optional:

- `description` (String) Description of the rule.
- `properties` (String) Custom properties of the rule as a JSON object, built with jsonencode(). Each key must be a property you added to the `_rule` blueprint. Keys use letters, digits, backslash and `@_=-`. The resource owns the whole object: keys that are not in the configuration are cleared on the next update.
- `relations` (String) Custom relations of the rule as a JSON object, built with jsonencode(). Each key must be a relation you added to the `_rule` blueprint, or `$team`. Keys use letters, digits, backslash and `@_=-`, or are `$team`, and the key `scorecard` is managed by Port and cannot be set. Each value is a target identifier, a list of target identifiers or null. The resource owns the whole object: keys that are not in the configuration are cleared on the next update.

<a id="nestedatt--rules--query"></a>
### Nested Schema for `rules.query`

Required:

- `combinator` (String) Logic that combines the conditions. Allowed values are `and` and `or`.
- `conditions` (List of String) Conditions as JSON documents; at least 1 is required. Conditions are JSON objects with exactly one of `property` or `relation` and an `operator`. A comparison uses `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` or `doesNotEndsWith` with a string, number, boolean or list of strings as `value`. `containsAny` and `in` take a list of strings. `isEmpty` and `isNotEmpty` take no value and an optional boolean `not`. A property can use `between`, `notBetween` or `=` with a date range `{from, to}` in RFC3339 format or a `{preset}` of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. Each condition is a JSON document: use jsonencode() to build it.



<a id="nestedatt--filter"></a>
### Nested Schema for `filter`

Required:

- `combinator` (String) Logic that combines the conditions. Allowed values are `and` and `or`.
- `conditions` (List of String) Conditions as JSON documents; at least 1 is required. Conditions are JSON objects with exactly one of `property` or `relation` and an `operator`. A comparison uses `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` or `doesNotEndsWith` with a string, number, boolean or list of strings as `value`. `containsAny` and `in` take a list of strings. `isEmpty` and `isNotEmpty` take no value and an optional boolean `not`. A property can use `between`, `notBetween` or `=` with a date range `{from, to}` in RFC3339 format or a `{preset}` of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. Each condition is a JSON document: use jsonencode() to build it.


<a id="nestedatt--levels"></a>
### Nested Schema for `levels`

Required:

- `color` (String) Color of the level in the Port UI. Allowed values are `blue`, `turquoise`, `orange`, `purple`, `pink`, `yellow`, `green`, `red`, `gold`, `silver`, `paleBlue`, `darkGray`, `lightGray`, `bronze`, `lime`, `olive`, and `brown`.
- `title` (String) Title of the level.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_scorecard.example
  identity = {
    blueprint  = "example-service"
    identifier = "example-readiness"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `blueprint` (String) Identifier of the blueprint that holds the scorecard.
- `identifier` (String) Identifier of the scorecard.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_scorecard` by its ID. For example:

```terraform
import {
  to = port_scorecard.example
  id = "example-service,example-readiness"
}
```

Using `terraform import`, import `port_scorecard` by its ID. For example:

```console
% terraform import port_scorecard.example "example-service,example-readiness"
```
