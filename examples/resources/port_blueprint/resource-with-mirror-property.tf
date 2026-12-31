resource "port_blueprint" "example_environment" {
  identifier = "example-environment"
  title      = "Environment"
  schema = jsonencode({
    properties = {
      region = {
        type  = "string"
        title = "Region"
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
      target = port_blueprint.example_environment.identifier
    }
  })
  mirror_properties = jsonencode({
    region = {
      path  = "environment.region"
      title = "Region"
    }
  })
  calculation_properties = jsonencode({
    label = {
      calculation = ".identifier"
      type        = "string"
    }
  })
}
