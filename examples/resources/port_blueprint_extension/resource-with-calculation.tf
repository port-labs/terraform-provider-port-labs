resource "port_blueprint_extension" "example" {
  identifier = "_user"
  properties = jsonencode({
    nickname = {
      type  = "string"
      title = "Nickname"
    }
  })
  required_properties = ["nickname"]
  calculation_properties = jsonencode({
    shout = {
      type        = "string"
      title       = "Shouted nickname"
      calculation = ".properties.nickname | ascii_upcase"
    }
  })
}
