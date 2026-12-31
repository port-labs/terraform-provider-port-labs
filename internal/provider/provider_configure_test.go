// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// TestProviderConfigureSharesClient guards C20: list resources and ephemeral resources receive the same
// provider data as resources and data sources, so `terraform query` honours the provider block.
func TestProviderConfigureSharesClient(t *testing.T) {
	for _, k := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET", "PORT_TOKEN", "PORT_BASE_URL"} {
		t.Setenv(k, "")
	}
	p := New("test")()
	ctx := context.Background()

	var sresp provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for name, at := range objType.AttributeTypes {
		vals[name] = tftypes.NewValue(at, nil)
	}
	vals["token"] = tftypes.NewValue(tftypes.String, "test-token")
	vals["base_url"] = tftypes.NewValue(tftypes.String, "https://api.example.invalid")

	req := provider.ConfigureRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, vals)}}
	var resp provider.ConfigureResponse
	p.Configure(ctx, req, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure: %v", resp.Diagnostics)
	}
	if resp.ResourceData == nil {
		t.Fatal("ResourceData not set")
	}
	if resp.ListResourceData != resp.ResourceData {
		t.Errorf("ListResourceData = %v, want the resource client", resp.ListResourceData)
	}
	if resp.EphemeralResourceData != resp.ResourceData {
		t.Errorf("EphemeralResourceData = %v, want the resource client", resp.EphemeralResourceData)
	}
	if resp.DataSourceData != resp.ResourceData {
		t.Errorf("DataSourceData differs from ResourceData")
	}
}
