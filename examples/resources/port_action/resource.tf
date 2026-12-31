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
  identifier = "example-create-service"
  title      = "Create service"

  trigger = {
    self_service = {
      operation            = "CREATE"
      blueprint_identifier = port_blueprint.example.identifier
      user_inputs = {
        properties = {
          name = jsonencode({
            type  = "string"
            title = "Name"
          })
        }
      }
    }
  }

  invocation_method = {
    kafka = {}
  }
}
