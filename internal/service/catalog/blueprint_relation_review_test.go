// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// TestReviewBlueprintRelation_CreateReadParity runs the real Create, Read and ImportState through the provider
// server against the fake Port: state after Create equals state after Read and after Import plus Read, with and
// without a relation another tool wrote.
func TestReviewBlueprintRelation_CreateReadParity(t *testing.T) {
	fake := newBlueprintRelationFake()
	fake.filler = true
	server := blueprintRelationReviewServer(t, fake)

	_, created := blueprintRelationReviewMustApply(t, server, nil, blueprintRelationReviewConfig("owner", "team", map[string]tftypes.Value{
		"title":       blueprintRelationReviewString("Owner"),
		"description": blueprintRelationReviewString("Who owns it"),
		"many":        blueprintRelationReviewBool(true),
		"required":    blueprintRelationReviewBool(true),
	}))

	read, diags := blueprintRelationReviewRead(t, server, created)
	blueprintRelationReviewNoErrors(t, "ReadResource", diags)
	blueprintRelationReviewEqual(t, "Read after Create", created.Attributes, read.Attributes)

	fake.seed("foreign", map[string]any{"target": "team", "many": false, "required": false, "title": "Set elsewhere"})
	read, diags = blueprintRelationReviewRead(t, server, created)
	blueprintRelationReviewNoErrors(t, "ReadResource", diags)
	blueprintRelationReviewEqual(t, "Read with a foreign relation", created.Attributes, read.Attributes)

	imported := blueprintRelationReviewImport(t, server, blueprintRelationReviewBlueprint+",owner")
	afterImport, diags := blueprintRelationReviewRead(t, server, imported)
	blueprintRelationReviewNoErrors(t, "ReadResource after import", diags)
	blueprintRelationReviewEqual(t, "Read after Import", created.Attributes, afterImport.Attributes)
}

// TestReviewBlueprintRelation_EmptyServerValues: the fillers Port adds (null and empty title and description,
// type, union) never reach state, and a minimal config has an empty second plan.
func TestReviewBlueprintRelation_EmptyServerValues(t *testing.T) {
	fake := newBlueprintRelationFake()
	fake.filler = true
	server := blueprintRelationReviewServer(t, fake)

	planned, applied := blueprintRelationReviewMustApply(t, server, nil, blueprintRelationReviewConfig("owner", "team", nil))

	for _, name := range []string{"title", "description", "force"} {
		if !applied.Attributes[name].IsNull() || !applied.Attributes[name].IsKnown() {
			t.Errorf("%s = %s, want a known null for a value Port returns null or empty", name, applied.Attributes[name])
		}
	}
	for _, name := range []string{"many", "required"} {
		if !applied.Attributes[name].IsKnown() || applied.Attributes[name].IsNull() {
			t.Errorf("%s = %s, want the known value Port returns", name, applied.Attributes[name])
		}
	}
	for name, value := range planned {
		if value.IsKnown() && !value.Equal(applied.Attributes[name]) {
			t.Errorf("attribute %q planned %s but applied %s: Terraform reports an inconsistent result after apply", name, value, applied.Attributes[name])
		}
	}

	read, diags := blueprintRelationReviewRead(t, server, applied)
	blueprintRelationReviewNoErrors(t, "ReadResource", diags)
	blueprintRelationReviewEqual(t, "second read", applied.Attributes, read.Attributes)
}

