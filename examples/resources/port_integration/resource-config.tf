# Manage the mapping of a self-hosted integration. Port provisions default resources for every
# create_port_resources_origin except "Empty", so a config on create needs "Empty".
resource "port_integration" "example" {
  installation_id              = "example-integration"
  installation_app_type        = "kafka"
  installation_type            = "OnPrem"
  create_port_resources_origin = "Empty"
  title                        = "Example integration"

  config = jsonencode({
    resources = [
      {
        kind     = "topic"
        selector = { query = "true" }
        port = {
          entity = {
            mappings = {
              identifier = ".name"
              title      = ".name"
              blueprint  = "\"service\""
            }
          }
        }
      }
    ]
  })

  changelog_destination = {
    type  = "WEBHOOK"
    url   = "https://example.com/changelog"
    agent = true
  }
}
