---
page_title: "Port: port_workflow"
subcategory: "Workflows"
description: |-
    Manages a Port workflow: its settings, its nodes and the connections between them. Terraform owns the whole workflow document.
---

# Resource: port_workflow

Manages a Port workflow: its settings, its nodes and the connections between them. Terraform owns the whole workflow document.

~> **Note:** Changing `identifier` replaces the workflow. Every other attribute updates in place. Every update is a `PUT` that creates a workflow version, and the provider skips the `PUT` when nothing you configured changed.

~> **Note:** Terraform owns the whole workflow: its nodes, connections and node fields. Anything you edit in the Port UI is overwritten on the next apply, and node fields this provider does not model (such as `testOutputs`) are removed.

~> **Note:** A workflow needs at least one trigger node: a node with an `event_trigger`, `schedule_trigger`, `self_serve_trigger` or `workflow_trigger` block. Port rejects a workflow without one (HTTP 422), so the provider refuses such a configuration at plan time.

~> **Note:** A workflow that contains a `CURSOR_AGENT`, `DECISION` or `RESOLVED_EVENT_TRIGGER` node cannot be read, imported or managed with this resource. Read, import and the data source fail with an error that names the node.

~> **Note:** Port makes some checks only when you apply: an unknown blueprint, agent or integration installation, and an `execute_workflow` cycle. They fail at apply, with an attribute error where Port names the node or connection.

~> **Note:** Webhook `headers` and `body`, notification `headers` and `body` and `integration_action.execution_properties` are stored in the Terraform state and in Port. Reference a secret with `{{ .secrets.<name> }}` instead of writing a credential in the configuration.

-> **Note:** Create fails when the workflow already exists. Import the existing workflow instead.

-> **Note:** In the state, nodes and connections keep the order of the configuration. Without a configuration (import, the data source, the list resource) nodes are ordered by `identifier` and connections by source, target and outlet. When your configuration lists them in another order, the first plan after an import shows them reordered; applying it sends no request and creates no workflow version. After an import, a setting equal to Port's default appears once as an update when you configure it.

-> **Note:** Import by identity requires Terraform 1.12 or later. The `port_workflow` list resource requires Terraform 1.14 or later.

## Example Usage

### Basic Usage

```terraform
resource "port_workflow" "example" {
  identifier  = "example-workflow"
  title       = "Example workflow"
  icon        = "Terraform"
  description = "Runs from a self-service form and publishes a Kafka message"

  node {
    identifier = "trigger"
    title      = "Start"

    self_serve_trigger {
      execute_action_button_text = "Run"
    }
  }

  node {
    identifier = "notify"
    title      = "Publish a message"

    kafka {
      payload = jsonencode({ message = "hello" })
    }
  }

  connections {
    source_identifier = "trigger"
    target_identifier = "notify"
  }
}
```

### Branching

```terraform
resource "port_workflow" "example_branching" {
  identifier = "example-branching-workflow"
  title      = "Example branching workflow"

  node {
    identifier = "trigger"

    event_trigger {
      type                 = "ENTITY_CREATED"
      blueprint_identifier = "example-service"
    }
  }

  node {
    identifier = "check"
    title      = "Is it critical?"

    condition {
      outlets {
        identifier = "critical"
        expression = ".outputs.trigger.entity.properties.tier == \"critical\""
      }
      outlets {
        identifier = "standard"
        expression = ".outputs.trigger.entity.properties.tier == \"standard\""
      }
    }
  }

  node {
    identifier = "page"
    title      = "Notify the on-call"

    kafka {
      payload = jsonencode({ severity = "high" })
    }
  }

  node {
    identifier = "log"
    title      = "Log the entity"

    kafka {
      payload = jsonencode({ severity = "low" })
    }
  }

  connections {
    source_identifier = "trigger"
    target_identifier = "check"
  }

  connections {
    source_identifier        = "check"
    source_outlet_identifier = "critical"
    target_identifier        = "page"
  }

  connections {
    source_identifier        = "check"
    source_outlet_identifier = "standard"
    target_identifier        = "log"
  }

  connections {
    source_identifier = "check"
    fallback          = true
    target_identifier = "log"
  }
}
```

### Approval

