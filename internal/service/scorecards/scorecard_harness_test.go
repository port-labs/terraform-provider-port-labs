// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const scorecardTestType = "port_scorecard"

// scorecardFakeRequest is one request the provider sent to the recorded Port stand-in.
type scorecardFakeRequest struct {
	method string
	path   string
	query  string
	body   map[string]any
}

// scorecardFakePort replays recorded Port answers for the probes. It is a handful of handlers over a map, not a Port
// simulation: view lets a test make the answers differ from what was sent, the way Port's do.
type scorecardFakePort struct {
	mu       sync.Mutex
	cards    map[string]map[string]any
	writes   int
	requests []scorecardFakeRequest
	view     func(card map[string]any) map[string]any
	missing  bool

	// vanished items are listed but answer 404 when read; extraListed are appended to the list; listAnswer replaces it.
	vanished   map[string]bool
	extraList  []any
	listAnswer string
}

func scorecardDefaultLevels() []any {
	return []any{
		map[string]any{"title": "Basic", "color": "paleBlue"},
		map[string]any{"title": "Bronze", "color": "bronze"},
		map[string]any{"title": "Silver", "color": "silver"},
		map[string]any{"title": "Gold", "color": "gold"},
	}
}

func (f *scorecardFakePort) answer(card map[string]any, written int) map[string]any {
	out := map[string]any{}
	for key, value := range card {
		out[key] = value
	}
	if _, ok := out["levels"]; !ok {
		out["levels"] = scorecardDefaultLevels()
	}
	out["createdAt"] = "2026-01-02T03:04:05.000Z"
	out["createdBy"] = "tester"
	out["updatedAt"] = fmt.Sprintf("2026-01-02T03:04:%02d.000Z", 5+written)
	out["updatedBy"] = "tester"
	if f.view != nil {
		out = f.view(out)
	}
	return out
}

func (f *scorecardFakePort) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, scorecardFakeRequest{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, body})
	reply := func(status int, payload string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	}
	segments := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/v1/blueprints/"), "/")
	if len(segments) < 2 || segments[1] != "scorecards" || !strings.HasPrefix(r.URL.EscapedPath(), "/v1/blueprints/") {
		reply(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"unknown route"}`)
		return
	}
	blueprint, _ := url.PathUnescape(segments[0])
	if len(segments) == 2 {
		switch r.Method {
		case http.MethodPost:
			key := blueprint + "/" + fmt.Sprint(body["identifier"])
			if _, exists := f.cards[key]; exists {
				reply(http.StatusConflict, `{"ok":false,"error":"conflict","message":"scorecard exists"}`)
				return
			}
			f.writes++
			f.cards[key] = body
			reply(http.StatusCreated, `{"ok":true}`)
		case http.MethodGet:
			if f.listAnswer != "" {
				reply(http.StatusOK, f.listAnswer)
				return
			}
			keys := make([]string, 0, len(f.cards))
			for key := range f.cards {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			cards := []any{}
			for _, key := range keys {
				if strings.HasPrefix(key, blueprint+"/") {
					cards = append(cards, f.answer(f.cards[key], f.writes))
				}
			}
			cards = append(cards, f.extraList...)
			encoded, _ := json.Marshal(map[string]any{"ok": true, "scorecards": cards})
			reply(http.StatusOK, string(encoded))
		default:
			reply(http.StatusMethodNotAllowed, `{"ok":false,"error":"method","message":"no"}`)
		}
		return
	}
	identifier, _ := url.PathUnescape(segments[2])
	key := blueprint + "/" + identifier
	card, exists := f.cards[key]
	if f.missing || !exists || f.vanished[identifier] {
		reply(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"scorecard not found"}`)
		return
	}
	switch r.Method {
	case http.MethodGet:
		encoded, _ := json.Marshal(map[string]any{"ok": true, "scorecard": f.answer(card, f.writes)})
		reply(http.StatusOK, string(encoded))
	case http.MethodPut:
		f.writes++
		f.cards[key] = body
		reply(http.StatusOK, `{"ok":true}`)
	case http.MethodDelete:
		delete(f.cards, key)
		reply(http.StatusOK, `{"ok":true}`)
	default:
		reply(http.StatusMethodNotAllowed, `{"ok":false,"error":"method","message":"no"}`)
	}
}

