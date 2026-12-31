// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// aiSkillCreatedJSON is the create response of aiSkillFullEntityJSON: team as a string, no blueprint and no
// relations.
func aiSkillCreatedJSON() string {
	created := strings.Replace(aiSkillFullEntityJSON, `"team":["platform"]`, `"team":"platform"`, 1)
	created = strings.Replace(created, `"blueprint":"_ai_skill","relations":{"owner":"someone"},`, "", 1)
	return created
}

// aiSkillProbePlan is the plan for creating the full entity: configured values are known.
func aiSkillProbePlan(t *testing.T) aiSkillModel {
	t.Helper()
	return aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))
}

// aiSkillProbeConfigValue builds a config object for a schema type: every attribute null except the given ones.
func aiSkillProbeConfigValue(t *testing.T, typ tftypes.Type, values map[string]string) tftypes.Value {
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

func aiSkillProbeServer(t *testing.T) tfprotov6.ProviderServer {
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

func aiSkillProbeErrors(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return out
}

// TestReviewAiSkill_CreateReadParity: the state written by the real Create equals the state of the real Read
// and of ImportState followed by Read, with different create and get response shapes.
func TestReviewAiSkill_CreateReadParity(t *testing.T) {
	created := aiSkillEntityBody(aiSkillCreatedJSON())
	fetched := aiSkillEntityBody(aiSkillFullEntityJSON)
	if created == fetched {
		t.Fatal("the fixtures must differ")
	}

	c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			aiSkillWriteJSON(w, http.StatusCreated, created)
			return
		}
		aiSkillWriteJSON(w, http.StatusOK, fetched)
	})
	r := &aiSkillResource{client: c}

	createResp := aiSkillRunCreate(t, r, aiSkillProbePlan(t))
	if createResp.Diagnostics.HasError() {
		t.Fatal(createResp.Diagnostics)
	}

	readResp := aiSkillRunRead(t, r, createResp.State, createResp.Identity)
	if readResp.Diagnostics.HasError() {
		t.Fatal(readResp.Diagnostics)
	}
	if !createResp.State.Raw.Equal(readResp.State.Raw) {
		t.Errorf("Create state != Read state:\n%s\n%s", createResp.State.Raw, readResp.State.Raw)
	}

	importResp := aiSkillRunImport(r, "example", nil)
	if importResp.Diagnostics.HasError() {
		t.Fatal(importResp.Diagnostics)
	}
	importRead := aiSkillRunRead(t, r, importResp.State, importResp.Identity)
	if importRead.Diagnostics.HasError() {
		t.Fatal(importRead.Diagnostics)
	}
	if !createResp.State.Raw.Equal(importRead.State.Raw) {
		t.Errorf("Create state != ImportState+Read state:\n%s\n%s", createResp.State.Raw, importRead.State.Raw)
	}

	got := aiSkillStateOf(t, createResp.State)
	if got.Teams.IsNull() || len(got.Teams.Elements()) != 1 || got.Files.IsNull() || got.Metadata.IsNull() || got.ExposeThroughPortAI.IsNull() {
		t.Errorf("teams, files, metadata and the flags must be in state: %+v", got)
	}
}

// TestReviewAiSkill_EmptyServerValues: {}, [], null and "" values Port adds give null state for every Optional
// attribute, and never the strings "{}", "[]" or "null".
func TestReviewAiSkill_EmptyServerValues(t *testing.T) {
	raw := `{"identifier":"example","title":"","icon":null,"team":[],"properties":{"name":"example","description":"d","instructions":"","license":null,"compatibility":"","allowed_tools":null,"metadata":{},"files":[],"expose_through_port_ai":true,"expose_through_port_mcp":true}}`
	c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		aiSkillWriteJSON(w, http.StatusOK, aiSkillEntityBody(raw))
	})
	prior := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))
	resp := aiSkillRunRead(t, &aiSkillResource{client: c}, aiSkillTestState(t, &prior), aiSkillTestIdentity(t, "example"))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	got := aiSkillStateOf(t, resp.State)

	nulls := map[string]bool{
		"title": got.Title.IsNull(), "icon": got.Icon.IsNull(), "teams": got.Teams.IsNull(),
		"instructions": got.Instructions.IsNull(), "license": got.License.IsNull(), "compatibility": got.Compatibility.IsNull(),
		"allowed_tools": got.AllowedTools.IsNull(), "metadata": got.Metadata.IsNull(), "files": got.Files.IsNull(),
	}
	for name, isNull := range nulls {
		if !isNull {
			t.Errorf("%s must be null for an empty server value", name)
		}
	}
	text := resp.State.Raw.String()
	for _, bad := range []string{"\"{}\"", "\"[]\"", "\"null\""} {
		if strings.Contains(text, bad) {
			t.Errorf("state contains the string %s: %s", bad, text)
		}
	}
}

