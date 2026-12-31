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
  identifier  = "example-restart-service"
  title       = "Restart service"
  icon        = "Cloud"
  description = "Restarts a service through a webhook."

  trigger = {
    self_service = {
      operation                  = "DAY-2"
      blueprint_identifier       = port_blueprint.example.identifier
      execute_action_button_text = "Restart"
      user_inputs = {
        properties = {
          environment = jsonencode({
            type = "string"
            enum = ["dev", "prod"]
          })
        }
        required = jsonencode(["environment"])
      }
    }
  }

  invocation_method = {
    webhook = {
      url    = "https://example.com/restart"
      method = "POST"
      body = jsonencode({
        service     = "{{ .entity.identifier }}"
        environment = "{{ .inputs.environment }}"
      })
    }
  }
}