```terraform
resource "port_workflow" "example_approval" {
  identifier = "example-approval-workflow"
  title      = "Example approval workflow"

  node {
    identifier = "trigger"

    self_serve_trigger {
      execute_action_button_text = "Request"
    }
  }

  node {
    identifier = "approval"
    title      = "Approve the request"

    input {
      description = "Approve or reject the request"

      user_inputs {
        buttons = [
          { identifier = "approve", label = "Approve", variant = "PRIMARY" },
          { identifier = "reject", label = "Reject", variant = "DANGER" },
        ]
      }

      outlets {
        identifier        = "approve"
        num_of_responders = 1
      }

      outlets {
        identifier        = "reject"
        num_of_responders = 1
      }

      responders {
        roles = ["Admin"]
      }
    }
  }

  node {
    identifier = "approved"

    kafka {
      payload = jsonencode({ status = "approved" })
    }
  }

  node {
    identifier = "rejected"

    kafka {
      payload = jsonencode({ status = "rejected" })
    }
  }

  connections {
    source_identifier = "trigger"
    target_identifier = "approval"
  }

  connections {
    source_identifier        = "approval"
    source_outlet_identifier = "approve"
    target_identifier        = "approved"
  }

  connections {
    source_identifier        = "approval"
    source_outlet_identifier = "reject"
    target_identifier        = "rejected"
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `identifier` (String) Identifier of the workflow. Changing it replaces the workflow. Between 1 and 60 characters. Between 1 and 60 characters, letters, digits and `@`, `_`, `:`, `-` only (`^[\p{L}0-9@_:-]+$`).

### Optional

- `allow_anyone_to_view_runs` (Boolean) Whether to let any user view this workflow's runs. When omitted, Port applies its default (`true`).
- `category` (String) Free-form category used to group the workflow. At most 40 characters.
- `connections` (Block List) Directed connection between two nodes. (see [below for nested schema](#nestedblock--connections))
- `description` (String) Description of the workflow. At most 1100 characters.
- `icon` (String) Icon of the workflow.
- `node` (Block List) Node of the workflow graph. Exactly one node config block must be set. A workflow needs at least one trigger node: set one `event_trigger`, `schedule_trigger`, `self_serve_trigger` or `workflow_trigger` block on one node, because Port rejects a workflow without a trigger node. At most 100 items. Exactly one node type block must be set. (see [below for nested schema](#nestedblock--node))
- `title` (String) Title of the workflow. At most 100 characters.

### Read-Only

- `created_at` (String) When the current version of the workflow was created (Port stamps every version), as an RFC 3339 timestamp.
- `created_by` (String) User or machine that created the current version of the workflow.
- `updated_at` (String) When the workflow was last updated, as an RFC 3339 timestamp.
- `updated_by` (String) User or machine that last updated the workflow.
- `workflow_version_identifier` (String) Identifier of the current workflow version. Every update that changes the workflow creates a new version.

<a id="nestedblock--connections"></a>
### Nested Schema for `connections`

Required:

- `source_identifier` (String) Identifier of the source node.
- `target_identifier` (String) Identifier of the target node.

Optional:

- `description` (String) Description of the connection.
- `fallback` (Boolean) Whether to mark this connection as the fallback branch of a `condition` node, taken when no outlet matches. Cannot be combined with `source_outlet_identifier`. Only `true` is accepted: omit the attribute instead of setting it to `false`.
- `source_outlet_identifier` (String) Outlet of the source node this connection leaves from. Required for `condition` and `input` nodes, and not allowed for any other node type.


<a id="nestedblock--node"></a>
### Nested Schema for `node`

Required:

- `identifier` (String) Identifier of the node. Unique within the workflow. Between 1 and 60 characters. Between 1 and 60 characters, letters, digits and `@`, `_`, `:`, `-` only (`^[\p{L}0-9@_:-]+$`).

Optional:

- `ai` (Block, Optional) AI node that runs a prompt through Port AI. When this block is set, `user_prompt` must be set. (see [below for nested schema](#nestedblock--node--ai))
- `ai_agent` (Block, Optional) AI agent node that invokes a configured Port AI agent. When this block is set, `user_prompt`, `agent_identifier` must be set. (see [below for nested schema](#nestedblock--node--ai_agent))
- `condition` (Block, Optional) Condition node that branches the workflow based on JQ expressions. Connections leaving this node must set `source_outlet_identifier` or `fallback`. (see [below for nested schema](#nestedblock--node--condition))
- `description` (String) Description of the node. At most 1100 characters.
- `event_trigger` (Block, Optional) Event trigger node that starts the workflow when an entity event occurs. When this block is set, `type`, `blueprint_identifier` must be set. (see [below for nested schema](#nestedblock--node--event_trigger))
- `execute_workflow` (Block, Optional) Execute workflow node that starts a run of another workflow through one of its `workflow_trigger` nodes. A workflow cannot execute itself, directly or through other workflows: Port fails such a run when it starts. When this block is set, `workflow_identifier`, `trigger_identifier` must be set. `on_failure` can only be set when `wait` is not `false`. (see [below for nested schema](#nestedblock--node--execute_workflow))
- `icon` (String) Icon of the node.
- `input` (Block, Optional) Input node that pauses the workflow and waits for a human response. Connections leaving this node must set `source_outlet_identifier`. At most one notification can have the `slack` target. (see [below for nested schema](#nestedblock--node--input))
- `integration_action` (Block, Optional) Integration action node that invokes an installed integration. When this block is set, `integration_provider`, `integration_invocation_type`, `execution_properties` must be set. (see [below for nested schema](#nestedblock--node--integration_action))
- `kafka` (Block, Optional) Kafka node that publishes a message to the organization's Kafka topic. (see [below for nested schema](#nestedblock--node--kafka))
- `links` (List of String) Link templates (supporting `{{ .result.field }}` interpolation) evaluated when the node run completes. At most 3 items.
- `schedule_trigger` (Block, Optional) Schedule trigger node that starts the workflow on a cron schedule. When this block is set, `cron` must be set. (see [below for nested schema](#nestedblock--node--schedule_trigger))
- `self_serve_trigger` (Block, Optional) Self service trigger node that starts the workflow from a user submitted form. (see [below for nested schema](#nestedblock--node--self_serve_trigger))
- `summary` (Block, Optional) Summary node that writes Markdown to the workflow run page. When this block is set, `summary` must be set. (see [below for nested schema](#nestedblock--node--summary))
- `title` (String) Title of the node. At most 100 characters.
- `upsert_entity` (Block, Optional) Upsert entity node that creates or updates an entity in the catalog. When this block is set, `blueprint_identifier`, `mapping` must be set. (see [below for nested schema](#nestedblock--node--upsert_entity))
- `variables` (Map of String) Named expressions made available to the node at run time.
- `verbose` (Boolean) Whether to write extended per-node run logs in the workflow service.
- `webhook` (Block, Optional) Webhook node that sends an HTTP request. When this block is set, `url` must be set. (see [below for nested schema](#nestedblock--node--webhook))
- `workflow_trigger` (Block, Optional) Workflow trigger node that lets other workflows execute this workflow through an `execute_workflow` node. The input passed by the calling workflow is available as the output of this node. (see [below for nested schema](#nestedblock--node--workflow_trigger))

<a id="nestedblock--node--ai"></a>
### Nested Schema for `node.ai`

Optional:

- `mcp_servers` (Attributes List) MCP servers available to the AI node. At most 5 items. (see [below for nested schema](#nestedatt--node--ai--mcp_servers))
- `model` (String) AI model to use. Must be set together with `provider`.
- `output_schema` (String) JSON schema, encoded as a JSON string, the AI response is validated against. Must be a JSON encoded object whose `type` is `object`.
- `provider` (String) AI provider to use. Must be set together with `model`.
- `system_prompt` (String) Instructions describing the AI's role and operational rules.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default for this node type (`1440`, one day). Between 60 and 43200.
- `tools` (List of String) Regex patterns matched against the available tool names.
- `user_prompt` (String) Message or query processed by Port AI.

<a id="nestedatt--node--ai--mcp_servers"></a>
### Nested Schema for `node.ai.mcp_servers`

Required:

- `identifier` (String) Identifier of the MCP server.



<a id="nestedblock--node--ai_agent"></a>
### Nested Schema for `node.ai_agent`

Optional:

- `agent_identifier` (String) Identifier of the agent to invoke.
- `model` (String) AI model to use. Must be set together with `provider`.
- `output_schema` (String) JSON schema, encoded as a JSON string, the agent response is validated against. Must be a JSON encoded object whose `type` is `object`.
- `provider` (String) AI provider to use. Must be set together with `model`.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default for this node type (`1440`, one day). Between 60 and 43200.
- `user_prompt` (String) Message or query processed by the agent.


<a id="nestedblock--node--condition"></a>
### Nested Schema for `node.condition`

Optional:

- `outlets` (Block List) Branches of the condition, evaluated in order. (see [below for nested schema](#nestedblock--node--condition--outlets))
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default for this node type (`60`). Between 60 and 43200.

<a id="nestedblock--node--condition--outlets"></a>
### Nested Schema for `node.condition.outlets`

Required:

- `expression` (String) JQ expression that selects this outlet. Must not be empty.
- `identifier` (String) Identifier of the outlet, referenced by a connection's `source_outlet_identifier`. Between 1 and 60 characters. Between 1 and 60 characters, letters, digits and `@`, `_`, `:`, `-` only (`^[\p{L}0-9@_:-]+$`).

Optional:

- `status_label` (Block, Optional) Custom status label displayed on the node run. When this block is set, `text` must be set. (see [below for nested schema](#nestedblock--node--condition--outlets--status_label))
- `title` (String) Title of the outlet. At most 100 characters.
- `workflow_status_label` (Block, Optional) Custom status label displayed on the workflow run. When this block is set, `text` must be set. (see [below for nested schema](#nestedblock--node--condition--outlets--workflow_status_label))

<a id="nestedblock--node--condition--outlets--status_label"></a>
### Nested Schema for `node.condition.outlets.status_label`

Optional:

- `text` (String) Label text. Supports JQ expressions for dynamic content. Must not be empty.
- `variant` (String) Semantic variant controlling the label color/style. One of `success`, `alert`.


<a id="nestedblock--node--condition--outlets--workflow_status_label"></a>
### Nested Schema for `node.condition.outlets.workflow_status_label`

Optional:

- `text` (String) Label text. Supports JQ expressions for dynamic content. Must not be empty.
- `variant` (String) Semantic variant controlling the label color/style. One of `success`, `alert`.




<a id="nestedblock--node--event_trigger"></a>
### Nested Schema for `node.event_trigger`

Optional:

- `blueprint_identifier` (String) Blueprint identifier the event relates to. Must not be empty.
- `condition` (Block, Optional) JQ condition gating whether the event starts the workflow. When this block is set, `expressions` must be set. (see [below for nested schema](#nestedblock--node--event_trigger--condition))
- `property_identifier` (String) Property identifier the timer event relates to. Required for the `TIMER_EXPIRED` event type.
- `published` (Boolean) Whether to publish the trigger.
- `type` (String) Event type that triggers the workflow. One of `ENTITY_CREATED`, `ENTITY_UPDATED`, `ENTITY_DELETED`, `TIMER_EXPIRED`, `ANY_ENTITY_CHANGE`.

<a id="nestedblock--node--event_trigger--condition"></a>
### Nested Schema for `node.event_trigger.condition`

Optional:

- `combinator` (String) How the expressions are combined. One of `and`, `or`.
- `expressions` (List of String) JQ expressions evaluated against the event.



<a id="nestedblock--node--execute_workflow"></a>
### Nested Schema for `node.execute_workflow`

Optional:

- `input` (String) Input passed to the executed workflow as a JSON encoded object, available as the output of its trigger node. String values support JQ templates. Defaults to `{}`. Must be a JSON encoded object.
- `on_failure` (String) Action to take if the executed workflow run fails. Can only be set when `wait` is `true`. When omitted, the run terminates. One of `continue`, `terminate`.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default of `1440` (1 day). Between 60 and 43200.
- `trigger_identifier` (String) Identifier of the `workflow_trigger` node in the executed workflow through which it is run.
- `wait` (Boolean) Whether to wait for the executed workflow run to conclude before continuing.
- `workflow_identifier` (String) Identifier of the workflow to execute.


<a id="nestedblock--node--input"></a>
### Nested Schema for `node.input`

Optional:

- `description` (String) Description shown on the response form.
- `notifications` (Block List) Notifications sent when the input node starts waiting. (see [below for nested schema](#nestedblock--node--input--notifications))
- `outlets` (Block List) Branches of the input node, each bound to a button. (see [below for nested schema](#nestedblock--node--input--outlets))
- `responders` (Block, Optional) Who is allowed to respond to this input node. (see [below for nested schema](#nestedblock--node--input--responders))
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default for this node type (`10080`, 7 days). Between 60 and 43200.
- `user_inputs` (Block, Optional) Form presented to the responders. `order_properties` and `validations` cannot be combined with `steps`. `required_jq_query` cannot be combined with `required` on an input. Input names are unique across all input types. (see [below for nested schema](#nestedblock--node--input--user_inputs))

<a id="nestedblock--node--input--notifications"></a>
### Nested Schema for `node.input.notifications`

Required:

- `target` (String) Notification target. A `slack` notification takes no other attributes: the Port Slack app sends a direct message to each of the node's responders. Slack delivery requires the Port Slack app to be installed in the organization, and responders who have not connected their Slack account are skipped. An input node can have at most one `slack` notification. One of `email`, `webhook`, `slack`.

Optional:

- `agent` (Boolean) Whether to route the webhook through the Port agent. Only valid when `target` is `webhook`.
- `body` (String) Webhook body as a JSON encoded string. Only valid when `target` is `webhook`. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials. Must be a JSON encoded object.
- `fields` (Block List) Fields rendered in the email notification. Only valid when `target` is `email`. (see [below for nested schema](#nestedblock--node--input--notifications--fields))
- `headers` (Map of String) Webhook headers. Only valid when `target` is `webhook`. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials.
- `method` (String) Webhook HTTP method. Only valid when `target` is `webhook`. One of `GET`, `POST`, `PUT`, `PATCH`, `DELETE`.
- `url` (String) Webhook URL. Required when `target` is `webhook`.

<a id="nestedblock--node--input--notifications--fields"></a>
### Nested Schema for `node.input.notifications.fields`

Required:

- `label` (String) Label of the field.
- `value` (String) Value of the field.



<a id="nestedblock--node--input--outlets"></a>
### Nested Schema for `node.input.outlets`

Required:

- `identifier` (String) Identifier of the outlet. Must match a button identifier. Between 1 and 60 characters. Between 1 and 60 characters, letters, digits and `@`, `_`, `:`, `-` only (`^[\p{L}0-9@_:-]+$`).
- `num_of_responders` (Number) How many responders must press the button before the workflow continues. At least 1.

Optional:

- `status_label` (Block, Optional) Custom status label displayed on the node run. When this block is set, `text` must be set. (see [below for nested schema](#nestedblock--node--input--outlets--status_label))
- `title` (String) Title of the outlet. At most 100 characters.
- `workflow_status_label` (Block, Optional) Custom status label displayed on the workflow run. When this block is set, `text` must be set. (see [below for nested schema](#nestedblock--node--input--outlets--workflow_status_label))

<a id="nestedblock--node--input--outlets--status_label"></a>
### Nested Schema for `node.input.outlets.status_label`

Optional:

- `text` (String) Label text. Supports JQ expressions for dynamic content. Must not be empty.
- `variant` (String) Semantic variant controlling the label color/style. One of `success`, `alert`.


<a id="nestedblock--node--input--outlets--workflow_status_label"></a>
### Nested Schema for `node.input.outlets.workflow_status_label`

Optional:

- `text` (String) Label text. Supports JQ expressions for dynamic content. Must not be empty.
- `variant` (String) Semantic variant controlling the label color/style. One of `success`, `alert`.



<a id="nestedblock--node--input--responders"></a>
### Nested Schema for `node.input.responders`

Optional:

- `roles` (List of String) Roles allowed to respond.
- `teams` (List of String) Identifiers of the teams allowed to respond. They must exist in the organization.
- `users` (List of String) Emails of the users allowed to respond. They must exist in the organization.
- `users_query` (String) JSON encoded entity search query, run against the `_user` blueprint, resolving additional responders. Must be a JSON encoded object.


<a id="nestedblock--node--input--user_inputs"></a>
### Nested Schema for `node.input.user_inputs`

Optional:

- `buttons` (Attributes List) Buttons rendered on the response form. Each outlet must reference one of these identifiers. (see [below for nested schema](#nestedatt--node--input--user_inputs--buttons))
- `order_properties` (List of String) Order the inputs are rendered in. Cannot be combined with `steps`.
- `required_jq_query` (String) Jq query resolving which inputs are required.
- `steps` (Attributes List) Splits the form into steps. Cannot be combined with `order_properties`. `visible` and `visible_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--steps))
- `titles` (Attributes Map) Static titles rendered between the inputs of the form. `visible` and `visible_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--titles))
- `user_properties` (Attributes) User inputs the form collects. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties))
- `validations` (Attributes List) Validation rules evaluated against the whole form when it is submitted. Cannot be combined with `steps`, add the rules to the individual steps instead. At most 10 items. (see [below for nested schema](#nestedatt--node--input--user_inputs--validations))

<a id="nestedatt--node--input--user_inputs--buttons"></a>
### Nested Schema for `node.input.user_inputs.buttons`

Required:

- `identifier` (String) Identifier of the button. Between 1 and 60 characters. Between 1 and 60 characters, letters, digits and `@`, `_`, `:`, `-` only (`^[\p{L}0-9@_:-]+$`).
- `label` (String) Label of the button.
- `variant` (String) Button variant. One of `PRIMARY`, `SECONDARY`, `DANGER`.

Optional:

- `icon` (String) Icon of the button.


<a id="nestedatt--node--input--user_inputs--steps"></a>
### Nested Schema for `node.input.user_inputs.steps`

Required:

- `order` (List of String) Order of the inputs in this step.
- `title` (String) Step's title. At most 25 characters.

Optional:

- `validations` (Attributes List) Validation rules evaluated when the step is submitted. At most 10 items. (see [below for nested schema](#nestedatt--node--input--user_inputs--steps--validations))
- `visible` (Boolean) Whether to show the step.
- `visible_jq_query` (String) Visibility condition jq query of the step.

<a id="nestedatt--node--input--user_inputs--steps--validations"></a>
### Nested Schema for `node.input.user_inputs.steps.validations`

Required:

- `constraint` (String) Jq expression that has to evaluate to `true` for the form to be valid.
- `message` (String) Error message shown when the constraint evaluates to `false`. At most 100 characters.



<a id="nestedatt--node--input--user_inputs--titles"></a>
### Nested Schema for `node.input.user_inputs.titles`

Required:

- `title` (String) Title text. Between 1 and 140 characters.

Optional:

- `description` (String) Title description. At most 1000 characters.
- `visible` (Boolean) Whether to show the title.
- `visible_jq_query` (String) Visibility condition jq query of the title.


<a id="nestedatt--node--input--user_inputs--user_properties"></a>
### Nested Schema for `node.input.user_inputs.user_properties`

Optional:

- `array_props` (Attributes Map) Array inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `max_items` and `max_items_jq_query` cannot both be set. `min_items` and `min_items_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--array_props))
- `boolean_props` (Attributes Map) Boolean inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--boolean_props))
- `number_props` (Attributes Map) Number inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. `enum` and `enum_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--number_props))
- `object_props` (Attributes Map) Object inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--object_props))
- `string_props` (Attributes Map) String inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. `enum` and `enum_jq_query` cannot both be set. `pattern` and `pattern_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props))

