// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestAiSkillIdentifierValidator(t *testing.T) {
	accepted := []string{"a", "a:b/c", "é=1'x", "a\\b", "..a", "a..", strings.Repeat("a", 1000), strings.Repeat("é", 1000)}
	rejected := []string{".", "..", "a,b", "a b", "", strings.Repeat("a", 1001), "٣", "a;b", "a#b"}

	for _, id := range accepted {
		if err := validateAiSkillIdentifier(id); err != nil {
			t.Errorf("identifier %.20q rejected: %v", id, err)
		}
	}
	for _, id := range rejected {
		if err := validateAiSkillIdentifier(id); err == nil {
			t.Errorf("identifier %.20q accepted", id)
		}
	}

	// The same rules run as a plan-time validator, and null and unknown values are not validated.
	v := aiSkillIdentifierValidator{}
	for _, tc := range []struct {
		value   types.String
		wantErr bool
	}{
		{types.StringValue("a:b/c"), false},
		{types.StringValue(".."), true},
		{types.StringValue(strings.Repeat("a", 1001)), true},
		{types.StringNull(), false},
		{types.StringUnknown(), false},
	} {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: tc.value}, resp)
		if resp.Diagnostics.HasError() != tc.wantErr {
			t.Errorf("validator on %.20s: error = %v, want %v", tc.value, resp.Diagnostics.HasError(), tc.wantErr)
		}
	}
}

func TestAiSkillFieldValidators(t *testing.T) {
	for _, name := range []string{"a", "pdf-tools2", "a1-b2-c3", strings.Repeat("a", 64)} {
		if !aiSkillNamePattern.MatchString(name) {
			t.Errorf("name %q rejected by the pattern", name)
		}
	}
	for _, name := range []string{"A", "-a", "a--b", "a-", "a_b", "a b", ""} {
		if aiSkillNamePattern.MatchString(name) {
			t.Errorf("name %q accepted by the pattern", name)
		}
	}

	for _, name := range []string{"platform team", "ab", "team-1"} {
		if !aiSkillTeamNamePattern.MatchString(name) {
			t.Errorf("team name %q rejected", name)
		}
	}
	for _, name := range []string{"a", " ab", "ab ", "a/b", "a;b", "a#b", "a?b", ""} {
		if aiSkillTeamNamePattern.MatchString(name) {
			t.Errorf("team name %q accepted", name)
		}
	}

	v := aiSkillMetadataValidator{}
	for _, tc := range []struct {
		value   types.String
		wantErr bool
	}{
		{types.StringValue(`{"a":"b"}`), false},
		{types.StringValue(`{"n":1,"o":{"x":[1]}}`), false},
		{types.StringValue(`[]`), true},
		{types.StringValue(`"s"`), true},
		{types.StringValue(`null`), true},
		{types.StringValue(`{}`), true},
		{types.StringValue(`not json`), false}, // reported by the JSON type, not here
		{types.StringNull(), false},
		{types.StringUnknown(), false},
	} {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: tc.value}, resp)
		if resp.Diagnostics.HasError() != tc.wantErr {
			t.Errorf("metadata validator on %s: error = %v, want %v", tc.value, resp.Diagnostics.HasError(), tc.wantErr)
		}
	}
	for _, doc := range []string{`{"a":"b"}`, `{"n":1}`} {
		if err := validateAiSkillMetadata(doc); err != nil {
			t.Errorf("metadata %s rejected: %v", doc, err)
		}
	}
	for _, doc := range []string{`[]`, `{}`, `"x"`, `null`, `nope`} {
		if err := validateAiSkillMetadata(doc); err == nil {
			t.Errorf("metadata %s accepted", doc)
		}
	}
}

// TestAiSkillSchemaSurface pins the schema the way the PRD register states it: modes, replacement and the absence
// of secrets and write-only attributes.
func TestAiSkillSchemaSurface(t *testing.T) {
	ctx := context.Background()
	res := aiSkillResourceSchema(ctx)

	required := map[string]bool{"identifier": true, "name": true, "description": true}
	optionalComputed := map[string]bool{"expose_through_port_ai": true, "expose_through_port_mcp": true}
	for name, a := range res.Attributes {
		switch {
		case required[name]:
			if !a.IsRequired() {
				t.Errorf("%s must be Required", name)
			}
		case optionalComputed[name]:
			if !a.IsOptional() || !a.IsComputed() {
				t.Errorf("%s must be Optional and Computed", name)
			}
		default:
			if !a.IsOptional() || a.IsComputed() {
				t.Errorf("%s must be Optional and not Computed", name)
			}
		}
		if a.IsSensitive() {
			t.Errorf("%s must not be Sensitive: skills hold no credential", name)
		}
		if strings.HasSuffix(name, "_wo") || strings.HasSuffix(name, "_wo_version") {
			t.Errorf("%s must not be write-only", name)
		}
	}
	for _, name := range []string{"identifier", "name", "description", "title", "icon", "teams", "instructions", "license", "compatibility", "allowed_tools", "metadata", "files", "expose_through_port_ai", "expose_through_port_mcp", "timeouts"} {
		if _, ok := res.Attributes[name]; !ok {
			t.Errorf("attribute %s is missing from the resource schema", name)
		}
	}
	if _, ok := res.Attributes["id"]; ok {
		t.Error("the resource has no id attribute: the identifier is the key")
	}

	ds := aiSkillDataSourceSchema()
	for name, a := range ds.Attributes {
		if name == "identifier" {
			if !a.IsRequired() {
				t.Error("data source identifier must be Required")
			}
			continue
		}
		if !a.IsComputed() || a.IsRequired() || a.IsOptional() {
			t.Errorf("data source attribute %s must be Computed only", name)
		}
	}
	if _, ok := ds.Attributes["timeouts"]; ok {
		t.Error("the data source has no timeouts")
	}
}
