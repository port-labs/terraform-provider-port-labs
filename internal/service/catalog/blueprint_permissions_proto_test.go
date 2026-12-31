// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func blueprintPermissionsProtoServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	return server
}

func blueprintPermissionsDynamic(t *testing.T, typ tftypes.Type, value tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		t.Fatalf("dynamic value: %v", err)
	}
	return &dv
}

func blueprintPermissionsFailOnProtoErrors(t *testing.T, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s", d.Summary, d.Detail)
		}
	}
}

func blueprintPermissionsHasJSONKey(t *testing.T, body, key string) bool {
	t.Helper()
	var decoded struct {
		Entities map[string]json.RawMessage `json:"entities"`
	}
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decoding %q: %v", body, err)
	}
	_, ok := decoded.Entities[key]
	return ok
}

// blueprintPermissionsMinimalConfig is a configuration with only the required top-level attributes: every
// optional attribute is null, as Terraform sends it.
func blueprintPermissionsMinimalConfig(t *testing.T, ctx context.Context, identifier string) tfsdk.Config {
	t.Helper()
	nullAssignee := func() *blueprintPermissionsAssigneeModel {
		return &blueprintPermissionsAssigneeModel{
			Users: types.SetNull(types.StringType), Roles: types.SetNull(types.StringType),
			Teams: types.SetNull(types.StringType), OwnedByTeam: types.BoolNull(),
		}
	}
	nullPolicyAssignee := func() *blueprintPermissionsPolicyAssigneeModel {
		return &blueprintPermissionsPolicyAssigneeModel{
			Users: types.SetNull(types.StringType), Roles: types.SetNull(types.StringType),
			Teams: types.SetNull(types.StringType), OwnedByTeam: types.BoolNull(),
			Policy: jsontypes.NewNormalizedNull(),
		}
	}
	model := blueprintPermissionsModel{
		BlueprintIdentifier: types.StringValue(identifier),
		Entities: &blueprintPermissionsEntitiesModel{
			Read:       types.ObjectNull(blueprintPermissionsReadAttrTypes()),
			Register:   nullPolicyAssignee(),
			Unregister: nullPolicyAssignee(),
			Update:     nullPolicyAssignee(),
			UpdateMetadataProperties: &blueprintPermissionsMetadataModel{
				Icon: nullAssignee(), Title: nullAssignee(), Team: nullAssignee(), Identifier: nullAssignee(),
			},
		},
	}
	schema := blueprintPermissionsResourceSchema()
	state := tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}
	if diags := state.Set(ctx, &model); diags.HasError() {
		t.Fatalf("building the config: %v", diags)
	}
	return tfsdk.Config{Schema: schema, Raw: state.Raw}
}

// blueprintPermissionsProtoPlan runs the real PlanResourceChange RPC for a create and returns the planned state.
func blueprintPermissionsProtoPlan(t *testing.T, ctx context.Context, server tfprotov6.ProviderServer, config tfsdk.Config) tfsdk.Plan {
	t.Helper()
	typ := config.Schema.Type().TerraformType(ctx)
	resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint_permissions",
		PriorState:       blueprintPermissionsDynamic(t, typ, tftypes.NewValue(typ, nil)),
		ProposedNewState: blueprintPermissionsDynamic(t, typ, config.Raw),
		Config:           blueprintPermissionsDynamic(t, typ, config.Raw),
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	blueprintPermissionsFailOnProtoErrors(t, resp.Diagnostics)
	planned, err := resp.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatalf("unmarshal planned state: %v", err)
	}
	return tfsdk.Plan{Schema: config.Schema, Raw: planned}
}
