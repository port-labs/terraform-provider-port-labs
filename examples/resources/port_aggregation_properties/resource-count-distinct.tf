# Count the distinct values of a property of the child entities.
resource "port_aggregation_properties" "example" {
  blueprint = "example-parent"

  properties = {
    distinct_names = {
      title  = "Distinct child names"
      target = "example-child"
      method = {
        count_distinct = { property = "name" }
      }
    }
  }
}