<a id="nestedatt--node--input--user_inputs--user_properties--array_props"></a>
### Nested Schema for `node.input.user_inputs.user_properties.array_props`

Optional:

- `default_jq_query` (String) Default jq query of the array input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the array input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the array input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the array input.
- `icon` (String) Icon of the array input.
- `max_items` (Number) Max items of the array input. At least 0.
- `max_items_jq_query` (String) Max items jq query of the array input.
- `min_items` (Number) Min items of the array input. At least 0.
- `min_items_jq_query` (String) Min items jq query of the array input.
- `number_items` (Attributes) Number items of the array input. `enum` and `enum_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--array_props--number_items))
- `object_items` (Attributes) Object items of the array input. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--array_props--object_items))
- `read_only` (Boolean) Whether to show the value of the array input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the array input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `sort` (Attributes) How the entities are sorted in the form. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--array_props--sort))
- `string_items` (Attributes) String items of the array input. `enum` and `enum_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--array_props--string_items))
- `title` (String) Title of the array input. At most 140 characters.
- `unique_items` (Boolean) Whether to require the values of the array to be unique.
- `visible` (Boolean) Whether to show the array input.
- `visible_jq_query` (String) Visibility condition jq query of the array input.

<a id="nestedatt--node--input--user_inputs--user_properties--array_props--number_items"></a>
### Nested Schema for `node.input.user_inputs.user_properties.array_props.number_items`

