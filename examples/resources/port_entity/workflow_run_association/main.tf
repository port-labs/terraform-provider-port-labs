resource "port_entity" "from_workflow_run" {
  title     = "Service provisioned by workflow"
  blueprint = "service"

  run_id              = "wfr_example_run_id"
  node_run_identifier = "wfnr_example_node_run"
}
