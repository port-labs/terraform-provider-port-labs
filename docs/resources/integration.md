---
page_title: "Port: port_integration"
subcategory: "Integrations"
description: |-
  Manages a Port integration. Related: the port_integration data source ../data-sources/integration.
  ~> Note: Changing installation_id, installation_app_type, installation_type or create_port_resources_origin replaces the integration. Changing title, version, pinned_version, spec, config or changelog_destination updates it in place.
  -> Note: Creating, updating and deleting a Port-hosted integration is asynchronous. Terraform waits up to 10 minutes for each and reports an error when Port does not finish in time or reports an error status. A self-hosted integration is only registered in Port: deploy it separately for it to ingest data.
  !> Note: Destroy deletes the integration in Port, including its mapping and the data it ingested. Use terraform state rm to stop managing an integration without deleting it.
  ~> Note: When spec or config is configured, Terraform owns the whole document: every apply that changes it sends the complete configured document, and keys that Port or another writer added, such as a mapping edited in the Port UI or the default mapping Port provisions, show as a difference and are removed by the next apply. Leave spec or config unconfigured to let Port and the Port UI own it: Terraform then never sends it and never shows a difference for it.
  ~> Note: Removing spec, config or changelog_destination from the configuration is refused at plan, because Port documents no way to clear them. Removing a key inside spec or config is applied: Terraform sends the document without the key. To stop managing spec or config without changing it in Port, remove the resource from state with terraform state rm and import it without the attribute.
  -> Note: On import, spec and config hold Port's whole documents. The first apply sends a configured document that differs from Port's; an unconfigured document is never sent.
  -> Note: Configure config on create only together with create_port_resources_origin = "Empty": Port provisions default resources for the other origins and overwrites a config sent on create. Configuring config later on an integration that Port provisioned replaces the provisioned mapping with the configured one.
  -> Note: create_port_resources_origin can only be set when the integration is created and Port never returns it. Import does not set it: Terraform plans an in-place change that stores the configured value.
  -> Note: Credential fields in spec.integrationSpec are the names of Port organization secrets, never the values. Create the secrets first.
  -> Note: For Saas and SaasOAuth2 integrations Terraform asks Port to validate the spec at plan time when the integration is created, and warns when Port cannot be asked.
  -> Note: Creating an integration needs the create:integrations scope, updating it the Port admin role, and reading it the moderator or admin role. See Port native integrations https://docs.port.io/context-lake/ingestion/ingest-data-into-port/native-integrations/overview.
  -> Note: Notification opt-ins of an integration are not managed by this resource: manage them in the Port UI. The 2.x notification_channels attribute no longer exists.
  -> Note: Port reports the apply-time failures it alone knows on the attribute: an installation_id that exists, an unknown installation_app_type, an installation type that cannot be created through the API, and values Port stores differently from the configuration.
  -> Note: Import by resource identity needs Terraform 1.12 or later.
---

# Resource: port_integration

Manages a Port integration. Related: the [port_integration data source](../data-sources/integration).

~> **Note:** Changing `installation_id`, `installation_app_type`, `installation_type` or `create_port_resources_origin` replaces the integration. Changing `title`, `version`, `pinned_version`, `spec`, `config` or `changelog_destination` updates it in place.

-> **Note:** Creating, updating and deleting a Port-hosted integration is asynchronous. Terraform waits up to 10 minutes for each and reports an error when Port does not finish in time or reports an error status. A self-hosted integration is only registered in Port: deploy it separately for it to ingest data.

!> **Note:** Destroy deletes the integration in Port, including its mapping and the data it ingested. Use `terraform state rm` to stop managing an integration without deleting it.

~> **Note:** When `spec` or `config` is configured, Terraform owns the whole document: every apply that changes it sends the complete configured document, and keys that Port or another writer added, such as a mapping edited in the Port UI or the default mapping Port provisions, show as a difference and are removed by the next apply. Leave `spec` or `config` unconfigured to let Port and the Port UI own it: Terraform then never sends it and never shows a difference for it.

~> **Note:** Removing `spec`, `config` or `changelog_destination` from the configuration is refused at plan, because Port documents no way to clear them. Removing a key inside `spec` or `config` is applied: Terraform sends the document without the key. To stop managing `spec` or `config` without changing it in Port, remove the resource from state with `terraform state rm` and import it without the attribute.

-> **Note:** On import, `spec` and `config` hold Port's whole documents. The first apply sends a configured document that differs from Port's; an unconfigured document is never sent.

-> **Note:** Configure `config` on create only together with `create_port_resources_origin = "Empty"`: Port provisions default resources for the other origins and overwrites a `config` sent on create. Configuring `config` later on an integration that Port provisioned replaces the provisioned mapping with the configured one.

-> **Note:** `create_port_resources_origin` can only be set when the integration is created and Port never returns it. Import does not set it: Terraform plans an in-place change that stores the configured value.

-> **Note:** Credential fields in `spec.integrationSpec` are the names of Port organization secrets, never the values. Create the secrets first.

-> **Note:** For `Saas` and `SaasOAuth2` integrations Terraform asks Port to validate the spec at plan time when the integration is created, and warns when Port cannot be asked.

