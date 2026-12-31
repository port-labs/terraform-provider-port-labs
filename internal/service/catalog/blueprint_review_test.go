// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	blueprintReviewSchemaName = `{"properties":{"name":{"title":"Name","type":"string"}}}`
	blueprintReviewRelations  = `{"env":{"target":"environment"}}`
)

func blueprintReviewConfig(extra map[string]tftypes.Value) map[string]tftypes.Value {
	config := map[string]tftypes.Value{
		"identifier": blueprintReviewString0("svc"),
		"title":      blueprintReviewString0("Service"),
		"schema":     blueprintReviewString0(blueprintReviewSchemaName),
	}
	for name, value := range extra {
		config[name] = value
	}
	return config
}

// TestReviewBlueprint_CreateReadParity runs the real Create, Read and ImportState through the provider server against
// recorded create and get responses, where Port adds `{}`, `[]`, `required: false` and nulls.
func TestReviewBlueprint_CreateReadParity(t *testing.T) {
	t.Parallel()
	server, _ := blueprintReviewServer(t)

	step := blueprintReviewApply(t, server, nil, nil, blueprintReviewConfig(map[string]tftypes.Value{
		"description": blueprintReviewString0("Describes the service"),
		"relations":   blueprintReviewString0(blueprintReviewRelations),
		"mirror_properties": blueprintReviewString0(
			`{"region":{"path":"env.region","title":"Region"}}`),
	}))
	if step.Identity == nil {
		t.Fatal("Create returned no resource identity")
	}

	read, _ := blueprintReviewRead(t, server, step.Applied, step.Private, step.Identity)
	blueprintReviewEqualStates(t, "Read after Create", step.Applied, read)

	imported, _ := blueprintReviewImport(t, server, "svc")
	blueprintReviewEqualStates(t, "Read after Import", step.Applied, imported)
}

// TestReviewBlueprint_EmptyServerValues: the fillers Port adds ({}, [], `required: false`, null) never reach state,
// and a configured empty value is kept as written.
func TestReviewBlueprint_EmptyServerValues(t *testing.T) {
	t.Parallel()
	server, fake := blueprintReviewServer(t)

	step := blueprintReviewApply(t, server, nil, nil, blueprintReviewConfig(map[string]tftypes.Value{
		"relations": blueprintReviewString0(blueprintReviewRelations),
	}))
	stored := fake.Get("svc")
	if _, filled := stored["aggregationProperties"].(map[string]any); !filled {
		t.Fatalf("the fake Port did not add fillers: %v", stored)
	}
	for _, name := range []string{"description", "icon", "mirror_properties", "calculation_properties", "ownership", "changelog_destination", "include_in_global_search"} {
		if !step.Applied[name].IsNull() || !step.Applied[name].IsKnown() {
			t.Errorf("%s = %s, want a known null for a value Port filled with {} or null", name, step.Applied[name])
		}
	}
	schemaJSON, _ := blueprintReviewString(t, step.Applied, "schema")
	if strings.Contains(schemaJSON, "required") {
		t.Errorf("schema = %s, must not contain the `required: []` Port adds", schemaJSON)
	}
	relations, _ := blueprintReviewString(t, step.Applied, "relations")
	if strings.Contains(relations, "many") || strings.Contains(relations, "false") {
		t.Errorf("relations = %s, must not contain the `required: false` and `many: false` Port adds", relations)
	}
	if want, _ := blueprintReviewString(t, step.Planned, "relations"); !blueprintReviewJSON(relations, want) {
		t.Errorf("relations after Create = %s, planned %s", relations, want)
	}

	// A configured empty value is data, not filler: it must come back as written.
	explicit := blueprintReviewApply(t, server, nil, nil, map[string]tftypes.Value{
		"identifier":        blueprintReviewString0("svc-empty"),
		"title":             blueprintReviewString0("Empty"),
		"schema":            blueprintReviewString0(`{"properties":{"name":{"type":"string"}},"required":[]}`),
		"relations":         blueprintReviewString0(`{}`),
		"mirror_properties": blueprintReviewString0(`{}`),
	})
	for _, name := range []string{"schema", "relations", "mirror_properties"} {
		planned, _ := blueprintReviewString(t, explicit.Planned, name)
		applied, ok := blueprintReviewString(t, explicit.Applied, name)
		if !ok || applied != planned {
			t.Errorf("%s after Create = %q, planned %q: a configured empty value is dropped from state", name, applied, planned)
		}
	}
}

