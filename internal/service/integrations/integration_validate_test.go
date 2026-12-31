// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// testIntegrationValidate runs the real ValidateResourceConfig of the resource over the protocol.
func testIntegrationValidate(t *testing.T, p *testIntegrationProbe, fields map[string]any) []*tfprotov6.Diagnostic {
	t.Helper()
	resp, err := p.server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: testIntegrationType, Config: p.resource(fields),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp.Diagnostics
}

func TestIntegrationValidators(t *testing.T) {
	p := newTestIntegrationProbe(t, newTestIntegrationFake(t))
	check := func(t *testing.T, id string, extra map[string]any, wantError bool) {
		t.Helper()
		diags := testIntegrationValidate(t, p, testIntegrationConfig(id, extra))
		if testIntegrationHasError(diags) != wantError {
			t.Fatalf("installation_id %q %v: error = %v, want %v: %v", id, extra, testIntegrationHasError(diags), wantError, testIntegrationSummaries(diags))
		}
	}
	t.Run("base rule", func(t *testing.T) {
		for _, id := range []string{"a", "a_b-1", "0", strings.Repeat("a", 53)} {
			check(t, id, nil, false)
		}
		for _, id := range []string{"", strings.Repeat("a", 54), "A", "a.b", "a b", "ä"} {
			check(t, id, nil, true)
		}
	})
	t.Run("hosted rule", func(t *testing.T) {
		for _, kind := range []string{"Saas", "SaasOAuth2"} {
			hosted := map[string]any{"installation_type": kind}
			check(t, "abc", hosted, false)
			check(t, "a1-b2", hosted, false)
			check(t, strings.Repeat("a", 20), hosted, false)
			for _, id := range []string{strings.Repeat("a", 21), "1abc", "abc-", "a_b"} {
				check(t, id, hosted, true)
			}
		}
		for _, id := range []string{strings.Repeat("a", 21), "1abc", "abc-", "a_b"} {
			check(t, id, map[string]any{"installation_type": "OnPrem"}, false)
		}
	})
	t.Run("another or unknown installation_type applies the base rule only", func(t *testing.T) {
		check(t, "a_b", map[string]any{"installation_type": "Other"}, true) // the enum itself fails, not the hosted rule
		diags := testIntegrationValidate(t, p, testIntegrationConfig("a_b", map[string]any{"installation_type": "Other"}))
		if len(testIntegrationDiags(diags, tfprotov6.DiagnosticSeverityError, "Port-hosted")) != 0 {
			t.Fatalf("the hosted rule must not apply: %v", testIntegrationSummaries(diags))
		}
	})
	t.Run("null and unknown values give no diagnostic", func(t *testing.T) {
		diags := testIntegrationValidate(t, p, map[string]any{"installation_app_type": "kafka"})
		if len(testIntegrationDiags(diags, tfprotov6.DiagnosticSeverityError, "Port-hosted")) != 0 {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(diags))
		}
	})
	t.Run("installation_app_type must not be empty", func(t *testing.T) {
		diags := testIntegrationValidate(t, p, map[string]any{"installation_id": "a", "installation_app_type": ""})
		if !testIntegrationHasError(diags) {
			t.Fatal("an empty app type is rejected")
		}
	})
}

