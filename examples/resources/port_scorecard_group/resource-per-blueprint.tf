resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  levels = [
    { title = "Basic", color = "blue" },
    { title = "Gold", color = "gold" },
  ]

  scorecards = {
    "example-service" = {
      filter = {
        combinator = "and"
        conditions = [jsonencode({ property = "tier", operator = "=", value = "production" })]
      }
      rules = [
        {
          identifier = "has-owner"
          title      = "Has an owner"
          level      = "Gold"
          query = {
            combinator = "and"
            conditions = [jsonencode({ property = "owner", operator = "isNotEmpty" })]
          }
        },
      ]
    }
    "example-team" = {
      rules = [
        {
          identifier = "has-lead"
          title      = "Has a lead"
          level      = "Gold"
          query = {
            combinator = "and"
            conditions = [jsonencode({ property = "lead", operator = "isNotEmpty" })]
          }
        },
      ]
    }
  }
}
