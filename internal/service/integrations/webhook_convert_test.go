// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"strings"
	"testing"

	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func TestWebhookEnabledHasNoProviderDefault(t *testing.T) {
	enabled := webhookResourceSchema().Attributes["enabled"].(schema.BoolAttribute)
	if !enabled.Optional || !enabled.Computed || enabled.Default != nil {
		t.Fatalf("enabled must be Optional+Computed with no provider default (Port defaults it to true): %+v", enabled)
	}
	ctx := context.Background()

	plan := webhookUnknownComputed(webhookNullModel())
	plan.Title = types.StringValue("T")
	body, diags := webhookExpandCreate(ctx, plan, types.StringNull())
	if diags.HasError() || body["enabled"] != true {
		t.Fatalf("an unknown enabled is sent as the API default true: %v %v", body, diags)
	}
	plan.Enabled = types.BoolValue(false)
	body, _ = webhookExpandCreate(ctx, plan, types.StringNull())
	if body["enabled"] != false {
		t.Fatalf("a configured false is sent as false: %v", body)
	}
	if _, ok := body["identifier"]; ok {
		t.Fatalf("an unknown identifier is not sent: %v", body)
	}
}

func TestWebhookSecretAttributesAreWriteOnly(t *testing.T) {
	security := webhookSecurityAttributes()
	secret := security["secret_wo"].(schema.StringAttribute)
	if !secret.WriteOnly || secret.Sensitive || secret.Computed || !secret.Optional {
		t.Fatalf("secret_wo must be Optional, WriteOnly and not Sensitive: %+v", secret)
	}
	version := security["secret_wo_version"].(schema.Int64Attribute)
	if version.WriteOnly || version.Sensitive || !version.Optional {
		t.Fatalf("secret_wo_version must be a plain optional counter: %+v", version)
	}
}

func TestWebhookExpandCreateSendsSecretOnlyWhenConfigured(t *testing.T) {
	ctx := context.Background()
	plan := webhookUnknownComputed(webhookNullModel())
	plan.Title = types.StringValue("T")
	plan.Security = webhookTestSecurity("x-sig", "sha256", 1)

	body, _ := webhookExpandCreate(ctx, plan, types.StringValue("s3cret"))
	security := body["security"].(map[string]any)
	if security["secret"] != "s3cret" || security["signatureHeaderName"] != "x-sig" || security["signatureAlgorithm"] != "sha256" {
		t.Fatalf("create security: %v", security)
	}
	if _, ok := security["signaturePrefix"]; ok {
		t.Fatalf("null settings are left out of a create body: %v", security)
	}
	body, _ = webhookExpandCreate(ctx, plan, types.StringNull())
	if _, ok := body["security"].(map[string]any)["secret"]; ok {
		t.Fatalf("no secret configured, none sent: %v", body["security"])
	}
}

func TestWebhookPatchRemovedValuesAreCleared(t *testing.T) {
	ctx := context.Background()
	state := webhookNullModel()
	state.Title, state.Description, state.Icon = types.StringValue("T"), types.StringValue("d"), types.StringValue("i")
	state.Enabled = types.BoolValue(true)
	state.Mappings = webhookTestMappings(webhookTestMapping("service", webhookTestEntity(".id")))
	plan := state
	plan.Description, plan.Icon, plan.Mappings = types.StringNull(), types.StringNull(), types.ListNull(webhookMappingObjectType())
	plan.Enabled, plan.IntegrationType = types.BoolUnknown(), types.StringUnknown()
	body, _ := webhookExpandPatch(ctx, plan, state, types.StringNull())
	if encoded, _ := json.Marshal(body); string(encoded) != `{"description":"","enabled":true,"icon":"","mappings":[]}` {
		t.Fatalf("removed values are cleared, the state enabled accompanies the write and other unknown computed values are not sent: %s", encoded)
	}
}

// TestWebhookPatchAlwaysCarriesEnabled guards the TestAccPortWebhook_update failure: Port applies the spec default
// (enabled: true) to a PATCH that omits enabled, so a title-only change of a disabled webhook re-enabled it.
func TestWebhookPatchAlwaysCarriesEnabled(t *testing.T) {
	ctx := context.Background()
	state := webhookNullModel()
	state.Title, state.Enabled = types.StringValue("T"), types.BoolValue(false)
	plan := state
	plan.Title = types.StringValue("T2")
	body, _ := webhookExpandPatch(ctx, plan, state, types.StringNull())
	if encoded, _ := json.Marshal(body); string(encoded) != `{"enabled":false,"title":"T2"}` {
		t.Fatalf("a configured disabled webhook must stay disabled on any write: %s", encoded)
	}
	plan.Enabled = types.BoolUnknown()
	body, _ = webhookExpandPatch(ctx, plan, state, types.StringNull())
	if body["enabled"] != false {
		t.Fatalf("an unknown planned enabled falls back to the state value: %v", body)
	}
	body, _ = webhookExpandPatch(ctx, state, state, types.StringNull())
	if len(body) != 0 {
		t.Fatalf("an unchanged plan sends nothing: %v", body)
	}
}

