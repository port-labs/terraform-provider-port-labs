// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const blueprintTestResponse = `{
  "identifier": "svc",
  "title": "Service",
  "description": null,
  "icon": null,
  "schema": {"properties": {"name": {"title": "Name", "type": "string"}, "foreign": {"type": "string"}}, "required": []},
  "relations": {"env": {"target": "environment", "required": false, "many": false, "title": null}},
  "mirrorProperties": {},
  "calculationProperties": {},
  "aggregationProperties": {},
  "ownership": null,
  "changelogDestination": null,
  "includeInGlobalSearch": null,
  "createdAt": "2026-01-01T10:00:00.000Z",
  "createdBy": "user-1",
  "updatedAt": "2026-01-01T10:00:00.000Z",
  "updatedBy": "user-1"
}`

func blueprintTestRecord(t *testing.T, body string) *portclient.BlueprintRecord {
	t.Helper()
	var record portclient.BlueprintRecord
	if err := json.Unmarshal([]byte(body), &record); err != nil {
		t.Fatalf("decoding fixture: %v", err)
	}
	return &record
}

func TestBlueprintFlattenCreateEqualsGet(t *testing.T) {
	t.Parallel()
	fromCreate, diags := flattenBlueprint(blueprintTestRecord(t, blueprintTestResponse), blueprintOwnership{}, blueprintNullReference())
	if diags.HasError() {
		t.Fatalf("flatten create response: %v", diags)
	}
	fromGet, diags := flattenBlueprint(blueprintTestRecord(t, blueprintTestResponse), blueprintOwnership{}, blueprintNullReference())
	if diags.HasError() {
		t.Fatalf("flatten get response: %v", diags)
	}
	if !reflect.DeepEqual(fromCreate, fromGet) {
		t.Fatalf("create and get flatten differ:\ncreate=%#v\nget=%#v", fromCreate, fromGet)
	}
}

func TestBlueprintFlattenOmitsServerFillers(t *testing.T) {
	t.Parallel()
	values, diags := flattenBlueprint(blueprintTestRecord(t, blueprintTestResponse), blueprintOwnership{}, blueprintNullReference())
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if got, want := values.Schema.ValueString(), `{"properties":{"foreign":{"type":"string"},"name":{"title":"Name","type":"string"}}}`; got != want {
		t.Errorf("schema = %s, want %s: `required: []` is filler", got, want)
	}
	if got, want := values.Relations.ValueString(), `{"env":{"target":"environment"}}`; got != want {
		t.Errorf("relations = %s, want %s: `required: false`, `many: false` and null are filler", got, want)
	}
	for name, value := range map[string]jsontypes.Normalized{
		"mirror_properties": values.MirrorProperties, "calculation_properties": values.CalculationProperties,
		"aggregation_properties": values.AggregationProperties, "ownership": values.Ownership, "changelog_destination": values.ChangelogDestination,
	} {
		if !value.IsNull() {
			t.Errorf("%s = %s, want null for {} or null", name, value)
		}
	}
	if !values.Description.IsNull() || !values.Icon.IsNull() || !values.IncludeInGlobalSearch.IsNull() {
		t.Errorf("description %s, icon %s, include_in_global_search %s: want null", values.Description, values.Icon, values.IncludeInGlobalSearch)
	}
}

func TestBlueprintFlattenKeepsEquivalentReference(t *testing.T) {
	t.Parallel()
	ref := blueprintNullReference()
	ref.Relations = jsontypes.NewNormalizedValue(`{ "env": { "target": "environment", "required": false } }`)
	ref.Schema = jsontypes.NewNormalizedValue(`{"properties":{"name":{"type":"string","title":"Name"},"foreign":{"type":"string"}},"required":[]}`)
	ref.MirrorProperties = jsontypes.NewNormalizedValue(`{}`)
	values, diags := flattenBlueprint(blueprintTestRecord(t, blueprintTestResponse), blueprintOwnership{}, ref)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if values.Relations != ref.Relations || values.Schema != ref.Schema || values.MirrorProperties != ref.MirrorProperties {
		t.Fatalf("an equivalent response must keep the configured text: relations=%s schema=%s mirror=%s", values.Relations, values.Schema, values.MirrorProperties)
	}
}

func TestBlueprintFlattenKeepsOnlyOwnedKeys(t *testing.T) {
	t.Parallel()
	body := strings.Replace(blueprintTestResponse, `"required": []}`, `"required": ["name", "foreign"]}`, 1)
	owned := blueprintOwnership{
		SchemaProperties: map[string]bool{"name": true},
		Relations:        map[string]bool{},
	}
	values, diags := flattenBlueprint(blueprintTestRecord(t, body), owned, blueprintNullReference())
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got, want := values.Schema.ValueString(), `{"properties":{"name":{"title":"Name","type":"string"}},"required":["name"]}`; got != want {
		t.Errorf("schema = %s, want %s: keys set outside Terraform must not enter state", got, want)
	}
	if !values.Relations.IsNull() {
		t.Errorf("relations = %s, want null when no relation is owned", values.Relations)
	}
}

func blueprintTestModel(schema string, extra func(*blueprintResourceModel)) blueprintResourceModel {
	null := jsontypes.NewNormalizedNull()
	model := blueprintResourceModel{
		CalculationProperties: null, ChangelogDestination: null, MirrorProperties: null, Ownership: null, Relations: null,
		Identifier: types.StringValue("svc"), Title: types.StringValue("Service"),
		Schema: jsontypes.NewNormalizedValue(schema),
	}
	if extra != nil {
		extra(&model)
	}
	return model
}

func TestBlueprintCreateBodyOmitsUnsetAndAggregation(t *testing.T) {
	t.Parallel()
	body := expandBlueprintCreate(blueprintTestModel(`{"properties":{}}`, nil))
	encoded, _ := json.Marshal(body)
	if got, want := string(encoded), `{"identifier":"svc","schema":{"properties":{}},"title":"Service"}`; got != want {
		t.Fatalf("minimal create body = %s, want %s: null values and aggregation properties are not sent", got, want)
	}
}

func TestBlueprintPatchSendsOnlyChangedOwnedKeys(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{"a":{"type":"string","title":"A","icon":"X"},"b":{"type":"number"}}}`, func(m *blueprintResourceModel) {
		m.Relations = jsontypes.NewNormalizedValue(`{"env":{"target":"environment"}}`)
	})
	plan := blueprintTestModel(`{"properties":{"a":{"type":"string","title":"A2"},"c":{"type":"boolean"}}}`, func(m *blueprintResourceModel) {
		m.Relations = jsontypes.NewNormalizedValue(`{"env":{"target":"environment"}}`)
	})
	owned := blueprintOwnership{SchemaProperties: map[string]bool{"a": true, "b": true}, Relations: map[string]bool{"env": true}}
	steps, diags := expandBlueprintPatch(plan, state, owned, blueprintPatchContext{})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if len(steps.Bodies) != 1 {
		t.Fatalf("bodies = %v, want one PATCH", steps.Bodies)
	}
	want := map[string]any{"schema": map[string]any{"properties": map[string]any{
		"a": map[string]any{"type": "string", "title": "A2", "icon": ""},
		"b": nil,
		"c": map[string]any{"type": "boolean"},
	}}}
	if !reflect.DeepEqual(steps.Bodies[0], want) {
		t.Fatalf("PATCH = %v, want %v: a text field dropped from a definition is cleared with \"\" because Port rejects a nested null, removed owned key is null, unchanged relation is not sent", steps.Bodies[0], want)
	}
	if !reflect.DeepEqual(steps.NewKeys, []blueprintNewKey{{Kind: blueprintSchemaKind, Key: "c"}}) {
		t.Fatalf("new keys = %v, want property c to be checked for a foreign owner", steps.NewKeys)
	}
}

