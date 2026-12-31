---
page_title: "Port: port_blueprint_extension"
subcategory: "Catalog"
description: |-
  Manages properties, relations, mirror properties, calculation properties, required property names, and the global search setting of an existing blueprint that Terraform does not create, such as a system blueprint (_user, _team) or a blueprint created by an integration. The resource writes only the keys named in its configuration and never creates, replaces, or deletes the blueprint.
  ~> Note: Port-managed keys of a system blueprint cannot be changed. Setting one fails at apply and names the key. A key that already exists on the blueprint and is not managed by this resource also fails at apply unless force is true.
  !> Note: Removing a property or relation from the configuration, or destroying the resource, removes it from the blueprint and deletes the property values on every entity. Changing the type of a property or the union of a relation fails at plan: remove the key in one apply and add it in the next.
  ~> Note: Use port_blueprint with its own inline attributes for a blueprint that Terraform creates, port_blueprint_relation for a relation of a blueprint managed by port_blueprint, and port_aggregation_properties for aggregation properties. Do not manage the same key with two resources. This resource extends the _team and _scorecard system blueprints but never their entities, which belong to port_team and port_scorecard.
  -> Note: Destroy resets only the keys this resource manages (set to null in Port) and never deletes the blueprint. Keys that other tools own are never read into state and never sent. A name left in schema.required after its property is removed stays in Port, because Port merges that array and cannot remove a name from it; a warning names it.
  -> Note: After an import, the first plan records the keys in your configuration that already exist in Port as managed, so a later change or destroy resets them. Keys that exist in Port but not in the configuration are never sent, not even as null, and leave state on the first apply. A destroy that follows an import without any apply cannot rely on that record: it removes the resource from state, leaves the keys in Port, and warns naming them.
  -> Note: Reading needs the read:blueprints scope. The Port API declares no write scope for blueprints. Resource identity needs Terraform v1.12.0 or later.
---

# Resource: port_blueprint_extension

Manages properties, relations, mirror properties, calculation properties, required property names, and the global search setting of an existing blueprint that Terraform does not create, such as a system blueprint (`_user`, `_team`) or a blueprint created by an integration. The resource writes only the keys named in its configuration and never creates, replaces, or deletes the blueprint.

~> **Note:** Port-managed keys of a system blueprint cannot be changed. Setting one fails at apply and names the key. A key that already exists on the blueprint and is not managed by this resource also fails at apply unless `force` is `true`.

!> **Note:** Removing a property or relation from the configuration, or destroying the resource, removes it from the blueprint and deletes the property values on every entity. Changing the `type` of a property or the `union` of a relation fails at plan: remove the key in one apply and add it in the next.

~> **Note:** Use `port_blueprint` with its own inline attributes for a blueprint that Terraform creates, `port_blueprint_relation` for a relation of a blueprint managed by `port_blueprint`, and `port_aggregation_properties` for aggregation properties. Do not manage the same key with two resources. This resource extends the `_team` and `_scorecard` system blueprints but never their entities, which belong to `port_team` and `port_scorecard`.

-> **Note:** Destroy resets only the keys this resource manages (set to `null` in Port) and never deletes the blueprint. Keys that other tools own are never read into state and never sent. A name left in `schema.required` after its property is removed stays in Port, because Port merges that array and cannot remove a name from it; a warning names it.

-> **Note:** After an import, the first plan records the keys in your configuration that already exist in Port as managed, so a later change or destroy resets them. Keys that exist in Port but not in the configuration are never sent, not even as `null`, and leave state on the first apply. A destroy that follows an import without any apply cannot rely on that record: it removes the resource from state, leaves the keys in Port, and warns naming them.

-> **Note:** Reading needs the `read:blueprints` scope. The Port API declares no write scope for blueprints. Resource identity needs Terraform v1.12.0 or later.

## Example Usage

### Basic Usage

```terraform
resource "port_blueprint_extension" "example" {
  identifier = "_user"
  properties = jsonencode({
    nickname = { type = "string", title = "Nickname", description = "Display name" }
    age      = { type = "number", title = "Age" }
  })
  required_properties = ["nickname"]
  relations = jsonencode({
    squad = { target = "_team", required = false, many = false, title = "Squad" }
  })
}
```

### With-Calculation

```terraform
resource "port_blueprint_extension" "example" {
  identifier = "_user"
  properties = jsonencode({
    nickname = {
      type  = "string"
      title = "Nickname"
    }
  })
  required_properties = ["nickname"]
  calculation_properties = jsonencode({
    shout = {
      type        = "string"
      title       = "Shouted nickname"
      calculation = ".properties.nickname | ascii_upcase"
    }
  })
}
```

### With-Relation

