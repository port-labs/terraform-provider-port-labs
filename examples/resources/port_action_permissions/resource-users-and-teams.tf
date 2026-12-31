resource "port_action_permissions" "users_and_teams" {
  action_identifier = "example-day-2-action"

  execute = {
    users         = ["user@example.com"]
    roles         = ["Admin"]
    teams         = ["example_team"]
    owned_by_team = true
  }

  approve = {
    users = ["user@example.com"]
    teams = ["example_team"]
  }
}
