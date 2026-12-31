resource "port_page_permissions" "example" {
  page_identifier = "example-page"

  read = {
    users = ["user@example.com"]
    roles = ["Admin"]
    teams = ["example_team"]
  }

  update = {
    users = ["user@example.com"]
    roles = ["Admin"]
    teams = ["example_team"]
  }
}