Optional:

- `default` (List of Number) Default value of the items.
- `enum` (List of Number) Values the user can pick from.
- `enum_colors` (Map of String) Colors of the enum values.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.


<a id="nestedatt--node--input--user_inputs--user_properties--array_props--object_items"></a>
### Nested Schema for `node.input.user_inputs.user_properties.array_props.object_items`

Optional:

- `additional_properties` (String) JSON Schema `additionalProperties` for each object item, as a JSON encoded boolean or schema. `true` allows any extra keys, `false` rejects them, and an object is the schema those keys must match. Must be a JSON encoded boolean or object.
- `default` (List of Map of String) Default value of the items.
- `format` (String) Format of each item.


<a id="nestedatt--node--input--user_inputs--user_properties--array_props--sort"></a>
### Nested Schema for `node.input.user_inputs.user_properties.array_props.sort`

Required:

- `property` (String) Property to sort the entities by.

Optional:

- `order` (String) Order to sort the entities in. One of `ASC`, `DESC`.


<a id="nestedatt--node--input--user_inputs--user_properties--array_props--string_items"></a>
### Nested Schema for `node.input.user_inputs.user_properties.array_props.string_items`

Optional:

- `blueprint` (String) Blueprint the entities are taken from. Required when `format` is `entity`.
- `dataset` (String) Dataset filtering the entities of the items, as a JSON encoded string. Must be a JSON encoded object.
- `default` (List of String) Default value of the items.
- `enum` (List of String) Values the user can pick from.
- `enum_colors` (Map of String) Colors of the enum values.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.
- `format` (String) Format of each item.



