package scorecard_group

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-resty/resty/v2"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/cli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sharedRulesModel(blueprints ...string) *ScorecardGroupModel {
	model := &ScorecardGroupModel{
		Identifier: types.StringValue("readiness"),
		Title:      types.StringValue("Readiness"),
	}
	for _, blueprint := range blueprints {
		model.Blueprints = append(model.Blueprints, types.StringValue(blueprint))
	}
	return model
}

func perBlueprintModel(blueprints ...string) *ScorecardGroupModel {
	model := &ScorecardGroupModel{
		Identifier: types.StringValue("readiness"),
		Title:      types.StringValue("Readiness"),
		Scorecards: map[string]MemberSpecModel{},
	}
	for _, blueprint := range blueprints {
		model.Scorecards[blueprint] = MemberSpecModel{}
	}
	return model
}

func runModifyPlan(t *testing.T, r *ScorecardGroupResource, prior, planned *ScorecardGroupModel) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	nullValue := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)

	state := tfsdk.State{Schema: schemaResp.Schema, Raw: nullValue}
	if prior != nil {
		require.False(t, state.Set(ctx, prior).HasError())
	}
	plan := tfsdk.Plan{Schema: schemaResp.Schema, Raw: nullValue}
	require.False(t, plan.Set(ctx, planned).HasError())

	req := resource.ModifyPlanRequest{State: state, Plan: plan}
	resp := &resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(ctx, req, resp)
	return resp.Diagnostics
}

func hasDiagnostic(diags diag.Diagnostics, summary string) bool {
	for _, d := range diags {
		if d.Summary() == summary {
			return true
		}
	}
	return false
}

func TestModifyPlanDisbandWarning(t *testing.T) {
	tests := map[string]struct {
		prior, planned *ScorecardGroupModel
		want           bool
	}{
		"shared rules two to one":  {sharedRulesModel("svc", "db"), sharedRulesModel("svc"), true},
		"per blueprint two to one": {perBlueprintModel("svc", "db"), perBlueprintModel("svc"), true},
		"two to two":               {sharedRulesModel("svc", "db"), sharedRulesModel("svc", "db"), false},
		"one to one":               {sharedRulesModel("svc"), sharedRulesModel("svc"), false},
		"three to two":             {sharedRulesModel("svc", "db", "repo"), sharedRulesModel("svc", "db"), false},
		"one to two":               {sharedRulesModel("svc"), sharedRulesModel("svc", "db"), false},
		"mode switch two to one":   {sharedRulesModel("svc", "db"), perBlueprintModel("svc"), true},
		"same blueprint both modes": {sharedRulesModel("svc", "db"), func() *ScorecardGroupModel {
			m := perBlueprintModel("svc")
			m.Blueprints = sharedRulesModel("svc").Blueprints
			return m
		}(), true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			diags := runModifyPlan(t, &ScorecardGroupResource{}, tc.prior, tc.planned)
			assert.Equal(t, tc.want, hasDiagnostic(diags, "scorecard group will be disbanded"))
			assert.False(t, diags.HasError())
		})
	}
}

func TestModifyPlanConvertFromScorecardChangeWarning(t *testing.T) {
	prior := sharedRulesModel("svc", "db")
	planned := sharedRulesModel("svc", "db")
	planned.ConvertFromScorecard = types.StringValue("readiness")

	diags := runModifyPlan(t, &ScorecardGroupResource{}, prior, planned)
	assert.True(t, hasDiagnostic(diags, "convert_from_scorecard has no effect after create"))

	diags = runModifyPlan(t, &ScorecardGroupResource{}, planned, planned)
	assert.False(t, hasDiagnostic(diags, "convert_from_scorecard has no effect after create"))
}

func scorecardServer(t *testing.T, existing map[string]bool) *cli.PortClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 5 && parts[1] == "blueprints" && parts[3] == "scorecards" && existing[parts[2]+":"+parts[4]] {
			_, _ = w.Write([]byte(`{"ok": true, "scorecard": {"identifier": "` + parts[4] + `", "blueprint": "` + parts[2] + `"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok": false, "error": "not_found", "message": "not found"}`))
	}))
	t.Cleanup(server.Close)
	return &cli.PortClient{Client: resty.New().SetBaseURL(server.URL)}
}

func TestModifyPlanValidatesSourceScorecardOnCreate(t *testing.T) {
	tests := map[string]struct {
		existing map[string]bool
		planned  *ScorecardGroupModel
		wantErr  bool
	}{
		"source on a group blueprint": {
			existing: map[string]bool{"db:readiness": true},
			planned:  sharedRulesModel("svc", "db"),
		},
		"source on a per-blueprint key": {
			existing: map[string]bool{"svc:readiness": true},
			planned:  perBlueprintModel("svc", "db"),
		},
		"source not on any group blueprint": {
			existing: map[string]bool{"repo:readiness": true},
			planned:  sharedRulesModel("svc", "db"),
			wantErr:  true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.planned.ConvertFromScorecard = types.StringValue("readiness")
			r := &ScorecardGroupResource{portClient: scorecardServer(t, tc.existing)}
			diags := runModifyPlan(t, r, nil, tc.planned)
			assert.Equal(t, tc.wantErr, hasDiagnostic(diags, "source scorecard not found"))
		})
	}
}

func TestModifyPlanSkipsSourceCheckWithoutConvert(t *testing.T) {
	r := &ScorecardGroupResource{portClient: scorecardServer(t, nil)}
	diags := runModifyPlan(t, r, nil, sharedRulesModel("svc", "db"))
	assert.False(t, diags.HasError())
}
