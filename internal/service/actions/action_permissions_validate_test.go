// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// testActionPermissionsValidate validates a resource configuration and returns its error diagnostics.
func testActionPermissionsValidate(t *testing.T, p *testActionPermissionsProbe, fields map[string]any) []*tfprotov6.Diagnostic {
	t.Helper()
	resp, err := p.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: testActionPermissionsType, Config: p.resource(fields),
	})
	if err != nil {
		t.Fatal(err)
	}
	var errs []*tfprotov6.Diagnostic
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			errs = append(errs, d)
		}
	}
	return errs
}

func testActionPermissionsPolicyConfig(policy any) map[string]any {
	return testActionPermissionsConfig(testActionPermissionsAction, map[string]any{"policy": policy}, nil)
}

func TestActionPermissionsValidateIdentifier(t *testing.T) {
	p := newTestActionPermissionsProbe(t, newTestActionPermissionsFake(t))
	for _, id := range []string{"", ".", "..", "a b", "a/b", "a#b", "a\nb"} {
		errs := testActionPermissionsValidate(t, p, map[string]any{"action_identifier": id})
		if len(errs) != 1 || errs[0].Summary != "Invalid action identifier" || errs[0].Attribute == nil || !strings.Contains(errs[0].Attribute.String(), "action_identifier") {
			t.Errorf("identifier %q: want one attribute error, got %v", id, testActionPermissionsSummaries(errs))
		}
		// The data source applies the same rule.
		resp, err := p.server.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{
			TypeName: testActionPermissionsType, Config: p.dynamic(p.dsType, map[string]any{"action_identifier": id}),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(testActionPermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid action identifier")) != 1 {
			t.Errorf("data source identifier %q: want one error, got %v", id, testActionPermissionsSummaries(resp.Diagnostics))
		}
		// And so does an import by ID.
		imported, err := p.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: testActionPermissionsType, ID: id})
		if err != nil {
			t.Fatal(err)
		}
		if len(testActionPermissionsDiag(imported.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid import ID")) != 1 {
			t.Errorf("import ID %q: want one error, got %v", id, testActionPermissionsSummaries(imported.Diagnostics))
		}
	}
	for _, id := range []string{"a.b@c+d:e=f-g_h", "é-Ünï", "1", "a..b", ".a", "_x"} {
		if errs := testActionPermissionsValidate(t, p, map[string]any{"action_identifier": id}); len(errs) != 0 {
			t.Errorf("identifier %q must be valid, got %v", id, testActionPermissionsSummaries(errs))
		}
	}
	// An unknown identifier is not validated.
	if errs := testActionPermissionsValidate(t, p, map[string]any{"action_identifier": testActionPermissionsUnknown{}}); len(errs) != 0 {
		t.Errorf("an unknown identifier must pass, got %v", testActionPermissionsSummaries(errs))
	}
}

func TestActionPermissionsValidateObjectsAndElements(t *testing.T) {
	p := newTestActionPermissionsProbe(t, newTestActionPermissionsFake(t))
	for _, side := range []string{"execute", "approve"} {
		cfg := map[string]any{"action_identifier": testActionPermissionsAction, side: map[string]any{}}
		errs := testActionPermissionsValidate(t, p, cfg)
		if len(errs) != 1 || errs[0].Summary != "Empty permissions object" || errs[0].Attribute == nil || !strings.Contains(errs[0].Attribute.String(), side) {
			t.Errorf("%s = {}: want one attribute error, got %v", side, testActionPermissionsSummaries(errs))
		}
		for _, key := range []string{"users", "roles", "teams"} {
			cfg := map[string]any{"action_identifier": testActionPermissionsAction, side: map[string]any{key: []string{"ok", ""}}}
			errs := testActionPermissionsValidate(t, p, cfg)
			if len(errs) == 0 || errs[0].Attribute == nil || !strings.Contains(errs[0].Attribute.String(), key) {
				t.Errorf("%s.%s with an empty element: want an attribute error, got %v", side, key, testActionPermissionsSummaries(errs))
			}
			if errs := testActionPermissionsValidate(t, p, map[string]any{"action_identifier": testActionPermissionsAction, side: map[string]any{key: []string{}}}); len(errs) != 0 {
				t.Errorf("%s.%s = [] must be valid, got %v", side, key, testActionPermissionsSummaries(errs))
			}
		}
	}
	// A set that is not known yet is not validated, and neither is an object holding only unknown values.
	cfg := map[string]any{"action_identifier": testActionPermissionsAction, "execute": map[string]any{"roles": testActionPermissionsUnknown{}}}
	if errs := testActionPermissionsValidate(t, p, cfg); len(errs) != 0 {
		t.Errorf("unknown values must pass, got %v", testActionPermissionsSummaries(errs))
	}
}

