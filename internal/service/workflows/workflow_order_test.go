// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func workflowAPIWorkflow(t *testing.T, nodes []any, conns []any) *portclient.Workflow {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"identifier": "wf-test", "nodes": nodes, "connections": conns})
	if err != nil {
		t.Fatal(err)
	}
	var wf portclient.Workflow
	if err := json.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	return &wf
}

func workflowAPIConn(from, to, outlet string, fallback bool) map[string]any {
	c := map[string]any{"sourceIdentifier": from, "targetIdentifier": to}
	if outlet != "" {
		c["sourceOutletIdentifier"] = outlet
	}
	if fallback {
		c["fallback"] = true
	}
	return c
}

func workflowNodeIDs(t *testing.T, m *workflowResourceModel) string {
	t.Helper()
	var ids []string
	for _, n := range workflowModelTree(m)["node"].([]any) {
		ids = append(ids, n.(map[string]any)["identifier"].(string))
	}
	return strings.Join(ids, ",")
}

func workflowConnKeys(m *workflowResourceModel) string {
	var keys []string
	for _, c := range workflowModelTree(m)["connections"].([]any) {
		cm := c.(map[string]any)
		key := cm["source_identifier"].(string) + ">" + cm["target_identifier"].(string)
		if o, ok := cm["source_outlet_identifier"].(string); ok {
			key += "/" + o
		}
		if cm["fallback"] == true {
			key += "/fallback"
		}
		keys = append(keys, key)
	}
	return strings.Join(keys, " ")
}

