---
page_title: "Port: port_service_account"
subcategory: "Organization"
description: |-
  Manages a Port service account, a non-human user that integrations and automation use to call Port's API. To read an existing service account, see the port_service_account data source https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/service_account. Learn more about service accounts in the Port documentation https://docs.port.io/platform-administration/users-and-teams/manage-users-teams/#service-accounts.
  -> Note: A service account is a user entity of Port's built-in _user blueprint with port_type Service Account, created through the entities API. Use this resource, not port_entity, to manage it.
  ~> Note: Port returns the client ID and the client secret once, when it creates the service account. Terraform keeps the client ID in client_id, which is not a secret, and is null after an import or when Port returned no credentials. Terraform never stores the client secret in the state or the plan, never shows it and never logs it.
  -> Note: With credentials_secret_name set, the provider writes the client ID and the client secret at creation to two organization secrets, <name>_client_id and <name>_client_secret, checks that they obtain an access token, and then discards them. The apply fails before it creates anything if either secret already exists.
  ~> Note: Organization secret values are write-only: Port never returns them, so neither this provider nor any other Terraform resource or data source can read them back. Use them from Port, for example as {{ .secrets["<name>_client_secret"] }} in workflow nodes, automations and action payloads, in MCP connector settings and in Port-hosted integrations.
  ~> Note: Without credentials_secret_name, Terraform discards the client secret: the resource creates an account Terraform cannot authenticate as. To get credentials for it, create the service account outside Terraform (through Port's API or UI), keep the credentials Port returns, and import it, or generate new credentials for it outside Terraform.
  ~> Note: credentials_secret_name is used only at creation. Adding, changing or removing it replaces the service account, so the old account and its credentials stop working and new secrets are written. With create_before_destroy, use a new name.
  -> Note: If writing the secrets or the access token check fails after the service account was created, the provider deletes the secrets it wrote, disables and deletes the service account, and saves nothing. If that cleanup fails, the service account is saved as tainted and the error names what to remove.
  -> Note: Terraform does not read the secrets back, so a secret changed or deleted outside Terraform is not detected. Do not manage the same secret names with port_organization_secret.
  -> Note: The identifier must end with @serviceaccounts.getport.io and must be lower case.
  -> Note: title, port_role and moderated_blueprints that you remove from the configuration keep their last value in Port.
  -> Note: A Moderator must moderate at least one blueprint. Set moderated_blueprints, for example ["_scorecard"], which gives the service account the _scorecard-moderator role, together with port_role = "Moderator". Port refuses a Moderator without one, and the provider shows Port's error unchanged. Terraform does not check this at plan time. moderated_blueprints cannot be set to an empty list.
  -> Note: status is read-only. It is Active at creation, and Terraform does not re-activate a disabled service account.
  -> Note: Teams, relations and other properties that port_team, integrations, the Port UI or other tools set are never read or changed, including after an import.
  -> Note: Import accepts only service accounts, never other users. An imported service account has no credentials_secret_name, and destroying it never deletes a secret this resource did not write. The identity import form needs Terraform v1.12.0 or later.
  ~> Note: Changing identifier replaces the service account, and the credentials of the old account stop working.
  -> Note: The Port credential that Terraform uses needs permission to create and delete users, and, with credentials_secret_name, to read, create and delete organization secrets.
  !> Note: Destroying this resource first sets status to Disabled, then deletes the hand-off secrets it wrote, then deletes the service account for the whole organization. Port then revokes the account's credentials, so they can no longer be used to request a new access token. An access token issued before the destroy may stay valid until it expires. Do not manage the service account that the provider itself authenticates with. Learn more about organization secrets https://docs.port.io/platform-administration/secrets-management/port-secrets/.
---

# Resource: port_service_account

Manages a Port service account, a non-human user that integrations and automation use to call Port's API. To read an existing service account, see the [`port_service_account` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/service_account). Learn more about service accounts in the [Port documentation](https://docs.port.io/platform-administration/users-and-teams/manage-users-teams/#service-accounts).

-> **Note:** A service account is a user entity of Port's built-in `_user` blueprint with `port_type` `Service Account`, created through the entities API. Use this resource, not `port_entity`, to manage it.

~> **Note:** Port returns the client ID and the client secret once, when it creates the service account. Terraform keeps the client ID in `client_id`, which is not a secret, and is null after an import or when Port returned no credentials. Terraform never stores the client secret in the state or the plan, never shows it and never logs it.

-> **Note:** With `credentials_secret_name` set, the provider writes the client ID and the client secret at creation to two organization secrets, `<name>_client_id` and `<name>_client_secret`, checks that they obtain an access token, and then discards them. The apply fails before it creates anything if either secret already exists.

~> **Note:** Organization secret values are write-only: Port never returns them, so neither this provider nor any other Terraform resource or data source can read them back. Use them from Port, for example as `{{ .secrets["<name>_client_secret"] }}` in workflow nodes, automations and action payloads, in MCP connector settings and in Port-hosted integrations.

~> **Note:** Without `credentials_secret_name`, Terraform discards the client secret: the resource creates an account Terraform cannot authenticate as. To get credentials for it, create the service account outside Terraform (through Port's API or UI), keep the credentials Port returns, and import it, or generate new credentials for it outside Terraform.

~> **Note:** `credentials_secret_name` is used only at creation. Adding, changing or removing it replaces the service account, so the old account and its credentials stop working and new secrets are written. With `create_before_destroy`, use a new name.

-> **Note:** If writing the secrets or the access token check fails after the service account was created, the provider deletes the secrets it wrote, disables and deletes the service account, and saves nothing. If that cleanup fails, the service account is saved as tainted and the error names what to remove.

-> **Note:** Terraform does not read the secrets back, so a secret changed or deleted outside Terraform is not detected. Do not manage the same secret names with `port_organization_secret`.

-> **Note:** The identifier must end with `@serviceaccounts.getport.io` and must be lower case.

-> **Note:** `title`, `port_role` and `moderated_blueprints` that you remove from the configuration keep their last value in Port.

-> **Note:** A `Moderator` must moderate at least one blueprint. Set `moderated_blueprints`, for example `["_scorecard"]`, which gives the service account the `_scorecard-moderator` role, together with `port_role = "Moderator"`. Port refuses a Moderator without one, and the provider shows Port's error unchanged. Terraform does not check this at plan time. `moderated_blueprints` cannot be set to an empty list.

-> **Note:** `status` is read-only. It is `Active` at creation, and Terraform does not re-activate a disabled service account.

-> **Note:** Teams, relations and other properties that `port_team`, integrations, the Port UI or other tools set are never read or changed, including after an import.

-> **Note:** Import accepts only service accounts, never other users. An imported service account has no `credentials_secret_name`, and destroying it never deletes a secret this resource did not write. The identity import form needs Terraform v1.12.0 or later.

~> **Note:** Changing `identifier` replaces the service account, and the credentials of the old account stop working.

-> **Note:** The Port credential that Terraform uses needs permission to create and delete users, and, with `credentials_secret_name`, to read, create and delete organization secrets.

!> **Note:** Destroying this resource first sets `status` to `Disabled`, then deletes the hand-off secrets it wrote, then deletes the service account for the whole organization. Port then revokes the account's credentials, so they can no longer be used to request a new access token. An access token issued before the destroy may stay valid until it expires. Do not manage the service account that the provider itself authenticates with. Learn more about [organization secrets](https://docs.port.io/platform-administration/secrets-management/port-secrets/).

## Example Usage

### Basic Usage

```terraform
resource "port_service_account" "example" {
  identifier = "example-bot@serviceaccounts.getport.io"
  title      = "Example bot"
}
```

### Credentials-Handoff

```terraform
# The provider writes the client ID and the client secret to the organization secrets
# example_bot_client_id and example_bot_client_secret. Terraform cannot read them back:
# use them from Port, for example as {{ .secrets["example_bot_client_secret"] }} in a workflow.
resource "port_service_account" "example" {
  identifier              = "example-bot@serviceaccounts.getport.io"
  title                   = "Example bot"
  credentials_secret_name = "example_bot"
}
```

### Moderator

```terraform
resource "port_service_account" "example" {
  identifier = "example-bot@serviceaccounts.getport.io"
  title      = "Example bot"
  port_role  = "Moderator"

  # Port refuses a Moderator that moderates no blueprint. "_scorecard" gives the service account the
  # _scorecard-moderator role.
  moderated_blueprints = ["_scorecard"]
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `identifier` (String) Identifier of the service account, which is also its entity identifier in the `_user` blueprint. Must be 1 to 1000 characters long, use only letters, digits and the characters `@_.+:\/='-`, contain exactly one `@`, end with `@serviceaccounts.getport.io` and have no upper-case letter. The values `.` and `..` are not allowed. Changing this replaces the service account.

### Optional

- `credentials_secret_name` (String) Base name of the two organization secrets that receive the client ID and the client secret of the service account at creation: `<name>_client_id` and `<name>_client_secret`. Must be 1 to 86 characters long and use only letters, digits, `_` and `-`. This is a name, not a secret. The apply fails before it creates anything if either secret already exists. Adding, changing or removing it replaces the service account. Destroy deletes the two secrets that this resource wrote.
- `moderated_blueprints` (Set of String) Identifiers of the blueprints that the service account moderates, as a set. Required by Port when `port_role` is `Moderator`. Must contain at least one element, and no element may be empty. Terraform does not check that the blueprints exist. Port keeps the last value when you remove the attribute from the configuration.
- `port_role` (String) Role of the service account in Port. Must be one of `Admin`, `Admin Readonly`, `Moderator` or `Member`. Port uses `Member` when you omit it, and keeps the last value when you remove it from the configuration.
- `timeouts` (Attributes) (see [below for nested schema](#nestedatt--timeouts))
- `title` (String) Title of the service account in Port. Must be non-empty. Terraform sends no title when you omit it, so Port decides what to store, and it keeps the last value when you remove the title from the configuration.

### Read-Only

- `client_id` (String) Client ID of the service account. Port returns it once, in the response that creates the service account, so Terraform keeps it from creation. The client ID is not a secret. It is null after an import and when Port returned no credentials at creation. The client secret is never stored.
- `status` (String) Status of the service account in Port, for example `Active` or `Disabled`. It is `Active` at creation, and Terraform never changes it afterwards, except that destroy sets it to `Disabled` before it deletes the service account.

<a id="nestedatt--timeouts"></a>
### Nested Schema for `timeouts`

Optional:

- `create` (String) A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are "s" (seconds), "m" (minutes), "h" (hours).
- `delete` (String) A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are "s" (seconds), "m" (minutes), "h" (hours). Setting a timeout for a Delete operation is only applicable if changes are saved into state before the destroy operation occurs.
- `update` (String) A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are "s" (seconds), "m" (minutes), "h" (hours).

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_service_account.example
  identity = {
    identifier = "example-bot@serviceaccounts.getport.io"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the service account.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_service_account` by its ID. For example:

```terraform
import {
  to = port_service_account.example
  id = "example-bot@serviceaccounts.getport.io"
}
```

Using `terraform import`, import `port_service_account` by its ID. For example:

```console
% terraform import port_service_account.example example-bot@serviceaccounts.getport.io
```
