---
page_title: "Port: port_blueprint_permissions"
subcategory: "Catalog"
description: |-
  Manages the catalog permissions https://docs.port.io/context-lake/consuming-the-lake/govern-data-access/examples/ of a Port blueprint: who can read, register, update and unregister its entities, and who can update individual properties and relations. To read the permissions without managing them, use the port_blueprint_permissions data source.
  -> Note: A blueprint has permissions from the moment it is created, so Create takes over the keys this resource models and overwrites them; it never fails because permissions already exist. Use one port_blueprint_permissions resource per blueprint: two resources for the same blueprint overwrite each other.
  ~> Note: Changing blueprint_identifier replaces the resource.
  ~> Note: Destroying this resource removes it from Terraform state only. Port has no API to delete permissions or reset them to defaults, so they stay in Port as last applied, and Terraform shows a warning.
  -> Note: entities.read is optional because Port returns a default when it was never set. Terraform keeps Port's value in state; removing read from the configuration stops managing it and leaves Port's value as it is.
  -> Note: Port merges update_properties and update_relations by key, so Terraform writes only the keys declared here. A key removed from the configuration is reset to an entry with no users, roles or teams, which is Port's default, but only when this resource wrote that key earlier (it records them in private state). Keys set elsewhere (for example in the Port UI) are never sent, and a refresh never adds them to state. Import reads the existing entries that have users, roles or teams into state: those the configuration does not declare show as a one-time difference and are not written. Entries Port adds for the blueprint's own properties and relations with no users, roles or teams are Port's default and are not stored unless declared.
  -> Note: This resource does not manage readProperties (property-level read restrictions) and never sends it.
  -> Note: Port validates users, roles, teams, property keys, relation keys and policy rules when it receives them. A value that does not exist fails at apply with an error on entities, not at plan.
  -> Note: Reading permissions needs the read:blueprints scope. The Port API declares no scope for updating them.
  -> Note: users, roles and teams are sets, so their order does not matter. Resource identity needs Terraform 1.12.0 or later; import by ID works on older versions.
---

# Resource: port_blueprint_permissions