func TestBlueprintPatchNothingChanged(t *testing.T) {
	t.Parallel()
	model := blueprintTestModel(`{"properties":{"a":{"type":"string"}}}`, nil)
	steps, diags := expandBlueprintPatch(model, model, blueprintOwnership{SchemaProperties: map[string]bool{"a": true}}, blueprintPatchContext{})
	if diags.HasError() || len(steps.Bodies) != 0 {
		t.Fatalf("bodies = %v, diags = %v, want no request when nothing changed", steps.Bodies, diags)
	}
}

// TestBlueprintPatchClearsTextWithEmptyString replays the recorded 422 `"description" must be string`: Port rejects
// null for description and icon, so a removed value is sent as "".
func TestBlueprintPatchClearsTextWithEmptyString(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{}}`, func(m *blueprintResourceModel) {
		m.Description = types.StringValue("Old")
		m.Icon = types.StringValue("Cloud")
		m.Ownership = jsontypes.NewNormalizedValue(`{"type":"Direct","title":"Mine"}`)
	})
	plan := blueprintTestModel(`{"properties":{}}`, nil)
	steps, _ := expandBlueprintPatch(plan, state, blueprintOwnership{}, blueprintPatchContext{})
	want := map[string]any{
		"description": "",
		"icon":        "",
		"ownership":   map[string]any{"type": "Direct", "title": blueprintDefaultOwnershipTitle},
	}
	if len(steps.Bodies) != 1 || !reflect.DeepEqual(steps.Bodies[0], want) || len(steps.Unsupported) != 0 {
		t.Fatalf("bodies = %v, unsupported = %v, want %v", steps.Bodies, steps.Unsupported, want)
	}
}

// TestBlueprintPatchNeverSendsNestedNull replays the recorded 422 `"schema/properties/name/description" must be
// string`: a dropped title, description or icon is "", and a dropped field of another kind is reported, not sent as
// null.
func TestBlueprintPatchNeverSendsNestedNull(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{"name":{"type":"string","title":"N","description":"D","icon":"I","format":"url"}}}`, nil)
	plan := blueprintTestModel(`{"properties":{"name":{"type":"string"}}}`, nil)
	steps, _ := expandBlueprintPatch(plan, state, blueprintOwnership{SchemaProperties: map[string]bool{"name": true}}, blueprintPatchContext{})
	want := map[string]any{"schema": map[string]any{"properties": map[string]any{
		"name": map[string]any{"type": "string", "title": "", "description": "", "icon": ""},
	}}}
	if len(steps.Bodies) != 1 || !reflect.DeepEqual(steps.Bodies[0], want) {
		t.Fatalf("bodies = %v, want %v", steps.Bodies, want)
	}
	if !reflect.DeepEqual(steps.Unsupported, []string{"schema.properties.name.format"}) {
		t.Fatalf("unsupported = %v, want the dropped format to be reported", steps.Unsupported)
	}
}

// TestBlueprintPatchSchemaCarriesProperties replays the recorded 422 `"schema" must have required property
// 'properties'`: a schema in a PATCH always names `properties`, even when only `required` changes.
func TestBlueprintPatchSchemaCarriesProperties(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{"name":{"type":"string"}}}`, nil)
	plan := blueprintTestModel(`{"properties":{"name":{"type":"string"}},"required":["name"]}`, nil)
	steps, _ := expandBlueprintPatch(plan, state, blueprintOwnership{SchemaProperties: map[string]bool{"name": true}}, blueprintPatchContext{})
	want := map[string]any{"schema": map[string]any{"properties": map[string]any{}, "required": []string{"name"}}}
	if len(steps.Bodies) != 1 || !reflect.DeepEqual(steps.Bodies[0], want) {
		t.Fatalf("bodies = %v, want %v", steps.Bodies, want)
	}
}

func TestBlueprintPatchReportsChangelogRemoval(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{}}`, func(m *blueprintResourceModel) {
		m.ChangelogDestination = jsontypes.NewNormalizedValue(`{"type":"KAFKA"}`)
	})
	plan := blueprintTestModel(`{"properties":{}}`, nil)
	steps, _ := expandBlueprintPatch(plan, state, blueprintOwnership{}, blueprintPatchContext{})
	if len(steps.Bodies) != 0 || len(steps.Unsupported) != 1 {
		t.Fatalf("bodies = %v, unsupported = %v, want the removal reported and nothing sent", steps.Bodies, steps.Unsupported)
	}
}

