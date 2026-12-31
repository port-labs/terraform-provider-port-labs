// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// mcpServerProbePlan is the plan for creating mcpServerFullEntity: configured values are known, the
// values Port assigns are unknown.
func mcpServerProbePlan(t *testing.T) mcpServerModel {
	t.Helper()
	plan := mcpServerStateModel(t, mcpServerFullEntity())
	plan.CreatedAt = mcpServerMinimalPlan("x", "y").CreatedAt
	plan.UpdatedAt = mcpServerMinimalPlan("x", "y").UpdatedAt
	plan.CreatedBy = types.StringUnknown()
	plan.UpdatedBy = types.StringUnknown()
	return plan
}

// mcpServerProbeConfigValue builds a config object for a schema type: every attribute null except the given ones.
func mcpServerProbeConfigValue(t *testing.T, typ tftypes.Type, values map[string]string) tftypes.Value {
	t.Helper()
	obj, ok := typ.(tftypes.Object)
	if !ok {
		t.Fatalf("schema type %T is not an object", typ)
	}
	attrs := map[string]tftypes.Value{}
	for name, attrType := range obj.AttributeTypes {
		if v, set := values[name]; set {
			attrs[name] = tftypes.NewValue(attrType, v)
		} else {
			attrs[name] = tftypes.NewValue(attrType, nil)
		}
	}
	return tftypes.NewValue(typ, attrs)
}

func mcpServerProbeServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	// The provider reads ambient credentials when configured.
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func mcpServerProbeErrors(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return out
}

// TestReviewMcpServer_CreateReadParity: the state written by the real Create equals the state of the real
// Read and of ImportState followed by Read, with different create and get response shapes.
func TestReviewMcpServer_CreateReadParity(t *testing.T) {
	created := strings.Replace(mcpServerEntityBody(mcpServerFullEntity()), "\"team\":[\"platform\"]", "\"team\":\"platform\"", 1)
	fetched := strings.Replace(mcpServerEntityBody(mcpServerFullEntity()), "\"identifier\":\"example\",",
		"\"identifier\":\"example\",\"blueprint\":\"_mcp_server\",\"relations\":{},", 1)
	if created == fetched {
		t.Fatal("the fixtures must differ")
	}

	c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mcpServerWriteJSON(w, http.StatusCreated, created)
			return
		}
		mcpServerWriteJSON(w, http.StatusOK, fetched)
	})
	r := &mcpServerResource{client: c}

	createResp := mcpServerRunCreate(t, r, mcpServerProbePlan(t))
	if createResp.Diagnostics.HasError() {
		t.Fatal(createResp.Diagnostics)
	}

	readResp := mcpServerRunRead(t, r, createResp.State, createResp.Identity)
	if readResp.Diagnostics.HasError() {
		t.Fatal(readResp.Diagnostics)
	}
	if !createResp.State.Raw.Equal(readResp.State.Raw) {
		t.Errorf("Create state != Read state:\n%s\n%s", createResp.State.Raw, readResp.State.Raw)
	}

	importResp := mcpServerRunImport(r, "example", nil)
	if importResp.Diagnostics.HasError() {
		t.Fatal(importResp.Diagnostics)
	}
	importRead := mcpServerRunRead(t, r, importResp.State, importResp.Identity)
	if importRead.Diagnostics.HasError() {
		t.Fatal(importRead.Diagnostics)
	}
	if !createResp.State.Raw.Equal(importRead.State.Raw) {
		t.Errorf("Create state != ImportState+Read state:\n%s\n%s", createResp.State.Raw, importRead.State.Raw)
	}

	got := mcpServerStateOf(t, createResp.State)
	if got.Teams.IsNull() || len(got.Teams.Elements()) != 1 || got.OAuthConfig == nil || got.AllowedTools.IsNull() || got.CreatedAt.IsNull() {
		t.Errorf("teams, allowed_tools, oauth_config and timestamps must be in state: %+v", got)
	}
}

