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

// ---- fake Port API ----

type testScorecardGroupCall struct {
	Method string
	Path   string // escaped path
	Query  string
	Body   []byte
}

// testScorecardGroupServer is a small httptest handler that stores scorecard groups. It records every request and
// fails the test on any request outside the scorecard group operations of the contract.
type testScorecardGroupServer struct {
	t       *testing.T
	mu      sync.Mutex
	calls   []testScorecardGroupCall
	groups  map[string]map[string]any
	writes  int
	srv     *httptest.Server
	traceID string

	// defaultLevels adds the Port default levels when a write sends none.
	defaultLevels bool
	// override answers a request itself; return handled=false to use the stored groups.
	override func(call testScorecardGroupCall) (status int, body any, handled bool)
	// respond transforms a stored group before it is returned (for example to answer the shared shape).
	respond func(stored map[string]any) map[string]any
	// omitAudit leaves createdAt, createdBy, updatedAt and updatedBy out of the responses.
	omitAudit bool
	// clearOmittedMaps makes a PUT that leaves out a top-level JSON map clear it (Port keeps it: jira-TF-59-32).
	clearOmittedMaps bool
	// decorateManaged adds the keys Port manages itself to every answer: scorecardRelations.group and the rule
	// relations.scorecard.
	decorateManaged bool
}

// The top-level JSON maps of a group.
var testScorecardGroupMapKeys = []string{"groupProperties", "scorecardProperties", "groupRelations", "scorecardRelations"}

func newTestScorecardGroupServer(t *testing.T) *testScorecardGroupServer {
	t.Helper()
	s := &testScorecardGroupServer{t: t, groups: map[string]map[string]any{}, traceID: "trace-test"}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *testScorecardGroupServer) URL() string { return s.srv.URL }

func (s *testScorecardGroupServer) Calls() []testScorecardGroupCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]testScorecardGroupCall(nil), s.calls...)
}

func (s *testScorecardGroupServer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = nil
}

// Count returns how many recorded calls match the method and the path prefix.
func (s *testScorecardGroupServer) Count(method, pathPrefix string) int {
	n := 0
	for _, c := range s.Calls() {
		if c.Method == method && strings.HasPrefix(c.Path, pathPrefix) {
			n++
		}
	}
	return n
}

func (s *testScorecardGroupServer) Writes() []testScorecardGroupCall {
	var out []testScorecardGroupCall
	for _, c := range s.Calls() {
		if c.Method != http.MethodGet {
			out = append(out, c)
		}
	}
	return out
}

func (s *testScorecardGroupServer) Put(identifier string, group map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groups[identifier] = group
}

func (s *testScorecardGroupServer) Delete(identifier string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.groups, identifier)
}

func (s *testScorecardGroupServer) Group(identifier string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.groups[identifier]
}

func (s *testScorecardGroupServer) write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Trace-Id", s.traceID)
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func (s *testScorecardGroupServer) view(stored map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range stored {
		out[k] = v
	}
	if s.omitAudit {
		for _, k := range []string{"createdAt", "createdBy", "updatedAt", "updatedBy"} {
			delete(out, k)
		}
	}
	if s.decorateManaged {
		out = testScorecardGroupDecorateManaged(out)
	}
	if s.respond != nil {
		out = s.respond(out)
	}
	return out
}

// testScorecardGroupDecorateManaged adds scorecardRelations.group and the rule relations.scorecard to a copy of the
// group, like Port does for the keys it manages itself.
func testScorecardGroupDecorateManaged(stored map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range stored {
		out[k] = v
	}
	relations := map[string]any{}
	if existing, ok := out["scorecardRelations"].(map[string]any); ok {
		for k, v := range existing {
			relations[k] = v
		}
	}
	relations["group"] = out["identifier"]
	out["scorecardRelations"] = relations
	decorate := func(rules any) any {
		list, ok := rules.([]any)
		if !ok {
			return rules
		}
		decorated := make([]any, 0, len(list))
		for _, item := range list {
			rule, ok := item.(map[string]any)
			if !ok {
				decorated = append(decorated, item)
				continue
			}
			copied := map[string]any{}
			for k, v := range rule {
				copied[k] = v
			}
			ruleRelations := map[string]any{}
			if existing, ok := copied["relations"].(map[string]any); ok {
				for k, v := range existing {
					ruleRelations[k] = v
				}
			}
			ruleRelations["scorecard"] = []any{"managed"}
			copied["relations"] = ruleRelations
			decorated = append(decorated, copied)
		}
		return decorated
	}
	if rules, ok := out["rules"]; ok {
		out["rules"] = decorate(rules)
	}
	if members, ok := out["scorecards"].(map[string]any); ok {
		copiedMembers := map[string]any{}
		for blueprint, item := range members {
			member, ok := item.(map[string]any)
			if !ok {
				copiedMembers[blueprint] = item
				continue
			}
			copied := map[string]any{}
			for k, v := range member {
				copied[k] = v
			}
			copied["rules"] = decorate(copied["rules"])
			copiedMembers[blueprint] = copied
		}
		out["scorecards"] = copiedMembers
	}
	return out
}

