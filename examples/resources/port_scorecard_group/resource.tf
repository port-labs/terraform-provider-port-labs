resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  blueprints = ["example-service", "example-team"]

  rules = [
    {
      identifier = "has-owner"
      title      = "Has an owner"
      level      = "Bronze"
      query = {
        combinator = "and"
        conditions = [jsonencode({ property = "owner", operator = "isNotEmpty" })]
      }
    },
  ]

  filters = {
    "example-service" = {
      combinator = "and"
      conditions = [jsonencode({ property = "tier", operator = "isNotEmpty" })]
    }
  }
}
