---
page_title: "Port: port_webhook"
subcategory: "Integrations"
description: |-
  Manages a Port webhook that ingests events into the catalog. To read a webhook, see the port_webhook data source https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/webhook.
  ~> Note: Changing identifier replaces the webhook. Every other attribute is updated in place.
  ~> Note: The secret is write-only. Set security.secret_wo together with security.secret_wo_version: the provider sends the secret when the webhook is created and when the version changes, and Terraform never stores it in state. Increment the version to rotate the secret. While a secret is configured, changing any other security setting, including reverting an edit made in the Port UI, requires a new secret_wo_version in the same change: the plan fails otherwise, because the provider sends the secret only on create or when the version changes.
  -> Note: Managing webhooks needs the moderator or admin role. Port sets enabled to true when it is omitted. Terraform 1.12.0 or later is required, because the write-only secret needs Terraform 1.11 and resource identity needs 1.12.
  -> Note: Creating a webhook whose identifier exists fails instead of adopting it; import it first with its identifier. The resource owns the whole webhook, so an edit in the Port UI shows as a change on the next plan. Build a query-object value, such as an entity identifier, with jsonencode(). Destroying the resource deletes the webhook. Webhook concepts are in the Port documentation https://docs.port.io/context-lake/ingestion/ingest-data-into-port/webhook/ingest-via-webhooks-overview/.
---

# Resource: port_webhook

Manages a Port webhook that ingests events into the catalog. To read a webhook, see the [`port_webhook` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/webhook).

~> **Note:** Changing `identifier` replaces the webhook. Every other attribute is updated in place.

~> **Note:** The secret is write-only. Set `security.secret_wo` together with `security.secret_wo_version`: the provider sends the secret when the webhook is created and when the version changes, and Terraform never stores it in state. Increment the version to rotate the secret. While a secret is configured, changing any other `security` setting, including reverting an edit made in the Port UI, requires a new `secret_wo_version` in the same change: the plan fails otherwise, because the provider sends the secret only on create or when the version changes.

-> **Note:** Managing webhooks needs the `moderator` or `admin` role. Port sets `enabled` to `true` when it is omitted. Terraform 1.12.0 or later is required, because the write-only secret needs Terraform 1.11 and resource identity needs 1.12.