// testScorecardGroupRuleLists returns the rule lists of a stored or sent group by container: the shared rules under
// the empty key, each member's under its blueprint.
func testScorecardGroupRuleLists(group map[string]any) map[string][]any {
	out := map[string][]any{}
	if rules, ok := group["rules"].([]any); ok {
		out[""] = rules
	}
	if members, ok := group["scorecards"].(map[string]any); ok {
		for blueprint, item := range members {
			if member, ok := item.(map[string]any); ok {
				if rules, ok := member["rules"].([]any); ok {
					out[blueprint] = rules
				}
			}
		}
	}
	return out
}

// mergeOmitted applies Port's PUT semantics (V-H2, observed in jira-TF-59-32, jira-TF-59-54 and jira-TF-59-66): a
// sent map replaces the stored map and clears the keys it leaves out; an omitted top-level map keeps the stored one;
// an omitted rule map is cleared with the rule, which a PUT replaces whole.
func (s *testScorecardGroupServer) mergeOmitted(sent, stored map[string]any) {
	for _, key := range testScorecardGroupMapKeys {
		if _, has := sent[key]; !has && !s.clearOmittedMaps {
			if kept, ok := stored[key]; ok {
				sent[key] = kept
			}
		}
	}
}

// AddKey writes a key into a top-level JSON map of the stored group, out of band.
func (s *testScorecardGroupServer) AddKey(identifier, mapKey, key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	group := s.groups[identifier]
	keys, _ := group[mapKey].(map[string]any)
	if keys == nil {
		keys = map[string]any{}
	}
	keys[key] = value
	group[mapKey] = keys
}

// AddRuleKey writes a key into the properties or relations of a stored rule, out of band. container is the member
// blueprint, empty for the shared rules.
func (s *testScorecardGroupServer) AddRuleKey(identifier, container, ruleIdentifier, field, key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rules := testScorecardGroupRuleLists(s.groups[identifier])[container]
	for _, item := range rules {
		rule, ok := item.(map[string]any)
		if !ok || rule["identifier"] != ruleIdentifier {
			continue
		}
		keys, _ := rule[field].(map[string]any)
		if keys == nil {
			keys = map[string]any{}
		}
		keys[key] = value
		rule[field] = keys
		return
	}
	s.t.Fatalf("rule %q not found in %q of %q", ruleIdentifier, container, identifier)
}

// ServerKeys returns the keys of a top-level JSON map of the stored group.
func (s *testScorecardGroupServer) ServerKeys(identifier, mapKey string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys, _ := s.groups[identifier][mapKey].(map[string]any)
	return keys
}

func (s *testScorecardGroupServer) stamp(group map[string]any, create bool) {
	s.writes++
	if create {
		group["createdAt"] = "2026-01-01T00:00:00.000Z"
		group["createdBy"] = "user@example.com"
	}
	group["updatedAt"] = fmt.Sprintf("2026-01-01T00:00:%02d.000Z", s.writes%60)
	group["updatedBy"] = "user@example.com"
	if s.defaultLevels {
		if _, ok := group["levels"]; !ok {
			group["levels"] = []any{
				map[string]any{"title": "Basic", "color": "blue"},
				map[string]any{"title": "Bronze", "color": "bronze"},
				map[string]any{"title": "Silver", "color": "silver"},
				map[string]any{"title": "Gold", "color": "gold"},
			}
		}
	}
}

