resource "port_factory_line" "budgeted" {
  identifier                   = "budgeted-delivery"
  title                        = "Budgeted delivery"
  line_monthly_spend_limit_usd = 500
  work_item_spend_limit_usd    = 25
  limit_mode                   = "hold_new"

  stage {
    identifier      = "build"
    executor        = "factory_ai_managed_agent"
    instructions    = "Implement the work item within budget."
    spend_limit_usd = 10

    factory_ai_managed_agent {
      environment_id = "my-environment"
    }
  }
}