// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func workflowResourceTree() map[string]any {
	tree := workflowTestTree()
	tree["title"] = "Original"
	tree["description"] = "About"
	return tree
}

// workflowNextPlan is the plan Terraform makes for an update: the prior state with the configured change, the
// created_* values kept and the other computed attributes unknown.
func (h *workflowHarness) nextPlan(prior *workflowResourceModel, change func(*workflowResourceModel)) *workflowResourceModel {
	next := *prior
	next.AllowAnyoneToViewRuns = workflowUnknownBool()
	next.WorkflowVersionIdentifier = workflowUnknownString()
	next.UpdatedAt = workflowUnknownTime()
	next.UpdatedBy = workflowUnknownString()
	next.CreatedAt = workflowUnknownTime()
	next.CreatedBy = workflowUnknownString()
	change(&next)
	return &next
}

func workflowErrorsText(diags diag.Diagnostics) string {
	var sb strings.Builder
	for _, d := range diags.Errors() {
		sb.WriteString(d.Summary() + ": " + d.Detail() + "\n")
	}
	return sb.String()
}

func TestWorkflowResource_createReadUpdateCycle(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))

	if got := h.fake.count(http.MethodPost); got != 1 {
		t.Fatalf("POST count = %d", got)
	}
	post := h.fake.last(http.MethodPost).body
	for key, v := range post {
		if v == nil {
			t.Errorf("POST body holds a null %q", key)
		}
	}
	for _, forbidden := range []string{"upsert", "catalogEntity", "id"} {
		if _, ok := post[forbidden]; ok {
			t.Errorf("POST body holds %q", forbidden)
		}
	}
	if !strings.HasPrefix(state.WorkflowVersionIdentifier.ValueString(), "wfv_") || state.CreatedAt.IsNull() || state.CreatedAt.IsUnknown() {
		t.Fatalf("computed attributes not set: %+v", state)
	}

	// Read gives the state Create gave.
	createResp := h.create(h.planFromTree(workflowResourceTree())) // a second create conflicts
	if !createResp.Diagnostics.HasError() {
		t.Fatal("a second create must fail")
	}
	readResp := h.read(h.stateOf(&state))
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	readState := h.modelOf(readResp.State)
	var diffs []string
	workflowTreeDiff("", workflowModelTree(&state), workflowModelTree(&readState), &diffs)
	if len(diffs) > 0 || !state.WorkflowVersionIdentifier.Equal(readState.WorkflowVersionIdentifier) {
		t.Fatalf("read differs from create: %v", diffs)
	}

	// V-A3a: a plan equal to the state sends nothing.
	puts := h.fake.count(http.MethodPut)
	skipResp := h.update(h.nextPlan(&state, func(*workflowResourceModel) {}), h.stateOf(&state))
	if skipResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", skipResp.Diagnostics)
	}
	if h.fake.count(http.MethodPut) != puts {
		t.Fatal("an unchanged plan must not send a PUT")
	}
	skipped := h.modelOf(skipResp.State)
	if !skipped.WorkflowVersionIdentifier.Equal(state.WorkflowVersionIdentifier) || !skipped.UpdatedAt.Equal(state.UpdatedAt) || !skipped.UpdatedBy.Equal(state.UpdatedBy) || !skipped.AllowAnyoneToViewRuns.Equal(state.AllowAnyoneToViewRuns) {
		t.Fatalf("skipped update must keep the computed values of the state: %+v vs %+v", skipped, state)
	}

	// V-A4a: a title change is one PUT carrying the complete body.
	updResp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") }), h.stateOf(&state))
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	if h.fake.count(http.MethodPut) != puts+1 {
		t.Fatalf("PUT count = %d, want %d", h.fake.count(http.MethodPut), puts+1)
	}
	put := h.fake.last(http.MethodPut).body
	if put["title"] != "Renamed" || len(put["nodes"].([]any)) != 2 || len(put["connections"].([]any)) != 1 {
		t.Fatalf("PUT body is not complete: %v", put)
	}
	if put["icon"] != nil || put["category"] != nil {
		t.Errorf("unset icon and category must be sent as null: %v", put)
	}
	if _, ok := put["icon"]; !ok {
		t.Error("the PUT body must carry icon as an explicit null")
	}
	if _, ok := put["allowAnyoneToViewRuns"]; ok {
		t.Error("an unknown allow_anyone_to_view_runs must be left out of the PUT body")
	}
	updated := h.modelOf(updResp.State)
	if updated.Title.ValueString() != "Renamed" || updated.WorkflowVersionIdentifier.Equal(state.WorkflowVersionIdentifier) {
		t.Fatalf("state after update: %+v", updated)
	}
	if h.fake.count(http.MethodGet) < 1 || h.fake.count(http.MethodPatch) != 0 {
		t.Error("only POST, GET, PUT and DELETE are used")
	}
	// Port stamps every version with its own createdAt and createdBy: created_at and created_by are unknown in the update
	// plan and the state must equal what a read (refresh, import) returns afterwards.
	if updated.CreatedAt.IsUnknown() || updated.CreatedBy.IsUnknown() {
		t.Fatalf("created_at and created_by must be known after update: %v/%v", updated.CreatedAt, updated.CreatedBy)
	}
	if updated.CreatedAt.Equal(state.CreatedAt) {
		t.Fatalf("the fake gives the new version another createdAt: %v", updated.CreatedAt)
	}
	reread := h.modelOf(h.read(h.stateOf(&updated)).State)
	if !reread.CreatedAt.Equal(updated.CreatedAt) || !reread.CreatedBy.Equal(updated.CreatedBy) {
		t.Fatalf("state after update must equal a read: %v/%v vs %v/%v", updated.CreatedAt, updated.CreatedBy, reread.CreatedAt, reread.CreatedBy)
	}
}