// aiSkillPlanModifierNames lists the plan modifier types of every attribute of the resource schema.
func aiSkillPlanModifierNames(res schema.Schema) map[string][]string {
	out := map[string][]string{}
	for name, a := range res.Attributes {
		var mods []string
		switch v := a.(type) {
		case schema.StringAttribute:
			for _, m := range v.PlanModifiers {
				mods = append(mods, fmt.Sprintf("%T", m))
			}
		case schema.BoolAttribute:
			for _, m := range v.PlanModifiers {
				mods = append(mods, fmt.Sprintf("%T", m))
			}
		case schema.SetAttribute:
			for _, m := range v.PlanModifiers {
				mods = append(mods, fmt.Sprintf("%T", m))
			}
		case schema.ListNestedAttribute:
			for _, m := range v.PlanModifiers {
				mods = append(mods, fmt.Sprintf("%T", m))
			}
		}
		out[name] = mods
	}
	return out
}

// TestReviewAiSkill_VolatileValues: the register has no attribute that Port changes on write or derives from
// other objects (the schema has no timestamps), so no attribute carries UseStateForUnknown. An update plan that
// changes only description keeps every configured value, and the server-defaulted flags are never promised:
// they are unknown in the plan and are not sent (TestAiSkillPatchBody).
func TestReviewAiSkill_VolatileValues(t *testing.T) {
	ctx := context.Background()
	server := aiSkillProbeServer(t)
	res := aiSkillResourceSchema(ctx)

	for name, mods := range aiSkillPlanModifierNames(res) {
		for _, m := range mods {
			if strings.Contains(strings.ToLower(m), "usestateforunknown") {
				t.Errorf("attribute %s must not use UseStateForUnknown, got %s", name, m)
			}
		}
	}

	prior := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))
	proposed := prior
	proposed.Description = types.StringValue("A changed description")

	config := proposed
	config.ExposeThroughPortAI = types.BoolNull()
	config.ExposeThroughPortMCP = types.BoolNull()

	priorRaw := aiSkillTestState(t, &prior).Raw
	typ := priorRaw.Type()
	dv := func(m *aiSkillModel) *tfprotov6.DynamicValue {
		v, err := tfprotov6.NewDynamicValue(typ, aiSkillTestState(t, m).Raw)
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
		TypeName: "port_ai_skill", PriorState: &priorDV, ProposedNewState: dv(&proposed), Config: dv(&config),
	})
	if err != nil {
		t.Fatal(err)
	}
	if errs := aiSkillProbeErrors(resp.Diagnostics); len(errs) != 0 {
		t.Fatalf("plan errors: %v", errs)
	}
	plannedRaw, err := resp.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	var planned aiSkillModel
	if diags := (tfsdk.Plan{Schema: res, Raw: plannedRaw}).Get(ctx, &planned); diags.HasError() {
		t.Fatal(diags)
	}

	if !planned.Description.Equal(proposed.Description) {
		t.Errorf("description = %s, want the configured value", planned.Description)
	}
	same := map[string]bool{
		"identifier": planned.Identifier.Equal(prior.Identifier), "name": planned.Name.Equal(prior.Name),
		"title": planned.Title.Equal(prior.Title), "icon": planned.Icon.Equal(prior.Icon), "teams": planned.Teams.Equal(prior.Teams),
		"instructions": planned.Instructions.Equal(prior.Instructions), "license": planned.License.Equal(prior.License),
		"compatibility": planned.Compatibility.Equal(prior.Compatibility), "allowed_tools": planned.AllowedTools.Equal(prior.AllowedTools),
		"metadata": planned.Metadata.Equal(prior.Metadata), "files": planned.Files.Equal(prior.Files),
	}
	for name, ok := range same {
		if !ok {
			t.Errorf("%s must keep its state value in an update plan that changes only description", name)
		}
	}
	for _, flag := range []struct {
		name           string
		planned, state types.Bool
	}{
		{"expose_through_port_ai", planned.ExposeThroughPortAI, prior.ExposeThroughPortAI},
		{"expose_through_port_mcp", planned.ExposeThroughPortMCP, prior.ExposeThroughPortMCP},
	} {
		if !flag.planned.IsUnknown() && !flag.planned.Equal(flag.state) {
			t.Errorf("%s = %s, want unknown (server-defaulted) or the stored value %s", flag.name, flag.planned, flag.state)
		}
	}
}

