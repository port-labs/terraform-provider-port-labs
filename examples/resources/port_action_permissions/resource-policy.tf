resource "port_action_permissions" "with_policy" {
  action_identifier = "example-policy-action"

  execute = {
    policy = jsonencode({
      queries = {
        owners = {
          combinator = "and"
          rules = [
            {
              property = "$team"
              operator = "containsAny"
              value    = ["example_team"]
            }
          ]
        }
      }
      conditions = [
        ".results.owners.entities | length > 0"
      ]
    })
  }
}
