// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const testPagePermissionsType = "port_page_permissions"

// testPagePermissionsRequest is one request the fake Port received.
type testPagePermissionsRequest struct {
	Method string
	Path   string // the escaped path, so that the encoding of the page identifier is visible
	Body   string
}

// testPagePermissionsFake is a stateful fake of GET and PATCH /v1/pages/{id}/permissions. A PATCH replaces
// only the lists it names, as Port documents. A page that was not added answers 404.
type testPagePermissionsFake struct {
	t        *testing.T
	mu       sync.Mutex
	pages    map[string]map[string]map[string][]string // page -> scope -> list -> entries
	requests []testPagePermissionsRequest
	// scrambleGet returns every list of a GET reversed with its first entry repeated.
	scrambleGet bool
	// override answers a request itself when it returns handled. n counts the requests of that method.
	override func(r testPagePermissionsRequest, n int) (status int, body string, header map[string]string, handled bool)
	counts   map[string]int
}

func newTestPagePermissionsFake(t *testing.T) *testPagePermissionsFake {
	t.Helper()
	return &testPagePermissionsFake{t: t, pages: map[string]map[string]map[string][]string{}, counts: map[string]int{}}
}

func (f *testPagePermissionsFake) addPage(id string, perms map[string]map[string][]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if perms == nil {
		perms = map[string]map[string][]string{}
	}
	f.pages[id] = perms
}

func (f *testPagePermissionsFake) removePage(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pages, id)
}

func (f *testPagePermissionsFake) setList(id, scope, list string, entries []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pages[id][scope] == nil {
		f.pages[id][scope] = map[string][]string{}
	}
	f.pages[id][scope][list] = entries
}

func (f *testPagePermissionsFake) list(id, scope, list string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pages[id][scope][list]...)
}

func (f *testPagePermissionsFake) log() []testPagePermissionsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]testPagePermissionsRequest(nil), f.requests...)
}

func (f *testPagePermissionsFake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
	f.counts = map[string]int{}
}

// methods returns the methods of the requests so far, in order.
func (f *testPagePermissionsFake) methods() []string {
	var out []string
	for _, r := range f.log() {
		out = append(out, r.Method)
	}
	return out
}

func (f *testPagePermissionsFake) bodies(method string) []string {
	var out []string
	for _, r := range f.log() {
		if r.Method == method {
			out = append(out, r.Body)
		}
	}
	return out
}

func (f *testPagePermissionsFake) permissionsJSON(id string, scramble bool) string {
	perms := map[string]map[string][]string{}
	for scope, lists := range f.pages[id] {
		perms[scope] = map[string][]string{}
		for list, entries := range lists {
			out := append([]string{}, entries...)
			if scramble && len(out) > 0 {
				for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
					out[i], out[j] = out[j], out[i]
				}
				out = append(out, out[0])
			}
			perms[scope][list] = out
		}
	}
	raw, _ := json.Marshal(map[string]any{"ok": true, "permissions": perms})
	return string(raw)
}

func (f *testPagePermissionsFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	req := testPagePermissionsRequest{Method: r.Method, Path: r.URL.EscapedPath(), Body: string(raw)}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	f.counts[r.Method]++
	if f.override != nil {
		if status, body, header, handled := f.override(req, f.counts[r.Method]); handled {
			for k, v := range header {
				w.Header().Set(k, v)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
	}
	const prefix, suffix = "/v1/pages/", "/permissions"
	if !strings.HasPrefix(req.Path, prefix) || !strings.HasSuffix(req.Path, suffix) {
		http.NotFound(w, r)
		return
	}
	id, err := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(req.Path, prefix), suffix))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, ok := f.pages[id]; !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false,"error":"not_found","message":"page not found"}`))
		return
	}
	switch r.Method {
	case http.MethodGet:
		_, _ = w.Write([]byte(f.permissionsJSON(id, f.scrambleGet)))
	case http.MethodPatch:
		var body map[string]map[string][]string
		if err := json.Unmarshal(raw, &body); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_request","message":"bad body"}`))
			return
		}
		for scope, lists := range body {
			if f.pages[id][scope] == nil {
				f.pages[id][scope] = map[string][]string{}
			}
			for list, entries := range lists {
				f.pages[id][scope][list] = entries
			}
		}
		_, _ = w.Write([]byte(f.permissionsJSON(id, false)))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// testPagePermissionsProbe drives the real provider server over the protocol, against a fake Port.
type testPagePermissionsProbe struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	resType  tftypes.Type
	dsType   tftypes.Type
	idType   tftypes.Type
	fake     *testPagePermissionsFake
	httpHost *httptest.Server
}

func newTestPagePermissionsProbe(t *testing.T, fake *testPagePermissionsFake) *testPagePermissionsProbe {
	t.Helper()
	// Tests that configure the provider never read ambient credentials.
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	testPagePermissionsNoErrors(t, "schema", schemas.Diagnostics)
	ids, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	testPagePermissionsNoErrors(t, "identity schema", ids.Diagnostics)
	p := &testPagePermissionsProbe{
		t: t, server: server, fake: fake, httpHost: srv,
		resType: schemas.ResourceSchemas[testPagePermissionsType].ValueType(),
		dsType:  schemas.DataSourceSchemas[testPagePermissionsType].ValueType(),
		idType:  ids.IdentitySchemas[testPagePermissionsType].ValueType(),
	}
	providerConfig := p.dynamic(schemas.Provider.ValueType(), map[string]any{"base_url": srv.URL, "token": "test-token"})
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: providerConfig})
	if err != nil {
		t.Fatal(err)
	}
	testPagePermissionsNoErrors(t, "configure", configured.Diagnostics)
	return p
}

func testPagePermissionsNoErrors(t *testing.T, operation string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", operation, d.Summary, d.Detail)
		}
	}
}