func TestBlueprintFlattenTreatsClearedTextAsAbsent(t *testing.T) {
	t.Parallel()
	record := &portclient.BlueprintRecord{
		Identifier: "svc", Schema: json.RawMessage(`{"properties":{"name":{"type":"string","title":"","description":"","icon":""}}}`),
	}
	values, diags := flattenBlueprint(record, blueprintOwnership{}, blueprintNullReference())
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got, want := values.Schema.ValueString(), `{"properties":{"name":{"type":"string"}}}`; got != want {
		t.Fatalf("schema = %s, want %s: a cleared text field is the same as an absent one", got, want)
	}
}

func TestBlueprintPatchKeepsForeignRequiredEntries(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{"a":{"type":"string"}}}`, nil)
	plan := blueprintTestModel(`{"properties":{"a":{"type":"string"}},"required":["a"]}`, nil)
	owned := blueprintOwnership{SchemaProperties: map[string]bool{"a": true}}

	steps, _ := expandBlueprintPatch(plan, state, owned, blueprintPatchContext{})
	if !steps.NeedsCurrent {
		t.Fatal("a changed `required` list needs the current blueprint to keep other writers' entries")
	}
	current := blueprintTestRecord(t, `{"identifier":"svc","schema":{"properties":{"a":{"type":"string"},"foreign":{"type":"string"}},"required":["foreign"]}}`)
	steps, _ = expandBlueprintPatch(plan, state, owned, blueprintPatchContext{Current: current})
	got := steps.Bodies[0]["schema"].(map[string]any)["required"]
	if !reflect.DeepEqual(got, []string{"a", "foreign"}) {
		t.Fatalf("required = %v, want the configured entry and the foreign one", got)
	}
}

func TestBlueprintPatchPropertyTypeChangeIsTwoSteps(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{"a":{"type":"string","title":"A"}}}`, nil)
	plan := blueprintTestModel(`{"properties":{"a":{"type":"number","title":"A"}}}`, nil)
	steps, _ := expandBlueprintPatch(plan, state, blueprintOwnership{SchemaProperties: map[string]bool{"a": true}}, blueprintPatchContext{})
	if len(steps.Bodies) != 2 {
		t.Fatalf("bodies = %v, want a removal and then the new definition", steps.Bodies)
	}
	removal := steps.Bodies[0]["schema"].(map[string]any)["properties"].(map[string]any)
	if removal["a"] != nil || len(removal) != 1 {
		t.Fatalf("first body = %v, want only {a: null}", steps.Bodies[0])
	}
	added := steps.Bodies[1]["schema"].(map[string]any)["properties"].(map[string]any)["a"]
	if !reflect.DeepEqual(added, map[string]any{"type": "number", "title": "A"}) {
		t.Fatalf("second body = %v, want the new definition without nulls", steps.Bodies[1])
	}
}

