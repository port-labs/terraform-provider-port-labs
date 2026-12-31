# The _scorecard and _rule blueprints must define the custom property and relation first.
# This resource owns the whole scorecard: custom keys that are not configured here are cleared on the next update.
resource "port_scorecard" "example" {
  blueprint  = "example-service"
  identifier = "example-readiness"
  title      = "Example readiness"

  properties = jsonencode({
    example_tier = "critical"
  })
  relations = jsonencode({
    example_owner = "example-team"
  })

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
    properties = jsonencode({
      example_weight = "high"
    })
  }]
}
