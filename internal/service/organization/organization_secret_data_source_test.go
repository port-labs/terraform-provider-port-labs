// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func organizationSecretDataSourceRun(t *testing.T, d *organizationSecretDataSource, name string) *datasource.ReadResponse {
	t.Helper()
	s := organizationSecretDataSourceSchema()
	typ := s.Type().TerraformType(context.Background()).(tftypes.Object)
	cfg := tftypes.NewValue(typ, map[string]tftypes.Value{
		"secret_name": tftypes.NewValue(tftypes.String, name),
		"description": tftypes.NewValue(tftypes.String, nil),
		"created_at":  tftypes.NewValue(tftypes.String, nil),
		"updated_at":  tftypes.NewValue(tftypes.String, nil),
	})
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(typ, nil)}}
	d.Read(context.Background(), datasource.ReadRequest{Config: tfsdk.Config{Schema: s, Raw: cfg}}, resp)
	return resp
}

func TestOrganizationSecretDataSource_Read(t *testing.T) {
	c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if strings.HasSuffix(r.URL.Path, "/missing") {
			writeOrganizationSecretJSON(w, 404, `{"ok":false}`)
			return
		}
		writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("example", osStr("for tests")))
	})
	d := &organizationSecretDataSource{client: c}

	resp := organizationSecretDataSourceRun(t, d, "example")
	if resp.Diagnostics.HasError() {
		t.Fatal(organizationSecretDiagText(resp.Diagnostics))
	}
	var got organizationSecretReadModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.SecretName.ValueString() != "example" || got.Description.ValueString() != "for tests" ||
		got.CreatedAt.ValueString() != "2026-01-01T00:00:00Z" || got.UpdatedAt.ValueString() != "2026-01-02T00:00:00Z" {
		t.Fatalf("state = %+v", got)
	}
	for name := range organizationSecretDataSourceSchema().Attributes {
		if strings.Contains(name, "value") {
			t.Fatalf("the data source must not expose %q", name)
		}
	}

	resp = organizationSecretDataSourceRun(t, d, "missing")
	if text := organizationSecretDiagText(resp.Diagnostics); !resp.Diagnostics.HasError() || !strings.Contains(text, "missing") {
		t.Fatalf("diagnostics = %s", text)
	}
	if text := organizationSecretDiagText(organizationSecretDataSourceRun(t, &organizationSecretDataSource{}, "x").Diagnostics); !strings.Contains(text, "not configured") {
		t.Fatalf("diagnostics = %s", text)
	}
}
