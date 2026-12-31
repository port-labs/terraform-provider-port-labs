> [!WARNING]
> **Beta software. Use at your own risk.**
> This is a beta release of version 3.0.0 of the Port provider. It contains breaking changes
> compared with 2.x and may change again before the final release, including further breaking
> changes. It is provided for evaluation and feedback only, without warranty or support
> commitment. Do not use it for production state. Back up your Terraform state before you try it,
> read the [upgrade guide](docs/guides/3.0-upgrade.md), and run `terraform plan` before every apply.
> Terraform never selects a beta through a range such as `~> 3.0`. Pin it exactly, for example
> `version = "3.0.0-beta.1"`.

# What's new in version 3.0.0 of the Port provider

Version 3.0.0 is a major release. It changes arguments, defaults and import formats on many
resources, adds new resources and data sources, and removes one resource. It does not yet include
`port_organization`.

This page summarises the changes and the common themes behind them. The
[upgrade guide](docs/guides/3.0-upgrade.md) lists every change by resource, with the 2.x
behaviour, the 3.0.0 behaviour and the configuration change to make. The
[changelog](CHANGELOG.md) is the short form.

## Before you upgrade

1. Back up your Terraform state.
2. Pin the provider to the new version, then run `terraform init -upgrade` and `terraform plan`.
3. Read the plan before you apply it. Several defaults changed, and some values that 2.x
   accepted until apply are now rejected at plan.
4. Work through the [upgrade guide](docs/guides/3.0-upgrade.md) for each resource you use.

**Requirements.** Terraform 1.12 or later for resource identity import and for the write-only
secret arguments. Terraform 1.14 or later for list resources. Configurations that use none of
those features have no new Terraform version requirement from this release.

## Summary of changes

### Removed

| Item | What to do |
|---|---|
| `port_system_blueprint` resource | Use `port_blueprint_extension`. The old type name stays registered only so that existing configurations fail with a clear error that names the replacement. Remove it from state first (`terraform state rm`, or a `removed` block with `lifecycle { destroy = false }`). The extension's keys stay in Port. |
| `port_organization` resource | Not included in 3.0.0. It is planned for a later release. A configuration that uses it fails at validation. Stay on 2.x for it, or remove the block and run `terraform state rm`, then manage the organization settings in Port. The settings stay as they are. |
| The computed `id` attribute on most resources | Reference `identifier`, or the resource's own key (for example `blueprint`, `name`, `secret_name`). |

### New

| Kind | Name |
|---|---|
| Resources | `port_ai_skill`, `port_blueprint_extension`, `port_mcp_server`, `port_service_account` |
| Data source | `port_search` |
| Data sources | A singular data source for each resource that has an identifier to look up |
| List resources | `port_action`, `port_blueprint`, `port_entity`, `port_scorecard`, `port_team`, `port_workflow` |
| Import | Import by resource identity, in an `import` block, on resources that support it |

### Themes that affect every configuration

**Safer ownership.** 2.x often replaced a whole object when anything changed, which removed
values that other tools or the Port UI had added. 3.0.0 sends only the keys you configure, and
only manages the keys it owns.

- `port_blueprint`, `port_blueprint_relation`, `port_aggregation_properties`,
  `port_blueprint_extension`, `port_entity`, `port_team` and `port_page` now update with a
  sparse `PATCH` of the changed keys. Properties, relations and other values added elsewhere
  now survive an apply.
- After you import one of these, the first apply records the keys in your configuration as
  owned. Name the keys you want managed before that first apply.
- Create no longer adopts an object that already exists. It fails and tells you to import the
  object. For a few resources you can set `force = true` to take over existing keys.

**Validation at plan time.** Invalid identifiers, enum values, lengths, JSON structures and
combinations of arguments that 2.x accepted until apply are now rejected at plan, and the error
names the attribute. Empty strings are rejected for most string arguments. Omit the argument
instead.

**Secrets stay out of state.** Port never returns a secret value, so there was nothing to gain
from storing it.

- `port_organization_secret`: `secret_value` is replaced by the write-only `secret_value_wo`
  with `secret_value_wo_version`.
- `port_webhook`: `security.secret` is replaced by the write-only `security.secret_wo` with
  `security.secret_wo_version`.