// TestReviewAiSkill_NotFound: Read on 404 sets the identity from prior state, removes the state and warns naming
// the identifier; Delete on 404 succeeds and never removes the resource from state itself.
func TestReviewAiSkill_NotFound(t *testing.T) {
	c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		aiSkillWriteJSON(w, http.StatusNotFound, aiSkillErrorBody("entity not found"))
	})
	r := &aiSkillResource{client: c}
	prior := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))

	read := aiSkillRunRead(t, r, aiSkillTestState(t, &prior), aiSkillEmptyIdentity())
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
	if got := aiSkillIdentityOf(t, read.Identity); got != "example" {
		t.Errorf("identity = %q, want it set from prior state before removal", got)
	}

	del := aiSkillRunDelete(t, r, prior)
	if del.Diagnostics.HasError() {
		t.Errorf("Delete on 404 must succeed: %v", del.Diagnostics)
	}
	if del.State.Raw.IsNull() {
		t.Error("Delete must never remove the resource from state itself")
	}
}

// TestReviewAiSkill_WriteBody: create never upserts, every request stays under the _ai_skill entities path, update
// is one PATCH of the changed fields, nothing is PUT, no GET precedes a write, delete never cascades, and a
// property and a relation the resource does not manage are never named in any body.
func TestReviewAiSkill_WriteBody(t *testing.T) {
	changed := strings.Replace(aiSkillFullEntityJSON, `"description":"An example skill"`, `"description":"A changed description"`, 1)
	c, rec := newAiSkillTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			aiSkillWriteJSON(w, http.StatusCreated, aiSkillEntityBody(aiSkillCreatedJSON()))
		case http.MethodPatch:
			aiSkillWriteJSON(w, http.StatusOK, aiSkillEntityBody(changed))
		default:
			aiSkillWriteJSON(w, http.StatusOK, `{"ok":true}`)
		}
	})
	r := &aiSkillResource{client: c}

	createResp := aiSkillRunCreate(t, r, aiSkillProbePlan(t))
	if createResp.Diagnostics.HasError() {
		t.Fatal(createResp.Diagnostics)
	}
	state := aiSkillStateOf(t, createResp.State)

	plan := state
	plan.Description = types.StringValue("A changed description")
	plan.ExposeThroughPortAI = types.BoolUnknown()
	plan.ExposeThroughPortMCP = types.BoolUnknown()
	updateResp := aiSkillRunUpdate(t, r, plan, state)
	if updateResp.Diagnostics.HasError() {
		t.Fatal(updateResp.Diagnostics)
	}
	if got := aiSkillStateOf(t, updateResp.State).Description.ValueString(); got != "A changed description" {
		t.Errorf("state description = %q, want the response value", got)
	}

	if del := aiSkillRunDelete(t, r, state); del.Diagnostics.HasError() {
		t.Fatal(del.Diagnostics)
	}

	seen := rec.all()
	wantMethods := []string{http.MethodPost, http.MethodPatch, http.MethodDelete}
	if len(seen) != len(wantMethods) {
		t.Fatalf("requests = %+v, want exactly POST, PATCH, DELETE (no GET before a write)", seen)
	}
	for i, s := range seen {
		if s.Method != wantMethods[i] {
			t.Errorf("request %d is %s, want %s", i, s.Method, wantMethods[i])
		}
		if !strings.HasPrefix(s.Path, "/v1/blueprints/_ai_skill/entities") {
			t.Errorf("request %d path %s is outside the _ai_skill entities", i, s.Path)
		}
		for _, foreign := range []string{"x_custom", "relations", "owner"} {
			if strings.Contains(s.Body, foreign) {
				t.Errorf("request %d body names the unmanaged key %q: %s", i, foreign, s.Body)
			}
		}
	}
	if seen[0].Query != "upsert=false" {
		t.Errorf("create query = %q, want upsert=false", seen[0].Query)
	}
	if want := `{"properties":{"description":"A changed description"}}`; seen[1].Body != want {
		t.Errorf("update body = %s, want only the changed field %s", seen[1].Body, want)
	}
	if seen[2].Query != "delete_dependents=false" {
		t.Errorf("delete query = %q, want delete_dependents=false", seen[2].Query)
	}
}

