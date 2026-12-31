// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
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

const (
	testActionPermissionsType   = "port_action_permissions"
	testActionPermissionsAction = "example-action"
)

// Canonical policies: compact, keys sorted, as Port and the flatten return them.
const (
	testActionPermissionsPolicy      = `{"conditions":["true"],"queries":{"teams":{"combinator":"and","rules":[{"operator":"=","property":"$team","value":"platform"}]}}}`
	testActionPermissionsPolicyOther = `{"conditions":["false"],"queries":{"q":{"combinator":"or","rules":[]}}}`
	// testActionPermissionsPolicySpaced is the first policy with another key order and other whitespace.
	testActionPermissionsPolicySpaced = `{
  "queries": { "teams": { "rules": [ { "value": "platform", "property": "$team", "operator": "=" } ], "combinator": "and" } },
  "conditions": [ "true" ]
}`
)

// testActionPermissionsRequest is one request the fake Port received.
type testActionPermissionsRequest struct {
	Method string
	Path   string // the escaped path, so that the encoding of the action identifier is visible
	Body   string
}

// testActionPermissionsFake is a stateful fake of GET and PATCH /v1/actions/{id}/permissions. A PATCH replaces
// only the keys it names inside a side, as the plan assumes. An action that was not added answers 404.
type testActionPermissionsFake struct {
	t        *testing.T
	mu       sync.Mutex
	actions  map[string]map[string]map[string]any // action -> side -> key -> JSON value
	requests []testActionPermissionsRequest
	// scrambleGet returns every list of a GET reversed with its first entry repeated.
	scrambleGet bool
	// ignoreOwnedByTeam makes a PATCH drop ownedByTeam, as Port does for an action that is not DAY-2 or DELETE.
	ignoreOwnedByTeam bool
	// replaceSide makes a PATCH replace each side it names: a key of that side that the body does not carry is
	// cleared. This is the worst case of G2 that plan D08 covers by sending each side whole.
	replaceSide bool
	// override answers a request itself when it returns handled. n counts the requests of that method.
	override func(r testActionPermissionsRequest, n int) (status int, body string, header map[string]string, handled bool)
	counts   map[string]int
}

func newTestActionPermissionsFake(t *testing.T) *testActionPermissionsFake {
	t.Helper()
	return &testActionPermissionsFake{t: t, actions: map[string]map[string]map[string]any{}, counts: map[string]int{}}
}

func (f *testActionPermissionsFake) addAction(id string, perms map[string]map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if perms == nil {
		perms = map[string]map[string]any{}
	}
	f.actions[id] = perms
}

func (f *testActionPermissionsFake) removeAction(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.actions, id)
}

func (f *testActionPermissionsFake) setKey(id, side, key string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.actions[id][side] == nil {
		f.actions[id][side] = map[string]any{}
	}
	f.actions[id][side][key] = value
}

func (f *testActionPermissionsFake) key(id, side, key string) (any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, ok := f.actions[id][side][key]
	return value, ok
}

func (f *testActionPermissionsFake) log() []testActionPermissionsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]testActionPermissionsRequest(nil), f.requests...)
}

func (f *testActionPermissionsFake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
	f.counts = map[string]int{}
}

// methods returns the methods of the requests so far, in order.
func (f *testActionPermissionsFake) methods() []string {
	var out []string
	for _, r := range f.log() {
		out = append(out, r.Method)
	}
	return out
}

func (f *testActionPermissionsFake) bodies(method string) []string {
	var out []string
	for _, r := range f.log() {
		if r.Method == method {
			out = append(out, r.Body)
		}
	}
	return out
}

func (f *testActionPermissionsFake) permissionsJSON(id string, scramble bool) string {
	perms := map[string]map[string]any{}
	for side, keys := range f.actions[id] {
		perms[side] = map[string]any{}
		for key, value := range keys {
			if list, ok := value.([]any); ok && scramble && len(list) > 0 {
				out := append([]any{}, list...)
				for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
					out[i], out[j] = out[j], out[i]
				}
				value = append(out, out[0])
			}
			perms[side][key] = value
		}
	}
	raw, _ := json.Marshal(map[string]any{"ok": true, "permissions": perms})
	return string(raw)
}

func (f *testActionPermissionsFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	req := testActionPermissionsRequest{Method: r.Method, Path: r.URL.EscapedPath(), Body: string(raw)}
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
	const prefix, suffix = "/v1/actions/", "/permissions"
	if !strings.HasPrefix(req.Path, prefix) || !strings.HasSuffix(req.Path, suffix) {
		http.NotFound(w, r)
		return
	}
	id, err := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(req.Path, prefix), suffix))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, ok := f.actions[id]; !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false,"error":"not_found","message":"action not found"}`))
		return
	}
	switch r.Method {
	case http.MethodGet:
		_, _ = w.Write([]byte(f.permissionsJSON(id, f.scrambleGet)))
	case http.MethodPatch:
		var body map[string]map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_request","message":"bad body"}`))
			return
		}
		for side, keys := range body {
			if side != "execute" && side != "approve" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_request","message":"unknown side"}`))
				return
			}
			if f.actions[id][side] == nil || f.replaceSide {
				f.actions[id][side] = map[string]any{}
			}
			for key, value := range keys {
				if key == "ownedByTeam" && (side == "approve" || f.ignoreOwnedByTeam) {
					continue
				}
				if value == nil {
					delete(f.actions[id][side], key)
					continue
				}
				f.actions[id][side][key] = value
			}
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// testActionPermissionsProbe drives the real provider server over the protocol, against a fake Port.
type testActionPermissionsProbe struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	resType  tftypes.Type
	dsType   tftypes.Type
	idType   tftypes.Type
	fake     *testActionPermissionsFake
	httpHost *httptest.Server
}

func newTestActionPermissionsProbe(t *testing.T, fake *testActionPermissionsFake) *testActionPermissionsProbe {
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
	testActionPermissionsNoErrors(t, "schema", schemas.Diagnostics)
	ids, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	testActionPermissionsNoErrors(t, "identity schema", ids.Diagnostics)
	p := &testActionPermissionsProbe{
		t: t, server: server, fake: fake, httpHost: srv,
		resType: schemas.ResourceSchemas[testActionPermissionsType].ValueType(),
		dsType:  schemas.DataSourceSchemas[testActionPermissionsType].ValueType(),
		idType:  ids.IdentitySchemas[testActionPermissionsType].ValueType(),
	}
	providerConfig := p.dynamic(schemas.Provider.ValueType(), map[string]any{"base_url": srv.URL, "token": "test-token"})
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: providerConfig})
	if err != nil {
		t.Fatal(err)
	}
	testActionPermissionsNoErrors(t, "configure", configured.Diagnostics)
	return p
}