- To rotate a secret, increase the version number.

**Import formats.** `:` is a legal character in blueprint and entity identifiers, so the 2.x
form `<blueprint>:<identifier>` was ambiguous. Entities, scorecards and blueprint relations now
import as `<blueprint>,<identifier>`, or by identity:

```hcl
import {
  to = port_entity.example
  identity = {
    blueprint  = "service"
    identifier = "checkout"
  }
}
```

**Server defaults are no longer overridden.** Where Port applies its own default, the argument
is now Optional and Computed, and the provider does not invent a default. If you relied on a
2.x default, set the value explicitly.

**Delete behaviour is explicit.** Resources that Port cannot delete, such as permissions, remove
themselves from state with a warning and leave the last applied values in Port.

**Timestamps** (`created_at`, `updated_at`) are RFC 3339 strings.

## Changes you are most likely to hit

| Resource | Change |
|---|---|
| `port_webhook` | `enabled` now defaults to Port's own value, `true`. 2.x defaulted it to `false`. Set `enabled = false` to keep a webhook disabled. `title` is required. |
| `port_blueprint` | `properties` and the typed property maps are replaced by one `schema` JSON document. `relations`, `mirror_properties`, `calculation_properties`, `ownership` and `changelog_destination` are JSON documents in the Port API shape. `force_delete_entities` and `team_inheritance` are removed. Blueprints with `_`-prefixed identifiers are rejected: use `port_blueprint_extension`. |
| `port_entity` | `properties` and `relations` are single JSON objects instead of typed buckets. `title` is optional. Create no longer overwrites an existing entity. |
| `port_action` | The trigger, user inputs and invocation method moved under `trigger` and `invocation_method`. The deprecated `blueprint` argument is removed. `identifier` is now the global action identifier. |
| `port_action_permissions` | `execute` and `approve` moved up one level. A list you leave out is no longer cleared. Set `[]` to clear it. |
| `port_page_permissions` | A list you leave out is no longer cleared. Set `[]` to clear it. |
| `port_blueprint_relation` | `many` and `required` no longer default to `false` in the provider. Import format changed. |
| `port_aggregation_properties` | `blueprint_identifier` is now `blueprint`. `title` is required. Keys other tools add are left alone. |
| `port_organization_secret` | Write-only secret value. Requires Terraform 1.12 or later. |
| `port_scorecard_group` | No longer enables scorecard groups as a side effect of create. An organization admin must enable them first. Rules are sets, not lists. |
| `port_integration` | `installation_app_type` is required. Changing `installation_id`, `installation_app_type`, `installation_type` or `create_port_resources_origin` now replaces the integration. `notification_channels` is removed. |
| `port_page` | Existing pages must be imported. Page filters are not supported in 3.0.0. `protected` is read-only. |
| `port_folder` | `title` is required. |
| `port_team` | Changing `name` replaces the team. `users` is managed only when you configure it. The computed `identifier` is removed. |
| `port_search` | `query` is replaced by `combinator` and `rules`. `properties` and `relations` in each result are JSON strings. Results are sorted. |
| `port_workflow` | Whole-workflow validation at plan. Workflows with `CURSOR_AGENT`, `DECISION` or `RESOLVED_EVENT_TRIGGER` nodes cannot be managed by this resource. |

## Configuration format changes: examples

In 2.x, `port_blueprint`, `port_entity` and `port_action` described their content with typed
blocks, grouped by property type. In 3.0.0 that content is a JSON document, written with
`jsonencode`, in the shape the Port API uses. The examples below are the same configuration in
both versions. Each was validated with `terraform validate` against its own provider version.

Why the change:

- The document matches the Port API, so field names and structure in the Port documentation
  apply directly. You write `minLength` and `enumColors`, not a second set of names.
- A field that Port adds to its API can be used inside the document without waiting for a
  provider release.
- Key order and whitespace in the JSON do not cause plan differences.

What it costs:

- Terraform no longer type-checks the inside of these documents. The provider validates them at
  plan and the error names the problem, but you write more of the structure yourself.
- Existing configurations must be rewritten. See the [upgrade guide](docs/guides/3.0-upgrade.md).

### Blueprint

2.x:

