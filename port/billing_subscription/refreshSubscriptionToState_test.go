package billing_subscription

import (
	"testing"
	"time"

	"github.com/port-labs/terraform-provider-port-labs/v2/internal/cli"
	"github.com/stretchr/testify/assert"
)

func TestRefreshSubscriptionToStateHasSubscription(t *testing.T) {
	subID := "sub-123"
	end := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	state := refreshSubscriptionToState(&cli.BillingSubscription{
		Plan:             "BASIC",
		EndOfBillingDate: &end,
		SubscriptionID:   &subID,
	})

	assert.Equal(t, "billing_subscription", state.ID.ValueString())
	assert.Equal(t, "BASIC", state.Plan.ValueString())
	assert.True(t, state.HasSubscription.ValueBool())
	assert.Equal(t, "sub-123", state.SubscriptionID.ValueString())
	assert.Equal(t, "2027-01-15T00:00:00Z", state.EndOfBillingDate.ValueString())
	assert.True(t, state.DowngradeRequestedAt.IsNull())
}

func TestRefreshSubscriptionToStateNoSubscription(t *testing.T) {
	state := refreshSubscriptionToState(&cli.BillingSubscription{
		Plan: "ENTERPRISE",
	})

	assert.False(t, state.HasSubscription.ValueBool())
	assert.True(t, state.SubscriptionID.IsNull())
}
