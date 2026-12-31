resource "port_blueprint" "example" {
  identifier  = "example-service"
  title       = "Service"
  description = "A service that runs in production."
  icon        = "Microservice"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
      version = {
        type  = "string"
        title = "Version"
      }
    }
    required = ["name"]
  })
}
