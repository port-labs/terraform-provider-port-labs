terraform {
  required_providers {
    port = {
      source = "port-labs/port-labs"
    }
  }
}

provider "port" {}

# Define reusable sandbox agents on the `_sandbox_agent` system blueprint (for example with `port_entity`).
resource "port_factory_line" "sandbox_fix" {
  identifier = "sandbox-fix-demo"
  title      = "Sandbox fix"

  stage {
    identifier   = "implement"
    executor     = "sandbox_agent"
    instructions = "Fix the work item in the repository."

    sandbox_agent {
      agent_id   = "port_sandbox_agent:reviewer"
      repository = "https://github.com/geymed/port-sandbox-demo"
      ref        = "main"
    }
  }
}