data "port_search" "example" {
  combinator = "and"
  rules = jsonencode([
    {
      property = "$blueprint"
      operator = "="
      value    = "service"
    },
  ])
}
