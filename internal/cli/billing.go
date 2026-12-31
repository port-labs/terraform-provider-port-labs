package cli

import (
	"context"
	"fmt"
	"time"
)

const billingSubscriptionURL = "/v1/billing/subscription"

type BillingSubscription struct {
	Plan                 string     `json:"plan"`
	EndOfBillingDate     *time.Time `json:"endOfBillingDate"`
	DowngradeRequestedAt *time.Time `json:"downgradeRequestedAt"`
	SubscriptionID       *string    `json:"subscriptionId"`
}

type BillingSubscriptionBody struct {
	OK                   bool       `json:"ok"`
	Plan                 string     `json:"plan"`
	EndOfBillingDate     *time.Time `json:"endOfBillingDate"`
	DowngradeRequestedAt *time.Time `json:"downgradeRequestedAt"`
	SubscriptionID       *string    `json:"subscriptionId"`
}

func (c *PortClient) ReadBillingSubscription(ctx context.Context) (*BillingSubscription, int, error) {
	body := &BillingSubscriptionBody{}
	resp, err := c.Client.R().
		SetContext(ctx).
		SetHeader("Accept", "application/json").
		SetResult(body).
		Get(billingSubscriptionURL)
	if err != nil {
		return nil, 0, err
	}
	if resp.IsError() {
		return nil, resp.StatusCode(), fmt.Errorf("failed to read billing subscription, got: %s", resp.Body())
	}
	if !body.OK {
		return nil, resp.StatusCode(), fmt.Errorf("failed to read billing subscription, got: %s", resp.Body())
	}

	subscription := &BillingSubscription{
		Plan:                 body.Plan,
		EndOfBillingDate:     body.EndOfBillingDate,
		DowngradeRequestedAt: body.DowngradeRequestedAt,
		SubscriptionID:       body.SubscriptionID,
	}
	return subscription, resp.StatusCode(), nil
}