func (s *testScorecardGroupServer) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	call := testScorecardGroupCall{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: body}
	s.mu.Lock()
	s.calls = append(s.calls, call)
	override := s.override
	s.mu.Unlock()

	if !strings.HasPrefix(call.Path, "/v1/scorecard-groups") || strings.Contains(call.Path, "enable-groups") || strings.Contains(call.Path, "/scorecards/") {
		s.t.Errorf("request outside the scorecard group operations: %s %s", call.Method, call.Path)
		s.write(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "unexpected path"})
		return
	}
	if override != nil {
		if status, resp, handled := override(call); handled {
			s.write(w, status, resp)
			return
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	rest := strings.TrimPrefix(call.Path, "/v1/scorecard-groups")
	rest = strings.TrimPrefix(rest, "/")
	switch {
	case rest == "" && call.Method == http.MethodGet:
		list := []any{}
		for _, id := range testScorecardGroupSortedGroupKeys(s.groups) {
			list = append(list, s.view(s.groups[id]))
		}
		s.write(w, http.StatusOK, map[string]any{"ok": true, "scorecardGroups": list})
	case (rest == "" || strings.HasPrefix(rest, "from-scorecard/")) && call.Method == http.MethodPost:
		var group map[string]any
		if err := json.Unmarshal(body, &group); err != nil {
			s.write(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": "invalid_request", "message": err.Error()})
			return
		}
		identifier, _ := group["identifier"].(string)
		if _, exists := s.groups[identifier]; exists {
			s.write(w, http.StatusConflict, map[string]any{"ok": false, "error": "conflict", "message": "Scorecard group already exists"})
			return
		}
		s.stamp(group, true)
		s.groups[identifier] = group
		s.write(w, http.StatusOK, map[string]any{"ok": true, "scorecardGroup": s.view(group)})
	default:
		identifier, err := url.PathUnescape(rest)
		if err != nil || strings.Contains(rest, "/") {
			s.t.Errorf("unexpected scorecard group path %q", call.Path)
			s.write(w, http.StatusNotFound, nil)
			return
		}
		stored, exists := s.groups[identifier]
		if !exists {
			s.write(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": fmt.Sprintf("Scorecard group %q was not found", identifier)})
			return
		}
		switch call.Method {
		case http.MethodGet:
			s.write(w, http.StatusOK, map[string]any{"ok": true, "scorecardGroup": s.view(stored)})
		case http.MethodPut:
			var group map[string]any
			if err := json.Unmarshal(body, &group); err != nil {
				s.write(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": "invalid_request", "message": err.Error()})
				return
			}
			s.stamp(group, false)
			s.mergeOmitted(group, stored)
			group["createdAt"], group["createdBy"] = stored["createdAt"], stored["createdBy"]
			s.groups[identifier] = group
			s.write(w, http.StatusOK, map[string]any{"ok": true, "scorecardGroup": s.view(group)})
		case http.MethodDelete:
			delete(s.groups, identifier)
			s.write(w, http.StatusOK, map[string]any{"ok": true})
		default:
			s.write(w, http.StatusMethodNotAllowed, nil)
		}
	}
}

func testScorecardGroupSortedGroupKeys(m map[string]map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// testScorecardGroupSharedForm answers a per-blueprint group whose members have equal rules in the shared shape,
// like Port does.
func testScorecardGroupSharedForm(stored map[string]any) map[string]any {
	scorecards, ok := stored["scorecards"].(map[string]any)
	if !ok || len(scorecards) == 0 {
		return stored
	}
	var first []byte
	blueprints := []any{}
	filters := map[string]any{}
	var rules any
	for _, blueprint := range testScorecardGroupSortedAnyKeys(scorecards) {
		member, _ := scorecards[blueprint].(map[string]any)
		encoded, _ := json.Marshal(member["rules"])
		if first == nil {
			first = encoded
			rules = member["rules"]
		} else if string(first) != string(encoded) {
			return stored
		}
		blueprints = append(blueprints, blueprint)
		if filter, has := member["filter"]; has {
			filters[blueprint] = filter
		}
	}
	out := map[string]any{}
	for k, v := range stored {
		if k != "scorecards" {
			out[k] = v
		}
	}
	out["blueprints"] = blueprints
	out["rules"] = rules
	if len(filters) > 0 {
		out["filters"] = filters
	}
	return out
}

func testScorecardGroupSortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ---- tftypes helpers ----

type testScorecardGroupUnknown struct{}

// testScorecardGroupValue converts nested Go values (maps, slices, strings, nil) to a tftypes value of the given
// type. Missing object attributes are null.
func testScorecardGroupValue(t *testing.T, typ tftypes.Type, v any) tftypes.Value {
	t.Helper()
	if _, unknown := v.(testScorecardGroupUnknown); unknown {
		return tftypes.NewValue(typ, tftypes.UnknownValue)
	}
	if v == nil {
		return tftypes.NewValue(typ, nil)
	}
	switch typed := typ.(type) {
	case tftypes.Object:
		input, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("expected a map for an object, got %T", v)
		}
		for name := range input {
			if _, known := typed.AttributeTypes[name]; !known {
				t.Fatalf("attribute %q is not in the schema", name)
			}
		}
		values := map[string]tftypes.Value{}
		for name, attrType := range typed.AttributeTypes {
			values[name] = testScorecardGroupValue(t, attrType, input[name])
		}
		return tftypes.NewValue(typ, values)
	case tftypes.List:
		items, ok := v.([]any)
		if !ok {
			t.Fatalf("expected a slice for a list, got %T", v)
		}
		values := make([]tftypes.Value, 0, len(items))
		for _, item := range items {
			values = append(values, testScorecardGroupValue(t, typed.ElementType, item))
		}
		return tftypes.NewValue(typ, values)
	case tftypes.Set:
		items, ok := v.([]any)
		if !ok {
			t.Fatalf("expected a slice for a set, got %T", v)
		}
		values := make([]tftypes.Value, 0, len(items))
		for _, item := range items {
			values = append(values, testScorecardGroupValue(t, typed.ElementType, item))
		}
		return tftypes.NewValue(typ, values)
	case tftypes.Map:
		items, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("expected a map for a map, got %T", v)
		}
		values := map[string]tftypes.Value{}
		for key, item := range items {
			values[key] = testScorecardGroupValue(t, typed.ElementType, item)
		}
		return tftypes.NewValue(typ, values)
	default:
		return tftypes.NewValue(typ, v)
	}
}

// testScorecardGroupGo converts a tftypes value back to nested Go values for assertions.
func testScorecardGroupGo(t *testing.T, v tftypes.Value) any {
	t.Helper()
	if !v.IsKnown() {
		return testScorecardGroupUnknown{}
	}
	if v.IsNull() {
		return nil
	}
	switch {
	case v.Type().Is(tftypes.String):
		var s string
		if err := v.As(&s); err != nil {
			t.Fatal(err)
		}
		return s
	case v.Type().Is(tftypes.Object{}):
		var m map[string]tftypes.Value
		if err := v.As(&m); err != nil {
			t.Fatal(err)
		}
		out := map[string]any{}
		for k, item := range m {
			out[k] = testScorecardGroupGo(t, item)
		}
		return out
	case v.Type().Is(tftypes.Map{}):
		var m map[string]tftypes.Value
		if err := v.As(&m); err != nil {
			t.Fatal(err)
		}
		out := map[string]any{}
		for k, item := range m {
			out[k] = testScorecardGroupGo(t, item)
		}
		return out
	case v.Type().Is(tftypes.List{}), v.Type().Is(tftypes.Set{}):
		var items []tftypes.Value
		if err := v.As(&items); err != nil {
			t.Fatal(err)
		}
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, testScorecardGroupGo(t, item))
		}
		if v.Type().Is(tftypes.Set{}) {
			// A set has no order: give its elements one canonical order, so two equal sets compare equal.
			keys := make([]string, len(out))
			for i := range out {
				key, _ := json.Marshal(testScorecardGroupNormalize(out[i]))
				keys[i] = string(key)
			}
			sort.Sort(testScorecardGroupByKey{items: out, keys: keys})
		}
		return out
	}
	t.Fatalf("unsupported type %s", v.Type())
	return nil
}

// testScorecardGroupByKey sorts items by a parallel slice of keys.
type testScorecardGroupByKey struct {
	items []any
	keys  []string
}

func (b testScorecardGroupByKey) Len() int           { return len(b.items) }
func (b testScorecardGroupByKey) Less(i, j int) bool { return b.keys[i] < b.keys[j] }
func (b testScorecardGroupByKey) Swap(i, j int) {
	b.items[i], b.items[j] = b.items[j], b.items[i]
	b.keys[i], b.keys[j] = b.keys[j], b.keys[i]
}

// ---- provider harness ----

type testScorecardGroupHarness struct {
	t            *testing.T
	api          *testScorecardGroupServer
	server       tfprotov6.ProviderServer
	resourceType tftypes.Type
	dataType     tftypes.Type
	identityType tftypes.Type
	identityOf   map[string]string
}

func newTestScorecardGroupHarness(t *testing.T, api *testScorecardGroupServer) *testScorecardGroupHarness {
	t.Helper()
	for _, name := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET", "PORT_TOKEN", "PORT_BASE_URL"} {
		t.Setenv(name, "")
	}
	ctx := context.Background()
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	h := &testScorecardGroupHarness{t: t, api: api, server: server, identityOf: map[string]string{}}

	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	h.resourceType = schemas.ResourceSchemas["port_scorecard_group"].ValueType()
	h.dataType = schemas.DataSourceSchemas["port_scorecard_group"].ValueType()
	identitySchemas, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	h.identityType = identitySchemas.IdentitySchemas["port_scorecard_group"].ValueType()

	providerType := schemas.Provider.ValueType()
	config := testScorecardGroupValue(t, providerType, map[string]any{"base_url": api.URL(), "token": "static-token"})
	dv, err := tfprotov6.NewDynamicValue(providerType, config)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &dv})
	if err != nil {
		t.Fatal(err)
	}
	if testScorecardGroupHasError(resp.Diagnostics) {
		t.Fatalf("configuring the provider: %s", testScorecardGroupDiagText(resp.Diagnostics))
	}
	return h
}