// TestReviewMcpServer_EmptyServerValues: {}, [], null and "" values Port adds give null state, except
// allowed_tools, which is an empty set by decision D9.
func TestReviewMcpServer_EmptyServerValues(t *testing.T) {
	raw := "{\"ok\":true,\"entity\":{\"identifier\":\"example\",\"title\":\"\",\"icon\":null,\"team\":[],\"properties\":{\"url\":\"https://x.example.com/mcp\",\"description\":\"\",\"allowed_tools\":[],\"exposed\":null,\"headers\":{},\"oauth_config\":{\"scope\":\"\",\"client_id\":null}},\"createdAt\":\"2026-12-01T10:00:00.000Z\",\"updatedAt\":\"2026-12-01T10:00:00.000Z\",\"createdBy\":\"a@example.com\",\"updatedBy\":\"a@example.com\"}}"
	c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		mcpServerWriteJSON(w, http.StatusOK, raw)
	})
	prior := mcpServerStateModel(t, mcpServerFullEntity())
	resp := mcpServerRunRead(t, &mcpServerResource{client: c}, mcpServerTestState(t, &prior), mcpServerTestIdentity(t, "example"))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	got := mcpServerStateOf(t, resp.State)

	nulls := map[string]bool{
		"title": got.Title.IsNull(), "icon": got.Icon.IsNull(), "teams": got.Teams.IsNull(), "description": got.Description.IsNull(),
		"exposed": got.Exposed.IsNull(), "headers": got.Headers.IsNull(), "oauth_config": got.OAuthConfig == nil,
	}
	for name, isNull := range nulls {
		if !isNull {
			t.Errorf("%s must be null for an empty server value", name)
		}
	}
	if got.AllowedTools.IsNull() || got.AllowedTools.IsUnknown() || len(got.AllowedTools.Elements()) != 0 {
		t.Errorf("allowed_tools = %s, want a known empty set", got.AllowedTools)
	}
	text := resp.State.Raw.String()
	for _, bad := range []string{"\"{}\"", "\"[]\"", "\"null\""} {
		if strings.Contains(text, bad) {
			t.Errorf("state contains the string %s: %s", bad, text)
		}
	}
}

// TestReviewMcpServer_VolatileValues: Port changes updated_at and updated_by on every write, so the update
// plan marks them unknown; created_* and the identifier keep state. Nothing here depends on other objects.
func TestReviewMcpServer_VolatileValues(t *testing.T) {
	ctx := context.Background()
	server := mcpServerProbeServer(t)

	prior := mcpServerStateModel(t, mcpServerFullEntity())
	proposed := prior
	proposed.URL = types.StringValue("https://other.example.com/mcp")

	config := proposed
	config.AllowedTools = types.SetNull(types.StringType)
	config.Exposed = types.BoolNull()
	config.CreatedAt, config.UpdatedAt = timetypes.NewRFC3339Null(), timetypes.NewRFC3339Null()
	config.CreatedBy, config.UpdatedBy = types.StringNull(), types.StringNull()
	oauth := *prior.OAuthConfig
	oauth.GrantType = types.StringNull()
	config.OAuthConfig = &oauth

	priorRaw := mcpServerTestState(t, &prior).Raw
	typ := priorRaw.Type()
	dv := func(m *mcpServerModel) *tfprotov6.DynamicValue {
		v, err := tfprotov6.NewDynamicValue(typ, mcpServerTestState(t, m).Raw)
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	priorDV, err := tfprotov6.NewDynamicValue(typ, priorRaw)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: "port_mcp_server", PriorState: &priorDV, ProposedNewState: dv(&proposed), Config: dv(&config),
	})
	if err != nil {
		t.Fatal(err)
	}
	if errs := mcpServerProbeErrors(resp.Diagnostics); len(errs) != 0 {
		t.Fatalf("plan errors: %v", errs)
	}
	plannedRaw, err := resp.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	plan := tfsdk.Plan{Schema: mcpServerResourceSchema(ctx), Raw: plannedRaw}
	var planned mcpServerModel
	if diags := plan.Get(ctx, &planned); diags.HasError() {
		t.Fatal(diags)
	}

	if !planned.UpdatedAt.IsUnknown() || !planned.UpdatedBy.IsUnknown() {
		t.Errorf("updated_at and updated_by must be unknown in an update plan, got %s and %s", planned.UpdatedAt, planned.UpdatedBy)
	}
	if !planned.CreatedAt.Equal(prior.CreatedAt) || !planned.CreatedBy.Equal(prior.CreatedBy) || !planned.Identifier.Equal(prior.Identifier) {
		t.Errorf("created_at, created_by and identifier must keep state, got %s %s %s", planned.CreatedAt, planned.CreatedBy, planned.Identifier)
	}
	if !planned.URL.Equal(proposed.URL) {
		t.Errorf("url = %s, want the configured value", planned.URL)
	}
}

