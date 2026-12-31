resource "port_page_permissions" "example" {
  page_identifier = "example-page"

  update = {
    users = ["user@example.com"]
    teams = ["example_team"]
  }
}