// testPagePermissionsDiag returns the diagnostics of a severity whose summary matches.
func testPagePermissionsDiag(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, summary string) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == severity && d.Summary == summary {
			out = append(out, d)
		}
	}
	return out
}

func testPagePermissionsSummaries(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		out = append(out, d.Summary+": "+d.Detail)
	}
	return out
}

func testPagePermissionsValue(t *testing.T, typ tftypes.Type, input any) tftypes.Value {
	t.Helper()
	if input == nil {
		return tftypes.NewValue(typ, nil)
	}
	switch actual := typ.(type) {
	case tftypes.Object:
		fields, ok := input.(map[string]any)
		if !ok {
			t.Fatalf("expected an object, got %T", input)
		}
		values := make(map[string]tftypes.Value, len(actual.AttributeTypes))
		for name, child := range actual.AttributeTypes {
			values[name] = testPagePermissionsValue(t, child, fields[name])
		}
		return tftypes.NewValue(typ, values)
	case tftypes.Set:
		var items []any
		switch list := input.(type) {
		case []any:
			items = list
		case []string:
			for _, s := range list {
				items = append(items, s)
			}
		default:
			t.Fatalf("expected a set, got %T", input)
		}
		values := make([]tftypes.Value, len(items))
		for i, item := range items {
			values[i] = testPagePermissionsValue(t, actual.ElementType, item)
		}
		return tftypes.NewValue(typ, values)
	default:
		return tftypes.NewValue(typ, input)
	}
}

func (p *testPagePermissionsProbe) dynamic(typ tftypes.Type, fields map[string]any) *tfprotov6.DynamicValue {
	p.t.Helper()
	var value tftypes.Value
	if fields == nil {
		value = tftypes.NewValue(typ, nil)
	} else {
		value = testPagePermissionsValue(p.t, typ, fields)
	}
	dv, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		p.t.Fatal(err)
	}
	return &dv
}

// resource builds a resource value (a configuration or a state) from nested Go values; a missing key is null.
func (p *testPagePermissionsProbe) resource(fields map[string]any) *tfprotov6.DynamicValue {
	p.t.Helper()
	return p.dynamic(p.resType, fields)
}

func (p *testPagePermissionsProbe) model(state *tfprotov6.DynamicValue) pagePermissionsResourceModel {
	p.t.Helper()
	raw, err := state.Unmarshal(p.resType)
	if err != nil {
		p.t.Fatal(err)
	}
	var model pagePermissionsResourceModel
	if diags := (tfsdk.State{Schema: pagePermissionsResourceSchema(), Raw: raw}).Get(context.Background(), &model); diags.HasError() {
		p.t.Fatalf("decode state: %v", diags)
	}
	return model
}

func (p *testPagePermissionsProbe) isNull(state *tfprotov6.DynamicValue) bool {
	p.t.Helper()
	raw, err := state.Unmarshal(p.resType)
	if err != nil {
		p.t.Fatal(err)
	}
	return raw.IsNull()
}

// attrs decodes the top-level attributes of a value.
func (p *testPagePermissionsProbe) attrs(value *tfprotov6.DynamicValue) map[string]tftypes.Value {
	p.t.Helper()
	raw, err := value.Unmarshal(p.resType)
	if err != nil {
		p.t.Fatal(err)
	}
	if raw.IsNull() {
		return nil
	}
	var attrs map[string]tftypes.Value
	if err := raw.As(&attrs); err != nil {
		p.t.Fatal(err)
	}
	return attrs
}