func TestBlueprintRelationsAreSentWithTheFlagsTheAPIRequires(t *testing.T) {
	t.Parallel()
	plan := blueprintTestModel(`{"properties":{}}`, func(m *blueprintResourceModel) {
		m.Relations = jsontypes.NewNormalizedValue(`{"env":{"target":"environment","many":true}}`)
	})
	body := expandBlueprintCreate(plan)
	relation := body["relations"].(map[string]any)["env"].(map[string]any)
	if relation["required"] != false || relation["many"] != true {
		t.Fatalf("relation = %v, want required=false added and many kept", relation)
	}
}

func TestBlueprintModelsMatchSchemas(t *testing.T) {
	t.Parallel()
	check := func(name string, model any, attributes []string) {
		var tags []string
		typ := reflect.TypeOf(model)
		for i := 0; i < typ.NumField(); i++ {
			tags = append(tags, typ.Field(i).Tag.Get("tfsdk"))
		}
		slices.Sort(tags)
		slices.Sort(attributes)
		if !slices.Equal(tags, attributes) {
			t.Errorf("%s: model tags %v, schema attributes %v", name, tags, attributes)
		}
	}
	var resourceAttrs, dataAttrs []string
	for name := range blueprintResourceSchema().Attributes {
		resourceAttrs = append(resourceAttrs, name)
	}
	for name := range blueprintDataSourceSchema().Attributes {
		dataAttrs = append(dataAttrs, name)
	}
	check("resource", blueprintResourceModel{}, resourceAttrs)
	check("data source", blueprintDataSourceModel{}, dataAttrs)
	if _, inResource := blueprintResourceSchema().Attributes["aggregation_properties"]; inResource {
		t.Error("aggregation_properties must not be in the resource: port_aggregation_properties owns it")
	}
}

