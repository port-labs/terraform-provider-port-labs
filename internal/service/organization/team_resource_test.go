// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// teamHarness drives the real provider through the Terraform plugin protocol against an httptest server, so
// plan modifiers, ModifyPlan, identity and private state behave exactly as in a Terraform run.
type teamHarness struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	schemas  *tfprotov6.GetProviderSchemaResponse
	resType  tftypes.Object
	dsType   tftypes.Object
	listType tftypes.Object
	idType   tftypes.Object

	mu       sync.Mutex
	requests []teamHTTPRequest
}

type teamHTTPRequest struct {
	Method     string
	Path       string
	RequestURI string
	RawQuery   string
	Body       string
}

// teamListServer is the list part of the provider server (tfprotov6.ProviderServerWithListResource is deprecated).
type teamListServer interface {
	ListResource(context.Context, *tfprotov6.ListResourceRequest) (*tfprotov6.ListResourceServerStream, error)
	ValidateListResourceConfig(context.Context, *tfprotov6.ValidateListResourceConfigRequest) (*tfprotov6.ValidateListResourceConfigResponse, error)
}

// teamHandler answers one request of the fake Port API. n is the 1-based request number.
type teamHandler func(n int, r *teamHTTPRequest, w http.ResponseWriter)

func newTeamHarness(t *testing.T, handler teamHandler) *teamHarness {
	t.Helper()
	// Tests that configure the provider must not see ambient credentials (unit-ambient, FM-20).
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	t.Setenv("PORT_BASE_URL", "")

	h := &teamHarness{t: t}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec := teamHTTPRequest{r.Method, r.URL.Path, r.RequestURI, r.URL.RawQuery, string(body)}
		h.mu.Lock()
		h.requests = append(h.requests, rec)
		n := len(h.requests)
		h.mu.Unlock()
		handler(n, &rec, w)
	}))
	t.Cleanup(srv.Close)

	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	h.server = server
	ctx := context.Background()
	h.schemas, err = server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	h.failOnErrors(h.schemas.Diagnostics)

	h.resType = h.schemas.ResourceSchemas["port_team"].ValueType().(tftypes.Object)
	h.dsType = h.schemas.DataSourceSchemas["port_team"].ValueType().(tftypes.Object)
	h.listType = h.schemas.ListResourceSchemas["port_team"].ValueType().(tftypes.Object)
	h.idType = tftypes.Object{AttributeTypes: map[string]tftypes.Type{"name": tftypes.String}}

	provType := h.schemas.Provider.ValueType().(tftypes.Object)
	cfg := map[string]tftypes.Value{}
	for k, typ := range provType.AttributeTypes {
		cfg[k] = tftypes.NewValue(typ, nil)
	}
	cfg["base_url"] = tftypes.NewValue(tftypes.String, srv.URL)
	cfg["token"] = tftypes.NewValue(tftypes.String, "static-token")
	dv, err := tfprotov6.NewDynamicValue(provType, tftypes.NewValue(provType, cfg))
	if err != nil {
		t.Fatal(err)
	}
	conf, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &dv})
	if err != nil {
		t.Fatal(err)
	}
	h.failOnErrors(conf.Diagnostics)
	return h
}

func (h *teamHarness) failOnErrors(diags []*tfprotov6.Diagnostic) {
	h.t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			h.t.Fatalf("unexpected error diagnostic: %s: %s", d.Summary, d.Detail)
		}
	}
}

// HTTP returns the requests the fake Port API received so far.
func (h *teamHarness) HTTP() []teamHTTPRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.requests)
}

func (h *teamHarness) resetHTTP() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requests = nil
}

// ---- values ----

// teamValue is a flat team (resource or data source) in Go terms. Users nil is null; non-nil, possibly empty, is a set.
type teamValue struct {
	Name        *string
	Description *string
	Users       []string
	Provider    *string
	CreatedAt   *string
	UpdatedAt   *string
}

func teamPtr(s string) *string { return &s }

