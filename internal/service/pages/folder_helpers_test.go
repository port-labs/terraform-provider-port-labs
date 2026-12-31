// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// folderTestRequest is one request the fake Port server saw.
type folderTestRequest struct {
	Method string
	URI    string
	Body   string
}

type folderTestRecorder struct {
	mu       sync.Mutex
	requests []folderTestRequest
}

func (r *folderTestRecorder) all() []folderTestRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]folderTestRequest(nil), r.requests...)
}

func (r *folderTestRecorder) count(method string) int {
	n := 0
	for _, req := range r.all() {
		if method == "" || req.Method == method {
			n++
		}
	}
	return n
}

func (r *folderTestRecorder) of(method string) []folderTestRequest {
	var out []folderTestRequest
	for _, req := range r.all() {
		if req.Method == method {
			out = append(out, req)
		}
	}
	return out
}

// newFolderTestClient serves handler (recorded responses) over a static-token client and records every request.
func newFolderTestClient(t *testing.T, handler http.HandlerFunc) (*portclient.Client, *folderTestRecorder) {
	t.Helper()
	rec := &folderTestRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		rec.mu.Lock()
		rec.requests = append(rec.requests, folderTestRequest{Method: r.Method, URI: r.RequestURI, Body: string(body)})
		rec.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "", "", "static-token"), rec
}

func folderWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// folderRoutes are the recorded responses of one fake Port. A nil route answers 200 {"ok":true}. Each route gets
// the 1-based number of the request of that method and its body.
type folderRoutes struct {
	Get    func(n int, body string) (int, string)
	Post   func(n int, body string) (int, string)
	Patch  func(n int, body string) (int, string)
	Delete func(n int, body string) (int, string)
}

func folderHandler(routes folderRoutes) http.HandlerFunc {
	var mu sync.Mutex
	counts := map[string]int{}
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		counts[r.Method]++
		n := counts[r.Method]
		mu.Unlock()
		route := map[string]func(int, string) (int, string){
			http.MethodGet: routes.Get, http.MethodPost: routes.Post, http.MethodPatch: routes.Patch, http.MethodDelete: routes.Delete,
		}[r.Method]
		if route == nil {
			folderWriteJSON(w, http.StatusOK, `{"ok":true}`)
			return
		}
		status, resp := route(n, string(body))
		folderWriteJSON(w, status, resp)
	}
}

func folderConstRoute(status int, body string) func(int, string) (int, string) {
	return func(int, string) (int, string) { return status, body }
}

// folderItemJSON is one folder item of a sidebar, with the keys given.
func folderItemJSON(identifier, title string, extra string) string {
	item := `{"sidebarType":"folder","identifier":"` + identifier + `","title":"` + title + `","sidebar":"catalog","_id":"1","createdAt":"2026-01-01T00:00:00.000Z"`
	if extra != "" {
		item += "," + extra
	}
	return item + "}"
}

func folderSidebarJSON(items ...string) string {
	return `{"ok":true,"sidebar":{"identifier":"catalog","items":[` + strings.Join(items, ",") + `]}}`
}

func folderWriteResponseJSON(identifier, title, extra string) string {
	folder := `{"identifier":"` + identifier + `","title":"` + title + `","sidebar":"catalog"`
	if extra != "" {
		folder += "," + extra
	}
	return `{"ok":true,"folder":` + folder + "}}"
}

// folderShortSettle shortens the read-after-write wait for the test.
func folderShortSettle(t *testing.T, maxWait time.Duration) {
	t.Helper()
	oldWait, oldInterval := portclient.FolderSettleMaxWait, portclient.FolderSettleInterval
	portclient.FolderSettleMaxWait, portclient.FolderSettleInterval = maxWait, time.Millisecond
	t.Cleanup(func() { portclient.FolderSettleMaxWait, portclient.FolderSettleInterval = oldWait, oldInterval })
}

// folderTestModel is a model with every optional value null.
func folderTestModel(identifier, title string) folderModel {
	return folderModel{
		Identifier: types.StringValue(identifier),
		Title:      types.StringValue(title),
		Sidebar:    types.StringValue("catalog"),
		Parent:     types.StringNull(),
		After:      types.StringNull(),
		Icon:       types.StringNull(),
	}
}

func folderTestResourceType() tftypes.Type {
	return folderResourceSchema().Type().TerraformType(context.Background())
}

