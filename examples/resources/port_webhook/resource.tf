# The "example-service" blueprint must exist before the webhook maps events to it.
resource "port_webhook" "example" {
  identifier  = "example-webhook"
  title       = "Example webhook"
  description = "Ingests service events into the catalog"
  icon        = "Webhook"
  enabled     = true

  mappings = [{
    blueprint = "example-service"
    filter    = ".body.action == \"created\""
    entity = {
      identifier = ".body.service.name"
      title      = ".body.service.title"
      properties = {
        language = ".body.service.language"
      }
    }
  }]
}
