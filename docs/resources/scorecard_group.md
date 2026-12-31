---
page_title: "Port: port_scorecard_group"
subcategory: "Scorecards"
description: |-
  Manages a scorecard group: one _scorecard_group entity and the member scorecards it owns, one per blueprint. Port creates each member scorecard as {blueprint}_{group identifier} and links it to the group. Configure either shared rules (blueprints with rules and optional filters) or per-blueprint scorecards, never both.
  -> Note: Scorecard groups are a closed beta feature of Port. See Manage scorecard groups https://docs.port.io/governance/standards-and-compliance/manage-scorecard-groups/ for how they work.
  ~> Note: Scorecard groups must already be enabled in your Port organization. Terraform never enables them, because enabling is organization-wide and cannot be undone. An organization admin enables them once with POST /v1/scorecards/enable-groups (the create:blueprints scope is needed). Until then, creating a group fails with the error Scorecard groups are not enabled.
  !> Note: Destroying this resource deletes the group and every member scorecard, including their rules and results. This cannot be undone. Changing identifier replaces the group with the same effect. Any other change updates the group in place.
  -> Note: This resource owns the group entity and every member scorecard. Do not manage the same scorecards with port_scorecard. To turn an existing standalone scorecard into a member, use convert_from_scorecard and first remove the scorecard from the state of port_scorecard. Port allows one member per blueprint, and all members share the same levels.
  ~> Note: Every update sends the complete group definition, so a value set elsewhere in the group is replaced. group_properties, scorecard_properties, group_relations, scorecard_relations and a rule's properties and relations are maps of keys. A map you set in the configuration, including {}, is owned whole: Port replaces the whole map on every update, so the state shows every key Port holds in it, and a key you do not configure, such as $team (the team that owns the group), a default Port set or a key another tool wrote, is shown in the plan as removed and is removed when you apply. To keep such a key, add it to the map with its current value. Set a map to {} to clear it. A key someone adds in Port between the plan and the apply is replaced by the apply.
  ~> Note: A map you do not set is left as Port holds it: Terraform does not send it, the state shows its keys, and they never cause a plan change. Removing a map from the configuration stops managing it and does not clear it in Port. The exception is a rule's properties and relations: Port clears a rule map that an update leaves out, so they are always owned whole, set or not, and leaving one out of a rule removes its keys in Port. Importing stores every key that has a value in each map; a custom property or relation that nobody set is returned by Port as null or an empty list and is not stored. If Port keeps a key that the apply removes, adds a key to a map you set, or removes a key from a map Terraform did not send, the apply fails with an error that names the key.
  ~> Note: Shrinking a group of two or more blueprints to one blueprint can disband the group: Port may convert it to a standalone scorecard that keeps its rules and results. Terraform then reports a warning, and the group leaves the state at the next refresh. Import the remaining scorecard with port_scorecard.
  -> Note: A group with per-blueprint scorecards whose members end up with identical rules is read back from Port as shared rules. Terraform keeps the shape you configured. When the configuration sets no filters, filters added elsewhere are not shown.
  -> Note: Rules are a set, so their order is not significant: Port does not keep the order in which rules are sent. Refer to a rule with a for expression keyed by identifier, not by index.
  -> Note: Custom properties and relations must exist on the _scorecard_group, _scorecard and _rule system blueprints before you use them. Extend those blueprints with port_system_blueprint first and use depends_on. Terraform does not check at plan time that a key exists. Port may accept a key that does not exist on the blueprint and drop it, in which case the apply fails with a "Port stored a different scorecard group configuration" error for that attribute that names the key. Team names used with $team come from the teams that port_team manages.
  -> Note: Import by resource identity needs Terraform 1.12 or later.
---

# Resource: port_scorecard_group

Manages a scorecard group: one `_scorecard_group` entity and the member scorecards it owns, one per blueprint. Port creates each member scorecard as `{blueprint}_{group identifier}` and links it to the group. Configure either shared rules (`blueprints` with `rules` and optional `filters`) or per-blueprint `scorecards`, never both.

