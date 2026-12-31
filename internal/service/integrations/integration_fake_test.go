// SPDX-License-Identifier: MPL-2.0

package integrations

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
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const testIntegrationType = "port_integration"

// testIntegrationRequest is one request the fake Port received.
type testIntegrationRequest struct {
	Method string
	Path   string // escaped
	Query  string
	Body   string
}

// testIntegrationFake is a stateful fake of the integration routes. It answers from the recorded shapes of the plan
// (success envelope {ok, integration}, statusInfo.integrationStatus.status) and fails the test on a route it does not
// know. A PATCH replaces the top-level config and spec with the objects it names (observed for config, G6; result
// (i) for spec, D27); every other attribute it names is set, null removes it.
type testIntegrationFake struct {
	t        *testing.T
	mu       sync.Mutex
	items    map[string]map[string]any
	requests []testIntegrationRequest
	counts   map[string]int

	createStatus int // default 201
	patchStatus  int // default 200
	deleteStatus int // default 200
	// statuses is a queue of statuses a GET of an integration reports; the last one repeats. Empty: no statusInfo.
	statuses map[string][]string
	// hidden is the number of GETs of an integration that still answer 404 before it is visible.
	hidden map[string]int
	// lingering is the number of GETs that still find an integration after its DELETE, reported as Deleting.
	deleteLinger int
	lingering    map[string]int
	// message is reported with a status.
	message string
	// override answers a request itself when it returns handled. n counts the requests of that method.
	override func(r testIntegrationRequest, n int) (status int, body string, header map[string]string, handled bool)
	// onCreate changes the object Port stores at create (server defaults).
	onCreate func(obj map[string]any)
	// getFilter changes the object a GET returns (volatile or foreign values).
	getFilter func(obj map[string]any)
	// ignoreEmptyConfig makes a PATCH of config {} a no-op that still answers 2xx (a Port that ignores it, C16).
	ignoreEmptyConfig bool
}

func newTestIntegrationFake(t *testing.T) *testIntegrationFake {
	t.Helper()
	return &testIntegrationFake{t: t, items: map[string]map[string]any{}, counts: map[string]int{}, statuses: map[string][]string{}, hidden: map[string]int{}}
}

func (f *testIntegrationFake) add(id string, obj map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if obj == nil {
		obj = map[string]any{}
	}
	obj["installationId"] = id
	f.items[id] = obj
}

func (f *testIntegrationFake) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.items, id)
}

func (f *testIntegrationFake) item(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := json.Marshal(f.items[id])
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// mutate changes the stored object, as another writer would.
func (f *testIntegrationFake) mutate(id string, change func(obj map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f.items[id])
}

func (f *testIntegrationFake) log() []testIntegrationRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]testIntegrationRequest(nil), f.requests...)
}

func (f *testIntegrationFake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
	f.counts = map[string]int{}
}

func (f *testIntegrationFake) methods() []string {
	var out []string
	for _, r := range f.log() {
		out = append(out, r.Method)
	}
	return out
}

func (f *testIntegrationFake) methodString() string { return strings.Join(f.methods(), ",") }

func (f *testIntegrationFake) bodies(method string) []string {
	var out []string
	for _, r := range f.log() {
		if r.Method == method {
			out = append(out, r.Body)
		}
	}
	return out
}

func (f *testIntegrationFake) count(method string) int { return len(f.bodies(method)) }

func (f *testIntegrationFake) integrationJSON(id string, forGet bool) string {
	obj := map[string]any{}
	for k, v := range f.items[id] {
		obj[k] = v
	}
	if forGet {
		if queue := f.statuses[id]; len(queue) > 0 {
			status := map[string]any{"status": queue[0]}
			if f.message != "" {
				status["message"] = f.message
			}
			obj["statusInfo"] = map[string]any{"integrationStatus": status}
			if len(queue) > 1 {
				f.statuses[id] = queue[1:]
			}
		}
		if f.getFilter != nil {
			raw, _ := json.Marshal(obj)
			var copied map[string]any
			_ = json.Unmarshal(raw, &copied)
			f.getFilter(copied)
			obj = copied
		}
	}
	raw, _ := json.Marshal(map[string]any{"ok": true, "integration": obj})
	return string(raw)
}