func TestWorkflowResource_removingAnAttributeSendsNull(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	resp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Description = types.StringNull() }), h.stateOf(&state))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	put := h.fake.last(http.MethodPut).body
	if v, ok := put["description"]; !ok || v != nil {
		t.Fatalf("description must be sent as an explicit null, got %v (present %v)", v, ok)
	}
	if got := h.modelOf(resp.State); !got.Description.IsNull() {
		t.Fatalf("description = %v, want null", got.Description)
	}
}

// V-A2a
func TestWorkflowCreate_conflictIsAnAttributeErrorAtIdentifier(t *testing.T) {
	h := newWorkflowHarness(t)
	h.mustCreate(h.planFromTree(workflowResourceTree()))
	posts, gets, puts := h.fake.count(http.MethodPost), h.fake.count(http.MethodGet), h.fake.count(http.MethodPut)

	resp := h.create(h.planFromTree(workflowResourceTree()))
	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 {
		t.Fatalf("want one error, got %v", resp.Diagnostics)
	}
	withPath, ok := errs[0].(diag.DiagnosticWithPath)
	if !ok || !withPath.Path().Equal(path.Root("identifier")) {
		t.Fatalf("the error must sit at identifier: %#v", errs[0])
	}
	if !regexp.MustCompile(`(?s)already exists.*terraform import port_workflow\.`).MatchString(errs[0].Detail()) || !strings.Contains(errs[0].Detail(), "wf-test") {
		t.Fatalf("message: %s", errs[0].Detail())
	}
	if h.fake.count(http.MethodPost) != posts+1 || h.fake.count(http.MethodGet) != gets || h.fake.count(http.MethodPut) != puts {
		t.Fatal("a conflict must not be followed by a GET or a PUT")
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("the state must stay empty")
	}
}

// V-A2b: a 5xx or a transport error on create is sent once and never adopted.
func TestWorkflowCreate_serverErrorIsNotRetriedOrAdopted(t *testing.T) {
	cases := map[string]func(method, path string) (int, string, bool){
		"500": func(m, _ string) (int, string, bool) {
			return 500, `{"ok":false,"message":"boom"}`, m == http.MethodPost
		},
		"transport": func(m, _ string) (int, string, bool) { return 0, "", m == http.MethodPost },
	}
	for name, override := range cases {
		t.Run(name, func(t *testing.T) {
			h := newWorkflowHarness(t)
			h.fake.override = override
			// an object with the identifier exists already: it must not be adopted
			h.fake.items = map[string]map[string]any{"wf-test": {"identifier": "wf-test", "nodes": []any{}, "connections": []any{}}}
			resp := h.create(h.planFromTree(workflowResourceTree()))
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected an error")
			}
			text := workflowErrorsText(resp.Diagnostics)
			if !strings.Contains(text, "may have been created") || !strings.Contains(text, "terraform import port_workflow.") {
				t.Fatalf("message must mention a possible creation and the import: %s", text)
			}
			if h.fake.count(http.MethodPost) != 1 || h.fake.count(http.MethodGet) != 0 || h.fake.count(http.MethodPut) != 0 {
				t.Fatalf("requests: %+v", h.fake.requests)
			}
			if !resp.State.Raw.IsNull() {
				t.Fatal("the state must stay empty")
			}
		})
	}
}

