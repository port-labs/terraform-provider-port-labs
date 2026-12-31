data "port_billing_subscription" "current" {}

output "plan" {
  value = data.port_billing_subscription.current.plan
}

output "has_subscription" {
  value = data.port_billing_subscription.current.has_subscription
}

output "subscription_id" {
  value = data.port_billing_subscription.current.subscription_id
}