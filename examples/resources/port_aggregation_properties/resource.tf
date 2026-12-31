resource "port_aggregation_properties" "example" {
  blueprint = "example-parent"

  properties = {
    child_count = {
      title  = "Child count"
      target = "example-child"
      method = { count_entities = true }
    }
  }
}
