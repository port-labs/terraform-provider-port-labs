---
page_title: "Port: port_action"
subcategory: "Self-Service"
description: |-
    Manages a Port action or automation: one definition with a trigger and an invocation method, identified by its action identifier.
---

# Resource: port_action

Manages a Port action or automation: one definition with a trigger and an invocation method, identified by its action identifier.

~> **Note:** Changing `identifier` replaces the action. All other arguments update in place.

~> **Note:** Terraform sends the complete definition on every update, so removing an optional argument clears it in Port. Changes made to the same action in the Port UI or API are overwritten at the next apply.

~> **Note:** Webhook `headers` and `body`, and every other value of the definition, are stored in plain text in the Terraform state. Do not put secrets in them.

-> **Note:** Create fails when an action with the identifier already exists. Import the existing action instead.

-> **Note:** The permissions of an action belong to the `port_action_permissions` resource. This resource does not manage them.

-> **Note:** JSON values (input definitions, conditions, payloads, and mappings) are checked at plan against the Port API schema. Checks that need Port, such as whether a referenced blueprint or integration installation exists, happen at apply and fail with the Port error.

-> **Note:** Managing actions requires the `create:actions`, `read:actions`, `update:actions`, and `delete:actions` scopes.

-> **Note:** Import by identity requires Terraform 1.12 or later.

## Example Usage

### Basic Usage

```terraform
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
}

resource "port_action" "example" {
  identifier = "example-create-service"
  title      = "Create service"

  trigger = {
    self_service = {
      operation            = "CREATE"
      blueprint_identifier = port_blueprint.example.identifier
      user_inputs = {
        properties = {
          name = jsonencode({
            type  = "string"
            title = "Name"
          })
        }
      }
    }
  }

  invocation_method = {
    kafka = {}
  }
}
```

### Webhook

```terraform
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
}

resource "port_action" "example" {
  identifier  = "example-restart-service"
  title       = "Restart service"
  icon        = "Cloud"
  description = "Restarts a service through a webhook."

  trigger = {
    self_service = {
      operation                  = "DAY-2"
      blueprint_identifier       = port_blueprint.example.identifier
      execute_action_button_text = "Restart"
      user_inputs = {
        properties = {
          environment = jsonencode({
            type = "string"
            enum = ["dev", "prod"]
          })
        }
        required = jsonencode(["environment"])
      }
    }
  }

  invocation_method = {
    webhook = {
      url    = "https://example.com/restart"
      method = "POST"
      body = jsonencode({
        service     = "{{ .entity.identifier }}"
        environment = "{{ .inputs.environment }}"
      })
    }
  }
}
```

### Approval

```terraform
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
}

resource "port_action" "example" {
  identifier = "example-delete-service"
  title      = "Delete service"

  trigger = {
    self_service = {
      operation            = "DELETE"
      blueprint_identifier = port_blueprint.example.identifier
      user_inputs = {
        properties = {}
      }
    }
  }

  invocation_method = {
    kafka = {}
  }

  required_approval = {
    user_s = {
      type = "ANY"
    }
  }

  approval_notification = {
    webhook = {
      url    = "https://example.com/approvals"
      format = "json"
    }
  }
}
```

### Automation

