data "port_entity" "example" {
  blueprint  = "service"
  identifier = "checkout"
}

output "entity_properties" {
  value = jsondecode(data.port_entity.example.properties)
}