// TestReviewMcpServer_NotFound: Read on 404 sets the identity from prior state, removes the state and warns
// naming the identifier; Delete on 404 succeeds and never removes the resource from state.
func TestReviewMcpServer_NotFound(t *testing.T) {
	c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		mcpServerWriteJSON(w, http.StatusNotFound, mcpServerErrorBody("entity not found"))
	})
	r := &mcpServerResource{client: c}
	prior := mcpServerStateModel(t, mcpServerFullEntity())

	read := mcpServerRunRead(t, r, mcpServerTestState(t, &prior), mcpServerEmptyIdentity())
	if read.Diagnostics.HasError() {
		t.Fatalf("Read on 404 must not fail: %v", read.Diagnostics)
	}
	var warning *diag.Diagnostic
	for _, d := range read.Diagnostics {
		if d.Severity() == diag.SeverityWarning {
			warning = &d
		}
	}
	if warning == nil || !strings.Contains((*warning).Detail(), "example") {
		t.Errorf("want a warning naming the identifier, got %v", read.Diagnostics)
	}
	if !read.State.Raw.IsNull() {
		t.Error("Read on 404 must remove the resource from state")
	}
	if got := mcpServerIdentityOf(t, read.Identity); got != "example" {
		t.Errorf("identity = %q, want it set from prior state before removal", got)
	}

	del := mcpServerRunDelete(t, r, prior)
	if del.Diagnostics.HasError() {
		t.Errorf("Delete on 404 must succeed: %v", del.Diagnostics)
	}
	if del.State.Raw.IsNull() {
		t.Error("Delete must never remove the resource from state itself")
	}
}

// TestReviewMcpServer_WriteBody: create never upserts, every request stays under the _mcp_server entities
// path, update is one PATCH of the changed fields, nothing is PUT and delete never cascades.
func TestReviewMcpServer_WriteBody(t *testing.T) {
	changed := mcpServerFullEntity()
	changed.Properties.Description = mcpServerPtr("A changed description")
	c, rec := newMcpServerTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			mcpServerWriteJSON(w, http.StatusCreated, mcpServerEntityBody(mcpServerFullEntity()))
		case http.MethodPatch:
			mcpServerWriteJSON(w, http.StatusOK, mcpServerEntityBody(changed))
		default:
			mcpServerWriteJSON(w, http.StatusOK, "{\"ok\":true}")
		}
	})
	r := &mcpServerResource{client: c}

	createResp := mcpServerRunCreate(t, r, mcpServerProbePlan(t))
	if createResp.Diagnostics.HasError() {
		t.Fatal(createResp.Diagnostics)
	}
	state := mcpServerStateOf(t, createResp.State)

	plan := state
	plan.UpdatedAt = mcpServerMinimalPlan("x", "y").UpdatedAt
	plan.UpdatedBy = types.StringUnknown()
	plan.Description = types.StringValue("A changed description")
	updateResp := mcpServerRunUpdate(t, r, plan, state)
	if updateResp.Diagnostics.HasError() {
		t.Fatal(updateResp.Diagnostics)
	}
	if got := mcpServerStateOf(t, updateResp.State).Description.ValueString(); got != "A changed description" {
		t.Errorf("state description = %q, want the response value", got)
	}

	if del := mcpServerRunDelete(t, r, state); del.Diagnostics.HasError() {
		t.Fatal(del.Diagnostics)
	}

	seen := rec.all()
	wantMethods := []string{http.MethodPost, http.MethodPatch, http.MethodDelete}
	if len(seen) != len(wantMethods) {
		t.Fatalf("requests = %+v, want exactly POST, PATCH, DELETE", seen)
	}
	for i, s := range seen {
		if s.Method != wantMethods[i] {
			t.Errorf("request %d is %s, want %s", i, s.Method, wantMethods[i])
		}
		if !strings.HasPrefix(s.Path, "/v1/blueprints/_mcp_server/entities") {
			t.Errorf("request %d path %s is outside the _mcp_server entities", i, s.Path)
		}
		if s.Method == http.MethodPut {
			t.Errorf("request %d is a PUT", i)
		}
	}
	if seen[0].Query != "upsert=false" {
		t.Errorf("create query = %q, want upsert=false", seen[0].Query)
	}
	if want := "{\"properties\":{\"description\":\"A changed description\"}}"; seen[1].Body != want {
		t.Errorf("update body = %s, want only the changed field %s", seen[1].Body, want)
	}
	if seen[2].Query != "delete_dependents=false" {
		t.Errorf("delete query = %q, want delete_dependents=false", seen[2].Query)
	}
}

