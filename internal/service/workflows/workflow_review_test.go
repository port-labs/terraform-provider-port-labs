// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// workflowMinimalBlocks holds, per node type, a block with only its present-only Required attributes (plan section 3.2).
func workflowMinimalBlocks() map[string]map[string]any {
	return map[string]map[string]any{
		"ai":                 {"user_prompt": "p"},
		"ai_agent":           {"user_prompt": "p", "agent_identifier": "agent"},
		"condition":          {"outlets": []any{map[string]any{"identifier": "o", "expression": ".a == 1"}}},
		"event_trigger":      {"type": "ENTITY_CREATED", "blueprint_identifier": "bp"},
		"execute_workflow":   {"workflow_identifier": "w", "trigger_identifier": "t"},
		"input":              {},
		"integration_action": {"integration_provider": "p", "integration_invocation_type": "t", "execution_properties": `{"a":1}`},
		"kafka":              {},
		"schedule_trigger":   {"cron": "0 * * * *"},
		"self_serve_trigger": {},
		"summary":            {"summary": "s"},
		"upsert_entity":      {"blueprint_identifier": "bp", "mapping": map[string]any{}},
		"webhook":            {"url": "https://example.com"},
		"workflow_trigger":   {},
	}
}

// workflowApplyServerDefaults adds the values Port fills in for an unconfigured field (plan section 3.2), the way a GET
// answers, plus the node level defaults.
func workflowApplyServerDefaults(obj map[string]any) {
	nodes, _ := obj["nodes"].([]any)
	for _, raw := range nodes {
		n, _ := raw.(map[string]any)
		n["variables"] = map[string]any{}
		n["links"] = []any{}
		n["verbose"] = false
		cfg, _ := n["config"].(map[string]any)
		set := func(k string, v any) {
			if _, ok := cfg[k]; !ok {
				cfg[k] = v
			}
		}
		switch cfg["type"] {
		case "AI":
			set("systemPrompt", "")
			set("tools", []any{})
			set("timeoutMinutes", 1440)
		case "AI_AGENT":
			set("timeoutMinutes", 1440)
		case "CONDITION":
			set("timeoutMinutes", 60)
			for _, o := range cfg["outlets"].([]any) {
				if _, ok := o.(map[string]any)["title"]; !ok {
					o.(map[string]any)["title"] = ""
				}
			}
		case "EVENT_TRIGGER", "SCHEDULE_TRIGGER", "SELF_SERVE_TRIGGER", "WORKFLOW_TRIGGER":
			set("published", true)
			if cfg["type"] == "WORKFLOW_TRIGGER" {
				set("output", map[string]any{})
			}
		case "EXECUTE_WORKFLOW":
			set("input", map[string]any{})
			set("wait", true)
			set("timeoutMinutes", 1440)
		case "INPUT":
			set("timeoutMinutes", 10080)
			set("outlets", []any{})
			set("userInputs", map[string]any{"properties": map[string]any{}, "buttons": []any{}})
		case "INTEGRATION_ACTION":
			set("onFailure", "terminate")
		case "KAFKA":
			set("onFailure", "terminate")
			set("timeoutMinutes", 60)
		case "SUMMARY":
			set("onFailure", "continue")
			set("timeoutMinutes", 60)
		case "UPSERT_ENTITY":
			set("onFailure", "terminate")
			set("timeoutMinutes", 60)
		case "WEBHOOK":
			set("agent", false)
			set("synchronized", true)
			set("method", "POST")
			set("onTimeout", "fail")
			set("onFailure", "terminate")
		}
	}
}

func workflowMinimalNodes() []any {
	var names []string
	for name := range workflowMinimalBlocks() {
		names = append(names, name)
	}
	sort.Strings(names)
	var nodes []any
	for _, name := range names {
		nodes = append(nodes, workflowTestNode("n-"+name, name, workflowMinimalBlocks()[name]))
	}
	return nodes
}

// V-A8a: the state from Create, from Read and from ImportState then Read are the same, one node of every type.
func TestReviewWorkflow_CreateReadParity(t *testing.T) {
	h := newWorkflowHarness(t)
	skip := map[string]bool{"number_items": true, "object_items": true}
	var nodes []any
	for _, name := range workflowNodeTypeNames {
		nodes = append(nodes, workflowSampleNode(name, skip))
	}
	tree := map[string]any{"identifier": "wf-test", "title": "T", "node": nodes, "connections": []any{}}
	created := h.mustCreate(h.planFromTree(tree))

	read := h.read(h.stateOf(&created))
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	readState := h.modelOf(read.State)

	afterImport := h.read(h.importByID("wf-test"))
	if afterImport.Diagnostics.HasError() {
		t.Fatal(afterImport.Diagnostics)
	}
	importState := h.modelOf(afterImport.State)

	for name, other := range map[string]*workflowResourceModel{"read": &readState, "import then read": &importState} {
		var diffs []string
		workflowTreeDiff("", workflowModelTree(&created), workflowModelTree(other), &diffs)
		if len(diffs) > 0 {
			t.Errorf("%s differs from create:\n%s", name, strings.Join(diffs, "\n"))
		}
		if !other.WorkflowVersionIdentifier.Equal(created.WorkflowVersionIdentifier) || !other.CreatedAt.Equal(created.CreatedAt) || !other.UpdatedBy.Equal(created.UpdatedBy) {
			t.Errorf("%s: computed attributes differ", name)
		}
	}
}