// testPagePermissionsEntries returns the entries of a state set, sorted, and whether it is non-null.
func testPagePermissionsEntries(t *testing.T, v tftypes.Value) ([]string, bool) {
	t.Helper()
	if v.IsNull() {
		return nil, false
	}
	var items []tftypes.Value
	if err := v.As(&items); err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, item := range items {
		var s string
		if err := item.As(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out, true
}

// lists decodes the six lists of a resource or data source state as scope.list -> entries; a null list or
// scope is absent from the result.
func (p *testPagePermissionsProbe) lists(typ tftypes.Type, value *tfprotov6.DynamicValue) map[string][]string {
	p.t.Helper()
	raw, err := value.Unmarshal(typ)
	if err != nil {
		p.t.Fatal(err)
	}
	out := map[string][]string{}
	if raw.IsNull() {
		return out
	}
	var attrs map[string]tftypes.Value
	if err := raw.As(&attrs); err != nil {
		p.t.Fatal(err)
	}
	for _, scope := range []string{"read", "update"} {
		if attrs[scope].IsNull() {
			continue
		}
		var scoped map[string]tftypes.Value
		if err := attrs[scope].As(&scoped); err != nil {
			p.t.Fatal(err)
		}
		for _, list := range []string{"users", "roles", "teams"} {
			if entries, ok := testPagePermissionsEntries(p.t, scoped[list]); ok {
				out[scope+"."+list] = entries
			}
		}
	}
	return out
}

func (p *testPagePermissionsProbe) identity(id string) *tfprotov6.ResourceIdentityData {
	return &tfprotov6.ResourceIdentityData{IdentityData: p.dynamic(p.idType, map[string]any{"page_identifier": id})}
}

// testPagePermissionsCore keeps what Terraform core keeps between steps: the state, the private data and the
// identity. Private data comes only from an import, a refresh or an apply, never from an unapplied plan, and a
// plan that changes nothing is never applied.
type testPagePermissionsCore struct {
	p        *testPagePermissionsProbe
	state    *tfprotov6.DynamicValue
	private  []byte
	identity *tfprotov6.ResourceIdentityData
}

func (p *testPagePermissionsProbe) core() *testPagePermissionsCore {
	return &testPagePermissionsCore{p: p, state: p.resource(nil)}
}

// proposed builds the proposed new state as core does: the configuration, with the prior value for a
// computed attribute (id) that is not configured.
func (c *testPagePermissionsCore) proposed(config *tfprotov6.DynamicValue) *tfprotov6.DynamicValue {
	c.p.t.Helper()
	cfg := c.p.attrs(config)
	prior := c.p.attrs(c.state)
	out := map[string]tftypes.Value{}
	for name, value := range cfg {
		out[name] = value
		if name == "id" && value.IsNull() && prior != nil {
			out[name] = prior[name]
		}
	}
	dv, err := tfprotov6.NewDynamicValue(c.p.resType, tftypes.NewValue(c.p.resType, out))
	if err != nil {
		c.p.t.Fatal(err)
	}
	return &dv
}

func (c *testPagePermissionsCore) plan(config *tfprotov6.DynamicValue) *tfprotov6.PlanResourceChangeResponse {
	c.p.t.Helper()
	resp, err := c.p.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: testPagePermissionsType, PriorState: c.state, ProposedNewState: c.proposed(config), Config: config,
		PriorPrivate: c.private, PriorIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	return resp
}

// noop reports whether core would skip the apply: the planned state equals the prior state.
func (c *testPagePermissionsCore) noop(plan *tfprotov6.PlanResourceChangeResponse) bool {
	c.p.t.Helper()
	prior, err := c.state.Unmarshal(c.p.resType)
	if err != nil {
		c.p.t.Fatal(err)
	}
	planned, err := plan.PlannedState.Unmarshal(c.p.resType)
	if err != nil {
		c.p.t.Fatal(err)
	}
	return prior.Equal(planned)
}

// apply runs ApplyResourceChange and keeps the returned state, private data and identity.
func (c *testPagePermissionsCore) apply(plan *tfprotov6.PlanResourceChangeResponse, config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	resp, err := c.p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: testPagePermissionsType, PriorState: c.state, PlannedState: plan.PlannedState, Config: config,
		PlannedPrivate: plan.PlannedPrivate, PlannedIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	if resp.NewState != nil {
		c.state = resp.NewState
	}
	c.private = resp.Private
	if resp.NewIdentity != nil {
		c.identity = resp.NewIdentity
	}
	return resp
}

// applyConfig plans and applies a configuration, failing on a plan error, and returns the apply response.
func (c *testPagePermissionsCore) applyConfig(config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	plan := c.plan(config)
	testPagePermissionsNoErrors(c.p.t, "plan", plan.Diagnostics)
	return c.apply(plan, config)
}

func (c *testPagePermissionsCore) refresh() *tfprotov6.ReadResourceResponse {
	c.p.t.Helper()
	resp, err := c.p.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: testPagePermissionsType, CurrentState: c.state, Private: c.private, CurrentIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	if resp.NewState != nil {
		c.state = resp.NewState
	}
	c.private = resp.Private
	if resp.NewIdentity != nil {
		c.identity = resp.NewIdentity
	}
	return resp
}

// importPage imports a page by ID (or by identity) and refreshes it, as terraform import does.
func (c *testPagePermissionsCore) importPage(id string, byIdentity bool) {
	c.p.t.Helper()
	req := &tfprotov6.ImportResourceStateRequest{TypeName: testPagePermissionsType, ID: id}
	if byIdentity {
		req.ID = ""
		req.Identity = c.p.identity(id)
	}
	resp, err := c.p.server.ImportResourceState(context.Background(), req)
	if err != nil {
		c.p.t.Fatal(err)
	}
	testPagePermissionsNoErrors(c.p.t, "import", resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		c.p.t.Fatalf("imported resources: %d", len(resp.ImportedResources))
	}
	imported := resp.ImportedResources[0]
	c.state, c.private, c.identity = imported.State, imported.Private, imported.Identity
	read := c.refresh()
	testPagePermissionsNoErrors(c.p.t, "import read", read.Diagnostics)
}

func (c *testPagePermissionsCore) destroy() *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	null := c.p.resource(nil)
	resp, err := c.p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: testPagePermissionsType, PriorState: c.state, PlannedState: null, Config: null, PlannedPrivate: c.private,
		PlannedIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	return resp
}

// config builds a resource configuration. A scope of nil is null; a list of nil is null.
func testPagePermissionsConfig(id string, read, update map[string][]string) map[string]any {
	cfg := map[string]any{"page_identifier": id}
	for name, scope := range map[string]map[string][]string{"read": read, "update": update} {
		if scope == nil {
			continue
		}
		fields := map[string]any{}
		for list, entries := range scope {
			if entries == nil {
				continue
			}
			items := make([]any, len(entries))
			for i, e := range entries {
				items[i] = e
			}
			fields[list] = items
		}
		cfg[name] = fields
	}
	return cfg
}

func testPagePermissionsMethods(fake *testPagePermissionsFake) string {
	return strings.Join(fake.methods(), ",")
}

// ---- Review probes (V-P1 ... V-P12), the ImportOwnership probe and the extra probes. They drive the real
// provider server over the protocol against a fake Port; expected request bodies come from C9, C19 and the plan.

const testPagePermissionsPage = "example-page"

func testPagePermissionsStatesEqual(t *testing.T, p *testPagePermissionsProbe, label string, a, b *tfprotov6.DynamicValue) {
	t.Helper()
	av, err := a.Unmarshal(p.resType)
	if err != nil {
		t.Fatal(err)
	}
	bv, err := b.Unmarshal(p.resType)
	if err != nil {
		t.Fatal(err)
	}
	if !av.Equal(bv) {
		t.Fatalf("%s:\n%s\n%s", label, av, bv)
	}
}

func testPagePermissionsEqualLists(t *testing.T, label string, got, want map[string][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok || strings.Join(g, "|") != strings.Join(w, "|") {
			t.Fatalf("%s: got %v, want %v", label, got, want)
		}
	}
}

func testPagePermissionsAllLists() (read, update map[string][]string) {
	read = map[string][]string{"users": {"a@example.com", "b@example.com"}, "roles": {"Admin", "Member"}, "teams": {"t1", "t2"}}
	update = map[string][]string{"users": {"u@example.com"}, "roles": {"Admin"}, "teams": {"t1"}}
	return read, update
}

func TestReviewPagePermissions_CreateReadParity(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.scrambleGet = true // lists come back reordered with a repeated entry
	fake.addPage(testPagePermissionsPage, nil)
	p := newTestPagePermissionsProbe(t, fake)
	read, update := testPagePermissionsAllLists()
	config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, read, update))

	c := p.core()
	applied := c.applyConfig(config)
	testPagePermissionsNoErrors(t, "create", applied.Diagnostics)
	created := c.state
	c.refresh()
	refreshed := c.state

	imported := p.core()
	imported.importPage(testPagePermissionsPage, false)

	testPagePermissionsStatesEqual(t, p, "create vs read", created, refreshed)
	testPagePermissionsStatesEqual(t, p, "create vs import and read", created, imported.state)
	got := p.lists(p.resType, created)
	want := map[string][]string{}
	for k, v := range read {
		want["read."+k] = v
	}
	for k, v := range update {
		want["update."+k] = v
	}
	testPagePermissionsEqualLists(t, "state lists", got, want)
	// The second plan is empty.
	if plan := c.plan(config); !c.noop(plan) {
		t.Fatal("the plan after create and read must be empty")
	}
}

