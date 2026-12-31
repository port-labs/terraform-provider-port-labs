// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The probes drive the real provider server through the plugin protocol, as Terraform does (plan, apply,
// refresh, import, list), against one httptest.Server that answers with recorded responses in order. A request
// the script does not expect fails the test; so does a script that is not used up.

type entityExchange struct {
	method, path string
	status       int    // default 200
	body         string // response body
	trace        string // X-Trace-Id header
	drop         bool   // close the connection without an answer
	truncate     bool   // send a 500 whose body ends early
}

type entityRecorded struct {
	Method, Path, Query, Raw string
}

type entityLog struct {
	mu   sync.Mutex
	reqs []entityRecorded
}

func (l *entityLog) all() []entityRecorded {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]entityRecorded(nil), l.reqs...)
}

// writes returns the requests that change something.
func (l *entityLog) writes() []entityRecorded {
	var out []entityRecorded
	for _, r := range l.all() {
		if r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

func (r entityRecorded) body(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if r.Raw == "" {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(r.Raw))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("request body %q: %v", r.Raw, err)
	}
	return out
}

func (r entityRecorded) canon(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(r.body(t))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func newEntityServer(t *testing.T, exchanges ...entityExchange) (string, *entityLog) {
	t.Helper()
	log := &entityLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		log.mu.Lock()
		i := len(log.reqs)
		log.reqs = append(log.reqs, entityRecorded{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Raw: string(raw)})
		log.mu.Unlock()
		if i >= len(exchanges) {
			t.Errorf("unexpected request %d: %s %s", i, r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusTeapot)
			return
		}
		ex := exchanges[i]
		if r.Method != ex.method || r.URL.EscapedPath() != ex.path {
			t.Errorf("request %d = %s %s, want %s %s", i, r.Method, r.URL.EscapedPath(), ex.method, ex.path)
		}
		switch {
		case ex.drop:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		case ex.truncate:
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_, _ = buf.WriteString("HTTP/1.1 500 Internal Server Error\r\nContent-Length: 90\r\n\r\n{")
				_ = buf.Flush()
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if ex.trace != "" {
			w.Header().Set("X-Trace-Id", ex.trace)
		}
		if ex.status != 0 {
			w.WriteHeader(ex.status)
		}
		_, _ = io.WriteString(w, ex.body)
	}))
	t.Cleanup(func() {
		server.Close()
		if got := len(log.all()); got != len(exchanges) {
			t.Errorf("received %d requests, the script has %d", got, len(exchanges))
		}
	})
	return server.URL, log
}

// entityProto is a Terraform stand-in that speaks the plugin protocol to the provider.
type entityProto struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	resType  tftypes.Object
	dataType tftypes.Object
	listType tftypes.Object
	idType   tftypes.Object
}

type entityState struct {
	val      *tfprotov6.DynamicValue
	private  []byte
	identity *tfprotov6.ResourceIdentityData
}

func newEntityProto(t *testing.T, baseURL string) *entityProto {
	t.Helper()
	// Ambient credentials must not reach the provider under test.
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	t.Setenv("PORT_BASE_URL", "")
	ctx := context.Background()
	server := providerserver.NewProtocol6(framework.New("review")())()
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	identities, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	p := &entityProto{
		t:        t,
		server:   server,
		resType:  schemas.ResourceSchemas["port_entity"].ValueType().(tftypes.Object),
		dataType: schemas.DataSourceSchemas["port_entity"].ValueType().(tftypes.Object),
		listType: schemas.ListResourceSchemas["port_entity"].ValueType().(tftypes.Object),
		idType:   identities.IdentitySchemas["port_entity"].ValueType().(tftypes.Object),
	}
	providerType := schemas.Provider.ValueType().(tftypes.Object)
	values := map[string]tftypes.Value{}
	for name, typ := range providerType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["base_url"] = tftypes.NewValue(tftypes.String, baseURL)
	values["token"] = tftypes.NewValue(tftypes.String, "test-token")
	config, err := tfprotov6.NewDynamicValue(providerType, tftypes.NewValue(providerType, values))
	if err != nil {
		t.Fatal(err)
	}
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &config})
	if err != nil {
		t.Fatal(err)
	}
	p.noErrors(configured.Diagnostics)
	return p
}

func entityDiagText(diags []*tfprotov6.Diagnostic) string {
	var parts []string
	for _, d := range diags {
		parts = append(parts, d.Summary+": "+d.Detail)
	}
	return strings.Join(parts, "\n")
}

func entityHasError(diags []*tfprotov6.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return true
		}
	}
	return false
}

func (p *entityProto) noErrors(diags []*tfprotov6.Diagnostic) {
	p.t.Helper()
	if entityHasError(diags) {
		p.t.Fatalf("unexpected error diagnostics:\n%s", entityDiagText(diags))
	}
}

func (p *entityProto) dyn(typ tftypes.Object, v tftypes.Value) *tfprotov6.DynamicValue {
	p.t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		p.t.Fatal(err)
	}
	return &dv
}

// entityUnknown marks an attribute value as unknown in cfg.
type entityUnknown struct{}

// value converts a Go value to the attribute's tftypes value: nil is null, string, bool, []string (a set).
func (p *entityProto) value(typ tftypes.Type, v any) tftypes.Value {
	switch x := v.(type) {
	case nil:
		return tftypes.NewValue(typ, nil)
	case entityUnknown:
		return tftypes.NewValue(typ, tftypes.UnknownValue)
	case []string:
		elems := make([]tftypes.Value, len(x))
		for i, s := range x {
			elems[i] = tftypes.NewValue(tftypes.String, s)
		}
		return tftypes.NewValue(typ, elems)
	default:
		return tftypes.NewValue(typ, x)
	}
}

// cfg builds a resource configuration: every attribute null except the ones given.
func (p *entityProto) cfg(set map[string]any) tftypes.Value {
	values := map[string]tftypes.Value{}
	for name, typ := range p.resType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	for name, v := range set {
		typ, ok := p.resType.AttributeTypes[name]
		if !ok {
			p.t.Fatalf("no attribute %q", name)
		}
		values[name] = p.value(typ, v)
	}
	return tftypes.NewValue(p.resType, values)
}