-> **Note:** Creating an integration needs the `create:integrations` scope, updating it the Port `admin` role, and reading it the `moderator` or `admin` role. See [Port native integrations](https://docs.port.io/context-lake/ingestion/ingest-data-into-port/native-integrations/overview).

-> **Note:** Notification opt-ins of an integration are not managed by this resource: manage them in the Port UI. The 2.x `notification_channels` attribute no longer exists.

-> **Note:** Port reports the apply-time failures it alone knows on the attribute: an `installation_id` that exists, an unknown `installation_app_type`, an installation type that cannot be created through the API, and values Port stores differently from the configuration.

-> **Note:** Import by resource identity needs Terraform 1.12 or later.

## Example Usage

### Basic Usage

```terraform
resource "port_integration" "example" {
  installation_id       = "example-integration"
  installation_app_type = "kafka"
}
```

### Config

```terraform
# Manage the mapping of a self-hosted integration. Port provisions default resources for every
# create_port_resources_origin except "Empty", so a config on create needs "Empty".
resource "port_integration" "example" {
  installation_id              = "example-integration"
  installation_app_type        = "kafka"
  installation_type            = "OnPrem"
  create_port_resources_origin = "Empty"
  title                        = "Example integration"

  config = jsonencode({
    resources = [
      {
        kind     = "topic"
        selector = { query = "true" }
        port = {
          entity = {
            mappings = {
              identifier = ".name"
              title      = ".name"
              blueprint  = "\"service\""
            }
          }
        }
      }
    ]
  })

  changelog_destination = {
    type  = "WEBHOOK"
    url   = "https://example.com/changelog"
    agent = true
  }
}
```

### Hosted

```terraform
# A Port-hosted integration: installation_id has at most 20 characters, and the credential fields of
# integrationSpec are the names of Port organization secrets, never the values.
resource "port_integration" "example" {
  installation_id       = "example"
  installation_app_type = "linear"
  installation_type     = "Saas"

  spec = jsonencode({
    appSpec = {
      scheduledResyncInterval = "1h"
    }
    integrationSpec = {
      apiKey = "example-linear-api-key"
    }
  })
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `installation_app_type` (String) Application type of the integration, such as `kafka`. Must be non-empty. Changing this replaces the integration.
- `installation_id` (String) Identifier of the integration. Must be 1 to 53 characters from lowercase letters, digits, hyphens and underscores (`^[a-z0-9-_]+$`). When `installation_type` is `Saas` or `SaasOAuth2`, it must be 1 to 20 characters matching `^[a-z][a-z0-9-]*[a-z0-9]$`. Changing this replaces the integration.

### Optional

- `changelog_destination` (Attributes) Destination of the integration's changelog, exactly one of three variants: `{}` for none, `type = "KAFKA"` without `url` and `agent`, or `type = "WEBHOOK"` with `url` and optionally `agent`. Removing it from the configuration is refused at plan, because Port documents no way to clear it. (see [below for nested schema](#nestedatt--changelog_destination))
- `config` (String) JSON document of the integration configuration, including the mapping. Use jsonencode() to build it. Must be a JSON object. Where present, `deleteDependentEntities` and `createMissingRelatedEntities` must be booleans and `resources` an array of objects, each with `kind`, `selector` (an object) and `port.entity.mappings`. When configured, Terraform owns the whole document: it sends the complete configured document, and keys that Port or another writer adds show as a difference and are removed by the next apply. When not configured, Terraform never sends it and does not track it. Removing it from the configuration is refused at plan. Configuring it on create needs `create_port_resources_origin = "Empty"`.
- `create_port_resources_origin` (String) Origin of the resources Port creates together with the integration. Allowed values are `Empty`, `Port`, `Ocean`, and `Default`. Port accepts it only when the integration is created and never returns it, so Terraform keeps the configured value in state. Changing this replaces the integration.
- `installation_type` (String) Installation type of the integration. Allowed values are `OnPrem`, `Saas`, `SaasOAuth2`, `CustomGithubApp`, and `EnterpriseGithubApp`. When not configured, Port uses `OnPrem`. Changing this replaces the integration.
- `pinned_version` (String) Version the integration is pinned to. Must be non-empty. Removing it from the configuration removes the pin in Port.
- `spec` (String) JSON document of the integration spec. Use jsonencode() to build it. Must be a JSON object whose only top-level keys are `appSpec` and `integrationSpec`, each a JSON object. When configured, Terraform owns the whole document: it sends the complete configured document, and keys that Port or another writer adds show as a difference and are removed by the next apply. When not configured, Terraform never sends it and does not track it. Removing it from the configuration is refused at plan. Credential fields in `integrationSpec` hold the names of Port organization secrets, never secret values.
- `title` (String) Title of the integration. Must be non-empty. Removing it from the configuration clears the title in Port.
- `version` (String) Version of the integration. Must be non-empty. Port can change the version of an integration, so the value in state follows Port. Removing it from the configuration stops Terraform from managing it and keeps the version Port has.

### Read-Only

- `status` (String) Provisioning status of the integration, such as `Running`. Port refreshes it on every read.

<a id="nestedatt--changelog_destination"></a>
### Nested Schema for `changelog_destination`

Optional:

- `agent` (Boolean) Whether to use Port's execution agent to send the changelog. Only allowed when `type` is `WEBHOOK`.
- `type` (String) Type of the changelog destination. Allowed values are `KAFKA` and `WEBHOOK`.
- `url` (String) URL of the webhook. Must be an absolute `http` or `https` URI. Required when `type` is `WEBHOOK` and not allowed when `type` is `KAFKA`.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_integration.example
  identity = {
    installation_id = "example-integration"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `installation_id` (String) Identifier of the integration.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_integration` by its ID. For example:

```terraform
import {
  to = port_integration.example
  id = "example-integration"
}
```

Using `terraform import`, import `port_integration` by its ID. For example:

```console
% terraform import port_integration.example example-integration
```
