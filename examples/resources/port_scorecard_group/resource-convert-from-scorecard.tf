resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  levels = [
    { title = "Basic", color = "blue" },
    { title = "Gold", color = "gold" },
  ]

  # Port turns this existing scorecard into a member of the group when the group is created.
  convert_from_scorecard = "example-service-readiness"

  blueprints = ["example-service", "example-team"]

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