func (f *scorecardFakePort) log() []scorecardFakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scorecardFakeRequest(nil), f.requests...)
}

func (f *scorecardFakePort) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

func (f *scorecardFakePort) setMissing(missing bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.missing = missing
}

func (f *scorecardFakePort) setView(view func(map[string]any) map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.view = view
}

func (f *scorecardFakePort) configure(set func(f *scorecardFakePort)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	set(f)
}

func (f *scorecardFakePort) seed(blueprint string, card map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cards[blueprint+"/"+fmt.Sprint(card["identifier"])] = card
}

// scorecardHarness drives the real provider through the Terraform plugin protocol against a scorecardFakePort.
type scorecardHarness struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	schema   *tfprotov6.GetProviderSchemaResponse
	identity tftypes.Type
	port     *scorecardFakePort
}

func newScorecardHarness(t *testing.T) *scorecardHarness {
	t.Helper()
	for _, key := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET", "PORT_TOKEN", "PORT_BASE_URL"} {
		t.Setenv(key, "")
	}
	port := &scorecardFakePort{cards: map[string]map[string]any{}}
	httpServer := httptest.NewServer(port)
	t.Cleanup(httpServer.Close)
	h := &scorecardHarness{t: t, port: port}
	var err error
	h.server, err = providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	h.schema, err = h.server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	scorecardNoErrors(t, "schema", h.schema.Diagnostics)
	if h.schema.ResourceSchemas[scorecardTestType] == nil || h.schema.DataSourceSchemas[scorecardTestType] == nil || h.schema.ListResourceSchemas[scorecardTestType] == nil {
		t.Fatal("the scorecard resource, data source and list resource must all be registered")
	}
	identity, err := h.server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	scorecardNoErrors(t, "identity schema", identity.Diagnostics)
	h.identity = identity.IdentitySchemas[scorecardTestType].ValueType()
	configured, err := h.server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{
		Config: &tfprotov6.DynamicValue{JSON: []byte(fmt.Sprintf(`{"base_url":%q,"token":"test-token"}`, httpServer.URL))},
	})
	if err != nil {
		t.Fatal(err)
	}
	scorecardNoErrors(t, "configure", configured.Diagnostics)
	return h
}

func scorecardNoErrors(t *testing.T, operation string, diagnostics []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", operation, d.Summary, d.Detail)
		}
	}
}

func scorecardHasError(diagnostics []*tfprotov6.Diagnostic) *tfprotov6.Diagnostic {
	for _, d := range diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return d
		}
	}
	return nil
}

func (h *scorecardHarness) resourceType() tftypes.Type {
	return h.schema.ResourceSchemas[scorecardTestType].ValueType()
}

func (h *scorecardHarness) value(raw string) *tfprotov6.DynamicValue {
	return &tfprotov6.DynamicValue{JSON: []byte(raw)}
}

func (h *scorecardHarness) fields(value *tfprotov6.DynamicValue, typ tftypes.Type) map[string]tftypes.Value {
	h.t.Helper()
	if value == nil {
		h.t.Fatal("missing dynamic value")
	}
	decoded, err := value.Unmarshal(typ)
	if err != nil {
		h.t.Fatal(err)
	}
	var out map[string]tftypes.Value
	if err := decoded.As(&out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// proposed is what Terraform proposes for an update: the configuration, with the prior value for every computed
// attribute the configuration leaves null. The exception is `levels`: its items hold values that are not computed, so
// Terraform infers that the configuration set it before and proposes null for an omitted `levels`.
func (h *scorecardHarness) proposed(prior *tfprotov6.DynamicValue, config string) *tfprotov6.DynamicValue {
	h.t.Helper()
	typ := h.resourceType()
	cfg := h.fields(h.value(config), typ)
	old := h.fields(prior, typ)
	merged := map[string]tftypes.Value{}
	for name, value := range cfg {
		merged[name] = value
	}
	for _, name := range []string{"created_at", "created_by", "updated_at", "updated_by"} {
		if merged[name].IsNull() {
			merged[name] = old[name]
		}
	}
	dynamic, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, merged))
	if err != nil {
		h.t.Fatal(err)
	}
	return &dynamic
}

