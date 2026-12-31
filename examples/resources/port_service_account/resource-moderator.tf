resource "port_service_account" "example" {
  identifier = "example-bot@serviceaccounts.getport.io"
  title      = "Example bot"
  port_role  = "Moderator"

  # Port refuses a Moderator that moderates no blueprint. "_scorecard" gives the service account the
  # _scorecard-moderator role.
  moderated_blueprints = ["_scorecard"]
}
