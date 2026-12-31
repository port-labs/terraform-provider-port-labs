// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

type workflowFakeRequest struct {
	method, path string
	body         map[string]any
}

// workflowFakePort is an in-memory Port workflow API: it stores the objects the way the server answers them and
// records every request. The hooks let a test make it answer like the live API does.
type workflowFakePort struct {
	mu       sync.Mutex
	items    map[string]map[string]any
	requests []workflowFakeRequest
	version  int

	// override answers a request with a fixed status and body instead of the normal handling (return false to skip).
	override func(method, path string) (status int, body string, ok bool)
	// onRead may rewrite a deep copy of the object a GET answers with (server defaults, reordering).
	onRead func(obj map[string]any)
	// onPutAnswer may rewrite a deep copy of the object a PUT answers with; the stored object, which every GET
	// returns, is not changed (live Port answers a PUT with other createdAt and createdBy values than the next GET).
	onPutAnswer func(obj map[string]any)
}

// putsLocked counts the PUT requests so far; the caller holds f.mu (hooks run under it).
func (f *workflowFakePort) putsLocked() int {
	n := 0
	for _, r := range f.requests {
		if r.method == http.MethodPut {
			n++
		}
	}
	return n
}

func workflowDeepCopy(v any) any {
	raw, _ := json.Marshal(v)
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var out any
	_ = dec.Decode(&out)
	return out
}

func (f *workflowFakePort) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r.method == method {
			n++
		}
	}
	return n
}

func (f *workflowFakePort) last(method string) workflowFakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.requests) - 1; i >= 0; i-- {
		if f.requests[i].method == method {
			return f.requests[i]
		}
	}
	return workflowFakeRequest{}
}

func (f *workflowFakePort) stamp(obj map[string]any, created bool) {
	f.version++
	obj["workflowVersionIdentifier"] = fmt.Sprintf("wfv_%016d", f.version)
	obj["updatedAt"] = fmt.Sprintf("2026-01-01T00:00:%02dZ", f.version%60)
	obj["updatedBy"] = "tester"
	if created {
		obj["createdAt"] = "2026-01-01T00:00:00Z"
		obj["createdBy"] = "tester"
	}
}

func (f *workflowFakePort) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/auth/access_token" {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "accessToken": "tok", "expiresIn": 3600})
		return
	}
	var body map[string]any
	if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut) {
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		_ = dec.Decode(&body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.items == nil {
		f.items = map[string]map[string]any{}
	}
	f.requests = append(f.requests, workflowFakeRequest{r.Method, r.URL.Path, body})
	w.Header().Set("Content-Type", "application/json")
	if f.override != nil {
		if status, text, ok := f.override(r.Method, r.URL.Path); ok {
			if status == 0 {
				// a dropped connection
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, _ := hj.Hijack()
					_ = conn.Close()
				}
				return
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(text))
			return
		}
	}
	reply := func(obj map[string]any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "workflow": obj})
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/workflows/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/workflows":
		var list []any
		for _, obj := range f.items {
			list = append(list, map[string]any{"identifier": obj["identifier"], "title": obj["title"], "workflowVersionIdentifier": obj["workflowVersionIdentifier"]})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "workflows": list})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/workflows":
		ident, _ := body["identifier"].(string)
		if !workflowFakeHasTrigger(body) {
			// the live answer of Port (gate:smoke, CodeBuild 04912934-7cab-49f4-822a-18543277d47e)
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_request","message":"Workflow must have a trigger node at \\"nodes\\""}`))
			return
		}
		if _, exists := f.items[ident]; exists {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"ok":false,"error":"workflow_already_exists","message":"Workflow already exists"}`))
			return
		}
		obj := workflowDeepCopy(body).(map[string]any)
		if _, ok := obj["allowAnyoneToViewRuns"]; !ok {
			obj["allowAnyoneToViewRuns"] = true
		}
		f.stamp(obj, true)
		f.items[ident] = obj
		reply(obj)
	case r.Method == http.MethodPut:
		old, exists := f.items[id]
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_found"}`))
			return
		}
		obj := workflowDeepCopy(body).(map[string]any)
		for k, v := range obj {
			if v == nil {
				delete(obj, k)
			}
		}
		if _, ok := obj["allowAnyoneToViewRuns"]; !ok {
			obj["allowAnyoneToViewRuns"] = old["allowAnyoneToViewRuns"]
		}
		f.stamp(obj, false)
		// live Port gives every new workflow version its own createdAt and createdBy (CodeBuild TestAccPortWorkflow_update)
		obj["createdAt"] = fmt.Sprintf("2026-02-01T00:00:%02dZ", f.version%60)
		obj["createdBy"] = "tester-v" + fmt.Sprint(f.version)
		_ = old
		f.items[id] = obj
		answer := obj
		if f.onPutAnswer != nil {
			answer = workflowDeepCopy(obj).(map[string]any)
			f.onPutAnswer(answer)
		}
		reply(answer)
	case r.Method == http.MethodGet:
		obj, exists := f.items[id]
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_found"}`))
			return
		}
		out := workflowDeepCopy(obj).(map[string]any)
		if f.onRead != nil {
			f.onRead(out)
		}
		reply(out)
	case r.Method == http.MethodDelete:
		if _, exists := f.items[id]; !exists {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_found"}`))
			return
		}
		delete(f.items, id)
		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		http.NotFound(w, r)
	}
}

