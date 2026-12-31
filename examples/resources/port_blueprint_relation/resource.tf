resource "port_blueprint_relation" "example" {
  blueprint  = "example-service"
  identifier = "example-owner"
  target     = "example-team"
}
