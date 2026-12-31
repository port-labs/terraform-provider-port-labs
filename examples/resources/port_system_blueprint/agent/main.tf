# Extend the Software Factory `_agent` system blueprint with org-specific metadata.
# Registry-backed fields (provider_version, harness, runtime, triggers, lifecycle_stage)
# and calculation properties (normalized_status, normalized_version) are owned by Port.
# Read `harness` on entities for the agent provider (for example `github` for GitHub CI
# agents from github-ocean, or `litellm` for LiteLLM-backed agents). GitHub CI agents
# get `runtime` = "GitHub Actions" when the workflow lives under `.github/workflows/`.
resource "port_system_blueprint" "agent" {
  identifier = "_agent"

  properties = {
    string_props = {
      cost_center = {
        title = "Cost center"
      }
    }
  }
}