func (p *entityProto) fields(dv *tfprotov6.DynamicValue, typ tftypes.Object) map[string]tftypes.Value {
	p.t.Helper()
	if dv == nil {
		return nil
	}
	v, err := dv.Unmarshal(typ)
	if err != nil {
		p.t.Fatal(err)
	}
	if v.IsNull() {
		return nil
	}
	var out map[string]tftypes.Value
	if err := v.As(&out); err != nil {
		p.t.Fatal(err)
	}
	return out
}

// attrs is the resource state as attribute -> text ("<null>" for null).
func (p *entityProto) attrs(dv *tfprotov6.DynamicValue) map[string]string {
	fields := p.fields(dv, p.resType)
	if fields == nil {
		return nil
	}
	out := map[string]string{}
	for name, v := range fields {
		out[name] = entityText(v)
	}
	return out
}

func entityText(v tftypes.Value) string {
	switch {
	case !v.IsKnown():
		return "<unknown>"
	case v.IsNull():
		return "<null>"
	}
	var s string
	if v.As(&s) == nil {
		return s
	}
	var b bool
	if v.As(&b) == nil {
		return map[bool]string{true: "true", false: "false"}[b]
	}
	var set []tftypes.Value
	if v.As(&set) == nil {
		items := make([]string, len(set))
		for i, e := range set {
			items[i] = entityText(e)
		}
		sort.Strings(items)
		return "[" + strings.Join(items, ",") + "]"
	}
	return v.String()
}

// proposed is what Terraform core proposes: the configuration, with an unset Computed attribute taken from
// the prior state, or unknown when there is none.
func (p *entityProto) proposed(prior *entityState, config tftypes.Value) tftypes.Value {
	var configured map[string]tftypes.Value
	if err := config.As(&configured); err != nil {
		p.t.Fatal(err)
	}
	out := map[string]tftypes.Value{}
	for name, v := range configured {
		out[name] = v
	}
	if configured["identifier"].IsNull() {
		out["identifier"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		if prior != nil {
			if fields := p.fields(prior.val, p.resType); fields != nil {
				out["identifier"] = fields["identifier"]
			}
		}
	}
	return tftypes.NewValue(p.resType, out)
}

type entityPlan struct {
	planned  *tfprotov6.DynamicValue
	private  []byte
	identity *tfprotov6.ResourceIdentityData
	replace  []*tftypes.AttributePath
	diags    []*tfprotov6.Diagnostic
}

func (p *entityProto) plan(prior *entityState, config tftypes.Value) entityPlan {
	p.t.Helper()
	req := &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_entity",
		PriorState:       p.dyn(p.resType, tftypes.NewValue(p.resType, nil)),
		ProposedNewState: p.dyn(p.resType, p.proposed(prior, config)),
		Config:           p.dyn(p.resType, config),
	}
	if prior != nil {
		req.PriorState, req.PriorPrivate, req.PriorIdentity = prior.val, prior.private, prior.identity
	}
	resp, err := p.server.PlanResourceChange(context.Background(), req)
	if err != nil {
		p.t.Fatal(err)
	}
	return entityPlan{planned: resp.PlannedState, private: resp.PlannedPrivate, identity: resp.PlannedIdentity, replace: resp.RequiresReplace, diags: resp.Diagnostics}
}

type entityApplied struct {
	state *entityState
	diags []*tfprotov6.Diagnostic
}

func (p *entityProto) applyPlan(prior *entityState, plan entityPlan, config tftypes.Value) entityApplied {
	p.t.Helper()
	req := &tfprotov6.ApplyResourceChangeRequest{
		TypeName:        "port_entity",
		PriorState:      p.dyn(p.resType, tftypes.NewValue(p.resType, nil)),
		PlannedState:    plan.planned,
		Config:          p.dyn(p.resType, config),
		PlannedPrivate:  plan.private,
		PlannedIdentity: plan.identity,
	}
	if prior != nil {
		req.PriorState = prior.val
	}
	resp, err := p.server.ApplyResourceChange(context.Background(), req)
	if err != nil {
		p.t.Fatal(err)
	}
	return entityApplied{state: &entityState{val: resp.NewState, private: resp.Private, identity: resp.NewIdentity}, diags: resp.Diagnostics}
}

// apply plans and applies config on top of prior (nil prior: create) and fails the test on an error.
func (p *entityProto) apply(prior *entityState, config tftypes.Value) *entityState {
	p.t.Helper()
	plan := p.plan(prior, config)
	p.noErrors(plan.diags)
	applied := p.applyPlan(prior, plan, config)
	p.noErrors(applied.diags)
	return applied.state
}

// tryApply is apply for a step that may fail: it returns the plan and the outcome.
func (p *entityProto) tryApply(prior *entityState, config tftypes.Value) (entityPlan, entityApplied) {
	p.t.Helper()
	plan := p.plan(prior, config)
	p.noErrors(plan.diags)
	return plan, p.applyPlan(prior, plan, config)
}

func (p *entityProto) destroy(prior *entityState) []*tfprotov6.Diagnostic {
	p.t.Helper()
	resp, err := p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_entity",
		PriorState:     prior.val,
		PlannedState:   p.dyn(p.resType, tftypes.NewValue(p.resType, nil)),
		Config:         p.dyn(p.resType, tftypes.NewValue(p.resType, nil)),
		PlannedPrivate: prior.private,
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return resp.Diagnostics
}

type entityRefreshed struct {
	state *entityState
	diags []*tfprotov6.Diagnostic
}

func (p *entityProto) refresh(s *entityState) entityRefreshed {
	p.t.Helper()
	resp, err := p.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: "port_entity", CurrentState: s.val, Private: s.private, CurrentIdentity: s.identity,
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return entityRefreshed{state: &entityState{val: resp.NewState, private: resp.Private, identity: resp.NewIdentity}, diags: resp.Diagnostics}
}

func (p *entityProto) mustRefresh(s *entityState) *entityState {
	p.t.Helper()
	r := p.refresh(s)
	p.noErrors(r.diags)
	return r.state
}

// importID imports by "<blueprint>,<identifier>" and refreshes, as terraform import does.
func (p *entityProto) importID(id string) *entityState {
	p.t.Helper()
	resp, err := p.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: "port_entity", ID: id})
	if err != nil {
		p.t.Fatal(err)
	}
	p.noErrors(resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		p.t.Fatalf("imported %d resources", len(resp.ImportedResources))
	}
	r := resp.ImportedResources[0]
	return p.mustRefresh(&entityState{val: r.State, private: r.Private, identity: r.Identity})
}