// V-A8b: values Port fills in for an unconfigured field are not drift, and configured ones are kept.
func TestReviewWorkflow_EmptyServerValues(t *testing.T) {
	h := newWorkflowHarness(t)
	h.fake.onRead = workflowApplyServerDefaults
	tree := map[string]any{"identifier": "wf-test", "node": workflowMinimalNodes(), "connections": []any{}}
	created := h.mustCreate(h.planFromTree(tree))
	want := workflowModelTree(&created)

	read := h.read(h.stateOf(&created))
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	got := h.modelOf(read.State)
	var diffs []string
	workflowTreeDiff("", want, workflowModelTree(&got), &diffs)
	if len(diffs) > 0 {
		t.Fatalf("server defaults leak into the state:\n%s", strings.Join(diffs, "\n"))
	}
	if !got.Title.IsNull() || !got.Description.IsNull() || !got.Icon.IsNull() || !got.Category.IsNull() {
		t.Errorf("unset workflow strings must stay null: %+v", got)
	}
	for _, n := range got.Node.Elements() {
		text := n.String()
		if strings.Contains(text, "\"null\"") || strings.Contains(text, "\"{}\"") {
			t.Fatalf("a null must never become a string: %s", text)
		}
	}

	// with an import there is no prior: the same result
	afterImport := h.read(h.importByID("wf-test"))
	if afterImport.Diagnostics.HasError() {
		t.Fatal(afterImport.Diagnostics)
	}
	imported := h.modelOf(afterImport.State)
	diffs = nil
	workflowTreeDiff("", want, workflowModelTree(&imported), &diffs)
	if len(diffs) > 0 {
		t.Fatalf("import with server defaults differs:\n%s", strings.Join(diffs, "\n"))
	}

	// a configured empty or default value is kept
	explicit := map[string]any{"identifier": "wf-test-2", "title": "", "node": []any{
		map[string]any{"identifier": "k", "title": "", "links": []any{}, "variables": map[string]any{}, "verbose": false,
			"kafka": map[string]any{"on_failure": "terminate", "timeout_minutes": int64(60)}},
		workflowTestTrigger("t"),
	}, "connections": []any{}}
	h2 := newWorkflowHarness(t)
	h2.fake.onRead = workflowApplyServerDefaults
	state := h2.mustCreate(h2.planFromTree(explicit))
	r2 := h2.read(h2.stateOf(&state))
	if r2.Diagnostics.HasError() {
		t.Fatal(r2.Diagnostics)
	}
	back := h2.modelOf(r2.State)
	diffs = nil
	workflowTreeDiff("", workflowModelTree(&state), workflowModelTree(&back), &diffs)
	if len(diffs) > 0 {
		t.Fatalf("configured empty and default values must be kept:\n%s", strings.Join(diffs, "\n"))
	}
	if back.Title.IsNull() || back.Title.ValueString() != "" {
		t.Errorf("an explicit empty title must be kept, got %v", back.Title)
	}
}

// V-A8c: a refresh whose only change is a volatile value leaves the configuration untouched.
func TestReviewWorkflow_VolatileValues(t *testing.T) {
	h := newWorkflowHarness(t)
	created := h.mustCreate(h.planFromTree(workflowResourceTree()))
	h.fake.mu.Lock()
	obj := h.fake.items["wf-test"]
	obj["updatedAt"] = "2030-05-05T05:05:05Z"
	obj["updatedBy"] = "someone-else"
	obj["workflowVersionIdentifier"] = "wfv_9999999999999999"
	h.fake.mu.Unlock()

	read := h.read(h.stateOf(&created))
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	got := h.modelOf(read.State)
	var diffs []string
	workflowTreeDiff("", workflowModelTree(&created), workflowModelTree(&got), &diffs)
	if len(diffs) > 0 {
		t.Fatalf("a volatile change shows up in the configuration attributes: %v", diffs)
	}
	if got.UpdatedBy.ValueString() != "someone-else" || got.WorkflowVersionIdentifier.ValueString() != "wfv_9999999999999999" || got.CreatedAt.ValueString() != created.CreatedAt.ValueString() {
		t.Fatalf("computed values must follow the server: %+v", got)
	}
	if !got.AllowAnyoneToViewRuns.Equal(created.AllowAnyoneToViewRuns) {
		t.Fatal("allow_anyone_to_view_runs changed")
	}
}

// V-A5b and V-A9a: see TestWorkflowResource_notFound. The probe adds the not found Read of an imported identity.
func TestReviewWorkflow_NotFound(t *testing.T) {
	h := newWorkflowHarness(t)
	read := h.read(h.importByID("wf-test"))
	if read.Diagnostics.HasError() || read.Diagnostics.WarningsCount() != 1 || !read.State.Raw.IsNull() {
		t.Fatalf("an import of a missing workflow reads as removed with one warning: %v", read.Diagnostics)
	}
}

