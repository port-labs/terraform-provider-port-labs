package billing_subscription

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type BillingSubscriptionDataModel struct {
	ID                   types.String `tfsdk:"id"`
	Plan                 types.String `tfsdk:"plan"`
	EndOfBillingDate     types.String `tfsdk:"end_of_billing_date"`
	DowngradeRequestedAt types.String `tfsdk:"downgrade_requested_at"`
	SubscriptionID       types.String `tfsdk:"subscription_id"`
	HasSubscription      types.Bool   `tfsdk:"has_subscription"`
}