func testActionPermissionsNoErrors(t *testing.T, operation string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", operation, d.Summary, d.Detail)
		}
	}
}

// testActionPermissionsDiag returns the diagnostics of a severity whose summary matches.
func testActionPermissionsDiag(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, summary string) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == severity && d.Summary == summary {
			out = append(out, d)
		}
	}
	return out
}

func testActionPermissionsSummaries(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		out = append(out, d.Summary+": "+d.Detail)
	}
	return out
}

// testActionPermissionsUnknown is a configuration value that is not known yet.
type testActionPermissionsUnknown struct{}

func testActionPermissionsValue(t *testing.T, typ tftypes.Type, input any) tftypes.Value {
	t.Helper()
	if input == nil {
		return tftypes.NewValue(typ, nil)
	}
	if _, unknown := input.(testActionPermissionsUnknown); unknown {
		return tftypes.NewValue(typ, tftypes.UnknownValue)
	}
	switch actual := typ.(type) {
	case tftypes.Object:
		fields, ok := input.(map[string]any)
		if !ok {
			t.Fatalf("expected an object, got %T", input)
		}
		values := make(map[string]tftypes.Value, len(actual.AttributeTypes))
		for name, child := range actual.AttributeTypes {
			values[name] = testActionPermissionsValue(t, child, fields[name])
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
			values[i] = testActionPermissionsValue(t, actual.ElementType, item)
		}
		return tftypes.NewValue(typ, values)
	default:
		return tftypes.NewValue(typ, input)
	}
}

func (p *testActionPermissionsProbe) dynamic(typ tftypes.Type, fields map[string]any) *tfprotov6.DynamicValue {
	p.t.Helper()
	var value tftypes.Value
	if fields == nil {
		value = tftypes.NewValue(typ, nil)
	} else {
		value = testActionPermissionsValue(p.t, typ, fields)
	}
	dv, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		p.t.Fatal(err)
	}
	return &dv
}

// resource builds a resource value (a configuration or a state) from nested Go values; a missing key is null.
func (p *testActionPermissionsProbe) resource(fields map[string]any) *tfprotov6.DynamicValue {
	p.t.Helper()
	return p.dynamic(p.resType, fields)
}

func (p *testActionPermissionsProbe) model(state *tfprotov6.DynamicValue) actionPermissionsResourceModel {
	p.t.Helper()
	raw, err := state.Unmarshal(p.resType)
	if err != nil {
		p.t.Fatal(err)
	}
	var model actionPermissionsResourceModel
	if diags := (tfsdk.State{Schema: actionPermissionsResourceSchema(), Raw: raw}).Get(context.Background(), &model); diags.HasError() {
		p.t.Fatalf("decode state: %v", diags)
	}
	return model
}

func (p *testActionPermissionsProbe) isNull(state *tfprotov6.DynamicValue) bool {
	p.t.Helper()
	raw, err := state.Unmarshal(p.resType)
	if err != nil {
		p.t.Fatal(err)
	}
	return raw.IsNull()
}

// attrs decodes the top-level attributes of a value.
func (p *testActionPermissionsProbe) attrs(value *tfprotov6.DynamicValue) map[string]tftypes.Value {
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

// testActionPermissionsKeys decodes the keys of a resource or data source value as "side.attribute" -> value:
// a list as a sorted []string, owned_by_team as bool, policy as string. A null key or object is absent.
func testActionPermissionsKeys(t *testing.T, typ tftypes.Type, value *tfprotov6.DynamicValue) map[string]any {
	t.Helper()
	raw, err := value.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if raw.IsNull() {
		return out
	}
	var attrs map[string]tftypes.Value
	if err := raw.As(&attrs); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"execute", "approve"} {
		if attrs[side].IsNull() {
			continue
		}
		var keys map[string]tftypes.Value
		if err := attrs[side].As(&keys); err != nil {
			t.Fatal(err)
		}
		for name, v := range keys {
			if v.IsNull() {
				continue
			}
			switch name {
			case "owned_by_team":
				var b bool
				if err := v.As(&b); err != nil {
					t.Fatal(err)
				}
				out[side+"."+name] = b
			case "policy":
				var s string
				if err := v.As(&s); err != nil {
					t.Fatal(err)
				}
				out[side+"."+name] = s
			default:
				var items []tftypes.Value
				if err := v.As(&items); err != nil {
					t.Fatal(err)
				}
				entries := []string{}
				for _, item := range items {
					var s string
					if err := item.As(&s); err != nil {
						t.Fatal(err)
					}
					entries = append(entries, s)
				}
				sort.Strings(entries)
				out[side+"."+name] = entries
			}
		}
	}
	return out
}

func (p *testActionPermissionsProbe) keys(value *tfprotov6.DynamicValue) map[string]any {
	p.t.Helper()
	return testActionPermissionsKeys(p.t, p.resType, value)
}

func (p *testActionPermissionsProbe) identity(id string) *tfprotov6.ResourceIdentityData {
	return &tfprotov6.ResourceIdentityData{IdentityData: p.dynamic(p.idType, map[string]any{"action_identifier": id})}
}

// testActionPermissionsCore keeps what Terraform core keeps between steps: the state, the private data and the
// identity. Private data comes only from an import, a refresh or an apply, never from an unapplied plan, and a
// plan that changes nothing is never applied.
type testActionPermissionsCore struct {
	p        *testActionPermissionsProbe
	state    *tfprotov6.DynamicValue
	private  []byte
	identity *tfprotov6.ResourceIdentityData
}

func (p *testActionPermissionsProbe) core() *testActionPermissionsCore {
	return &testActionPermissionsCore{p: p, state: p.resource(nil)}
}

