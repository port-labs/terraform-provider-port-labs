---
page_title: "port_billing_subscription Data Source - port"
subcategory: ""
description: |-
  Reads billing subscription metadata for the authenticated account via GET /v1/billing/subscription.
---

# port_billing_subscription (Data Source)

Reads billing subscription metadata for the authenticated account via `GET /v1/billing/subscription`.

Account or organization admins can use this data source. It mirrors the Port billing subscription API introduced for subscription plan sync in the Port app: plan, billing-period timestamps, and Chargebee `subscription_id` (null for sales-managed plans without a billing subscription or accounts not yet provisioned in billing).

`has_subscription` is `true` when `subscription_id` is a non-empty string.

## Example Usage

```hcl
data "port_billing_subscription" "current" {}

output "has_subscription" {
  value = data.port_billing_subscription.current.has_subscription
}
```

## Schema

### Read-Only

- `downgrade_requested_at` (String) When a cancel/downgrade to Free was scheduled (RFC3339), or null.
- `end_of_billing_date` (String) End of the current billing period (RFC3339), or null when not set.
- `has_subscription` (Boolean) Whether the account has a non-null Chargebee subscription id.
- `id` (String) Stable identifier for this data source (`billing_subscription`).
- `plan` (String) Account plan (for example `FREEMIUM`, `BASIC`, `STANDARD`, `ENTERPRISE`).
- `subscription_id` (String) Chargebee subscription id, or null when the account has no billing subscription.