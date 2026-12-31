resource "port_scorecard_group" "example" {
  identifier = "example-production-readiness"
  title      = "Production readiness"

  levels = [
    { title = "Basic", color = "blue" },
    { title = "Gold", color = "gold" },
  ]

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
      properties = jsonencode({ example_category = "ownership" })
    },
  ]

  # A map you set is owned whole: Port removes every key you leave out of it. List a key such as $team to keep it.
  group_properties     = jsonencode({ example_owner = "platform" })
  scorecard_properties = jsonencode({ example_owner = "platform" })
  group_relations      = jsonencode({ "$team" = ["example-platform-team"] })
  scorecard_relations  = jsonencode({ "$team" = ["example-platform-team"] })
}