// V-A11c (ledger G6): an apply-time message that names a node or a connection lands on that block.
func TestWorkflowDiagnostics_attributePath(t *testing.T) {
	cases := []struct {
		name, message string
		wantPath      string
	}{
		{"node slash", "workflow validation failed at nodes/3: unknown blueprint", "node[3]"},
		{"node bracket", "Invalid nodes[2].config.blueprintIdentifier", "node[2]"},
		{"connection", "connections[1]: target node does not exist", "connections[1]"},
		{"connection slash", "/connections/0/targetIdentifier is invalid", "connections[0]"},
		{"generic", "workflow could not be saved", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := &portclient.WorkflowError{Status: 422, Message: c.message, TraceID: "trace-123"}
			var diags diag.Diagnostics
			workflowAddAPIError(&diags, "Updating", err)
			if len(diags.Errors()) != 1 {
				t.Fatalf("diagnostics: %v", diags)
			}
			got := diags.Errors()[0]
			if !strings.Contains(got.Detail(), c.message) || !strings.Contains(got.Detail(), "trace-123") {
				t.Errorf("the message and trace id must be kept: %s", got.Detail())
			}
			withPath, hasPath := got.(diag.DiagnosticWithPath)
			if c.wantPath == "" {
				if hasPath {
					t.Errorf("a generic message must not have a path: %v", withPath.Path())
				}
				return
			}
			if !hasPath || withPath.Path().String() != c.wantPath {
				t.Errorf("path = %v, want %s", got, c.wantPath)
			}
		})
	}
}

func TestWorkflowUpdate_failedPutLeavesStateUntouched(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	h.fake.override = func(method, _ string) (int, string, bool) {
		return 422, `{"ok":false,"error":"invalid","message":"nodes[1] has an unknown blueprint"}`, method == http.MethodPut
	}
	prior := h.stateOf(&state)
	resp := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") }), prior)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error")
	}
	withPath, ok := resp.Diagnostics.Errors()[0].(diag.DiagnosticWithPath)
	if !ok || withPath.Path().String() != "node[1]" {
		t.Fatalf("diagnostic: %#v", resp.Diagnostics.Errors()[0])
	}
	if got := h.modelOf(resp.State); got.Title.ValueString() != "Original" {
		t.Fatalf("state was written: title %q", got.Title.ValueString())
	}
	if h.fake.count(http.MethodPut) != 1 {
		t.Fatalf("a failed PUT is sent once, got %d", h.fake.count(http.MethodPut))
	}
}

func TestWorkflowResource_identityFollowsTheResource(t *testing.T) {
	h := newWorkflowHarness(t)
	created := h.create(h.planFromTree(workflowResourceTree()))
	var identity workflowIdentityModel
	if diags := created.Identity.Get(h.ctx, &identity); diags.HasError() || identity.Identifier.ValueString() != "wf-test" {
		t.Fatalf("create identity: %v %v", identity, diags)
	}
	state := h.modelOf(created.State)
	read := h.read(h.stateOf(&state))
	if diags := read.Identity.Get(h.ctx, &identity); diags.HasError() || identity.Identifier.ValueString() != "wf-test" {
		t.Fatalf("read identity: %v %v", identity, diags)
	}
	upd := h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("x") }), h.stateOf(&state))
	if diags := upd.Identity.Get(h.ctx, &identity); diags.HasError() || identity.Identifier.ValueString() != "wf-test" {
		t.Fatalf("update identity: %v %v", identity, diags)
	}
}

