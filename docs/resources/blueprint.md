---
page_title: "Port: port_blueprint"
subcategory: "Catalog"
description: |-
  Manages a Port blueprint: the data model of one kind of catalog entity. Update sends only the keys that changed, so keys other tools add are kept. To read a blueprint, see the port_blueprint data source; see the API reference https://docs.port.io/api-reference/create-a-blueprint.
  ~> Note: Changing identifier replaces the blueprint, and Port deletes its entities with it. Every other argument updates in place.
  !> Note: Removing a property, mirror property, calculation property, or relation from configuration deletes its values on every entity, and so does changing a property type. A type change needs allow_property_type_change = true. The same applies to renaming a key, which is a removal plus an addition.
  -> Note: This resource owns only the keys it configures. A property, relation, mirror property, or calculation property that another tool adds (an integration, the Port UI) stays in Port and never enters state. A configured key that already exists in Port and is not managed by this resource fails at apply, naming the key, unless force is true, which adopts it. Removing a configured key from configuration removes it from Port. Destroying the resource deletes the blueprint, together with the keys other tools added.
  -> Note: After import, no key is owned yet. The first apply records the keys in configuration as owned, and keys that are not in configuration drop out of state without being sent to Port.
  -> Note: aggregation_properties belong to port_aggregation_properties, and permissions to port_blueprint_permissions. A relation can be configured here or in port_blueprint_relation, never both for one key; use the relation resource when two blueprints point at each other.
  -> Note: Identifiers that start with _ are Port system blueprints and are refused at plan. Use port_team for teams, port_scorecard for scorecards, and port_blueprint_extension for other system blueprints.
  ~> Note: Destroy fails while the blueprint has entities and never deletes them. Delete the entities first. A relation target or a mirror property path that Port rejects, and a schema that does not match the entities, fail at apply and not at plan.
  -> Note: Reading needs the read:blueprints scope. Identity needs Terraform v1.12.0 or later.
---

# Resource: port_blueprint

