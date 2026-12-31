---
page_title: "Port: port_ai_skill"
subcategory: "Integrations"
description: |-
  Manages an AI skill in Port, a reusable set of instructions and supporting files that Port AI, AI agents and coding agents load at runtime. To read an existing skill, see the port_ai_skill data source https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/ai_skill. Learn more about skills in the Port documentation https://docs.port.io/agent-management/skills/overview.
  -> Note: Creating, changing and deleting AI skills requires a Port credential with the Admin or _ai_skill-moderator role.
  -> Note: This resource manages one entity of the _ai_skill system blueprint and never the blueprint itself. Properties and relations that other tools add to the blueprint are left untouched.
  ~> Note: Changing identifier replaces the AI skill. Every other argument updates it in place.
  ~> Note: Optional arguments that are absent from the configuration are cleared in Port on the next apply, including after an import. Add every value you want to keep to the configuration, and read the plan after an import before you apply it.
  ~> Note: A skill that a Git integration syncs under the same identifier is overwritten by the next sync. Manage a skill either here or through the integration.
  -> Note: expose_through_port_ai and expose_through_port_mcp have defaults in Port. Removing them from the configuration keeps their last value instead of resetting it. Set them to true to reset them.
  ~> Note: The instructions, the files and the metadata are stored in the Terraform state in plain text. Do not put secrets in them.
  -> Note: _ai_skill is a Port system blueprint. Use this resource, not port_entity, to manage its entities; other system blueprints with a dedicated resource, such as port_team and port_scorecard, are managed by that resource. Import an existing skill by its identifier; the identity import form needs Terraform v1.12.0 or later.
  -> Note: AI skills are an Open Beta feature of Port, and breaking changes to their data model may occur.
  !> Note: Destroying this resource deletes the AI skill for the whole organization.
---

# Resource: port_ai_skill