// proposed builds the proposed new state as core does: the configuration, with the prior value for a
// computed attribute (id) that is not configured.
func (c *testActionPermissionsCore) proposed(config *tfprotov6.DynamicValue) *tfprotov6.DynamicValue {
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

func (c *testActionPermissionsCore) plan(config *tfprotov6.DynamicValue) *tfprotov6.PlanResourceChangeResponse {
	c.p.t.Helper()
	resp, err := c.p.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: testActionPermissionsType, PriorState: c.state, ProposedNewState: c.proposed(config), Config: config,
		PriorPrivate: c.private, PriorIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	return resp
}

// noop reports whether core would skip the apply: the planned state equals the prior state.
func (c *testActionPermissionsCore) noop(plan *tfprotov6.PlanResourceChangeResponse) bool {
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
func (c *testActionPermissionsCore) apply(plan *tfprotov6.PlanResourceChangeResponse, config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	resp, err := c.p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: testActionPermissionsType, PriorState: c.state, PlannedState: plan.PlannedState, Config: config,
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
func (c *testActionPermissionsCore) applyConfig(config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	plan := c.plan(config)
	testActionPermissionsNoErrors(c.p.t, "plan", plan.Diagnostics)
	return c.apply(plan, config)
}

func (c *testActionPermissionsCore) refresh() *tfprotov6.ReadResourceResponse {
	c.p.t.Helper()
	resp, err := c.p.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: testActionPermissionsType, CurrentState: c.state, Private: c.private, CurrentIdentity: c.identity,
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

// importAction imports an action by ID (or by identity) and refreshes it, as terraform import does.
func (c *testActionPermissionsCore) importAction(id string, byIdentity bool) {
	c.p.t.Helper()
	req := &tfprotov6.ImportResourceStateRequest{TypeName: testActionPermissionsType, ID: id}
	if byIdentity {
		req.ID = ""
		req.Identity = c.p.identity(id)
	}
	resp, err := c.p.server.ImportResourceState(context.Background(), req)
	if err != nil {
		c.p.t.Fatal(err)
	}
	testActionPermissionsNoErrors(c.p.t, "import", resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		c.p.t.Fatalf("imported resources: %d", len(resp.ImportedResources))
	}
	imported := resp.ImportedResources[0]
	c.state, c.private, c.identity = imported.State, imported.Private, imported.Identity
	read := c.refresh()
	testActionPermissionsNoErrors(c.p.t, "import read", read.Diagnostics)
}

func (c *testActionPermissionsCore) destroy() *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	null := c.p.resource(nil)
	resp, err := c.p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: testActionPermissionsType, PriorState: c.state, PlannedState: null, Config: null, PlannedPrivate: c.private,
		PlannedIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	return resp
}

// testActionPermissionsConfig builds a resource configuration. A side of nil is null; a key of nil is null.
// A side holds lists as []string, owned_by_team as bool and policy as string.
func testActionPermissionsConfig(id string, execute, approve map[string]any) map[string]any {
	cfg := map[string]any{"action_identifier": id}
	for name, side := range map[string]map[string]any{"execute": execute, "approve": approve} {
		if side == nil {
			continue
		}
		fields := map[string]any{}
		for key, value := range side {
			if value != nil {
				fields[key] = value
			}
		}
		cfg[name] = fields
	}
	return cfg
}

// testActionPermissionsOwnedRecord returns the ownership record of the private data core keeps.
func testActionPermissionsOwnedRecord(t *testing.T, private []byte) string {
	t.Helper()
	var keys map[string][]byte
	if err := json.Unmarshal(private, &keys); err != nil {
		t.Fatalf("private data %q: %v", private, err)
	}
	return string(keys[actionPermissionsOwnedKey])
}

func testActionPermissionsMethods(fake *testActionPermissionsFake) string {
	return strings.Join(fake.methods(), ",")
}

func testActionPermissionsStatesEqual(t *testing.T, p *testActionPermissionsProbe, label string, a, b *tfprotov6.DynamicValue) {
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

func testActionPermissionsEqualKeys(t *testing.T, label string, got, want map[string]any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
}

// testActionPermissionsAllKeys is a configuration that sets every key of both sides.
func testActionPermissionsAllKeys() (execute, approve map[string]any) {
	execute = map[string]any{
		"users": []string{"a@example.com", "b@example.com"}, "roles": []string{"Admin", "Member"}, "teams": []string{"t1", "t2"},
		"owned_by_team": true, "policy": testActionPermissionsPolicy,
	}
	approve = map[string]any{
		"users": []string{"u@example.com"}, "roles": []string{"Admin"}, "teams": []string{"t1"}, "policy": testActionPermissionsPolicyOther,
	}
	return execute, approve
}

// testActionPermissionsAllKeysWant is testActionPermissionsAllKeys as the flatten returns it.
func testActionPermissionsAllKeysWant() map[string]any {
	execute, approve := testActionPermissionsAllKeys()
	want := map[string]any{}
	for k, v := range execute {
		want["execute."+k] = v
	}
	for k, v := range approve {
		want["approve."+k] = v
	}
	return want
}

// testActionPermissionsSeed is the fake's content for testActionPermissionsAllKeys, as Port stores it.
func testActionPermissionsSeed(t *testing.T) map[string]map[string]any {
	t.Helper()
	decode := func(s string) any {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	return map[string]map[string]any{
		"execute": {
			"users": []any{"a@example.com", "b@example.com"}, "roles": []any{"Admin", "Member"}, "teams": []any{"t1", "t2"},
			"ownedByTeam": true, "policy": decode(testActionPermissionsPolicy),
		},
		"approve": {
			"users": []any{"u@example.com"}, "roles": []any{"Admin"}, "teams": []any{"t1"}, "policy": decode(testActionPermissionsPolicyOther),
		},
	}
}

// ---- Review probes. They drive the real provider server over the protocol against a fake Port; expected
// request bodies come from C9, C19 and the plan.

func TestReviewActionPermissions_CreateReadParity(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.scrambleGet = true // lists come back reordered with a repeated entry
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	execute, approve := testActionPermissionsAllKeys()
	config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, execute, approve))

	c := p.core()
	applied := c.applyConfig(config)
	testActionPermissionsNoErrors(t, "create", applied.Diagnostics)
	created := c.state
	c.refresh()
	refreshed := c.state

	imported := p.core()
	imported.importAction(testActionPermissionsAction, false)
	byIdentity := p.core()
	byIdentity.importAction(testActionPermissionsAction, true)

	testActionPermissionsStatesEqual(t, p, "create vs read", created, refreshed)
	testActionPermissionsStatesEqual(t, p, "create vs import and read", created, imported.state)
	testActionPermissionsStatesEqual(t, p, "create vs import by identity and read", created, byIdentity.state)
	testActionPermissionsEqualKeys(t, "state keys", p.keys(created), testActionPermissionsAllKeysWant())
	// The second plan is empty.
	if plan := c.plan(config); !c.noop(plan) {
		t.Fatal("the plan after create and read must be empty")
	}
}

func TestReviewActionPermissions_EmptyServerValues(t *testing.T) {
	responses := map[string]string{
		"no keys":      `{"ok":true,"permissions":{"execute":{},"approve":{}}}`,
		"nulls":        `{"ok":true,"permissions":{"execute":{"users":null,"roles":null,"teams":null,"ownedByTeam":null,"policy":null},"approve":{"policy":null}}}`,
		"empty values": `{"ok":true,"permissions":{"execute":{"users":[],"roles":[],"teams":[],"policy":{}},"approve":{"users":[],"roles":[],"teams":[],"policy":{}}}}`,
		"unwrapped":    `{"execute":{"roles":[]},"approve":{}}`,
	}
	for name, body := range responses {
		t.Run(name, func(t *testing.T) {
			fake := newTestActionPermissionsFake(t)
			fake.override = func(r testActionPermissionsRequest, n int) (int, string, map[string]string, bool) {
				if r.Method == http.MethodPatch {
					return http.StatusOK, `{"ok":true}`, nil, true
				}
				return http.StatusOK, body, nil, true
			}
			p := newTestActionPermissionsProbe(t, fake)
			executeConfig := map[string]any{"users": []string{}, "roles": []string{}, "teams": []string{}, "owned_by_team": false}
			config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, executeConfig, map[string]any{"users": []string{}}))
			c := p.core()
			testActionPermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
			want := map[string]any{
				"execute.users": []string{}, "execute.roles": []string{}, "execute.teams": []string{}, "execute.owned_by_team": false,
				"approve.users": []string{},
			}
			for _, step := range []string{"after create", "after read"} {
				testActionPermissionsEqualKeys(t, step, p.keys(c.state), want)
				raw, _ := c.state.Unmarshal(p.resType)
				if strings.Contains(raw.String(), `"null"`) || strings.Contains(raw.String(), `"{}"`) {
					t.Fatalf("%s: a placeholder string is in state: %s", step, raw)
				}
				testActionPermissionsNoErrors(t, "read", c.refresh().Diagnostics)
			}

			// Import stores every key: lists empty, the flag false, the policy null.
			imported := p.core()
			imported.importAction(testActionPermissionsAction, false)
			testActionPermissionsEqualKeys(t, "import", p.keys(imported.state), map[string]any{
				"execute.users": []string{}, "execute.roles": []string{}, "execute.teams": []string{}, "execute.owned_by_team": false,
				"approve.users": []string{}, "approve.roles": []string{}, "approve.teams": []string{},
			})
			raw, _ := imported.state.Unmarshal(p.resType)
			if strings.Contains(raw.String(), `"null"`) || strings.Contains(raw.String(), `"{}"`) {
				t.Fatalf("import: a placeholder string is in state: %s", raw)
			}
		})
	}
}

func TestReviewActionPermissions_VolatileValues(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, testActionPermissionsSeed(t))
	p := newTestActionPermissionsProbe(t, fake)
	// The configured policy has another key order and other whitespace than Port returns.
	config := p.resource(testActionPermissionsConfig(testActionPermissionsAction,
		map[string]any{"roles": []string{"Admin"}, "policy": testActionPermissionsPolicySpaced}, nil))
	c := p.core()
	testActionPermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
	want := map[string]any{"execute.roles": []string{"Admin"}, "execute.policy": testActionPermissionsPolicySpaced}
	for _, step := range []string{"after apply", "after read"} {
		testActionPermissionsEqualKeys(t, step, p.keys(c.state), want)
		m := p.model(c.state)
		if m.Approve != nil || !m.Execute.Users.IsNull() || !m.Execute.Teams.IsNull() || !m.Execute.OwnedByTeam.IsNull() {
			t.Fatalf("%s: only execute.roles and execute.policy may be in state: %+v", step, m)
		}
		testActionPermissionsNoErrors(t, "read", c.refresh().Diagnostics)
	}
	if plan := c.plan(config); !c.noop(plan) {
		t.Fatal("the second plan must be empty")
	}

	// Port adds a key the configuration does not own: it never enters state.
	fake.setKey(testActionPermissionsAction, "execute", "teams", []any{"added-by-someone-else"})
	testActionPermissionsNoErrors(t, "read", c.refresh().Diagnostics)
	testActionPermissionsEqualKeys(t, "after another writer", p.keys(c.state), want)
	if plan := c.plan(config); !c.noop(plan) {
		t.Fatal("a key added by another writer must not change the plan")
	}
}

