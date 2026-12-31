package billing_subscription

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/cli"
)

var _ datasource.DataSource = &BillingSubscriptionDataSource{}

func NewBillingSubscriptionDataSource() datasource.DataSource {
	return &BillingSubscriptionDataSource{}
}

type BillingSubscriptionDataSource struct {
	portClient *cli.PortClient
}

func (d *BillingSubscriptionDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_billing_subscription"
}

func (d *BillingSubscriptionDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.portClient = req.ProviderData.(*cli.PortClient)
}

func (d *BillingSubscriptionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	subscription, _, err := d.portClient.ReadBillingSubscription(ctx)
	if err != nil {
		resp.Diagnostics.AddError("failed to read billing subscription", err.Error())
		return
	}

	state := refreshSubscriptionToState(subscription)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}
