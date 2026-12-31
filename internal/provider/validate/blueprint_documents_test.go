// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestBlueprintDocumentProblems(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		kind BlueprintDocumentKind
		doc  string
		want string // substring of the first problem; empty means valid
	}{
		{"schema ok", BlueprintSchemaDocument, `{"properties":{"name":{"type":"string","title":"Name","format":"url"}},"required":["name"]}`, ""},
		{"schema without properties", BlueprintSchemaDocument, `{"required":[]}`, "must contain `properties`"},
		{"schema unknown key", BlueprintSchemaDocument, `{"properties":{},"extra":1}`, "`extra` is not a documented key"},
		{"schema property without type", BlueprintSchemaDocument, `{"properties":{"a":{"title":"A"}}}`, "must set `type`"},
		{"schema property bad type", BlueprintSchemaDocument, `{"properties":{"a":{"type":"integer"}}}`, "`type` must be one of"},
		{"schema property bad format", BlueprintSchemaDocument, `{"properties":{"a":{"type":"string","format":"nope"}}}`, "`format` must be one of"},
		{"schema property bad key", BlueprintSchemaDocument, `{"properties":{"a b":{"type":"string"}}}`, "key \"a b\""},
		{"schema required items", BlueprintSchemaDocument, `{"properties":{},"required":[""]}`, "non-empty strings"},
		{"schema not an object", BlueprintSchemaDocument, `[]`, "must be a JSON object"},
		{"schema not json", BlueprintSchemaDocument, `{`, "not valid JSON"},
		{"relation ok", BlueprintRelationsDocument, `{"env":{"target":"environment","many":true,"union":true}}`, ""},
		{"relation without target", BlueprintRelationsDocument, `{"env":{"many":true}}`, "must set `target`"},
		{"relation bad target", BlueprintRelationsDocument, `{"env":{"target":"a,b"}}`, "`target` must be a blueprint identifier"},
		{"relation union without many", BlueprintRelationsDocument, `{"env":{"target":"x","union":true}}`, "requires `many` to be true"},
		{"relation unknown key", BlueprintRelationsDocument, `{"env":{"target":"x","path":"y"}}`, "`path` is not a documented key"},
		{"mirror ok", BlueprintMirrorPropertiesDocument, `{"region":{"path":"env.region"}}`, ""},
		{"mirror without path", BlueprintMirrorPropertiesDocument, `{"region":{"title":"R"}}`, "must set `path`"},
		{"mirror bad path", BlueprintMirrorPropertiesDocument, `{"region":{"path":"region"}}`, "relation identifiers separated by dots"},
		{"calculation ok", BlueprintCalculationPropertiesDocument, `{"c":{"calculation":".properties.a","type":"string"}}`, ""},
		{"calculation without type", BlueprintCalculationPropertiesDocument, `{"c":{"calculation":".a"}}`, "must set `type`"},
		{"calculation unknown key", BlueprintCalculationPropertiesDocument, `{"c":{"calculation":".a","type":"string","items":{}}}`, "`items` is not a documented key"},
		{"ownership direct", BlueprintOwnershipDocument, `{"type":"Direct","title":"Owners"}`, ""},
		{"ownership inherited ok", BlueprintOwnershipDocument, `{"type":"Inherited","path":"team"}`, ""},
		{"ownership inherited without path", BlueprintOwnershipDocument, `{"type":"Inherited"}`, "must set `path`"},
		{"ownership direct with path", BlueprintOwnershipDocument, `{"type":"Direct","path":"team"}`, "must not set `path`"},
		{"ownership bad type", BlueprintOwnershipDocument, `{"type":"Other"}`, "`Direct` or `Inherited`"},
		{"changelog webhook", BlueprintChangelogDestinationDocument, `{"type":"WEBHOOK","url":"https://example.com/hook","agent":true}`, ""},
		{"changelog webhook without url", BlueprintChangelogDestinationDocument, `{"type":"WEBHOOK"}`, "must set `url`"},
		{"changelog kafka with url", BlueprintChangelogDestinationDocument, `{"type":"KAFKA","url":"https://example.com"}`, "`url` is not a documented key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			problems := BlueprintDocumentProblems(tc.kind, tc.doc)
			if tc.want == "" {
				if len(problems) != 0 {
					t.Fatalf("problems = %v, want none", problems)
				}
				return
			}
			if len(problems) == 0 || !strings.Contains(strings.Join(problems, "; "), tc.want) {
				t.Fatalf("problems = %v, want one containing %q", problems, tc.want)
			}
		})
	}
}

func TestBlueprintDocumentValidatorSkipsUnknownAndNull(t *testing.T) {
	t.Parallel()
	for _, value := range []types.String{types.StringUnknown(), types.StringNull()} {
		resp := &validator.StringResponse{}
		BlueprintDocument(BlueprintSchemaDocument).ValidateString(context.Background(), validator.StringRequest{ConfigValue: value}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s must not be validated: %v", value, resp.Diagnostics)
		}
	}
}

func TestBlueprintOwnedIdentifierNamesTheOwningResource(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"_team":      "port_team",
		"_scorecard": "port_scorecard",
		"_rule":      "port_scorecard",
		"_user":      "port_blueprint_extension",
		"_custom":    "port_blueprint_extension",
	}
	for identifier, owner := range cases {
		resp := &validator.StringResponse{}
		BlueprintOwnedIdentifier().ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(identifier)}, resp)
		if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), owner) {
			t.Errorf("%s: diagnostics %v, want an error naming %s", identifier, resp.Diagnostics, owner)
		}
	}
	resp := &validator.StringResponse{}
	BlueprintOwnedIdentifier().ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue("team:service")}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("team:service is a valid blueprint identifier: %v", resp.Diagnostics)
	}
}