// TestBlueprintDeleteHasDependents: a blueprint with entities fails to delete with an error that names the cause and
// the fix, and the provider never cascades.
func TestBlueprintDeleteHasDependents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := blueprintReviewFramework(t)
	var requests []string
	client := blueprintReviewClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"ok":false,"error":"blueprint_has_dependents","message":"Blueprint has dependents"}`)
	})
	r := &blueprintResource{client: client}
	state := blueprintReviewState(ctx, s, blueprintReviewModel("svc"))
	resp := &resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("Delete with entities returned no error")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	for _, want := range []string{"still has entities", "Delete them first", "never deletes entities"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail = %q, want it to contain %q", detail, want)
		}
	}
	if !reflect.DeepEqual(requests, []string{"DELETE /v1/blueprints/svc"}) {
		t.Fatalf("requests = %v, want one DELETE without delete_actions or any cascade", requests)
	}
}

func TestBlueprintCreateOnExistingBlueprintSuggestsImport(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]int{"conflict": http.StatusConflict, "unprocessable": http.StatusUnprocessableEntity} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s, ident := blueprintReviewFramework(t)
			var posts int
			client := blueprintReviewClient(t, func(w http.ResponseWriter, r *http.Request) {
				posts++
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"ok":false,"error":"exists","message":"blueprint already exists"}`)
			})
			r := &blueprintResource{client: client}
			plan := blueprintReviewState(ctx, s, blueprintReviewModel("svc"))
			resp := &resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}, Identity: blueprintReviewIdentity(ctx, ident)}
			r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, resp)

			if !resp.Diagnostics.HasError() {
				t.Fatal("create of an existing blueprint returned no error")
			}
			if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "terraform import port_blueprint.<name> svc") {
				t.Fatalf("detail = %q, want the import command", resp.Diagnostics.Errors()[0].Detail())
			}
			if posts != 1 {
				t.Fatalf("POST sent %d times, want once", posts)
			}
		})
	}
}

// blueprintReviewApplyForeignRelation applies a configuration that names relation "env" while another writer already
// holds it in Port, and returns the apply response and the fake Port.
func blueprintReviewApplyForeignRelation(t *testing.T, force bool) (*tfprotov6.ApplyResourceChangeResponse, *blueprintFakePort) {
	t.Helper()
	server, fake := blueprintReviewServer(t)
	created := blueprintReviewApply(t, server, nil, nil, blueprintReviewConfig(nil))
	fake.Set("svc", "relations", map[string]any{"env": map[string]any{"target": "environment", "required": false, "many": false}})
	fake.Take()

	ctx := context.Background()
	typ := blueprintReviewResourceType(t, server)
	extra := map[string]tftypes.Value{"relations": blueprintReviewString0(blueprintReviewRelations)}
	if force {
		extra["force"] = tftypes.NewValue(tftypes.Bool, true)
	}
	config := blueprintReviewObject(typ, blueprintReviewConfig(extra))
	proposedValues := map[string]tftypes.Value{
		"identifier": created.Applied["identifier"], "title": created.Applied["title"], "schema": created.Applied["schema"],
		"relations": blueprintReviewString0(blueprintReviewRelations), "created_at": created.Applied["created_at"],
		"created_by": created.Applied["created_by"], "updated_at": created.Applied["updated_at"], "updated_by": created.Applied["updated_by"],
	}
	if force {
		proposedValues["force"] = tftypes.NewValue(tftypes.Bool, true)
	}
	proposed := blueprintReviewObject(typ, proposedValues)
	prior := blueprintReviewObject(typ, created.Applied)
	plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint",
		PriorState:       blueprintReviewDynamic(t, typ, prior),
		ProposedNewState: blueprintReviewDynamic(t, typ, proposed),
		Config:           blueprintReviewDynamic(t, typ, config),
		PriorPrivate:     created.Private,
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintReviewNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	apply, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_blueprint",
		PriorState:     blueprintReviewDynamic(t, typ, prior),
		PlannedState:   plan.PlannedState,
		Config:         blueprintReviewDynamic(t, typ, config),
		PlannedPrivate: plan.PlannedPrivate,
	})
	if err != nil {
		t.Fatal(err)
	}
	return apply, fake
}