func testScorecardGroupHasError(diags []*tfprotov6.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return true
		}
	}
	return false
}

func testScorecardGroupDiagText(diags []*tfprotov6.Diagnostic) string {
	var parts []string
	for _, d := range diags {
		sev := "warning"
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			sev = "error"
		}
		at := ""
		if d.Attribute != nil {
			at = " at " + d.Attribute.String()
		}
		parts = append(parts, fmt.Sprintf("[%s%s] %s: %s", sev, at, d.Summary, d.Detail))
	}
	return strings.Join(parts, "\n")
}

func testScorecardGroupDiagsContain(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, substring string) bool {
	for _, d := range diags {
		if d.Severity == severity && strings.Contains(d.Summary+" "+d.Detail, substring) {
			return true
		}
	}
	return false
}

func (h *testScorecardGroupHarness) dyn(typ tftypes.Type, v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &dv
}

func (h *testScorecardGroupHarness) decode(typ tftypes.Type, dv *tfprotov6.DynamicValue) tftypes.Value {
	h.t.Helper()
	if dv == nil {
		return tftypes.NewValue(typ, nil)
	}
	v, err := dv.Unmarshal(typ)
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

func (h *testScorecardGroupHarness) Null() tftypes.Value {
	return tftypes.NewValue(h.resourceType, nil)
}

func (h *testScorecardGroupHarness) Config(attrs map[string]any) tftypes.Value {
	return testScorecardGroupValue(h.t, h.resourceType, attrs)
}

func (h *testScorecardGroupHarness) identityValue(identifier string) *tfprotov6.ResourceIdentityData {
	v := testScorecardGroupValue(h.t, h.identityType, map[string]any{"identifier": identifier})
	return &tfprotov6.ResourceIdentityData{IdentityData: h.dyn(h.identityType, v)}
}

func (h *testScorecardGroupHarness) Validate(config tftypes.Value) []*tfprotov6.Diagnostic {
	h.t.Helper()
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_scorecard_group", Config: h.dyn(h.resourceType, config),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.Diagnostics
}

func (h *testScorecardGroupHarness) ValidateData(attrs map[string]any) []*tfprotov6.Diagnostic {
	h.t.Helper()
	config := testScorecardGroupValue(h.t, h.dataType, attrs)
	resp, err := h.server.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{
		TypeName: "port_scorecard_group", Config: h.dyn(h.dataType, config),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.Diagnostics
}

// proposed mimics Terraform core's proposed new state (V-H1; terraform v1.12.2 objchange.go ProposedNew): config
// values, with the prior value for a computed attribute the config leaves null. The four top-level JSON maps are
// computed; a rule's properties and relations are Optional only, so a rule takes its maps from the configuration.
// levels is the exception: core proposes null for an omitted Optional+Computed nested list attribute (observed with
// Terraform 1.12.2 through TF_LOG_SDK_PROTO_DATA_DIR), so the prior value is not carried over for it.
func (h *testScorecardGroupHarness) proposed(prior, config tftypes.Value) tftypes.Value {
	h.t.Helper()
	computed := map[string]bool{
		"created_at": true, "created_by": true, "updated_at": true, "updated_by": true,
		"group_properties": true, "scorecard_properties": true, "group_relations": true, "scorecard_relations": true,
	}
	var cfg, pri map[string]tftypes.Value
	if err := config.As(&cfg); err != nil {
		h.t.Fatal(err)
	}
	if !prior.IsNull() {
		if err := prior.As(&pri); err != nil {
			h.t.Fatal(err)
		}
	}
	out := map[string]tftypes.Value{}
	for name, value := range cfg {
		out[name] = value
		if computed[name] && value.IsNull() {
			if p, ok := pri[name]; ok {
				out[name] = p
			}
		}
	}
	return tftypes.NewValue(h.resourceType, out)
}

type testScorecardGroupPlan struct {
	Planned         tftypes.Value
	Private         []byte
	Diagnostics     []*tfprotov6.Diagnostic
	RequiresReplace []*tftypes.AttributePath
}

func (h *testScorecardGroupHarness) Plan(prior, config tftypes.Value, priorPrivate []byte) testScorecardGroupPlan {
	h.t.Helper()
	req := &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_scorecard_group",
		PriorState:       h.dyn(h.resourceType, prior),
		ProposedNewState: h.dyn(h.resourceType, h.proposed(prior, config)),
		Config:           h.dyn(h.resourceType, config),
		PriorPrivate:     priorPrivate,
	}
	if !prior.IsNull() {
		req.PriorIdentity = h.identityFor(prior)
	}
	resp, err := h.server.PlanResourceChange(context.Background(), req)
	if err != nil {
		h.t.Fatal(err)
	}
	out := testScorecardGroupPlan{Private: resp.PlannedPrivate, Diagnostics: resp.Diagnostics, RequiresReplace: resp.RequiresReplace}
	if resp.PlannedState != nil {
		out.Planned = h.decode(h.resourceType, resp.PlannedState)
	}
	return out
}

func (h *testScorecardGroupHarness) identityFor(state tftypes.Value) *tfprotov6.ResourceIdentityData {
	var attrs map[string]tftypes.Value
	if err := state.As(&attrs); err != nil || attrs["identifier"].IsNull() {
		return nil
	}
	var id string
	_ = attrs["identifier"].As(&id)
	return h.identityValue(id)
}

type testScorecardGroupResult struct {
	State       tftypes.Value
	Private     []byte
	Identity    string
	Diagnostics []*tfprotov6.Diagnostic
}

func (h *testScorecardGroupHarness) identityString(id *tfprotov6.ResourceIdentityData) string {
	if id == nil || id.IdentityData == nil {
		return ""
	}
	v := h.decode(h.identityType, id.IdentityData)
	var attrs map[string]tftypes.Value
	if err := v.As(&attrs); err != nil || attrs["identifier"].IsNull() {
		return ""
	}
	var s string
	_ = attrs["identifier"].As(&s)
	return s
}

func (h *testScorecardGroupHarness) Apply(prior, planned, config tftypes.Value, plannedPrivate []byte) testScorecardGroupResult {
	h.t.Helper()
	req := &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_scorecard_group",
		PriorState:     h.dyn(h.resourceType, prior),
		PlannedState:   h.dyn(h.resourceType, planned),
		Config:         h.dyn(h.resourceType, config),
		PlannedPrivate: plannedPrivate,
	}
	if !prior.IsNull() {
		req.PlannedIdentity = h.identityFor(prior)
	}
	resp, err := h.server.ApplyResourceChange(context.Background(), req)
	if err != nil {
		h.t.Fatal(err)
	}
	out := testScorecardGroupResult{Private: resp.Private, Diagnostics: resp.Diagnostics, Identity: h.identityString(resp.NewIdentity)}
	out.State = h.decode(h.resourceType, resp.NewState)
	if !testScorecardGroupHasError(resp.Diagnostics) && !planned.IsNull() {
		if err := testScorecardGroupCompatible(planned, out.State, "root"); err != nil {
			h.t.Errorf("Provider produced inconsistent result after apply: %v", err)
		}
	}
	return out
}