// V-A5b and V-A9a
func TestWorkflowResource_notFound(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	prior := h.stateOf(&state)

	h.fake.mu.Lock()
	delete(h.fake.items, "wf-test")
	h.fake.mu.Unlock()

	read := h.read(prior)
	if read.Diagnostics.HasError() || read.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("read of a deleted workflow must warn once: %v", read.Diagnostics)
	}
	if !read.State.Raw.IsNull() {
		t.Fatal("the state must be removed")
	}
	var identity workflowIdentityModel
	if diags := read.Identity.Get(h.ctx, &identity); diags.HasError() || identity.Identifier.ValueString() != "wf-test" {
		t.Fatalf("the identity must be the prior identifier: %v %v", identity, diags)
	}

	del := &resource.DeleteResponse{}
	h.res.Delete(h.ctx, resource.DeleteRequest{State: prior}, del)
	if del.Diagnostics.HasError() {
		t.Fatalf("delete of a missing workflow must succeed: %v", del.Diagnostics)
	}
}

func TestWorkflowResource_deleteRemovesTheWorkflow(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	del := &resource.DeleteResponse{}
	h.res.Delete(h.ctx, resource.DeleteRequest{State: h.stateOf(&state)}, del)
	if del.Diagnostics.HasError() || h.fake.count(http.MethodDelete) != 1 || len(h.fake.items) != 0 {
		t.Fatalf("delete: %v, items %d", del.Diagnostics, len(h.fake.items))
	}
}

// V-A20a: a node type the provider does not model is an error, never a silent drop.
func TestWorkflowResource_unsupportedNodeTypesFail(t *testing.T) {
	for _, tag := range []string{"DECISION", "CURSOR_AGENT", "RESOLVED_EVENT_TRIGGER", "FOO"} {
		t.Run(tag, func(t *testing.T) {
			h := newWorkflowHarness(t)
			state := h.mustCreate(h.planFromTree(workflowResourceTree()))
			h.fake.mu.Lock()
			nodes := h.fake.items["wf-test"]["nodes"].([]any)
			h.fake.items["wf-test"]["nodes"] = append(nodes, map[string]any{"identifier": "odd", "config": map[string]any{"type": tag}})
			h.fake.mu.Unlock()
			puts := h.fake.count(http.MethodPut)

			read := h.read(h.stateOf(&state))
			text := workflowErrorsText(read.Diagnostics)
			if !read.Diagnostics.HasError() || !strings.Contains(text, "odd") || !strings.Contains(text, tag) {
				t.Fatalf("read must fail naming the node and its type: %q", text)
			}
			if read.State.Raw.IsNull() {
				t.Fatal("the state must not be removed")
			}
			if got := h.modelOf(read.State); got.Title.ValueString() != "Original" {
				t.Fatal("the state must stay untouched")
			}

			// import then read
			imp := &resource.ImportStateResponse{State: h.nullState(), Identity: h.identity()}
			h.res.ImportState(h.ctx, resource.ImportStateRequest{ID: "wf-test"}, imp)
			if imp.Diagnostics.HasError() {
				t.Fatal(imp.Diagnostics)
			}
			afterImport := h.read(imp.State)
			if !afterImport.Diagnostics.HasError() {
				t.Fatal("import then read must fail")
			}

			// the data source fails too
			ds := &workflowDataSource{client: h.client}
			dsResp := h.readDataSource(ds, "wf-test")
			if !dsResp.Diagnostics.HasError() || !strings.Contains(workflowErrorsText(dsResp.Diagnostics), tag) {
				t.Fatalf("data source: %v", dsResp.Diagnostics)
			}
			if h.fake.count(http.MethodPut) != puts {
				t.Fatal("no PUT may be built from a partial graph")
			}
		})
	}
}

// V-A9b: the import ID grammar.
func TestWorkflowImportState_identifierGrammar(t *testing.T) {
	h := newWorkflowHarness(t)
	good := []string{"wf-1", "a_b:c@d", "Ünï", strings.Repeat("a", 60)}
	bad := []string{"", "has space", "slash/inside", strings.Repeat("a", 61), "dot.dot"}
	for _, id := range good {
		resp := &resource.ImportStateResponse{State: h.nullState(), Identity: h.identity()}
		h.res.ImportState(h.ctx, resource.ImportStateRequest{ID: id}, resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("%q must be accepted: %v", id, resp.Diagnostics)
		}
		var got types.String
		resp.State.GetAttribute(h.ctx, path.Root("identifier"), &got)
		if got.ValueString() != id {
			t.Errorf("identifier = %q, want %q", got.ValueString(), id)
		}
	}
	for _, id := range bad {
		resp := &resource.ImportStateResponse{State: h.nullState(), Identity: h.identity()}
		h.res.ImportState(h.ctx, resource.ImportStateRequest{ID: id}, resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("%q must be rejected", id)
		}
	}
}