func (f *testIntegrationFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	req := testIntegrationRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: string(raw)}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	f.counts[r.Method]++
	reply := func(status int, body string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	if f.override != nil {
		if status, body, header, handled := f.override(req, f.counts[r.Method]); handled {
			for k, v := range header {
				w.Header().Set(k, v)
			}
			reply(status, body)
			return
		}
	}
	const prefix = "/v1/integration"
	if !strings.HasPrefix(req.Path, prefix) {
		f.t.Errorf("unexpected request %s %s", req.Method, req.Path)
		reply(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"unknown route"}`)
		return
	}
	rest := strings.TrimPrefix(req.Path, prefix)
	notFound := func() {
		reply(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"integration not found"}`)
	}
	if rest == "" {
		if r.Method != http.MethodPost {
			f.t.Errorf("unexpected request %s %s", req.Method, req.Path)
			reply(http.StatusMethodNotAllowed, "{}")
			return
		}
		f.create(reply, req, raw)
		return
	}
	if strings.HasSuffix(rest, "/spec/validate") {
		reply(http.StatusOK, `{"ok":true}`)
		return
	}
	id, err := url.PathUnescape(strings.TrimPrefix(rest, "/"))
	if err != nil {
		reply(http.StatusBadRequest, "{}")
		return
	}
	obj, found := f.items[id]
	switch r.Method {
	case http.MethodGet:
		if !found {
			notFound()
			return
		}
		if left, ok := f.lingering[id]; ok {
			if left <= 0 {
				delete(f.items, id)
				delete(f.lingering, id)
				notFound()
				return
			}
			f.lingering[id] = left - 1
		}
		if f.hidden[id] > 0 {
			f.hidden[id]--
			notFound()
			return
		}
		reply(http.StatusOK, f.integrationJSON(id, true))
	case http.MethodPatch:
		if !found {
			notFound()
			return
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil || len(body) == 0 {
			f.t.Errorf("PATCH with an empty or unreadable body: %q", raw)
			reply(http.StatusUnprocessableEntity, `{"ok":false,"message":"bad body"}`)
			return
		}
		for k, v := range body {
			switch k {
			case "spec", "config":
				if m, isMap := v.(map[string]any); k == "config" && isMap && len(m) == 0 && f.ignoreEmptyConfig {
					continue
				}
				obj[k] = v
			default:
				if v == nil {
					delete(obj, k)
				} else {
					obj[k] = v
				}
			}
		}
		status := f.patchStatus
		if status == 0 {
			status = http.StatusOK
		}
		reply(status, `{"ok":true}`)
	case http.MethodDelete:
		if !found {
			notFound()
			return
		}
		if f.deleteLinger > 0 {
			if f.lingering == nil {
				f.lingering = map[string]int{}
			}
			f.lingering[id] = f.deleteLinger
			f.statuses[id] = []string{"Deleting"}
		} else {
			delete(f.items, id)
		}
		status := f.deleteStatus
		if status == 0 {
			status = http.StatusOK
		}
		reply(status, `{"ok":true}`)
	default:
		reply(http.StatusMethodNotAllowed, "{}")
	}
}

