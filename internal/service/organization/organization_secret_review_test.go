// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func organizationSecretProtocolServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	return providerserver.NewProtocol6(framework.New("test")())()
}

func organizationSecretDynamic(t *testing.T, typ tftypes.Type, v tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	d, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		t.Fatalf("encoding value: %v", err)
	}
	return &d
}

func organizationSecretProtocolErrors(diags []*tfprotov6.Diagnostic) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d)
		}
	}
	return out
}

func organizationSecretPlan(t *testing.T, server tfprotov6.ProviderServer, prior, proposed, config tftypes.Value) *tfprotov6.PlanResourceChangeResponse {
	t.Helper()
	typ := organizationSecretObjectType()
	resp, err := server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_organization_secret",
		PriorState:       organizationSecretDynamic(t, typ, prior),
		ProposedNewState: organizationSecretDynamic(t, typ, proposed),
		Config:           organizationSecretDynamic(t, typ, config),
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	return resp
}

func organizationSecretJSONBody(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("body %q is not a JSON object: %v", body, err)
	}
	return out
}

// Create, Read and import must produce the same state for the same Port object. The server answers POST with the
// recorded {"ok":true} (no 2xx body is declared) and GET with the recorded secret.
func TestReviewOrganizationSecret_CreateReadParity(t *testing.T) {
	c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if r.Method == http.MethodPost {
			writeOrganizationSecretJSON(w, 200, `{"ok":true}`)
			return
		}
		writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("parity", osStr("parity description")))
	})
	ctx := context.Background()

	create := organizationSecretCreate(t, c,
		organizationSecretFields{Name: "parity", Description: osStr("parity description"), Version: osInt(1), Unknown: true},
		organizationSecretFields{Name: "parity", Description: osStr("parity description"), Version: osInt(1), Value: osStr("v")})
	if create.Diagnostics.HasError() {
		t.Fatal(organizationSecretDiagText(create.Diagnostics))
	}
	createState := organizationSecretModelOf(t, create.State)

	read := &resource.ReadResponse{State: create.State, Identity: organizationSecretNewIdentity()}
	(&organizationSecretResource{client: c}).Read(ctx, resource.ReadRequest{State: create.State}, read)
	if read.Diagnostics.HasError() {
		t.Fatal(organizationSecretDiagText(read.Diagnostics))
	}
	readState := organizationSecretModelOf(t, read.State)

	imp := &resource.ImportStateResponse{State: organizationSecretState(organizationSecretNullObject()), Identity: organizationSecretNewIdentity()}
	(&organizationSecretResource{client: c}).ImportState(ctx, resource.ImportStateRequest{ID: "parity"}, imp)
	if imp.Diagnostics.HasError() {
		t.Fatal(organizationSecretDiagText(imp.Diagnostics))
	}
	afterImport := &resource.ReadResponse{State: imp.State, Identity: organizationSecretNewIdentity()}
	(&organizationSecretResource{client: c}).Read(ctx, resource.ReadRequest{State: imp.State}, afterImport)
	if afterImport.Diagnostics.HasError() {
		t.Fatal(organizationSecretDiagText(afterImport.Diagnostics))
	}
	importState := organizationSecretModelOf(t, afterImport.State)

	// secret_value_wo and secret_value_wo_version are excepted: Port never returns them, so an imported object
	// carries null for both until the configuration sends them.
	for name, got := range map[string]organizationSecretResourceModel{"read": readState, "import+read": importState} {
		if !createState.SecretName.Equal(got.SecretName) || !createState.Description.Equal(got.Description) ||
			!createState.CreatedAt.Equal(got.CreatedAt) || !createState.UpdatedAt.Equal(got.UpdatedAt) {
			t.Fatalf("create state %+v != %s state %+v", createState, name, got)
		}
	}
	if !createState.SecretValueWO.IsNull() || !importState.SecretValueWO.IsNull() || !importState.SecretValueWOVersion.IsNull() {
		t.Fatalf("write-only value and counter must stay null after import: %+v", importState)
	}
}

