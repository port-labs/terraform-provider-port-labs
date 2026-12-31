# Extend the Software Factory `_agent` system blueprint with org-specific metadata.
# Registry-backed fields (provider_version, harness, runtime, triggers, lifecycle_stage)
# and calculation properties (normalized_status, normalized_version) are owned by Port.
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