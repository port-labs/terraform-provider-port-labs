// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestScorecardGroupConditionValidator(t *testing.T) {
	valid := map[string]string{
		"1 comparison with a string":        `{"property":"tier","operator":"=","value":"gold"}`,
		"1 comparison with a number":        `{"property":"count","operator":"=","value":3}`,
		"1 comparison with a boolean":       `{"property":"on","operator":"!=","value":true}`,
		"1 contains with a list of strings": `{"property":"tags","operator":"contains","value":["a","b"]}`,
		"2 containsAny":                     `{"property":"tags","operator":"containsAny","value":["a"]}`,
		"3 in":                              `{"property":"tier","operator":"in","value":["a","b"]}`,
		"4 isEmpty":                         `{"property":"owner","operator":"isEmpty"}`,
		"4 isNotEmpty with not":             `{"property":"owner","operator":"isNotEmpty","not":true}`,
		"5 between a range":                 `{"property":"createdAt","operator":"between","value":{"from":"2026-01-01","to":"2026-02-01"}}`,
		"5 notBetween a preset":             `{"property":"createdAt","operator":"notBetween","value":{"preset":"lastMonth"}}`,
		"6 equals a date range":             `{"property":"createdAt","operator":"=","value":{"from":"2026-01-01","to":"2026-02-01"}}`,
		"7 relation comparison":             `{"relation":"team","operator":"=","value":"platform"}`,
		"7 relation isEmpty":                `{"relation":"team","operator":"isEmpty"}`,
	}
	for name, text := range valid {
		if problem := scorecardGroupConditionProblem(text); problem != "" {
			t.Errorf("%s: %s must be valid, got %q", name, text, problem)
		}
	}

	invalid := map[string]string{
		"unknown key":                    `{"property":"x","operator":"=","value":"y","extra":1}`,
		"between with a string value":    `{"property":"x","operator":"between","value":"2026-01-01"}`,
		"preset outside the enum":        `{"property":"x","operator":"between","value":{"preset":"lastDecade"}}`,
		"in with a string":               `{"property":"x","operator":"in","value":"a"}`,
		"isEmpty with a value":           `{"property":"x","operator":"isEmpty","value":1}`,
		"not on a comparison":            `{"property":"x","operator":"=","value":"y","not":true}`,
		"both property and relation":     `{"property":"x","relation":"y","operator":"isEmpty"}`,
		"missing operator":               `{"property":"x","value":"y"}`,
		"array":                          `[{"property":"x"}]`,
		"scalar":                         `"x"`,
		"empty object":                   `{}`,
		"missing value":                  `{"property":"x","operator":"="}`,
		"unknown operator":               `{"property":"x","operator":"like","value":"y"}`,
		"between on a relation":          `{"relation":"x","operator":"between","value":{"preset":"lastMonth"}}`,
		"date range with an extra key":   `{"property":"x","operator":"between","value":{"from":"a","to":"b","c":"d"}}`,
		"comparison with an object":      `{"property":"x","operator":"contains","value":{"a":1}}`,
		"property that is not a string":  `{"property":1,"operator":"isEmpty"}`,
		"not that is not a boolean":      `{"property":"x","operator":"isEmpty","not":"yes"}`,
		"relation range on equals":       `{"relation":"x","operator":"=","value":{"from":"a","to":"b"}}`,
		"list value with a number entry": `{"property":"x","operator":"in","value":["a",1]}`,
	}
	for name, text := range invalid {
		if problem := scorecardGroupConditionProblem(text); problem == "" {
			t.Errorf("%s: %s must be rejected", name, text)
		}
	}

	// The validator reports the element index and ignores null and unknown values.
	run := func(value types.String) []string {
		resp := &validator.StringResponse{}
		req := validator.StringRequest{
			Path:        path.Root("rules").AtListIndex(0).AtName("query").AtName("conditions").AtListIndex(2),
			ConfigValue: value,
		}
		scorecardGroupConditionValidator{}.ValidateString(context.Background(), req, resp)
		var out []string
		for _, d := range resp.Diagnostics {
			out = append(out, d.Summary()+": "+d.Detail())
		}
		return out
	}
	problems := run(types.StringValue(`{"property":"x"}`))
	if len(problems) != 1 || !strings.Contains(problems[0], "conditions element 2") {
		t.Errorf("the error must name the element index, got %v", problems)
	}
	for _, value := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue(`{"property":"x","operator":"isEmpty"}`)} {
		if problems := run(value); len(problems) != 0 {
			t.Errorf("%v must produce no diagnostic, got %v", value, problems)
		}
	}
	notJSON := run(types.StringValue("not json"))
	if len(notJSON) != 1 || !strings.Contains(notJSON[0], "Invalid JSON String Value") {
		t.Errorf("invalid JSON must be reported as Invalid JSON String Value, got %v", notJSON)
	}
	if (scorecardGroupConditionValidator{}).Description(context.Background()) == "" {
		t.Error("the validator needs a description")
	}
}
