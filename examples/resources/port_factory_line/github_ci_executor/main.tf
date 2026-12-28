terraform {
  required_providers {
    port = {
      source = "port-labs/port-labs"
    }
  }
}

provider "port" {}

# Requires github-ocean and a synced `_agent` for your GitHub CI agent.
resource "port_factory_line" "ship_via_github_ci" {
  identifier  = "ship-via-github-ci"
  title       = "Ship via GitHub CI"
  description = "Run a registered GitHub CI agent in Actions for the build stage."

  stage {
    identifier   = "fix_in_ci"
    title        = "Fix in GitHub CI"
    instructions = "Implement the work item and report via Port MCP before the workflow ends."
    executor     = "github_ci_managed_agent"
    timeout      = "2h"

    github_ci_managed_agent {
      agent_id    = "my-github-ci-agent"
      repository  = "https://github.com/acme/api"
      execution_identity = jsonencode({
        type       = "service_account"
        identifier = "factory-bot@serviceaccounts.getport.io"
      })
    }
  }
}