// TestBlueprintUpdateRejectsKeyAnotherWriterOwns: a configured key that exists in Port and is not owned fails at
// apply, naming the key, the other resource and force.
func TestBlueprintUpdateRejectsKeyAnotherWriterOwns(t *testing.T) {
	t.Parallel()
	apply, fake := blueprintReviewApplyForeignRelation(t, false)
	errs := blueprintReviewErrors(apply.Diagnostics)
	if len(errs) != 1 || !strings.Contains(errs[0], `relation "env" already exists`) || !strings.Contains(errs[0], "port_blueprint_relation") ||
		!strings.Contains(errs[0], "force = true") {
		t.Fatalf("errors = %v, want a conflict naming the relation, port_blueprint_relation and force", errs)
	}
	for _, request := range fake.Take() {
		if request.Method != http.MethodGet {
			t.Fatalf("request %s %s sent despite the conflict", request.Method, request.Path)
		}
	}
}

// TestBlueprintUpdateAdoptsKeyWithForce: with force = true the same key is adopted: the PATCH is sent, it is owned in
// private state, and the provider-only setting stays in state.
func TestBlueprintUpdateAdoptsKeyWithForce(t *testing.T) {
	t.Parallel()
	apply, fake := blueprintReviewApplyForeignRelation(t, true)
	blueprintReviewNoErrors(t, "ApplyResourceChange with force", apply.Diagnostics)
	patched := false
	for _, request := range fake.Take() {
		if request.Method == http.MethodPatch {
			patched = true
		}
	}
	if !patched {
		t.Fatal("no PATCH was sent: the forced key was not adopted")
	}
	if len(apply.Private) == 0 {
		t.Fatal("private state is empty: the adopted key is not recorded as owned")
	}
}

// TestBlueprintPlanRejectsPropertyTypeChange: a property type change deletes data, so it fails at plan unless
// allow_property_type_change is true.
func TestBlueprintPlanRejectsPropertyTypeChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, _ := blueprintReviewServer(t)
	typ := blueprintReviewResourceType(t, server)
	created := blueprintReviewApply(t, server, nil, nil, blueprintReviewConfig(nil))

	plan := func(extra map[string]tftypes.Value) *tfprotov6.PlanResourceChangeResponse {
		config := blueprintReviewObject(typ, blueprintReviewConfig(extra))
		merged := map[string]tftypes.Value{}
		for name, value := range blueprintReviewConfig(extra) {
			merged[name] = value
		}
		for _, name := range []string{"created_at", "created_by", "updated_at", "updated_by"} {
			merged[name] = created.Applied[name]
		}
		resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         "port_blueprint",
			PriorState:       blueprintReviewDynamic(t, typ, blueprintReviewObject(typ, created.Applied)),
			ProposedNewState: blueprintReviewDynamic(t, typ, blueprintReviewObject(typ, merged)),
			Config:           blueprintReviewDynamic(t, typ, config),
			PriorPrivate:     created.Private,
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	changed := `{"properties":{"name":{"title":"Name","type":"number"}}}`
	errs := blueprintReviewErrors(plan(map[string]tftypes.Value{"schema": blueprintReviewString0(changed)}).Diagnostics)
	if len(errs) != 1 || !strings.Contains(errs[0], `property "name"`) || !strings.Contains(errs[0], "allow_property_type_change") {
		t.Fatalf("errors = %v, want a plan error naming the property and the setting", errs)
	}
	allowed := plan(map[string]tftypes.Value{
		"schema":                     blueprintReviewString0(changed),
		"allow_property_type_change": tftypes.NewValue(tftypes.Bool, true),
	})
	blueprintReviewNoErrors(t, "PlanResourceChange with allow_property_type_change", allowed.Diagnostics)
}