func TestReviewOrganizationSecret_EmptyServerValues(t *testing.T) {
	for name, body := range map[string]string{
		"empty description":  `{"ok":true,"secret":{"secretName":"empty","description":"","createdAt":"","updatedAt":""}}`,
		"null description":   `{"ok":true,"secret":{"secretName":"empty","description":null,"createdAt":null,"updatedAt":null}}`,
		"absent description": `{"ok":true,"secret":{"secretName":"empty"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
				writeOrganizationSecretJSON(w, 200, body)
			})
			resp := organizationSecretRead(t, c, organizationSecretFields{Name: "empty", Description: osStr("old")})
			if resp.Diagnostics.HasError() {
				t.Fatal(organizationSecretDiagText(resp.Diagnostics))
			}
			m := organizationSecretModelOf(t, resp.State)
			if !m.Description.IsNull() || !m.CreatedAt.IsNull() || !m.UpdatedAt.IsNull() {
				t.Fatalf("state = %+v, want null description and timestamps (never \"\" or \"null\")", m)
			}
		})
	}
}

// updated_at changes on every write and has no plan modifier, so a planned update leaves it unknown; created_at is
// the only attribute that keeps its prior value. No attribute stores a value that depends on another object.
func TestReviewOrganizationSecret_VolatileValues(t *testing.T) {
	s := organizationSecretResourceSchema()
	if mods := s.Attributes["updated_at"].(rschema.StringAttribute).PlanModifiers; len(mods) != 0 {
		t.Fatalf("updated_at must have no plan modifier, got %d", len(mods))
	}
	if mods := s.Attributes["created_at"].(rschema.StringAttribute).PlanModifiers; len(mods) != 1 {
		t.Fatalf("created_at must carry only UseStateForUnknown, got %d modifiers", len(mods))
	}
	server := organizationSecretProtocolServer(t)
	created, updated := "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"
	prior := organizationSecretFields{Name: "volatile", Description: osStr("a"), Version: osInt(1), CreatedAt: &created, UpdatedAt: &updated}
	config := organizationSecretFields{Name: "volatile", Description: osStr("b"), Version: osInt(1)}
	proposed := organizationSecretFields{Name: "volatile", Description: osStr("b"), Version: osInt(1), CreatedAt: &created, UpdatedAt: &updated}

	resp := organizationSecretPlan(t, server, prior.value(), proposed.value(), config.value())
	if errs := organizationSecretProtocolErrors(resp.Diagnostics); len(errs) != 0 {
		t.Fatalf("plan errors: %+v", errs[0])
	}
	planned, err := resp.PlannedState.Unmarshal(organizationSecretObjectType())
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := planned.As(&attrs); err != nil {
		t.Fatal(err)
	}
	if attrs["updated_at"].IsKnown() {
		t.Fatal("updated_at must be unknown in a planned update (it changes on every write)")
	}
	var got string
	if err := attrs["created_at"].As(&got); err != nil || got != created {
		t.Fatalf("created_at must keep its prior value in a planned update, got %v (%v)", attrs["created_at"], err)
	}
	if len(s.Attributes) != 6 {
		t.Fatalf("the schema must hold exactly the six PRD attributes, got %d", len(s.Attributes))
	}
}

func TestReviewOrganizationSecret_NotFound(t *testing.T) {
	c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		writeOrganizationSecretJSON(w, 404, `{"ok":false,"error":"not_found"}`)
	})
	prior := organizationSecretFields{Name: "gone", Version: osInt(1), CreatedAt: osStr("2026-01-01T00:00:00Z"), UpdatedAt: osStr("2026-01-02T00:00:00Z")}

	read := organizationSecretRead(t, c, prior)
	if read.Diagnostics.HasError() || read.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("diagnostics = %s", organizationSecretDiagText(read.Diagnostics))
	}
	if text := organizationSecretDiagText(read.Diagnostics); !strings.Contains(text, "port_organization_secret") || !strings.Contains(text, "gone") {
		t.Fatalf("the warning must name the resource and secret: %s", text)
	}
	if !read.State.Raw.IsNull() {
		t.Fatal("Read on 404 must remove the resource from state")
	}
	if id := organizationSecretIdentityOf(t, read.Identity); id.SecretName.ValueString() != "gone" {
		t.Fatalf("identity must be set from the prior state before removal, got %+v", id)
	}

	del := &resource.DeleteResponse{State: organizationSecretState(prior.value())}
	(&organizationSecretResource{client: c}).Delete(context.Background(), resource.DeleteRequest{State: organizationSecretState(prior.value())}, del)
	if del.Diagnostics.HasError() {
		t.Fatalf("Delete on 404 must succeed: %s", organizationSecretDiagText(del.Diagnostics))
	}
	if del.State.Raw.IsNull() {
		t.Fatal("Delete must not remove state itself; the framework does")
	}
}

func TestReviewOrganizationSecret_WriteBody(t *testing.T) {
	c, rec := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if r.Method == http.MethodGet {
			writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("body", nil))
			return
		}
		writeOrganizationSecretJSON(w, 200, `{"ok":true}`)
	})
	prior := organizationSecretFields{Name: "body", Description: osStr("a"), Version: osInt(1), CreatedAt: osStr("2026-01-01T00:00:00Z"), UpdatedAt: osStr("2026-01-02T00:00:00Z")}

	// Create: POST {secretName, secretValue}, no query, then a GET; never an upsert.
	organizationSecretCreate(t, c, organizationSecretFields{Name: "body", Unknown: true}, organizationSecretFields{Name: "body", Value: osStr("v1")})
	calls := rec.all()
	if len(calls) != 2 || calls[0].Method != "POST" || calls[1].Method != "GET" || calls[0].Query != "" {
		t.Fatalf("create calls = %+v", calls)
	}
	if b := organizationSecretJSONBody(t, calls[0].Body); len(b) != 2 || b["secretName"] != "body" || b["secretValue"] != "v1" {
		t.Fatalf("create body = %v", b)
	}

	// Create with a description adds only that key.
	rec.mu.Lock()
	rec.calls = nil
	rec.mu.Unlock()
	organizationSecretCreate(t, c, organizationSecretFields{Name: "body", Description: osStr("d"), Unknown: true}, organizationSecretFields{Name: "body", Description: osStr("d"), Value: osStr("v1")})
	if b := organizationSecretJSONBody(t, rec.all()[0].Body); len(b) != 3 || b["description"] != "d" {
		t.Fatalf("create body with description = %v", b)
	}

	// Description-only update: one PATCH {description}, no secretValue, written before the read-back.
	rec.mu.Lock()
	rec.calls = nil
	rec.mu.Unlock()
	organizationSecretUpdate(t, c,
		organizationSecretFields{Name: "body", Description: osStr("b"), Version: osInt(1), CreatedAt: osStr("2026-01-01T00:00:00Z"), Unknown: false},
		prior, organizationSecretFields{Name: "body", Description: osStr("b"), Version: osInt(1), Value: osStr("ignored-without-counter-bump")})
	calls = rec.all()
	if len(calls) != 2 || calls[0].Method != "PATCH" || calls[1].Method != "GET" {
		t.Fatalf("description update calls = %+v", calls)
	}
	if b := organizationSecretJSONBody(t, calls[0].Body); len(b) != 1 || b["description"] != "b" {
		t.Fatalf("description update body = %v", b)
	}

	// Counter bump: one PATCH {secretValue} with the configured value.
	rec.mu.Lock()
	rec.calls = nil
	rec.mu.Unlock()
	organizationSecretUpdate(t, c,
		organizationSecretFields{Name: "body", Description: osStr("a"), Version: osInt(2), Unknown: true},
		prior, organizationSecretFields{Name: "body", Description: osStr("a"), Version: osInt(2), Value: osStr("v2")})
	calls = rec.all()
	if len(calls) != 2 || calls[0].Method != "PATCH" {
		t.Fatalf("counter bump calls = %+v", calls)
	}
	if b := organizationSecretJSONBody(t, calls[0].Body); len(b) != 1 || b["secretValue"] != "v2" {
		t.Fatalf("counter bump body = %v", b)
	}
	for _, call := range calls {
		if call.Method == "PUT" || call.Query != "" {
			t.Fatalf("never PUT and never a query string: %+v", call)
		}
	}

	// ImportOwnership does not apply: the resource owns the whole secret object, so there is no shared key
	// to preserve and no probe seed is needed.
	t.Log("ImportOwnership: N/A, the whole organization secret object is owned by this resource")
}

func TestReviewOrganizationSecret_MinimalConfig(t *testing.T) {
	server := organizationSecretProtocolServer(t)
	ctx := context.Background()
	typ := organizationSecretObjectType()
	minimal := organizationSecretFields{Name: "minimal", Value: osStr("v")}.value()
	null := organizationSecretNullObject()

	valid, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_organization_secret", Config: organizationSecretDynamic(t, typ, minimal), ClientCapabilities: &tfprotov6.ValidateResourceConfigClientCapabilities{WriteOnlyAttributesAllowed: true}})
	if err != nil || len(valid.Diagnostics) != 0 {
		t.Fatalf("ValidateResourceConfig: %v %v", err, organizationSecretProtocolErrorText(valid.Diagnostics))
	}
	plan := organizationSecretPlan(t, server, null, minimal, minimal)
	if errs := organizationSecretProtocolErrors(plan.Diagnostics); len(errs) != 0 {
		t.Fatalf("PlanResourceChange: %s: %s", errs[0].Summary, errs[0].Detail)
	}
	plannedRaw, err := plan.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	var model organizationSecretResourceModel
	if diags := (tfsdk.Plan{Schema: organizationSecretResourceSchema(), Raw: plannedRaw}).Get(ctx, &model); diags.HasError() {
		t.Fatalf("the planned state must convert with req.Plan.Get: %v", diags)
	}
	if model.SecretName.ValueString() != "minimal" || !model.SecretValueWO.IsNull() {
		t.Fatalf("model = %+v", model)
	}

	// Without a value the configuration validates, and the plan fails on secret_value_wo.
	noValue := organizationSecretFields{Name: "minimal"}.value()
	if valid, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_organization_secret", Config: organizationSecretDynamic(t, typ, noValue), ClientCapabilities: &tfprotov6.ValidateResourceConfigClientCapabilities{WriteOnlyAttributesAllowed: true}}); err != nil || len(valid.Diagnostics) != 0 {
		t.Fatalf("a name alone must validate: %v %+v", err, valid.Diagnostics)
	}
	failed := organizationSecretPlan(t, server, null, noValue, noValue)
	errs := organizationSecretProtocolErrors(failed.Diagnostics)
	if len(errs) != 1 || errs[0].Attribute == nil || !strings.Contains(errs[0].Attribute.String(), "secret_value_wo") {
		t.Fatalf("plan without a value must fail on secret_value_wo: %+v", failed.Diagnostics)
	}

	// Data source: the name alone validates and converts.
	ds := organizationSecretDataSourceSchema()
	dsType := ds.Type().TerraformType(ctx).(tftypes.Object)
	dsConfig := tftypes.NewValue(dsType, map[string]tftypes.Value{
		"secret_name": tftypes.NewValue(tftypes.String, "minimal"),
		"description": tftypes.NewValue(tftypes.String, nil),
		"created_at":  tftypes.NewValue(tftypes.String, nil),
		"updated_at":  tftypes.NewValue(tftypes.String, nil),
	})
	dsValid, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_organization_secret", Config: organizationSecretDynamic(t, dsType, dsConfig)})
	if err != nil || len(dsValid.Diagnostics) != 0 {
		t.Fatalf("ValidateDataResourceConfig: %v %+v", err, dsValid.Diagnostics)
	}
	var dsModel organizationSecretReadModel
	if diags := (tfsdk.Config{Schema: ds, Raw: dsConfig}).Get(ctx, &dsModel); diags.HasError() || dsModel.SecretName.ValueString() != "minimal" {
		t.Fatalf("data source config must convert: %v %+v", diags, dsModel)
	}
}

func organizationSecretProtocolErrorText(diags []*tfprotov6.Diagnostic) string {
	var out []string
	for _, d := range diags {
		out = append(out, d.Summary+": "+d.Detail)
	}
	return strings.Join(out, "; ")
}