// webhookFlattenMappingsOf flattens a Port mappings array against a prior list and returns the mapping models.
func webhookFlattenMappingsOf(t *testing.T, raw string, prior types.List) []webhookMappingModel {
	t.Helper()
	ctx := context.Background()
	hook := &portclient.Webhook{Identifier: "h", Title: "T", Mappings: json.RawMessage(raw)}
	priorModel := webhookNullModel()
	priorModel.Mappings = prior
	model, diags := webhookFlatten(ctx, hook, "h", &priorModel, true)
	if diags.HasError() {
		t.Fatal(diags)
	}
	var mappings []webhookMappingModel
	if diags := model.Mappings.ElementsAs(ctx, &mappings, false); diags.HasError() {
		t.Fatal(diags)
	}
	return mappings
}

func webhookEntityOf(t *testing.T, mapping webhookMappingModel) webhookEntityModel {
	t.Helper()
	var entity webhookEntityModel
	if diags := mapping.Entity.As(context.Background(), &entity, basetypes.ObjectAsOptions{}); diags.HasError() {
		t.Fatal(diags)
	}
	return entity
}

// TestWebhookFlattenQueryObjects is V-A3c: a query object Port returns with another key order or spacing keeps the text
// of the configuration, a different value is written as canonical JSON, and a non-text property is JSON text.
func TestWebhookFlattenQueryObjects(t *testing.T) {
	configured := `{ "rules": [ {"property":"a","operator":"=","value":1} ], "combinator": "and" }`
	entity := webhookTestEntity(".body.id")
	entity.Relations = webhookTestStringMap(map[string]string{"team": configured})
	prior := webhookTestMappings(webhookTestMapping("service", entity))

	mappings := webhookFlattenMappingsOf(t, `[{"blueprint":"service","entity":{"identifier":".body.id","properties":{"n":3,"o":{"b":1,"a":2},"s":"text"},"relations":{"team":{"combinator":"and","rules":[{"value":1,"property":"a","operator":"="}]}}}}]`, prior)
	got := webhookEntityOf(t, mappings[0])
	if team := got.Relations.Elements()["team"].(types.String).ValueString(); team != configured {
		t.Fatalf("an equal query object must keep the configured text, got %s", team)
	}
	properties := got.Properties.Elements()
	for key, want := range map[string]string{"n": "3", "o": `{"a":2,"b":1}`, "s": "text"} {
		if value := properties[key].(types.String).ValueString(); value != want {
			t.Fatalf("property %s = %q, want %q", key, value, want)
		}
	}

	mappings = webhookFlattenMappingsOf(t, `[{"blueprint":"service","entity":{"identifier":".body.id","relations":{"team":{"combinator":"or","rules":[]}}}}]`, prior)
	got = webhookEntityOf(t, mappings[0])
	if team := got.Relations.Elements()["team"].(types.String).ValueString(); team != `{"combinator":"or","rules":[]}` {
		t.Fatalf("a different value is canonical JSON, got %s", team)
	}

	// Imported (no prior): canonical text.
	mappings = webhookFlattenMappingsOf(t, `[{"blueprint":"service","entity":{"identifier":{"rules":[],"combinator":"and"}}}]`, types.ListNull(webhookMappingObjectType()))
	if id := webhookEntityOf(t, mappings[0]).Identifier.ValueString(); id != `{"combinator":"and","rules":[]}` {
		t.Fatalf("an imported query object is canonical JSON, got %s", id)
	}
}

// TestWebhookFlattenQueryObjectEscapesLikeJsonencode is the F-3 regression: an imported query object holding <, > or &
// is written exactly as Terraform jsonencode() writes it (HTML-escaped, sorted keys), so the first plan is empty.
func TestWebhookFlattenQueryObjectEscapesLikeJsonencode(t *testing.T) {
	raw := `{"rules":[{"property":"a","operator":"\">\"","value":"x&y"},{"property":"b","operator":"\"<=\"","value":"<z>"}],"combinator":"\"and\""}`
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	for _, escape := range []string{"\\u003e", "\\u003c", "\\u0026"} {
		if !strings.Contains(string(want), escape) {
			t.Fatalf("test input must exercise %s: %s", escape, want)
		}
	}
	if got := webhookQueryText(json.RawMessage(raw), types.StringNull()); got.ValueString() != string(want) {
		t.Fatalf("query text with no prior = %s, want the jsonencode form %s", got.ValueString(), want)
	}
	if got := webhookPropertyText(json.RawMessage(raw)); got.ValueString() != string(want) {
		t.Fatalf("property text = %s, want the jsonencode form %s", got.ValueString(), want)
	}
	// A prior with the same value in another spelling is kept.
	prior := types.StringValue(`{ "combinator": "\"and\"", "rules": [{"property":"a","operator":"\">\"","value":"x&y"},{"property":"b","operator":"\"<=\"","value":"<z>"}] }`)
	if got := webhookQueryText(json.RawMessage(raw), prior); got.ValueString() != prior.ValueString() {
		t.Fatalf("an equal prior must be kept, got %s", got.ValueString())
	}
}