func TestReviewPagePermissions_EmptyServerValues(t *testing.T) {
	responses := map[string]string{
		"no permissions": `{"ok":true,"permissions":{}}`,
		"empty scope":    `{"ok":true,"permissions":{"read":{}}}`,
		"empty lists":    `{"ok":true,"permissions":{"read":{"users":[],"roles":[],"teams":[]},"update":{"users":[]}}}`,
	}
	for name, body := range responses {
		t.Run(name, func(t *testing.T) {
			fake := newTestPagePermissionsFake(t)
			fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
				return http.StatusOK, body, nil, true
			}
			p := newTestPagePermissionsProbe(t, fake)
			config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"users": {}}, nil))
			c := p.core()
			applied := c.applyConfig(config)
			testPagePermissionsNoErrors(t, "create", applied.Diagnostics)
			for _, step := range []string{"after create", "after read"} {
				got := p.lists(p.resType, c.state)
				testPagePermissionsEqualLists(t, step, got, map[string][]string{"read.users": {}})
				raw, _ := c.state.Unmarshal(p.resType)
				if strings.Contains(raw.String(), "\"null\"") {
					t.Fatalf("%s: the string null is in state: %s", step, raw)
				}
				if m := p.model(c.state); m.Update != nil || m.Read == nil || !m.Read.Roles.IsNull() || !m.Read.Teams.IsNull() {
					t.Fatalf("%s: unowned lists and scopes must be null: %+v", step, m)
				}
				read := c.refresh()
				testPagePermissionsNoErrors(t, "read", read.Diagnostics)
			}
		})
	}
}

func TestReviewPagePermissions_VolatileValues(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	read, update := testPagePermissionsAllLists()
	fake.addPage(testPagePermissionsPage, map[string]map[string][]string{"read": read, "update": update})
	p := newTestPagePermissionsProbe(t, fake)
	config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Admin"}}, nil))
	c := p.core()
	testPagePermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
	for _, step := range []string{"after apply", "after read"} {
		testPagePermissionsEqualLists(t, step, p.lists(p.resType, c.state), map[string][]string{"read.roles": {"Admin"}})
		if m := p.model(c.state); m.Update != nil || !m.Read.Users.IsNull() || !m.Read.Teams.IsNull() {
			t.Fatalf("%s: only read.roles may be in state: %+v", step, m)
		}
		testPagePermissionsNoErrors(t, "read", c.refresh().Diagnostics)
	}
	if plan := c.plan(config); !c.noop(plan) {
		t.Fatal("the second plan must be empty")
	}
}