// TestReviewAiSkill_MinimalConfig: a config with only the required attributes validates, plans and converts, for
// the resource and the data source.
func TestReviewAiSkill_MinimalConfig(t *testing.T) {
	ctx := context.Background()
	server := aiSkillProbeServer(t)

	resourceType := aiSkillResourceSchema(ctx).Type().TerraformType(ctx)
	config := aiSkillProbeConfigValue(t, resourceType, map[string]string{"identifier": "example", "name": "example", "description": "An example skill"})
	configDV, err := tfprotov6.NewDynamicValue(resourceType, config)
	if err != nil {
		t.Fatal(err)
	}
	validate, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_ai_skill", Config: &configDV})
	if err != nil {
		t.Fatal(err)
	}
	if errs := aiSkillProbeErrors(validate.Diagnostics); len(errs) != 0 {
		t.Fatalf("ValidateResourceConfig: %v", errs)
	}

	priorDV, err := tfprotov6.NewDynamicValue(resourceType, tftypes.NewValue(resourceType, nil))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: "port_ai_skill", PriorState: &priorDV, ProposedNewState: &configDV, Config: &configDV,
	})
	if err != nil {
		t.Fatal(err)
	}
	if errs := aiSkillProbeErrors(plan.Diagnostics); len(errs) != 0 {
		t.Fatalf("PlanResourceChange: %v", errs)
	}
	plannedRaw, err := plan.PlannedState.Unmarshal(resourceType)
	if err != nil {
		t.Fatal(err)
	}
	var planned aiSkillModel
	if diags := (tfsdk.Plan{Schema: aiSkillResourceSchema(ctx), Raw: plannedRaw}).Get(ctx, &planned); diags.HasError() {
		t.Fatalf("req.Plan.Get: %v", diags)
	}
	if !planned.Files.IsNull() || !planned.Metadata.IsNull() || !planned.Teams.IsNull() || !planned.ExposeThroughPortAI.IsUnknown() || !planned.ExposeThroughPortMCP.IsUnknown() {
		t.Errorf("planned minimal config: files=%s metadata=%s teams=%s flags=%s/%s", planned.Files, planned.Metadata, planned.Teams, planned.ExposeThroughPortAI, planned.ExposeThroughPortMCP)
	}

	dsType := aiSkillDataSourceSchema().Type().TerraformType(ctx)
	dsConfig := aiSkillProbeConfigValue(t, dsType, map[string]string{"identifier": "example"})
	dsDV, err := tfprotov6.NewDynamicValue(dsType, dsConfig)
	if err != nil {
		t.Fatal(err)
	}
	dsValidate, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_ai_skill", Config: &dsDV})
	if err != nil {
		t.Fatal(err)
	}
	if errs := aiSkillProbeErrors(dsValidate.Diagnostics); len(errs) != 0 {
		t.Fatalf("ValidateDataResourceConfig: %v", errs)
	}

	// The data source Read converts the minimal config.
	c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		aiSkillWriteJSON(w, http.StatusOK, aiSkillEntityBody(aiSkillFullEntityJSON))
	})
	ds := &aiSkillDataSource{client: c}
	readResp := &datasource.ReadResponse{State: tfsdk.State{Schema: aiSkillDataSourceSchema(), Raw: tftypes.NewValue(dsType, nil)}}
	ds.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: aiSkillDataSourceSchema(), Raw: dsConfig}}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("data source Read: %v", readResp.Diagnostics)
	}
	var got aiSkillDataSourceModel
	if diags := readResp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.Name.ValueString() != "example" || got.Instructions.IsNull() || got.Files.IsNull() || len(got.Files.Elements()) != 2 || got.Metadata.IsNull() {
		t.Errorf("data source state = %+v", got)
	}
}

// TestReviewAiSkill_DataSourceNotFound: an unknown identifier is an error naming it, never an empty result.
func TestReviewAiSkill_DataSourceNotFound(t *testing.T) {
	ctx := context.Background()
	c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		aiSkillWriteJSON(w, http.StatusNotFound, aiSkillErrorBody("not found"))
	})
	dsType := aiSkillDataSourceSchema().Type().TerraformType(ctx)
	dsConfig := aiSkillProbeConfigValue(t, dsType, map[string]string{"identifier": "missing-one"})
	ds := &aiSkillDataSource{client: c}
	readResp := &datasource.ReadResponse{State: tfsdk.State{Schema: aiSkillDataSourceSchema(), Raw: tftypes.NewValue(dsType, nil)}}
	ds.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: aiSkillDataSourceSchema(), Raw: dsConfig}}, readResp)
	if !readResp.Diagnostics.HasError() || !strings.Contains(aiSkillDiagText(readResp.Diagnostics), "missing-one") {
		t.Errorf("want an error naming the identifier, got %s", aiSkillDiagText(readResp.Diagnostics))
	}
	if !readResp.State.Raw.IsNull() {
		t.Error("a missing skill must not write data source state")
	}
}
