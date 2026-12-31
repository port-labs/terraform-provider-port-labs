resource "port_team" "example" {
  name        = "example-team"
  description = "Owns the example services."
  users       = ["jane.doe@example.com"]
}