-> **Note:** Creating a webhook whose identifier exists fails instead of adopting it; import it first with its identifier. The resource owns the whole webhook, so an edit in the Port UI shows as a change on the next plan. Build a query-object value, such as an entity identifier, with `jsonencode()`. Destroying the resource deletes the webhook. Webhook concepts are in the [Port documentation](https://docs.port.io/context-lake/ingestion/ingest-data-into-port/webhook/ingest-via-webhooks-overview/).

## Example Usage

### Basic Usage

```terraform
# The "example-service" blueprint must exist before the webhook maps events to it.
resource "port_webhook" "example" {
  identifier  = "example-webhook"
  title       = "Example webhook"
  description = "Ingests service events into the catalog"
  icon        = "Webhook"
  enabled     = true

  mappings = [{
    blueprint = "example-service"
    filter    = ".body.action == \"created\""
    entity = {
      identifier = ".body.service.name"
      title      = ".body.service.title"
      properties = {
        language = ".body.service.language"
      }
    }
  }]
}
```

### With-Delete-Mapping

```terraform
# A webhook can create entities and delete them. Query-object values, such as a relation target, use jsonencode().
resource "port_webhook" "example" {
  identifier = "example-webhook"
  title      = "Example webhook"

  mappings = [
    {
      blueprint = "example-service"
      filter    = ".body.action == \"created\""
      entity = {
        identifier = ".body.service.name"
        title      = ".body.service.title"
        relations = {
          team = jsonencode({
            combinator = "\"and\""
            rules = [{
              property = "\"$identifier\""
              operator = "\"=\""
              value    = ".body.service.team"
            }]
          })
        }
      }
    },
    {
      blueprint = "example-service"
      filter    = ".body.action == \"deleted\""
      operation = {
        type              = "delete"
        delete_dependents = true
      }
      entity = {
        identifier = ".body.service.name"
      }
    },
  ]
}
```

### With-Security

```terraform
# The secret is write-only: Terraform sends it but never stores it in state.
# Increment secret_wo_version to send a new secret.
resource "port_webhook" "example" {
  identifier = "example-webhook"
  title      = "Example webhook"

  mappings = [{
    blueprint = "example-service"
    entity = {
      identifier = ".body.service.name"
      title      = ".body.service.title"
    }
  }]

  security = {
    signature_header_name   = "X-Hub-Signature-256"
    signature_algorithm     = "sha256"
    signature_prefix        = "sha256="
    request_identifier_path = ".body.delivery_id"
    secret_wo               = "replace-with-the-shared-secret"
    secret_wo_version       = 1
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `title` (String) Title of the webhook. Use at most 30 characters.

### Optional

- `description` (String) Description of the webhook. Use at most 200 characters. Removing it clears the description.
- `enabled` (Boolean) Whether to process the events sent to the webhook. Port sets `true` when this is omitted.
- `icon` (String) Icon of the webhook in the Port UI. Removing it clears the icon.
- `identifier` (String) Identifier of the webhook. Use 1 to 30 characters. Port generates one when omitted. Changing this replaces the webhook.
- `integration_type` (String) Type of the webhook integration. Allowed values are `custom` and `template`. Port sets it when this is omitted.
- `mappings` (Attributes List) Mappings that turn a received event into catalog changes, in the order Port applies them. Each mapping creates or deletes one entity: the `operation` type is `create` or `delete`, and a `delete` mapping accepts only the `identifier` of its `entity`. Removing the attribute clears every mapping. (see [below for nested schema](#nestedatt--mappings))
- `security` (Attributes) Settings Port uses to verify that an event comes from its sender. The signature algorithm is `sha1`, `sha256` or `plain`. Removing the object clears every setting. Port never returns the secret, so it is write-only: see `secret_wo`. (see [below for nested schema](#nestedatt--security))

### Read-Only

- `created_at` (String) Time the webhook was created, in RFC 3339 format.
- `created_by` (String) Identifier of the user or app that created the webhook.
- `updated_at` (String) Time the webhook was last updated, in RFC 3339 format.
- `updated_by` (String) Identifier of the user or app that last updated the webhook.
- `url` (String) URL that receives the events of the webhook.
- `webhook_key` (String) Key that Port assigns to the webhook. It forms the `url` and never changes.

<a id="nestedatt--mappings"></a>
### Nested Schema for `mappings`

Required:

- `blueprint` (String) Identifier of the blueprint the mapped entity belongs to.
- `entity` (Attributes) Entity the mapping creates or deletes. A `delete` mapping accepts only `identifier`: `title`, `icon`, `team`, `properties` and `relations` must be omitted. (see [below for nested schema](#nestedatt--mappings--entity))

Optional:

- `filter` (String) Condition, written as a jq expression, that decides whether an event is mapped. Port maps the event only when it returns `true`.
- `items_to_parse` (String) Selector, written as a jq expression, for the array of items to map. Port maps one entity per item.
- `operation` (Attributes) Operation Port runs for a matched event. Use `delete_dependents` only with the `delete` type. (see [below for nested schema](#nestedatt--mappings--operation))

<a id="nestedatt--mappings--entity"></a>
### Nested Schema for `mappings.entity`

Required:

- `identifier` (String) Identifier of the entity. A value is a jq expression, or a JSON document built with jsonencode() that has the keys `combinator` and `rules` and no others. Port evaluates every string inside the document as a jq expression, so write a literal in quotes: `combinator = "\"and\""`.

Optional:

- `icon` (String) Icon of the entity, written as a jq expression.
- `properties` (Map of String) Properties of the entity: a map of property identifier to a jq expression. A value that is not text, such as a JSON object, is shown as its canonical JSON.
- `relations` (Map of String) Relations of the entity: a map of relation identifier to a target. Each value is a jq expression, or a JSON document built with jsonencode() that has the keys `combinator` and `rules` and no others. Port evaluates every string inside the document as a jq expression, so write a literal in quotes: `combinator = "\"and\""`.
- `team` (String) Team of the entity. A value is a jq expression, or a JSON document built with jsonencode() that has the keys `combinator` and `rules` and no others. Port evaluates every string inside the document as a jq expression, so write a literal in quotes: `combinator = "\"and\""`.
- `title` (String) Title of the entity, written as a jq expression.


<a id="nestedatt--mappings--operation"></a>
### Nested Schema for `mappings.operation`

Required:

- `type` (String) Type of the operation. Allowed values are `create` and `delete`.

Optional:

- `delete_dependents` (Boolean) Whether to delete the entities that depend on the deleted entity. Valid only when `type` is `delete`.



<a id="nestedatt--security"></a>
### Nested Schema for `security`

Optional:

- `request_identifier_path` (String) Path of the request identifier in the payload of the event.
- `secret_wo` (String, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) Secret Port uses to verify the signature of the request. Write-only: Terraform never stores it in state. Increment secret_wo_version to send a new value. Requires `secret_wo_version`.
- `secret_wo_version` (Number) Counter that controls when `secret_wo` is sent to Port: the provider sends the secret only on create or when this value changes. Increment it to send a new secret. While a secret is configured, changing any other `security` setting requires a new `secret_wo_version` in the same change. Requires `secret_wo`.
- `signature_algorithm` (String) Algorithm of the signature. Allowed values are `sha1`, `sha256`, and `plain`.
- `signature_header_name` (String) Name of the HTTP header that carries the signature of the request.
- `signature_prefix` (String) Prefix of the signature in the header, for example `sha256=`.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_webhook.example
  identity = {
    identifier = "example-webhook"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the webhook.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_webhook` by its ID. For example:

```terraform
import {
  to = port_webhook.example
  id = "example-webhook"
}
```

Using `terraform import`, import `port_webhook` by its ID. For example:

```console
% terraform import port_webhook.example "example-webhook"
```
