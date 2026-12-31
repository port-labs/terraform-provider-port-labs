resource "port_blueprint" "example" {
  identifier = "example-service"
  title      = "Service"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
    }
  })
}

resource "port_action" "example" {
  identifier = "example-on-service-created"
  title      = "On service created"

  trigger = {
    automation = {
      event = {
        type                 = "ENTITY_CREATED"
        blueprint_identifier = port_blueprint.example.identifier
      }
      condition = {
        expressions = [".diff.after.properties.name != null"]
        combinator  = "and"
      }
    }
  }

  invocation_method = {
    webhook = {
      url = "https://example.com/service-created"
      body = jsonencode({
        service = "{{ .event.diff.after.identifier }}"
      })
    }
  }
}
