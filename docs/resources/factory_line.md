---
page_title: "port_factory_line Resource - port"
subcategory: ""
description: |-
  Manages a Port software factory line via `v1/factory/lines`.
---

# port_factory_line (Resource)

Manages a Port software factory line, including stage definitions and executor settings. Configure optional line, work-item, and per-stage spend limits (`line_monthly_spend_limit_usd`, `work_item_spend_limit_usd`, `stage.spend_limit_usd`, `limit_mode`) to match factory-service (Port #25159). Stages can use the `factory_ai_managed_agent` executor to run Factory.ai Droids, `cursor_managed_agent` for Cursor Cloud Agents, `github_ci_managed_agent` for agents that run in GitHub Actions via github-ocean (Port #27014), `sandbox_agent` for Port E2B sandbox agents (scoped factory MCP per line and agent skills; Port #26590), or `custom_workflow` with `mode = "subworkflow"` so the system workflow runs the workflow and reads its `factory` trigger output (Port #24231).

## Example Usage

```terraform
resource "port_factory_line" "example" {
  identifier = "idea-to-production"
  title      = "Idea to production"

  stage {
    identifier   = "build"
    executor     = "factory_ai_managed_agent"
    instructions = "Implement the work item."
    timeout      = "2h"

    factory_ai_managed_agent {
      environment_id   = "my-environment"
      reasoning_effort = "medium"
    }
  }
}
```

## Schema

### Required

- `identifier` (String) Unique line identifier.
- `title` (String) Line title.

### Optional

- `description` (String) Line description.
- `team` (List of String) Team identifiers.
- `max_running` (Number) Maximum concurrent work items (1–1000).
- `line_monthly_spend_limit_usd` (Number) Maximum USD the line may spend per calendar month (UTC). Omit for no limit; set to `null` on update to remove.
- `work_item_spend_limit_usd` (Number) Maximum lifetime USD spend per work item on the line. Set to `null` on update to remove.
- `limit_mode` (String) Spend-limit behavior when a cap is reached. `hold_new` (default) finishes running paid tries and blocks new paid tries.
- `status` (String) `active` or `paused`. Defaults to `active`.
- `status_reason` (String) Status explanation.
- `stage` (Block List) Stage definitions (see below).

### Read-Only

- `id` (String) Line identifier.
- `stage_order` (List of String) Ordered stage identifiers from the API.
- `created_at` (String) Creation timestamp.
- `updated_at` (String) Last update timestamp.

### Nested Schema for `stage`

Required:

- `identifier` (String) Stage identifier.
- `executor` (String) One of `claude_managed_agent`, `devin_managed_agent`, `factory_ai_managed_agent`, `cursor_managed_agent`, `github_ci_managed_agent`, `sandbox_agent`, `custom_workflow`, `human`, `none`.

Optional:

- `title`, `description`, `instructions` (String)
- `team` (List of String)
- `max_tries` (Number, 1–10, default `3`)
- `allow_take_over` (Boolean, default `true`)
- `spend_limit_usd` (Number) Maximum USD one work item may spend in this stage across all tries. Set to `null` on update to remove.
- `timeout` (String) Duration such as `2h`, `30m`.
- `checkpoints` (String) JSON array string (use `jsonencode`).

Exactly one executor settings block must match `executor` (not required for `none`).

#### Nested Schema for `stage.custom_workflow`

- `workflow` (String) Workflow identifier to run.
- `mode` (String) `report` (default) or `subworkflow`. With `report`, the workflow uses a self-service trigger whose inputs include `work_item` and `stage_run`, and the run must complete by calling `POST /v1/factory/work-items/<work_item>/report`. With `subworkflow`, the system workflow runs the workflow with `wait: true` and reads the answer from a published `WORKFLOW_TRIGGER` node with identifier `factory` (inputs `work_item`, `stage_run`, `prompt`).

#### Nested Schema for `stage.cursor_managed_agent`

- `installation_id` (String) Cursor Cloud Agents integration installation ID.
- `repository` (String) GitHub repository URL (xor `pr_url`).
- `ref` (String) Git ref when using `repository`.
- `pr_url` (String) Pull request URL (xor `repository`).
- `model` (String) Model name or JSON object (`jsonencode` for an object).
- `auto_create_pr` (Boolean) Open a PR when the agent finishes.
- `session` (String) Extra Cursor `trigger_agent` config as JSON.
- `execution_identity` (String) Service account JSON so Port MCP is injected into the agent.

#### Nested Schema for `stage.github_ci_managed_agent`

- `installation_id` (String) GitHub Ocean installation ID. Omit when the org has exactly one installation.
- `agent_id` (String) `_agent` entity identifier for the GitHub CI agent.
- `repository` (String) GitHub repository URL the CI agent works in.
- `execution_identity` (String) Service account JSON; Port MCP is injected when the Ocean action supports it.

#### Nested Schema for `stage.factory_ai_managed_agent`

- `installation_id` (String) Factory.ai integration installation ID.
- `environment_id` (String) Factory environment for a new Droid session (xor `computer_id`).
- `computer_id` (String) Existing Factory computer for a new session (xor `environment_id`).
- `model` (String) Model for a new session.
- `reasoning_effort` (String) One of `none`, `dynamic`, `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`.

#### Nested Schema for `stage.sandbox_agent`

- `agent_id` (String) `_sandbox_agent` entity identifier to run (for example `port_sandbox_agent:reviewer`). Omit to use the org default sandbox agent.
- `repository` (String) Git repository URL cloned into the sandbox.
- `ref` (String) Git ref when `repository` is set.
- `git_access_token` (String) Organization secret name for GitHub access in the sandbox.

## Import

Import using the line identifier:

```shell
terraform import port_factory_line.example idea-to-production
```