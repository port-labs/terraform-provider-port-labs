// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const blueprintPermissionsReviewGetBody = `{"ok":true,"permissions":{"entities":{
  "read":{"users":[],"teams":[],"roles":["Admin","Member"],"ownedByTeam":false},
  "register":{"users":[],"teams":[],"roles":["Member"],"ownedByTeam":false},
  "unregister":{"users":[],"teams":[],"roles":["Admin"],"ownedByTeam":false},
  "update":{"users":[],"teams":[],"roles":["Member"],"ownedByTeam":false},
  "updateProperties":{
    "$icon":{"users":[],"teams":[],"roles":["Admin"],"ownedByTeam":false},
    "$title":{"users":[],"teams":[],"roles":["Admin"],"ownedByTeam":false},
    "$team":{"users":[],"teams":[],"roles":["Admin"],"ownedByTeam":false},
    "$identifier":{"users":[],"teams":[],"roles":["Admin"],"ownedByTeam":false},
    "example_property":{"users":[],"teams":[],"roles":["Member"],"ownedByTeam":false}},
  "updateRelations":{}}}}`

type blueprintPermissionsRecordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type blueprintPermissionsRecorder struct {
	mu       sync.Mutex
	requests []blueprintPermissionsRecordedRequest
}

func (r *blueprintPermissionsRecorder) all() []blueprintPermissionsRecordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]blueprintPermissionsRecordedRequest(nil), r.requests...)
}

func blueprintPermissionsTestServer(t *testing.T, getBody string, getStatus int) (*portclient.Client, *blueprintPermissionsRecorder) {
	t.Helper()
	recorder := &blueprintPermissionsRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		recorder.mu.Lock()
		recorder.requests = append(recorder.requests, blueprintPermissionsRecordedRequest{
			Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(raw),
		})
		recorder.mu.Unlock()
		switch r.Method {
		case http.MethodPatch:
			_, _ = w.Write([]byte(`{"ok":true}`))
		case http.MethodGet:
			w.WriteHeader(getStatus)
			_, _ = w.Write([]byte(getBody))
		default:
			http.Error(w, "unexpected method "+r.Method, http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "id", "secret", "static-token"), recorder
}

func blueprintPermissionsNullState(ctx context.Context) tfsdk.State {
	schema := blueprintPermissionsResourceSchema()
	return tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}
}

func blueprintPermissionsNullIdentity(ctx context.Context) *tfsdk.ResourceIdentity {
	var resp resource.IdentitySchemaResponse
	(&blueprintPermissionsResource{}).IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &resp)
	return &tfsdk.ResourceIdentity{Schema: resp.IdentitySchema, Raw: tftypes.NewValue(resp.IdentitySchema.Type().TerraformType(ctx), nil)}
}

func blueprintPermissionsTestPlan(t *testing.T, ctx context.Context, model blueprintPermissionsModel) tfsdk.Plan {
	t.Helper()
	schema := blueprintPermissionsResourceSchema()
	plan := tfsdk.Plan{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}
	if diags := plan.Set(ctx, &model); diags.HasError() {
		t.Fatalf("building the plan: %v", diags)
	}
	return plan
}

func blueprintPermissionsPolicyAssigneeFixture(roles ...string) *blueprintPermissionsPolicyAssigneeModel {
	return &blueprintPermissionsPolicyAssigneeModel{
		Users: blueprintPermissionsStringSet(nil), Roles: blueprintPermissionsStringSet(roles),
		Teams: blueprintPermissionsStringSet(nil), OwnedByTeam: types.BoolValue(false),
		Policy: jsontypes.NewNormalizedNull(),
	}
}

func blueprintPermissionsAssigneeFixture(roles ...string) *blueprintPermissionsAssigneeModel {
	return &blueprintPermissionsAssigneeModel{
		Users: blueprintPermissionsStringSet(nil), Roles: blueprintPermissionsStringSet(roles),
		Teams: blueprintPermissionsStringSet(nil), OwnedByTeam: types.BoolValue(false),
	}
}

// blueprintPermissionsReviewPlanModel is what Terraform hands to Create for the recorded GET body: read is
// unknown because it is Optional + Computed and not configured.
func blueprintPermissionsReviewPlanModel(identifier string) blueprintPermissionsModel {
	return blueprintPermissionsModel{
		BlueprintIdentifier: types.StringValue(identifier),
		Entities: &blueprintPermissionsEntitiesModel{
			Read:       types.ObjectUnknown(blueprintPermissionsReadAttrTypes()),
			Register:   blueprintPermissionsPolicyAssigneeFixture("Member"),
			Unregister: blueprintPermissionsPolicyAssigneeFixture("Admin"),
			Update:     blueprintPermissionsPolicyAssigneeFixture("Member"),
			UpdateMetadataProperties: &blueprintPermissionsMetadataModel{
				Icon: blueprintPermissionsAssigneeFixture("Admin"), Title: blueprintPermissionsAssigneeFixture("Admin"),
				Team: blueprintPermissionsAssigneeFixture("Admin"), Identifier: blueprintPermissionsAssigneeFixture("Admin"),
			},
			UpdateProperties: map[string]blueprintPermissionsAssigneeModel{"example_property": *blueprintPermissionsAssigneeFixture("Member")},
		},
	}
}

func blueprintPermissionsRunCreate(t *testing.T, ctx context.Context, r *blueprintPermissionsResource, model blueprintPermissionsModel) *resource.CreateResponse {
	t.Helper()
	resp := &resource.CreateResponse{State: blueprintPermissionsNullState(ctx), Identity: blueprintPermissionsNullIdentity(ctx)}
	r.Create(ctx, resource.CreateRequest{Plan: blueprintPermissionsTestPlan(t, ctx, model)}, resp)
	return resp
}

func blueprintPermissionsRunImportAndRead(t *testing.T, ctx context.Context, r *blueprintPermissionsResource, id string) *resource.ReadResponse {
	t.Helper()
	importResp := &resource.ImportStateResponse{State: blueprintPermissionsNullState(ctx), Identity: blueprintPermissionsNullIdentity(ctx)}
	r.ImportState(ctx, resource.ImportStateRequest{ID: id}, importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", importResp.Diagnostics)
	}
	readResp := &resource.ReadResponse{State: importResp.State, Identity: blueprintPermissionsNullIdentity(ctx)}
	r.Read(ctx, resource.ReadRequest{State: importResp.State}, readResp)
	return readResp
}

func TestReviewBlueprintPermissions_CreateReadParity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, _ := blueprintPermissionsTestServer(t, blueprintPermissionsReviewGetBody, http.StatusOK)
	r := &blueprintPermissionsResource{client: c}

	created := blueprintPermissionsRunCreate(t, ctx, r, blueprintPermissionsReviewPlanModel("review-parity"))
	if created.Diagnostics.HasError() {
		t.Fatalf("Create: %v", created.Diagnostics)
	}
	imported := blueprintPermissionsRunImportAndRead(t, ctx, r, "review-parity")
	if imported.Diagnostics.HasError() {
		t.Fatalf("Read after import: %v", imported.Diagnostics)
	}

	if !created.State.Raw.Equal(imported.State.Raw) {
		t.Fatalf("state from Create differs from state from Read after Import:\ncreate: %s\nread:   %s", created.State.Raw, imported.State.Raw)
	}

	var createdIdentity, importedIdentity blueprintPermissionsIdentityModel
	created.Diagnostics.Append(created.Identity.Get(ctx, &createdIdentity)...)
	imported.Diagnostics.Append(imported.Identity.Get(ctx, &importedIdentity)...)
	if created.Diagnostics.HasError() || createdIdentity != importedIdentity || createdIdentity.BlueprintIdentifier.ValueString() != "review-parity" {
		t.Fatalf("identity differs: create=%+v read=%+v diags=%v", createdIdentity, importedIdentity, created.Diagnostics)
	}

	var state blueprintPermissionsModel
	if diags := created.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("state get: %v", diags)
	}
	if state.Entities.Read.IsNull() || state.Entities.Read.IsUnknown() {
		t.Fatalf("read must hold the value Port returned, got %v", state.Entities.Read)
	}
}

func TestReviewBlueprintPermissions_EmptyServerValues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	body := `{"ok":true,"permissions":{"entities":{
	  "register":{"users":null,"teams":[],"roles":[],"ownedByTeam":null,"policy":{}},
	  "unregister":{"policy":null},
	  "update":{},
	  "updateProperties":{},
	  "updateRelations":null,
	  "readProperties":{}}}}`
	c, _ := blueprintPermissionsTestServer(t, body, http.StatusOK)
	r := &blueprintPermissionsResource{client: c}

	resp := blueprintPermissionsRunImportAndRead(t, ctx, r, "review-empty")
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read: %v", resp.Diagnostics)
	}
	var state blueprintPermissionsModel
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("state get: %v", diags)
	}
	entities := state.Entities
	for name, assignee := range map[string]*blueprintPermissionsPolicyAssigneeModel{
		"register": entities.Register, "unregister": entities.Unregister, "update": entities.Update,
	} {
		if assignee.Users.IsNull() || assignee.Roles.IsNull() || assignee.Teams.IsNull() {
			t.Errorf("%s: null or empty lists must be known empty sets", name)
		}
		if len(assignee.Users.Elements())+len(assignee.Roles.Elements())+len(assignee.Teams.Elements()) != 0 {
			t.Errorf("%s: expected empty sets", name)
		}
		if !assignee.Policy.IsNull() {
			t.Errorf("%s: an empty or null policy must be null, got %q", name, assignee.Policy.ValueString())
		}
		if !assignee.OwnedByTeam.Equal(types.BoolValue(false)) {
			t.Errorf("%s: absent ownedByTeam must be false", name)
		}
	}
	if entities.UpdateProperties != nil || entities.UpdateRelations != nil {
		t.Errorf("empty maps must be null, got %v and %v", entities.UpdateProperties, entities.UpdateRelations)
	}
	if !entities.Read.IsNull() {
		t.Errorf("a read the API does not return must be null, got %v", entities.Read)
	}
}

func TestReviewBlueprintPermissions_VolatileValues(t *testing.T) {
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	ctx := context.Background()
	server := blueprintPermissionsProtoServer(t)

	config := blueprintPermissionsMinimalConfig(t, ctx, "review-volatile")
	planned := blueprintPermissionsProtoPlan(t, ctx, server, config)

	var plan blueprintPermissionsModel
	if diags := planned.Get(ctx, &plan); diags.HasError() {
		t.Fatalf("planned state does not convert: %v", diags)
	}
	if !plan.Entities.Read.IsUnknown() {
		t.Fatalf("an unconfigured read depends on Port and must be unknown in the plan, got %v", plan.Entities.Read)
	}

	c, recorder := blueprintPermissionsTestServer(t, blueprintPermissionsReviewGetBody, http.StatusOK)
	r := &blueprintPermissionsResource{client: c}
	created := blueprintPermissionsRunCreate(t, ctx, r, plan)
	if created.Diagnostics.HasError() {
		t.Fatalf("Create: %v", created.Diagnostics)
	}
	var state blueprintPermissionsModel
	if diags := created.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("state get: %v", diags)
	}
	var read blueprintPermissionsPolicyAssigneeModel
	if diags := state.Entities.Read.As(ctx, &read, basetypes.ObjectAsOptions{}); diags.HasError() {
		t.Fatalf("read does not convert: %v", diags)
	}
	if len(read.Roles.Elements()) != 2 {
		t.Fatalf("state must hold Port's read value, not the plan: %v", read.Roles)
	}
	for _, request := range recorder.all() {
		if request.Method == http.MethodPatch && blueprintPermissionsHasJSONKey(t, request.Body, "read") {
			t.Fatalf("an unconfigured read must not be sent: %s", request.Body)
		}
	}
}

func TestReviewBlueprintPermissions_NotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, recorder := blueprintPermissionsTestServer(t, `{"ok":false,"error":"not_found","message":"blueprint not found"}`, http.StatusNotFound)
	r := &blueprintPermissionsResource{client: c}

	// Read on 404: warning, identity kept from prior state, state removed.
	priorState := blueprintPermissionsNullState(ctx)
	prior := blueprintPermissionsReviewPlanModel("review-gone")
	prior.Entities.Read = types.ObjectNull(blueprintPermissionsReadAttrTypes())
	if diags := priorState.Set(ctx, &prior); diags.HasError() {
		t.Fatalf("prior state: %v", diags)
	}
	readResp := &resource.ReadResponse{State: priorState, Identity: blueprintPermissionsNullIdentity(ctx)}
	r.Read(ctx, resource.ReadRequest{State: priorState}, readResp)
	if readResp.Diagnostics.HasError() || readResp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("expected one warning and no error, got %v", readResp.Diagnostics)
	}
	if !readResp.State.Raw.IsNull() {
		t.Fatalf("state must be removed on 404")
	}
	var identity blueprintPermissionsIdentityModel
	if diags := readResp.Identity.Get(ctx, &identity); diags.HasError() || identity.BlueprintIdentifier.ValueString() != "review-gone" {
		t.Fatalf("identity must be backfilled from prior state before removal, got %+v %v", identity, diags)
	}
	if got := recorder.all(); len(got) != 1 {
		t.Fatalf("Read must not retry a 404, got %d requests", len(got))
	}

	// Delete: no API call, no error, no state removal by the provider.
	before := len(recorder.all())
	deleteResp := &resource.DeleteResponse{State: priorState}
	r.Delete(ctx, resource.DeleteRequest{State: priorState}, deleteResp)
	if deleteResp.Diagnostics.HasError() || deleteResp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("Delete must succeed with a warning, got %v", deleteResp.Diagnostics)
	}
	if len(recorder.all()) != before {
		t.Fatalf("Delete must not call the API")
	}

	// Data source: a missing blueprint is an error.
	dataSource := &blueprintPermissionsDataSource{client: c}
	dsSchema := blueprintPermissionsDataSourceSchema()
	config := tfsdk.Config{Schema: dsSchema, Raw: tftypes.NewValue(dsSchema.Type().TerraformType(ctx), nil)}
	dsConfig := blueprintPermissionsModel{BlueprintIdentifier: types.StringValue("review-gone")}
	configState := tfsdk.State{Schema: dsSchema, Raw: config.Raw}
	if diags := configState.Set(ctx, &dsConfig); diags.HasError() {
		t.Fatalf("data source config: %v", diags)
	}
	dsResp := &datasource.ReadResponse{State: tfsdk.State{Schema: dsSchema, Raw: configState.Raw}}
	dataSource.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: dsSchema, Raw: configState.Raw}}, dsResp)
	if !dsResp.Diagnostics.HasError() {
		t.Fatalf("the data source must error when the blueprint does not exist")
	}
}

func TestReviewBlueprintPermissions_WriteBody(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("unconfigured read", func(t *testing.T) {
		c, recorder := blueprintPermissionsTestServer(t, blueprintPermissionsReviewGetBody, http.StatusOK)
		r := &blueprintPermissionsResource{client: c}
		resp := blueprintPermissionsRunCreate(t, ctx, r, blueprintPermissionsReviewPlanModel("review-body"))
		if resp.Diagnostics.HasError() {
			t.Fatalf("Create: %v", resp.Diagnostics)
		}

		requests := recorder.all()
		if len(requests) != 2 || requests[0].Method != http.MethodPatch || requests[1].Method != http.MethodGet {
			t.Fatalf("expected exactly PATCH then GET, got %+v", requests)
		}
		for _, request := range requests {
			if request.Query != "" || request.Path != "/v1/blueprints/review-body/permissions" {
				t.Fatalf("unexpected request %+v: no upsert or other query parameter is allowed", request)
			}
		}

		var body struct {
			Entities map[string]json.RawMessage `json:"entities"`
		}
		if err := json.Unmarshal([]byte(requests[0].Body), &body); err != nil {
			t.Fatalf("PATCH body: %v", err)
		}
		for _, key := range []string{"register", "unregister", "update", "updateProperties", "updateRelations"} {
			if _, ok := body.Entities[key]; !ok {
				t.Errorf("body is missing %q: %s", key, requests[0].Body)
			}
		}
		for _, key := range []string{"read", "readProperties"} {
			if _, ok := body.Entities[key]; ok {
				t.Errorf("body must not carry %q: %s", key, requests[0].Body)
			}
		}
		var properties map[string]portclient.BlueprintPermissionsAssignee
		if err := json.Unmarshal(body.Entities["updateProperties"], &properties); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"$icon", "$title", "$team", "$identifier", "example_property"} {
			if _, ok := properties[key]; !ok {
				t.Errorf("updateProperties is missing %q: %s", key, body.Entities["updateProperties"])
			}
		}
		if string(body.Entities["updateRelations"]) != "{}" {
			t.Errorf("unset update_relations must be sent as {}, got %s", body.Entities["updateRelations"])
		}
		var register map[string]json.RawMessage
		if err := json.Unmarshal(body.Entities["register"], &register); err != nil {
			t.Fatal(err)
		}
		if string(register["users"]) != "[]" || string(register["teams"]) != "[]" {
			t.Errorf("empty lists must be sent as [], got %s", body.Entities["register"])
		}
	})

	t.Run("configured read and policy", func(t *testing.T) {
		c, recorder := blueprintPermissionsTestServer(t, blueprintPermissionsReviewGetBody, http.StatusOK)
		r := &blueprintPermissionsResource{client: c}
		model := blueprintPermissionsReviewPlanModel("review-body")
		read := blueprintPermissionsPolicyAssigneeFixture("Admin")
		read.Policy = jsontypes.NewNormalizedValue(`{"combinator": "and", "rules": [{"property": "team", "operator": "=", "value": "x"}]}`)
		readValue, diags := types.ObjectValueFrom(ctx, blueprintPermissionsReadAttrTypes(), read)
		if diags.HasError() {
			t.Fatalf("read object: %v", diags)
		}
		model.Entities.Read = readValue

		resp := blueprintPermissionsRunCreate(t, ctx, r, model)
		if resp.Diagnostics.HasError() {
			t.Fatalf("Create: %v", resp.Diagnostics)
		}
		body := recorder.all()[0].Body
		if !blueprintPermissionsHasJSONKey(t, body, "read") {
			t.Fatalf("a configured read must be sent: %s", body)
		}
		if want := `"policy":{"combinator":"and","rules":[{"property":"team","operator":"=","value":"x"}]}`; !strings.Contains(body, want) {
			t.Fatalf("policy must be sent as compact JSON, want %s in %s", want, body)
		}
	})
}

func TestReviewBlueprintPermissions_MinimalConfig(t *testing.T) {
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	ctx := context.Background()
	server := blueprintPermissionsProtoServer(t)

	t.Run("resource", func(t *testing.T) {
		config := blueprintPermissionsMinimalConfig(t, ctx, "review-minimal")
		validate, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
			TypeName: "port_blueprint_permissions",
			Config:   blueprintPermissionsDynamic(t, blueprintPermissionsResourceSchema().Type().TerraformType(ctx), config.Raw),
		})
		if err != nil {
			t.Fatalf("ValidateResourceConfig: %v", err)
		}
		blueprintPermissionsFailOnProtoErrors(t, validate.Diagnostics)

		planned := blueprintPermissionsProtoPlan(t, ctx, server, config)
		var plan blueprintPermissionsModel
		if diags := planned.Get(ctx, &plan); diags.HasError() {
			t.Fatalf("req.Plan.Get on the planned state: %v", diags)
		}
		if plan.Entities == nil || plan.Entities.Register == nil || plan.Entities.UpdateMetadataProperties == nil {
			t.Fatalf("the required tree must be present in the plan: %+v", plan.Entities)
		}
	})

	t.Run("data source", func(t *testing.T) {
		dsSchema := blueprintPermissionsDataSourceSchema()
		state := tfsdk.State{Schema: dsSchema, Raw: tftypes.NewValue(dsSchema.Type().TerraformType(ctx), nil)}
		if diags := state.Set(ctx, &blueprintPermissionsModel{BlueprintIdentifier: types.StringValue("review-minimal")}); diags.HasError() {
			t.Fatalf("building the config: %v", diags)
		}
		validate, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{
			TypeName: "port_blueprint_permissions",
			Config:   blueprintPermissionsDynamic(t, dsSchema.Type().TerraformType(ctx), state.Raw),
		})
		if err != nil {
			t.Fatalf("ValidateDataResourceConfig: %v", err)
		}
		blueprintPermissionsFailOnProtoErrors(t, validate.Diagnostics)
	})
}

// TestReviewBlueprintPermissions_UpdateUnconfiguredRead plans a real update against a state that holds Port's
// own `read`, with `read` absent from the configuration, and runs the real Update: the PATCH must not carry `read`
// (C9, C19: only configured keys are written).
func TestReviewBlueprintPermissions_UpdateUnconfiguredRead(t *testing.T) {
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	ctx := context.Background()
	server := blueprintPermissionsProtoServer(t)
	config := blueprintPermissionsMinimalConfig(t, ctx, "review-update")
	typ := config.Schema.Type().TerraformType(ctx)

	var state blueprintPermissionsModel
	if diags := blueprintPermissionsProtoPlan(t, ctx, server, config).Get(ctx, &state); diags.HasError() {
		t.Fatalf("plan.Get: %v", diags)
	}
	portRead := blueprintPermissionsPolicyAssigneeFixture("Admin", "Member")
	readValue, diags := types.ObjectValueFrom(ctx, blueprintPermissionsReadAttrTypes(), portRead)
	if diags.HasError() {
		t.Fatalf("read object: %v", diags)
	}
	state.Entities.Read = readValue
	priorState := blueprintPermissionsNullState(ctx)
	if diags := priorState.Set(ctx, &state); diags.HasError() {
		t.Fatalf("state.Set: %v", diags)
	}

	proposed := state
	changedRegister := *state.Entities.Register
	changedRegister.Roles = blueprintPermissionsStringSet([]string{"Member"})
	entities := *state.Entities
	entities.Register = &changedRegister
	proposed.Entities = &entities
	proposedState := blueprintPermissionsNullState(ctx)
	if diags := proposedState.Set(ctx, &proposed); diags.HasError() {
		t.Fatalf("proposed.Set: %v", diags)
	}
	changedConfig := blueprintPermissionsMinimalConfig(t, ctx, "review-update")
	var configModel blueprintPermissionsModel
	if diags := changedConfig.Get(ctx, &configModel); diags.HasError() {
		t.Fatalf("config.Get: %v", diags)
	}
	configModel.Entities.Register.Roles = blueprintPermissionsStringSet([]string{"Member"})
	configState := blueprintPermissionsNullState(ctx)
	if diags := configState.Set(ctx, &configModel); diags.HasError() {
		t.Fatalf("config.Set: %v", diags)
	}

	resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint_permissions",
		PriorState:       blueprintPermissionsDynamic(t, typ, priorState.Raw),
		ProposedNewState: blueprintPermissionsDynamic(t, typ, proposedState.Raw),
		Config:           blueprintPermissionsDynamic(t, typ, configState.Raw),
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	blueprintPermissionsFailOnProtoErrors(t, resp.Diagnostics)
	planned, err := resp.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatalf("unmarshal planned state: %v", err)
	}

	c, recorder := blueprintPermissionsTestServer(t, blueprintPermissionsReviewGetBody, http.StatusOK)
	r := &blueprintPermissionsResource{client: c}
	updateResp := &resource.UpdateResponse{State: priorState, Identity: blueprintPermissionsNullIdentity(ctx)}
	r.Update(ctx, resource.UpdateRequest{
		Config: tfsdk.Config{Schema: config.Schema, Raw: configState.Raw},
		Plan:   tfsdk.Plan{Schema: config.Schema, Raw: planned},
		State:  priorState,
	}, updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", updateResp.Diagnostics)
	}
	for _, request := range recorder.all() {
		if request.Method == http.MethodPatch && blueprintPermissionsHasJSONKey(t, request.Body, "read") {
			t.Fatalf("an unconfigured read must not be sent on Update: %s", request.Body)
		}
	}
}

// TestReviewBlueprintPermissions_ForeignKeyAfterImport: a property key another tool set in Port (non-empty entry,
// not in the configuration) may be adopted into state by import (so import verify matches), but it is not owned:
// an Update that omits it must not send it, and a refresh with state in place must not store it.
func TestReviewBlueprintPermissions_ForeignKeyAfterImport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, _ := blueprintPermissionsTestServer(t, blueprintPermissionsReviewGetBody, http.StatusOK)
	r := &blueprintPermissionsResource{client: c}

	imported := blueprintPermissionsRunImportAndRead(t, ctx, r, "review-foreign")
	if imported.Diagnostics.HasError() {
		t.Fatalf("Read after import: %v", imported.Diagnostics)
	}
	var state blueprintPermissionsModel
	if diags := imported.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("state get: %v", diags)
	}
	if _, ok := state.Entities.UpdateProperties["example_property"]; !ok {
		t.Fatalf("import must adopt the existing non-empty entry so import verify matches: %v", state.Entities.UpdateProperties)
	}

	plan := blueprintPermissionsReviewPlanModel("review-foreign")
	plan.Entities.UpdateProperties = nil
	owned, ownedDiags := loadBlueprintPermissionsOwnedKeys(ctx, nil)
	if ownedDiags.HasError() {
		t.Fatalf("owned keys: %v", ownedDiags)
	}
	body, diags := expandBlueprintPermissions(ctx, plan.Entities, state.Entities, owned, false)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	if _, sent := body.Entities.UpdateProperties["example_property"]; sent {
		t.Fatalf("Update sends %q (a key another tool owns) although the configuration never named it: %v",
			"example_property", body.Entities.UpdateProperties)
	}
}