func TestReviewActionPermissions_NotFound(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, map[string]any{"roles": []string{"Admin"}}, nil))
	c := p.core()
	testActionPermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
	priorIdentity := c.identity

	fake.removeAction(testActionPermissionsAction)
	fake.reset()
	read := c.refresh()
	testActionPermissionsNoErrors(t, "read", read.Diagnostics)
	warnings := testActionPermissionsDiag(read.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Action not found")
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail, testActionPermissionsType) || !strings.Contains(warnings[0].Detail, testActionPermissionsAction) {
		t.Fatalf("want one warning naming the resource and the action, got %v", testActionPermissionsSummaries(read.Diagnostics))
	}
	if !p.isNull(read.NewState) {
		t.Fatal("the state must be removed")
	}
	// C7: the identity is set from the prior state, before the state is removed.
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
	if testActionPermissionsMethods(fake) != "GET" {
		t.Fatalf("Read must send one GET and never retry a 404, got %s", testActionPermissionsMethods(fake))
	}

	// Delete succeeds with no HTTP request and one warning, whether the action exists or not.
	c2 := p.core()
	fake.addAction(testActionPermissionsAction, nil)
	testActionPermissionsNoErrors(t, "create", c2.applyConfig(config).Diagnostics)
	fake.removeAction(testActionPermissionsAction)
	fake.reset()
	destroyed := c2.destroy()
	testActionPermissionsNoErrors(t, "delete", destroyed.Diagnostics)
	if len(fake.log()) != 0 {
		t.Fatalf("Delete must send no request, got %v", fake.log())
	}
	if n := len(testActionPermissionsDiag(destroyed.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Action permissions remain in Port")); n != 1 {
		t.Fatalf("Delete must warn once that the permissions stay in Port, got %v", testActionPermissionsSummaries(destroyed.Diagnostics))
	}
}