func TestReviewPagePermissions_NotFound(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage(testPagePermissionsPage, nil)
	p := newTestPagePermissionsProbe(t, fake)
	config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Admin"}}, nil))
	c := p.core()
	testPagePermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
	priorIdentity := c.identity

	fake.removePage(testPagePermissionsPage)
	fake.reset()
	read := c.refresh()
	testPagePermissionsNoErrors(t, "read", read.Diagnostics)
	if len(testPagePermissionsDiag(read.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Page not found")) != 1 {
		t.Fatalf("want one warning, got %v", testPagePermissionsSummaries(read.Diagnostics))
	}
	if !p.isNull(read.NewState) {
		t.Fatal("the state must be removed")
	}
	if read.NewIdentity == nil || priorIdentity == nil {
		t.Fatal("identity must be set before the state is removed")
	}
	got, err := read.NewIdentity.IdentityData.Unmarshal(p.idType)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := priorIdentity.IdentityData.Unmarshal(p.idType)
	if !got.Equal(want) {
		t.Fatalf("identity %s, want %s", got, want)
	}
	if testPagePermissionsMethods(fake) != "GET" {
		t.Fatalf("Read must send one GET and never retry a 404, got %s", testPagePermissionsMethods(fake))
	}

	// Delete succeeds with no HTTP request, whether the page exists or not.
	fake.reset()
	c2 := p.core()
	fake.addPage(testPagePermissionsPage, nil)
	testPagePermissionsNoErrors(t, "create", c2.applyConfig(config).Diagnostics)
	fake.removePage(testPagePermissionsPage)
	fake.reset()
	destroyed := c2.destroy()
	testPagePermissionsNoErrors(t, "delete", destroyed.Diagnostics)
	if len(fake.log()) != 0 {
		t.Fatalf("Delete must send no request, got %v", fake.log())
	}
}

func TestReviewPagePermissions_WriteBody(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage(testPagePermissionsPage, nil)
	p := newTestPagePermissionsProbe(t, fake)
	c := p.core()
	cfg := func(read, update map[string][]string) *tfprotov6.DynamicValue {
		return p.resource(testPagePermissionsConfig(testPagePermissionsPage, read, update))
	}
	only := func(want ...string) {
		t.Helper()
		if got := fake.bodies(http.MethodPatch); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("PATCH bodies %q, want %q", got, want)
		}
		if got := testPagePermissionsMethods(fake); got != strings.TrimSuffix(strings.Repeat("PATCH,", len(want)), ",") {
			t.Fatalf("methods %s, want only PATCH", got)
		}
	}

	// A2: create sends one PATCH with exactly the configured list.
	testPagePermissionsNoErrors(t, "create", c.applyConfig(cfg(map[string][]string{"roles": {"Admin"}}, nil)).Diagnostics)
	only(`{"read":{"roles":["Admin"]}}`)

	// A3: changing read.roles and adding update.teams sends exactly the changed lists.
	fake.reset()
	step := cfg(map[string][]string{"roles": {"Admin", "Member"}}, map[string][]string{"teams": {"example-team"}})
	plan := c.plan(step)
	if c.noop(plan) {
		t.Fatal("the change must plan an update")
	}
	testPagePermissionsNoErrors(t, "update", c.apply(plan, step).Diagnostics)
	only(`{"read":{"roles":["Admin","Member"]},"update":{"teams":["example-team"]}}`)

	// An unchanged plan is empty: nothing is applied, nothing is sent.
	fake.reset()
	if plan := c.plan(step); !c.noop(plan) {
		t.Fatal("an unchanged configuration must plan nothing")
	}
	if len(fake.log()) != 0 {
		t.Fatalf("planning must send nothing, got %v", fake.log())
	}

	// A new list is sent alone.
	fake.reset()
	step = cfg(map[string][]string{"roles": {"Admin", "Member"}, "users": {"a@example.com"}}, map[string][]string{"teams": {"example-team"}})
	testPagePermissionsNoErrors(t, "add users", c.applyConfig(step).Diagnostics)
	only(`{"read":{"users":["a@example.com"]}}`)

	// Removing a list from the configuration sends nothing: Port keeps it, the state drops it.
	fake.reset()
	step = cfg(map[string][]string{"roles": {"Admin", "Member"}}, map[string][]string{"teams": {"example-team"}})
	plan = c.plan(step)
	if c.noop(plan) {
		t.Fatal("dropping a list from the configuration plans an update of the state")
	}
	testPagePermissionsNoErrors(t, "remove users", c.apply(plan, step).Diagnostics)
	if len(fake.log()) != 0 {
		t.Fatalf("removing a list must send nothing, got %v", fake.log())
	}
	if got := fake.list(testPagePermissionsPage, "read", "users"); len(got) != 1 {
		t.Fatalf("Port must keep read.users, got %v", got)
	}
	if _, ok := p.lists(p.resType, c.state)["read.users"]; ok {
		t.Fatal("read.users must leave the state")
	}

	// A configured empty list is sent as [] and never as null.
	fake.reset()
	step = cfg(map[string][]string{"roles": {"Admin", "Member"}, "users": {}}, map[string][]string{"teams": {"example-team"}})
	testPagePermissionsNoErrors(t, "empty users", c.applyConfig(step).Diagnostics)
	only(`{"read":{"users":[]}}`)
	if got := fake.list(testPagePermissionsPage, "read", "users"); len(got) != 0 {
		t.Fatalf("[] must clear the list, got %v", got)
	}
}

func TestReviewPagePermissions_MinimalConfig(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage(testPagePermissionsPage, nil)
	p := newTestPagePermissionsProbe(t, fake)
	ctx := context.Background()
	config := p.resource(map[string]any{"page_identifier": testPagePermissionsPage})

	validated, err := p.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: testPagePermissionsType, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	testPagePermissionsNoErrors(t, "validate resource", validated.Diagnostics)
	dsConfig := p.dynamic(p.dsType, map[string]any{"page_identifier": testPagePermissionsPage})
	dsValidated, err := p.server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: testPagePermissionsType, Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	testPagePermissionsNoErrors(t, "validate data source", dsValidated.Diagnostics)

	c := p.core()
	plan := c.plan(config)
	testPagePermissionsNoErrors(t, "plan", plan.Diagnostics)
	if m := p.model(plan.PlannedState); m.Read != nil || m.Update != nil {
		t.Fatalf("the planned scopes must be null: %+v", m)
	}
	testPagePermissionsNoErrors(t, "apply", c.apply(plan, config).Diagnostics)
	if testPagePermissionsMethods(fake) != "GET" {
		t.Fatalf("a configuration without lists sends one GET and no PATCH, got %s", testPagePermissionsMethods(fake))
	}
	if m := p.model(c.state); m.Read != nil || m.Update != nil || m.ID.ValueString() != testPagePermissionsPage {
		t.Fatalf("state: %+v", m)
	}
	if plan := c.plan(config); !c.noop(plan) {
		t.Fatal("the next plan must be empty")
	}

	read, err := p.server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: testPagePermissionsType, Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	testPagePermissionsNoErrors(t, "data source", read.Diagnostics)
	if got := p.lists(p.dsType, read.State); len(got) != 6 {
		t.Fatalf("the data source must return all six lists, got %v", got)
	}
}

