// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// webhookDiff lists the attributes in which two models differ.
func webhookDiff(a, b webhookModel) []string {
	var out []string
	check := func(name string, equal bool) {
		if !equal {
			out = append(out, name)
		}
	}
	check("identifier", a.Identifier.Equal(b.Identifier))
	check("title", a.Title.Equal(b.Title))
	check("description", a.Description.Equal(b.Description))
	check("icon", a.Icon.Equal(b.Icon))
	check("enabled", a.Enabled.Equal(b.Enabled))
	check("integration_type", a.IntegrationType.Equal(b.IntegrationType))
	check("mappings", a.Mappings.Equal(b.Mappings))
	check("security", a.Security.Equal(b.Security))
	check("webhook_key", a.WebhookKey.Equal(b.WebhookKey))
	check("url", a.URL.Equal(b.URL))
	check("created_at", a.CreatedAt.Equal(b.CreatedAt))
	check("created_by", a.CreatedBy.Equal(b.CreatedBy))
	check("updated_at", a.UpdatedAt.Equal(b.UpdatedAt))
	check("updated_by", a.UpdatedBy.Equal(b.UpdatedBy))
	return out
}

// webhookParityPlan is a create plan with every kind of value the flatten handles.
func webhookParityPlan() webhookModel {
	plan := webhookNullModel()
	plan.Identifier = types.StringValue("parity-hook")
	plan.Title = types.StringValue("Parity")
	plan.Description = types.StringValue("Parity webhook")
	plan.Icon = types.StringValue("Github")
	plan.Enabled = types.BoolValue(true)
	entity := webhookTestEntity(".body.id")
	entity.Title = types.StringValue(".body.name")
	entity.Properties = webhookTestStringMap(map[string]string{"url": ".body.url"})
	entity.Relations = webhookTestStringMap(map[string]string{"team": `{"combinator":"and","rules":[{"operator":"=","property":"x","value":"y"}]}`})
	plan.Mappings = webhookTestMappings(webhookTestMapping("service", entity))
	plan.Security = webhookTestSecurity("x-signature", "sha256", 0)
	return plan
}

func TestReviewWebhook_CreateReadParity(t *testing.T) {
	ctx := context.Background()
	fake := newWebhookFakePort()
	r := &webhookResource{client: webhookTestClient(t, fake)}
	plan := webhookParityPlan()

	createResp, created := webhookTestCreate(t, r, plan, plan)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", createResp.Diagnostics.Errors())
	}

	// Read of the state Create wrote.
	readResp, read := webhookTestRead(t, r, created)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("Read: %v", readResp.Diagnostics.Errors())
	}
	if diff := webhookDiff(created, read); len(diff) > 0 {
		t.Fatalf("Create and Read differ in %v:\ncreate %+v\nread   %+v", diff, created, read)
	}

	// ImportState, then the Read the framework runs after it.
	importResp := &resource.ImportStateResponse{State: tfsdk.State{Schema: webhookResourceSchema(), Raw: tftypes.NewValue(webhookResourceSchema().Type().TerraformType(ctx), nil)}, Identity: webhookTestIdentity(t)}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "parity-hook"}, importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", importResp.Diagnostics.Errors())
	}
	var seeded webhookModel
	if diags := importResp.State.Get(ctx, &seeded); diags.HasError() {
		t.Fatalf("import state: %v", diags)
	}
	importedResp, imported := webhookTestRead(t, r, seeded)
	if importedResp.Diagnostics.HasError() {
		t.Fatalf("Read after import: %v", importedResp.Diagnostics.Errors())
	}
	if diff := webhookDiff(created, imported); len(diff) > 0 {
		t.Fatalf("Create and import+Read differ in %v:\ncreate %+v\nimport %+v", diff, created, imported)
	}
}