func (h *teamHarness) tf(typ tftypes.Object, v teamValue) tftypes.Value {
	str := func(s *string) tftypes.Value {
		if s == nil {
			return tftypes.NewValue(tftypes.String, nil)
		}
		return tftypes.NewValue(tftypes.String, *s)
	}
	setType := tftypes.Set{ElementType: tftypes.String}
	users := tftypes.NewValue(setType, nil)
	if v.Users != nil {
		elems := make([]tftypes.Value, 0, len(v.Users))
		for _, u := range v.Users {
			elems = append(elems, tftypes.NewValue(tftypes.String, u))
		}
		users = tftypes.NewValue(setType, elems)
	}
	return tftypes.NewValue(typ, map[string]tftypes.Value{
		"name": str(v.Name), "description": str(v.Description), "users": users,
		"provider_name": str(v.Provider), "created_at": str(v.CreatedAt), "updated_at": str(v.UpdatedAt),
	})
}

func (h *teamHarness) null(typ tftypes.Object) tftypes.Value { return tftypes.NewValue(typ, nil) }

func (h *teamHarness) dv(typ tftypes.Type, v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	d, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &d
}

// view decodes an object value into a teamValue. Unknown attributes are reported through the unknown list.
func (h *teamHarness) view(v tftypes.Value) (teamValue, []string) {
	h.t.Helper()
	var out teamValue
	var unknown []string
	if v.IsNull() {
		return out, nil
	}
	var attrs map[string]tftypes.Value
	if err := v.As(&attrs); err != nil {
		h.t.Fatal(err)
	}
	str := func(name string) *string {
		a := attrs[name]
		if !a.IsKnown() {
			unknown = append(unknown, name)
			return nil
		}
		if a.IsNull() {
			return nil
		}
		var s string
		if err := a.As(&s); err != nil {
			h.t.Fatal(err)
		}
		return &s
	}
	out.Name, out.Description, out.Provider = str("name"), str("description"), str("provider_name")
	out.CreatedAt, out.UpdatedAt = str("created_at"), str("updated_at")
	users := attrs["users"]
	switch {
	case !users.IsKnown():
		unknown = append(unknown, "users")
	case !users.IsNull():
		var elems []tftypes.Value
		if err := users.As(&elems); err != nil {
			h.t.Fatal(err)
		}
		out.Users = []string{}
		for _, e := range elems {
			var s string
			if err := e.As(&s); err != nil {
				h.t.Fatal(err)
			}
			out.Users = append(out.Users, s)
		}
		slices.Sort(out.Users)
	}
	return out, unknown
}

// ---- operations ----

type teamOpResult struct {
	State    tftypes.Value
	Private  []byte
	Identity string // name in the identity, "" when none
	Diags    []*tfprotov6.Diagnostic
}

func (r teamOpResult) errors() []*tfprotov6.Diagnostic {
	return teamDiagsOf(r.Diags, tfprotov6.DiagnosticSeverityError)
}
func (r teamOpResult) warnings() []*tfprotov6.Diagnostic {
	return teamDiagsOf(r.Diags, tfprotov6.DiagnosticSeverityWarning)
}

func teamDiagsOf(diags []*tfprotov6.Diagnostic, sev tfprotov6.DiagnosticSeverity) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == sev {
			out = append(out, d)
		}
	}
	return out
}

func teamDiagText(diags []*tfprotov6.Diagnostic) string {
	var b strings.Builder
	for _, d := range diags {
		b.WriteString(d.Summary + ": " + d.Detail + "\n")
	}
	return b.String()
}

type teamPlanResult struct {
	Planned  tftypes.Value
	Private  []byte
	Replace  []string
	Diags    []*tfprotov6.Diagnostic
	Proposed tftypes.Value
}