func TestReviewPagePermissions_ImportOwnership(t *testing.T) {
	setup := func(t *testing.T) (*testPagePermissionsFake, *testPagePermissionsProbe) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage(testPagePermissionsPage, map[string]map[string][]string{
			"read":   {"roles": {"Admin"}, "teams": {"t1"}},
			"update": {"users": {"u@example.com"}},
		})
		return fake, newTestPagePermissionsProbe(t, fake)
	}
	noForeign := func(t *testing.T, fake *testPagePermissionsFake) {
		t.Helper()
		for _, r := range fake.log() {
			if strings.Contains(r.Body, "teams") || strings.Contains(r.Body, "users") || strings.Contains(r.Body, "null") {
				t.Fatalf("a request names an unconfigured list: %v", r)
			}
		}
	}

	t.Run("equal configured list sends nothing", func(t *testing.T) {
		fake, p := setup(t)
		for _, byIdentity := range []bool{false, true} {
			c := p.core()
			c.importPage(testPagePermissionsPage, byIdentity)
			if got := p.lists(p.resType, c.state); len(got) != 6 {
				t.Fatalf("import must store all six lists, got %v", got)
			}
			fake.reset()
			config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Admin"}}, nil))
			plan := c.plan(config)
			testPagePermissionsNoErrors(t, "plan", plan.Diagnostics)
			if c.noop(plan) {
				t.Fatal("the first plan after an import with fewer lists is an update of the state")
			}
			testPagePermissionsNoErrors(t, "apply", c.apply(plan, config).Diagnostics)
			if len(fake.log()) != 0 {
				t.Fatalf("an equal list must send nothing, got %v", fake.log())
			}
			testPagePermissionsEqualLists(t, "state", p.lists(p.resType, c.state), map[string][]string{"read.roles": {"Admin"}})
			// An unowned list that changes out of band never reaches the state.
			fake.setList(testPagePermissionsPage, "update", "roles", []string{"Member"})
			testPagePermissionsNoErrors(t, "read", c.refresh().Diagnostics)
			testPagePermissionsEqualLists(t, "state after read", p.lists(p.resType, c.state), map[string][]string{"read.roles": {"Admin"}})
			if plan := c.plan(config); !c.noop(plan) {
				t.Fatal("the plan after the first apply must be empty")
			}
			noForeign(t, fake)
			fake.setList(testPagePermissionsPage, "update", "roles", nil)
		}
	})

	t.Run("different configured list sends only that list", func(t *testing.T) {
		fake, p := setup(t)
		c := p.core()
		c.importPage(testPagePermissionsPage, false)
		fake.reset()
		config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Member"}}, nil))
		testPagePermissionsNoErrors(t, "apply", c.applyConfig(config).Diagnostics)
		if got := fake.bodies(http.MethodPatch); len(got) != 1 || got[0] != `{"read":{"roles":["Member"]}}` {
			t.Fatalf("PATCH bodies %q", got)
		}
		noForeign(t, fake)
		if got := fake.list(testPagePermissionsPage, "read", "teams"); len(got) != 1 {
			t.Fatalf("read.teams must be untouched, got %v", got)
		}
	})

	t.Run("a configuration equal to the import is a no-op plan", func(t *testing.T) {
		fake, p := setup(t)
		c := p.core()
		c.importPage(testPagePermissionsPage, false)
		fake.reset()
		all := map[string][]string{"users": {}, "roles": {"Admin"}, "teams": {"t1"}}
		upd := map[string][]string{"users": {"u@example.com"}, "roles": {}, "teams": {}}
		config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, all, upd))
		plan := c.plan(config)
		testPagePermissionsNoErrors(t, "plan", plan.Diagnostics)
		if !c.noop(plan) {
			t.Fatal("a configuration equal to the import must plan nothing")
		}
		before := c.state
		testPagePermissionsNoErrors(t, "read", c.refresh().Diagnostics)
		testPagePermissionsStatesEqual(t, p, "state after read", before, c.state)
		if plan := c.plan(config); !c.noop(plan) {
			t.Fatal("the plan after the next read must still be empty")
		}
		if len(fake.log()) != 1 || fake.log()[0].Method != http.MethodGet {
			t.Fatalf("only the read may reach Port, got %v", fake.log())
		}
	})
}

func TestReviewPagePermissions_CreateAdoptsExisting(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage(testPagePermissionsPage, map[string]map[string][]string{
		"read":   {"roles": {"Owner"}, "users": {"someone@example.com"}},
		"update": {"users": {"editor@example.com"}},
	})
	p := newTestPagePermissionsProbe(t, fake)
	config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Admin"}}, nil))
	c := p.core()
	applied := c.applyConfig(config)
	testPagePermissionsNoErrors(t, "create", applied.Diagnostics)
	if testPagePermissionsMethods(fake) != "PATCH" {
		t.Fatalf("Create adopts the page with one PATCH and no GET, got %s", testPagePermissionsMethods(fake))
	}
	if got := fake.list(testPagePermissionsPage, "read", "roles"); len(got) != 1 || got[0] != "Admin" {
		t.Fatalf("read.roles %v", got)
	}
	if got := fake.list(testPagePermissionsPage, "read", "users"); len(got) != 1 {
		t.Fatalf("a foreign list was touched: %v", got)
	}
	if got := fake.list(testPagePermissionsPage, "update", "users"); len(got) != 1 {
		t.Fatalf("a foreign list was touched: %v", got)
	}
	for name := range pagePermissionsResourceSchema().Attributes {
		if name == "force" {
			t.Fatal("there is no force attribute: Create adopts")
		}
	}
}

