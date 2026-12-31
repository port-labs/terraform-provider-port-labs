# Average a number property of the child entities per week.
resource "port_aggregation_properties" "example" {
  blueprint = "example-parent"

  properties = {
    average_size = {
      title  = "Average child size"
      target = "example-child"
      method = {
        average_by_property = {
          property        = "size"
          average_of      = "week"
          measure_time_by = "$createdAt"
        }
      }
    }
  }
}