// V-A8d': without a prior (import, data source, list) nodes are ordered by identifier and connections by source,
// target, outlet and fallback; with a prior the prior order wins and unmatched items follow in the canonical order.
func TestWorkflowFlatten_order(t *testing.T) {
	outlets := []any{map[string]any{"identifier": "b", "expression": ".b"}, map[string]any{"identifier": "a", "expression": ".a"}}
	wf := workflowAPIWorkflow(t,
		[]any{
			workflowAPINode("trigger", "WORKFLOW_TRIGGER", map[string]any{}),
			workflowAPINode("check", "CONDITION", map[string]any{"outlets": outlets}),
			workflowAPINode("approval", "KAFKA", map[string]any{"payload": map[string]any{"k": "v"}}),
		},
		[]any{
			workflowAPIConn("check", "approval", "b", false),
			workflowAPIConn("check", "approval", "", true),
			workflowAPIConn("approval", "trigger", "", false),
			workflowAPIConn("check", "approval", "a", false),
		})
	got, err := workflowFlatten(wf, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ids := workflowNodeIDs(t, &got); ids != "approval,check,trigger" {
		t.Errorf("nodes without a prior = %s, want identifier order", ids)
	}
	if keys := workflowConnKeys(&got); keys != "approval>trigger check>approval/fallback check>approval/a check>approval/b" {
		t.Errorf("connections without a prior = %s", keys)
	}
	check := workflowModelTree(&got)["node"].([]any)[1].(map[string]any)["condition"].(map[string]any)["outlets"].([]any)
	if check[0].(map[string]any)["identifier"] != "b" || check[1].(map[string]any)["identifier"] != "a" {
		t.Errorf("condition outlets are evaluated in order and keep Port's order, got %v", check)
	}

	// a prior [trigger, check] and a response that adds zeta and alpha: prior order, then the new items by identifier
	prior := workflowTestModel(t, map[string]any{"identifier": "wf-test",
		"node":        []any{workflowTestTrigger("trigger"), workflowTestKafka("check")},
		"connections": []any{workflowTestConn("trigger", "check")}})
	more := workflowAPIWorkflow(t,
		[]any{
			workflowAPINode("trigger", "WORKFLOW_TRIGGER", map[string]any{}),
			workflowAPINode("zeta", "KAFKA", map[string]any{"payload": map[string]any{"k": "v"}}),
			workflowAPINode("check", "KAFKA", map[string]any{"payload": map[string]any{"k": "v"}}),
			workflowAPINode("alpha", "KAFKA", map[string]any{"payload": map[string]any{"k": "v"}}),
		},
		[]any{
			workflowAPIConn("trigger", "zeta", "", false),
			workflowAPIConn("trigger", "check", "", false),
			workflowAPIConn("trigger", "alpha", "", false),
		})
	got, err = workflowFlatten(more, prior)
	if err != nil {
		t.Fatal(err)
	}
	if ids := workflowNodeIDs(t, &got); ids != "trigger,check,alpha,zeta" {
		t.Errorf("nodes with a prior = %s, want trigger,check,alpha,zeta", ids)
	}
	if keys := workflowConnKeys(&got); keys != "trigger>check trigger>alpha trigger>zeta" {
		t.Errorf("connections with a prior = %s", keys)
	}
}

// V-A3c: a plan that differs from the state only in the order of nodes and connections sends no PUT; the state takes
// the order of the plan and keeps the computed values of the prior state. Reordering condition outlets is a change.
func TestWorkflowUpdate_reorderOnlySkipsPut(t *testing.T) {
	h := newWorkflowHarness(t)
	condition := func(first, second string) map[string]any {
		return workflowTestNode("c", "condition", map[string]any{"outlets": []any{
			map[string]any{"identifier": first, "expression": "." + first},
			map[string]any{"identifier": second, "expression": "." + second},
		}})
	}
	conns := func(order ...[2]string) []any {
		var out []any
		for _, c := range order {
			out = append(out, workflowTestConn(c[0], c[1]))
		}
		return out
	}
	tree := workflowTestTreeWith(
		[]any{workflowTestKafka("a"), condition("x", "y"), workflowTestTrigger("t")},
		conns([2]string{"c", "a"}, [2]string{"t", "c"})...)
	state := h.mustCreate(h.planFromTree(tree))
	puts := h.fake.count(http.MethodPut)

	reversed := workflowTestModel(t, workflowTestTreeWith(
		[]any{workflowTestTrigger("t"), condition("x", "y"), workflowTestKafka("a")},
		conns([2]string{"t", "c"}, [2]string{"c", "a"})...))
	resp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Node, m.Connections = reversed.Node, reversed.Connections }), h.stateOf(&state))
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if h.fake.count(http.MethodPut) != puts {
		t.Fatal("a plan that only reorders nodes and connections must not send a PUT")
	}
	got := h.modelOf(resp.State)
	if ids := workflowNodeIDs(t, &got); ids != "t,c,a" {
		t.Errorf("the state takes the order of the plan, got %s", ids)
	}
	if keys := workflowConnKeys(&got); keys != "t>c c>a" {
		t.Errorf("connections = %s", keys)
	}
	if !got.WorkflowVersionIdentifier.Equal(state.WorkflowVersionIdentifier) || !got.UpdatedAt.Equal(state.UpdatedAt) || !got.UpdatedBy.Equal(state.UpdatedBy) ||
		!got.CreatedAt.Equal(state.CreatedAt) || !got.CreatedBy.Equal(state.CreatedBy) || !got.AllowAnyoneToViewRuns.Equal(state.AllowAnyoneToViewRuns) {
		t.Fatalf("the computed values must be the prior ones: %+v vs %+v", got, state)
	}

	swapped := workflowTestModel(t, workflowTestTreeWith(
		[]any{workflowTestKafka("a"), condition("y", "x"), workflowTestTrigger("t")},
		conns([2]string{"c", "a"}, [2]string{"t", "c"})...))
	resp = h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Node, m.Connections = swapped.Node, swapped.Connections }), h.stateOf(&state))
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if h.fake.count(http.MethodPut) != puts+1 {
		t.Fatalf("swapped condition outlets are a change and send exactly one PUT, got %d", h.fake.count(http.MethodPut)-puts)
	}
}

