resource "port_entity" "example" {
  blueprint  = "service"
  identifier = "checkout"
  title      = "Checkout"
  icon       = "Microservice"
  teams      = ["platform"]

  properties = jsonencode({
    language = "go"
    replicas = 3
    tags     = ["payments", "critical"]
  })

  relations = jsonencode({
    owner = "platform-team"
    deps  = ["payments", "inventory"]
  })
}
