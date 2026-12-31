data "port_search" "example" {
  combinator = "and"
  rules = jsonencode([
    {
      property = "$blueprint"
      operator = "="
      value    = "service"
    },
    {
      property = "$identifier"
      operator = "="
      value    = "example-service"
    },
  ])
  include = ["identifier", "title", "properties.name"]
}