Manages the [catalog permissions](https://docs.port.io/context-lake/consuming-the-lake/govern-data-access/examples/) of a Port blueprint: who can read, register, update and unregister its entities, and who can update individual properties and relations. To read the permissions without managing them, use the `port_blueprint_permissions` data source.

-> **Note:** A blueprint has permissions from the moment it is created, so Create takes over the keys this resource models and overwrites them; it never fails because permissions already exist. Use one `port_blueprint_permissions` resource per blueprint: two resources for the same blueprint overwrite each other.

~> **Note:** Changing `blueprint_identifier` replaces the resource.

~> **Note:** Destroying this resource removes it from Terraform state only. Port has no API to delete permissions or reset them to defaults, so they stay in Port as last applied, and Terraform shows a warning.

-> **Note:** `entities.read` is optional because Port returns a default when it was never set. Terraform keeps Port's value in state; removing `read` from the configuration stops managing it and leaves Port's value as it is.

-> **Note:** Port merges `update_properties` and `update_relations` by key, so Terraform writes only the keys declared here. A key removed from the configuration is reset to an entry with no users, roles or teams, which is Port's default, but only when this resource wrote that key earlier (it records them in private state). Keys set elsewhere (for example in the Port UI) are never sent, and a refresh never adds them to state. Import reads the existing entries that have users, roles or teams into state: those the configuration does not declare show as a one-time difference and are not written. Entries Port adds for the blueprint's own properties and relations with no users, roles or teams are Port's default and are not stored unless declared.

-> **Note:** This resource does not manage `readProperties` (property-level read restrictions) and never sends it.

-> **Note:** Port validates users, roles, teams, property keys, relation keys and `policy` rules when it receives them. A value that does not exist fails at apply with an error on `entities`, not at plan.

-> **Note:** Reading permissions needs the `read:blueprints` scope. The Port API declares no scope for updating them.

-> **Note:** `users`, `roles` and `teams` are sets, so their order does not matter. Resource identity needs Terraform 1.12.0 or later; import by ID works on older versions.

## Example Usage

### Basic Usage

```terraform
resource "port_blueprint_permissions" "example" {
  blueprint_identifier = "example-service"

  entities = {
    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }

    update_metadata_properties = {
      icon       = { roles = ["Admin"] }
      title      = { roles = ["Admin"] }
      team       = { roles = ["Admin"] }
      identifier = { roles = ["Admin"] }
    }
  }
}
```

### Policy

```terraform
resource "port_blueprint_permissions" "example" {
  blueprint_identifier = "example-service"

  entities = {
    read = {
      roles = ["Admin", "Member"]

      policy = jsonencode({
        combinator = "and"
        rules = [
          { property = "$blueprint", operator = "=", value = "example-service" },
        ]
      })
    }

    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }

    update_metadata_properties = {
      icon       = { roles = ["Admin"] }
      title      = { roles = ["Admin"] }
      team       = { roles = ["Admin"] }
      identifier = { roles = ["Admin"] }
    }
  }
}
```

### Property-Permissions

```terraform
resource "port_blueprint_permissions" "example" {
  blueprint_identifier = "example-service"

  entities = {
    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }

    update_metadata_properties = {
      icon       = { roles = ["Admin"] }
      title      = { roles = ["Admin"] }
      team       = { roles = ["Admin"] }
      identifier = { roles = ["Admin"] }
    }

    update_properties = {
      example_property = { roles = ["Admin"] }
    }

    update_relations = {
      example_relation = { owned_by_team = true }
    }
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `blueprint_identifier` (String) Identifier of the blueprint whose permissions are managed. Must be 1 to 100 characters from letters, digits and `@_.+:\/-`, and not `.` or `..`. Changing this replaces the resource.
- `entities` (Attributes) Permissions on the entities of the blueprint: who can read, register, update and unregister them, and who can update individual properties and relations. (see [below for nested schema](#nestedatt--entities))

<a id="nestedatt--entities"></a>
### Nested Schema for `entities`

Required:

- `register` (Attributes) Permissions to register entities. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--register))
- `unregister` (Attributes) Permissions to unregister entities. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--unregister))
- `update` (Attributes) Permissions to update entities. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--update))
- `update_metadata_properties` (Attributes) Permissions to update the metadata properties of entities (`$icon`, `$title`, `$team` and `$identifier`). Terraform attribute names cannot start with `$`, so the four keys have their own attributes here. (see [below for nested schema](#nestedatt--entities--update_metadata_properties))

Optional:

- `read` (Attributes) Permissions to read entities. Port returns its own value when this is omitted, and Terraform keeps it in state without managing it; removing it from configuration stops managing it. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--read))
- `update_properties` (Attributes Map) Permissions to update individual properties of entities, by property key. Terraform writes only the keys declared here; a key removed from the configuration is reset to an entry with no users, roles or teams. Keys must match `^[A-Za-z0-9@_=\-]+$` and be at most 100 characters; a key starting with `$` is rejected. (see [below for nested schema](#nestedatt--entities--update_properties))
- `update_relations` (Attributes Map) Permissions to update individual relations of entities, by relation key. Terraform writes only the keys declared here; a key removed from the configuration is reset to an entry with no users, roles or teams. Keys must match `^[A-Za-z0-9@_=\-]+$` and be at most 100 characters; a key starting with `$` is rejected. (see [below for nested schema](#nestedatt--entities--update_relations))

<a id="nestedatt--entities--register"></a>
### Nested Schema for `entities.register`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `policy` (String) JSON Entities query that limits which entities the action applies to. Use `jsonencode()` to build it. Must be a JSON object with `combinator` (`and` or `or`) and `rules`; each rule uses the keys and operators of one rule type in the Port Entities query, and a nested group has the same shape. Port evaluates it, so a property or relation that does not exist fails at apply. Key order and whitespace do not matter.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--unregister"></a>
### Nested Schema for `entities.unregister`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `policy` (String) JSON Entities query that limits which entities the action applies to. Use `jsonencode()` to build it. Must be a JSON object with `combinator` (`and` or `or`) and `rules`; each rule uses the keys and operators of one rule type in the Port Entities query, and a nested group has the same shape. Port evaluates it, so a property or relation that does not exist fails at apply. Key order and whitespace do not matter.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--update"></a>
### Nested Schema for `entities.update`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `policy` (String) JSON Entities query that limits which entities the action applies to. Use `jsonencode()` to build it. Must be a JSON object with `combinator` (`and` or `or`) and `rules`; each rule uses the keys and operators of one rule type in the Port Entities query, and a nested group has the same shape. Port evaluates it, so a property or relation that does not exist fails at apply. Key order and whitespace do not matter.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--update_metadata_properties"></a>
### Nested Schema for `entities.update_metadata_properties`

Required:

- `icon` (Attributes) Permissions to update the `$icon` metadata property. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--update_metadata_properties--icon))
- `identifier` (Attributes) Permissions to update the `$identifier` metadata property. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--update_metadata_properties--identifier))
- `team` (Attributes) Permissions to update the `$team` metadata property. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--update_metadata_properties--team))
- `title` (Attributes) Permissions to update the `$title` metadata property. Who is allowed to perform the action: users, roles and teams, or the owning team. (see [below for nested schema](#nestedatt--entities--update_metadata_properties--title))

<a id="nestedatt--entities--update_metadata_properties--icon"></a>
### Nested Schema for `entities.update_metadata_properties.icon`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--update_metadata_properties--identifier"></a>
### Nested Schema for `entities.update_metadata_properties.identifier`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--update_metadata_properties--team"></a>
### Nested Schema for `entities.update_metadata_properties.team`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--update_metadata_properties--title"></a>
### Nested Schema for `entities.update_metadata_properties.title`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.



<a id="nestedatt--entities--read"></a>
### Nested Schema for `entities.read`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. When omitted, Port decides the value and Terraform stores what Port returns.
- `policy` (String) JSON Entities query that limits which entities the action applies to. Use `jsonencode()` to build it. Must be a JSON object with `combinator` (`and` or `or`) and `rules`; each rule uses the keys and operators of one rule type in the Port Entities query, and a nested group has the same shape. Port evaluates it, so a property or relation that does not exist fails at apply. Key order and whitespace do not matter.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--update_properties"></a>
### Nested Schema for `entities.update_properties`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.


<a id="nestedatt--entities--update_relations"></a>
### Nested Schema for `entities.update_relations`

Optional:

- `owned_by_team` (Boolean) Whether to determine access by team ownership instead of roles or direct assignment. When `true`, every user can perform the action on entities that belong to their teams. Default value: `false`.
- `roles` (Set of String) Roles that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `teams` (Set of String) Teams that are allowed to perform the action. Each item must be non-empty. Default value: `[]`.
- `users` (Set of String) Emails of users who are allowed to perform the action. Each item must be non-empty. Default value: `[]`.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_blueprint_permissions.example

  identity = {
    blueprint_identifier = "example-service"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `blueprint_identifier` (String) Identifier of the blueprint whose permissions are managed.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_blueprint_permissions` by its ID. For example:

```terraform
import {
  to = port_blueprint_permissions.example
  id = "example-service"
}
```

Using `terraform import`, import `port_blueprint_permissions` by its ID. For example:

```console
% terraform import port_blueprint_permissions.example example-service
```