// TestReviewBlueprintRelation_VolatileValues: the attributes the register marks server-normalised are not
// promised by the plan (no UseStateForUnknown) and are not stored unless Port returns them.
func TestReviewBlueprintRelation_VolatileValues(t *testing.T) {
	fake := newBlueprintRelationFake()
	server := blueprintRelationReviewServer(t, fake)

	_, created := blueprintRelationReviewMustApply(t, server, nil, blueprintRelationReviewConfig("owner", "team", map[string]tftypes.Value{
		"title": blueprintRelationReviewString("Owner"),
	}))

	planned, _ := blueprintRelationReviewMustApply(t, server, created, blueprintRelationReviewConfig("owner", "other-team", nil))
	for _, name := range []string{"title", "description", "many", "required"} {
		if planned[name].IsKnown() {
			t.Errorf("planned %s = %s, want unknown: Port can change it on write, so the plan must not promise it", name, planned[name])
		}
	}
	if !planned["target"].Equal(blueprintRelationReviewString("other-team")) {
		t.Errorf("planned target = %s, want the configured value", planned["target"])
	}

	for name, attribute := range blueprintRelationResourceSchema().Attributes {
		stringAttribute, ok := attribute.(schema.StringAttribute)
		if !ok || len(stringAttribute.PlanModifiers) == 0 {
			continue
		}
		if name != "blueprint" && name != "identifier" {
			t.Errorf("attribute %q has plan modifiers, want none beyond RequiresReplace on blueprint and identifier", name)
		}
		if len(stringAttribute.PlanModifiers) != 1 {
			t.Errorf("attribute %q has %d plan modifiers, want only RequiresReplace", name, len(stringAttribute.PlanModifiers))
		}
	}
}

// TestReviewBlueprintRelation_NotFound: Read on a missing blueprint or key warns, keeps identity from prior
// state and removes the resource; Delete of a missing blueprint or key succeeds.
func TestReviewBlueprintRelation_NotFound(t *testing.T) {
	ctx := context.Background()
	s := blueprintRelationResourceSchema()

	cases := map[string]func(*blueprintRelationFake){
		"missing blueprint": func(f *blueprintRelationFake) { f.exists = false },
		"missing key":       func(f *blueprintRelationFake) { f.seed("other", map[string]any{"target": "team"}) },
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newBlueprintRelationFake()
			arrange(fake)
			r := &blueprintRelationResource{client: blueprintRelationReviewClient(t, fake)}

			state := blueprintRelationReviewTfsdkState(ctx, s, blueprintRelationReviewModel("gone"))
			readResp := &resource.ReadResponse{State: state, Identity: blueprintRelationReviewIdentity(ctx)}
			r.Read(ctx, resource.ReadRequest{State: state}, readResp)

			if readResp.Diagnostics.HasError() {
				t.Fatalf("Read returned errors: %v", readResp.Diagnostics)
			}
			if readResp.Diagnostics.WarningsCount() == 0 {
				t.Fatal("Read returned no warning naming the removal")
			}
			if !readResp.State.Raw.IsNull() {
				t.Fatal("Read must remove the resource from state")
			}
			var identity blueprintRelationIdentityModel
			if diags := readResp.Identity.Get(ctx, &identity); diags.HasError() {
				t.Fatalf("reading identity: %v", diags)
			}
			if identity.Identifier.ValueString() != "gone" || identity.Blueprint.ValueString() != blueprintRelationReviewBlueprint {
				t.Fatalf("identity = %+v, want the prior blueprint and identifier", identity)
			}

			deleteResp := &resource.DeleteResponse{State: state}
			r.Delete(ctx, resource.DeleteRequest{State: state}, deleteResp)
			if deleteResp.Diagnostics.HasError() {
				t.Fatalf("Delete returned errors: %v", deleteResp.Diagnostics)
			}
			if deleteResp.State.Raw.IsNull() {
				t.Fatal("Delete must not call RemoveResource itself")
			}
		})
	}
}

