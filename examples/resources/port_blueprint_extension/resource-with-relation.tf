resource "port_blueprint_extension" "example" {
  identifier = "_team"
  relations = jsonencode({
    lead = {
      target   = "_user"
      title    = "Lead"
      required = false
      many     = false
    }
  })
  mirror_properties = jsonencode({
    lead_title = {
      path  = "lead.$title"
      title = "Lead name"
    }
  })
}
