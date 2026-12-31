resource "port_blueprint_permissions" "example" {
  blueprint_identifier = "example-service"

  entities = {
    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }

    update_metadata_properties = {
      icon       = { roles = ["Admin"] }
      title      = { roles = ["Admin"] }
      team       = { roles = ["Admin"] }
      identifier = { roles = ["Admin"] }
    }

    update_properties = {
      example_property = { roles = ["Admin"] }
    }

    update_relations = {
      example_relation = { owned_by_team = true }
    }
  }
}
