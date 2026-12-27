package billing_subscription

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
)

var billingSubscriptionDataSourceMarkdownDescription = `
Reads billing subscription metadata for the authenticated account via ` + "`GET /v1/billing/subscription`" + `.

Account or organization admins can read this data source. It returns the account plan, billing-period timestamps, and Chargebee ` + "`subscription_id`" + ` (null for sales-managed plans without a billing subscription or accounts not yet provisioned in billing).

` + "`has_subscription`" + ` is ` + "`true`" + ` when ` + "`subscription_id`" + ` is a non-empty string, matching Port's billing subscription semantics.
`

func (d *BillingSubscriptionDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: billingSubscriptionDataSourceMarkdownDescription,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Stable identifier for this data source (`billing_subscription`).",
				Computed:            true,
			},
			"plan": schema.StringAttribute{
				MarkdownDescription: "Account plan (for example `FREEMIUM`, `BASIC`, `STANDARD`, `ENTERPRISE`).",
				Computed:            true,
			},
			"end_of_billing_date": schema.StringAttribute{
				MarkdownDescription: "End of the current billing period (RFC3339), or null when not set.",
				Computed:            true,
			},
			"downgrade_requested_at": schema.StringAttribute{
				MarkdownDescription: "When a cancel/downgrade to Free was scheduled (RFC3339), or null.",
				Computed:            true,
			},
			"subscription_id": schema.StringAttribute{
				MarkdownDescription: "Chargebee subscription id, or null when the account has no billing subscription.",
				Computed:            true,
			},
			"has_subscription": schema.BoolAttribute{
				MarkdownDescription: "Whether the account has a non-null Chargebee subscription id.",
				Computed:            true,
			},
		},
	}
}
