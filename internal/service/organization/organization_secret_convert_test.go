// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func TestFlattenOrganizationSecret(t *testing.T) {
	ts := "2026-01-01T00:00:00Z"
	empty := ""
	for _, tc := range []struct {
		name      string
		api       portclient.OrganizationSecret
		wantDesc  types.String
		wantTimes bool
	}{
		{"value", portclient.OrganizationSecret{SecretName: "n", Description: osStr("d"), CreatedAt: &ts, UpdatedAt: &ts}, types.StringValue("d"), true},
		{"empty string", portclient.OrganizationSecret{SecretName: "n", Description: &empty, CreatedAt: &empty, UpdatedAt: &empty}, types.StringNull(), false},
		{"absent", portclient.OrganizationSecret{SecretName: "n"}, types.StringNull(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, diags := flattenOrganizationSecret(&tc.api, "n")
			if diags.HasError() {
				t.Fatal(organizationSecretDiagText(diags))
			}
			if !got.Description.Equal(tc.wantDesc) {
				t.Fatalf("description = %v, want %v", got.Description, tc.wantDesc)
			}
			if got.CreatedAt.IsUnknown() || got.UpdatedAt.IsUnknown() {
				t.Fatal("timestamps must be known")
			}
			if tc.wantTimes && (got.CreatedAt.ValueString() != ts || got.UpdatedAt.ValueString() != ts) {
				t.Fatalf("timestamps = %v, %v", got.CreatedAt, got.UpdatedAt)
			}
			if !tc.wantTimes && (!got.CreatedAt.IsNull() || !got.UpdatedAt.IsNull()) {
				t.Fatalf("timestamps must be null, got %v, %v", got.CreatedAt, got.UpdatedAt)
			}
		})
	}

	t.Run("invalid timestamp", func(t *testing.T) {
		bad := "yesterday"
		_, diags := flattenOrganizationSecret(&portclient.OrganizationSecret{SecretName: "n", UpdatedAt: &bad}, "n")
		if !diags.HasError() || !strings.Contains(organizationSecretDiagText(diags), "updated_at") {
			t.Fatalf("diagnostics = %s", organizationSecretDiagText(diags))
		}
	})
	t.Run("fallback name", func(t *testing.T) {
		got, _ := flattenOrganizationSecret(&portclient.OrganizationSecret{}, "fallback")
		if got.SecretName.ValueString() != "fallback" {
			t.Fatalf("secret_name = %v", got.SecretName)
		}
	})
	t.Run("same object from the create path and the get path", func(t *testing.T) {
		a := portclient.OrganizationSecret{SecretName: "n", Description: osStr("d"), CreatedAt: &ts, UpdatedAt: &ts}
		b := portclient.OrganizationSecret{SecretName: "n", Description: osStr("d"), CreatedAt: &ts, UpdatedAt: &ts}
		x, _ := flattenOrganizationSecret(&a, "n")
		y, _ := flattenOrganizationSecret(&b, "n")
		if x != y {
			t.Fatalf("%+v != %+v", x, y)
		}
	})
}

func TestExpandOrganizationSecretPatch(t *testing.T) {
	type m = organizationSecretResourceModel
	model := func(desc *string, version *int64, value *string) m {
		out := m{
			SecretName: types.StringValue("n"), SecretValueWO: types.StringNull(), SecretValueWOVersion: types.Int64Null(),
			Description: types.StringNull(), CreatedAt: timetypes.NewRFC3339Null(), UpdatedAt: timetypes.NewRFC3339Null(),
		}
		if desc != nil {
			out.Description = types.StringValue(*desc)
		}
		if version != nil {
			out.SecretValueWOVersion = types.Int64Value(*version)
		}
		if value != nil {
			out.SecretValueWO = types.StringValue(*value)
		}
		return out
	}
	for _, tc := range []struct {
		name              string
		plan, state, conf m
		wantDesc          *string
		wantValue         *string
	}{
		{"description change", model(osStr("b"), nil, nil), model(osStr("a"), nil, nil), model(osStr("b"), nil, nil), osStr("b"), nil},
		{"description set", model(osStr("b"), nil, nil), model(nil, nil, nil), model(osStr("b"), nil, nil), osStr("b"), nil},
		{"description removed is cleared with an empty string", model(nil, nil, nil), model(osStr("a"), nil, nil), model(nil, nil, nil), osStr(""), nil},
		{"counter change with a value", model(nil, osInt(2), nil), model(nil, osInt(1), nil), model(nil, osInt(2), osStr("v")), nil, osStr("v")},
		{"counter change without a value", model(nil, osInt(2), nil), model(nil, osInt(1), nil), model(nil, osInt(2), nil), nil, nil},
		{"counter appears with a value", model(nil, osInt(1), nil), model(nil, nil, nil), model(nil, osInt(1), osStr("v")), nil, osStr("v")},
		{"value changed but counter equal", model(nil, osInt(1), nil), model(nil, osInt(1), nil), model(nil, osInt(1), osStr("new")), nil, nil},
		{"description and value together", model(osStr("b"), osInt(2), nil), model(osStr("a"), osInt(1), nil), model(osStr("b"), osInt(2), osStr("v")), osStr("b"), osStr("v")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := expandOrganizationSecretPatch(tc.plan, tc.state, tc.conf)
			eq := func(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
			if !eq(got.Description, tc.wantDesc) || !eq(got.SecretValue, tc.wantValue) {
				t.Fatalf("patch = %+v (description %v, value %v), want description %v, value %v", got, deref(got.Description), deref(got.SecretValue), deref(tc.wantDesc), deref(tc.wantValue))
			}
			if tc.wantDesc == nil && tc.wantValue == nil && !got.IsEmpty() {
				t.Fatal("an empty patch must report IsEmpty")
			}
		})
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestExpandOrganizationSecretCreate(t *testing.T) {
	plan := organizationSecretResourceModel{SecretName: types.StringValue("n"), Description: types.StringNull()}
	config := organizationSecretResourceModel{SecretValueWO: types.StringValue("v")}
	got := expandOrganizationSecretCreate(plan, config)
	if got.SecretName != "n" || got.SecretValue != "v" || got.Description != nil {
		t.Fatalf("create = %+v", got)
	}
	plan.Description = types.StringValue("d")
	if got := expandOrganizationSecretCreate(plan, config); got.Description == nil || *got.Description != "d" {
		t.Fatalf("create with description = %+v", got)
	}
}

func TestRedactOrganizationSecretValue(t *testing.T) {
	if got := redactOrganizationSecretValue("bad abc and abc", "abc"); got != "bad *** and ***" {
		t.Fatalf("got %q", got)
	}
	if got := redactOrganizationSecretValue("unchanged", ""); got != "unchanged" {
		t.Fatalf("got %q", got)
	}
}