func folderTestIdentityType() tftypes.Type {
	return folderIdentitySchema().Type().TerraformType(context.Background())
}

func folderTestState(t *testing.T, m *folderModel) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: folderResourceSchema(), Raw: tftypes.NewValue(folderTestResourceType(), nil)}
	if m != nil {
		if diags := state.Set(context.Background(), m); diags.HasError() {
			t.Fatalf("building state: %v", diags)
		}
	}
	return state
}

func folderTestPlan(t *testing.T, m folderModel) tfsdk.Plan {
	t.Helper()
	return tfsdk.Plan{Schema: folderResourceSchema(), Raw: folderTestState(t, &m).Raw}
}

func folderNullIdentity() *tfsdk.ResourceIdentity {
	return &tfsdk.ResourceIdentity{Schema: folderIdentitySchema(), Raw: tftypes.NewValue(folderTestIdentityType(), nil)}
}

func folderTestIdentity(t *testing.T, sidebar, identifier string) *tfsdk.ResourceIdentity {
	t.Helper()
	id := folderNullIdentity()
	if diags := id.Set(context.Background(), &folderIdentityModel{Sidebar: types.StringValue(sidebar), Identifier: types.StringValue(identifier)}); diags.HasError() {
		t.Fatalf("building identity: %v", diags)
	}
	return id
}

func folderIdentityOf(t *testing.T, id *tfsdk.ResourceIdentity) folderIdentityModel {
	t.Helper()
	var out folderIdentityModel
	if id == nil || id.Raw.IsNull() {
		t.Fatal("identity is not set")
	}
	if diags := id.Get(context.Background(), &out); diags.HasError() {
		t.Fatalf("reading identity: %v", diags)
	}
	return out
}

func folderStateOf(t *testing.T, s tfsdk.State) folderModel {
	t.Helper()
	var out folderModel
	if diags := s.Get(context.Background(), &out); diags.HasError() {
		t.Fatalf("reading state: %v", diags)
	}
	return out
}

func folderRunCreate(t *testing.T, r *folderResource, plan folderModel) *resource.CreateResponse {
	t.Helper()
	resp := &resource.CreateResponse{State: folderTestState(t, nil), Identity: folderNullIdentity()}
	r.Create(context.Background(), resource.CreateRequest{Plan: folderTestPlan(t, plan)}, resp)
	return resp
}

func folderRunRead(t *testing.T, r *folderResource, state tfsdk.State, identity *tfsdk.ResourceIdentity) *resource.ReadResponse {
	t.Helper()
	resp := &resource.ReadResponse{State: state, Identity: folderNullIdentity()}
	r.Read(context.Background(), resource.ReadRequest{State: state, Identity: identity}, resp)
	return resp
}

func folderRunUpdate(t *testing.T, r *folderResource, plan, state folderModel) *resource.UpdateResponse {
	t.Helper()
	prior := folderTestState(t, &state)
	resp := &resource.UpdateResponse{State: prior, Identity: folderNullIdentity()}
	r.Update(context.Background(), resource.UpdateRequest{Plan: folderTestPlan(t, plan), State: prior}, resp)
	return resp
}

func folderRunDelete(t *testing.T, r *folderResource, state folderModel) *resource.DeleteResponse {
	t.Helper()
	prior := folderTestState(t, &state)
	resp := &resource.DeleteResponse{State: prior}
	r.Delete(context.Background(), resource.DeleteRequest{State: prior}, resp)
	return resp
}

func folderRunImport(t *testing.T, r *folderResource, id string, identity *tfsdk.ResourceIdentity) *resource.ImportStateResponse {
	t.Helper()
	resp := &resource.ImportStateResponse{State: folderTestState(t, nil), Identity: folderNullIdentity()}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: id, Identity: identity}, resp)
	return resp
}

func folderDiagText(diags diag.Diagnostics) string {
	var parts []string
	for _, d := range diags {
		parts = append(parts, d.Summary()+": "+d.Detail())
	}
	return strings.Join(parts, "\n")
}

// folderAttributeErrors lists the attribute paths of the error diagnostics.
func folderAttributeErrors(diags diag.Diagnostics) []string {
	var out []string
	for _, d := range diags {
		if d.Severity() != diag.SeverityError {
			continue
		}
		if withPath, ok := d.(diag.DiagnosticWithPath); ok {
			out = append(out, withPath.Path().String())
		} else {
			out = append(out, "")
		}
	}
	return out
}