```terraform
resource "port_blueprint_extension" "example" {
  identifier = "_team"
  relations = jsonencode({
    lead = {
      target   = "_user"
      title    = "Lead"
      required = false
      many     = false
    }
  })
  mirror_properties = jsonencode({
    lead_title = {
      path  = "lead.$title"
      title = "Lead name"
    }
  })
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `identifier` (String) Identifier of the existing blueprint to extend. Changing this replaces the blueprint extension. Uses letters, digits, and the characters `@_.+:\/-`, is 1 to 100 characters long, and is not `.` or `..`.

### Optional

- `calculation_properties` (String) JSON document of the calculation properties to add to the blueprint, keyed by calculation property identifier. Use jsonencode() to build it. Each value needs `calculation` and `type` (`string`, `number`, `boolean`, `object`, or `array`) and may set `title` (at most 100 characters), `description`, `icon`, `format` (`date-time`, `url`, `email`, `idn-email`, `ipv4`, `ipv6`, `markdown`, `yaml`, `user`, `team`, `duration`, `proto`, `labeled-url`, or `label`), `dateFormat`, `spec`, `specAuthentication`, `labelConfig`, `colorized`, `colors`, and `items`. Keys use letters, digits, and the characters `@_=-` and are at most 100 characters long. Every value is an object; null values are rejected, so omit a key to remove it. Port merges the fields of an existing entry and cannot clear one, so removing a field from an entry (for example `description`) is rejected at plan time; set a new value, or remove the key in one apply and add it again in the next.
- `force` (Boolean) Whether to take over keys that already exist on the blueprint and are not managed by this resource. Without it, such a key fails at apply. Terraform stores the value only; Port does not return it. Keys that Port manages on a system blueprint can never be taken over.
- `include_in_global_search` (Boolean) Whether to include the entities of the blueprint in global search. When set, this resource manages the setting; removing it from the configuration clears the override in Port.
- `mirror_properties` (String) JSON document of the mirror properties to add to the blueprint, keyed by mirror property identifier. Use jsonencode() to build it. Each value needs a dotted `path` such as `team.name` and may set a `title` of at most 100 characters. Keys use letters, digits, and the characters `@_=-` and are at most 100 characters long. Every value is an object; null values are rejected, so omit a key to remove it. Port merges the fields of an existing entry and cannot clear one, so removing a field from an entry (for example `description`) is rejected at plan time; set a new value, or remove the key in one apply and add it again in the next.
- `properties` (String) JSON document of the properties to add to the blueprint, keyed by property identifier. Use jsonencode() to build it. Each value is a property definition in the Port API shape with a required `type` (`string`, `number`, `boolean`, `object`, or `array`), an optional `format` (`date-time`, `url`, `email`, `idn-email`, `ipv4`, `ipv6`, `markdown`, `yaml`, `user`, `blueprints`, `team`, `timer`, `duration`, `proto`, `labeled-url`, or `label`), and an optional `title` of at most 100 characters. Keys use letters, digits, and the characters `@_=-` and are at most 100 characters long. Every value is an object; null values are rejected, so omit a key to remove it. Port merges the fields of an existing entry and cannot clear one, so removing a field from an entry (for example `description`) is rejected at plan time; set a new value, or remove the key in one apply and add it again in the next.
- `relations` (String) JSON document of the relations to add to the blueprint, keyed by relation identifier. Use jsonencode() to build it. Each value needs `target` (blueprint identifier), `required`, and `many`, and may set `title` (at most 100 characters), `description`, `type`, and `union` (needs `many` to be `true`). Keys use letters, digits, and the characters `@_=-` and are at most 100 characters long. Every value is an object; null values are rejected, so omit a key to remove it. Port merges the fields of an existing entry and cannot clear one, so removing a field from an entry (for example `description`) is rejected at plan time; set a new value, or remove the key in one apply and add it again in the next.
- `required_properties` (Set of String) Names of the properties from `properties` that entities must set. Contains at least one name; each name is a key of `properties`, uses letters, digits, and the characters `@_=-`, and is 1 to 100 characters long. Required names that Port manages on a system blueprint are kept. Port has no per-name update for the required list, so this resource sends the complete list; another tool that changes it at the same moment can lose that change. Port merges the list and rejects a null for it, so a name cannot be removed while its property stays: the plan fails with `Required name cannot be removed in place`; remove the property in the same apply instead, and Port can keep the name in its list.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_blueprint_extension.example
  identity = {
    identifier = "_user"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the blueprint that is extended.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_blueprint_extension` by its ID. For example:

```terraform
import {
  to = port_blueprint_extension.example
  id = "_user"
}
```

Using `terraform import`, import `port_blueprint_extension` by its ID. For example:

```console
% terraform import port_blueprint_extension.example _user
```
