resource "port_page_permissions" "example" {
  page_identifier = "example-page"

  read = {
    roles = ["Admin", "Member"]
  }
}
