package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadBillingSubscription(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, billingSubscriptionURL, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"plan": "BASIC",
			"endOfBillingDate": "2027-01-15T00:00:00.000Z",
			"downgradeRequestedAt": null,
			"subscriptionId": "sub-existing"
		}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	subscription, status, err := client.ReadBillingSubscription(context.Background())
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)
	require.NotNil(t, subscription)
	assert.Equal(t, "BASIC", subscription.Plan)
	assert.Equal(t, "sub-existing", *subscription.SubscriptionID)
	require.NotNil(t, subscription.EndOfBillingDate)
	assert.Equal(t, time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC), subscription.EndOfBillingDate.UTC())
	assert.Nil(t, subscription.DowngradeRequestedAt)
}

func TestReadBillingSubscriptionNullSubscriptionID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"plan": "ENTERPRISE",
			"endOfBillingDate": null,
			"downgradeRequestedAt": null,
			"subscriptionId": null
		}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	subscription, _, err := client.ReadBillingSubscription(context.Background())
	require.NoError(t, err)
	require.NotNil(t, subscription)
	assert.Nil(t, subscription.SubscriptionID)
}