Manages an AI skill in Port, a reusable set of instructions and supporting files that Port AI, AI agents and coding agents load at runtime. To read an existing skill, see the [`port_ai_skill` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/ai_skill). Learn more about skills in the [Port documentation](https://docs.port.io/agent-management/skills/overview).

-> **Note:** Creating, changing and deleting AI skills requires a Port credential with the Admin or `_ai_skill-moderator` role.

-> **Note:** This resource manages one entity of the `_ai_skill` system blueprint and never the blueprint itself. Properties and relations that other tools add to the blueprint are left untouched.

~> **Note:** Changing `identifier` replaces the AI skill. Every other argument updates it in place.

~> **Note:** Optional arguments that are absent from the configuration are cleared in Port on the next apply, including after an import. Add every value you want to keep to the configuration, and read the plan after an import before you apply it.

~> **Note:** A skill that a Git integration syncs under the same identifier is overwritten by the next sync. Manage a skill either here or through the integration.

-> **Note:** `expose_through_port_ai` and `expose_through_port_mcp` have defaults in Port. Removing them from the configuration keeps their last value instead of resetting it. Set them to `true` to reset them.

~> **Note:** The instructions, the files and the metadata are stored in the Terraform state in plain text. Do not put secrets in them.

-> **Note:** `_ai_skill` is a Port system blueprint. Use this resource, not `port_entity`, to manage its entities; other system blueprints with a dedicated resource, such as `port_team` and `port_scorecard`, are managed by that resource. Import an existing skill by its identifier; the identity import form needs Terraform v1.12.0 or later.

-> **Note:** AI skills are an Open Beta feature of Port, and breaking changes to their data model may occur.

!> **Note:** Destroying this resource deletes the AI skill for the whole organization.

## Example Usage

### Basic Usage

```terraform
resource "port_ai_skill" "example" {
  identifier  = "example-skill"
  name        = "example-skill"
  description = "Greets people in a friendly way. Use it when someone says hello."

  instructions = <<-EOT
    # Example skill

    Greet the person by name and ask how you can help.
  EOT
}
```

### With-Files

```terraform
resource "port_ai_skill" "example" {
  identifier    = "example-skill"
  name          = "example-skill"
  title         = "Example skill"
  description   = "Reviews pull requests against the team checklist. Use it before merging."
  license       = "Apache-2.0"
  compatibility = "Needs read access to the repository"
  allowed_tools = "Read Grep"
  teams         = ["example-team"]

  instructions = "Review the pull request and follow the checklist in references/CHECKLIST.md."

  # Read the content from disk with file("${path.module}/references/CHECKLIST.md") to keep it next to the configuration.
  files = [
    {
      path    = "references/CHECKLIST.md"
      content = "- Tests pass\n- Docs updated\n"
    },
  ]

  metadata = jsonencode({
    version = "1.0"
    author  = "platform"
  })

  expose_through_port_ai  = true
  expose_through_port_mcp = false
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `description` (String) Description of the AI skill, which tells agents when to use it. Must be 1 to 1024 characters long.
- `identifier` (String) Identifier of the AI skill, which is also its entity identifier in the `_ai_skill` blueprint. Must be 1 to 1000 characters long and use only letters, digits and the characters `@_.+:\/='-`. The values `.` and `..` are not allowed. Changing this replaces the AI skill.
- `name` (String) Name of the AI skill, which agents use to load it. Must be 1 to 64 characters long and match the pattern `^[a-z0-9]+(-[a-z0-9]+)*$`: lowercase letters and digits, separated by single hyphens. Port recommends using the same value as `identifier`.

### Optional

- `allowed_tools` (String) Tools the AI skill may use, as one space-delimited string. Must be non-empty.
- `compatibility` (String) Environment requirements of the AI skill, such as the products or tools it needs. Must be 1 to 500 characters long.
- `expose_through_port_ai` (Boolean) Whether to expose the AI skill to Port AI. Port stores `true` when you omit it, and keeps the last value when you remove it from the configuration.
- `expose_through_port_mcp` (Boolean) Whether to expose the AI skill through the Port MCP server. Port stores `true` when you omit it, and keeps the last value when you remove it from the configuration.
- `files` (Attributes List) Supporting files of the AI skill, in the order Port stores them. Must contain at least one file. (see [below for nested schema](#nestedatt--files))
- `icon` (String) Icon of the AI skill, as a Port icon name. Must be non-empty.
- `instructions` (String) Instructions of the AI skill, in Markdown: the body of a `SKILL.md` file without its frontmatter. Must be non-empty.
- `license` (String) License of the AI skill, for example `Apache-2.0`. Must be non-empty.
- `metadata` (String) JSON document of additional metadata for the AI skill, as an object with at least one key. Use jsonencode() to build it.
- `teams` (Set of String) Identifiers of the teams that own the AI skill. Must contain at least one team. Each value must be at least 2 characters long, must not start or end with whitespace and must not contain `;`, `#`, `/` or `?`.
- `timeouts` (Attributes) (see [below for nested schema](#nestedatt--timeouts))
- `title` (String) Title of the AI skill in Port. Must be non-empty.

<a id="nestedatt--files"></a>
### Nested Schema for `files`

Required:

- `content` (String) Text content of the file. Can be empty.
- `path` (String) Path of the file inside the skill, for example `references/REFERENCE.md`. Must be non-empty.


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
  to = port_ai_skill.example
  identity = {
    identifier = "example-skill"
  }
}
```

<!-- schema generated by tfplugindocs -->
### Identity Schema

#### Required

- `identifier` (String) Identifier of the AI skill.

In Terraform v1.5.0 and later, use an [`import` block](https://developer.hashicorp.com/terraform/language/import) to import `port_ai_skill` by its ID. For example:

```terraform
import {
  to = port_ai_skill.example
  id = "example-skill"
}
```

Using `terraform import`, import `port_ai_skill` by its ID. For example:

```console
% terraform import port_ai_skill.example example-skill
```