// Plan runs PlanResourceChange. prior is null for a create; cfg is the configuration (computed attributes null).
func (h *teamHarness) Plan(prior tftypes.Value, cfg teamValue, priorPrivate []byte) teamPlanResult {
	h.t.Helper()
	cfgVal := h.tf(h.resType, cfg)
	proposed := cfg
	if !prior.IsNull() {
		pv, _ := h.view(prior)
		proposed.Provider, proposed.CreatedAt, proposed.UpdatedAt = pv.Provider, pv.CreatedAt, pv.UpdatedAt
	}
	proposedVal := h.tf(h.resType, proposed)
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_team",
		PriorState:       h.dv(h.resType, prior),
		ProposedNewState: h.dv(h.resType, proposedVal),
		Config:           h.dv(h.resType, cfgVal),
		PriorPrivate:     priorPrivate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	out := teamPlanResult{Private: resp.PlannedPrivate, Diags: resp.Diagnostics, Proposed: proposedVal}
	if resp.PlannedState != nil {
		v, err := resp.PlannedState.Unmarshal(h.resType)
		if err != nil {
			h.t.Fatal(err)
		}
		out.Planned = v
	}
	for _, p := range resp.RequiresReplace {
		out.Replace = append(out.Replace, p.String())
	}
	return out
}

// Apply runs ApplyResourceChange for a planned create (prior null) or update.
func (h *teamHarness) Apply(prior, planned tftypes.Value, cfg teamValue, plannedPrivate []byte) teamOpResult {
	h.t.Helper()
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_team",
		PriorState:     h.dv(h.resType, prior),
		PlannedState:   h.dv(h.resType, planned),
		Config:         h.dv(h.resType, h.tf(h.resType, cfg)),
		PlannedPrivate: plannedPrivate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.opResult(resp.NewState, resp.Private, resp.NewIdentity, resp.Diagnostics)
}

// Destroy runs ApplyResourceChange with a null planned state.
func (h *teamHarness) Destroy(prior tftypes.Value, private []byte) teamOpResult {
	h.t.Helper()
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_team",
		PriorState:     h.dv(h.resType, prior),
		PlannedState:   h.dv(h.resType, h.null(h.resType)),
		Config:         h.dv(h.resType, h.null(h.resType)),
		PlannedPrivate: private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.opResult(resp.NewState, resp.Private, resp.NewIdentity, resp.Diagnostics)
}

// Read runs ReadResource.
func (h *teamHarness) Read(state tftypes.Value, private []byte) teamOpResult {
	h.t.Helper()
	req := &tfprotov6.ReadResourceRequest{TypeName: "port_team", CurrentState: h.dv(h.resType, state), Private: private}
	if !state.IsNull() {
		v, _ := h.view(state)
		if v.Name != nil {
			req.CurrentIdentity = h.identityData(*v.Name)
		}
	}
	resp, err := h.server.ReadResource(context.Background(), req)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.opResult(resp.NewState, resp.Private, resp.NewIdentity, resp.Diagnostics)
}

func (h *teamHarness) identityData(name string) *tfprotov6.ResourceIdentityData {
	d := h.dv(h.idType, tftypes.NewValue(h.idType, map[string]tftypes.Value{"name": tftypes.NewValue(tftypes.String, name)}))
	return &tfprotov6.ResourceIdentityData{IdentityData: d}
}

// ImportID runs ImportResourceState with an import ID.
func (h *teamHarness) ImportID(id string) teamOpResult {
	h.t.Helper()
	return h.importState(&tfprotov6.ImportResourceStateRequest{TypeName: "port_team", ID: id})
}

// ImportIdentity runs ImportResourceState with a resource identity.
func (h *teamHarness) ImportIdentity(name string) teamOpResult {
	h.t.Helper()
	return h.importState(&tfprotov6.ImportResourceStateRequest{TypeName: "port_team", Identity: h.identityData(name)})
}

func (h *teamHarness) importState(req *tfprotov6.ImportResourceStateRequest) teamOpResult {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), req)
	if err != nil {
		h.t.Fatal(err)
	}
	if len(resp.ImportedResources) == 0 {
		return teamOpResult{State: h.null(h.resType), Diags: resp.Diagnostics}
	}
	ir := resp.ImportedResources[0]
	return h.opResult(ir.State, ir.Private, ir.Identity, resp.Diagnostics)
}