// TestReviewBlueprintRelation_WriteBody: Create reads once and then sends one PATCH of the owned key without
// upsert; Update and Delete are PATCHes of that key only; no PUT, DELETE or POST exists.
func TestReviewBlueprintRelation_WriteBody(t *testing.T) {
	fake := newBlueprintRelationFake()
	fake.seed("foreign", map[string]any{"target": "team", "many": false, "required": false})
	server := blueprintRelationReviewServer(t, fake)

	_, created := blueprintRelationReviewMustApply(t, server, nil, blueprintRelationReviewConfig("owner", "team", map[string]tftypes.Value{
		"title": blueprintRelationReviewString("Owner"),
	}))
	createRequests := fake.recorded()
	if len(createRequests) != 2 || createRequests[0].Method != http.MethodGet || createRequests[1].Method != http.MethodPatch {
		t.Fatalf("create requests = %+v, want the conflict check GET then one PATCH", createRequests)
	}
	wantCreate := map[string]any{"relations": map[string]any{"owner": map[string]any{
		"target": "team", "many": false, "required": false, "title": "Owner",
	}}}
	if !reflect.DeepEqual(createRequests[1].Body, wantCreate) {
		t.Fatalf("create body = %#v, want %#v", createRequests[1].Body, wantCreate)
	}

	_, updated := blueprintRelationReviewMustApply(t, server, created, blueprintRelationReviewConfig("owner", "other-team", map[string]tftypes.Value{
		"title": blueprintRelationReviewString("Owner"),
		"many":  blueprintRelationReviewBool(true),
	}))
	updateRequests := fake.recorded()[2:]
	if len(updateRequests) != 1 || updateRequests[0].Method != http.MethodPatch {
		t.Fatalf("update requests = %+v, want a single PATCH", updateRequests)
	}
	wantUpdate := map[string]any{"relations": map[string]any{"owner": map[string]any{
		"target": "other-team", "many": true, "required": false, "title": "Owner",
	}}}
	if !reflect.DeepEqual(updateRequests[0].Body, wantUpdate) {
		t.Fatalf("update body = %#v, want %#v", updateRequests[0].Body, wantUpdate)
	}

	_, destroyed, diags := blueprintRelationReviewApply(t, server, updated, nil)
	blueprintRelationReviewNoErrors(t, "destroy", diags)
	if !destroyed.Value.IsNull() {
		t.Fatal("destroy left state behind")
	}
	deleteRequests := fake.recorded()[3:]
	wantDelete := map[string]any{"relations": map[string]any{"owner": nil}}
	if len(deleteRequests) != 1 || deleteRequests[0].Method != http.MethodPatch || !reflect.DeepEqual(deleteRequests[0].Body, wantDelete) {
		t.Fatalf("delete requests = %+v, want one PATCH %#v", deleteRequests, wantDelete)
	}
	if !fake.has("foreign") || fake.has("owner") {
		t.Fatal("destroy must remove only the owned key and keep the foreign relation")
	}

	for _, request := range fake.recorded() {
		if request.Method != http.MethodGet && request.Method != http.MethodPatch {
			t.Errorf("request %s %s: only GET and PATCH are allowed", request.Method, request.Path)
		}
		if strings.Contains(request.Query, "upsert") {
			t.Errorf("request %s %s?%s: Create must never upsert", request.Method, request.Path, request.Query)
		}
	}
}