// TestReviewMcpServer_MinimalConfig: a config with only the required attributes validates, plans and
// converts, for the resource and the data source.
func TestReviewMcpServer_MinimalConfig(t *testing.T) {
	ctx := context.Background()
	server := mcpServerProbeServer(t)

	resourceType := mcpServerResourceSchema(ctx).Type().TerraformType(ctx)
	config := mcpServerProbeConfigValue(t, resourceType, map[string]string{"identifier": "example", "url": "https://x.example.com/mcp"})
	configDV, err := tfprotov6.NewDynamicValue(resourceType, config)
	if err != nil {
		t.Fatal(err)
	}
	validate, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_mcp_server", Config: &configDV})
	if err != nil {
		t.Fatal(err)
	}
	if errs := mcpServerProbeErrors(validate.Diagnostics); len(errs) != 0 {
		t.Fatalf("ValidateResourceConfig: %v", errs)
	}

	priorDV, err := tfprotov6.NewDynamicValue(resourceType, tftypes.NewValue(resourceType, nil))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: "port_mcp_server", PriorState: &priorDV, ProposedNewState: &configDV, Config: &configDV,
	})
	if err != nil {
		t.Fatal(err)
	}
	if errs := mcpServerProbeErrors(plan.Diagnostics); len(errs) != 0 {
		t.Fatalf("PlanResourceChange: %v", errs)
	}
	plannedRaw, err := plan.PlannedState.Unmarshal(resourceType)
	if err != nil {
		t.Fatal(err)
	}
	var planned mcpServerModel
	if diags := (tfsdk.Plan{Schema: mcpServerResourceSchema(ctx), Raw: plannedRaw}).Get(ctx, &planned); diags.HasError() {
		t.Fatalf("req.Plan.Get: %v", diags)
	}
	if planned.OAuthConfig != nil || !planned.Headers.IsNull() || !planned.AllowedTools.IsUnknown() || !planned.Exposed.IsUnknown() {
		t.Errorf("planned minimal config: oauth_config=%v headers=%s allowed_tools=%s exposed=%s", planned.OAuthConfig, planned.Headers, planned.AllowedTools, planned.Exposed)
	}

	dsType := mcpServerDataSourceSchema().Type().TerraformType(ctx)
	dsConfig := mcpServerProbeConfigValue(t, dsType, map[string]string{"identifier": "example"})
	dsDV, err := tfprotov6.NewDynamicValue(dsType, dsConfig)
	if err != nil {
		t.Fatal(err)
	}
	dsValidate, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_mcp_server", Config: &dsDV})
	if err != nil {
		t.Fatal(err)
	}
	if errs := mcpServerProbeErrors(dsValidate.Diagnostics); len(errs) != 0 {
		t.Fatalf("ValidateDataResourceConfig: %v", errs)
	}

	// The data source Read converts the minimal config and exposes no credentials.
	c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		mcpServerWriteJSON(w, http.StatusOK, mcpServerEntityBody(mcpServerFullEntity()))
	})
	ds := &mcpServerDataSource{client: c}
	readResp := &datasource.ReadResponse{State: tfsdk.State{Schema: mcpServerDataSourceSchema(), Raw: tftypes.NewValue(dsType, nil)}}
	ds.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: mcpServerDataSourceSchema(), Raw: dsConfig}}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("data source Read: %v", readResp.Diagnostics)
	}
	var got mcpServerDataSourceModel
	if diags := readResp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.OAuthConfig == nil || got.OAuthConfig.GrantType.ValueString() != "authorization_code" || got.URL.IsNull() {
		t.Errorf("data source state = %+v", got)
	}
	if strings.Contains(readResp.State.Raw.String(), mcpServerTestSecretRef) {
		t.Error("the data source must not expose header or OAuth credential values")
	}
}
