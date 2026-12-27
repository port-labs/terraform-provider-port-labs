package billing_subscription

import (
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/cli"
)

const billingSubscriptionDataSourceID = "billing_subscription"

func refreshSubscriptionToState(subscription *cli.BillingSubscription) *BillingSubscriptionDataModel {
	state := &BillingSubscriptionDataModel{
		ID:   types.StringValue(billingSubscriptionDataSourceID),
		Plan: types.StringValue(subscription.Plan),
	}

	if subscription.EndOfBillingDate != nil {
		state.EndOfBillingDate = types.StringValue(subscription.EndOfBillingDate.UTC().Format(time.RFC3339))
	} else {
		state.EndOfBillingDate = types.StringNull()
	}

	if subscription.DowngradeRequestedAt != nil {
		state.DowngradeRequestedAt = types.StringValue(subscription.DowngradeRequestedAt.UTC().Format(time.RFC3339))
	} else {
		state.DowngradeRequestedAt = types.StringNull()
	}

	if subscription.SubscriptionID != nil && *subscription.SubscriptionID != "" {
		state.SubscriptionID = types.StringValue(*subscription.SubscriptionID)
		state.HasSubscription = types.BoolValue(true)
	} else {
		state.SubscriptionID = types.StringNull()
		state.HasSubscription = types.BoolValue(false)
	}

	return state
}