// TestReviewBlueprintRelation_MinimalConfig: only blueprint, identifier and target pass validation, plan and
// apply for the resource, and blueprint and identifier for the data source.
func TestReviewBlueprintRelation_MinimalConfig(t *testing.T) {
	ctx := context.Background()
	fake := newBlueprintRelationFake()
	server := blueprintRelationReviewServer(t, fake)
	typ := blueprintRelationReviewResourceType(t, server)

	config := blueprintRelationReviewConfig("owner", "team", nil)
	validate, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_blueprint_relation",
		Config:   blueprintRelationReviewDynamic(t, typ, blueprintRelationReviewObject(typ, config)),
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintRelationReviewNoErrors(t, "ValidateResourceConfig", validate.Diagnostics)

	_, applied := blueprintRelationReviewMustApply(t, server, nil, config)
	if !applied.Attributes["many"].IsKnown() || !applied.Attributes["required"].IsKnown() {
		t.Error("many or required is unknown after apply")
	}

	dsType := blueprintRelationReviewDataSourceType(t, server)
	dsConfig := func(identifier string) *tfprotov6.DynamicValue {
		return blueprintRelationReviewDynamic(t, dsType, blueprintRelationReviewObject(dsType, map[string]tftypes.Value{
			"blueprint":  blueprintRelationReviewString(blueprintRelationReviewBlueprint),
			"identifier": blueprintRelationReviewString(identifier),
		}))
	}
	dsValidate, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{
		TypeName: "port_blueprint_relation",
		Config:   dsConfig("owner"),
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintRelationReviewNoErrors(t, "ValidateDataResourceConfig", dsValidate.Diagnostics)

	found, err := server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: "port_blueprint_relation", Config: dsConfig("owner")})
	if err != nil {
		t.Fatal(err)
	}
	blueprintRelationReviewNoErrors(t, "ReadDataSource", found.Diagnostics)
	data := blueprintRelationReviewAttributes(t, dsType, found.State)
	for _, name := range []string{"target", "many", "required"} {
		if !data[name].Equal(applied.Attributes[name]) {
			t.Errorf("data source %s = %s, resource has %s", name, data[name], applied.Attributes[name])
		}
	}

	missing, err := server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: "port_blueprint_relation", Config: dsConfig("missing")})
	if err != nil {
		t.Fatal(err)
	}
	if blueprintRelationReviewErrors(missing.Diagnostics) == "" {
		t.Error("data source read of a missing relation returned no error (C1: zero matches must error)")
	}
	fake.exists = false
	noBlueprint, err := server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: "port_blueprint_relation", Config: dsConfig("owner")})
	if err != nil {
		t.Fatal(err)
	}
	if blueprintRelationReviewErrors(noBlueprint.Diagnostics) == "" {
		t.Error("data source read of a missing blueprint returned no error")
	}
}

// TestReviewBlueprintRelation_ImportOwnership: after an import no request names a relation the config does not
// set (not even as null), a relation another tool adds later never enters state, and the first apply records
// only the configured identifier as owned.
func TestReviewBlueprintRelation_ImportOwnership(t *testing.T) {
	fake := newBlueprintRelationFake()
	fake.seed("owner", map[string]any{"target": "team", "many": false, "required": false, "title": "Owner"})
	fake.seed("foreign", map[string]any{"target": "team", "many": true, "required": false})
	server := blueprintRelationReviewServer(t, fake)

	imported := blueprintRelationReviewImport(t, server, blueprintRelationReviewBlueprint+",owner")
	if len(imported.Private) != 0 && strings.Contains(string(imported.Private), "owned_relation_key") {
		t.Fatalf("private state after import = %s, want empty: nothing is owned until the first plan", imported.Private)
	}
	afterImport, diags := blueprintRelationReviewRead(t, server, imported)
	blueprintRelationReviewNoErrors(t, "ReadResource after import", diags)
	if afterImport.Attributes["identifier"].IsNull() || !afterImport.Attributes["target"].Equal(blueprintRelationReviewString("team")) {
		t.Fatalf("state after import = %v", afterImport.Attributes)
	}

	before := len(fake.recorded())
	_, applied := blueprintRelationReviewMustApply(t, server, afterImport, blueprintRelationReviewConfig("owner", "other-team", map[string]tftypes.Value{
		"title": blueprintRelationReviewString("Owner"),
	}))
	for _, request := range fake.recorded()[before:] {
		relations, _ := request.Body["relations"].(map[string]any)
		for key := range relations {
			if key != "owner" {
				t.Errorf("request %s %s names relation %q, which the configuration does not set", request.Method, request.Path, key)
			}
		}
	}
	if got := blueprintRelationReviewOwned(t, applied.Private); got != "owner" {
		t.Errorf("owned key after the first apply = %q, want owner", got)
	}

	fake.seed("later", map[string]any{"target": "team", "many": false, "required": false})
	read, diags := blueprintRelationReviewRead(t, server, applied)
	blueprintRelationReviewNoErrors(t, "ReadResource", diags)
	blueprintRelationReviewEqual(t, "Read with a relation added later", applied.Attributes, read.Attributes)
	if _, ok := read.Attributes["later"]; ok {
		t.Error("a relation another tool added entered state")
	}
	if !fake.has("foreign") || !fake.has("later") {
		t.Error("a foreign relation was removed")
	}
}