func TestReviewPagePermissions_ResponseMismatch(t *testing.T) {
	for name, stored := range map[string][]string{
		"user dropped":     {"a@example.com"},
		"user upper-cased": {"A@EXAMPLE.COM", "b@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newTestPagePermissionsFake(t)
			fake.override = func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
				if r.Method != http.MethodPatch {
					return 0, "", nil, false
				}
				raw, _ := json.Marshal(map[string]any{"ok": true, "permissions": map[string]any{"read": map[string]any{"users": stored}}})
				return http.StatusOK, string(raw), nil, true
			}
			p := newTestPagePermissionsProbe(t, fake)
			config := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"users": {"a@example.com", "b@example.com"}}, nil))
			c := p.core()
			applied := c.applyConfig(config)
			errs := testPagePermissionsDiag(applied.Diagnostics, tfprotov6.DiagnosticSeverityError, "Port stored different page permissions")
			if len(errs) != 1 || errs[0].Attribute == nil || errs[0].Attribute.String() != `AttributeName("read").AttributeName("users")` {
				t.Fatalf("want one attribute error on read.users, got %v", testPagePermissionsSummaries(applied.Diagnostics))
			}
			sorted := append([]string(nil), stored...)
			sort.Strings(sorted)
			testPagePermissionsEqualLists(t, "state holds the response", p.lists(p.resType, applied.NewState), map[string][]string{"read.users": sorted})
		})
	}
}