func (p *entityProto) importIdentity(blueprint, identifier string) *entityState {
	p.t.Helper()
	identity := tftypes.NewValue(p.idType, map[string]tftypes.Value{
		"blueprint":  tftypes.NewValue(tftypes.String, blueprint),
		"identifier": tftypes.NewValue(tftypes.String, identifier),
	})
	resp, err := p.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_entity", Identity: &tfprotov6.ResourceIdentityData{IdentityData: p.dyn(p.idType, identity)},
	})
	if err != nil {
		p.t.Fatal(err)
	}
	p.noErrors(resp.Diagnostics)
	r := resp.ImportedResources[0]
	return p.mustRefresh(&entityState{val: r.State, private: r.Private, identity: r.Identity})
}

// identityOf decodes an identity into blueprint and identifier ("" when absent).
func (p *entityProto) identityOf(id *tfprotov6.ResourceIdentityData) (string, string) {
	p.t.Helper()
	if id == nil || id.IdentityData == nil {
		return "", ""
	}
	v, err := id.IdentityData.Unmarshal(p.idType)
	if err != nil || v.IsNull() {
		return "", ""
	}
	var fields map[string]tftypes.Value
	if err := v.As(&fields); err != nil {
		p.t.Fatal(err)
	}
	return entityText(fields["blueprint"]), entityText(fields["identifier"])
}

// emptyPlan reports whether planning config on top of s changes nothing.
func (p *entityProto) emptyPlan(s *entityState, config tftypes.Value) (bool, entityPlan) {
	p.t.Helper()
	plan := p.plan(s, config)
	p.noErrors(plan.diags)
	before, after := p.attrs(s.val), p.attrs(plan.planned)
	for k, v := range before {
		if after[k] != v {
			return false, plan
		}
	}
	return len(plan.replace) == 0, plan
}

const (
	entityTestCollection = "/v1/blueprints/bp/entities"
	entityTestItem       = "/v1/blueprints/bp/entities/item"
)

func entityResp(entity string) string { return `{"ok":true,"entity":` + entity + "}" }

func entityEqualAttrs(t *testing.T, label string, a, b map[string]string) {
	t.Helper()
	for k := range a {
		if a[k] != b[k] {
			t.Errorf("%s: attribute %s = %q, want %q", label, k, b[k], a[k])
		}
	}
}

func TestReviewEntity_CreateReadParity(t *testing.T) {
	const full = `{"identifier":"item","title":"T","icon":"I","team":["a","b"],"properties":{"count":12,"name":"n","unset":null},"relations":{"owner":"o1","deps":["d1","d2"],"empty":null}}`
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(full)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(full)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(full)})
	p := newEntityProto(t, url)
	config := p.cfg(map[string]any{
		"blueprint": "bp", "identifier": "item", "title": "T", "icon": "I", "teams": []string{"a", "b"},
		"properties": `{"count":12,"name":"n"}`, "relations": `{"deps":["d1","d2"],"owner":"o1"}`,
	})
	created := p.apply(nil, config)
	read := p.mustRefresh(created)
	imported := p.importID("bp,item")

	want := p.attrs(created.val)
	if want["properties"] != `{"count":12,"name":"n"}` || want["teams"] != "[a,b]" {
		t.Fatalf("created state = %v", want)
	}
	entityEqualAttrs(t, "read", want, p.attrs(read.val))
	entityEqualAttrs(t, "import", want, p.attrs(imported.val))
	if bp, id := p.identityOf(created.identity); bp != "bp" || id != "item" {
		t.Errorf("identity after create = %s,%s", bp, id)
	}
}

func TestReviewEntity_EmptyServerValues(t *testing.T) {
	const object = `{"identifier":"item","title":"","icon":"","team":[],"properties":{"a":null,"b":[],"c":{}},"relations":{"r":null,"s":[],"t":{}}}`
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(object)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(object)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(object)})
	p := newEntityProto(t, url)
	created := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp"}))
	read := p.mustRefresh(created)
	imported := p.importID("bp,item")
	for name, s := range map[string]*entityState{"create": created, "read": read, "import": imported} {
		got := p.attrs(s.val)
		for _, attr := range []string{"title", "icon", "teams", "properties", "relations"} {
			if got[attr] != "<null>" {
				t.Errorf("%s: %s = %q, want null", name, attr, got[attr])
			}
		}
		if got["identifier"] != "item" {
			t.Errorf("%s: identifier = %q", name, got["identifier"])
		}
	}
}

func TestReviewEntity_VolatileValues(t *testing.T) {
	const create = `{"identifier":"item","title":"Port title","team":["first"],"properties":{"server":"x"}}`
	const get = `{"identifier":"item","title":"Port title","team":["second"],"properties":{"server":"y"},"relations":{"r":"z"}}`
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(create)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(get)})
	p := newEntityProto(t, url)
	config := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item"})
	plan := p.plan(nil, config)
	p.noErrors(plan.diags)
	for _, attr := range []string{"title", "teams", "properties", "relations"} {
		if got := p.attrs(plan.planned)[attr]; got != "<null>" {
			t.Errorf("the plan promises %s = %q", attr, got)
		}
	}
	created := p.applyPlan(nil, plan, config)
	p.noErrors(created.diags)
	read := p.mustRefresh(created.state)
	for name, s := range map[string]*entityState{"create": created.state, "read": read} {
		got := p.attrs(s.val)
		for _, attr := range []string{"title", "teams", "properties", "relations"} {
			if got[attr] != "<null>" {
				t.Errorf("%s: %s = %q, want null", name, attr, got[attr])
			}
		}
	}
	if empty, _ := p.emptyPlan(read, config); !empty {
		t.Error("a refreshed server value produced a plan change")
	}
}

