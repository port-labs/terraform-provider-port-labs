resource "port_entity" "microservice" {
  title     = "Example"
  blueprint = "microservice"

  run_id              = "wfr_<workflow run identifier>"
  node_run_identifier = "wfnr_<node run identifier>"
}
