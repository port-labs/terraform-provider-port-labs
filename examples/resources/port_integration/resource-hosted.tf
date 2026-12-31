# A Port-hosted integration: installation_id has at most 20 characters, and the credential fields of
# integrationSpec are the names of Port organization secrets, never the values.
resource "port_integration" "example" {
  installation_id       = "example"
  installation_app_type = "linear"
  installation_type     = "Saas"

  spec = jsonencode({
    appSpec = {
      scheduledResyncInterval = "1h"
    }
    integrationSpec = {
      apiKey = "example-linear-api-key"
    }
  })
}