<a id="nestedatt--node--input--user_inputs--user_properties--boolean_props"></a>
### Nested Schema for `node.input.user_inputs.user_properties.boolean_props`

Optional:

- `default` (Boolean) Whether to select the boolean input by default.
- `default_jq_query` (String) Default jq query of the boolean input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the boolean input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the boolean input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the boolean input.
- `icon` (String) Icon of the boolean input.
- `read_only` (Boolean) Whether to show the value of the boolean input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the boolean input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `title` (String) Title of the boolean input. At most 140 characters.
- `visible` (Boolean) Whether to show the boolean input.
- `visible_jq_query` (String) Visibility condition jq query of the boolean input.


<a id="nestedatt--node--input--user_inputs--user_properties--number_props"></a>
### Nested Schema for `node.input.user_inputs.user_properties.number_props`

Optional:

- `default` (Number) Default of the number input.
- `default_jq_query` (String) Default jq query of the number input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the number input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the number input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the number input.
- `enum` (List of Number) Values the user can pick from.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.
- `exclusive_maximum` (Number) Value the input has to be strictly smaller than.
- `exclusive_minimum` (Number) Value the input has to be strictly greater than.
- `icon` (String) Icon of the number input.
- `maximum` (Number) Largest value the input accepts.
- `minimum` (Number) Smallest value the input accepts.
- `read_only` (Boolean) Whether to show the value of the number input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the number input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `title` (String) Title of the number input. At most 140 characters.
- `visible` (Boolean) Whether to show the number input.
- `visible_jq_query` (String) Visibility condition jq query of the number input.


<a id="nestedatt--node--input--user_inputs--user_properties--object_props"></a>
### Nested Schema for `node.input.user_inputs.user_properties.object_props`

Optional:

- `additional_properties` (String) JSON Schema `additionalProperties` for the object input, as a JSON encoded boolean or schema. `true` allows any extra keys, `false` rejects them, and an object is the schema those keys must match. Must be a JSON encoded boolean or object.
- `default` (String) Default of the object input, as a JSON encoded string. Must be a JSON encoded object.
- `default_jq_query` (String) Default jq query of the object input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the object input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the object input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the object input.
- `format` (String) Format of the object input. `labeled-url` renders a url with a display text. Leave it out for a free form object.
- `icon` (String) Icon of the object input.
- `read_only` (Boolean) Whether to show the value of the object input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the object input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `title` (String) Title of the object input. At most 140 characters.
- `visible` (Boolean) Whether to show the object input.
- `visible_jq_query` (String) Visibility condition jq query of the object input.


<a id="nestedatt--node--input--user_inputs--user_properties--string_props"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props`

Optional:

- `blueprint` (String) Blueprint the entities are taken from. Required when `format` is `entity`.
- `dataset` (Attributes) Dataset filtering the entities the user can pick from. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset))
- `default` (String) Default of the string input.
- `default_jq_query` (String) Default jq query of the string input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the string input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the string input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the string input.
- `enum` (List of String) Values the user can pick from.
- `enum_colors` (Map of String) Colors of the enum values.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.
- `format` (String) Format of the string input.
- `icon` (String) Icon of the string input.
- `max_length` (Number) Max length of the string input. At least 1.
- `min_length` (Number) Min length of the string input. At least 1.
- `pattern` (String) Regex pattern the value has to match.
- `pattern_jq_query` (String) Jq query resolving the pattern of the string input, either a regex string or a list of allowed values.
- `read_only` (Boolean) Whether to show the value of the string input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the string input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `sort` (Attributes) How the entities are sorted in the form. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--sort))
- `title` (String) Title of the string input. At most 140 characters.
- `visible` (Boolean) Whether to show the string input.
- `visible_jq_query` (String) Visibility condition jq query of the string input.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset`

Required:

- `combinator` (String) How the rules are combined. One of `and`, `or`.
- `rules` (Attributes List) Rules of the dataset. A rule either filters on a property or groups nested rules under a combinator. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules))

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--input--user_inputs--user_properties--string_props--dataset--rules--value"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.dataset.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.




<a id="nestedatt--node--input--user_inputs--user_properties--string_props--sort"></a>
### Nested Schema for `node.input.user_inputs.user_properties.string_props.sort`

Required:

- `property` (String) Property to sort the entities by.

Optional:

- `order` (String) Order to sort the entities in. One of `ASC`, `DESC`.




<a id="nestedatt--node--input--user_inputs--validations"></a>
### Nested Schema for `node.input.user_inputs.validations`