func blueprintRelationReviewClient(t *testing.T, fake *blueprintRelationFake) *portclient.Client {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(api.Close)
	return portclient.NewClient(api.URL, "", "", "test-token")
}

// blueprintRelationReviewOwned decodes the owned key from the private state bytes of an RPC response.
func blueprintRelationReviewOwned(t *testing.T, private []byte) string {
	t.Helper()
	var entries map[string][]byte
	if err := json.Unmarshal(private, &entries); err != nil {
		t.Fatalf("private state %s: %v", private, err)
	}
	var identifier string
	if err := json.Unmarshal(entries[blueprintRelationOwnedKey], &identifier); err != nil {
		t.Fatalf("owned key %q: %v", entries[blueprintRelationOwnedKey], err)
	}
	return identifier
}

func blueprintRelationReviewModel(identifier string) blueprintRelationResourceModel {
	return blueprintRelationResourceModel{
		Blueprint:   types.StringValue(blueprintRelationReviewBlueprint),
		Description: types.StringNull(),
		Force:       types.BoolNull(),
		Identifier:  types.StringValue(identifier),
		Many:        types.BoolValue(false),
		Required:    types.BoolValue(false),
		Target:      types.StringValue("team"),
		Title:       types.StringNull(),
	}
}

func blueprintRelationReviewTfsdkState(ctx context.Context, s schema.Schema, model blueprintRelationResourceModel) tfsdk.State {
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	_ = state.Set(ctx, &model)
	return state
}

func blueprintRelationReviewIdentity(ctx context.Context) *tfsdk.ResourceIdentity {
	s := blueprintRelationIdentitySchema()
	return &tfsdk.ResourceIdentity{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
}

// TestReviewBlueprintRelation_CreateAdoptsAfterServerError: when Port stores the relation but answers the
// PATCH with a 5xx, Create must not lose it. The conflict check proved the key was absent, so a key found by
// one GET afterwards was written by this call and goes into state; with no key the 5xx is returned (FM-21,
// standards section 7).
func TestReviewBlueprintRelation_CreateAdoptsAfterServerError(t *testing.T) {
	ctx := context.Background()
	fake := newBlueprintRelationFake()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			fake.handle(w, r)
			return
		}
		fake.handle(httptest.NewRecorder(), r)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"ok":false,"message":"upstream failed after writing"}`))
	}))
	t.Cleanup(api.Close)

	s := blueprintRelationResourceSchema()
	plan := blueprintRelationReviewModel("owner")
	plan.Title = types.StringUnknown()
	plan.Description = types.StringUnknown()
	plan.Many = types.BoolUnknown()
	plan.Required = types.BoolUnknown()
	planned := tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	if diags := planned.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("building plan: %v", diags)
	}

	r := &blueprintRelationResource{client: portclient.NewClient(api.URL, "", "", "test-token")}
	resp := &resource.CreateResponse{
		State:    tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)},
		Identity: blueprintRelationReviewIdentity(ctx),
	}
	r.Create(ctx, resource.CreateRequest{Plan: planned}, resp)

	if !fake.has("owner") {
		t.Fatal("fixture error: the fake did not store the relation before answering 502")
	}
	if resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("Create lost a relation Port stored before the 5xx: diagnostics=%v, state null=%t (the next apply fails on the conflict check)",
			resp.Diagnostics, resp.State.Raw.IsNull())
	}
}