// TestReviewBlueprint_VolatileValues: values Port changes on every write are not promised by the plan, and
// provider-only settings and keys other tools add never enter state unless configured.
func TestReviewBlueprint_VolatileValues(t *testing.T) {
	t.Parallel()
	server, fake := blueprintReviewServer(t)

	created := blueprintReviewApply(t, server, nil, nil, blueprintReviewConfig(nil))
	for _, name := range []string{"create_catalog_page", "allow_property_type_change", "force"} {
		if !created.Applied[name].IsNull() {
			t.Errorf("%s = %s, want null: it is stored only when configured", name, created.Applied[name])
		}
	}

	update := blueprintReviewApply(t, server, created.Applied, created.Private, blueprintReviewConfig(map[string]tftypes.Value{
		"title": blueprintReviewString0("Service v2"),
	}))
	for _, name := range []string{"updated_at", "updated_by"} {
		if update.Planned[name].IsKnown() {
			t.Errorf("planned %s = %s, want unknown: Port changes it on every write", name, update.Planned[name])
		}
	}
	for _, name := range []string{"created_at", "created_by"} {
		if !update.Planned[name].Equal(created.Applied[name]) {
			t.Errorf("planned %s = %s, want the prior value %s: it never changes", name, update.Planned[name], created.Applied[name])
		}
	}
	if update.Applied["updated_at"].Equal(created.Applied["updated_at"]) {
		t.Errorf("updated_at after the write = %s: the response of the write is stored", update.Applied["updated_at"])
	}

	// A property another tool adds must not enter state or the next plan.
	stored := fake.Get("svc")
	properties := stored["schema"].(map[string]any)["properties"].(map[string]any)
	properties["foreign"] = map[string]any{"type": "string"}
	fake.Set("svc", "schema", stored["schema"])
	read, _ := blueprintReviewRead(t, server, update.Applied, update.Private, nil)
	schemaJSON, _ := blueprintReviewString(t, read, "schema")
	if strings.Contains(schemaJSON, "foreign") {
		t.Errorf("schema = %s: a property set outside Terraform must not enter state", schemaJSON)
	}
}

func blueprintReviewFramework(t *testing.T) (schema.Schema, identityschema.Schema) {
	t.Helper()
	return blueprintResourceSchema(), blueprintIdentitySchema()
}

func blueprintReviewModel(identifier string) blueprintResourceModel {
	return blueprintResourceModel{
		AllowPropertyTypeChange: types.BoolNull(),
		CreateCatalogPage:       types.BoolNull(),
		Force:                   types.BoolNull(),
		Identifier:              types.StringValue(identifier),
		Title:                   types.StringValue("Service"),
		Schema:                  jsontypes.NewNormalizedValue(blueprintReviewSchemaName),
	}
}

func blueprintReviewState(ctx context.Context, s schema.Schema, model blueprintResourceModel) tfsdk.State {
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	_ = state.Set(ctx, &model)
	return state
}

func blueprintReviewIdentity(ctx context.Context, i identityschema.Schema) *tfsdk.ResourceIdentity {
	return &tfsdk.ResourceIdentity{Schema: i, Raw: tftypes.NewValue(i.Type().TerraformType(ctx), nil)}
}

func blueprintReviewClient(t *testing.T, handler http.HandlerFunc) *portclient.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "", "", "test-token")
}