// V-A10a
func TestReviewWorkflow_WriteBody(t *testing.T) {
	h := newWorkflowHarness(t)
	created := h.mustCreate(h.planFromTree(map[string]any{"identifier": "wf-test", "node": []any{workflowTestTrigger("t")}}))
	post := h.fake.last(http.MethodPost).body
	for k, v := range post {
		if v == nil {
			t.Errorf("POST holds a null %q", k)
		}
	}
	if post["identifier"] != "wf-test" {
		t.Errorf("POST body: %v", post)
	}

	resp := h.update(h.nextPlan(&created, func(m *workflowResourceModel) { m.Title = types.StringValue("Now titled") }), h.stateOf(&created))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	put := h.fake.last(http.MethodPut).body
	if nodes, ok := put["nodes"].([]any); !ok || len(nodes) != 1 {
		t.Errorf("a trigger-only workflow sends its one node in the PUT, got %v", put["nodes"])
	}
	if conns, ok := put["connections"].([]any); !ok || len(conns) != 0 {
		t.Errorf("a workflow without connections sends connections: [] in the PUT, got %v", put["connections"])
	}
	for _, k := range []string{"icon", "description", "category"} {
		if v, ok := put[k]; !ok || v != nil {
			t.Errorf("%s must be an explicit null, got %v (present %v)", k, v, ok)
		}
	}
	if put["title"] != "Now titled" || put["identifier"] != "wf-test" {
		t.Errorf("PUT body: %v", put)
	}
	if _, ok := put["allowAnyoneToViewRuns"]; ok {
		t.Error("an unknown allow_anyone_to_view_runs is not sent")
	}
	for _, method := range []string{http.MethodPatch} {
		if h.fake.count(method) != 0 {
			t.Errorf("%s must never be used", method)
		}
	}

	// a configured allow_anyone_to_view_runs is sent
	cur := h.modelOf(resp.State)
	resp = h.update(h.nextPlan(&cur, func(m *workflowResourceModel) { m.AllowAnyoneToViewRuns = types.BoolValue(false) }), h.stateOf(&cur))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if v := h.fake.last(http.MethodPut).body["allowAnyoneToViewRuns"]; v != false {
		t.Errorf("allowAnyoneToViewRuns = %v, want false", v)
	}
}

// V-A7a: a trigger-only configuration and one block per node type (with a trigger next to the non-trigger types) with only
// its Required fields validate and plan. An identifier-only configuration is rejected by V23 (TestWorkflowValidate_requiresTriggerNode).
func TestReviewWorkflow_MinimalConfig(t *testing.T) {
	server := workflowTestServer(t)
	ctx := context.Background()
	typ := workflowResourceSchema().Type().TerraformType(ctx)

	cases := map[string]map[string]any{"trigger only": workflowTestTreeWith([]any{workflowTestTrigger("t")})}
	for name, block := range workflowMinimalBlocks() {
		nodes := []any{workflowTestNode("n", name, block)}
		if !workflowTriggerKinds[name] {
			nodes = append(nodes, workflowTestTrigger("trg"))
		}
		cases[name] = workflowTestTreeWith(nodes)
	}
	cases["all types together"] = workflowTestTreeWith(workflowMinimalNodes())
	for name, tree := range cases {
		t.Run(name, func(t *testing.T) {
			if diags := workflowValidateTree(t, tree); len(diags) > 0 {
				t.Fatalf("validate: %v", diags)
			}
			cfg := workflowTFValue(typ, tree)
			dv, err := tfprotov6.NewDynamicValue(typ, cfg)
			if err != nil {
				t.Fatal(err)
			}
			prior, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, nil))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
				TypeName: "port_workflow", Config: &dv, ProposedNewState: &dv, PriorState: &prior,
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range resp.Diagnostics {
				if d.Severity == tfprotov6.DiagnosticSeverityError {
					t.Fatalf("plan: %s: %s", d.Summary, d.Detail)
				}
			}
			planned, err := resp.PlannedState.Unmarshal(typ)
			if err != nil {
				t.Fatal(err)
			}
			var attrs map[string]tftypes.Value
			if err := planned.As(&attrs); err != nil {
				t.Fatal(err)
			}
			if attrs["workflow_version_identifier"].IsKnown() {
				t.Error("workflow_version_identifier must be unknown in a create plan")
			}
		})
	}

	// the data source accepts its identifier-only configuration
	dsTyp := workflowDataSourceSchema().Type().TerraformType(ctx)
	dsCfg, err := tfprotov6.NewDynamicValue(dsTyp, workflowTFValue(dsTyp, map[string]any{"identifier": "wf-test"}))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_workflow", Config: &dsCfg})
	if err != nil || len(resp.Diagnostics) > 0 {
		t.Fatalf("data source validate: %v %v", err, resp.Diagnostics)
	}
}