// workflowHarness drives the resource methods the way the framework does.
type workflowHarness struct {
	t      *testing.T
	fake   *workflowFakePort
	client *portclient.Client
	res    *workflowResource
	ctx    context.Context
}

func newWorkflowHarness(t *testing.T) *workflowHarness {
	t.Helper()
	fake := &workflowFakePort{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	c := portclient.NewClient(srv.URL, "id", "secret", "static-token")
	return &workflowHarness{t: t, fake: fake, client: c, res: &workflowResource{client: c}, ctx: context.Background()}
}

func (h *workflowHarness) nullState() tfsdk.State {
	s := workflowResourceSchema()
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(h.ctx), nil)}
}

func (h *workflowHarness) identity() *tfsdk.ResourceIdentity {
	s := workflowIdentitySchema()
	return &tfsdk.ResourceIdentity{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(h.ctx), nil)}
}

func (h *workflowHarness) stateOf(m *workflowResourceModel) tfsdk.State {
	st := h.nullState()
	if diags := st.Set(h.ctx, m); diags.HasError() {
		h.t.Fatalf("state set: %v", diags)
	}
	return st
}

func (h *workflowHarness) planOf(m *workflowResourceModel) tfsdk.Plan {
	st := h.stateOf(m)
	return tfsdk.Plan(st)
}

func (h *workflowHarness) modelOf(st tfsdk.State) workflowResourceModel {
	var m workflowResourceModel
	if diags := st.Get(h.ctx, &m); diags.HasError() {
		h.t.Fatalf("state get: %v", diags)
	}
	return m
}

// planFromTree is a plan the way Terraform builds it from a configuration: the computed attributes are unknown.
func (h *workflowHarness) planFromTree(tree map[string]any) *workflowResourceModel {
	m := workflowTestModel(h.t, tree)
	m.AllowAnyoneToViewRuns = workflowUnknownBool()
	m.WorkflowVersionIdentifier = workflowUnknownString()
	m.CreatedAt = workflowUnknownTime()
	m.CreatedBy = workflowUnknownString()
	m.UpdatedAt = workflowUnknownTime()
	m.UpdatedBy = workflowUnknownString()
	return m
}

func (h *workflowHarness) create(plan *workflowResourceModel) *resource.CreateResponse {
	resp := &resource.CreateResponse{State: h.nullState(), Identity: h.identity()}
	h.res.Create(h.ctx, resource.CreateRequest{Plan: h.planOf(plan)}, resp)
	return resp
}

func (h *workflowHarness) read(state tfsdk.State) *resource.ReadResponse {
	resp := &resource.ReadResponse{State: state, Identity: h.identity()}
	h.res.Read(h.ctx, resource.ReadRequest{State: state}, resp)
	return resp
}

func (h *workflowHarness) update(plan *workflowResourceModel, prior tfsdk.State) *resource.UpdateResponse {
	resp := &resource.UpdateResponse{State: prior, Identity: h.identity()}
	h.res.Update(h.ctx, resource.UpdateRequest{Plan: h.planOf(plan), State: prior}, resp)
	return resp
}

func (h *workflowHarness) mustCreate(plan *workflowResourceModel) workflowResourceModel {
	h.t.Helper()
	resp := h.create(plan)
	if resp.Diagnostics.HasError() {
		h.t.Fatalf("create: %v", resp.Diagnostics)
	}
	return h.modelOf(resp.State)
}

func workflowUnknownBool() types.Bool        { return types.BoolUnknown() }
func workflowUnknownString() types.String    { return types.StringUnknown() }
func workflowUnknownTime() timetypes.RFC3339 { return timetypes.NewRFC3339Unknown() }

func (h *workflowHarness) importByID(id string) tfsdk.State {
	h.t.Helper()
	resp := &resource.ImportStateResponse{State: h.nullState(), Identity: h.identity()}
	h.res.ImportState(h.ctx, resource.ImportStateRequest{ID: id}, resp)
	if resp.Diagnostics.HasError() {
		h.t.Fatalf("import: %v", resp.Diagnostics)
	}
	return resp.State
}

// workflowFakeHasTrigger mirrors the live rule: a workflow body needs at least one trigger node.
func workflowFakeHasTrigger(body map[string]any) bool {
	nodes, _ := body["nodes"].([]any)
	for _, raw := range nodes {
		node, _ := raw.(map[string]any)
		cfg, _ := node["config"].(map[string]any)
		switch cfg["type"] {
		case "EVENT_TRIGGER", "SCHEDULE_TRIGGER", "SELF_SERVE_TRIGGER", "WORKFLOW_TRIGGER":
			return true
		}
	}
	return false
}