func TestWebhookFlattenOperationForms(t *testing.T) {
	cases := []struct {
		raw        string
		wantType   string
		wantDepend types.Bool
	}{
		{`"create"`, "create", types.BoolNull()},
		{`{"type":"create"}`, "create", types.BoolNull()},
		{`{"type":"delete","deleteDependents":true}`, "delete", types.BoolValue(true)},
		{`{"type":"delete","deleteDependents":false}`, "delete", types.BoolValue(false)},
	}
	for _, c := range cases {
		mappings := webhookFlattenMappingsOf(t, `[{"blueprint":"b","operation":`+c.raw+`,"entity":{"identifier":"i"}}]`, types.ListNull(webhookMappingObjectType()))
		var operation webhookOperationModel
		if diags := mappings[0].Operation.As(context.Background(), &operation, basetypes.ObjectAsOptions{}); diags.HasError() {
			t.Fatalf("%s: %v", c.raw, diags)
		}
		if operation.Type.ValueString() != c.wantType || !operation.DeleteDependents.Equal(c.wantDepend) {
			t.Fatalf("operation %s flattened to %+v", c.raw, operation)
		}
	}
	mappings := webhookFlattenMappingsOf(t, `[{"blueprint":"b","entity":{"identifier":"i"}}]`, types.ListNull(webhookMappingObjectType()))
	if !mappings[0].Operation.IsNull() {
		t.Fatalf("an omitted operation is null: %v", mappings[0].Operation)
	}
}

func webhookAttributePaths(prefix string, attrs map[string]any) []string {
	var out []string
	for name, attribute := range attrs {
		full := prefix + name
		out = append(out, full)
		switch typed := attribute.(type) {
		case schema.ListNestedAttribute:
			out = append(out, webhookAttributePaths(full+".", webhookAnyMap(typed.NestedObject.Attributes))...)
		case schema.SingleNestedAttribute:
			out = append(out, webhookAttributePaths(full+".", webhookAnyMap(typed.Attributes))...)
		case dschema.ListNestedAttribute:
			out = append(out, webhookAttributePaths(full+".", webhookAnyMapD(typed.NestedObject.Attributes))...)
		case dschema.SingleNestedAttribute:
			out = append(out, webhookAttributePaths(full+".", webhookAnyMapD(typed.Attributes))...)
		}
	}
	return out
}

func webhookAnyMap(in map[string]schema.Attribute) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func webhookAnyMapD(in map[string]dschema.Attribute) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// TestWebhookDataSourceSchemaParity is V-A12a: the data source exposes every attribute of the resource except the
// write-only ones, and nothing named secret.
func TestWebhookDataSourceSchemaParity(t *testing.T) {
	resourcePaths := map[string]bool{}
	for _, path := range webhookAttributePaths("", webhookAnyMap(webhookResourceSchema().Attributes)) {
		resourcePaths[path] = true
	}
	dataPaths := map[string]bool{}
	for _, path := range webhookAttributePaths("", webhookAnyMapD(webhookDataSourceSchema().Attributes)) {
		dataPaths[path] = true
		if strings.Contains(path, "secret") {
			t.Fatalf("the data source must have no secret attribute: %s", path)
		}
	}
	for path := range resourcePaths {
		if strings.Contains(path, "secret_wo") {
			continue
		}
		if !dataPaths[path] {
			t.Fatalf("the data source lacks %s", path)
		}
	}
	for path := range dataPaths {
		if !resourcePaths[path] {
			t.Fatalf("the data source has %s, which the resource lacks", path)
		}
	}
}

func TestWebhookRegisteredWithProvider(t *testing.T) {
	if _, ok := framework.RegisteredResources["port_webhook"]; !ok {
		t.Fatal("resource port_webhook is not registered")
	}
	if _, ok := framework.RegisteredDataSources["port_webhook"]; !ok {
		t.Fatal("data source port_webhook is not registered")
	}
	_ = NewWebhookDataSource()
	if got := (&framework.PortProvider{}).Resources(context.Background()); len(got) == 0 {
		t.Fatal("the provider registers no resources")
	}
}