func (h *teamHarness) opResult(state *tfprotov6.DynamicValue, private []byte, identity *tfprotov6.ResourceIdentityData, diags []*tfprotov6.Diagnostic) teamOpResult {
	h.t.Helper()
	out := teamOpResult{Private: private, Diags: diags, State: h.null(h.resType)}
	if state != nil {
		v, err := state.Unmarshal(h.resType)
		if err != nil {
			h.t.Fatal(err)
		}
		out.State = v
	}
	if identity != nil && identity.IdentityData != nil {
		v, err := identity.IdentityData.Unmarshal(h.idType)
		if err != nil {
			h.t.Fatal(err)
		}
		if !v.IsNull() {
			var attrs map[string]tftypes.Value
			_ = v.As(&attrs)
			var s string
			_ = attrs["name"].As(&s)
			out.Identity = s
		}
	}
	return out
}

// ReadDataSource runs ReadDataSource for a name.
func (h *teamHarness) ReadDataSource(name string) (teamValue, []*tfprotov6.Diagnostic) {
	h.t.Helper()
	cfg := h.tf(h.dsType, teamValue{Name: &name})
	resp, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_team", Config: h.dv(h.dsType, cfg),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if resp.State == nil {
		return teamValue{}, resp.Diagnostics
	}
	v, err := resp.State.Unmarshal(h.dsType)
	if err != nil {
		h.t.Fatal(err)
	}
	tv, _ := h.view(v)
	return tv, resp.Diagnostics
}

type teamListEntry struct {
	DisplayName string
	Identity    string
	Resource    *teamValue
	Diags       []*tfprotov6.Diagnostic
}

