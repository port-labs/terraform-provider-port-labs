# Two blueprints that point at each other cannot declare their relations inline.
# Create both blueprints first, then declare each relation separately.
resource "port_blueprint_relation" "example" {
  blueprint   = "example-service"
  identifier  = "example-owner"
  target      = "example-team"
  title       = "Owner"
  description = "Team that owns the service."
}

resource "port_blueprint_relation" "example_reverse" {
  blueprint  = "example-team"
  identifier = "example-services"
  target     = "example-service"
  title      = "Services"
  many       = true
}