func TestReviewActionPermissions_WriteBody(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	cfg := func(execute, approve map[string]any) *tfprotov6.DynamicValue {
		return p.resource(testActionPermissionsConfig(testActionPermissionsAction, execute, approve))
	}
	only := func(want ...string) {
		t.Helper()
		if got := fake.bodies(http.MethodPatch); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("PATCH bodies %q, want %q", got, want)
		}
		// Every write is preceded by one GET (the read of the read-modify-write, D08) and followed by one GET that
		// refreshes the state.
		wantMethods := strings.TrimSuffix(strings.Repeat("GET,PATCH,GET,", len(want)), ",")
		if got := testActionPermissionsMethods(fake); got != wantMethods {
			t.Fatalf("methods %s, want %s", got, wantMethods)
		}
	}

	// (a) Create with execute.roles and approve.roles: one PATCH with exactly the configured keys, then a GET.
	testActionPermissionsNoErrors(t, "create", c.applyConfig(cfg(map[string]any{"roles": []string{"Admin"}}, map[string]any{"roles": []string{"Member"}})).Diagnostics)
	only(`{"execute":{"roles":["Admin"]},"approve":{"roles":["Member"]}}`)
	for _, r := range fake.log() {
		if r.Path != "/v1/actions/"+testActionPermissionsAction+"/permissions" {
			t.Fatalf("unexpected path %q", r.Path)
		}
	}

	// (b) Changing only approve.roles sends exactly that key.
	fake.reset()
	step := cfg(map[string]any{"roles": []string{"Admin"}}, map[string]any{"roles": []string{"Member", "Admin"}})
	plan := c.plan(step)
	if c.noop(plan) {
		t.Fatal("the change must plan an update")
	}
	testActionPermissionsNoErrors(t, "update", c.apply(plan, step).Diagnostics)
	only(`{"approve":{"roles":["Admin","Member"]}}`)

	// An unchanged plan is empty: nothing is applied, nothing is sent.
	fake.reset()
	if plan := c.plan(step); !c.noop(plan) {
		t.Fatal("an unchanged configuration must plan nothing")
	}
	if len(fake.log()) != 0 {
		t.Fatalf("planning must send nothing, got %v", fake.log())
	}

	// A new key is sent with the other owned keys of its side; the approve side is not named.
	fake.reset()
	step = cfg(map[string]any{"roles": []string{"Admin"}, "users": []string{"a@example.com"}, "owned_by_team": true}, map[string]any{"roles": []string{"Member", "Admin"}})
	testActionPermissionsNoErrors(t, "add keys", c.applyConfig(step).Diagnostics)
	only(`{"execute":{"users":["a@example.com"],"roles":["Admin"],"ownedByTeam":true}}`)

	// (c) Removing a list from the configuration sends nothing: Port keeps it, the state drops it. One GET.
	fake.reset()
	step = cfg(map[string]any{"roles": []string{"Admin"}, "owned_by_team": true}, map[string]any{"roles": []string{"Member", "Admin"}})
	plan = c.plan(step)
	if c.noop(plan) {
		t.Fatal("dropping a key from the configuration plans an update of the state")
	}
	testActionPermissionsNoErrors(t, "remove users", c.apply(plan, step).Diagnostics)
	if got := testActionPermissionsMethods(fake); got != "GET" {
		t.Fatalf("removing a list must send no PATCH and one GET, got %s", got)
	}
	if value, _ := fake.key(testActionPermissionsAction, "execute", "users"); value == nil {
		t.Fatal("Port must keep execute.users")
	}
	if _, ok := p.keys(c.state)["execute.users"]; ok {
		t.Fatal("execute.users must leave the state")
	}

	// (e) A configured empty list is sent as [] and never as null.
	fake.reset()
	step = cfg(map[string]any{"roles": []string{"Admin"}, "owned_by_team": true, "users": []string{}}, map[string]any{"roles": []string{"Member", "Admin"}})
	testActionPermissionsNoErrors(t, "empty users", c.applyConfig(step).Diagnostics)
	only(`{"execute":{"users":[],"roles":["Admin"],"ownedByTeam":true}}`)
	if value, _ := fake.key(testActionPermissionsAction, "execute", "users"); !reflect.DeepEqual(value, []any{}) {
		t.Fatalf("[] must clear the list, got %v", value)
	}

	// A policy is sent as configured, next to the other owned keys of its side.
	fake.reset()
	step = cfg(map[string]any{"roles": []string{"Admin"}, "owned_by_team": false, "users": []string{}, "policy": testActionPermissionsPolicySpaced}, map[string]any{"roles": []string{"Member", "Admin"}})
	testActionPermissionsNoErrors(t, "policy", c.applyConfig(step).Diagnostics)
	if bodies := fake.bodies(http.MethodPatch); len(bodies) != 1 || !strings.HasPrefix(bodies[0], `{"execute":{"users":[],"roles":["Admin"],"ownedByTeam":false,"policy":{`) {
		t.Fatalf("PATCH bodies %q", bodies)
	}

	// (d) Removing an owned policy sends null for it, next to the other owned keys of its side.
	fake.reset()
	step = cfg(map[string]any{"roles": []string{"Admin"}, "owned_by_team": false, "users": []string{}}, map[string]any{"roles": []string{"Member", "Admin"}})
	testActionPermissionsNoErrors(t, "remove policy", c.applyConfig(step).Diagnostics)
	only(`{"execute":{"users":[],"roles":["Admin"],"ownedByTeam":false,"policy":null}}`)
	if _, ok := fake.key(testActionPermissionsAction, "execute", "policy"); ok {
		t.Fatal("a null policy must clear the policy")
	}

	// (g) Nothing used PUT, POST or DELETE.
	for _, m := range fake.methods() {
		if m != http.MethodGet && m != http.MethodPatch {
			t.Fatalf("unexpected method %s", m)
		}
	}
}