func TestReviewWebhook_EmptyServerValues(t *testing.T) {
	fake := newWebhookFakePort()
	fake.view = func(hook map[string]any) map[string]any {
		hook["description"], hook["icon"] = "", ""
		hook["security"] = map[string]any{}
		if mappings, ok := hook["mappings"].([]any); ok {
			for _, item := range mappings {
				if entity, ok := item.(map[string]any)["entity"].(map[string]any); ok {
					entity["properties"], entity["relations"] = map[string]any{}, map[string]any{}
				}
			}
		}
		return hook
	}
	r := &webhookResource{client: webhookTestClient(t, fake)}
	plan := webhookNullModel()
	plan.Identifier = types.StringValue("empty-hook")
	plan.Title = types.StringValue("Empty")
	plan.Mappings = webhookTestMappings(webhookTestMapping("service", webhookTestEntity(".body.id")))

	resp, state := webhookTestCreate(t, r, plan, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics.Errors())
	}
	if !state.Description.IsNull() || !state.Icon.IsNull() || !state.Security.IsNull() {
		t.Fatalf("empty description, icon or security must be null: %+v", state)
	}
	var mappings []webhookMappingModel
	if diags := state.Mappings.ElementsAs(context.Background(), &mappings, false); diags.HasError() || len(mappings) != 1 {
		t.Fatalf("mappings: %v %v", diags, mappings)
	}
	var entity webhookEntityModel
	if diags := mappings[0].Entity.As(context.Background(), &entity, basetypes.ObjectAsOptions{}); diags.HasError() {
		t.Fatalf("entity: %v", diags)
	}
	if !entity.Properties.IsNull() || !entity.Relations.IsNull() {
		t.Fatalf("empty properties and relations must be null: %+v", entity)
	}

	// Empty mappings from Port are null, and kept empty only when the prior value was an empty list.
	fake.view = func(hook map[string]any) map[string]any {
		hook["mappings"], hook["description"] = []any{}, ""
		return hook
	}
	_, nullMappings := webhookTestRead(t, r, state)
	if !nullMappings.Mappings.IsNull() {
		t.Fatalf("mappings [] with a null prior must be null, got %v", nullMappings.Mappings)
	}
	kept := state
	kept.Mappings = types.ListValueMust(webhookMappingObjectType(), nil)
	kept.Description = types.StringValue("")
	_, keptState := webhookTestRead(t, r, kept)
	if keptState.Mappings.IsNull() || len(keptState.Mappings.Elements()) != 0 || keptState.Description.ValueString() != "" || keptState.Description.IsNull() {
		t.Fatalf("an empty prior mappings list and description must be kept, got %v / %v", keptState.Mappings, keptState.Description)
	}
	for _, text := range []string{state.Description.String(), state.Security.String()} {
		if strings.Contains(text, "\"{}\"") || strings.Contains(text, "\"null\"") {
			t.Fatalf("state holds a serialised empty value: %s", text)
		}
	}
}

func TestReviewWebhook_VolatileValues(t *testing.T) {
	attrs := webhookResourceSchema().Attributes
	for _, name := range []string{"updated_at", "updated_by"} {
		if modifiers := attrs[name].(schema.StringAttribute).PlanModifiers; len(modifiers) != 0 {
			t.Fatalf("%s must not carry a plan modifier (UseStateForUnknown), got %d", name, len(modifiers))
		}
	}
	for _, name := range []string{"webhook_key", "url", "created_at", "created_by"} {
		if modifiers := attrs[name].(schema.StringAttribute).PlanModifiers; len(modifiers) != 1 {
			t.Fatalf("%s must keep its state with UseStateForUnknown, got %d plan modifiers", name, len(modifiers))
		}
	}
	for _, name := range []string{"enabled", "integration_type"} {
		if attrs[name].(interface{ IsComputed() bool }).IsComputed() == false {
			t.Fatalf("%s must be computed", name)
		}
	}

	// A write bumps updated_at and updated_by and keeps webhook_key, url and the creation audit.
	fake := newWebhookFakePort()
	r := &webhookResource{client: webhookTestClient(t, fake)}
	plan := webhookNullModel()
	plan.Identifier = types.StringValue("volatile-hook")
	plan.Title = types.StringValue("Volatile")
	_, created := webhookTestCreate(t, r, plan, plan)
	next := created
	next.Title = types.StringValue("Volatile v2")
	next.UpdatedAt, next.UpdatedBy = webhookUnknownComputed(next).UpdatedAt, types.StringUnknown()
	resp, updated := webhookTestUpdate(t, r, next, created, created)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics.Errors())
	}
	if updated.UpdatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("updated_at must change on write: %v", updated.UpdatedAt)
	}
	if !updated.WebhookKey.Equal(created.WebhookKey) || !updated.URL.Equal(created.URL) || !updated.CreatedAt.Equal(created.CreatedAt) || !updated.CreatedBy.Equal(created.CreatedBy) {
		t.Fatalf("webhook_key, url and the creation audit must not change: %+v vs %+v", created, updated)
	}
}