func TestBlueprintDataSourceErrorsWhenNotExactlyOneBlueprint(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, handler := range map[string]http.HandlerFunc{
		"not found": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"missing"}`)
		},
		"not a blueprint": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"ok":true,"blueprints":[{"identifier":"a"},{"identifier":"b"}]}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := &blueprintDataSource{client: blueprintReviewClient(t, handler)}
			s := blueprintDataSourceSchema()
			config := tfsdk.Config{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), map[string]tftypes.Value{
				"aggregation_properties": tftypes.NewValue(tftypes.String, nil), "calculation_properties": tftypes.NewValue(tftypes.String, nil),
				"changelog_destination": tftypes.NewValue(tftypes.String, nil), "created_at": tftypes.NewValue(tftypes.String, nil),
				"created_by": tftypes.NewValue(tftypes.String, nil), "description": tftypes.NewValue(tftypes.String, nil),
				"icon": tftypes.NewValue(tftypes.String, nil), "identifier": tftypes.NewValue(tftypes.String, "svc"),
				"include_in_global_search": tftypes.NewValue(tftypes.Bool, nil), "mirror_properties": tftypes.NewValue(tftypes.String, nil),
				"ownership": tftypes.NewValue(tftypes.String, nil), "relations": tftypes.NewValue(tftypes.String, nil),
				"schema": tftypes.NewValue(tftypes.String, nil), "title": tftypes.NewValue(tftypes.String, nil),
				"updated_at": tftypes.NewValue(tftypes.String, nil), "updated_by": tftypes.NewValue(tftypes.String, nil),
			})}
			resp := &datasource.ReadResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}
			d.Read(ctx, datasource.ReadRequest{Config: config}, resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("the data source must error unless Port returns exactly one blueprint")
			}
		})
	}
}

func TestBlueprintListSkipsSystemBlueprintsAndStopsWhenPushReturnsFalse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, ident := blueprintReviewFramework(t)
	l := &blueprintListResource{client: blueprintReviewClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"blueprints":[{"identifier":"_team","title":"Team"},{"identifier":"a","title":"Alpha"},`+
			`{"identifier":"b"},{"identifier":"c","title":"Gamma"}]}`)
	})}

	req := list.ListRequest{IncludeResource: true, ResourceSchema: s, ResourceIdentitySchema: ident}
	var stream list.ListResultsStream
	l.List(ctx, req, &stream)
	var names []string
	var identities []string
	stream.Results(func(result list.ListResult) bool {
		var identity blueprintIdentityModel
		if diags := result.Identity.Get(ctx, &identity); diags.HasError() {
			t.Fatalf("identity: %v", diags)
		}
		names = append(names, result.DisplayName)
		identities = append(identities, identity.Identifier.ValueString())
		var model blueprintResourceModel
		if diags := result.Resource.Get(ctx, &model); diags.HasError() || model.Identifier.ValueString() != identity.Identifier.ValueString() {
			t.Fatalf("resource = %+v, diags = %v, want the blueprint when IncludeResource is true", model, diags)
		}
		return len(names) < 2
	})
	if !reflect.DeepEqual(identities, []string{"a", "b"}) || !reflect.DeepEqual(names, []string{"Alpha", "b"}) {
		t.Fatalf("identities = %v, names = %v, want a and b: `_team` skipped, title else identifier, stop when push returns false", identities, names)
	}

	req.IncludeResource = false
	stream = list.ListResultsStream{}
	l.List(ctx, req, &stream)
	stream.Results(func(result list.ListResult) bool {
		if !result.Resource.Raw.IsNull() {
			t.Error("the resource value must be left out when IncludeResource is false")
		}
		return true
	})
}
