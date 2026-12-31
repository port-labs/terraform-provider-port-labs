// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestMcpServerIdentifierValidator(t *testing.T) {
	accepted := []string{"a", "a:b/c", "é=1'x", "a\\b", "..a", "a..", strings.Repeat("a", 1000), strings.Repeat("é", 1000)}
	rejected := []string{".", "..", "a,b", "a b", "", strings.Repeat("a", 1001), "٣", "a;b", "a#b"}

	for _, id := range accepted {
		if err := validateMcpServerIdentifier(id); err != nil {
			t.Errorf("identifier %.20q rejected: %v", id, err)
		}
	}
	for _, id := range rejected {
		if err := validateMcpServerIdentifier(id); err == nil {
			t.Errorf("identifier %.20q accepted", id)
		}
	}

	// The same rules run as a plan-time validator, and null and unknown values are not validated.
	v := mcpServerIdentifierValidator{}
	for _, tc := range []struct {
		value   types.String
		wantErr bool
	}{
		{types.StringValue("a:b/c"), false},
		{types.StringValue(".."), true},
		{types.StringNull(), false},
		{types.StringUnknown(), false},
	} {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: tc.value}, resp)
		if resp.Diagnostics.HasError() != tc.wantErr {
			t.Errorf("validator on %s: error = %v, want %v", tc.value, resp.Diagnostics.HasError(), tc.wantErr)
		}
	}
}

func TestMcpServerURLAndTeamValidators(t *testing.T) {
	for _, u := range []string{"https://x.example.com/mcp", "http://localhost:8080/sse"} {
		if err := validateMcpServerURL(u); err != nil {
			t.Errorf("url %q rejected: %v", u, err)
		}
	}
	for _, u := range []string{"x.example.com", "/mcp", "https://", "not a url", "://x"} {
		if err := validateMcpServerURL(u); err == nil {
			t.Errorf("url %q accepted", u)
		}
	}

	for _, name := range []string{"platform team", "ab", "team-1"} {
		if !mcpServerTeamNamePattern.MatchString(name) {
			t.Errorf("team name %q rejected", name)
		}
	}
	for _, name := range []string{"a", " ab", "ab ", "a/b", "a;b", "a#b", "a?b", ""} {
		if mcpServerTeamNamePattern.MatchString(name) {
			t.Errorf("team name %q accepted", name)
		}
	}

	// Unknown values are not validated.
	resp := &validator.StringResponse{}
	mcpServerURLValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringUnknown()}, resp)
	if resp.Diagnostics.HasError() {
		t.Error("an unknown url must not be validated")
	}
}

func TestMcpServerRedactor(t *testing.T) {
	got := mcpServerRedact("bad header Bearer abc and \"q\\\"x\" short", []string{"Bearer abc", "q\"x", "", "short"})
	for _, leaked := range []string{"Bearer abc", "q\"x", "q\\\"x", "short"} {
		if strings.Contains(got, leaked) {
			t.Errorf("redacted text %q still contains %q", got, leaked)
		}
	}
	if !strings.Contains(got, "***") {
		t.Errorf("redacted text %q has no ***", got)
	}
}

func TestMcpServerSchemaSensitivity(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}

	find := func(attrs []*tfprotov6.SchemaAttribute, name string) *tfprotov6.SchemaAttribute {
		for _, a := range attrs {
			if a.Name == name {
				return a
			}
		}
		return nil
	}
	var names func(attrs []*tfprotov6.SchemaAttribute) []string
	names = func(attrs []*tfprotov6.SchemaAttribute) []string {
		var out []string
		for _, a := range attrs {
			out = append(out, a.Name)
			if a.NestedType != nil {
				out = append(out, names(a.NestedType.Attributes)...)
			}
		}
		return out
	}

	res := resp.ResourceSchemas["port_mcp_server"]
	if res == nil {
		t.Fatal("port_mcp_server resource schema missing")
	}
	headers := find(res.Block.Attributes, "headers")
	oauth := find(res.Block.Attributes, "oauth_config")
	if headers == nil || oauth == nil || oauth.NestedType == nil {
		t.Fatal("headers or oauth_config missing from the resource schema")
	}
	if !headers.Sensitive {
		t.Error("headers must be Sensitive")
	}
	for _, child := range []string{"client_id", "client_secret"} {
		a := find(oauth.NestedType.Attributes, child)
		if a == nil || !a.Sensitive {
			t.Errorf("oauth_config.%s must be Sensitive", child)
		}
	}
	for _, child := range []string{"scope", "grant_type"} {
		if a := find(oauth.NestedType.Attributes, child); a == nil || a.Sensitive {
			t.Errorf("oauth_config.%s must exist and not be Sensitive", child)
		}
	}

	ds := resp.DataSourceSchemas["port_mcp_server"]
	if ds == nil {
		t.Fatal("port_mcp_server data source schema missing")
	}
	if find(ds.Block.Attributes, "headers") != nil {
		t.Error("the data source must not expose headers")
	}
	dsOAuth := find(ds.Block.Attributes, "oauth_config")
	if dsOAuth == nil || dsOAuth.NestedType == nil {
		t.Fatal("data source oauth_config missing")
	}
	for _, child := range []string{"client_id", "client_secret"} {
		if find(dsOAuth.NestedType.Attributes, child) != nil {
			t.Errorf("the data source must not expose oauth_config.%s", child)
		}
	}

	for _, schemaNames := range [][]string{names(res.Block.Attributes), names(ds.Block.Attributes)} {
		for _, n := range schemaNames {
			if strings.HasSuffix(n, "_wo") || strings.HasSuffix(n, "_wo_version") {
				t.Errorf("attribute %s is write-only; the credentials are returned by Port and are not write-only", n)
			}
		}
	}
}