// CreateOrUpdate runs plan and apply the way Terraform does.
func (h *testScorecardGroupHarness) CreateOrUpdate(prior tftypes.Value, attrs map[string]any, priorPrivate []byte) (testScorecardGroupResult, testScorecardGroupPlan) {
	h.t.Helper()
	config := h.Config(attrs)
	plan := h.Plan(prior, config, priorPrivate)
	if testScorecardGroupHasError(plan.Diagnostics) {
		return testScorecardGroupResult{Diagnostics: plan.Diagnostics}, plan
	}
	return h.Apply(prior, plan.Planned, config, plan.Private), plan
}

func (h *testScorecardGroupHarness) Read(state tftypes.Value, private []byte) testScorecardGroupResult {
	h.t.Helper()
	req := &tfprotov6.ReadResourceRequest{
		TypeName: "port_scorecard_group", CurrentState: h.dyn(h.resourceType, state), Private: private,
		CurrentIdentity: h.identityFor(state),
	}
	resp, err := h.server.ReadResource(context.Background(), req)
	if err != nil {
		h.t.Fatal(err)
	}
	return testScorecardGroupResult{
		State: h.decode(h.resourceType, resp.NewState), Private: resp.Private, Diagnostics: resp.Diagnostics,
		Identity: h.identityString(resp.NewIdentity),
	}
}