// TestReviewBlueprint_NotFound: Read on 404 sets identity from prior state, then removes state with a warning;
// Delete on 404 succeeds without touching state.
func TestReviewBlueprint_NotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, ident := blueprintReviewFramework(t)

	client := blueprintReviewClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"not found"}`)
	})
	r := &blueprintResource{client: client}
	state := blueprintReviewState(ctx, s, blueprintReviewModel("gone"))

	readResp := &resource.ReadResponse{State: state, Identity: blueprintReviewIdentity(ctx, ident)}
	r.Read(ctx, resource.ReadRequest{State: state}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("Read on 404 returned errors: %v", readResp.Diagnostics)
	}
	if readResp.Diagnostics.WarningsCount() == 0 {
		t.Fatal("Read on 404 returned no warning naming the removal")
	}
	if !readResp.State.Raw.IsNull() {
		t.Fatal("Read on 404 must remove the resource from state")
	}
	var identity blueprintIdentityModel
	if diags := readResp.Identity.Get(ctx, &identity); diags.HasError() {
		t.Fatalf("reading identity: %v", diags)
	}
	if identity.Identifier.ValueString() != "gone" {
		t.Fatalf("identity = %+v, want identifier gone", identity)
	}

	deleteResp := &resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, deleteResp)
	if deleteResp.Diagnostics.HasError() {
		t.Fatalf("Delete on 404 returned errors: %v", deleteResp.Diagnostics)
	}
	if deleteResp.State.Raw.IsNull() {
		t.Fatal("Delete must not call RemoveResource: the framework removes the state")
	}
}

// TestReviewBlueprint_WriteBody: Create sends one POST without upsert and without aggregation properties; Update
// sends one PATCH of the changed owned keys, null for removed ones, and never a PUT or GET + PUT.
func TestReviewBlueprint_WriteBody(t *testing.T) {
	t.Parallel()
	server, fake := blueprintReviewServer(t)

	created := blueprintReviewApply(t, server, nil, nil, blueprintReviewConfig(map[string]tftypes.Value{
		"description": blueprintReviewString0("Old"),
		"icon":        blueprintReviewString0("Cloud"),
		"schema":      blueprintReviewString0(`{"properties":{"name":{"title":"Name","type":"string"},"legacy":{"type":"string"}}}`),
		"relations":   blueprintReviewString0(blueprintReviewRelations),
	}))
	requests := fake.Take()
	if len(requests) != 1 || requests[0].Method != http.MethodPost || requests[0].Path != "/v1/blueprints" {
		t.Fatalf("Create sent %+v, want one POST /v1/blueprints", requests)
	}
	if strings.Contains(requests[0].Query, "upsert") {
		t.Fatalf("create query = %q, want no upsert parameter", requests[0].Query)
	}
	if _, sent := requests[0].Body["aggregationProperties"]; sent {
		t.Fatalf("create body names aggregationProperties, which port_aggregation_properties owns: %v", requests[0].Body)
	}
	if relation := requests[0].Body["relations"].(map[string]any)["env"].(map[string]any); relation["required"] != false || relation["many"] != false {
		t.Fatalf("create relation = %v, want the required and many flags the API lists as required", relation)
	}

	blueprintReviewApply(t, server, created.Applied, created.Private, map[string]tftypes.Value{
		"identifier": blueprintReviewString0("svc"),
		"title":      blueprintReviewString0("Service v2"),
		"icon":       blueprintReviewString0("Cloud"),
		"schema": blueprintReviewString0(
			`{"properties":{"name":{"title":"Name v2","type":"string"},"size":{"type":"number"}}}`),
		"relations": blueprintReviewString0(blueprintReviewRelations),
	})
	requests = fake.Take()
	var methods []string
	for _, request := range requests {
		methods = append(methods, request.Method)
	}
	if !reflect.DeepEqual(methods, []string{http.MethodGet, http.MethodPatch}) {
		t.Fatalf("Update sent %v, want a read of the blueprint for the new key and then one PATCH, never a PUT", methods)
	}
	want := map[string]any{
		"title":       "Service v2",
		"description": "",
		"schema": map[string]any{
			"properties": map[string]any{
				"legacy": nil,
				"name":   map[string]any{"title": "Name v2", "type": "string"},
				"size":   map[string]any{"type": "number"},
			},
		},
	}
	if !reflect.DeepEqual(requests[1].Body, want) {
		got, _ := json.Marshal(requests[1].Body)
		wanted, _ := json.Marshal(want)
		t.Fatalf("PATCH body = %s, want %s: only changed owned keys, null for removed keys, \"\" for a cleared description", got, wanted)
	}
	stored := fake.Get("svc")
	if _, ok := stored["relations"].(map[string]any)["env"]; !ok {
		t.Fatalf("the unchanged relation was lost: %v", stored["relations"])
	}
}

// TestReviewBlueprint_MinimalConfig: only the required attributes validate, plan and apply for the resource, and
// only the identifier for the data source.
func TestReviewBlueprint_MinimalConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, _ := blueprintReviewServer(t)
	typ := blueprintReviewResourceType(t, server)
	config := blueprintReviewConfig(nil)

	validate, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_blueprint",
		Config:   blueprintReviewDynamic(t, typ, blueprintReviewObject(typ, config)),
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintReviewNoErrors(t, "ValidateResourceConfig", validate.Diagnostics)

	step := blueprintReviewApply(t, server, nil, nil, config)
	if id, _ := blueprintReviewString(t, step.Applied, "identifier"); id != "svc" {
		t.Errorf("identifier = %q, want svc", id)
	}
	for _, name := range []string{"created_at", "created_by", "updated_at", "updated_by"} {
		if !step.Applied[name].IsKnown() {
			t.Errorf("%s is unknown after apply", name)
		}
	}

	dsType := blueprintReviewDataSourceType(t, server)
	dsConfig := blueprintReviewObject(dsType, map[string]tftypes.Value{"identifier": blueprintReviewString0("svc")})
	validateDS, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{
		TypeName: "port_blueprint",
		Config:   blueprintReviewDynamic(t, dsType, dsConfig),
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintReviewNoErrors(t, "ValidateDataResourceConfig", validateDS.Diagnostics)
	read, err := server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_blueprint",
		Config:   blueprintReviewDynamic(t, dsType, dsConfig),
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintReviewNoErrors(t, "ReadDataSource", read.Diagnostics)
	attrs := blueprintReviewAttributes(t, dsType, read.State)
	if title, _ := blueprintReviewString(t, attrs, "title"); title != "Service" {
		t.Errorf("data source title = %q, want Service", title)
	}
	if !attrs["aggregation_properties"].IsKnown() {
		t.Error("data source aggregation_properties is unknown")
	}
}

// TestReviewBlueprint_ImportOwnership: after import nothing is owned. The first plan records the configured keys; no
// request names a key the configuration does not set, not even as null; it is absent from state after apply; and a key
// another tool adds later never enters state.
func TestReviewBlueprint_ImportOwnership(t *testing.T) {
	t.Parallel()
	server, fake := blueprintReviewServer(t)
	fake.Seed(map[string]any{
		"identifier": "svc",
		"title":      "Seeded",
		"schema": map[string]any{"properties": map[string]any{
			"name":    map[string]any{"title": "Name", "type": "string"},
			"foreign": map[string]any{"type": "string"},
		}},
		"relations": map[string]any{
			"owned_rel":   map[string]any{"target": "environment"},
			"foreign_rel": map[string]any{"target": "team"},
		},
	})

	imported, private := blueprintReviewImport(t, server, "svc")
	if schemaJSON, _ := blueprintReviewString(t, imported, "schema"); !strings.Contains(schemaJSON, "foreign") {
		t.Fatalf("schema after import = %s: Read after import may store every key", schemaJSON)
	}
	fake.Take()

	step := blueprintReviewApply(t, server, imported, private, map[string]tftypes.Value{
		"identifier": blueprintReviewString0("svc"),
		"title":      blueprintReviewString0("Mine"),
		"schema":     blueprintReviewString0(blueprintReviewSchemaName),
		"relations":  blueprintReviewString0(`{"owned_rel":{"target":"environment"}}`),
	})
	requests := fake.Take()
	patches := 0
	for _, request := range requests {
		raw, _ := json.Marshal(request.Body)
		if strings.Contains(string(raw), "foreign") {
			t.Errorf("%s %s names a key the configuration does not set: %s", request.Method, request.Path, raw)
		}
		if request.Method == http.MethodPut {
			t.Errorf("request %s %s: PUT replaces the whole blueprint", request.Method, request.Path)
		}
		if request.Method == http.MethodPatch {
			patches++
		}
	}
	if patches != 1 {
		t.Fatalf("requests = %+v, want one PATCH for the title", requests)
	}
	for _, name := range []string{"schema", "relations"} {
		applied, _ := blueprintReviewString(t, step.Applied, name)
		if strings.Contains(applied, "foreign") {
			t.Errorf("%s after apply = %s: the unconfigured key must drop out of state", name, applied)
		}
	}
	stored := fake.Get("svc")
	if _, kept := stored["relations"].(map[string]any)["foreign_rel"]; !kept {
		t.Error("the unconfigured relation was removed from Port")
	}

	// A key another tool adds later must not enter state.
	schemaValue := stored["schema"].(map[string]any)
	schemaValue["properties"].(map[string]any)["added_later"] = map[string]any{"type": "string"}
	fake.Set("svc", "schema", schemaValue)
	read, _ := blueprintReviewRead(t, server, step.Applied, step.Private, nil)
	if schemaJSON, _ := blueprintReviewString(t, read, "schema"); strings.Contains(schemaJSON, "added_later") || strings.Contains(schemaJSON, "foreign") {
		t.Errorf("schema = %s: keys set outside Terraform must not enter state", schemaJSON)
	}
}

// TestReviewBlueprint_ReplaceSkipsUpdateChecks: a changed identifier replaces the blueprint, so the new blueprint is
// created whole and the checks that guard an in-place PATCH (property type change, nested field Port cannot remove)
// must not reject the plan.
func TestReviewBlueprint_ReplaceSkipsUpdateChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, _ := blueprintReviewServer(t)
	typ := blueprintReviewResourceType(t, server)
	created := blueprintReviewApply(t, server, nil, nil, blueprintReviewConfig(nil))

	proposed := map[string]tftypes.Value{}
	for name, value := range blueprintReviewConfig(map[string]tftypes.Value{
		"identifier": blueprintReviewString0("svc-replaced"),
		"schema":     blueprintReviewString0(`{"properties":{"name":{"type":"number"}}}`),
	}) {
		proposed[name] = value
	}
	for _, name := range []string{"created_at", "created_by", "updated_at", "updated_by"} {
		proposed[name] = created.Applied[name]
	}
	resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint",
		PriorState:       blueprintReviewDynamic(t, typ, blueprintReviewObject(typ, created.Applied)),
		ProposedNewState: blueprintReviewDynamic(t, typ, blueprintReviewObject(typ, proposed)),
		Config: blueprintReviewDynamic(t, typ, blueprintReviewObject(typ, blueprintReviewConfig(map[string]tftypes.Value{
			"identifier": blueprintReviewString0("svc-replaced"),
			"schema":     blueprintReviewString0(`{"properties":{"name":{"type":"number"}}}`),
		}))),
		PriorPrivate: created.Private,
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintReviewNoErrors(t, "PlanResourceChange of a replacement with a property type change", resp.Diagnostics)
}