func TestReviewEntity_NotFound(t *testing.T) {
	const object = `{"identifier":"item","title":"T"}`
	url, log := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(object)},
		entityExchange{method: "GET", path: entityTestItem, status: 404, body: `{"ok":false,"error":"not_found","message":"gone"}`},
		entityExchange{method: "DELETE", path: entityTestItem, status: 404, body: `{"ok":false,"error":"not_found"}`})
	p := newEntityProto(t, url)
	created := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T"}))

	read := p.refresh(created)
	p.noErrors(read.diags)
	if p.attrs(read.state.val) != nil {
		t.Errorf("state after a 404 = %v, want removed", p.attrs(read.state.val))
	}
	if len(read.diags) == 0 || read.diags[0].Severity != tfprotov6.DiagnosticSeverityWarning || !strings.Contains(read.diags[0].Detail, "item") {
		t.Errorf("a 404 must warn naming the entity: %v", entityDiagText(read.diags))
	}
	if bp, id := p.identityOf(read.state.identity); bp != "bp" || id != "item" {
		t.Errorf("identity after a 404 = %q,%q, want the prior identity", bp, id)
	}

	if diags := p.destroy(created); entityHasError(diags) {
		t.Errorf("Delete on 404 failed: %s", entityDiagText(diags))
	}
	if q := log.all()[2].Query; !strings.Contains(q, "delete_dependents=false") {
		t.Errorf("DELETE query = %q, want delete_dependents=false", q)
	}
}

func TestReviewEntity_WriteBody(t *testing.T) {
	const created = `{"identifier":"item","title":"T","icon":"I","team":["a","b"],"properties":{"x":1,"k":"v"},"relations":{"r":"e1"}}`
	const updated = `{"identifier":"item","title":"T","icon":"I","team":["a","b"],"properties":{"x":1,"k":"v2","foreign":"f"},"relations":{"r":"e1"}}`
	const cleared = `{"identifier":"item","properties":{"k":"v2","foreign":"f"},"relations":{"r":"e1"}}`
	url, log := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(created)},
		entityExchange{method: "PATCH", path: entityTestItem, body: entityResp(updated)},
		entityExchange{method: "PATCH", path: entityTestItem, body: entityResp(cleared)})
	p := newEntityProto(t, url)
	base := map[string]any{"blueprint": "bp", "identifier": "item", "title": "T", "icon": "I", "teams": []string{"b", "a"},
		"properties": `{"k":"v","x":1}`, "relations": `{"r":"e1"}`}
	s1 := p.apply(nil, p.cfg(base))

	next := map[string]any{}
	for k, v := range base {
		next[k] = v
	}
	next["properties"] = `{"k":"v2","x":1}`
	s2 := p.apply(s1, p.cfg(next))

	delete(next, "title")
	delete(next, "icon")
	delete(next, "teams")
	next["properties"] = `{"k":"v2"}`
	p.apply(s2, p.cfg(next))

	reqs := log.all()
	post := reqs[0]
	if !strings.Contains(post.Query, "upsert=false") || strings.Contains(post.Query, "upsert=true") || strings.Contains(post.Query, "merge") {
		t.Errorf("POST query = %q", post.Query)
	}
	if got, want := post.canon(t), `{"icon":"I","identifier":"item","properties":{"k":"v","x":1},"relations":{"r":"e1"},"team":["a","b"],"title":"T"}`; got != want {
		t.Errorf("POST body = %s, want %s", got, want)
	}
	if got, want := reqs[1].canon(t), `{"properties":{"k":"v2"}}`; got != want {
		t.Errorf("first PATCH body = %s, want %s", got, want)
	}
	if got, want := reqs[2].canon(t), `{"icon":null,"properties":{"x":null},"team":[],"title":null}`; got != want {
		t.Errorf("second PATCH body = %s, want %s", got, want)
	}
	for _, r := range reqs {
		if r.Method == http.MethodPut || strings.Contains(r.Raw, "foreign") {
			t.Errorf("forbidden request %s %s %s", r.Method, r.Path, r.Raw)
		}
	}
	if reqs[1].Method != "PATCH" || len(reqs) != 3 {
		t.Errorf("an update must be one PATCH with no read before it: %v", reqs)
	}
}

func TestReviewEntity_MinimalConfig(t *testing.T) {
	const object = `{"identifier":"item"}`
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(object)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(object)})
	p := newEntityProto(t, url)
	ctx := context.Background()

	config := p.cfg(map[string]any{"blueprint": "bp"})
	validated, err := p.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_entity", Config: p.dyn(p.resType, config)})
	if err != nil {
		t.Fatal(err)
	}
	p.noErrors(validated.Diagnostics)
	plan := p.plan(nil, config)
	p.noErrors(plan.diags)
	if got := p.attrs(plan.planned)["identifier"]; got != "<unknown>" {
		t.Errorf("planned identifier = %q, want unknown", got)
	}
	applied := p.applyPlan(nil, plan, config)
	p.noErrors(applied.diags)
	if got := p.attrs(applied.state.val)["identifier"]; got != "item" {
		t.Errorf("identifier after create = %q", got)
	}

	values := map[string]tftypes.Value{}
	for name, typ := range p.dataType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["blueprint"] = tftypes.NewValue(tftypes.String, "bp")
	values["identifier"] = tftypes.NewValue(tftypes.String, "item")
	dsConfig := p.dyn(p.dataType, tftypes.NewValue(p.dataType, values))
	dsValidated, err := p.server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_entity", Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	p.noErrors(dsValidated.Diagnostics)
	dsRead, err := p.server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: "port_entity", Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	p.noErrors(dsRead.Diagnostics)
	if got := entityText(p.fields(dsRead.State, p.dataType)["identifier"]); got != "item" {
		t.Errorf("data source identifier = %q", got)
	}
}