func (f *testIntegrationFake) create(reply func(int, string), req testIntegrationRequest, raw []byte) {
	if req.Query != "upsert=false" {
		f.t.Errorf("create must send upsert=false, got query %q", req.Query)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		reply(http.StatusUnprocessableEntity, `{"ok":false,"message":"bad body"}`)
		return
	}
	id, _ := body["installationId"].(string)
	if _, exists := f.items[id]; exists {
		reply(http.StatusConflict, `{"ok":false,"error":"conflict","message":"integration already exists"}`)
		return
	}
	obj := map[string]any{"installationType": "OnPrem"}
	for k, v := range body {
		if k == "createPortResourcesOrigin" {
			continue
		}
		obj[k] = v
	}
	if f.onCreate != nil {
		f.onCreate(obj)
	}
	f.items[id] = obj
	status := f.createStatus
	if status == 0 {
		status = http.StatusCreated
	}
	reply(status, f.integrationJSON(id, false))
}

// testIntegrationProbe drives the real provider server over the protocol against a fake Port.
type testIntegrationProbe struct {
	t       *testing.T
	server  tfprotov6.ProviderServer
	resType tftypes.Type
	dsType  tftypes.Type
	idType  tftypes.Type
	fake    *testIntegrationFake
}

func testIntegrationNoErrors(t *testing.T, operation string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", operation, d.Summary, d.Detail)
		}
	}
}

func testIntegrationDiags(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, summary string) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == severity && strings.Contains(d.Summary, summary) {
			out = append(out, d)
		}
	}
	return out
}

func testIntegrationSummaries(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		out = append(out, d.Summary+": "+d.Detail)
	}
	return out
}

func testIntegrationHasError(diags []*tfprotov6.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return true
		}
	}
	return false
}

func testIntegrationValue(t *testing.T, typ tftypes.Type, input any) tftypes.Value {
	t.Helper()
	if input == nil {
		return tftypes.NewValue(typ, nil)
	}
	if actual, ok := typ.(tftypes.Object); ok {
		fields, isMap := input.(map[string]any)
		if !isMap {
			t.Fatalf("expected an object, got %T", input)
		}
		values := make(map[string]tftypes.Value, len(actual.AttributeTypes))
		for name, child := range actual.AttributeTypes {
			values[name] = testIntegrationValue(t, child, fields[name])
		}
		return tftypes.NewValue(typ, values)
	}
	return tftypes.NewValue(typ, input)
}

func newTestIntegrationProbe(t *testing.T, fake *testIntegrationFake) *testIntegrationProbe {
	t.Helper()
	// Tests that configure the provider never read ambient credentials.
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	// Waits and retries are short in tests.
	oldInterval, oldMax, oldCreate, oldUpdate, oldDelete := integrationWaitInterval, integrationWaitMaxInterval, integrationCreateWaitTimeout, integrationUpdateWaitTimeout, integrationDeleteWaitTimeout
	integrationWaitInterval, integrationWaitMaxInterval = time.Millisecond, 2*time.Millisecond
	integrationCreateWaitTimeout, integrationUpdateWaitTimeout, integrationDeleteWaitTimeout = 3*time.Second, 3*time.Second, 3*time.Second
	t.Cleanup(func() {
		integrationWaitInterval, integrationWaitMaxInterval = oldInterval, oldMax
		integrationCreateWaitTimeout, integrationUpdateWaitTimeout, integrationDeleteWaitTimeout = oldCreate, oldUpdate, oldDelete
	})
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	testIntegrationNoErrors(t, "schema", schemas.Diagnostics)
	ids, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	testIntegrationNoErrors(t, "identity schema", ids.Diagnostics)
	p := &testIntegrationProbe{
		t: t, server: server, fake: fake,
		resType: schemas.ResourceSchemas[testIntegrationType].ValueType(),
		dsType:  schemas.DataSourceSchemas[testIntegrationType].ValueType(),
		idType:  ids.IdentitySchemas[testIntegrationType].ValueType(),
	}
	providerConfig := p.dynamic(schemas.Provider.ValueType(), map[string]any{"base_url": srv.URL, "token": "test-token"})
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: providerConfig})
	if err != nil {
		t.Fatal(err)
	}
	testIntegrationNoErrors(t, "configure", configured.Diagnostics)
	return p
}