-> **Note:** Scorecard groups are a closed beta feature of Port. See [Manage scorecard groups](https://docs.port.io/governance/standards-and-compliance/manage-scorecard-groups/) for how they work.

~> **Note:** Scorecard groups must already be enabled in your Port organization. Terraform never enables them, because enabling is organization-wide and cannot be undone. An organization admin enables them once with `POST /v1/scorecards/enable-groups` (the `create:blueprints` scope is needed). Until then, creating a group fails with the error `Scorecard groups are not enabled`.

!> **Note:** Destroying this resource deletes the group and every member scorecard, including their rules and results. This cannot be undone. Changing `identifier` replaces the group with the same effect. Any other change updates the group in place.

-> **Note:** This resource owns the group entity and every member scorecard. Do not manage the same scorecards with `port_scorecard`. To turn an existing standalone scorecard into a member, use `convert_from_scorecard` and first remove the scorecard from the state of `port_scorecard`. Port allows one member per blueprint, and all members share the same levels.

~> **Note:** Every update sends the complete group definition, so a value set elsewhere in the group is replaced. `group_properties`, `scorecard_properties`, `group_relations`, `scorecard_relations` and a rule's `properties` and `relations` are maps of keys. A map you set in the configuration, including `{}`, is owned whole: Port replaces the whole map on every update, so the state shows every key Port holds in it, and a key you do not configure, such as `$team` (the team that owns the group), a default Port set or a key another tool wrote, is shown in the plan as removed and is removed when you apply. To keep such a key, add it to the map with its current value. Set a map to `{}` to clear it. A key someone adds in Port between the plan and the apply is replaced by the apply.

~> **Note:** A map you do not set is left as Port holds it: Terraform does not send it, the state shows its keys, and they never cause a plan change. Removing a map from the configuration stops managing it and does not clear it in Port. The exception is a rule's `properties` and `relations`: Port clears a rule map that an update leaves out, so they are always owned whole, set or not, and leaving one out of a rule removes its keys in Port. Importing stores every key that has a value in each map; a custom property or relation that nobody set is returned by Port as `null` or an empty list and is not stored. If Port keeps a key that the apply removes, adds a key to a map you set, or removes a key from a map Terraform did not send, the apply fails with an error that names the key.

~> **Note:** Shrinking a group of two or more blueprints to one blueprint can disband the group: Port may convert it to a standalone scorecard that keeps its rules and results. Terraform then reports a warning, and the group leaves the state at the next refresh. Import the remaining scorecard with `port_scorecard`.

-> **Note:** A group with per-blueprint `scorecards` whose members end up with identical rules is read back from Port as shared rules. Terraform keeps the shape you configured. When the configuration sets no `filters`, filters added elsewhere are not shown.

-> **Note:** Rules are a set, so their order is not significant: Port does not keep the order in which rules are sent. Refer to a rule with a `for` expression keyed by `identifier`, not by index.

-> **Note:** Custom properties and relations must exist on the `_scorecard_group`, `_scorecard` and `_rule` system blueprints before you use them. Extend those blueprints with `port_system_blueprint` first and use `depends_on`. Terraform does not check at plan time that a key exists. Port may accept a key that does not exist on the blueprint and drop it, in which case the apply fails with a "Port stored a different scorecard group configuration" error for that attribute that names the key. Team names used with `$team` come from the teams that `port_team` manages.

-> **Note:** Import by resource identity needs Terraform 1.12 or later.

## Example Usage

### Basic Usage

```terraform
resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  blueprints = ["example-service", "example-team"]

  rules = [
    {
      identifier = "has-owner"
      title      = "Has an owner"
      level      = "Bronze"
      query = {
        combinator = "and"
        conditions = [jsonencode({ property = "owner", operator = "isNotEmpty" })]
      }
    },
  ]

  filters = {
    "example-service" = {
      combinator = "and"
      conditions = [jsonencode({ property = "tier", operator = "isNotEmpty" })]
    }
  }
}
```

### Convert-From-Scorecard

```terraform
resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  levels = [
    { title = "Basic", color = "blue" },
    { title = "Gold", color = "gold" },
  ]

  # Port turns this existing scorecard into a member of the group when the group is created.
  convert_from_scorecard = "example-service-readiness"

  blueprints = ["example-service", "example-team"]

  rules = [
    {
      identifier = "has-owner"
      title      = "Has an owner"
      level      = "Gold"
      query = {
        combinator = "and"
        conditions = [jsonencode({ property = "owner", operator = "isNotEmpty" })]
      }
    },
  ]
}
```

### Custom-Values

```terraform
resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  levels = [
    { title = "Basic", color = "blue" },
    { title = "Gold", color = "gold" },
  ]

  blueprints = ["example-service", "example-team"]

  rules = [
    {
      identifier = "has-owner"
      title      = "Has an owner"
      level      = "Gold"
      query = {
        combinator = "and"
        conditions = [jsonencode({ property = "owner", operator = "isNotEmpty" })]
      }
      properties = jsonencode({ example_category = "ownership" })
    },
  ]

  # A map you set is owned whole: Port removes every key you leave out of it. List a key such as $team to keep it.
  group_properties     = jsonencode({ example_owner = "platform" })
  scorecard_properties = jsonencode({ example_owner = "platform" })
  group_relations      = jsonencode({ "$team" = ["example-platform-team"] })
  scorecard_relations  = jsonencode({ "$team" = ["example-platform-team"] })
}
```

### Per-Blueprint

```terraform
resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  levels = [
    { title = "Basic", color = "blue" },
    { title = "Gold", color = "gold" },
  ]

  scorecards = {
    "example-service" = {
      filter = {
        combinator = "and"
        conditions = [jsonencode({ property = "tier", operator = "=", value = "production" })]
      }
      rules = [
        {
          identifier = "has-owner"
          title      = "Has an owner"
          level      = "Gold"
          query = {
            combinator = "and"
            conditions = [jsonencode({ property = "owner", operator = "isNotEmpty" })]
          }
        },
      ]
    }
    "example-team" = {
      rules = [
        {
          identifier = "has-lead"
          title      = "Has a lead"
          level      = "Gold"
          query = {
            combinator = "and"
            conditions = [jsonencode({ property = "lead", operator = "isNotEmpty" })]
          }
        },
      ]
    }
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `identifier` (String) Identifier of the scorecard group, 1 to 100 characters long, containing letters, digits and the characters `@_.+:\/='-`; `.` and `..` are not allowed. Changing this replaces the scorecard group.
- `title` (String) Title of the scorecard group, applied to every member scorecard. Must be non-empty.

### Optional

- `blueprints` (Set of String) Identifiers of the blueprints the group scores, one member scorecard per blueprint. Must have at least 1 item; each item is 1 to 100 characters long, containing letters, digits and the characters `@_.+:\/='-`; `.` and `..` are not allowed. Requires `rules` and cannot be combined with `scorecards`.
- `convert_from_scorecard` (String) Identifier of an existing standalone scorecard that Port converts into a member of this group when the group is created, 1 to 100 characters long, containing letters, digits and the characters `@_.+:\/='-`; `.` and `..` are not allowed. The scorecard keeps its identifier and rule results, and its blueprint must be one of the group's blueprints. Port never returns this value. It applies on create only: changing or removing it later has no effect in Port, and Terraform keeps your configured value.
- `filters` (Attributes Map) Filters that limit which entities a member scorecard evaluates, keyed by blueprint identifier. Each key must be listed in `blueprints` and is 1 to 100 characters long, containing letters, digits and the characters `@_.+:\/='-`; `.` and `..` are not allowed. Values must not be null. Requires `blueprints` and cannot be combined with `scorecards`. (see [below for nested schema](#nestedatt--filters))
- `group_properties` (String) JSON document of values for custom properties of the `_scorecard_group` blueprint, set on the group entity. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`. The state shows every key Port holds in the map. A map you set is owned whole: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply. A map you do not set is left as Port holds it. Set `{}` to clear it.
- `group_relations` (String) JSON document of values for custom relations of the `_scorecard_group` blueprint, set on the group entity. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`, or are `$team`; each value is an identifier, a list of identifiers or `null` to clear the relation. The state shows every key Port holds in the map. A map you set is owned whole: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply. A map you do not set is left as Port holds it. Set `{}` to clear it.
- `levels` (Attributes List) Levels shared by all member scorecards, ordered from the lowest to the highest. Must have at least 1 level, and level titles must be unique. When omitted, Port applies its default levels and this attribute reports them. (see [below for nested schema](#nestedatt--levels))
- `rules` (Attributes Set) Rules shared by every member scorecard. The order of rules is not significant: Port does not keep it, and Terraform compares rules by content. Requires `blueprints`. Rule identifiers must be unique. (see [below for nested schema](#nestedatt--rules))
- `scorecard_properties` (String) JSON document of values for custom properties of the `_scorecard` blueprint, set on every member scorecard. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`. The state shows every key Port holds in the map. A map you set is owned whole: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply. A map you do not set is left as Port holds it. Set `{}` to clear it.
- `scorecard_relations` (String) JSON document of values for custom relations of the `_scorecard` blueprint, set on every member scorecard. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`, or are `$team`; each value is an identifier, a list of identifiers or `null` to clear the relation. The `group` key is managed by Port and cannot be set. The state shows every key Port holds in the map. A map you set is owned whole: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply. A map you do not set is left as Port holds it. Set `{}` to clear it.
- `scorecards` (Attributes Map) Member scorecards keyed by blueprint identifier, each with its own rules and optional filter. Must have at least 1 entry; each key is 1 to 100 characters long, containing letters, digits and the characters `@_.+:\/='-`; `.` and `..` are not allowed. Cannot be combined with `blueprints`, `rules` or `filters`. (see [below for nested schema](#nestedatt--scorecards))

### Read-Only

- `created_at` (String) Timestamp of when Port created the scorecard group, in RFC 3339 format.
- `created_by` (String) Identifier of the user or service account that created the scorecard group.
- `updated_at` (String) Timestamp of the last change of the scorecard group, in RFC 3339 format.
- `updated_by` (String) Identifier of the user or service account that last changed the scorecard group.

<a id="nestedatt--filters"></a>
### Nested Schema for `filters`

Required:

- `combinator` (String) How Port combines the conditions. Allowed values are `and` and `or`.
- `conditions` (List of String) List of conditions, each a JSON document. Use jsonencode() to build each condition. Must have at least 1 item, and no item may be null. Each condition is a JSON object that sets `property` or `relation` together with an `operator`. The operators `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` and `doesNotEndsWith` take a `value` that is a string, number, boolean or list of strings. The operators `containsAny` and `in` take a list of strings. The operators `between`, `notBetween` and `=` on a property also take `{from, to}` dates or `{preset}` with one of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. The operators `isEmpty` and `isNotEmpty` take no value and accept an optional boolean `not`.


<a id="nestedatt--levels"></a>
### Nested Schema for `levels`

Required:

- `color` (String) Color of the level in the Port UI. Allowed values are `blue`, `turquoise`, `orange`, `purple`, `pink`, `yellow`, `green`, `red`, `gold`, `silver`, `paleBlue`, `darkGray`, `lightGray`, `bronze`, `lime`, `olive`, and `brown`.
- `title` (String) Title of the level. Must be non-empty.


<a id="nestedatt--rules"></a>
### Nested Schema for `rules`

Required:

- `identifier` (String) Identifier of the rule, 1 to 100 characters long, containing letters, digits and the characters `@_=\-`.
- `level` (String) Title of the level the rule belongs to. Must be non-empty. When `levels` is configured, it must be one of its level titles. Port rejects a rule at the first (lowest) level, because entities stay at that level when they pass no rule, so assign rules to the second level or higher.
- `query` (Attributes) Query that decides whether an entity passes the rule. (see [below for nested schema](#nestedatt--rules--query))
- `title` (String) Title of the rule. Must be non-empty.

Optional:

- `description` (String) Description of the rule. Must be non-empty.
- `properties` (String) JSON document of values for custom properties of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`. The state shows every key Port holds in the map. A rule's map is always owned whole, because Port replaces the whole rule on every update: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply, and leaving the map out removes every key it holds. Set `{}` to clear it.
- `relations` (String) JSON document of values for custom relations of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`, or are `$team`; each value is an identifier, a list of identifiers or `null` to clear the relation. The `scorecard` key is managed by Port and cannot be set. The state shows every key Port holds in the map. A rule's map is always owned whole, because Port replaces the whole rule on every update: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply, and leaving the map out removes every key it holds. Set `{}` to clear it.

<a id="nestedatt--rules--query"></a>
### Nested Schema for `rules.query`

Required:

- `combinator` (String) How Port combines the conditions. Allowed values are `and` and `or`.
- `conditions` (List of String) List of conditions, each a JSON document. Use jsonencode() to build each condition. Must have at least 1 item, and no item may be null. Each condition is a JSON object that sets `property` or `relation` together with an `operator`. The operators `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` and `doesNotEndsWith` take a `value` that is a string, number, boolean or list of strings. The operators `containsAny` and `in` take a list of strings. The operators `between`, `notBetween` and `=` on a property also take `{from, to}` dates or `{preset}` with one of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. The operators `isEmpty` and `isNotEmpty` take no value and accept an optional boolean `not`.



<a id="nestedatt--scorecards"></a>
### Nested Schema for `scorecards`

Required:

- `rules` (Attributes Set) Rules of this member scorecard. The order of rules is not significant: Port does not keep it, and Terraform compares rules by content. Rule identifiers must be unique within the member. (see [below for nested schema](#nestedatt--scorecards--rules))

Optional:

- `filter` (Attributes) Filter that limits which entities this member scorecard evaluates. (see [below for nested schema](#nestedatt--scorecards--filter))

<a id="nestedatt--scorecards--rules"></a>
### Nested Schema for `scorecards.rules`

Required:

- `identifier` (String) Identifier of the rule, 1 to 100 characters long, containing letters, digits and the characters `@_=\-`.
- `level` (String) Title of the level the rule belongs to. Must be non-empty. When `levels` is configured, it must be one of its level titles. Port rejects a rule at the first (lowest) level, because entities stay at that level when they pass no rule, so assign rules to the second level or higher.
- `query` (Attributes) Query that decides whether an entity passes the rule. (see [below for nested schema](#nestedatt--scorecards--rules--query))
- `title` (String) Title of the rule. Must be non-empty.

Optional:

- `description` (String) Description of the rule. Must be non-empty.
- `properties` (String) JSON document of values for custom properties of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`. The state shows every key Port holds in the map. A rule's map is always owned whole, because Port replaces the whole rule on every update: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply, and leaving the map out removes every key it holds. Set `{}` to clear it.
- `relations` (String) JSON document of values for custom relations of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\-`, or are `$team`; each value is an identifier, a list of identifiers or `null` to clear the relation. The `scorecard` key is managed by Port and cannot be set. The state shows every key Port holds in the map. A rule's map is always owned whole, because Port replaces the whole rule on every update: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply, and leaving the map out removes every key it holds. Set `{}` to clear it.

<a id="nestedatt--scorecards--rules--query"></a>
### Nested Schema for `scorecards.rules.query`

Required:

- `combinator` (String) How Port combines the conditions. Allowed values are `and` and `or`.
- `conditions` (List of String) List of conditions, each a JSON document. Use jsonencode() to build each condition. Must have at least 1 item, and no item may be null. Each condition is a JSON object that sets `property` or `relation` together with an `operator`. The operators `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` and `doesNotEndsWith` take a `value` that is a string, number, boolean or list of strings. The operators `containsAny` and `in` take a list of strings. The operators `between`, `notBetween` and `=` on a property also take `{from, to}` dates or `{preset}` with one of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. The operators `isEmpty` and `isNotEmpty` take no value and accept an optional boolean `not`.



<a id="nestedatt--scorecards--filter"></a>
### Nested Schema for `scorecards.filter`

Required:

- `combinator` (String) How Port combines the conditions. Allowed values are `and` and `or`.
- `conditions` (List of String) List of conditions, each a JSON document. Use jsonencode() to build each condition. Must have at least 1 item, and no item may be null. Each condition is a JSON object that sets `property` or `relation` together with an `operator`. The operators `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` and `doesNotEndsWith` take a `value` that is a string, number, boolean or list of strings. The operators `containsAny` and `in` take a list of strings. The operators `between`, `notBetween` and `=` on a property also take `{from, to}` dates or `{preset}` with one of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. The operators `isEmpty` and `isNotEmpty` take no value and accept an optional boolean `not`.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_scorecard_group.example
  identity = {
    identifier = "example-production-readiness"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the scorecard group.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_scorecard_group` by its ID. For example:

```terraform
import {
  to = port_scorecard_group.example
  id = "example-production-readiness"
}
```

Using `terraform import`, import `port_scorecard_group` by its ID. For example:

```console
% terraform import port_scorecard_group.example example-production-readiness
```
