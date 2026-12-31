// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// webhookValidate runs ValidateResourceConfig of the real provider on a configuration and returns its error
// diagnostics as "attribute path: summary: detail".
func webhookValidate(t *testing.T, config webhookModel) []string {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	raw := webhookTestPlan(t, config).Raw
	dynamic, err := tfprotov6.NewDynamicValue(webhookResourceSchema().Type().TerraformType(context.Background()), raw)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_webhook", Config: &dynamic, ClientCapabilities: &tfprotov6.ValidateResourceConfigClientCapabilities{WriteOnlyAttributesAllowed: true}})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, diag := range resp.Diagnostics {
		if diag.Severity != tfprotov6.DiagnosticSeverityError {
			continue
		}
		where := webhookPathString(diag.Attribute)
		out = append(out, where+": "+diag.Summary+": "+diag.Detail)
	}
	return out
}

// webhookPathString renders an attribute path like mappings[0].entity.title.
func webhookPathString(p *tftypes.AttributePath) string {
	if p == nil {
		return ""
	}
	var out string
	for _, step := range p.Steps() {
		switch typed := step.(type) {
		case tftypes.AttributeName:
			if out != "" {
				out += "."
			}
			out += string(typed)
		case tftypes.ElementKeyInt:
			out += fmt.Sprintf("[%d]", int64(typed))
		case tftypes.ElementKeyString:
			out += fmt.Sprintf("[%q]", string(typed))
		}
	}
	return out
}

func webhookValidConfig() webhookModel {
	config := webhookNullModel()
	config.Title = types.StringValue("Valid")
	return config
}

func webhookWithMapping(config webhookModel, mapping types.Object) webhookModel {
	config.Mappings = webhookTestMappings(mapping)
	return config
}

// TestWebhookValidators is V-A10a: every plan-time rule rejects its invalid value at the right attribute path and the
// valid forms are accepted.
func TestWebhookValidators(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	deleteEntity := webhookTestEntity("sample")
	deleteEntity.Title = types.StringValue(".title")
	queryRelation := webhookTestEntity("sample")
	queryRelation.Relations = webhookTestStringMap(map[string]string{"team": `{"combinator":"and"}`})
	queryIdentifier := webhookTestEntity(`{"combinator":"and","rules":[],"extra":1}`)
	missingBlueprint := webhookTestMapping("", webhookTestEntity("x"))
	attrs := missingBlueprint.Attributes()
	attrs["blueprint"] = types.StringNull()
	missingBlueprint = webhookObject(webhookMappingAttrTypes(), attrs)
	withOperation := func(operation types.Object, entity webhookEntityModel) types.Object {
		attrs := webhookTestMapping("service", entity).Attributes()
		attrs["operation"] = operation
		return webhookObject(webhookMappingAttrTypes(), attrs)
	}
	secretOnly := webhookConfigWithSecret("", "", 0, "s")

	cases := []struct {
		name   string
		mutate func(c *webhookModel)
		path   string
		text   string
	}{
		{"identifier too long", func(c *webhookModel) { c.Identifier = types.StringValue(long(31)) }, "identifier", "30"},
		{"identifier empty", func(c *webhookModel) { c.Identifier = types.StringValue("") }, "identifier", "1"},
		{"title too long", func(c *webhookModel) { c.Title = types.StringValue(long(31)) }, "title", "30"},
		{"description too long", func(c *webhookModel) { c.Description = types.StringValue(long(201)) }, "description", "200"},
		{"integration_type", func(c *webhookModel) { c.IntegrationType = types.StringValue("x") }, "integration_type", "custom"},
		{"signature_algorithm", func(c *webhookModel) { c.Security = webhookTestSecurity("h", "md5", 0) }, "security.signature_algorithm", "sha256"},
		{"operation type", func(c *webhookModel) {
			*c = webhookWithMapping(*c, withOperation(webhookTestOperation("upsert", types.BoolNull()), webhookTestEntity("x")))
		}, "mappings[0].operation.type", "create"},
		{"blueprint required", func(c *webhookModel) { *c = webhookWithMapping(*c, missingBlueprint) }, "mappings[0].blueprint", ""},
		{"delete_dependents with create", func(c *webhookModel) {
			*c = webhookWithMapping(*c, withOperation(webhookTestOperation("create", types.BoolValue(true)), webhookTestEntity("x")))
		}, "mappings[0].operation.delete_dependents", "delete"},
		{"delete mapping with a title", func(c *webhookModel) {
			*c = webhookWithMapping(*c, withOperation(webhookTestOperation("delete", types.BoolNull()), deleteEntity))
		}, "mappings[0].entity.title", "identifier"},
		{"relation query object without rules", func(c *webhookModel) { *c = webhookWithMapping(*c, webhookTestMapping("service", queryRelation)) }, "mappings[0].entity.relations[\"team\"]", "rules"},
		{"identifier query object with another key", func(c *webhookModel) { *c = webhookWithMapping(*c, webhookTestMapping("service", queryIdentifier)) }, "mappings[0].entity.identifier", "extra"},
		{"secret without version", func(c *webhookModel) { c.Security = secretOnly }, "security.secret_wo", "secret_wo_version"},
		{"version without secret", func(c *webhookModel) { c.Security = webhookTestSecurity("", "", 1) }, "security.secret_wo_version", "secret_wo"},
	}
	for _, c := range cases {
		config := webhookValidConfig()
		c.mutate(&config)
		errs := webhookValidate(t, config)
		found := false
		for _, e := range errs {
			if strings.HasPrefix(e, c.path+":") && strings.Contains(e, c.text) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: expected an error at %s mentioning %q, got %v", c.name, c.path, c.text, errs)
		}
	}

	deleteOnly := withOperation(webhookTestOperation("delete", types.BoolValue(true)), webhookTestEntity("sample"))
	jqEntity := webhookTestEntity(".body.id")
	jqEntity.Team = types.StringValue(`"literal"`)
	jqEntity.Relations = webhookTestStringMap(map[string]string{"team": `{"combinator":"and","rules":[]}`, "other": `{"not":"a query"}`, "jq": ".body.team"})
	valid := map[string]webhookModel{
		"title only": webhookValidConfig(),
		"limits": func() webhookModel {
			c := webhookValidConfig()
			c.Identifier = types.StringValue(long(30))
			c.Title = types.StringValue(long(30))
			c.Description = types.StringValue(long(200))
			return c
		}(),
		"delete mapping, identifier only": webhookWithMapping(webhookValidConfig(), deleteOnly),
		"jq, literal and query values":    webhookWithMapping(webhookValidConfig(), webhookTestMapping("service", jqEntity)),
		"secret with version": func() webhookModel {
			c := webhookValidConfig()
			c.Security = webhookConfigWithSecret("h", "sha256", 1, "s")
			return c
		}(),
	}
	for name, config := range valid {
		if errs := webhookValidate(t, config); len(errs) > 0 {
			t.Errorf("%s must validate, got %v", name, errs)
		}
	}
}

func TestWebhookValidatorsIgnoreUnknownValues(t *testing.T) {
	config := webhookValidConfig()
	config.Title = types.StringUnknown()
	config.Description = types.StringUnknown()
	entity := webhookTestEntity("x")
	entity.Identifier = types.StringUnknown()
	entity.Relations = types.MapUnknown(types.StringType)
	config.Mappings = webhookTestMappings(webhookTestMapping("service", entity))
	if errs := webhookValidate(t, config); len(errs) > 0 {
		t.Fatalf("unknown values are never validated: %v", errs)
	}
}
