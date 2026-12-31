resource "port_action_permissions" "example" {
  action_identifier = "example-action"

  execute = {
    roles = ["Admin", "Member"]
  }

  approve = {
    roles = ["Admin"]
  }
}