// TestReviewActionPermissions_ApproveSideUpdate runs the sequence of acceptance test _update against the
// fake: approve.teams is added by a PATCH that carries both sides, kept when it leaves the configuration, and cleared
// with []; approve.users = [] is written. The provider must send exactly the changed keys, report no mismatch and
// plan nothing after each step.
func TestReviewActionPermissions_ApproveSideUpdate(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	cfg := func(execute, approve map[string]any) *tfprotov6.DynamicValue {
		return p.resource(testActionPermissionsConfig(testActionPermissionsAction, execute, approve))
	}
	step := func(label string, config *tfprotov6.DynamicValue, wantPatch string) {
		t.Helper()
		fake.reset()
		testActionPermissionsNoErrors(t, label, c.applyConfig(config).Diagnostics)
		if wantPatch == "" {
			if got := fake.bodies(http.MethodPatch); len(got) != 0 {
				t.Fatalf("%s: no PATCH expected, got %q", label, got)
			}
		} else if got := fake.bodies(http.MethodPatch); len(got) != 1 || got[0] != wantPatch {
			t.Fatalf("%s: PATCH bodies %q, want %q", label, got, wantPatch)
		}
		if plan := c.plan(config); !c.noop(plan) {
			t.Fatalf("%s: the configuration must plan nothing after the apply", label)
		}
	}
	team := "tf_acc_ap_team_1"
	approveTeams := func() any { v, _ := fake.key(testActionPermissionsAction, "approve", "teams"); return v }

	step("create", cfg(map[string]any{"roles": []string{"Admin"}, "policy": testActionPermissionsPolicy}, map[string]any{"roles": []string{"Admin"}}),
		`{"execute":{"roles":["Admin"],"policy":`+testActionPermissionsPolicy+`},"approve":{"roles":["Admin"]}}`)
	// One PATCH that carries both sides; the policy in another form is not sent again.
	step("both sides", cfg(map[string]any{"roles": []string{"Admin", "Member"}, "owned_by_team": false, "policy": testActionPermissionsPolicySpaced},
		map[string]any{"roles": []string{"Admin"}, "teams": []string{team}}),
		`{"execute":{"roles":["Admin","Member"],"ownedByTeam":false,"policy":`+testActionPermissionsCompact(t, testActionPermissionsPolicySpaced)+`},"approve":{"roles":["Admin"],"teams":["`+team+`"]}}`)
	if got := p.keys(c.state)["approve.teams"]; !reflect.DeepEqual(got, []string{team}) {
		t.Fatalf("approve.teams in state is %v", got)
	}
	// Removing approve.teams and the policy: only the policy is cleared (the approve side is not named), Port keeps the teams.
	step("remove", cfg(map[string]any{"roles": []string{"Admin", "Member"}, "owned_by_team": false}, map[string]any{"roles": []string{"Admin"}}),
		`{"execute":{"roles":["Admin","Member"],"ownedByTeam":false,"policy":null}}`)
	if !reflect.DeepEqual(approveTeams(), []any{team}) {
		t.Fatalf("Port must keep approve.teams, got %v", approveTeams())
	}
	if _, ok := p.keys(c.state)["approve.teams"]; ok {
		t.Fatal("approve.teams must leave the state")
	}
	step("users", cfg(map[string]any{"roles": []string{"Admin", "Member"}, "owned_by_team": false}, map[string]any{"roles": []string{"Admin"}, "users": []string{}}),
		`{"approve":{"users":[],"roles":["Admin"],"teams":["`+team+`"]}}`)
	step("clear teams", cfg(map[string]any{"roles": []string{"Admin", "Member"}, "owned_by_team": false}, map[string]any{"roles": []string{"Admin"}, "users": []string{}, "teams": []string{}}),
		`{"approve":{"users":[],"roles":["Admin"],"teams":[]}}`)
	if !reflect.DeepEqual(approveTeams(), []any{}) {
		t.Fatalf("[] must clear approve.teams, got %v", approveTeams())
	}
}

// testActionPermissionsCompact returns a JSON text as the client sends it: without insignificant whitespace.
func testActionPermissionsCompact(t *testing.T, text string) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, []byte(text)); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

// TestReviewActionPermissions_SideReplacedByPatch is the regression of the live failure of acceptance test _update
// (execute.policy was read back as other than configured after a PATCH of execute that did not carry it). The fake
// replaces each side a PATCH names, the worst case of G2: a key the body leaves out is cleared. The provider must
// still keep a configured policy that did not change and a key another writer set, on both sides, and plan
// nothing afterwards.
func TestReviewActionPermissions_SideReplacedByPatch(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.replaceSide = true
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	cfg := func(execute, approve map[string]any) *tfprotov6.DynamicValue {
		return p.resource(testActionPermissionsConfig(testActionPermissionsAction, execute, approve))
	}
	policy := testActionPermissionsCompact(t, testActionPermissionsPolicy)
	held := func(side, key string) string {
		value, _ := fake.key(testActionPermissionsAction, side, key)
		raw, _ := json.Marshal(value)
		return string(raw)
	}

	testActionPermissionsNoErrors(t, "create", c.applyConfig(cfg(
		map[string]any{"roles": []string{"Admin"}, "policy": testActionPermissionsPolicy},
		map[string]any{"roles": []string{"Admin"}, "policy": testActionPermissionsPolicyOther})).Diagnostics)

	// Another writer adds keys the configuration does not own.
	fake.setKey(testActionPermissionsAction, "execute", "teams", []any{"t1"})
	fake.setKey(testActionPermissionsAction, "execute", "ownedByTeam", true)
	fake.setKey(testActionPermissionsAction, "approve", "users", []any{"someone@example.com"})

	// Both sides change a key other than the policy; the policy comes in another form (same value).
	fake.reset()
	step := cfg(
		map[string]any{"roles": []string{"Admin", "Member"}, "policy": testActionPermissionsPolicySpaced},
		map[string]any{"roles": []string{"Admin", "Member"}, "policy": testActionPermissionsPolicyOther})
	testActionPermissionsNoErrors(t, "update", c.applyConfig(step).Diagnostics)
	if got := testActionPermissionsMethods(fake); got != "GET,PATCH,GET" {
		t.Fatalf("methods %s, want GET,PATCH,GET", got)
	}
	if got := held("execute", "policy"); got != policy {
		t.Fatalf("the configured policy must survive a write of another key, Port holds %s", got)
	}
	if got := held("approve", "policy"); got != testActionPermissionsCompact(t, testActionPermissionsPolicyOther) {
		t.Fatalf("the configured approve policy must survive, Port holds %s", got)
	}
	for _, check := range []struct{ side, key, want string }{
		{"execute", "teams", `["t1"]`}, {"execute", "ownedByTeam", "true"}, {"approve", "users", `["someone@example.com"]`},
		{"execute", "roles", `["Admin","Member"]`}, {"approve", "roles", `["Admin","Member"]`},
	} {
		if got := held(check.side, check.key); got != check.want {
			t.Fatalf("%s.%s: Port holds %s, want %s", check.side, check.key, got, check.want)
		}
	}
	if plan := c.plan(step); !c.noop(plan) {
		t.Fatal("the configuration must plan nothing after the apply")
	}
	testActionPermissionsEqualKeys(t, "state", p.keys(c.state), map[string]any{
		"execute.roles": []string{"Admin", "Member"}, "execute.policy": testActionPermissionsPolicySpaced,
		"approve.roles": []string{"Admin", "Member"}, "approve.policy": testActionPermissionsPolicyOther,
	})

	// Removing the policy of one side clears it there and leaves the other side and the foreign keys alone.
	fake.reset()
	step = cfg(
		map[string]any{"roles": []string{"Admin", "Member"}},
		map[string]any{"roles": []string{"Admin", "Member"}, "policy": testActionPermissionsPolicyOther})
	testActionPermissionsNoErrors(t, "remove policy", c.applyConfig(step).Diagnostics)
	if _, ok := fake.key(testActionPermissionsAction, "execute", "policy"); ok {
		t.Fatal("removing the policy must clear it")
	}
	if got := held("approve", "policy"); got != testActionPermissionsCompact(t, testActionPermissionsPolicyOther) {
		t.Fatalf("the other side keeps its policy, Port holds %s", got)
	}
	if got := held("execute", "teams"); got != `["t1"]` {
		t.Fatalf("a foreign key must survive, Port holds %s", got)
	}
	if plan := c.plan(step); !c.noop(plan) {
		t.Fatal("the configuration must plan nothing after the removal")
	}
}