func TestReviewWebhook_NotFound(t *testing.T) {
	ctx := context.Background()
	fake := newWebhookFakePort()
	r := &webhookResource{client: webhookTestClient(t, fake)}
	prior := webhookNullModel()
	prior.Identifier = types.StringValue("missing-hook")
	prior.Title = types.StringValue("Missing")

	resp, _ := webhookTestRead(t, r, prior)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read of a missing webhook must not error: %v", resp.Diagnostics.Errors())
	}
	if resp.Diagnostics.WarningsCount() != 1 || !strings.Contains(resp.Diagnostics.Warnings()[0].Detail(), "missing-hook") || !strings.Contains(resp.Diagnostics.Warnings()[0].Detail(), "port_webhook") {
		t.Fatalf("expected one warning naming port_webhook and the identifier, got %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("state must be removed")
	}
	var identity webhookIdentityModel
	if diags := resp.Identity.Get(ctx, &identity); diags.HasError() || identity.Identifier.ValueString() != "missing-hook" {
		t.Fatalf("identity must equal the prior identifier: %v %v", identity, diags)
	}

	state := webhookTestState(t, prior)
	del := &resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, del)
	if del.Diagnostics.HasError() {
		t.Fatalf("Delete of a missing webhook must succeed: %v", del.Diagnostics.Errors())
	}
	if del.State.Raw.IsNull() {
		t.Fatal("Delete must not call RemoveResource")
	}
}

// webhookNoNulls fails when a request body holds a JSON null anywhere.
func webhookNoNulls(t *testing.T, where string, value any) {
	t.Helper()
	switch typed := value.(type) {
	case nil:
		t.Fatalf("%s holds a null", where)
	case map[string]any:
		for key, item := range typed {
			webhookNoNulls(t, where+"."+key, item)
		}
	case []any:
		for i, item := range typed {
			webhookNoNulls(t, where+"[]", item)
			_ = i
		}
	}
}

func TestReviewWebhook_WriteBody(t *testing.T) {
	fake := newWebhookFakePort()
	r := &webhookResource{client: webhookTestClient(t, fake)}
	plan := webhookParityPlan()
	resp, created := webhookTestCreate(t, r, plan, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics.Errors())
	}
	var post *webhookRecordedRequest
	for _, request := range fake.log() {
		if request.Method == "POST" {
			request := request
			post = &request
		}
	}
	if post == nil {
		t.Fatal("no POST was sent")
	}
	if strings.Contains(post.Query, "upsert") {
		t.Fatalf("create must never upsert: %q", post.Query)
	}
	webhookNoNulls(t, "create body", post.Body)
	if _, ok := post.Body["security"].(map[string]any)["secret"]; ok {
		t.Fatalf("no secret is configured, so none may be sent: %v", post.Body["security"])
	}
	if post.Body["enabled"] != true || post.Body["title"] != "Parity" {
		t.Fatalf("create body: %v", post.Body)
	}

	// Update: change the title, remove the description and the icon and clear the mappings.
	next := created
	next.Title = types.StringValue("Parity v2")
	next.Description, next.Icon = types.StringNull(), types.StringNull()
	next.Mappings = types.ListNull(webhookMappingObjectType())
	next.UpdatedAt, next.UpdatedBy = webhookUnknownComputed(next).UpdatedAt, types.StringUnknown()
	if upd, _ := webhookTestUpdate(t, r, next, created, next); upd.Diagnostics.HasError() {
		t.Fatalf("Update: %v", upd.Diagnostics.Errors())
	}
	var patch *webhookRecordedRequest
	for _, request := range fake.log() {
		switch request.Method {
		case "PUT":
			t.Fatal("update must never PUT")
		case "PATCH":
			request := request
			patch = &request
		}
	}
	if patch == nil || patch.Path != "/v1/webhooks/parity-hook" {
		t.Fatalf("expected a PATCH of the webhook, got %v", patch)
	}
	if _, ok := patch.Body["identifier"]; ok {
		t.Fatalf("PATCH must never send the identifier: %v", patch.Body)
	}
	want := map[string]any{"title": "Parity v2", "description": "", "icon": "", "mappings": []any{}, "enabled": true}
	if encoded, _ := json.Marshal(patch.Body); string(encoded) != mustJSON(want) {
		t.Fatalf("PATCH sends only the changed keys and enabled:\n got %s\nwant %s", encoded, mustJSON(want))
	}
	if fake.count("GET") < 2 {
		t.Fatal("state must come from a GET after each write")
	}
}

func mustJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// webhookEmptyValue is a protocol value of type typ with every attribute null.
func webhookConfigValue(t *testing.T, typ tftypes.Type, set map[string]tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	object, ok := typ.(tftypes.Object)
	if !ok {
		t.Fatalf("not an object type: %v", typ)
	}
	values := map[string]tftypes.Value{}
	for name, attrType := range object.AttributeTypes {
		values[name] = tftypes.NewValue(attrType, nil)
	}
	for name, value := range set {
		values[name] = value
	}
	dynamic, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, values))
	if err != nil {
		t.Fatal(err)
	}
	return &dynamic
}

func TestReviewWebhook_MinimalConfig(t *testing.T) {
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	ctx := context.Background()
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, diag := range schemas.Diagnostics {
		t.Fatalf("schema: %s %s", diag.Summary, diag.Detail)
	}
	resourceSchema, ok := schemas.ResourceSchemas["port_webhook"]
	if !ok {
		t.Fatal("port_webhook is not registered")
	}
	dataSchema, ok := schemas.DataSourceSchemas["port_webhook"]
	if !ok {
		t.Fatal("data source port_webhook is not registered")
	}
	noErrors := func(what string, diags []*tfprotov6.Diagnostic) {
		t.Helper()
		for _, diag := range diags {
			if diag.Severity == tfprotov6.DiagnosticSeverityError {
				t.Fatalf("%s: %s: %s", what, diag.Summary, diag.Detail)
			}
		}
	}

	typ := resourceSchema.ValueType()
	config := webhookConfigValue(t, typ, map[string]tftypes.Value{"title": tftypes.NewValue(tftypes.String, "Minimal")})
	valid, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_webhook", Config: config})
	if err != nil {
		t.Fatal(err)
	}
	noErrors("validate", valid.Diagnostics)
	prior := webhookConfigValue(t, typ, nil)
	nullState, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, nil))
	if err != nil {
		t.Fatal(err)
	}
	planned, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{TypeName: "port_webhook", PriorState: &nullState, ProposedNewState: config, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	noErrors("plan", planned.Diagnostics)
	_ = prior
	plannedValue, err := planned.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]tftypes.Value
	if err := plannedValue.As(&fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"identifier", "enabled", "webhook_key", "url"} {
		if fields[name].IsKnown() {
			t.Fatalf("%s must be unknown in the create plan, got %v", name, fields[name])
		}
	}
	var title string
	if err := fields["title"].As(&title); err != nil || title != "Minimal" {
		t.Fatalf("title = %q, %v", title, err)
	}
	var model webhookModel
	state := tfsdk.Plan{Schema: webhookResourceSchema(), Raw: plannedValue}
	if diags := state.Get(ctx, &model); diags.HasError() {
		t.Fatalf("the plan does not convert: %v", diags)
	}

	dataConfig := webhookConfigValue(t, dataSchema.ValueType(), map[string]tftypes.Value{"identifier": tftypes.NewValue(tftypes.String, "minimal")})
	dataValid, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_webhook", Config: dataConfig})
	if err != nil {
		t.Fatal(err)
	}
	noErrors("data source validate", dataValid.Diagnostics)
}