// V-RV2: the read after the PUT fails or never shows the new version -> an error that says the write succeeded, the
// state is the prior state (not the plan, not the PUT answer) and the PUT is not repeated.
func TestWorkflowUpdate_readBackFails(t *testing.T) {
	check := func(t *testing.T, h *workflowHarness, state workflowResourceModel, resp interface {
		HasError() bool
	}, text string, raw func() bool) {
		t.Helper()
		if !resp.HasError() {
			t.Fatal("a read back that fails is an error")
		}
		if !strings.Contains(text, "was updated") {
			t.Errorf("the error must say the write succeeded: %q", text)
		}
		h.fake.mu.Lock()
		putVersion, _ := h.fake.items["wf-test"]["workflowVersionIdentifier"].(string)
		h.fake.mu.Unlock()
		if putVersion == "" || !strings.Contains(text, putVersion) {
			t.Errorf("the error must name the version the PUT created (%s): %q", putVersion, text)
		}
		if !raw() {
			t.Error("the state must be the prior state")
		}
		if n := h.fake.count(http.MethodPut); n != 1 {
			t.Errorf("exactly one PUT, got %d", n)
		}
	}
	newHarness := func(t *testing.T) (*workflowHarness, workflowResourceModel) {
		h := newWorkflowHarness(t)
		state := h.mustCreate(h.planFromTree(workflowResourceTree()))
		h.fake.mu.Lock()
		h.fake.requests = nil
		h.fake.mu.Unlock()
		return h, state
	}

	t.Run("timeout", func(t *testing.T) {
		workflowFastConsistency(t, 40*time.Millisecond)
		h, state := newHarness(t)
		h.fake.override = func(method, path string) (int, string, bool) {
			if method == http.MethodGet && h.fake.putsLocked() > 0 {
				return http.StatusNotFound, `{"ok":false,"error":"not_found"}`, true
			}
			return 0, "", false
		}
		prior := h.stateOf(&state)
		resp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") }), prior)
		check(t, h, state, &resp.Diagnostics, workflowErrorsText(resp.Diagnostics), func() bool { return resp.State.Raw.Equal(prior.Raw) })
	})

	t.Run("read error", func(t *testing.T) {
		h, state := newHarness(t)
		h.fake.override = func(method, path string) (int, string, bool) {
			if method == http.MethodGet && h.fake.putsLocked() > 0 {
				return http.StatusForbidden, `{"ok":false,"error":"forbidden"}`, true
			}
			return 0, "", false
		}
		prior := h.stateOf(&state)
		resp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") }), prior)
		check(t, h, state, &resp.Diagnostics, workflowErrorsText(resp.Diagnostics), func() bool { return resp.State.Raw.Equal(prior.Raw) })
	})

	t.Run("context cancelled", func(t *testing.T) {
		workflowFastConsistency(t, 5*time.Second)
		h, state := newHarness(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.ctx = ctx
		h.fake.override = func(method, path string) (int, string, bool) {
			if method == http.MethodGet && h.fake.putsLocked() > 0 {
				cancel()
				return http.StatusNotFound, `{"ok":false,"error":"not_found"}`, true
			}
			return 0, "", false
		}
		prior := h.stateOf(&state)
		resp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") }), prior)
		check(t, h, state, &resp.Diagnostics, workflowErrorsText(resp.Diagnostics), func() bool { return resp.State.Raw.Equal(prior.Raw) })
	})
}

// V-RV2: a read that still returns the old version is lag, not a failure; the state comes from the new version.
func TestWorkflowUpdate_readBackWaitsForVersion(t *testing.T) {
	workflowFastConsistency(t, 5*time.Second)
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	stale := 0
	h.fake.onRead = func(obj map[string]any) {
		if h.fake.putsLocked() > 0 && stale < 2 {
			stale++
			obj["workflowVersionIdentifier"] = state.WorkflowVersionIdentifier.ValueString()
			obj["title"] = "Original"
			obj["createdAt"] = "2000-01-01T00:00:00Z"
		}
	}
	resp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") }), h.stateOf(&state))
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if stale != 2 {
		t.Fatalf("the stale read must have been served twice, got %d", stale)
	}
	got := h.modelOf(resp.State)
	h.fake.mu.Lock()
	want := h.fake.items["wf-test"]
	h.fake.mu.Unlock()
	if got.WorkflowVersionIdentifier.ValueString() != want["workflowVersionIdentifier"] || got.WorkflowVersionIdentifier.Equal(state.WorkflowVersionIdentifier) {
		t.Errorf("the state must hold the new version, got %s", got.WorkflowVersionIdentifier)
	}
	if got.CreatedAt.ValueString() != want["createdAt"] || got.Title.ValueString() != "Renamed" {
		t.Errorf("the state must come from the read of the new version: %+v", got)
	}
}

// V-A8c': created_* and updated_* are unknown in a plan with a real change; after the Update they equal a following
// Read although the PUT answer carries other createdAt and createdBy values than a GET.
func TestWorkflowUpdate_computedValuesEqualAFollowingRead(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	h.fake.onPutAnswer = func(obj map[string]any) {
		obj["createdAt"] = "1999-09-09T09:09:09Z"
		obj["createdBy"] = "put-answer"
	}
	plan := h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") })
	for name, unknown := range map[string]bool{"created_at": plan.CreatedAt.IsUnknown(), "created_by": plan.CreatedBy.IsUnknown(),
		"updated_at": plan.UpdatedAt.IsUnknown(), "updated_by": plan.UpdatedBy.IsUnknown(), "version": plan.WorkflowVersionIdentifier.IsUnknown()} {
		if !unknown {
			t.Errorf("%s must be unknown in a plan with a real change", name)
		}
	}
	resp := h.update(plan, h.stateOf(&state))
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	updated := h.modelOf(resp.State)
	read := h.read(resp.State)
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	refreshed := h.modelOf(read.State)
	if !updated.CreatedAt.Equal(refreshed.CreatedAt) || !updated.CreatedBy.Equal(refreshed.CreatedBy) || !updated.UpdatedAt.Equal(refreshed.UpdatedAt) ||
		!updated.UpdatedBy.Equal(refreshed.UpdatedBy) || !updated.WorkflowVersionIdentifier.Equal(refreshed.WorkflowVersionIdentifier) {
		t.Fatalf("after Update the computed values must equal a following Read:\n%+v\n%+v", updated, refreshed)
	}
	if updated.CreatedBy.ValueString() == "put-answer" || updated.CreatedBy.Equal(state.CreatedBy) {
		t.Fatalf("created_by must come from the GET of the new version, got %s", updated.CreatedBy)
	}
}

// The acceptance reorder step swaps exactly two nodes and two connections of the test resource and nothing else.
func TestWorkflowAccSwapBlocks(t *testing.T) {
	orig := testAccPortWorkflowGraphConfig("p", "bp", "T", 5)
	swapped := testAccWorkflowSwapBlocks(orig)
	if swapped == orig || len(swapped) != len(orig) {
		t.Fatalf("the swap must reorder the configuration and keep its content (len %d vs %d)", len(swapped), len(orig))
	}
	ids := func(config string) string {
		start := strings.Index(config, `resource "port_workflow" "test"`)
		var out []string
		for _, loc := range testAccWorkflowTopLevelBlock.FindAllStringIndex(config[start:], -1) {
			block := config[start:][loc[0]:loc[1]]
			for _, line := range strings.Split(block, "\n")[2:4] {
				out = append(out, strings.Join(strings.Fields(line), ""))
			}
		}
		return strings.Join(out, " ")
	}
	want := strings.Fields(ids(orig))
	got := strings.Fields(ids(swapped))
	if len(want) != 30 || len(got) != len(want) {
		t.Fatalf("blocks found: %d and %d, want 15 nodes and connections", len(want), len(got))
	}
	diff := 0
	for i := range want {
		if want[i] != got[i] {
			diff++
		}
	}
	if diff == 0 || diff > 8 {
		t.Fatalf("unexpected reordering: %v -> %v", want, got)
	}
	if ids(swapped) == ids(orig) || strings.Count(swapped, "node {") != strings.Count(orig, "node {") {
		t.Fatal("blocks lost")
	}
}