Manages a Port blueprint: the data model of one kind of catalog entity. Update sends only the keys that changed, so keys other tools add are kept. To read a blueprint, see the `port_blueprint` data source; see the [API reference](https://docs.port.io/api-reference/create-a-blueprint).

~> **Note:** Changing `identifier` replaces the blueprint, and Port deletes its entities with it. Every other argument updates in place.

!> **Note:** Removing a property, mirror property, calculation property, or relation from configuration deletes its values on every entity, and so does changing a property `type`. A `type` change needs `allow_property_type_change = true`. The same applies to renaming a key, which is a removal plus an addition.

-> **Note:** This resource owns only the keys it configures. A property, relation, mirror property, or calculation property that another tool adds (an integration, the Port UI) stays in Port and never enters state. A configured key that already exists in Port and is not managed by this resource fails at apply, naming the key, unless `force` is `true`, which adopts it. Removing a configured key from configuration removes it from Port. Destroying the resource deletes the blueprint, together with the keys other tools added.

-> **Note:** After import, no key is owned yet. The first apply records the keys in configuration as owned, and keys that are not in configuration drop out of state without being sent to Port.

-> **Note:** `aggregation_properties` belong to `port_aggregation_properties`, and permissions to `port_blueprint_permissions`. A relation can be configured here or in `port_blueprint_relation`, never both for one key; use the relation resource when two blueprints point at each other.

-> **Note:** Identifiers that start with `_` are Port system blueprints and are refused at plan. Use `port_team` for teams, `port_scorecard` for scorecards, and `port_blueprint_extension` for other system blueprints.

~> **Note:** Destroy fails while the blueprint has entities and never deletes them. Delete the entities first. A relation target or a mirror property path that Port rejects, and a `schema` that does not match the entities, fail at apply and not at plan.

-> **Note:** Reading needs the `read:blueprints` scope. Identity needs Terraform v1.12.0 or later.

## Example Usage

### Basic Usage

```terraform
resource "port_blueprint" "example" {
  identifier  = "example-service"
  title       = "Service"
  description = "A service that runs in production."
  icon        = "Microservice"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
      version = {
        type  = "string"
        title = "Version"
      }
    }
    required = ["name"]
  })
}
```

### With-Mirror-Property

```terraform
resource "port_blueprint" "example_environment" {
  identifier = "example-environment"
  title      = "Environment"
  schema = jsonencode({
    properties = {
      region = {
        type  = "string"
        title = "Region"
      }
    }
  })
}

resource "port_blueprint" "example" {
  identifier = "example-service"
  title      = "Service"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
    }
  })
  relations = jsonencode({
    environment = {
      target = port_blueprint.example_environment.identifier
    }
  })
  mirror_properties = jsonencode({
    region = {
      path  = "environment.region"
      title = "Region"
    }
  })
  calculation_properties = jsonencode({
    label = {
      calculation = ".identifier"
      type        = "string"
    }
  })
}
```

### With-Relation

```terraform
resource "port_blueprint" "example_environment" {
  identifier = "example-environment"
  title      = "Environment"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
    }
  })
}

resource "port_blueprint" "example" {
  identifier = "example-service"
  title      = "Service"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
    }
  })
  relations = jsonencode({
    environment = {
      target   = port_blueprint.example_environment.identifier
      title    = "Runs in"
      many     = false
      required = false
    }
  })
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `identifier` (String) Identifier of the blueprint. Changing this replaces the blueprint, which deletes its entities. Must be 1 to 100 characters from letters, digits, and `@_.+:\/-`, and not `.` or `..`. Identifiers that start with `_` are Port system blueprints managed by other resources (`port_team`, `port_scorecard`, `port_blueprint_extension`) and are refused.
- `schema` (String) JSON document of the properties this resource owns, with the API fields `properties` and `required`. Use jsonencode() to build it. `properties` is required and maps each property identifier (1 to 100 characters from letters, digits, and `@_=-\`) to an object that sets `type` (`string`, `number`, `boolean`, `object`, or `array`) and may set `format`, `title`, `description`, `icon`, and the other property fields; `required` lists the identifiers of required properties. Properties Port or other tools add are left as they are. See [properties](https://docs.port.io/context-lake/data-model/setup-blueprint/properties/overview). Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan. Port also keeps the `required` entries it has, so removing an identifier from `required` while the property stays fails at plan; remove the property instead.
- `title` (String) Title of the blueprint shown in the Port catalog. Must be 1 to 100 characters.

### Optional

- `allow_property_type_change` (Boolean) Whether to allow a change of a property `type` in `schema`. Changing the type of a property deletes its values on every entity, so the change is rejected at plan unless this is `true`. It is a provider-only setting that Port never returns; omitting it is the same as `false`.
- `calculation_properties` (String) JSON document of the calculation properties this resource owns. Use jsonencode() to build it. Each key is a property identifier (1 to 100 characters from letters, digits, and `@_=-\`) whose value is an object that sets `calculation`, a JQ expression, and `type` (`string`, `number`, `boolean`, `object`, or `array`), and may set `format`, `title`, `description`, `icon`, and the other calculation fields. See [calculation properties](https://docs.port.io/context-lake/data-model/setup-blueprint/properties/calculation-property/). Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan.
- `changelog_destination` (String) JSON document of where the changelog of the blueprint is sent. Use jsonencode() to build it. `type` is `WEBHOOK` or `KAFKA`; `WEBHOOK` requires `url` and may set `agent`, and `KAFKA` allows no other key. Port cannot remove a destination once it is set, so removing it from configuration fails at plan. Port's PATCH rejects a null for a nested field, so it cannot switch between `WEBHOOK` and `KAFKA` or lose `url` or `agent` in place: change the `url` and `agent` values in place, or replace the blueprint with `terraform apply -replace=port_blueprint.<name>`, which deletes its entities.
- `create_catalog_page` (Boolean) Whether to create a catalog page for the blueprint under Interface. It is sent on create only, and Port never returns it. Default value: `false`.
- `description` (String) Description of the blueprint. Must be 1 to 200 characters. Removing it from configuration clears the description.
- `force` (Boolean) Whether to adopt configured keys that already exist in Port and are not managed by this resource. By default, such a key fails the apply, naming the key. With `true`, the configured definition is merged over the existing one and the key becomes managed by this resource. It is a provider-only setting that Port never returns; omitting it is the same as `false`.
- `icon` (String) Icon of the blueprint. Must be non-empty. Removing it from configuration clears the icon.
- `include_in_global_search` (Boolean) Whether to include the entities of the blueprint in global search. It overrides the organization setting; removing it from configuration clears the override.
- `mirror_properties` (String) JSON document of the mirror properties this resource owns. Use jsonencode() to build it. Each key is a property identifier (1 to 100 characters from letters, digits, and `@_=-\`) whose value is an object that sets `path`, relation identifiers separated by dots that end in a property, and may set `title`. A path Port rejects fails at apply. See [mirror properties](https://docs.port.io/context-lake/data-model/setup-blueprint/properties/mirror-property/). Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan.
- `ownership` (String) JSON document of how entities of the blueprint get their owning teams. Use jsonencode() to build it. `type` is `Direct` or `Inherited`; `Inherited` requires `path`, the relations that lead to a blueprint with `Direct` ownership, and `Direct` does not allow it. `title` is at most 100 characters. Removing the document from configuration resets the ownership to `Direct` with the default title. Port's PATCH rejects a null for a nested field, so ownership cannot go from `Inherited` to `Direct` in place (it would drop `path`): change `path` and `title` in place, or replace the blueprint with `terraform apply -replace=port_blueprint.<name>`, which deletes its entities.
- `relations` (String) JSON document of the relations this resource owns. Use jsonencode() to build it. Each key is a relation identifier (1 to 100 characters from letters, digits, and `@_=-\`) whose value is an object that sets `target`, the blueprint identifier, and may set `required`, `many`, `title`, `description`, `type`, and `union`; `union` needs `many` to be true. A target that does not exist is rejected by Port at apply. See [relations](https://docs.port.io/context-lake/data-model/setup-blueprint/relate-blueprints). Removing the nested `title`, `description` or `icon` of a definition clears it; Port cannot remove any other nested field, so removing one fails at plan.

### Read-Only

- `created_at` (String) Time the blueprint was created, in RFC 3339 format.
- `created_by` (String) User or credential that created the blueprint.
- `updated_at` (String) Time the blueprint was last updated, in RFC 3339 format. It changes on every write.
- `updated_by` (String) User or credential that last updated the blueprint. It changes on every write.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_blueprint.example
  identity = {
    identifier = "example-service"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the blueprint.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_blueprint` by its ID. For example:

```terraform
import {
  to = port_blueprint.example
  id = "example-service"
}
```

Using `terraform import`, import `port_blueprint` by its ID. For example:

```console
% terraform import port_blueprint.example example-service
```