```hcl
resource "port_blueprint" "service" {
  identifier = "service"
  title      = "Service"
  icon       = "Microservice"

  properties = {
    string_props = {
      name = {
        title    = "Name"
        required = true
      }
      version = {
        title = "Version"
      }
    }
    number_props = {
      replicas = {
        title = "Replicas"
      }
    }
  }

  relations = {
    team = {
      title    = "Team"
      target   = "team"
      required = false
      many     = false
    }
  }
}
```

3.0.0:

```hcl
resource "port_blueprint" "service" {
  identifier = "service"
  title      = "Service"
  icon       = "Microservice"

  schema = jsonencode({
    properties = {
      name     = { type = "string", title = "Name" }
      version  = { type = "string", title = "Version" }
      replicas = { type = "number", title = "Replicas" }
    }
    required = ["name"]
  })

  relations = jsonencode({
    team = { title = "Team", target = "team", required = false, many = false }
  })
}
```

### Entity

2.x:

```hcl
resource "port_entity" "checkout" {
  blueprint  = "service"
  identifier = "checkout"
  title      = "Checkout"

  properties = {
    string_props = {
      language = "go"
    }
    number_props = {
      replicas = 3
    }
    array_props = {
      string_items = {
        tags = ["payments", "critical"]
      }
    }
  }

  relations = {
    single_relations = {
      owner = "platform-team"
    }
    many_relations = {
      deps = ["payments", "inventory"]
    }
  }
}
```

3.0.0:

```hcl
resource "port_entity" "checkout" {
  blueprint  = "service"
  identifier = "checkout"
  title      = "Checkout"

  properties = jsonencode({
    language = "go"
    replicas = 3
    tags     = ["payments", "critical"]
  })

  relations = jsonencode({
    owner = "platform-team"
    deps  = ["payments", "inventory"]
  })
}
```

### Action

2.x:

```hcl
resource "port_action" "create_service" {
  identifier = "create-service"
  title      = "Create service"

  self_service_trigger = {
    operation            = "CREATE"
    blueprint_identifier = "service"
    user_properties = {
      string_props = {
        name = {
          title = "Name"
        }
        tier = {
          title = "Tier"
          enum  = ["gold", "silver"]
        }
      }
    }
  }

  kafka_method = {}
}
```

3.0.0:

```hcl
resource "port_action" "create_service" {
  identifier = "create-service"
  title      = "Create service"

  trigger = {
    self_service = {
      operation            = "CREATE"
      blueprint_identifier = "service"
      user_inputs = {
        properties = {
          name = jsonencode({ type = "string", title = "Name" })
          tier = jsonencode({ type = "string", title = "Tier", enum = ["gold", "silver"] })
        }
      }
    }
  }

  invocation_method = {
    kafka = {}
  }
}
```
### Page

`port_page` did not change format. In 2.x and in 3.0.0, `widgets` is a list of `jsonencode`
strings, and the same widget configuration is valid in both. What changed for pages is ownership
and validation. See the `port_page` section of the [upgrade guide](docs/guides/3.0-upgrade.md).

## Known limitations in 3.0.0

- `port_organization` is not in 3.0.0 (see Removed above).
- 3.0.0 has no state upgraders. Where an argument was renamed or an import ID changed, the
  upgrade guide tells you to import the object again. Run `terraform plan` and read it before you
  apply.
- Page filters on `port_page` are not supported. Manage them in the Port UI.
- `port_workflow` cannot read workflows that contain `CURSOR_AGENT`, `DECISION` or
  `RESOLVED_EVENT_TRIGGER` nodes.
- `port_scorecard_group` depends on a Port feature that is in closed beta. An organization admin
  must enable it before the first apply.
- Port does not accept an update to a scorecard that belongs to a scorecard group through
  `port_scorecard`. The provider reports Port's error and leaves the membership unchanged. Manage
  such scorecards through `port_scorecard_group`.
- There is no state upgrade for `port_scorecard_group`. Import 2.x groups again after you
  update the configuration.

## Getting help

- Resource and data source reference: [`docs/`](docs/)
- Every change by resource: [upgrade guide](docs/guides/3.0-upgrade.md)
- Report a problem: open an issue on this repository, and include the provider version, the
  Terraform version and the plan output with credentials removed.
