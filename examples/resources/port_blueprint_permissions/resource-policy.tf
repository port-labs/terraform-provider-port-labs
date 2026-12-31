resource "port_blueprint_permissions" "example" {
  blueprint_identifier = "example-service"

  entities = {
    read = {
      roles = ["Admin", "Member"]

      policy = jsonencode({
        combinator = "and"
        rules = [
          { property = "$blueprint", operator = "=", value = "example-service" },
        ]
      })
    }

    register   = { roles = ["Member"] }
    unregister = { roles = ["Admin"] }
    update     = { roles = ["Member"] }

    update_metadata_properties = {
      icon       = { roles = ["Admin"] }
      title      = { roles = ["Admin"] }
      team       = { roles = ["Admin"] }
      identifier = { roles = ["Admin"] }
    }
  }
}