// TestReviewActionPermissions_CreateOverForeignKeys guards the read-modify-write of Create: Port already
// holds keys the configuration does not own (a policy, teams, ownedByTeam, approve users) before the first apply. The
// fake replaces each side a PATCH names, so a Create that sends only the configured keys clears them. The Create must
// GET, PATCH, GET, copy the held keys verbatim into the side it names, never name the other side, and leave every
// held key in place.
func TestReviewActionPermissions_CreateOverForeignKeys(t *testing.T) {
	policy := func(text string) any {
		var value any
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	seed := func() map[string]map[string]any {
		return map[string]map[string]any{
			"execute": {"teams": []any{"t1"}, "ownedByTeam": true, "policy": policy(testActionPermissionsPolicy), "users": []any{"x@example.com"}},
			"approve": {"users": []any{"someone@example.com"}, "teams": []any{"t2"}, "policy": policy(testActionPermissionsPolicyOther)},
		}
	}
	cases := []struct {
		name          string
		execute       map[string]any
		approve       map[string]any
		wantBody      string
		wantOtherSide string
	}{
		{
			name:          "execute",
			execute:       map[string]any{"roles": []string{"Admin"}},
			wantBody:      `{"execute":{"users":["x@example.com"],"roles":["Admin"],"teams":["t1"],"ownedByTeam":true,"policy":` + testActionPermissionsPolicy + `}}`,
			wantOtherSide: "approve",
		},
		{
			name:          "approve",
			approve:       map[string]any{"roles": []string{"Admin"}},
			wantBody:      `{"approve":{"users":["someone@example.com"],"roles":["Admin"],"teams":["t2"],"policy":` + testActionPermissionsPolicyOther + `}}`,
			wantOtherSide: "execute",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newTestActionPermissionsFake(t)
			fake.replaceSide = true
			fake.addAction(testActionPermissionsAction, seed())
			p := newTestActionPermissionsProbe(t, fake)
			c := p.core()
			config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, tc.execute, tc.approve))
			testActionPermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
			if got := testActionPermissionsMethods(fake); got != "GET,PATCH,GET" {
				t.Fatalf("methods %s, want GET,PATCH,GET", got)
			}
			bodies := fake.bodies(http.MethodPatch)
			if len(bodies) != 1 {
				t.Fatalf("want one PATCH, got %q", bodies)
			}
			var got, want map[string]any
			if err := json.Unmarshal([]byte(bodies[0]), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.wantBody), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("the Create PATCH must carry the configured keys and copy every held key verbatim: got %s, want %s", bodies[0], tc.wantBody)
			}
			if _, named := got[tc.wantOtherSide]; named {
				t.Fatalf("the %s side must not be named: %s", tc.wantOtherSide, bodies[0])
			}
			// Every key Port held before the apply is still held after it; the configured keys are set.
			held := seed()
			for side, keys := range held {
				for key, before := range keys {
					after, ok := fake.key(testActionPermissionsAction, side, key)
					if !ok || !reflect.DeepEqual(after, before) {
						t.Fatalf("%s.%s must survive the Create: held %v before, %v after (present %v)", side, key, before, after, ok)
					}
				}
			}
			if plan := c.plan(config); !c.noop(plan) {
				t.Fatal("the configuration must plan nothing after the apply")
			}
		})
	}
}

func TestReviewActionPermissions_MinimalCreate(t *testing.T) {
	// (f) A configuration with only the identifier writes nothing: one GET, no PATCH.
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, testActionPermissionsSeed(t))
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	config := p.resource(map[string]any{"action_identifier": testActionPermissionsAction})
	testActionPermissionsNoErrors(t, "create", c.applyConfig(config).Diagnostics)
	if got := testActionPermissionsMethods(fake); got != "GET" {
		t.Fatalf("a minimal configuration must send one GET and no PATCH, got %s", got)
	}
	if got := p.keys(c.state); len(got) != 0 {
		t.Fatalf("a minimal configuration owns no key, got %v", got)
	}
	if m := p.model(c.state); m.Execute != nil || m.Approve != nil || m.ID.ValueString() != testActionPermissionsAction {
		t.Fatalf("unexpected state %+v", m)
	}
}

func TestReviewActionPermissions_MinimalConfig(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	ctx := context.Background()
	config := p.resource(map[string]any{"action_identifier": testActionPermissionsAction})

	validated, err := p.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: testActionPermissionsType, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	testActionPermissionsNoErrors(t, "validate resource", validated.Diagnostics)
	dsConfig := p.dynamic(p.dsType, map[string]any{"action_identifier": testActionPermissionsAction})
	dsValidated, err := p.server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: testActionPermissionsType, Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	testActionPermissionsNoErrors(t, "validate data source", dsValidated.Diagnostics)

	c := p.core()
	plan := c.plan(config)
	testActionPermissionsNoErrors(t, "plan", plan.Diagnostics)
	// req.Plan.Get converts: the apply decodes the planned state into the model.
	planned := p.model(plan.PlannedState)
	if planned.Execute != nil || planned.Approve != nil || planned.ActionIdentifier.ValueString() != testActionPermissionsAction {
		t.Fatalf("unexpected planned state %+v", planned)
	}
	if len(fake.log()) != 0 {
		t.Fatalf("planning must send nothing, got %v", fake.log())
	}
}