Required:

- `constraint` (String) Jq expression that has to evaluate to `true` for the form to be valid.
- `message` (String) Error message shown when the constraint evaluates to `false`. At most 100 characters.




<a id="nestedblock--node--integration_action"></a>
### Nested Schema for `node.integration_action`

Optional:

- `defer_integration_installation` (Boolean) Whether to resolve the installation when the node runs instead of when the workflow is saved.
- `enable_identity_propagation` (Boolean) Whether to propagate the identity of the user who started the run to the integration.
- `execution_properties` (String) Integration action execution properties as a JSON encoded string. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials. Must be valid JSON.
- `installation_id` (String) Installation id of the integration. Cannot be set when `defer_integration_installation` is `true`.
- `integration_invocation_type` (String) Invocation type of the integration action.
- `integration_provider` (String) Provider of the integration action.
- `on_failure` (String) Action to take if the node fails. Defaults to `terminate`. One of `continue`, `terminate`.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default per run: `4320` for every `cursor-cloud-agents` action, `1440` otherwise. Between 60 and 43200.


<a id="nestedblock--node--kafka"></a>
### Nested Schema for `node.kafka`

Optional:

- `on_failure` (String) Action to take if the node fails. Defaults to `terminate`. One of `continue`, `terminate`.
- `payload` (String) Kafka message payload as a JSON encoded string. Must be a JSON encoded object or array.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default for this node type (`60`). Between 60 and 43200.


<a id="nestedblock--node--schedule_trigger"></a>
### Nested Schema for `node.schedule_trigger`

Optional:

- `cron` (String) Cron expression defining when the workflow triggers (e.g. `0 9 * * 1-5`), evaluated in UTC. Must not be empty.
- `published` (Boolean) Whether to publish the trigger.


<a id="nestedblock--node--self_serve_trigger"></a>
### Nested Schema for `node.self_serve_trigger`

Optional:

- `action_card_button_text` (String) Text of the button displayed on the self service card. Between 1 and 15 characters. Between 1 and 15 characters, without leading or trailing whitespace.
- `contexts` (Block List) Where the trigger is surfaced in the UI. (see [below for nested schema](#nestedblock--node--self_serve_trigger--contexts))
- `execute_action_button_text` (String) Text of the button that executes the workflow. Between 1 and 15 characters. Between 1 and 15 characters, without leading or trailing whitespace.
- `permissions` (Block, Optional) Who is allowed to execute this trigger. (see [below for nested schema](#nestedblock--node--self_serve_trigger--permissions))
- `published` (Boolean) Whether to publish the trigger.
- `user_inputs` (Block, Optional) Form presented to the user when triggering the workflow. `order_properties` and `validations` cannot be combined with `steps`. `required_jq_query` cannot be combined with `required` on an input. Input names are unique across all input types. (see [below for nested schema](#nestedblock--node--self_serve_trigger--user_inputs))
- `variant` (String) Trigger variant. One of `DEFAULT`, `ALERT`.

<a id="nestedblock--node--self_serve_trigger--contexts"></a>
### Nested Schema for `node.self_serve_trigger.contexts`

Required:

- `on` (String) Context type. One of `CREATE_ENTITY`, `ENTITY`, `SELF_SERVICE_HUB`.

Optional:

- `blueprint_identifier` (String) Blueprint the trigger creates an entity for. Required when `on` is `CREATE_ENTITY`. Must not be empty.
- `user_input` (String) User input the trigger is bound to. Required when `on` is `ENTITY`. Must not be empty.
- `visible` (Boolean) Whether to show the trigger in the Self-Service Hub. Required when `on` is `SELF_SERVICE_HUB`. A trigger without a `SELF_SERVICE_HUB` context is shown. A hidden trigger stays published and can still be run from entity pages, dashboards, links, the API and AI agents; this is not an access control.


<a id="nestedblock--node--self_serve_trigger--permissions"></a>
### Nested Schema for `node.self_serve_trigger.permissions`

Optional:

- `policy` (String) JSON encoded RBAC query that dynamically resolves who is permitted, of the form `{"combinator":"and","rules":[{"property":{"context":"user","property":"department"},"operator":"=","value":"engineering"}]}`. `context` is one of `user`, `userTeams`, `form`, `workflowRun`. Must be a JSON encoded object.
- `roles` (List of String) Roles the permission applies to.
- `teams` (List of String) Identifiers of the teams the permission applies to. They must exist in the organization.
- `users` (List of String) Emails of the users the permission applies to. They must exist in the organization.


<a id="nestedblock--node--self_serve_trigger--user_inputs"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs`

Optional:

- `order_properties` (List of String) Order the inputs are rendered in. Cannot be combined with `steps`.
- `required_jq_query` (String) Jq query resolving which inputs are required.
- `steps` (Attributes List) Splits the form into steps. Cannot be combined with `order_properties`. `visible` and `visible_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--steps))
- `titles` (Attributes Map) Static titles rendered between the inputs of the form. `visible` and `visible_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--titles))
- `user_properties` (Attributes) User inputs the form collects. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties))
- `validations` (Attributes List) Validation rules evaluated against the whole form when it is submitted. Cannot be combined with `steps`, add the rules to the individual steps instead. At most 10 items. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--validations))

<a id="nestedatt--node--self_serve_trigger--user_inputs--steps"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.steps`

Required:

- `order` (List of String) Order of the inputs in this step.
- `title` (String) Step's title. At most 25 characters.

Optional:

- `validations` (Attributes List) Validation rules evaluated when the step is submitted. At most 10 items. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--steps--validations))
- `visible` (Boolean) Whether to show the step.
- `visible_jq_query` (String) Visibility condition jq query of the step.

<a id="nestedatt--node--self_serve_trigger--user_inputs--steps--validations"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.steps.validations`

Required:

- `constraint` (String) Jq expression that has to evaluate to `true` for the form to be valid.
- `message` (String) Error message shown when the constraint evaluates to `false`. At most 100 characters.



<a id="nestedatt--node--self_serve_trigger--user_inputs--titles"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.titles`

Required:

- `title` (String) Title text. Between 1 and 140 characters.

Optional:

- `description` (String) Title description. At most 1000 characters.
- `visible` (Boolean) Whether to show the title.
- `visible_jq_query` (String) Visibility condition jq query of the title.


<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties`

Optional:

- `array_props` (Attributes Map) Array inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `max_items` and `max_items_jq_query` cannot both be set. `min_items` and `min_items_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props))
- `boolean_props` (Attributes Map) Boolean inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--boolean_props))
- `number_props` (Attributes Map) Number inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. `enum` and `enum_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--number_props))
- `object_props` (Attributes Map) Object inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--object_props))
- `string_props` (Attributes Map) String inputs of the form. `visible` and `visible_jq_query` cannot both be set. `disabled` and `disabled_jq_query` cannot both be set. `read_only` and `read_only_jq_query` cannot both be set. `default` and `default_jq_query` cannot both be set. `enum` and `enum_jq_query` cannot both be set. `pattern` and `pattern_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props))

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.array_props`

Optional:

- `default_jq_query` (String) Default jq query of the array input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the array input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the array input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the array input.
- `icon` (String) Icon of the array input.
- `max_items` (Number) Max items of the array input. At least 0.
- `max_items_jq_query` (String) Max items jq query of the array input.
- `min_items` (Number) Min items of the array input. At least 0.
- `min_items_jq_query` (String) Min items jq query of the array input.
- `number_items` (Attributes) Number items of the array input. `enum` and `enum_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--number_items))
- `object_items` (Attributes) Object items of the array input. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--object_items))
- `read_only` (Boolean) Whether to show the value of the array input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the array input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `sort` (Attributes) How the entities are sorted in the form. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--sort))
- `string_items` (Attributes) String items of the array input. `enum` and `enum_jq_query` cannot both be set. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--string_items))
- `title` (String) Title of the array input. At most 140 characters.
- `unique_items` (Boolean) Whether to require the values of the array to be unique.
- `visible` (Boolean) Whether to show the array input.
- `visible_jq_query` (String) Visibility condition jq query of the array input.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--number_items"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.array_props.number_items`

