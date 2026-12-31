resource "port_workflow" "example" {
  identifier  = "example-workflow"
  title       = "Example workflow"
  icon        = "Terraform"
  description = "Runs from a self-service form and publishes a Kafka message"

  node {
    identifier = "trigger"
    title      = "Start"

    self_serve_trigger {
      execute_action_button_text = "Run"
    }
  }

  node {
    identifier = "notify"
    title      = "Publish a message"

    kafka {
      payload = jsonencode({ message = "hello" })
    }
  }

  connections {
    source_identifier = "trigger"
    target_identifier = "notify"
  }
}
