resource "port_scorecard" "example" {
  blueprint  = "example-service"
  identifier = "example-readiness"
  title      = "Example readiness"
  rules = [{
    identifier = "example-owner"
    title      = "Has an owner"
    level      = "Gold"
    query = {
      combinator = "and"
      conditions = [jsonencode({
        property = "$team"
        operator = "isNotEmpty"
      })]
    }
  }]
}