func TestReviewPagePermissions_WriteErrorAttribution(t *testing.T) {
	fail := func(status int, header map[string]string) func(testPagePermissionsRequest, int) (int, string, map[string]string, bool) {
		return func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
			if r.Method != http.MethodPatch {
				return 0, "", nil, false
			}
			return status, `{"ok":false,"error":"invalid","message":"Port said no","details":{"path":"read","message":"x"}}`, header, true
		}
	}
	create := func(t *testing.T, override func(testPagePermissionsRequest, int) (int, string, map[string]string, bool), read, update map[string][]string) *tfprotov6.ApplyResourceChangeResponse {
		fake := newTestPagePermissionsFake(t)
		fake.addPage(testPagePermissionsPage, nil)
		fake.override = override
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		return c.applyConfig(p.resource(testPagePermissionsConfig(testPagePermissionsPage, read, update)))
	}

	t.Run("one list", func(t *testing.T) {
		resp := create(t, fail(422, nil), map[string][]string{"roles": {"Admin"}}, nil)
		d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")
		if len(d) != 1 || d[0].Attribute == nil || d[0].Attribute.String() != `AttributeName("read").AttributeName("roles")` || !strings.Contains(d[0].Detail, "Port said no") {
			t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
	})
	t.Run("two lists of one scope", func(t *testing.T) {
		resp := create(t, fail(422, nil), map[string][]string{"roles": {"Admin"}, "users": {"a@example.com"}}, nil)
		d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")
		if len(d) != 1 || d[0].Attribute == nil || d[0].Attribute.String() != `AttributeName("read")` {
			t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
	})
	t.Run("lists of both scopes", func(t *testing.T) {
		resp := create(t, fail(422, nil), map[string][]string{"roles": {"Admin"}}, map[string][]string{"teams": {"t"}})
		d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")
		if len(d) != 1 || d[0].Attribute != nil || !strings.Contains(d[0].Detail, "read.roles") || !strings.Contains(d[0].Detail, "update.teams") {
			t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
	})
	t.Run("forbidden", func(t *testing.T) {
		resp := create(t, fail(403, map[string]string{"X-Trace-Id": "trace-403"}), map[string][]string{"roles": {"Admin"}}, nil)
		d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Creating page permissions")
		if len(d) != 1 || d[0].Attribute != nil || !strings.Contains(d[0].Detail, "trace-403") || !strings.Contains(d[0].Detail, "Admin role") {
			t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
	})
	t.Run("update error keeps the prior state and record", func(t *testing.T) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage(testPagePermissionsPage, nil)
		p := newTestPagePermissionsProbe(t, fake)
		c := p.core()
		first := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Admin"}}, nil))
		testPagePermissionsNoErrors(t, "create", c.applyConfig(first).Diagnostics)
		priorState, priorPrivate := c.state, c.private
		if len(priorPrivate) == 0 {
			t.Fatal("Create must write the ownership record")
		}
		fake.override = fail(422, nil)
		second := p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Member"}, "users": {"a@example.com"}}, nil))
		resp := c.applyConfig(second)
		if len(testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")) != 1 {
			t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		testPagePermissionsStatesEqual(t, p, "state after a failed update", priorState, resp.NewState)
		if string(resp.Private) != string(priorPrivate) {
			t.Fatalf("private data %q, want %q", resp.Private, priorPrivate)
		}
	})
}

func TestReviewPagePermissions_DataSource(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage(testPagePermissionsPage, map[string]map[string][]string{"read": {"roles": {"Admin"}}})
	p := newTestPagePermissionsProbe(t, fake)
	ctx := context.Background()
	dsConfig := p.dynamic(p.dsType, map[string]any{"page_identifier": testPagePermissionsPage})
	read, err := p.server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: testPagePermissionsType, Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	testPagePermissionsNoErrors(t, "data source", read.Diagnostics)
	got := p.lists(p.dsType, read.State)
	want := map[string][]string{
		"read.users": {}, "read.roles": {"Admin"}, "read.teams": {},
		"update.users": {}, "update.roles": {}, "update.teams": {},
	}
	testPagePermissionsEqualLists(t, "data source", got, want)

	// The same flatten as the resource: its import mode shows the same six lists.
	c := p.core()
	c.importPage(testPagePermissionsPage, false)
	testPagePermissionsEqualLists(t, "resource import mode", p.lists(p.resType, c.state), want)

	fake.removePage(testPagePermissionsPage)
	missing, err := p.server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: testPagePermissionsType, Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	errs := testPagePermissionsDiag(missing.Diagnostics, tfprotov6.DiagnosticSeverityError, "Page not found")
	if len(errs) != 1 || errs[0].Attribute == nil || errs[0].Attribute.String() != `AttributeName("page_identifier")` {
		t.Fatalf("a missing page is an error naming page_identifier, got %v", testPagePermissionsSummaries(missing.Diagnostics))
	}
}

func TestReviewPagePermissions_Replace(t *testing.T) {
	fake := newTestPagePermissionsFake(t)
	fake.addPage("first-page", nil)
	fake.addPage("second-page", nil)
	p := newTestPagePermissionsProbe(t, fake)
	c := p.core()
	read := map[string][]string{"roles": {"Admin"}}
	testPagePermissionsNoErrors(t, "create", c.applyConfig(p.resource(testPagePermissionsConfig("first-page", read, nil))).Diagnostics)

	moved := p.resource(testPagePermissionsConfig("second-page", read, nil))
	plan := c.plan(moved)
	testPagePermissionsNoErrors(t, "plan", plan.Diagnostics)
	replaces := false
	for _, path := range plan.RequiresReplace {
		if path.String() == `AttributeName("page_identifier")` {
			replaces = true
		}
	}
	if !replaces {
		t.Fatalf("changing page_identifier must plan a replacement, got %v", plan.RequiresReplace)
	}

	fake.reset()
	testPagePermissionsNoErrors(t, "destroy", c.destroy().Diagnostics)
	if len(fake.log()) != 0 {
		t.Fatalf("the destroy half sends nothing, got %v", fake.log())
	}
	fresh := p.core()
	testPagePermissionsNoErrors(t, "create", fresh.applyConfig(moved).Diagnostics)
	log := fake.log()
	if len(log) != 1 || log[0].Method != http.MethodPatch || log[0].Path != "/v1/pages/second-page/permissions" {
		t.Fatalf("the create half patches only the new page, got %v", log)
	}
	if got := fake.list("first-page", "read", "roles"); len(got) != 1 || got[0] != "Admin" {
		t.Fatalf("the old page keeps its permissions, got %v", got)
	}
}

// V-P13: Port answers 404 for a principal it cannot resolve while the page exists. Expected
// diagnostics are written from D8: "Invalid page permissions" on the list sent, never "Page not found".
func TestReviewPagePermissions_PrincipalNotFound(t *testing.T) {
	timeout, delay, maxWait := pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait
	pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait = time.Hour, time.Hour, time.Hour
	t.Cleanup(func() {
		pagePermissionsPropagationTimeout, pagePermissionsPropagationDelay, pagePermissionsPropagationMaxWait = timeout, delay, maxWait
	})
	teamNotFound := func(r testPagePermissionsRequest, n int) (int, string, map[string]string, bool) {
		if r.Method != http.MethodPatch {
			return 0, "", nil, false
		}
		return http.StatusNotFound, `{"ok":false,"error":"not_found","message":"Team with identifier \"a-b\" was not found"}`,
			map[string]string{"X-Trace-Id": "trace-404"}, true
	}
	patches := func(fake *testPagePermissionsFake) int { return len(fake.bodies(http.MethodPatch)) }
	setup := func(t *testing.T) (*testPagePermissionsFake, *testPagePermissionsProbe, *testPagePermissionsCore) {
		fake := newTestPagePermissionsFake(t)
		fake.addPage(testPagePermissionsPage, nil)
		p := newTestPagePermissionsProbe(t, fake)
		return fake, p, p.core()
	}

	t.Run("one list", func(t *testing.T) {
		fake, p, c := setup(t)
		fake.override = teamNotFound
		resp := c.applyConfig(p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"teams": {"a-b"}}, nil)))
		if d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Page not found"); len(d) != 0 {
			t.Fatalf("never Page not found: %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")
		if len(d) != 1 || d[0].Attribute == nil || d[0].Attribute.String() != `AttributeName("read").AttributeName("teams")` ||
			!strings.Contains(d[0].Detail, `Team with identifier "a-b" was not found`) || !strings.Contains(d[0].Detail, "trace-404") {
			t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		if got := patches(fake); got != 2 {
			t.Fatalf("want exactly 2 PATCH, got %d", got)
		}
	})

	t.Run("lists of two scopes", func(t *testing.T) {
		fake, p, c := setup(t)
		fake.override = teamNotFound
		resp := c.applyConfig(p.resource(testPagePermissionsConfig(testPagePermissionsPage,
			map[string][]string{"teams": {"a-b"}}, map[string][]string{"users": {"a@example.com"}})))
		d := testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")
		if len(d) != 1 || d[0].Attribute != nil || !strings.Contains(d[0].Detail, "read.teams") || !strings.Contains(d[0].Detail, "update.users") {
			t.Fatalf("want a general error listing both paths, got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		if got := patches(fake); got != 2 {
			t.Fatalf("no PATCH after the second, got %d", got)
		}
	})

	t.Run("update keeps the prior state", func(t *testing.T) {
		fake, p, c := setup(t)
		testPagePermissionsNoErrors(t, "create", c.applyConfig(p.resource(testPagePermissionsConfig(testPagePermissionsPage, map[string][]string{"roles": {"Admin"}}, nil))).Diagnostics)
		priorState, priorPrivate := c.state, c.private
		fake.override = teamNotFound
		resp := c.applyConfig(p.resource(testPagePermissionsConfig(testPagePermissionsPage,
			map[string][]string{"roles": {"Admin"}, "teams": {"a-b"}}, nil)))
		if len(testPagePermissionsDiag(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Invalid page permissions")) != 1 {
			t.Fatalf("got %v", testPagePermissionsSummaries(resp.Diagnostics))
		}
		testPagePermissionsStatesEqual(t, p, "state after a failed update", priorState, resp.NewState)
		if string(resp.Private) != string(priorPrivate) {
			t.Fatalf("private data %q, want %q", resp.Private, priorPrivate)
		}
	})
}
