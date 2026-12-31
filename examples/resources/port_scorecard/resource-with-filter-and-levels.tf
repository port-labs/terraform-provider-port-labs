resource "port_scorecard" "example" {
  blueprint  = "example-service"
  identifier = "example-readiness"
  title      = "Example readiness"
  filter = {
    combinator = "and"
    conditions = [jsonencode({
      property = "$team"
      operator = "isNotEmpty"
    })]
  }
  levels = [{
    title = "Ready"
    color = "green"
  }]
  rules = [{
    identifier = "example-owner"
    title      = "Has an owner"
    level      = "Ready"
    query = {
      combinator = "and"
      conditions = [jsonencode({
        property = "$team"
        operator = "isNotEmpty"
      })]
    }
  }]
}