func TestWorkflowImportState_identityWinsOverID(t *testing.T) {
	h := newWorkflowHarness(t)
	identity := h.identity()
	if diags := identity.Set(h.ctx, workflowIdentityModel{Identifier: types.StringValue("from-identity")}); diags.HasError() {
		t.Fatal(diags)
	}
	resp := &resource.ImportStateResponse{State: h.nullState(), Identity: h.identity()}
	h.res.ImportState(h.ctx, resource.ImportStateRequest{ID: "from-id", Identity: identity}, resp)
	var got types.String
	resp.State.GetAttribute(h.ctx, path.Root("identifier"), &got)
	if resp.Diagnostics.HasError() || got.ValueString() != "from-identity" {
		t.Fatalf("identifier = %q, %v", got.ValueString(), resp.Diagnostics)
	}
}

func TestWorkflowResource_requiresAConfiguredClient(t *testing.T) {
	r := &workflowResource{}
	resp := &resource.ReadResponse{}
	r.Read(context.Background(), resource.ReadRequest{}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error without a client")
	}
}

// TestWorkflowUpdate_skipsUnchangedPut is V-A3a (ledger G4): a plan that equals the state sends no PUT and keeps the
// computed values of the state; a changed plan sends exactly one.
func TestWorkflowUpdate_skipsUnchangedPut(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))

	puts := h.fake.count(http.MethodPut)
	resp := h.update(h.nextPlan(&state, func(*workflowResourceModel) {}), h.stateOf(&state))
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if h.fake.count(http.MethodPut) != puts {
		t.Fatal("an unchanged plan must not send a PUT")
	}
	skipped := h.modelOf(resp.State)
	if !skipped.WorkflowVersionIdentifier.Equal(state.WorkflowVersionIdentifier) || !skipped.UpdatedAt.Equal(state.UpdatedAt) || !skipped.UpdatedBy.Equal(state.UpdatedBy) {
		t.Fatalf("a skipped update must keep the version and update stamps of the state: %+v vs %+v", skipped, state)
	}

	resp = h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("Renamed") }), h.stateOf(&state))
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if h.fake.count(http.MethodPut) != puts+1 {
		t.Fatalf("a changed plan sends one PUT, got %d", h.fake.count(http.MethodPut)-puts)
	}
}

// workflowFastConsistency shortens the wait for Port to agree with an acknowledged write.
func workflowFastConsistency(t *testing.T, timeout time.Duration) {
	t.Helper()
	oldTimeout, oldPoll := portclient.WorkflowConsistencyTimeout, portclient.WorkflowConsistencyPoll
	portclient.WorkflowConsistencyTimeout, portclient.WorkflowConsistencyPoll = timeout, time.Millisecond
	t.Cleanup(func() {
		portclient.WorkflowConsistencyTimeout, portclient.WorkflowConsistencyPoll = oldTimeout, oldPoll
	})
}