func (p *testIntegrationProbe) dynamic(typ tftypes.Type, fields map[string]any) *tfprotov6.DynamicValue {
	p.t.Helper()
	var value tftypes.Value
	if fields == nil {
		value = tftypes.NewValue(typ, nil)
	} else {
		value = testIntegrationValue(p.t, typ, fields)
	}
	dv, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		p.t.Fatal(err)
	}
	return &dv
}

func (p *testIntegrationProbe) resource(fields map[string]any) *tfprotov6.DynamicValue {
	p.t.Helper()
	return p.dynamic(p.resType, fields)
}

func (p *testIntegrationProbe) attrs(value *tfprotov6.DynamicValue) map[string]tftypes.Value {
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

func (p *testIntegrationProbe) isNull(state *tfprotov6.DynamicValue) bool {
	p.t.Helper()
	raw, err := state.Unmarshal(p.resType)
	if err != nil {
		p.t.Fatal(err)
	}
	return raw.IsNull()
}

// str returns the string value of a top-level attribute, and whether it is known and non-null.
func (p *testIntegrationProbe) str(state *tfprotov6.DynamicValue, name string) (string, bool) {
	p.t.Helper()
	v := p.attrs(state)[name]
	if !v.IsKnown() || v.IsNull() {
		return "", false
	}
	var s string
	if err := v.As(&s); err != nil {
		p.t.Fatal(err)
	}
	return s, true
}

// doc returns the decoded JSON document of spec or config, or nil when it is null.
func (p *testIntegrationProbe) doc(state *tfprotov6.DynamicValue, name string) map[string]any {
	p.t.Helper()
	text, ok := p.str(state, name)
	if !ok {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		p.t.Fatalf("%s: %v (%q)", name, err, text)
	}
	return out
}

func (p *testIntegrationProbe) identity(id string) *tfprotov6.ResourceIdentityData {
	return &tfprotov6.ResourceIdentityData{IdentityData: p.dynamic(p.idType, map[string]any{"installation_id": id})}
}

// testIntegrationCore keeps what Terraform core keeps between steps: state, private data and identity. Private data
// comes only from an import, a refresh or an apply, never from an unapplied plan, and a plan that changes nothing is
// never applied.
type testIntegrationCore struct {
	p        *testIntegrationProbe
	state    *tfprotov6.DynamicValue
	private  []byte
	identity *tfprotov6.ResourceIdentityData
}

func (p *testIntegrationProbe) core() *testIntegrationCore {
	return &testIntegrationCore{p: p, state: p.resource(nil)}
}

var testIntegrationComputed = map[string]bool{
	"installation_type": true, "title": true, "version": true, "pinned_version": true, "spec": true, "config": true,
	"changelog_destination": true, "status": true,
}

// proposed builds the proposed new state as core does: the configuration, with the prior value for a computed
// attribute that is not configured.
func (c *testIntegrationCore) proposed(config *tfprotov6.DynamicValue) *tfprotov6.DynamicValue {
	c.p.t.Helper()
	cfg := c.p.attrs(config)
	prior := c.p.attrs(c.state)
	out := map[string]tftypes.Value{}
	for name, value := range cfg {
		out[name] = value
		if prior != nil && testIntegrationComputed[name] && value.IsNull() {
			out[name] = prior[name]
		}
	}
	if prior != nil && !cfg["changelog_destination"].IsNull() && !prior["changelog_destination"].IsNull() {
		var configured, previous map[string]tftypes.Value
		if err := cfg["changelog_destination"].As(&configured); err == nil {
			if err := prior["changelog_destination"].As(&previous); err == nil && configured["agent"].IsNull() {
				configured["agent"] = previous["agent"]
				out["changelog_destination"] = tftypes.NewValue(cfg["changelog_destination"].Type(), configured)
			}
		}
	}
	dv, err := tfprotov6.NewDynamicValue(c.p.resType, tftypes.NewValue(c.p.resType, out))
	if err != nil {
		c.p.t.Fatal(err)
	}
	return &dv
}

func (c *testIntegrationCore) plan(config *tfprotov6.DynamicValue) *tfprotov6.PlanResourceChangeResponse {
	c.p.t.Helper()
	resp, err := c.p.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: testIntegrationType, PriorState: c.state, ProposedNewState: c.proposed(config), Config: config,
		PriorPrivate: c.private, PriorIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	return resp
}

// noop reports whether core would skip the apply: the planned state equals the prior state.
func (c *testIntegrationCore) noop(plan *tfprotov6.PlanResourceChangeResponse) bool {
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

func (c *testIntegrationCore) replaces(plan *tfprotov6.PlanResourceChangeResponse) []string {
	var out []string
	for _, p := range plan.RequiresReplace {
		out = append(out, p.String())
	}
	sort.Strings(out)
	return out
}

func (c *testIntegrationCore) apply(plan *tfprotov6.PlanResourceChangeResponse, config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	resp, err := c.p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: testIntegrationType, PriorState: c.state, PlannedState: plan.PlannedState, Config: config,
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
func (c *testIntegrationCore) applyConfig(config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	plan := c.plan(config)
	testIntegrationNoErrors(c.p.t, "plan", plan.Diagnostics)
	return c.apply(plan, config)
}

func (c *testIntegrationCore) refresh() *tfprotov6.ReadResourceResponse {
	c.p.t.Helper()
	resp, err := c.p.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: testIntegrationType, CurrentState: c.state, Private: c.private, CurrentIdentity: c.identity,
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

// importIntegration imports by ID (or by identity) and refreshes, as terraform import does.
func (c *testIntegrationCore) importIntegration(id string, byIdentity bool) *tfprotov6.ImportResourceStateResponse {
	c.p.t.Helper()
	req := &tfprotov6.ImportResourceStateRequest{TypeName: testIntegrationType, ID: id}
	if byIdentity {
		req.ID = ""
		req.Identity = c.p.identity(id)
	}
	resp, err := c.p.server.ImportResourceState(context.Background(), req)
	if err != nil {
		c.p.t.Fatal(err)
	}
	testIntegrationNoErrors(c.p.t, "import", resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		c.p.t.Fatalf("imported resources: %d", len(resp.ImportedResources))
	}
	imported := resp.ImportedResources[0]
	c.state, c.private, c.identity = imported.State, imported.Private, imported.Identity
	read := c.refresh()
	testIntegrationNoErrors(c.p.t, "import read", read.Diagnostics)
	return resp
}

func (c *testIntegrationCore) destroy() *tfprotov6.ApplyResourceChangeResponse {
	c.p.t.Helper()
	null := c.p.resource(nil)
	resp, err := c.p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: testIntegrationType, PriorState: c.state, PlannedState: null, Config: null, PlannedPrivate: c.private, PlannedIdentity: c.identity,
	})
	if err != nil {
		c.p.t.Fatal(err)
	}
	return resp
}

// testIntegrationConfig builds a resource configuration from the required attributes and extras.
func testIntegrationConfig(id string, extra map[string]any) map[string]any {
	cfg := map[string]any{"installation_id": id, "installation_app_type": "kafka"}
	for k, v := range extra {
		cfg[k] = v
	}
	return cfg
}

func testIntegrationJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

const testIntegrationID = "example-integration"

// testIntegrationNoUnknown fails when a state value is unknown.
func testIntegrationNoUnknown(t *testing.T, p *testIntegrationProbe, state *tfprotov6.DynamicValue) {
	t.Helper()
	for name, v := range p.attrs(state) {
		if !v.IsFullyKnown() {
			t.Fatalf("attribute %s is not known in state: %s", name, v)
		}
	}
}

func testIntegrationEqualValues(t *testing.T, p *testIntegrationProbe, label string, a, b *tfprotov6.DynamicValue) {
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
