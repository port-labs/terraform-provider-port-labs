terraform {
  required_providers {
    port = {
      source = "port-labs/port-labs"
    }
  }
}

provider "port" {}

resource "port_factory_line" "custom_subworkflow" {
  identifier = "custom-subworkflow-line"
  title      = "Custom workflow (sub-workflow mode)"

  stage {
    identifier   = "implement"
    executor     = "custom_workflow"
    instructions = "Implement the work item."

    custom_workflow {
      # The workflow must have a published WORKFLOW_TRIGGER node named "factory".
      workflow = "my-factory-answer-workflow"
      mode     = "subworkflow"
    }
  }
}