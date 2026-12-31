list "port_entity" "example" {
  provider         = port
  include_resource = true

  config {
    blueprint = "service"
  }
}