func (h *testScorecardGroupHarness) Destroy(state tftypes.Value) testScorecardGroupResult {
	h.t.Helper()
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: "port_scorecard_group", PriorState: h.dyn(h.resourceType, state),
		PlannedState: h.dyn(h.resourceType, h.Null()), Config: h.dyn(h.resourceType, h.Null()),
		PlannedIdentity: h.identityFor(state),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return testScorecardGroupResult{State: h.decode(h.resourceType, resp.NewState), Diagnostics: resp.Diagnostics}
}

func (h *testScorecardGroupHarness) ImportByID(id string) testScorecardGroupResult {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: "port_scorecard_group", ID: id})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.importResult(resp)
}

func (h *testScorecardGroupHarness) ImportByIdentity(id string) testScorecardGroupResult {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_scorecard_group", Identity: h.identityValue(id),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.importResult(resp)
}

func (h *testScorecardGroupHarness) importResult(resp *tfprotov6.ImportResourceStateResponse) testScorecardGroupResult {
	if testScorecardGroupHasError(resp.Diagnostics) || len(resp.ImportedResources) == 0 {
		return testScorecardGroupResult{Diagnostics: resp.Diagnostics}
	}
	imported := resp.ImportedResources[0]
	return testScorecardGroupResult{
		State: h.decode(h.resourceType, imported.State), Private: imported.Private, Diagnostics: resp.Diagnostics,
		Identity: h.identityString(imported.Identity),
	}
}