func TestReviewEntity_ImportOwnership(t *testing.T) {
	const imported = `{"identifier":"item","title":"Port title","team":["t"],"properties":{"a":1,"b":2},"relations":{}}`
	const patched = `{"identifier":"item","title":"Port title","team":["t"],"properties":{"a":2,"b":2},"relations":{}}`
	const later = `{"identifier":"item","title":"Port title","team":["t"],"properties":{"a":2,"b":2,"c":3},"relations":{}}`
	url, log := newEntityServer(t,
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(imported)},
		entityExchange{method: "PATCH", path: entityTestItem, body: entityResp(patched)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(later)})
	p := newEntityProto(t, url)
	s0 := p.importID("bp,item")
	got := p.attrs(s0.val)
	if got["title"] != "Port title" || got["teams"] != "[t]" || got["properties"] != `{"a":1,"b":2}` {
		t.Fatalf("import stores every value Port holds: %v", got)
	}

	config := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "properties": `{"a":2}`})
	s1 := p.apply(s0, config)
	for _, attr := range []string{"title", "teams"} {
		if got := p.attrs(s1.val)[attr]; got != "<null>" {
			t.Errorf("state after apply keeps unconfigured %s = %q", attr, got)
		}
	}
	if got := p.attrs(s1.val)["properties"]; got != `{"a":2}` {
		t.Errorf("state after apply has properties %q, want only the configured key", got)
	}
	writes := log.writes()
	if len(writes) != 1 || writes[0].canon(t) != `{"properties":{"a":2}}` {
		t.Fatalf("the apply must send exactly {properties:{a:2}}, got %v", writes)
	}
	for _, w := range writes {
		if strings.Contains(w.Raw, `"b"`) || strings.Contains(w.Raw, "title") || strings.Contains(w.Raw, "team") {
			t.Errorf("a request names an unconfigured key: %s", w.Raw)
		}
	}

	s2 := p.mustRefresh(s1)
	if got := p.attrs(s2.val)["properties"]; got != `{"a":2}` {
		t.Errorf("a key another tool added entered state: %q", got)
	}
	if empty, _ := p.emptyPlan(s2, config); !empty {
		t.Error("the second plan is not empty")
	}
}

func TestReviewEntity_ImportUnconfiguredTeams(t *testing.T) {
	const object = `{"identifier":"item","team":["assigned"]}`
	url, log := newEntityServer(t, entityExchange{method: "GET", path: entityTestItem, body: entityResp(object)})
	p := newEntityProto(t, url)
	s0 := p.importID("bp,item")
	if got := p.attrs(s0.val)["teams"]; got != "[assigned]" {
		t.Fatalf("imported teams = %q", got)
	}
	config := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item"})
	plan := p.plan(s0, config)
	p.noErrors(plan.diags)
	if got := p.attrs(plan.planned)["teams"]; got != "<null>" {
		t.Errorf("planned teams = %q, want null", got)
	}
	applied := p.applyPlan(s0, plan, config)
	p.noErrors(applied.diags)
	if got := p.attrs(applied.state.val)["teams"]; got != "<null>" {
		t.Errorf("teams after apply = %q, want null", got)
	}
	if w := log.writes(); len(w) != 0 {
		t.Errorf("the apply sent %v, want no write", w)
	}
}

func TestReviewEntity_ImportNoOpThenForeignKey(t *testing.T) {
	const first = `{"identifier":"item","properties":{"a":1}}`
	const withB = `{"identifier":"item","properties":{"a":1,"b":2}}`
	const withC = `{"identifier":"item","properties":{"a":1,"b":2,"c":3}}`
	url, log := newEntityServer(t,
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(first)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(withB)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(withC)})
	p := newEntityProto(t, url)
	config := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "properties": `{"a":1}`})

	s0 := p.importID("bp,item")
	if empty, _ := p.emptyPlan(s0, config); !empty {
		t.Fatal("an imported entity that equals the configuration must plan nothing")
	}
	s1 := p.mustRefresh(s0) // another tool added key b; nothing was applied, so nothing is owned yet
	plan := p.plan(s1, config)
	p.noErrors(plan.diags)
	if got := p.attrs(plan.planned)["properties"]; got != `{"a":1}` {
		t.Fatalf("planned properties = %q, want the removal of b to show", got)
	}
	applied := p.applyPlan(s1, plan, config)
	p.noErrors(applied.diags)
	if w := log.writes(); len(w) != 0 {
		t.Fatalf("the apply must not write for a key it never owned: %v", w)
	}
	if got := p.attrs(applied.state.val)["properties"]; got != `{"a":1}` {
		t.Errorf("state after apply = %q", got)
	}
	s2 := p.mustRefresh(applied.state) // another tool added key c; ownership is recorded now
	if got := p.attrs(s2.val)["properties"]; got != `{"a":1}` {
		t.Errorf("a later foreign key entered state: %q", got)
	}
}

