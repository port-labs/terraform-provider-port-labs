// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestPagePermissionsIdentifierValidator(t *testing.T) {
	valid := []string{"example-page", "a/b", "a:b=c", "$home", "$users", "$AuditLog", "x$homey", "$team/a", "$user", "$run", "$RunsHistory", "$team", "a.b", "..a", "a..", "@_.:/=-"}
	invalid := []string{"", ".", "..", "a b", "a,b", "$teamx", "$foo", "é", "a\\b", "$", "a\n", "$usersx", "$Home"}
	for _, value := range valid {
		if !validPagePermissionsIdentifier(value) {
			t.Errorf("%q must be accepted", value)
		}
	}
	for _, value := range invalid {
		if validPagePermissionsIdentifier(value) {
			t.Errorf("%q must be rejected", value)
		}
	}

	check := func(value types.String) *validator.StringResponse {
		resp := &validator.StringResponse{}
		pagePermissionsIdentifierValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: value}, resp)
		return resp
	}
	for _, value := range []types.String{types.StringNull(), types.StringUnknown()} {
		if check(value).Diagnostics.HasError() {
			t.Errorf("%s must not be validated", value)
		}
	}
	if !check(types.StringValue("..")).Diagnostics.HasError() {
		t.Error("an invalid identifier must fail at plan")
	}
	if check(types.StringValue("example-page")).Diagnostics.HasError() {
		t.Error("a valid identifier must pass")
	}
}

func TestPagePermissionsResource_ValidateConfig(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	p := newTestPagePermissionsProbe(t, fake)
	validate := func(config *tfprotov6.DynamicValue) []*tfprotov6.Diagnostic {
		t.Helper()
		resp, err := p.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: testPagePermissionsType, Config: config})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Diagnostics
	}

	// A null element in any list fails at plan.
	for _, scope := range []string{"read", "update"} {
		config := p.resource(map[string]any{
			"page_identifier": "example-page",
			scope:             map[string]any{"users": []any{"user@example.com", nil}},
		})
		if len(testPagePermissionsDiag(validate(config), tfprotov6.DiagnosticSeverityError, "Null Set Value")) != 1 {
			t.Errorf("%s: a null element must fail validation", scope)
		}
	}

	// An invalid identifier fails; an unknown one is not validated.
	if len(testPagePermissionsDiag(validate(p.resource(map[string]any{"page_identifier": "a b"})), tfprotov6.DiagnosticSeverityError, "Invalid page identifier")) != 1 {
		t.Error("an invalid identifier must fail validation")
	}
	unknown := map[string]tftypes.Value{}
	for name, typ := range p.resType.(tftypes.Object).AttributeTypes {
		unknown[name] = tftypes.NewValue(typ, nil)
	}
	unknown["page_identifier"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	dv, err := tfprotov6.NewDynamicValue(p.resType, tftypes.NewValue(p.resType, unknown))
	if err != nil {
		t.Fatal(err)
	}
	if diags := validate(&dv); len(diags) != 0 {
		t.Errorf("an unknown identifier must not fail validation: %v", testPagePermissionsSummaries(diags))
	}
}