// ImportAndRead is what Terraform does for an import: ImportResourceState, then ReadResource with the private data.
func (h *testScorecardGroupHarness) ImportAndRead(id string) testScorecardGroupResult {
	h.t.Helper()
	imported := h.ImportByID(id)
	if testScorecardGroupHasError(imported.Diagnostics) {
		return imported
	}
	return h.Read(imported.State, imported.Private)
}

func (h *testScorecardGroupHarness) ReadData(attrs map[string]any) (tftypes.Value, []*tfprotov6.Diagnostic) {
	h.t.Helper()
	config := testScorecardGroupValue(h.t, h.dataType, attrs)
	resp, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_scorecard_group", Config: h.dyn(h.dataType, config),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.decode(h.dataType, resp.State), resp.Diagnostics
}

// ExpectEmptyPlan fails unless planning the config against the state proposes no change.
func (h *testScorecardGroupHarness) ExpectEmptyPlan(state tftypes.Value, attrs map[string]any, private []byte) {
	h.t.Helper()
	plan := h.Plan(state, h.Config(attrs), private)
	if testScorecardGroupHasError(plan.Diagnostics) {
		h.t.Fatalf("plan failed: %s", testScorecardGroupDiagText(plan.Diagnostics))
	}
	if !plan.Planned.Equal(state) {
		h.t.Errorf("expected an empty plan, planned state differs from the state:\nplanned: %s\nstate:   %s", plan.Planned, state)
	}
}