// List runs the list resource and collects every result. stopAfter > 0 makes the consumer stop after that many results.
func (h *teamHarness) List(includeResource bool, limit int64, stopAfter int) []teamListEntry {
	h.t.Helper()
	lister, ok := h.server.(teamListServer)
	if !ok {
		h.t.Fatal("provider server does not support list resources")
	}
	cfg := tftypes.NewValue(h.listType, map[string]tftypes.Value{})
	stream, err := lister.ListResource(context.Background(), &tfprotov6.ListResourceRequest{
		TypeName: "port_team", Config: h.dv(h.listType, cfg), IncludeResource: includeResource, Limit: limit,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	var out []teamListEntry
	for res := range stream.Results {
		e := teamListEntry{DisplayName: res.DisplayName, Diags: res.Diagnostics}
		if res.Identity != nil && res.Identity.IdentityData != nil {
			v, err := res.Identity.IdentityData.Unmarshal(h.idType)
			if err != nil {
				h.t.Fatal(err)
			}
			if !v.IsNull() {
				var attrs map[string]tftypes.Value
				_ = v.As(&attrs)
				_ = attrs["name"].As(&e.Identity)
			}
		}
		if res.Resource != nil {
			v, err := res.Resource.Unmarshal(h.resType)
			if err != nil {
				h.t.Fatal(err)
			}
			tv, _ := h.view(v)
			e.Resource = &tv
		}
		out = append(out, e)
		if stopAfter > 0 && len(out) >= stopAfter {
			break
		}
	}
	return out
}

// ---- fake Port API ----

func teamJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func teamAPIError(w http.ResponseWriter, status int, message string) {
	teamJSON(w, status, map[string]any{"ok": false, "error": "error", "message": message})
}

// teamWire builds a team response object. users nil means the key is absent; members are objects.
func teamWire(name string, description *string, provider *string, users []string) map[string]any {
	t := map[string]any{"name": name, "createdAt": "2026-01-02T03:04:05.000Z", "updatedAt": "2026-01-03T03:04:05.000Z"}
	if description != nil {
		t["description"] = *description
	}
	if provider != nil {
		t["provider"] = *provider
	}
	if users != nil {
		objs := make([]any, 0, len(users))
		for _, u := range users {
			objs = append(objs, map[string]any{"email": u, "firstName": "F", "status": "Active"})
		}
		t["users"] = objs
	}
	return t
}

func teamEnvelope(t map[string]any) map[string]any { return map[string]any{"ok": true, "team": t} }

// teamFakePort is an in-memory teams API: POST, GET, PATCH, DELETE and the list route.
type teamFakePort struct {
	mu    sync.Mutex
	teams map[string]map[string]any
	users map[string][]string
	tick  int
}

func newTeamFakePort() *teamFakePort {
	return &teamFakePort{teams: map[string]map[string]any{}, users: map[string][]string{}}
}

func (f *teamFakePort) put(name string, description *string, provider *string, users []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tick++
	f.teams[name] = teamWire(name, description, provider, nil)
	f.teams[name]["updatedAt"] = "2026-02-01T00:00:" + string(rune('0'+f.tick%10)) + "0.000Z"
	f.users[name] = append([]string{}, users...)
}

func (f *teamFakePort) view(name string, withUsers bool) map[string]any {
	t := map[string]any{}
	for k, v := range f.teams[name] {
		t[k] = v
	}
	if withUsers {
		objs := []any{}
		for _, u := range f.users[name] {
			objs = append(objs, map[string]any{"email": u, "firstName": "F", "status": "Active"})
		}
		t["users"] = objs
	}
	return t
}

func (f *teamFakePort) handler() teamHandler {
	return func(n int, r *teamHTTPRequest, w http.ResponseWriter) {
		f.mu.Lock()
		defer f.mu.Unlock()
		name := strings.TrimPrefix(r.Path, "/v1/teams/")
		switch {
		case r.Method == http.MethodGet && r.Path == "/v1/teams":
			list := []any{}
			for n := range f.teams {
				list = append(list, f.view(n, false))
			}
			teamJSON(w, 200, map[string]any{"ok": true, "teams": list})
		case r.Method == http.MethodPost && r.Path == "/v1/teams":
			var body struct {
				Name        string    `json:"name"`
				Description *string   `json:"description"`
				Users       *[]string `json:"users"`
			}
			_ = json.Unmarshal([]byte(r.Body), &body)
			if _, ok := f.teams[body.Name]; ok {
				teamAPIError(w, 409, "team exists")
				return
			}
			f.tick++
			f.teams[body.Name] = teamWire(body.Name, body.Description, nil, nil)
			f.users[body.Name] = []string{}
			if body.Users != nil {
				f.users[body.Name] = append([]string{}, *body.Users...)
			}
			teamJSON(w, 200, teamEnvelope(f.view(body.Name, true)))
		case r.Method == http.MethodGet:
			if _, ok := f.teams[name]; !ok {
				teamAPIError(w, 404, "team not found")
				return
			}
			teamJSON(w, 200, teamEnvelope(f.view(name, true)))
		case r.Method == http.MethodPatch:
			if _, ok := f.teams[name]; !ok {
				teamAPIError(w, 404, "team not found")
				return
			}
			var body map[string]json.RawMessage
			_ = json.Unmarshal([]byte(r.Body), &body)
			f.tick++
			if raw, ok := body["description"]; ok {
				if string(raw) == "null" {
					delete(f.teams[name], "description")
				} else {
					var s string
					_ = json.Unmarshal(raw, &s)
					f.teams[name]["description"] = s
				}
			}
			if raw, ok := body["users"]; ok {
				var us []string
				_ = json.Unmarshal(raw, &us)
				f.users[name] = us
			}
			f.teams[name]["updatedAt"] = "2026-03-01T00:00:0" + string(rune('0'+f.tick%10)) + ".000Z"
			teamJSON(w, 200, teamEnvelope(f.view(name, true)))
		case r.Method == http.MethodDelete:
			if _, ok := f.teams[name]; !ok {
				teamAPIError(w, 404, "team not found")
				return
			}
			delete(f.teams, name)
			delete(f.users, name)
			teamJSON(w, 200, map[string]any{"ok": true})
		default:
			http.NotFound(w, nil)
		}
	}
}

func teamHasMethod(reqs []teamHTTPRequest, method string) int {
	n := 0
	for _, r := range reqs {
		if r.Method == method {
			n++
		}
	}
	return n
}

func (h *teamHarness) tfList() tftypes.Value {
	return tftypes.NewValue(h.listType, map[string]tftypes.Value{})
}