func TestIntegrationJSONValidators(t *testing.T) {
	p := newTestIntegrationProbe(t, newTestIntegrationFake(t))
	validResource := map[string]any{"kind": "topic", "selector": map[string]any{"query": "true"},
		"port": map[string]any{"entity": map[string]any{"mappings": map[string]any{"identifier": ".name"}}}}
	without := func(key string) map[string]any {
		out := map[string]any{}
		for k, v := range validResource {
			if k != key {
				out[k] = v
			}
		}
		return out
	}
	check := func(t *testing.T, attribute, value string, wantError bool) {
		t.Helper()
		diags := testIntegrationValidate(t, p, testIntegrationConfig(testIntegrationID, map[string]any{attribute: value}))
		if testIntegrationHasError(diags) != wantError {
			t.Fatalf("%s = %s: error = %v, want %v: %v", attribute, value, testIntegrationHasError(diags), wantError, testIntegrationSummaries(diags))
		}
	}
	t.Run("spec", func(t *testing.T) {
		for _, v := range []string{"{}", `{"appSpec":{}}`, `{"appSpec":{"a":1},"integrationSpec":{"b":"c"}}`} {
			check(t, "spec", v, false)
		}
		for _, v := range []string{"[]", `{"other":{}}`, `{"appSpec":1}`, `{"appSpec":[]}`, `"x"`, "not json"} {
			check(t, "spec", v, true)
		}
	})
	t.Run("config", func(t *testing.T) {
		okDoc := testIntegrationJSON(t, map[string]any{"resources": []any{validResource}, "deleteDependentEntities": true, "unknownKey": []any{1}})
		check(t, "config", okDoc, false)
		check(t, "config", "{}", false)
		check(t, "config", testIntegrationJSON(t, map[string]any{"resources": []any{map[string]any{
			"kind": "k", "selector": map[string]any{}, "port": map[string]any{"entity": map[string]any{"mappings": []any{}}}}}}), false)
		for _, v := range []string{`"x"`, "[]", `{"resources":{}}`, `{"deleteDependentEntities":"yes"}`, `{"createMissingRelatedEntities":1}`, `{"resources":[1]}`} {
			check(t, "config", v, true)
		}
		for _, key := range []string{"kind", "selector", "port"} {
			check(t, "config", testIntegrationJSON(t, map[string]any{"resources": []any{without(key)}}), true)
		}
		check(t, "config", testIntegrationJSON(t, map[string]any{"resources": []any{map[string]any{"kind": "k", "selector": map[string]any{}, "port": map[string]any{}}}}), true)
		check(t, "config", testIntegrationJSON(t, map[string]any{"resources": []any{map[string]any{"kind": "k", "selector": map[string]any{}, "port": map[string]any{"entity": map[string]any{}}}}}), true)
		check(t, "config", testIntegrationJSON(t, map[string]any{"resources": []any{map[string]any{"kind": "k", "selector": map[string]any{}, "port": map[string]any{"entity": map[string]any{"mappings": "x"}}}}}), true)
	})
	t.Run("changelog_destination", func(t *testing.T) {
		for name, tc := range map[string]struct {
			value     map[string]any
			wantError string // the nested attribute the error is on, "" for valid
		}{
			"empty":               {map[string]any{}, ""},
			"kafka":               {map[string]any{"type": "KAFKA"}, ""},
			"webhook":             {map[string]any{"type": "WEBHOOK", "url": "https://example.com/hook"}, ""},
			"webhook with agent":  {map[string]any{"type": "WEBHOOK", "url": "https://example.com/hook", "agent": true}, ""},
			"kafka with url":      {map[string]any{"type": "KAFKA", "url": "https://example.com"}, "url"},
			"kafka with agent":    {map[string]any{"type": "KAFKA", "agent": true}, "agent"},
			"webhook without url": {map[string]any{"type": "WEBHOOK"}, "url"},
			"url that is no uri":  {map[string]any{"type": "WEBHOOK", "url": "not a uri"}, "url"},
			"url without type":    {map[string]any{"url": "https://example.com"}, "url"},
			"agent without type":  {map[string]any{"agent": false}, "agent"},
			"unknown type":        {map[string]any{"type": "SQS"}, "type"},
		} {
			diags := testIntegrationValidate(t, p, testIntegrationConfig(testIntegrationID, map[string]any{"changelog_destination": tc.value}))
			if tc.wantError == "" {
				if testIntegrationHasError(diags) {
					t.Fatalf("%s: %v", name, testIntegrationSummaries(diags))
				}
				continue
			}
			if len(testIntegrationAttrDiags(diags, tfprotov6.DiagnosticSeverityError, tc.wantError, "")) == 0 {
				t.Fatalf("%s: want an error on %s, got %v", name, tc.wantError, testIntegrationSummaries(diags))
			}
		}
	})
}