func TestReviewActionPermissions_ImportOwnership(t *testing.T) {
	fake := newTestActionPermissionsFake(t)
	// The action holds execute.roles (configured below) plus execute.teams and approve.policy (not configured).
	fake.addAction(testActionPermissionsAction, map[string]map[string]any{
		"execute": {"roles": []any{"Admin"}, "teams": []any{"t1"}},
		"approve": {"policy": map[string]any{"conditions": []any{"true"}, "queries": map[string]any{"q": map[string]any{"combinator": "and", "rules": []any{}}}}},
	})
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	c.importAction(testActionPermissionsAction, false)

	// The import read stores every key, but none is owned.
	imported := p.keys(c.state)
	for _, key := range []string{"execute.roles", "execute.teams", "approve.policy"} {
		if _, ok := imported[key]; !ok {
			t.Fatalf("import read must store %s, got %v", key, imported)
		}
	}
	if record := testActionPermissionsOwnedRecord(t, c.private); record != `{"execute":[],"approve":[]}` {
		t.Fatalf("the import read must write an empty ownership record, got %s", record)
	}

	// Plan and apply a configuration that changes execute.roles only. The write carries the execute side whole:
	// execute.teams, which the configuration does not own, goes back with the value Port holds, and neither the
	// approve side nor its policy is named.
	fake.reset()
	config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, map[string]any{"roles": []string{"Admin", "Member"}}, nil))
	plan := c.plan(config)
	testActionPermissionsNoErrors(t, "plan", plan.Diagnostics)
	if c.noop(plan) {
		t.Fatal("the first plan after import must update the state")
	}
	testActionPermissionsNoErrors(t, "apply", c.apply(plan, config).Diagnostics)
	for _, body := range fake.bodies(http.MethodPatch) {
		if strings.Contains(body, "policy") || strings.Contains(body, "approve") {
			t.Fatalf("a request names a side or a key it must not touch: %s", body)
		}
	}
	if bodies := fake.bodies(http.MethodPatch); len(bodies) != 1 || bodies[0] != `{"execute":{"roles":["Admin","Member"],"teams":["t1"]}}` {
		t.Fatalf("PATCH bodies %q", bodies)
	}
	testActionPermissionsEqualKeys(t, "state after apply", p.keys(c.state), map[string]any{"execute.roles": []string{"Admin", "Member"}})
	if value, _ := fake.key(testActionPermissionsAction, "execute", "teams"); value == nil {
		t.Fatal("Port must keep execute.teams")
	}

	// A key another writer adds later never enters state.
	fake.setKey(testActionPermissionsAction, "approve", "users", []any{"someone@example.com"})
	testActionPermissionsNoErrors(t, "read", c.refresh().Diagnostics)
	testActionPermissionsEqualKeys(t, "state after another writer", p.keys(c.state), map[string]any{"execute.roles": []string{"Admin", "Member"}})
	if plan := c.plan(config); !c.noop(plan) {
		t.Fatal("the plan after the first apply must be empty")
	}
}

func TestReviewActionPermissions_ReadBackMismatch(t *testing.T) {
	previous := actionPermissionsReadBackWait
	actionPermissionsReadBackWait = time.Millisecond
	t.Cleanup(func() { actionPermissionsReadBackWait = previous })
	// V15: Port ignores owned_by_team (an action that is not DAY-2 or DELETE): the mismatch is an attribute error.
	fake := newTestActionPermissionsFake(t)
	fake.ignoreOwnedByTeam = true
	fake.addAction(testActionPermissionsAction, nil)
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, map[string]any{"roles": []string{"Admin"}, "owned_by_team": true}, nil))
	plan := c.plan(config)
	testActionPermissionsNoErrors(t, "plan", plan.Diagnostics)
	applied := c.apply(plan, config)
	var found *tfprotov6.Diagnostic
	for _, d := range testActionPermissionsDiag(applied.Diagnostics, tfprotov6.DiagnosticSeverityError, "Port stored different action permissions") {
		found = d
	}
	if found == nil {
		t.Fatalf("want an attribute error, got %v", testActionPermissionsSummaries(applied.Diagnostics))
	}
	if found.Attribute == nil || found.Attribute.String() != `AttributeName("execute").AttributeName("owned_by_team")` {
		t.Fatalf("the error must be on execute.owned_by_team, got %v", found.Attribute)
	}
	if !strings.Contains(found.Detail, "true") || !strings.Contains(found.Detail, "false") {
		t.Fatalf("the error must name both values: %s", found.Detail)
	}
	// The state stores what Port returned.
	if got := p.keys(c.state)["execute.owned_by_team"]; got != false {
		t.Fatalf("state must store the read-back value false, got %v", got)
	}
}

func TestReviewActionPermissions_ErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   string
	}{
		{"unprocessable", http.StatusUnprocessableEntity, "Invalid action permissions"},
		{"bad request", http.StatusBadRequest, "Invalid action permissions"},
		{"forbidden", http.StatusForbidden, "Creating port_action_permissions (" + testActionPermissionsAction + ")"},
		{"server error", http.StatusInternalServerError, "Creating port_action_permissions (" + testActionPermissionsAction + ")"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newTestActionPermissionsFake(t)
			fake.override = func(r testActionPermissionsRequest, n int) (int, string, map[string]string, bool) {
				if r.Method == http.MethodPatch {
					return tc.status, `{"ok":false,"error":"x","message":"rejected by port"}`, nil, true
				}
				return 0, "", nil, false
			}
			fake.addAction(testActionPermissionsAction, nil)
			p := newTestActionPermissionsProbe(t, fake)
			c := p.core()
			config := p.resource(testActionPermissionsConfig(testActionPermissionsAction, map[string]any{"roles": []string{"Admin"}}, nil))
			applied := c.applyConfig(config)
			if len(testActionPermissionsDiag(applied.Diagnostics, tfprotov6.DiagnosticSeverityError, tc.want)) != 1 {
				t.Fatalf("want one error %q, got %v", tc.want, testActionPermissionsSummaries(applied.Diagnostics))
			}
			if !p.isNull(c.state) {
				t.Fatal("a failed write must leave no state")
			}
		})
	}

	// A missing action is an attribute error on action_identifier.
	fake := newTestActionPermissionsFake(t)
	p := newTestActionPermissionsProbe(t, fake)
	c := p.core()
	config := p.resource(testActionPermissionsConfig("missing-action", map[string]any{"roles": []string{"Admin"}}, nil))
	applied := c.applyConfig(config)
	errs := testActionPermissionsDiag(applied.Diagnostics, tfprotov6.DiagnosticSeverityError, "Action not found")
	if len(errs) != 1 || errs[0].Attribute == nil || !strings.Contains(errs[0].Attribute.String(), "action_identifier") {
		t.Fatalf("want an attribute error on action_identifier, got %v", testActionPermissionsSummaries(applied.Diagnostics))
	}
}
