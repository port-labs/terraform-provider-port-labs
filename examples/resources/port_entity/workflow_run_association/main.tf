# Tie entity creates/updates to an in-progress workflow run so they appear under
# the run's Affected entities tab and on the entity page Runs tab.
#
# Run and node run identifiers come from an active workflow execution (for example
# from a webhook node's output).

resource "port_blueprint" "service" {
  identifier = "examples-entity-workflow-svc"
  title      = "Service"
  icon       = "Microservice"
}

resource "port_entity" "from_workflow_run" {
  title     = "Service provisioned by workflow"
  blueprint = port_blueprint.service.identifier

  # Replace with identifiers from the workflow run you are recording.
  run_id               = "wfr_example_run_id"
  node_run_identifier  = "wfnr_example_node_run"

  properties = {
    string_props = {
      status = "provisioned"
    }
  }
}