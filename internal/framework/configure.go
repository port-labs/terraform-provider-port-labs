package framework

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

func DataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
	if req.ProviderData == nil {
		return nil
	}
	switch v := req.ProviderData.(type) {
	case *providermeta.Meta:
		return v.PortClient
	case *portclient.Client:
		return v
	default:
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData),
		)
		return nil
	}
}

func ResourceClient(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *portclient.Client {
	if req.ProviderData == nil {
		return nil
	}
	switch v := req.ProviderData.(type) {
	case *providermeta.Meta:
		return v.PortClient
	case *portclient.Client:
		return v
	default:
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData),
		)
		return nil
	}
}
