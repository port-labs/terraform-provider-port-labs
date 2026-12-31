resource "port_workflow" "example_approval" {
  identifier = "example-approval-workflow"
  title      = "Example approval workflow"

  node {
    identifier = "trigger"

    self_serve_trigger {
      execute_action_button_text = "Request"
    }
  }

  node {
    identifier = "approval"
    title      = "Approve the request"

    input {
      description = "Approve or reject the request"

      user_inputs {
        buttons = [
          { identifier = "approve", label = "Approve", variant = "PRIMARY" },
          { identifier = "reject", label = "Reject", variant = "DANGER" },
        ]
      }

      outlets {
        identifier        = "approve"
        num_of_responders = 1
      }

      outlets {
        identifier        = "reject"
        num_of_responders = 1
      }

      responders {
        roles = ["Admin"]
      }
    }
  }

  node {
    identifier = "approved"

    kafka {
      payload = jsonencode({ status = "approved" })
    }
  }

  node {
    identifier = "rejected"

    kafka {
      payload = jsonencode({ status = "rejected" })
    }
  }

  connections {
    source_identifier = "trigger"
    target_identifier = "approval"
  }

  connections {
    source_identifier        = "approval"
    source_outlet_identifier = "approve"
    target_identifier        = "approved"
  }

  connections {
    source_identifier        = "approval"
    source_outlet_identifier = "reject"
    target_identifier        = "rejected"
  }
}