func entityFailingCreateServer(t *testing.T, post entityExchange, entityExists bool) (string, *entityLog) {
	t.Helper()
	log := &entityLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		log.mu.Lock()
		log.reqs = append(log.reqs, entityRecorded{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Raw: string(raw)})
		log.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && post.drop:
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
		case r.Method == http.MethodPost && post.truncate:
			conn, buf, _ := w.(http.Hijacker).Hijack()
			_, _ = buf.WriteString("HTTP/1.1 500 Internal Server Error\r\nContent-Length: 90\r\n\r\n{")
			_ = buf.Flush()
			_ = conn.Close()
		case r.Method == http.MethodPost:
			w.WriteHeader(post.status)
			_, _ = io.WriteString(w, post.body)
		case r.Method == http.MethodGet && entityExists:
			_, _ = io.WriteString(w, entityResp(`{"identifier":"item","title":"someone else's"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, log
}

func TestReviewEntity_CreateAmbiguous(t *testing.T) {
	for _, tc := range []struct {
		name string
		post entityExchange
	}{
		{"500", entityExchange{status: 500, body: `{"message":"boom"}`}},
		{"502", entityExchange{status: 502, body: "bad gateway"}},
		{"transport error", entityExchange{drop: true}},
		{"unreadable 500 body", entityExchange{truncate: true}},
	} {
		for _, exists := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, entity exists=%t", tc.name, exists), func(t *testing.T) {
				url, log := entityFailingCreateServer(t, tc.post, exists)
				p := newEntityProto(t, url)
				config := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T"})
				_, applied := p.tryApply(nil, config)
				if !entityHasError(applied.diags) {
					t.Fatal("the create succeeded")
				}
				text := entityDiagText(applied.diags)
				if !strings.Contains(text, "may have been created") || !strings.Contains(text, "terraform import") {
					t.Errorf("the error must say the entity may exist and how to import it: %s", text)
				}
				if p.attrs(applied.state.val) != nil {
					t.Errorf("state = %v, want none", p.attrs(applied.state.val))
				}
				reqs := log.all()
				if len(reqs) != 1 || reqs[0].Method != http.MethodPost {
					t.Errorf("requests = %v, want one POST: no replay, no read-back, no cleanup", reqs)
				}
			})
		}
	}
}

func TestReviewEntity_CreateConflict(t *testing.T) {
	url, log := newEntityServer(t, entityExchange{method: "POST", path: entityTestCollection, status: 409, body: `{"ok":false,"error":"already_exists","message":"entity exists"}`})
	p := newEntityProto(t, url)
	_, applied := p.tryApply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item"}))
	text := entityDiagText(applied.diags)
	if !entityHasError(applied.diags) || !strings.Contains(text, "terraform import") || !strings.Contains(text, "bp,item") {
		t.Errorf("a conflict must name the import command and ID: %s", text)
	}
	if p.attrs(applied.state.val) != nil {
		t.Errorf("state = %v, want none", p.attrs(applied.state.val))
	}
	if reqs := log.all(); len(reqs) != 1 || !strings.Contains(reqs[0].Query, "upsert=false") {
		t.Errorf("requests = %v, want one POST with upsert=false", reqs)
	}
}

// TestReviewEntity_CreateNotFound: a 404 on create names the object Port says is missing; only a 404 about the
// configured blueprint is reported as "Blueprint not found" on the blueprint attribute.
func TestReviewEntity_CreateNotFound(t *testing.T) {
	for _, tc := range []struct {
		name, body, summary, attr string
		contains                  []string
	}{
		{"team", `{"ok":false,"message":"Entity with identifier \"x\" does not exist in the blueprint \"_team\""}`, "Team not found", `AttributeName("teams")`, []string{"_team", "x", "trace-404"}},
		{"relation target", `{"ok":false,"message":"Entity with identifier \"svc\" does not exist in the blueprint \"service\""}`, `Entity "svc" not found in blueprint "service"`, "", []string{"service", "svc", "trace-404"}},
		{"blueprint", `{"ok":false,"message":"Blueprint with identifier \"bp\" does not exist"}`, "Blueprint not found", `AttributeName("blueprint")`, []string{"bp", "trace-404"}},
		{"unnamed", `{"ok":false,"message":"not found"}`, "Creating port_entity: Port answered not found", "", []string{"not found", "trace-404"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, log := newEntityServer(t, entityExchange{method: "POST", path: entityTestCollection, status: 404, trace: "trace-404", body: tc.body})
			p := newEntityProto(t, url)
			_, applied := p.tryApply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item"}))
			if !entityHasError(applied.diags) || len(applied.diags) != 1 {
				t.Fatalf("diagnostics = %s", entityDiagText(applied.diags))
			}
			d := applied.diags[0]
			if d.Summary != tc.summary {
				t.Errorf("summary = %q, want %q", d.Summary, tc.summary)
			}
			got := ""
			if d.Attribute != nil {
				got = d.Attribute.String()
			}
			if got != tc.attr {
				t.Errorf("attribute = %q, want %q", got, tc.attr)
			}
			for _, want := range tc.contains {
				if !strings.Contains(d.Detail, want) {
					t.Errorf("detail %q lacks %q", d.Detail, want)
				}
			}
			if tc.name != "blueprint" && strings.Contains(d.Summary, "Blueprint not found") {
				t.Errorf("a 404 that is not about the blueprint was reported as a missing blueprint: %s", d.Summary)
			}
			if p.attrs(applied.state.val) != nil {
				t.Errorf("state = %v, want none", p.attrs(applied.state.val))
			}
			if reqs := log.all(); len(reqs) != 1 {
				t.Errorf("requests = %v, want one POST", reqs)
			}
		})
	}
}

func TestReviewEntity_CreateResponseMissingIdentifier(t *testing.T) {
	config := func(p *entityProto, id any) tftypes.Value {
		return p.cfg(map[string]any{"blueprint": "bp", "identifier": id, "title": "T"})
	}
	t.Run("read-back succeeds", func(t *testing.T) {
		url, log := newEntityServer(t,
			entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp("{}")},
			entityExchange{method: "GET", path: entityTestItem, body: entityResp(`{"identifier":"item","title":"T"}`)})
		p := newEntityProto(t, url)
		state := p.apply(nil, config(p, "item"))
		if got := p.attrs(state.val); got["identifier"] != "item" || got["title"] != "T" {
			t.Errorf("state = %v", got)
		}
		if len(log.all()) != 2 {
			t.Errorf("requests = %v, want the POST and one GET", log.all())
		}
	})
	t.Run("read-back fails", func(t *testing.T) {
		url, _ := newEntityServer(t,
			entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp("{}")},
			entityExchange{method: "GET", path: entityTestItem, status: 404, body: `{"ok":false}`})
		p := newEntityProto(t, url)
		_, applied := p.tryApply(nil, config(p, "item"))
		if !entityHasError(applied.diags) {
			t.Fatal("expected an error")
		}
		got := p.attrs(applied.state.val)
		if got == nil || got["blueprint"] != "bp" || got["identifier"] != "item" || got["title"] != "<null>" {
			t.Errorf("the accepted entity must stay tracked with its keys only, got %v", got)
		}
		if bp, id := p.identityOf(applied.state.identity); bp != "bp" || id != "item" {
			t.Errorf("identity = %q,%q", bp, id)
		}
	})
	t.Run("identifier not configured", func(t *testing.T) {
		url, log := newEntityServer(t, entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp("{}")})
		p := newEntityProto(t, url)
		_, applied := p.tryApply(nil, config(p, nil))
		if !entityHasError(applied.diags) || !strings.Contains(entityDiagText(applied.diags), "not tracked") {
			t.Errorf("diagnostics = %s", entityDiagText(applied.diags))
		}
		if p.attrs(applied.state.val) != nil || len(log.all()) != 1 {
			t.Errorf("state = %v, requests = %v", p.attrs(applied.state.val), log.all())
		}
	})
}

func TestReviewEntity_AmbiguousPatchOwnership(t *testing.T) {
	const one = `{"identifier":"item","properties":{"a":1}}`
	const two = `{"identifier":"item","properties":{"a":1,"n":2}}`
	url, log := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(one)},
		entityExchange{method: "PATCH", path: entityTestItem, status: 500, body: `{"message":"boom"}`},
		entityExchange{method: "PATCH", path: entityTestItem, status: 500, body: `{"message":"boom"}`},
		entityExchange{method: "PATCH", path: entityTestItem, status: 500, body: `{"message":"boom"}`},
		entityExchange{method: "PATCH", path: entityTestItem, status: 200, body: entityResp(two)},
		entityExchange{method: "PATCH", path: entityTestItem, status: 422, body: `{"ok":false,"message":"bad"}`})
	p := newEntityProto(t, url)
	s0 := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "properties": `{"a":1}`}))
	add := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "properties": `{"a":1,"n":2}`})

	_, failed := p.tryApply(s0, add)
	if !entityHasError(failed.diags) {
		t.Fatal("expected the PATCH to fail")
	}
	if got := p.attrs(failed.state.val)["properties"]; got != `{"a":1}` {
		t.Errorf("state after an ambiguous PATCH = %q, want the prior state, never the plan", got)
	}
	if len(failed.state.private) == 0 {
		t.Error("the ownership record must be kept")
	}
	retried := p.apply(failed.state, add)
	if got := p.attrs(retried.val)["properties"]; got != `{"a":1,"n":2}` {
		t.Errorf("state after the retry = %q", got)
	}
	reqs := log.all()
	if got := reqs[4].canon(t); got != `{"properties":{"n":2}}` {
		t.Errorf("the retry sent %s, want only the key it did not confirm", got)
	}

	// A rejected PATCH (4xx) changes neither state nor ownership.
	change := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "properties": `{"a":1,"n":3}`})
	_, rejected := p.tryApply(retried, change)
	if !entityHasError(rejected.diags) {
		t.Fatal("expected a 422")
	}
	if got := p.attrs(rejected.state.val)["properties"]; got != `{"a":1,"n":2}` {
		t.Errorf("state after a 422 = %q", got)
	}
	if !bytes.Equal(rejected.state.private, retried.private) {
		t.Errorf("a 422 changed the ownership record: %q -> %q", retried.private, rejected.state.private)
	}
}

func TestReviewEntity_WriteErrorAttribution(t *testing.T) {
	const object = `{"identifier":"item","title":"T","properties":{"a":1}}`
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(object)},
		entityExchange{method: "PATCH", path: entityTestItem, status: 422, body: `{"ok":false,"message":"a is not a number"}`},
		entityExchange{method: "PATCH", path: entityTestItem, status: 422, body: `{"ok":false,"message":"rejected"}`},
		entityExchange{method: "PATCH", path: entityTestItem, status: 403, trace: "trace-403", body: `{"ok":false,"message":"forbidden"}`})
	p := newEntityProto(t, url)
	base := map[string]any{"blueprint": "bp", "identifier": "item", "title": "T", "properties": `{"a":1}`}
	s0 := p.apply(nil, p.cfg(base))
	with := func(title, props string) tftypes.Value {
		return p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": title, "properties": props})
	}

	_, onlyProps := p.tryApply(s0, with("T", `{"a":"x"}`))
	if len(onlyProps.diags) != 1 || onlyProps.diags[0].Attribute == nil || onlyProps.diags[0].Attribute.String() != `AttributeName("properties")` {
		t.Errorf("a 422 on one changed attribute must point at it: %v", entityDiagText(onlyProps.diags))
	}
	_, both := p.tryApply(s0, with("New", `{"title":"x"}`))
	if len(both.diags) != 1 || both.diags[0].Attribute != nil || !strings.Contains(both.diags[0].Detail, "title, properties") {
		t.Errorf("a 422 on two changed attributes must list both without a path: %+v", both.diags)
	}
	_, forbidden := p.tryApply(s0, with("T", `{"a":2}`))
	if text := entityDiagText(forbidden.diags); !strings.Contains(text, "trace-403") || forbidden.diags[0].Attribute != nil {
		t.Errorf("a 403 must be a general error with the trace id: %s", text)
	}
}

func TestReviewEntity_OwnedTitleAbsent(t *testing.T) {
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(`{"identifier":"item","title":"T"}`)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(`{"identifier":"item"}`)})
	p := newEntityProto(t, url)
	config := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T"})
	created := p.apply(nil, config)
	read := p.mustRefresh(created)
	if got := p.attrs(read.val)["title"]; got != "<null>" {
		t.Errorf("an owned title Port no longer has = %q, want null (drift)", got)
	}
	if empty, _ := p.emptyPlan(read, config); empty {
		t.Error("the removed title must show as a plan change")
	}
}

// entityListRun runs the list resource through the protocol and returns its results.
func (p *entityProto) listRun(include bool, stopAfter int) []tfprotov6.ListResourceResult {
	p.t.Helper()
	lister, ok := p.server.(interface {
		ListResource(context.Context, *tfprotov6.ListResourceRequest) (*tfprotov6.ListResourceServerStream, error)
	})
	if !ok {
		p.t.Fatal("the provider server has no list resource support")
	}
	values := map[string]tftypes.Value{}
	for name, typ := range p.listType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["blueprint"] = tftypes.NewValue(tftypes.String, "bp")
	stream, err := lister.ListResource(context.Background(), &tfprotov6.ListResourceRequest{
		TypeName: "port_entity", Config: p.dyn(p.listType, tftypes.NewValue(p.listType, values)), IncludeResource: include,
	})
	if err != nil {
		p.t.Fatal(err)
	}
	var out []tfprotov6.ListResourceResult
	for r := range stream.Results {
		out = append(out, r)
		if stopAfter > 0 && len(out) >= stopAfter {
			break
		}
	}
	return out
}

func (p *entityProto) dataRead(identifier string) (map[string]string, []*tfprotov6.Diagnostic) {
	p.t.Helper()
	values := map[string]tftypes.Value{}
	for name, typ := range p.dataType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["blueprint"] = tftypes.NewValue(tftypes.String, "bp")
	values["identifier"] = tftypes.NewValue(tftypes.String, identifier)
	resp, err := p.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_entity", Config: p.dyn(p.dataType, tftypes.NewValue(p.dataType, values)),
	})
	if err != nil {
		p.t.Fatal(err)
	}
	fields := p.fields(resp.State, p.dataType)
	if fields == nil || entityHasError(resp.Diagnostics) {
		return nil, resp.Diagnostics
	}
	out := map[string]string{}
	for k, v := range fields {
		out[k] = entityText(v)
	}
	return out, resp.Diagnostics
}

func TestReviewEntity_ReadOnlyEmptyValues(t *testing.T) {
	const object = `{"identifier":"item","title":"T","team":[],"properties":{"tags":[],"meta":{},"x":null,"n":1},"relations":{"r":null,"s":[]}}`
	url, _ := newEntityServer(t,
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(object)},
		entityExchange{method: "GET", path: entityTestCollection, body: `{"ok":true,"entities":[` + object + `]}`})
	p := newEntityProto(t, url)
	ds, diags := p.dataRead("item")
	p.noErrors(diags)
	if ds["properties"] != `{"meta":{},"n":1,"tags":[]}` || ds["relations"] != `{"s":[]}` || ds["teams"] != "<null>" {
		t.Errorf("data source = %v", ds)
	}
	results := p.listRun(true, 0)
	if len(results) != 1 || results[0].Resource == nil {
		t.Fatalf("list results = %+v", results)
	}
	// The list item's resource projection is the import form: it leaves empty values out.
	item := p.attrs(results[0].Resource)
	if item["properties"] != `{"n":1}` || item["identifier"] != "item" || item["title"] != "T" {
		t.Errorf("list item = %v", item)
	}
}

func TestReviewEntity_DataSourceErrors(t *testing.T) {
	url, _ := newEntityServer(t,
		entityExchange{method: "GET", path: entityTestItem, status: 404, body: `{"ok":false,"message":"no such entity"}`},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(`{"identifier":"other"}`)})
	p := newEntityProto(t, url)
	if _, diags := p.dataRead("item"); !entityHasError(diags) || !strings.Contains(entityDiagText(diags), "not found") {
		t.Errorf("a 404 must be a not-found error: %s", entityDiagText(diags))
	}
	if _, diags := p.dataRead("item"); !entityHasError(diags) || !strings.Contains(entityDiagText(diags), "exactly one") {
		t.Errorf("a different entity must be an error: %s", entityDiagText(diags))
	}
}

func TestReviewEntity_ListBehaviour(t *testing.T) {
	const items = `[{"identifier":"a","title":"Alpha","properties":{"n":1}},{"identifier":"b"},{"identifier":"c","title":""}]`
	listed := func(body string) entityExchange {
		return entityExchange{method: "GET", path: entityTestCollection, body: `{"ok":true,"entities":` + body + "}"}
	}
	t.Run("identity and display name only", func(t *testing.T) {
		url, _ := newEntityServer(t, listed(items))
		p := newEntityProto(t, url)
		results := p.listRun(false, 0)
		var names []string
		for _, r := range results {
			p.noErrors(r.Diagnostics)
			if r.Resource != nil {
				t.Errorf("IncludeResource=false must not build a resource: %+v", r)
			}
			names = append(names, r.DisplayName)
			if bp, _ := p.identityOf(r.Identity); bp != "bp" {
				t.Errorf("result without identity: %+v", r)
			}
		}
		if strings.Join(names, ",") != "Alpha,b,c" {
			t.Errorf("display names = %v, want the title, else the identifier", names)
		}
	})
	t.Run("include resource", func(t *testing.T) {
		url, _ := newEntityServer(t, listed(items))
		p := newEntityProto(t, url)
		results := p.listRun(true, 0)
		if len(results) != 3 || results[0].Resource == nil {
			t.Fatalf("results = %+v", results)
		}
		first := p.attrs(results[0].Resource)
		if first["title"] != "Alpha" || first["properties"] != `{"n":1}` || first["run_id"] != "<null>" || first["create_missing_related_entities"] != "<null>" {
			t.Errorf("resource = %v", first)
		}
	})
	t.Run("null item is skipped with a warning", func(t *testing.T) {
		url, _ := newEntityServer(t, listed(`[{"identifier":"a"},null,{"identifier":"c"}]`))
		p := newEntityProto(t, url)
		results := p.listRun(false, 0)
		var named, warned int
		for _, r := range results {
			p.noErrors(r.Diagnostics)
			if r.DisplayName != "" {
				named++
			}
			if len(r.Diagnostics) > 0 {
				warned++
			}
		}
		if named != 2 || warned != 1 {
			t.Errorf("named=%d warned=%d, want 2 results and 1 warning", named, warned)
		}
	})
	t.Run("stops when the consumer stops", func(t *testing.T) {
		url, log := newEntityServer(t, listed(items))
		p := newEntityProto(t, url)
		if results := p.listRun(true, 1); len(results) != 1 {
			t.Errorf("results = %d, want 1", len(results))
		}
		if len(log.all()) != 1 {
			t.Errorf("requests = %v, want the single list call", log.all())
		}
	})
	t.Run("blueprint not found", func(t *testing.T) {
		url, _ := newEntityServer(t, entityExchange{method: "GET", path: entityTestCollection, status: 404, body: `{"ok":false}`})
		p := newEntityProto(t, url)
		results := p.listRun(false, 0)
		if len(results) != 1 || !entityHasError(results[0].Diagnostics) {
			t.Errorf("results = %+v, want one error", results)
		}
	})
}

func TestReviewEntity_ProviderOnlyChange(t *testing.T) {
	url, log := newEntityServer(t, entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(`{"identifier":"item","title":"T"}`)})
	p := newEntityProto(t, url)
	s0 := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T"}))
	s1 := p.apply(s0, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T", "run_id": "run-1"}))
	s2 := p.apply(s1, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T", "run_id": "run-1", "create_missing_related_entities": true}))
	got := p.attrs(s2.val)
	if got["run_id"] != "run-1" || got["create_missing_related_entities"] != "true" || got["title"] != "T" {
		t.Errorf("state = %v", got)
	}
	if n := len(log.all()); n != 1 {
		t.Errorf("requests = %v, want only the create", log.all())
	}
}

func TestReviewEntity_SemanticNoDiff(t *testing.T) {
	const object = `{"identifier":"item","properties":{"a":[1],"b":1},"relations":{"deps":["e2","e1"]}}`
	url, log := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(object)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(object)})
	p := newEntityProto(t, url)
	config := p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "properties": `{"b":1.0,"a":[1]}`, "relations": `{"deps":["e1","e2"]}`})
	created := p.apply(nil, config)
	read := p.mustRefresh(created)
	empty, plan := p.emptyPlan(read, config)
	if !empty {
		t.Errorf("key order, 1.0 versus 1 or a reordered relation list produced a change: state %v planned %v", p.attrs(read.val), p.attrs(plan.planned))
	}
	// Even when a plan is made, nothing is sent for equal values.
	applied := p.applyPlan(read, plan, config)
	p.noErrors(applied.diags)
	if w := log.writes(); len(w) != 1 {
		t.Errorf("writes = %v, want only the create", w)
	}
}