// testScorecardGroupCompatible mimics Terraform core's consistency check of the state returned by apply.
func testScorecardGroupCompatible(planned, actual tftypes.Value, where string) error {
	if !planned.IsKnown() {
		return nil
	}
	if planned.IsNull() != actual.IsNull() || !actual.IsKnown() {
		return fmt.Errorf("%s: planned %s, got %s", where, planned, actual)
	}
	if planned.IsNull() {
		return nil
	}
	switch {
	case planned.Type().Is(tftypes.Object{}):
		var p, a map[string]tftypes.Value
		_ = planned.As(&p)
		_ = actual.As(&a)
		for name, pv := range p {
			if err := testScorecardGroupCompatible(pv, a[name], where+"."+name); err != nil {
				return err
			}
		}
	case planned.Type().Is(tftypes.List{}):
		var p, a []tftypes.Value
		_ = planned.As(&p)
		_ = actual.As(&a)
		if len(p) != len(a) {
			return fmt.Errorf("%s: planned %d elements, got %d", where, len(p), len(a))
		}
		for i := range p {
			if err := testScorecardGroupCompatible(p[i], a[i], fmt.Sprintf("%s[%d]", where, i)); err != nil {
				return err
			}
		}
	case planned.Type().Is(tftypes.Set{}):
		var p, a []tftypes.Value
		_ = planned.As(&p)
		_ = actual.As(&a)
		if len(p) != len(a) {
			return fmt.Errorf("%s: planned %d elements, got %d", where, len(p), len(a))
		}
		for i := range p {
			found := false
			for j := range a {
				if testScorecardGroupCompatible(p[i], a[j], fmt.Sprintf("%s[%d]", where, i)) == nil {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%s: no element of %s is compatible with the planned element %s", where, actual, p[i])
			}
		}
	case planned.Type().Is(tftypes.Map{}):
		var p, a map[string]tftypes.Value
		_ = planned.As(&p)
		_ = actual.As(&a)
		if len(p) != len(a) {
			return fmt.Errorf("%s: planned %d elements, got %d", where, len(p), len(a))
		}
		for key, pv := range p {
			if err := testScorecardGroupCompatible(pv, a[key], where+"."+key); err != nil {
				return err
			}
		}
	default:
		if !planned.Equal(actual) {
			return fmt.Errorf("%s: planned %s, got %s", where, planned, actual)
		}
	}
	return nil
}

// ---- configuration builders ----

func testScorecardGroupLevels() []any {
	return []any{
		map[string]any{"title": "Basic", "color": "blue"},
		map[string]any{"title": "Gold", "color": "gold"},
	}
}

func testScorecardGroupRule(identifier, level, condition string) map[string]any {
	return map[string]any{
		"identifier": identifier,
		"title":      "Rule " + identifier,
		"level":      level,
		"query":      map[string]any{"combinator": "and", "conditions": []any{condition}},
	}
}

const (
	testScorecardGroupOwnerCondition = `{"property":"owner","operator":"isNotEmpty"}`
	testScorecardGroupTierCondition  = `{"property":"tier","operator":"=","value":"gold"}`
)

// testScorecardGroupShared is a minimal shared configuration.
func testScorecardGroupShared(identifier string) map[string]any {
	return map[string]any{
		"identifier": identifier,
		"title":      "Production readiness",
		"levels":     testScorecardGroupLevels(),
		"blueprints": []any{"service", "team"},
		"rules":      []any{testScorecardGroupRule("has-owner", "Basic", testScorecardGroupOwnerCondition)},
	}
}

// testScorecardGroupPerBlueprint is a minimal per-blueprint configuration with different rules.
func testScorecardGroupPerBlueprint(identifier string) map[string]any {
	return map[string]any{
		"identifier": identifier,
		"title":      "Production readiness",
		"levels":     testScorecardGroupLevels(),
		"scorecards": map[string]any{
			"service": map[string]any{"rules": []any{testScorecardGroupRule("has-owner", "Basic", testScorecardGroupOwnerCondition)}},
			"team":    map[string]any{"rules": []any{testScorecardGroupRule("has-tier", "Gold", testScorecardGroupTierCondition)}},
		},
	}
}

func testScorecardGroupAttr(t *testing.T, state tftypes.Value, name string) any {
	t.Helper()
	var attrs map[string]tftypes.Value
	if err := state.As(&attrs); err != nil {
		t.Fatal(err)
	}
	return testScorecardGroupGo(t, attrs[name])
}

func testScorecardGroupBody(t *testing.T, call testScorecardGroupCall) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		t.Fatalf("decoding the body of %s %s: %v (%s)", call.Method, call.Path, err, call.Body)
	}
	return body
}

func testScorecardGroupJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
