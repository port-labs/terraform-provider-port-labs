resource "port_blueprint" "example" {
  identifier = "example-service"
  title      = "Service"
  schema = jsonencode({
    properties = {
      name = {
        type  = "string"
        title = "Name"
      }
    }
  })
}

resource "port_action" "example" {
  identifier = "example-delete-service"
  title      = "Delete service"

  trigger = {
    self_service = {
      operation            = "DELETE"
      blueprint_identifier = port_blueprint.example.identifier
      user_inputs = {
        properties = {}
      }
    }
  }

  invocation_method = {
    kafka = {}
  }

  required_approval = {
    user_s = {
      type = "ANY"
    }
  }

  approval_notification = {
    webhook = {
      url    = "https://example.com/approvals"
      format = "json"
    }
  }
}
