// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func aggregationPropertiesValidateString(v validator.String, value types.String) (bool, string) {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("x"), ConfigValue: value}, resp)
	var details []string
	for _, d := range resp.Diagnostics {
		details = append(details, d.Summary()+": "+d.Detail())
	}
	return resp.Diagnostics.HasError(), strings.Join(details, "; ")
}

func TestAggregationPropertiesValidators_BlueprintIdentifier(t *testing.T) {
	long := strings.Repeat("a", 100)
	multibyte := strings.Repeat("é", 100)
	cases := map[string]struct {
		value string
		bad   bool
	}{
		"plain":           {"example-parent", false},
		"all punctuation": {"a@_.+:/\\-b", false},
		"100 ascii":       {long, false},
		"100 non-ascii":   {multibyte, false},
		"digits":          {"123", false},
		"dot":             {".", true},
		"dotdot":          {"..", true},
		"dot inside":      {"a.b", false},
		"space":           {"a b", true},
		"comma":           {"a,b", true},
		"empty":           {"", true},
		"101 characters":  {long + "a", true},
		"equals sign":     {"a=b", true},
		"non-ascii digit": {"a\u0663", true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			bad, _ := aggregationPropertiesValidateString(AggregationPropertiesBlueprintIdentifier{}, types.StringValue(tc.value))
			if bad != tc.bad {
				t.Fatalf("%q: rejected = %v, want %v", tc.value, bad, tc.bad)
			}
		})
	}
	for _, value := range []types.String{types.StringNull(), types.StringUnknown()} {
		if bad, _ := aggregationPropertiesValidateString(AggregationPropertiesBlueprintIdentifier{}, value); bad {
			t.Fatalf("%s must pass", value)
		}
	}
}

func TestAggregationPropertiesValidators_Key(t *testing.T) {
	cases := map[string]struct {
		value string
		bad   bool
	}{
		"plain":       {"total_count", false},
		"punctuation": {"a@b=c-d_e", false},
		"100":         {strings.Repeat("k", 100), false},
		"101":         {strings.Repeat("k", 101), true},
		"space":       {"a b", true},
		"empty":       {"", true},
		"dot":         {"a.b", true},
		"non-ascii":   {"clé", true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			bad, _ := aggregationPropertiesValidateString(AggregationPropertiesKey{}, types.StringValue(tc.value))
			if bad != tc.bad {
				t.Fatalf("%q: rejected = %v, want %v", tc.value, bad, tc.bad)
			}
		})
	}
}

func TestAggregationPropertiesValidators_JSONObject(t *testing.T) {
	cases := map[string]struct {
		value string
		bad   bool
	}{
		"object":       {`{"combinator":"and","rules":[]}`, false},
		"empty object": {`{}`, false},
		"array":        {`[1]`, true},
		"string":       {`"x"`, true},
		"null":         {`null`, true},
		"number":       {`1`, true},
		"broken":       {`{"a":`, true},
		"empty":        {``, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			bad, _ := aggregationPropertiesValidateString(AggregationPropertiesJSONObject{}, types.StringValue(tc.value))
			if bad != tc.bad {
				t.Fatalf("%q: rejected = %v, want %v", tc.value, bad, tc.bad)
			}
		})
	}
}

func TestAggregationPropertiesValidators_True(t *testing.T) {
	for value, bad := range map[types.Bool]bool{types.BoolValue(true): false, types.BoolValue(false): true, types.BoolNull(): false, types.BoolUnknown(): false} {
		resp := &validator.BoolResponse{}
		AggregationPropertiesTrue{}.ValidateBool(context.Background(), validator.BoolRequest{Path: path.Root("x"), ConfigValue: value}, resp)
		if resp.Diagnostics.HasError() != bad {
			t.Fatalf("%s: rejected = %v, want %v", value, resp.Diagnostics.HasError(), bad)
		}
	}
}