// F-smoke-basic: Port can answer a GET with 404 for a moment after it acknowledged the POST. Create waits until the
// workflow is readable, so the refresh that follows an apply does not drop it from the state and leave it in Port.
func TestWorkflowCreate_waitsUntilReadable(t *testing.T) {
	workflowFastConsistency(t, 5*time.Second)
	h := newWorkflowHarness(t)
	gets := 0
	h.fake.override = func(method, _ string) (int, string, bool) {
		if method != http.MethodGet {
			return 0, "", false
		}
		if gets++; gets <= 3 {
			return http.StatusNotFound, `{"ok":false,"error":"not_found"}`, true
		}
		return 0, "", false
	}
	resp := h.create(h.planFromTree(workflowResourceTree()))
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 0 {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	if got := h.fake.count(http.MethodGet); got != 4 {
		t.Fatalf("GET count = %d, want 4 (three 404 answers, then the workflow)", got)
	}
	if got := h.fake.count(http.MethodPost); got != 1 {
		t.Fatalf("POST count = %d, want 1: the create is sent once", got)
	}
	if state := h.modelOf(resp.State); state.Identifier.ValueString() != "wf-test" {
		t.Fatalf("state: %+v", state)
	}
}

// A workflow that Port never returns is reported with a warning, and the state keeps it: it is never lost.
func TestWorkflowCreate_neverReadableKeepsStateAndWarns(t *testing.T) {
	workflowFastConsistency(t, 30*time.Millisecond)
	h := newWorkflowHarness(t)
	h.fake.override = func(method, _ string) (int, string, bool) {
		return http.StatusNotFound, `{"ok":false,"error":"not_found"}`, method == http.MethodGet
	}
	resp := h.create(h.planFromTree(workflowResourceTree()))
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("create must warn once and not fail: %v", resp.Diagnostics)
	}
	if resp.State.Raw.IsNull() {
		t.Fatal("the state must keep the created workflow")
	}
	var identity workflowIdentityModel
	if diags := resp.Identity.Get(h.ctx, &identity); diags.HasError() || identity.Identifier.ValueString() != "wf-test" {
		t.Fatalf("identity: %v %v", identity, diags)
	}
	if !strings.Contains(resp.Diagnostics.Warnings()[0].Detail(), "terraform import port_workflow.") {
		t.Errorf("the warning must give the import command: %s", resp.Diagnostics.Warnings()[0].Detail())
	}
}

// A GET that fails for another reason is not waited for.
func TestWorkflowCreate_readErrorDoesNotWaitAndKeepsState(t *testing.T) {
	workflowFastConsistency(t, 5*time.Second)
	h := newWorkflowHarness(t)
	h.fake.override = func(method, _ string) (int, string, bool) {
		return http.StatusForbidden, `{"ok":false,"error":"forbidden","message":"no"}`, method == http.MethodGet
	}
	resp := h.create(h.planFromTree(workflowResourceTree()))
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 || resp.State.Raw.IsNull() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	if got := h.fake.count(http.MethodGet); got != 1 {
		t.Fatalf("GET count = %d, want 1", got)
	}
}

// Port can still return the workflow for a moment after it acknowledged the DELETE: Delete waits until it is gone.
func TestWorkflowDelete_waitsUntilGone(t *testing.T) {
	workflowFastConsistency(t, 5*time.Second)
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	deleted, staleReads := false, 0
	h.fake.override = func(method, _ string) (int, string, bool) {
		switch {
		case method == http.MethodDelete:
			deleted = true
			return http.StatusOK, `{"ok":true}`, true // acknowledged, but the object stays readable for a moment
		case method == http.MethodGet && deleted:
			if staleReads++; staleReads > 2 {
				return http.StatusNotFound, `{"ok":false,"error":"not_found"}`, true
			}
		}
		return 0, "", false
	}
	h.fake.mu.Lock()
	getsBefore := 0
	for _, r := range h.fake.requests {
		if r.method == http.MethodGet {
			getsBefore++
		}
	}
	h.fake.mu.Unlock()
	del := &resource.DeleteResponse{}
	h.res.Delete(h.ctx, resource.DeleteRequest{State: h.stateOf(&state)}, del)
	if del.Diagnostics.HasError() {
		t.Fatalf("delete: %v", del.Diagnostics)
	}
	if got := h.fake.count(http.MethodGet) - getsBefore; got != 3 {
		t.Fatalf("reads after the DELETE = %d, want 3 (two stale answers, then not found)", got)
	}
}

func TestWorkflowDelete_stillReadableFails(t *testing.T) {
	workflowFastConsistency(t, 30*time.Millisecond)
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	h.fake.override = func(method, _ string) (int, string, bool) {
		return http.StatusOK, `{"ok":true}`, method == http.MethodDelete
	}
	del := &resource.DeleteResponse{}
	h.res.Delete(h.ctx, resource.DeleteRequest{State: h.stateOf(&state)}, del)
	if !del.Diagnostics.HasError() || !strings.Contains(workflowErrorsText(del.Diagnostics), "still readable") {
		t.Fatalf("a workflow that stays readable after the DELETE must fail the delete: %v", del.Diagnostics)
	}
}