Optional:

- `default` (List of Number) Default value of the items.
- `enum` (List of Number) Values the user can pick from.
- `enum_colors` (Map of String) Colors of the enum values.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.


<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--object_items"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.array_props.object_items`

Optional:

- `additional_properties` (String) JSON Schema `additionalProperties` for each object item, as a JSON encoded boolean or schema. `true` allows any extra keys, `false` rejects them, and an object is the schema those keys must match. Must be a JSON encoded boolean or object.
- `default` (List of Map of String) Default value of the items.
- `format` (String) Format of each item.


<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--sort"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.array_props.sort`

Required:

- `property` (String) Property to sort the entities by.

Optional:

- `order` (String) Order to sort the entities in. One of `ASC`, `DESC`.


<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--array_props--string_items"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.array_props.string_items`

Optional:

- `blueprint` (String) Blueprint the entities are taken from. Required when `format` is `entity`.
- `dataset` (String) Dataset filtering the entities of the items, as a JSON encoded string. Must be a JSON encoded object.
- `default` (List of String) Default value of the items.
- `enum` (List of String) Values the user can pick from.
- `enum_colors` (Map of String) Colors of the enum values.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.
- `format` (String) Format of each item.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--boolean_props"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.boolean_props`

Optional:

- `default` (Boolean) Whether to select the boolean input by default.
- `default_jq_query` (String) Default jq query of the boolean input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the boolean input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the boolean input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the boolean input.
- `icon` (String) Icon of the boolean input.
- `read_only` (Boolean) Whether to show the value of the boolean input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the boolean input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `title` (String) Title of the boolean input. At most 140 characters.
- `visible` (Boolean) Whether to show the boolean input.
- `visible_jq_query` (String) Visibility condition jq query of the boolean input.


<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--number_props"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.number_props`

Optional:

- `default` (Number) Default of the number input.
- `default_jq_query` (String) Default jq query of the number input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the number input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the number input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the number input.
- `enum` (List of Number) Values the user can pick from.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.
- `exclusive_maximum` (Number) Value the input has to be strictly smaller than.
- `exclusive_minimum` (Number) Value the input has to be strictly greater than.
- `icon` (String) Icon of the number input.
- `maximum` (Number) Largest value the input accepts.
- `minimum` (Number) Smallest value the input accepts.
- `read_only` (Boolean) Whether to show the value of the number input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the number input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `title` (String) Title of the number input. At most 140 characters.
- `visible` (Boolean) Whether to show the number input.
- `visible_jq_query` (String) Visibility condition jq query of the number input.


<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--object_props"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.object_props`

Optional:

- `additional_properties` (String) JSON Schema `additionalProperties` for the object input, as a JSON encoded boolean or schema. `true` allows any extra keys, `false` rejects them, and an object is the schema those keys must match. Must be a JSON encoded boolean or object.
- `default` (String) Default of the object input, as a JSON encoded string. Must be a JSON encoded object.
- `default_jq_query` (String) Default jq query of the object input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the object input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the object input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the object input.
- `format` (String) Format of the object input. `labeled-url` renders a url with a display text. Leave it out for a free form object.
- `icon` (String) Icon of the object input.
- `read_only` (Boolean) Whether to show the value of the object input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the object input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `title` (String) Title of the object input. At most 140 characters.
- `visible` (Boolean) Whether to show the object input.
- `visible_jq_query` (String) Visibility condition jq query of the object input.


<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props`

Optional:

- `blueprint` (String) Blueprint the entities are taken from. Required when `format` is `entity`.
- `dataset` (Attributes) Dataset filtering the entities the user can pick from. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset))
- `default` (String) Default of the string input.
- `default_jq_query` (String) Default jq query of the string input.
- `depends_on` (List of String) Inputs this input depends on.
- `description` (String) Description of the string input. At most 1000 characters.
- `disabled` (Boolean) Whether to grey out the string input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission.
- `disabled_jq_query` (String) Disabled condition jq query of the string input.
- `enum` (List of String) Values the user can pick from.
- `enum_colors` (Map of String) Colors of the enum values.
- `enum_jq_query` (String) Jq query resolving the values the user can pick from.
- `format` (String) Format of the string input.
- `icon` (String) Icon of the string input.
- `max_length` (Number) Max length of the string input. At least 1.
- `min_length` (Number) Min length of the string input. At least 1.
- `pattern` (String) Regex pattern the value has to match.
- `pattern_jq_query` (String) Jq query resolving the pattern of the string input, either a regex string or a list of allowed values.
- `read_only` (Boolean) Whether to show the value of the string input without letting the user change it. The value is still submitted with the form, unlike `disabled`.
- `read_only_jq_query` (String) Read only condition jq query of the string input.
- `required` (Boolean) Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.
- `sort` (Attributes) How the entities are sorted in the form. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--sort))
- `title` (String) Title of the string input. At most 140 characters.
- `visible` (Boolean) Whether to show the string input.
- `visible_jq_query` (String) Visibility condition jq query of the string input.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset`

