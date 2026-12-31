# Sum a number property of the child entities that match a query and a relation path.
resource "port_aggregation_properties" "example" {
  blueprint = "example-parent"

  properties = {
    total_size = {
      title       = "Total size"
      description = "Total size of the matching children."
      target      = "example-child"
      method = {
        aggregate_by_property = {
          func     = "sum"
          property = "size"
        }
      }
      query = jsonencode({
        combinator = "and"
        rules = [
          { property = "name", operator = "contains", value = "prod" }
        ]
      })
      path_filter = [
        {
          path           = ["parent"]
          from_blueprint = "example-child"
        }
      ]
    }
  }
}
