# A webhook can create entities and delete them. Query-object values, such as a relation target, use jsonencode().
resource "port_webhook" "example" {
  identifier = "example-webhook"
  title      = "Example webhook"

  mappings = [
    {
      blueprint = "example-service"
      filter    = ".body.action == \"created\""
      entity = {
        identifier = ".body.service.name"
        title      = ".body.service.title"
        relations = {
          team = jsonencode({
            combinator = "\"and\""
            rules = [{
              property = "\"$identifier\""
              operator = "\"=\""
              value    = ".body.service.team"
            }]
          })
        }
      }
    },
    {
      blueprint = "example-service"
      filter    = ".body.action == \"deleted\""
      operation = {
        type              = "delete"
        delete_dependents = true
      }
      entity = {
        identifier = ".body.service.name"
      }
    },
  ]
}