func (h *scorecardHarness) validate(config string) []*tfprotov6.Diagnostic {
	h.t.Helper()
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: scorecardTestType, Config: h.value(config)})
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.Diagnostics
}

func (h *scorecardHarness) plan(prior *tfprotov6.DynamicValue, identity *tfprotov6.ResourceIdentityData, config string) *tfprotov6.PlanResourceChangeResponse {
	h.t.Helper()
	scorecardNoErrors(h.t, "validate", h.validate(config))
	proposed := h.value(config)
	priorState := h.value("null")
	if prior != nil {
		proposed, priorState = h.proposed(prior, config), prior
	}
	planned, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: scorecardTestType, Config: h.value(config), PriorState: priorState, ProposedNewState: proposed, PriorIdentity: identity,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	scorecardNoErrors(h.t, "plan", planned.Diagnostics)
	return planned
}

func (h *scorecardHarness) apply(prior *tfprotov6.DynamicValue, config string, plan *tfprotov6.PlanResourceChangeResponse) *tfprotov6.ApplyResourceChangeResponse {
	h.t.Helper()
	priorState := h.value("null")
	if prior != nil {
		priorState = prior
	}
	result, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: scorecardTestType, PriorState: priorState, PlannedState: plan.PlannedState, Config: h.value(config),
		PlannedPrivate: plan.PlannedPrivate, PlannedIdentity: plan.PlannedIdentity,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return result
}

func (h *scorecardHarness) create(config string) *tfprotov6.ApplyResourceChangeResponse {
	h.t.Helper()
	result := h.apply(nil, config, h.plan(nil, nil, config))
	scorecardNoErrors(h.t, "create", result.Diagnostics)
	if result.NewState == nil {
		h.t.Fatal("create returned no state")
	}
	return result
}

func (h *scorecardHarness) update(prior *tfprotov6.ApplyResourceChangeResponse, config string) *tfprotov6.ApplyResourceChangeResponse {
	h.t.Helper()
	result := h.apply(prior.NewState, config, h.plan(prior.NewState, prior.NewIdentity, config))
	scorecardNoErrors(h.t, "update", result.Diagnostics)
	return result
}

func (h *scorecardHarness) read(state *tfprotov6.DynamicValue, identity *tfprotov6.ResourceIdentityData) *tfprotov6.ReadResourceResponse {
	h.t.Helper()
	result, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: scorecardTestType, CurrentState: state, CurrentIdentity: identity})
	if err != nil {
		h.t.Fatal(err)
	}
	scorecardNoErrors(h.t, "read", result.Diagnostics)
	return result
}

func (h *scorecardHarness) importByID(id string) *tfprotov6.ImportResourceStateResponse {
	h.t.Helper()
	result, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: scorecardTestType, ID: id})
	if err != nil {
		h.t.Fatal(err)
	}
	return result
}

func (h *scorecardHarness) stateString(state *tfprotov6.DynamicValue, name string) (string, bool) {
	h.t.Helper()
	value := h.fields(state, h.resourceType())[name]
	if value.IsNull() || !value.IsKnown() {
		return "", false
	}
	var out string
	if err := value.As(&out); err != nil {
		h.t.Fatalf("%s: %v", name, err)
	}
	return out, true
}

const scorecardMinimalConfig = `{"blueprint":"service","identifier":"quality","title":"Quality","rules":[{"identifier":"has-owner","title":"Has an owner","level":"Gold","query":{"combinator":"and","conditions":["{\"property\":\"$team\",\"operator\":\"isNotEmpty\"}"]}}]}`