func TestActionPermissionsValidatePolicy(t *testing.T) {
	p := newTestActionPermissionsProbe(t, newTestActionPermissionsFake(t))
	rule := func(r string) string {
		return `{"conditions":["true"],"queries":{"q":{"combinator":"and","rules":[` + r + `]}}}`
	}
	invalid := map[string]string{
		"not json":           `{not json`,
		"array":              `[]`,
		"string":             `"x"`,
		"null":               `null`,
		"number":             `1`,
		"missing queries":    `{"conditions":["true"]}`,
		"missing conditions": `{"queries":{"q":{"combinator":"and","rules":[]}}}`,
		"queries empty":      `{"conditions":["true"],"queries":{}}`,
		"queries array":      `{"conditions":["true"],"queries":[]}`,
		"conditions empty":   `{"conditions":[],"queries":{"q":{"combinator":"and","rules":[]}}}`,
		"conditions blank":   `{"conditions":[""],"queries":{"q":{"combinator":"and","rules":[]}}}`,
		"conditions number":  `{"conditions":[1],"queries":{"q":{"combinator":"and","rules":[]}}}`,
		"conditions string":  `{"conditions":"true","queries":{"q":{"combinator":"and","rules":[]}}}`,
		"extra key":          `{"conditions":["true"],"queries":{"q":{"combinator":"and","rules":[]}},"extra":1}`,
		"query not object":   `{"conditions":["true"],"queries":{"q":[]}}`,
		"no combinator":      `{"conditions":["true"],"queries":{"q":{"rules":[]}}}`,
		"bad combinator":     `{"conditions":["true"],"queries":{"q":{"combinator":"xor","rules":[]}}}`,
		"no rules":           `{"conditions":["true"],"queries":{"q":{"combinator":"and"}}}`,
		"rules object":       `{"conditions":["true"],"queries":{"q":{"combinator":"and","rules":{}}}}`,
		"query extra key":    `{"conditions":["true"],"queries":{"q":{"combinator":"and","rules":[],"x":1}}}`,
		"unknown operator":   rule(`{"property":"a","operator":"like","value":"x"}`),
		"no operator":        rule(`{"property":"a","value":"x"}`),
		"missing value":      rule(`{"property":"a","operator":"="}`),
		"missing property":   rule(`{"operator":"=","value":"x"}`),
		"forbidden key":      rule(`{"property":"a","operator":"=","value":"x","extra":1}`),
		"empty rule key":     rule(`{"property":"a","operator":"isEmpty","value":"x"}`),
		"bad context":        rule(`{"property":{"property":"a","context":"nobody"},"operator":"=","value":"x"}`),
		"property number":    rule(`{"property":1,"operator":"=","value":"x"}`),
		"relation no bp":     rule(`{"operator":"relatedTo","value":"x"}`),
		"relation direction": rule(`{"operator":"relatedTo","blueprint":"b","value":"x","direction":"sideways"}`),
		"relation required":  rule(`{"operator":"relatedTo","blueprint":"b","value":"x","required":"yes"}`),
		"relation value":     rule(`{"operator":"relatedTo","blueprint":"b","value":1}`),
		"schema operator":    rule(`{"propertySchema":{"type":"string"},"operator":"in","value":"x"}`),
		"nested bad":         rule(`{"combinator":"and","rules":[{"operator":"nope"}]}`),
		"rule not object":    rule(`"x"`),
		"matchany path":      rule(`{"property":{"path":[]},"operator":"matchAny","value":"x"}`),
	}
	for name, policy := range invalid {
		errs := testActionPermissionsValidate(t, p, testActionPermissionsPolicyConfig(policy))
		if len(errs) == 0 {
			t.Errorf("%s: want an error", name)
			continue
		}
		if errs[0].Attribute == nil || !strings.Contains(errs[0].Attribute.String(), "policy") {
			t.Errorf("%s: the error must be on policy, got %v", name, errs[0].Attribute)
		}
	}
	// Invalid JSON is reported by the jsontypes check, once.
	if errs := testActionPermissionsValidate(t, p, testActionPermissionsPolicyConfig(`{not json`)); len(errs) != 1 || errs[0].Summary != "Invalid JSON String Value" {
		t.Errorf("invalid JSON: want one Invalid JSON String Value error, got %v", testActionPermissionsSummaries(errs))
	}

	valid := map[string]string{
		"minimal":         `{"conditions":["true"],"queries":{"q":{"combinator":"or","rules":[]}}}`,
		"string rule":     rule(`{"property":"a","operator":"=","value":"x"}`),
		"string null":     rule(`{"property":"a","operator":"!=","value":null}`),
		"string in":       rule(`{"property":"a","operator":"in","value":["x","y"]}`),
		"user context":    rule(`{"property":{"property":"team","context":"userTeams"},"operator":"containsAny","value":{"property":"x","context":"user"}}`),
		"date between":    rule(`{"property":"a","operator":"between","value":{"preset":"lastWeek"}}`),
		"date equals":     rule(`{"property":"a","operator":"=","value":{"from":"2024-01-01T00:00:00Z","to":"2024-02-01T00:00:00Z"}}`),
		"number":          rule(`{"property":"a","operator":">=","value":3}`),
		"empty":           rule(`{"property":"a","operator":"isNotEmpty"}`),
		"expired":         rule(`{"property":"a","operator":"isExpired"}`),
		"relation":        rule(`{"operator":"relatedTo","blueprint":"b","value":["x"],"direction":"upstream","required":true}`),
		"property schema": rule(`{"propertySchema":{"type":"string","format":"user"},"operator":"=","value":"x"}`),
		"matchAny":        rule(`{"property":{"path":["owner",{"relation":"team","maxHops":2}],"fromBlueprint":"b"},"operator":"matchAny","value":["x"]}`),
		"nested query":    rule(`{"combinator":"or","rules":[{"property":"a","operator":"=","value":"x"}]}`),
		"two queries":     `{"conditions":["true","false"],"queries":{"a":{"combinator":"and","rules":[]},"b":{"combinator":"or","rules":[]}}}`,
		"spaced":          testActionPermissionsPolicySpaced,
	}
	for name, policy := range valid {
		if errs := testActionPermissionsValidate(t, p, testActionPermissionsPolicyConfig(policy)); len(errs) != 0 {
			t.Errorf("%s: want no error, got %v", name, testActionPermissionsSummaries(errs))
		}
	}
	// A policy that is not known yet is not validated.
	if errs := testActionPermissionsValidate(t, p, testActionPermissionsPolicyConfig(testActionPermissionsUnknown{})); len(errs) != 0 {
		t.Errorf("an unknown policy must pass, got %v", testActionPermissionsSummaries(errs))
	}
	// approve takes a policy too.
	cfg := testActionPermissionsConfig(testActionPermissionsAction, nil, map[string]any{"policy": `[]`})
	if errs := testActionPermissionsValidate(t, p, cfg); len(errs) == 0 {
		t.Error("approve.policy must be validated")
	}
}