Required:

- `combinator` (String) How the rules are combined. One of `and`, `or`.
- `rules` (Attributes List) Rules of the dataset. A rule either filters on a property or groups nested rules under a combinator. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules))

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `rules` (Attributes List) Nested rules of a group rule. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules))
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules`

Optional:

- `blueprint` (String) Blueprint identifier of the rule.
- `combinator` (String) How the nested rules of a group rule are combined.
- `direction` (String) Direction of the relation the rule filters on. Set alongside `relation`.
- `operator` (String) Operator of the rule. Set on filtering rules and left out on group rules.
- `property` (String) Property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string.
- `property_json` (String) Property of the rule as a JSON encoded object, for contextual rules (`{"context": "user", "property": "port_role"}`) and path rules (`{"path": ["team_memberships", "team"], "fromBlueprint": "person"}`). Cannot be combined with `property`. Must be valid JSON.
- `relation` (String) Relation identifier of the rule. Use instead of `property` to filter on a relation.
- `value` (Attributes) Value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`. (see [below for nested schema](#nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value))
- `value_json` (String) Fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`. Must be valid JSON.

<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.



<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--dataset--rules--value"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.value`

Optional:

- `jq_query` (String) Jq query resolving the value.




<a id="nestedatt--node--self_serve_trigger--user_inputs--user_properties--string_props--sort"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.user_properties.string_props.sort`

Required:

- `property` (String) Property to sort the entities by.

Optional:

- `order` (String) Order to sort the entities in. One of `ASC`, `DESC`.




<a id="nestedatt--node--self_serve_trigger--user_inputs--validations"></a>
### Nested Schema for `node.self_serve_trigger.user_inputs.validations`

Required:

- `constraint` (String) Jq expression that has to evaluate to `true` for the form to be valid.
- `message` (String) Error message shown when the constraint evaluates to `false`. At most 100 characters.




<a id="nestedblock--node--summary"></a>
### Nested Schema for `node.summary`

Optional:

- `on_failure` (String) Action to take if the node fails. Defaults to `continue`. One of `continue`, `terminate`.
- `summary` (String) Markdown shown on the run page. Supports JQ templates in `{{ }}`, for example `{{ .outputs.deploy.status }}`. The rendered text is limited to 10,000 characters, and `.secrets` is not allowed in the template.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default for this node type (`60`). Between 60 and 43200.


<a id="nestedblock--node--upsert_entity"></a>
### Nested Schema for `node.upsert_entity`

Optional:

- `blueprint_identifier` (String) Identifier of the blueprint to upsert into.
- `mapping` (Block, Optional) Entity fields to upsert. (see [below for nested schema](#nestedblock--node--upsert_entity--mapping))
- `on_failure` (String) Action to take if the node fails. Defaults to `terminate`. One of `continue`, `terminate`.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default for this node type (`60`). Between 60 and 43200.

<a id="nestedblock--node--upsert_entity--mapping"></a>
### Nested Schema for `node.upsert_entity.mapping`

Optional:

- `icon` (String) Icon of the entity to upsert.
- `identifier` (String) Identifier of the entity to upsert.
- `properties` (String) Properties of the entity as a JSON encoded string. Must be a JSON encoded object.
- `relations` (String) Relations of the entity as a JSON encoded string. Must be a JSON encoded object.
- `teams` (List of String) Teams of the entity to upsert. Values may contain `{{ }}` template expressions that are resolved when the node runs.
- `title` (String) Title of the entity to upsert.



<a id="nestedblock--node--webhook"></a>
### Nested Schema for `node.webhook`

Optional:

- `agent` (Boolean) Whether to route the request through the Port agent.
- `body` (String) Request body as a JSON encoded string. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials. Must be a JSON encoded object or array.
- `headers` (Map of String) HTTP headers of the request. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials.
- `id_token_passthrough` (Boolean) Whether to pass the Port ID token of the user who started the run to the endpoint.
- `method` (String) HTTP method. One of `GET`, `POST`, `PUT`, `PATCH`, `DELETE`.
- `on_failure` (String) Action to take if the node fails. Defaults to `terminate`. One of `continue`, `terminate`.
- `on_timeout` (String) Action to take if the webhook times out. One of `fail`, `continue`.
- `synchronized` (Boolean) Whether to send the request synchronously.
- `timeout_minutes` (Number) Maximum time in minutes a run of this node may stay open before it times out. When omitted, Port applies its default per run: `1440` when `agent` is true or `synchronized` is false, `60` otherwise. Between 60 and 43200.
- `url` (String) URL of the webhook.


<a id="nestedblock--node--workflow_trigger"></a>
### Nested Schema for `node.workflow_trigger`

Optional:

- `input_schema` (String) JSON schema, encoded as a JSON string, that the `input` of an `execute_workflow` node calling this trigger is validated against before the run starts. It is compiled as a draft-07 JSON Schema on save. When the input does not match, the calling node fails and this workflow does not run. When omitted, the input is not validated. Must be a JSON encoded object whose `type` is `object`.
- `output` (Map of String) Map of output keys to JQ expressions evaluated against the run when it concludes successfully. The result is returned to the calling `execute_workflow` node only when it waits for completion (`wait = true`). The keys `workflowRunIdentifier`, `status`, `error` are reserved and rejected.
- `published` (Boolean) Whether to publish the trigger.

## Import

In Terraform v1.12.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `identity` attribute. For example:

```terraform
import {
  to = port_workflow.example
  identity = {
    identifier = "example-workflow"
  }
}
```

### Identity Schema

#### Required

- `identifier` (String) Identifier of the workflow.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_workflow` by its ID. The ID is the workflow identifier. For example:

```terraform
import {
  to = port_workflow.example
  id = "example-workflow"
}
```

Using `terraform import`, import `port_workflow` by its ID. For example:

```console
% terraform import port_workflow.example example-workflow
```
