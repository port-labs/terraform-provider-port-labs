resource "port_blueprint" "example_environment" {
  identifier = "example-environment"
  title      = "Environment"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
    }
  })
}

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
  relations = jsonencode({
    environment = {
      target   = port_blueprint.example_environment.identifier
      title    = "Runs in"
      many     = false
      required = false
    }
  })
}
