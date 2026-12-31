---
page_title: "Port: port_action_permissions"
subcategory: "Self-Service"
description: |-
  Manages the execute and approve permissions of a Port action. Related: the port_action_permissions data source ../data-sources/action_permissions.
  -> Note: Port creates the permissions together with the action, so this resource adopts them: the first apply writes the configured keys and does not check for a conflict.
  ~> Note: Only the keys in the configuration are managed. A key that is not configured, or that is removed from the configuration, keeps its value in Port. Set a list to [] to clear it. Removing policy clears the policy.
  -> Note: A write to the execute or approve side first reads the permissions and then sends that whole side: the configured keys and the values Port holds for the keys that are not configured, so that the write clears none of them. A change that another writer makes to the same side between the read and the write can be lost.
  -> Note: On import, Terraform reads every key of the action. After the first apply this resource owns only the keys in the configuration; keys that are not configured drop out of state without a write to Port.
  ~> Note: Destroy removes the resource from state only and shows a warning: the Port API cannot delete or reset action permissions, so Port keeps the values as last applied.
  ~> Note: Changing action_identifier replaces the resource. The permissions of the old action are not written and stay as they are in Port.
  ~> Note: Use one resource per action. Two resources for the same action overwrite each other's keys, and Terraform cannot detect this across configurations.
  -> Note: Apply fails when the action does not exist or when Port rejects a value, for example a policy. Reading permissions needs the Port read:actions scope and writing them needs update:actions.
  -> Note: Teams are matched by team identifier, not by team name: a team named my-team can have the identifier my_team. Port may reject a team it cannot find (apply reports "Action or team not found" with Port's message) or normalize it (apply reports "Port stored different action permissions").
  -> Note: This resource manages legacy self-service actions. execute.owned_by_team is relevant only for DAY-2 and DELETE actions.
  -> Note: Import by resource identity needs Terraform 1.12 or later.
---

# Resource: port_action_permissions

Manages the execute and approve permissions of a Port action. Related: the [port_action_permissions data source](../data-sources/action_permissions).

-> **Note:** Port creates the permissions together with the action, so this resource adopts them: the first apply writes the configured keys and does not check for a conflict.

~> **Note:** Only the keys in the configuration are managed. A key that is not configured, or that is removed from the configuration, keeps its value in Port. Set a list to `[]` to clear it. Removing `policy` clears the policy.

-> **Note:** A write to the `execute` or `approve` side first reads the permissions and then sends that whole side: the configured keys and the values Port holds for the keys that are not configured, so that the write clears none of them. A change that another writer makes to the same side between the read and the write can be lost.

-> **Note:** On import, Terraform reads every key of the action. After the first apply this resource owns only the keys in the configuration; keys that are not configured drop out of state without a write to Port.

~> **Note:** Destroy removes the resource from state only and shows a warning: the Port API cannot delete or reset action permissions, so Port keeps the values as last applied.

~> **Note:** Changing `action_identifier` replaces the resource. The permissions of the old action are not written and stay as they are in Port.

~> **Note:** Use one resource per action. Two resources for the same action overwrite each other's keys, and Terraform cannot detect this across configurations.

-> **Note:** Apply fails when the action does not exist or when Port rejects a value, for example a policy. Reading permissions needs the Port `read:actions` scope and writing them needs `update:actions`.

-> **Note:** Teams are matched by team identifier, not by team name: a team named `my-team` can have the identifier `my_team`. Port may reject a team it cannot find (apply reports "Action or team not found" with Port's message) or normalize it (apply reports "Port stored different action permissions").

-> **Note:** This resource manages legacy self-service actions. `execute.owned_by_team` is relevant only for DAY-2 and DELETE actions.

-> **Note:** Import by resource identity needs Terraform 1.12 or later.

## Example Usage

### Basic Usage

```terraform
resource "port_action_permissions" "example" {
  action_identifier = "example-action"

  execute = {
    roles = ["Admin", "Member"]
  }

  approve = {
    roles = ["Admin"]
  }
}
```

### Policy

```terraform
resource "port_action_permissions" "with_policy" {
  action_identifier = "example-policy-action"

  execute = {
    policy = jsonencode({
      queries = {
        owners = {
          combinator = "and"
          rules = [
            {
              property = "$team"
              operator = "containsAny"
              value    = ["example_team"]
            }
          ]
        }
      }
      conditions = [
        ".results.owners.entities | length > 0"
      ]
    })
  }
}
```

### Users-And-Teams

```terraform
resource "port_action_permissions" "users_and_teams" {
  action_identifier = "example-day-2-action"

  execute = {
    users         = ["user@example.com"]
    roles         = ["Admin"]
    teams         = ["example_team"]
    owned_by_team = true
  }

  approve = {
    users = ["user@example.com"]
    teams = ["example_team"]
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `action_identifier` (String) Identifier of the action whose permissions this resource manages. Allowed characters are letters, digits and `@_.+:=-`. The value must not be empty, `.` or `..`. Changing this replaces the resource and does not change the permissions of the old action.

### Optional

- `approve` (Attributes) Who can approve the action. Configure only the keys that this resource should own. When set, at least one attribute must be set. An empty object is rejected at plan. (see [below for nested schema](#nestedatt--approve))
- `execute` (Attributes) Who can execute the action. Configure only the keys that this resource should own. When set, at least one attribute must be set. An empty object is rejected at plan. (see [below for nested schema](#nestedatt--execute))

### Read-Only

- `id` (String) Import ID of the action permissions. The same as `action_identifier`.

<a id="nestedatt--approve"></a>
### Nested Schema for `approve`

Optional:

- `policy` (String) Dynamic permissions policy that decides who can approve the action, as a JSON string, for example from `jsonencode()`. The value must be a JSON object with exactly the keys `queries` and `conditions`. `queries` is an object of at least one Entities query, and each query is an object with `combinator` (`and` or `or`) and `rules` (an array). `conditions` is an array of at least one non-empty JQ expression that resolves to a boolean. Key order and whitespace do not matter. Removing the attribute from the configuration clears the policy in Port. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.
- `roles` (Set of String) Roles, such as `Admin` or `Member`, that can approve the action. Each entry must not be empty. When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.
- `teams` (Set of String) Teams whose members can approve the action, by team identifier (the identifier of the team's `_team` entity, which can differ from the team name). Each entry must not be empty. When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.
- `users` (Set of String) Users, as email addresses, that can approve the action. Each entry must not be empty. When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.


<a id="nestedatt--execute"></a>
### Nested Schema for `execute`

Optional:

- `owned_by_team` (Boolean) Whether to let any member of the team that the entity belongs to execute the action. Only relevant for DAY-2 and DELETE actions. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.
- `policy` (String) Dynamic permissions policy that decides who can execute the action, as a JSON string, for example from `jsonencode()`. The value must be a JSON object with exactly the keys `queries` and `conditions`. `queries` is an object of at least one Entities query, and each query is an object with `combinator` (`and` or `or`) and `rules` (an array). `conditions` is an array of at least one non-empty JQ expression that resolves to a boolean. Key order and whitespace do not matter. Removing the attribute from the configuration clears the policy in Port. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.
- `roles` (Set of String) Roles, such as `Admin` or `Member`, that can execute the action. Each entry must not be empty. When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.
- `teams` (Set of String) Teams whose members can execute the action, by team identifier (the identifier of the team's `_team` entity, which can differ from the team name). Each entry must not be empty. When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.
- `users` (Set of String) Users, as email addresses, that can execute the action. Each entry must not be empty. When configured, the list is authoritative: any entry that is not in it loses access, and `[]` removes every entry. When not configured, the key is not managed: it is not stored in state and keeps its value in Port.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_action_permissions.example
  identity = {
    action_identifier = "example-action"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `action_identifier` (String) Identifier of the action whose permissions this resource manages.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_action_permissions` by its ID. For example:

```terraform
import {
  to = port_action_permissions.example
  id = "example-action"
}
```

Using `terraform import`, import `port_action_permissions` by its ID. For example:

```console
% terraform import port_action_permissions.example example-action
```