```terraform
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
}

resource "port_action" "example" {
  identifier = "example-on-service-created"
  title      = "On service created"

  trigger = {
    automation = {
      event = {
        type                 = "ENTITY_CREATED"
        blueprint_identifier = port_blueprint.example.identifier
      }
      condition = {
        expressions = [".diff.after.properties.name != null"]
        combinator  = "and"
      }
    }
  }

  invocation_method = {
    webhook = {
      url = "https://example.com/service-created"
      body = jsonencode({
        service = "{{ .event.diff.after.identifier }}"
      })
    }
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `identifier` (String) Identifier of the action. Must be a Port action identifier: letters, digits, and `@_.+:=-`, and not `.` or `..` alone. Changing this replaces the action.
- `invocation_method` (Attributes) How Port runs the action: set exactly one of `kafka`, `webhook`, `github`, `gitlab`, `azure_devops`, `upsert_entity`, and `integration_action`. (see [below for nested schema](#nestedatt--invocation_method))
- `trigger` (Attributes) Trigger of the action: a self-service trigger or an automation trigger. Set exactly one of `self_service` and `automation`. (see [below for nested schema](#nestedatt--trigger))

### Optional

- `allow_anyone_to_view_runs` (Boolean) Whether to let anyone in the organization view the runs of the action. Port sets a value when it is not configured. Removing it from the configuration sends no value, so Port chooses the value, and Terraform records what Port returns.
- `approval_notification` (Attributes) How approvers are notified: set exactly one of `webhook`, `email`, and `none`. Port sends email notifications when it is not set. Set `none = {}` to turn notifications off. (see [below for nested schema](#nestedatt--approval_notification))
- `description` (String) Description of the action. Must be non-empty. Removing it from configuration clears the description.
- `icon` (String) Icon of the action. Must be non-empty. Removing it from configuration clears the icon.
- `publish` (Boolean) Whether to publish the action or automation. Port sets a value when it is not configured. Removing it from the configuration sends no value, so Port chooses the value, and Terraform records what Port returns.
- `required_approval` (Attributes) Approval that a run needs before it starts: set `boolean` or `user_s`, not both. Leave it out when runs need no approval. (see [below for nested schema](#nestedatt--required_approval))
- `timeouts` (Attributes) Timeouts of the create, read, update, and delete operations. Each is a positive duration; the default is `5m` for each. (see [below for nested schema](#nestedatt--timeouts))
- `title` (String) Title of the action. Must be non-empty. Removing it from configuration clears the title.

### Read-Only

- `created_at` (String) Time the action was created, in RFC 3339 format.
- `created_by` (String) Identifier of the user or service account that created the action.
- `updated_at` (String) Time the action was last updated, in RFC 3339 format.
- `updated_by` (String) Identifier of the user or service account that last updated the action.

<a id="nestedatt--invocation_method"></a>
### Nested Schema for `invocation_method`

Optional:

- `azure_devops` (Attributes) Triggers an Azure DevOps pipeline through a webhook. (see [below for nested schema](#nestedatt--invocation_method--azure_devops))
- `github` (Attributes) Dispatches a GitHub workflow. (see [below for nested schema](#nestedatt--invocation_method--github))
- `gitlab` (Attributes) Triggers a GitLab pipeline. (see [below for nested schema](#nestedatt--invocation_method--gitlab))
- `integration_action` (Attributes) Runs an action of an Ocean integration installation. (see [below for nested schema](#nestedatt--invocation_method--integration_action))
- `kafka` (Attributes) Publishes the run to the Port Kafka topic of the organization. (see [below for nested schema](#nestedatt--invocation_method--kafka))
- `upsert_entity` (Attributes) Creates or updates an entity in the Port catalog. (see [below for nested schema](#nestedatt--invocation_method--upsert_entity))
- `webhook` (Attributes) Calls a webhook. (see [below for nested schema](#nestedatt--invocation_method--webhook))

<a id="nestedatt--invocation_method--azure_devops"></a>
### Nested Schema for `invocation_method.azure_devops`

Required:

- `org` (String) Azure DevOps organization. Must be non-empty.
- `webhook` (String) Name of the Azure DevOps webhook. Must be non-empty.

Optional:

- `payload` (String) JSON document sent as the payload: an object or a list. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).


<a id="nestedatt--invocation_method--github"></a>
### Nested Schema for `invocation_method.github`

Required:

- `org` (String) GitHub organization that owns the repository. Must be non-empty.
- `repo` (String) Repository that holds the workflow. Must be non-empty.
- `workflow` (String) Name of the workflow file to dispatch. Must be non-empty.

Optional:

- `report_workflow_status` (String) Whether Port reports the workflow status back to the run. Set it to `true` or `false`, or to a JQ template string. Must be non-empty.
- `workflow_inputs` (String) JSON object of the workflow inputs. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).


<a id="nestedatt--invocation_method--gitlab"></a>
### Nested Schema for `invocation_method.gitlab`

Required:

- `group_name` (String) Name of the GitLab group that owns the project. Must be non-empty.
- `project_name` (String) Name of the GitLab project. Must be non-empty.

Optional:

- `default_ref` (String) Branch or tag the pipeline runs on. Must be non-empty.
- `pipeline_variables` (String) JSON object of the pipeline variables. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).


<a id="nestedatt--invocation_method--integration_action"></a>
### Nested Schema for `invocation_method.integration_action`

Required:

- `installation_id` (String) Identifier of the integration installation. Must be non-empty.
- `integration_action_execution_properties` (String) JSON object of the properties the integration action runs with. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).
- `integration_action_type` (String) Type of the integration action. Allowed values are `dispatch_workflow`, `trigger_pipeline`, and `update_repo_external_custom_properties`.


<a id="nestedatt--invocation_method--kafka"></a>
### Nested Schema for `invocation_method.kafka`

Optional:

- `payload` (String) JSON document sent as the run payload: an object or a list. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).


<a id="nestedatt--invocation_method--upsert_entity"></a>
### Nested Schema for `invocation_method.upsert_entity`

Required:

- `blueprint_identifier` (String) Identifier of the blueprint of the entity. Must be non-empty.
- `mapping` (String) JSON object that maps the run to the entity, with the optional keys `identifier`, `title`, `icon`, `team`, `properties`, and `relations`. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).


<a id="nestedatt--invocation_method--webhook"></a>
### Nested Schema for `invocation_method.webhook`

Required:

- `url` (String) URL of the webhook. Must be non-empty.

Optional:

- `agent` (String) Whether the Port agent calls the webhook. Set it to `true` or `false`, or to a JQ template string. Must be non-empty.
- `body` (String) JSON document sent as the body of the call: an object or a list. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).
- `headers` (Map of String) HTTP headers of the call. Headers are stored in Terraform state and in Port in plain text: use Port secret templates for credentials.
- `method` (String) HTTP method of the call. Must be non-empty.
- `synchronized` (String) Whether Port waits for the webhook to finish the run. Set it to `true` or `false`, or to a JQ template string. Must be non-empty.



<a id="nestedatt--trigger"></a>
### Nested Schema for `trigger`

Optional:

- `automation` (Attributes) Automation trigger: Port runs the action when an event happens. Exactly one of `self_service` and `automation` must be set. (see [below for nested schema](#nestedatt--trigger--automation))
- `self_service` (Attributes) Self-service trigger: users run the action from the Port UI. Exactly one of `self_service` and `automation` must be set. (see [below for nested schema](#nestedatt--trigger--self_service))

<a id="nestedatt--trigger--automation"></a>
### Nested Schema for `trigger.automation`

Required:

- `event` (Attributes) Event that triggers the automation. (see [below for nested schema](#nestedatt--trigger--automation--event))

Optional:

- `condition` (Attributes) JQ condition that must hold for the automation to run. (see [below for nested schema](#nestedatt--trigger--automation--condition))

<a id="nestedatt--trigger--automation--event"></a>
### Nested Schema for `trigger.automation.event`

Required:

- `type` (String) Type of the event. Allowed values are `ENTITY_CREATED`, `ENTITY_UPDATED`, `ENTITY_DELETED`, `TIMER_PROPERTY_EXPIRED`, `ANY_ENTITY_CHANGE`, `RUN_CREATED`, `RUN_UPDATED`, and `ANY_RUN_CHANGE`.

Optional:

- `action_identifier` (String) Identifier of the action whose runs raise the event. Required, and allowed only, when `type` is `RUN_CREATED`, `RUN_UPDATED`, or `ANY_RUN_CHANGE`. Must be a Port action identifier: letters, digits, and `@_.+:=-`, and not `.` or `..` alone.
- `blueprint_identifier` (String) Identifier of the blueprint whose entities raise the event. Required, and allowed only, for the entity events and `TIMER_PROPERTY_EXPIRED`. Must be non-empty.
- `property_identifier` (String) Identifier of the timer property that expires. Required, and allowed only, when `type` is `TIMER_PROPERTY_EXPIRED`. Must be non-empty.


<a id="nestedatt--trigger--automation--condition"></a>
### Nested Schema for `trigger.automation.condition`

Required:

- `expressions` (List of String) JQ expressions to evaluate. They combine as set in `combinator`.

Optional:

- `combinator` (String) How the expressions combine. Allowed values are `and` and `or`. Port sets `and` when it is not configured, so the attribute is read back as `and`; removing it from the configuration resets it to `and`.



<a id="nestedatt--trigger--self_service"></a>
### Nested Schema for `trigger.self_service`

Required:

- `operation` (String) Operation the action performs. Allowed values are `CREATE`, `DAY-2`, and `DELETE`. `CREATE` actions create a new entity; `DAY-2` and `DELETE` actions run on an existing entity.
- `user_inputs` (Attributes) Inputs the user fills in when running the action. Set `properties`, and optionally `required`, `titles`, and either `order` or `steps`. (see [below for nested schema](#nestedatt--trigger--self_service--user_inputs))

Optional:

- `action_card_button_text` (String) Text of the button on the action card. Must be 1 to 15 characters, must not start or end with whitespace, and must match `^[^\s].*[^\s]$`.
- `blueprint_identifier` (String) Identifier of the blueprint the action belongs to. Must be non-empty. Actions do not have to belong to a blueprint. Port checks that the blueprint exists when the action is applied.
- `condition` (String) JSON document of the search query that decides which entities the action is available for: `type` set to `SEARCH`, `combinator` (`and` or `or`), and `rules`. Allowed only when `operation` is `DAY-2` or `DELETE`, and requires `blueprint_identifier`. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).
- `execute_action_button_text` (String) Text of the button that runs the action. Must be 1 to 15 characters, must not start or end with whitespace, and must match `^[^\s].*[^\s]$`.

<a id="nestedatt--trigger--self_service--user_inputs"></a>
### Nested Schema for `trigger.self_service.user_inputs`

Required:

- `properties` (Map of String) Map of input identifiers to the JSON document that defines each input. Use jsonencode() to build each value. Keys must match `^[A-Za-z0-9@_=\-]+$`. Each value is an object with a `type` of `string`, `number`, `boolean`, `object`, or `array`, and any other setting of the input Port accepts, such as `title`, `description`, `default`, `enum`, `format`, `blueprint`, `dependsOn`, `visible`, `dataset`, and `sort`. Each value is checked at plan against the Port API schema; its keys are the API's (camelCase).

Optional:

- `order` (List of String) Order the inputs appear in, as a list of input identifiers. Each item must be non-empty. Conflicts with `steps`.
- `required` (String) JSON document of the required inputs: a list of input identifiers, or an object with a `jqQuery` string that resolves to such a list. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).
- `steps` (Attributes List) Steps the inputs are split into. Conflicts with `order`. (see [below for nested schema](#nestedatt--trigger--self_service--user_inputs--steps))
- `titles` (Attributes Map) Map of input identifiers to the title settings of the input. Keys must match `^[A-Za-z0-9@_=\-]+$`. (see [below for nested schema](#nestedatt--trigger--self_service--user_inputs--titles))

<a id="nestedatt--trigger--self_service--user_inputs--steps"></a>
### Nested Schema for `trigger.self_service.user_inputs.steps`

Required:

- `title` (String) Title of the step. Must be non-empty.

Optional:

- `order` (List of String) Order of the inputs in the step, as a list of input identifiers. Each item must be non-empty.
- `visible` (String) JSON document that sets whether the step is visible: `true`, `false`, or an object with a `jqQuery` string. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).


<a id="nestedatt--trigger--self_service--user_inputs--titles"></a>
### Nested Schema for `trigger.self_service.user_inputs.titles`

Optional:

- `description` (String) Description shown for the input. Must be 1 to 1000 characters.
- `title` (String) Title shown for the input. Must be 1 to 140 characters.
- `visible` (String) JSON document that sets whether the input is visible: `true`, `false`, or an object with a `jqQuery` string. Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase).





<a id="nestedatt--approval_notification"></a>
### Nested Schema for `approval_notification`

Optional:

- `email` (Attributes) Notifies approvers by email. Set it to `{}`. (see [below for nested schema](#nestedatt--approval_notification--email))
- `none` (Attributes) Sends no notification. Set it to `{}`. (see [below for nested schema](#nestedatt--approval_notification--none))
- `webhook` (Attributes) Notifies approvers through a webhook. (see [below for nested schema](#nestedatt--approval_notification--webhook))

<a id="nestedatt--approval_notification--email"></a>
### Nested Schema for `approval_notification.email`


<a id="nestedatt--approval_notification--none"></a>
### Nested Schema for `approval_notification.none`


<a id="nestedatt--approval_notification--webhook"></a>
### Nested Schema for `approval_notification.webhook`

Required:

- `url` (String) URL of the webhook. Must be an absolute URI.

Optional:

- `format` (String) Format of the notification. Allowed values are `json` and `slack`.



<a id="nestedatt--required_approval"></a>
### Nested Schema for `required_approval`

Optional:

- `boolean` (Boolean) Whether to require approval for runs. Set it to `true` to require approval from any user, or to `false` to require none.
- `user_s` (Attributes) Requires approval from users. (see [below for nested schema](#nestedatt--required_approval--user_s))

<a id="nestedatt--required_approval--user_s"></a>
### Nested Schema for `required_approval.user_s`

Required:

- `type` (String) How many approvals a run needs. Allowed values are `ANY` (one approver is enough) and `ALL` (every approver must approve).



<a id="nestedatt--timeouts"></a>
### Nested Schema for `timeouts`

Optional:

- `create` (String) Time to wait for the create operation. Positive duration such as `30s` or `10m`. Default value: `5m`.
- `delete` (String) Time to wait for the delete operation. Positive duration such as `30s` or `10m`. Default value: `5m`.
- `read` (String) Time to wait for the read operation. Positive duration such as `30s` or `10m`. Default value: `5m`.
- `update` (String) Time to wait for the update operation. Positive duration such as `30s` or `10m`. Default value: `5m`.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_action.example
  identity = {
    identifier = "example-create-service"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the action.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_action` by its ID. The ID is the action identifier. For example:

```terraform
import {
  to = port_action.example
  id = "example-create-service"
}
```

Using `terraform import`, import `port_action` by its ID. For example:

```console
% terraform import port_action.example example-create-service
```
