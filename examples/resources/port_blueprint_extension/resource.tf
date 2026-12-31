resource "port_blueprint_extension" "example" {
  identifier = "_user"
  properties = jsonencode({
    nickname = { type = "string", title = "Nickname", description = "Display name" }
    age      = { type = "number", title = "Age" }
  })
  required_properties = ["nickname"]
  relations = jsonencode({
    squad = { target = "_team", required = false, many = false, title = "Squad" }
  })
}
