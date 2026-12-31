// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const searchProbeToken = "probe-secret-token"

// searchProbeRequest is one request the probe server received.
type searchProbeRequest struct {
	Method string
	Path   string
	Query  url.Values
	Raw    string
	Body   string
}

// searchProbe drives the real provider through the protocol server against one httptest server.
type searchProbe struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	dsType   tftypes.Object
	mu       sync.Mutex
	requests []searchProbeRequest
}

// newSearchProbe configures the provider with base_url = the test server and a static token. respond writes the
// answer; it receives the 1-based request number.
func newSearchProbe(t *testing.T, respond func(w http.ResponseWriter, n int)) *searchProbe {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	t.Setenv("PORT_BASE_URL", "")

	probe := &searchProbe{t: t}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		probe.mu.Lock()
		probe.requests = append(probe.requests, searchProbeRequest{
			Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Raw: r.URL.RawQuery, Body: string(body),
		})
		n := len(probe.requests)
		probe.mu.Unlock()
		respond(w, n)
	}))
	t.Cleanup(srv.Close)

	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	ctx := context.Background()
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil || len(schemas.Diagnostics) != 0 {
		t.Fatalf("GetProviderSchema: %v %v", err, schemas.Diagnostics)
	}
	providerType := schemas.Provider.ValueType().(tftypes.Object)
	providerConfig := map[string]tftypes.Value{}
	for name, typ := range providerType.AttributeTypes {
		providerConfig[name] = tftypes.NewValue(typ, nil)
	}
	providerConfig["base_url"] = tftypes.NewValue(tftypes.String, srv.URL)
	providerConfig["token"] = tftypes.NewValue(tftypes.String, searchProbeToken)
	dv, err := tfprotov6.NewDynamicValue(providerType, tftypes.NewValue(providerType, providerConfig))
	if err != nil {
		t.Fatalf("provider config: %v", err)
	}
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &dv})
	if err != nil || len(configured.Diagnostics) != 0 {
		t.Fatalf("ConfigureProvider: %v %v", err, configured.Diagnostics)
	}

	probe.server = server
	probe.dsType = schemas.DataSourceSchemas["port_search"].ValueType().(tftypes.Object)
	return probe
}

func (p *searchProbe) recorded() []searchProbeRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]searchProbeRequest(nil), p.requests...)
}

func (p *searchProbe) config(values map[string]tftypes.Value) *tfprotov6.DynamicValue {
	p.t.Helper()
	all := map[string]tftypes.Value{}
	for name, typ := range p.dsType.AttributeTypes {
		all[name] = tftypes.NewValue(typ, nil)
	}
	for name, v := range values {
		all[name] = v
	}
	dv, err := tfprotov6.NewDynamicValue(p.dsType, tftypes.NewValue(p.dsType, all))
	if err != nil {
		p.t.Fatalf("data source config: %v", err)
	}
	return &dv
}

func (p *searchProbe) validate(values map[string]tftypes.Value) []*tfprotov6.Diagnostic {
	p.t.Helper()
	resp, err := p.server.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{
		TypeName: "port_search", Config: p.config(values),
	})
	if err != nil {
		p.t.Fatalf("ValidateDataResourceConfig: %v", err)
	}
	return resp.Diagnostics
}

func (p *searchProbe) read(values map[string]tftypes.Value) *tfprotov6.ReadDataSourceResponse {
	p.t.Helper()
	resp, err := p.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_search", Config: p.config(values),
	})
	if err != nil {
		p.t.Fatalf("ReadDataSource: %v", err)
	}
	return resp
}

func (p *searchProbe) state(resp *tfprotov6.ReadDataSourceResponse) map[string]tftypes.Value {
	p.t.Helper()
	if resp.State == nil {
		p.t.Fatalf("no state returned; diagnostics: %v", resp.Diagnostics)
	}
	value, err := resp.State.Unmarshal(p.dsType)
	if err != nil {
		p.t.Fatalf("state: %v", err)
	}
	out := map[string]tftypes.Value{}
	if err := value.As(&out); err != nil {
		p.t.Fatalf("state as object: %v", err)
	}
	return out
}

func searchProbeString(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

func searchProbeStrings(values ...string) tftypes.Value {
	elements := make([]tftypes.Value, 0, len(values))
	for _, v := range values {
		elements = append(elements, searchProbeString(v))
	}
	return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, elements)
}

func searchProbeErrors(diags []*tfprotov6.Diagnostic) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d)
		}
	}
	return out
}

func searchProbeDiagText(diags []*tfprotov6.Diagnostic) string {
	var parts []string
	for _, d := range diags {
		parts = append(parts, d.Summary+" "+d.Detail)
	}
	return strings.Join(parts, "\n")
}

const searchProbeRules = `[{"property":"$blueprint","operator":"=","value":"service"}]`

const searchProbeOK = `{"ok":true,"entities":[
  {"identifier":"b","blueprint":"service","title":"B","team":["t2","t1"],"properties":{"name":"B","gone":null},"relations":{}},
  {"identifier":"a","blueprint":"service","title":"A","properties":{"name":"A"}}
],"matchingBlueprints":["service"],"failedBlueprints":[]}`

func searchProbeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// V-P1
func TestReviewSearch_MinimalConfig(t *testing.T) {
	probe := newSearchProbe(t, func(w http.ResponseWriter, _ int) { searchProbeJSON(w, http.StatusOK, searchProbeOK) })
	minimal := map[string]tftypes.Value{
		"combinator": searchProbeString("and"),
		"rules":      searchProbeString(searchProbeRules),
	}

	if diags := probe.validate(minimal); len(diags) != 0 {
		t.Fatalf("a config with only combinator and rules must validate: %v", searchProbeDiagText(diags))
	}
	if n := len(probe.recorded()); n != 0 {
		t.Fatalf("validation sent %d requests, want 0", n)
	}

	resp := probe.read(minimal)
	if errs := searchProbeErrors(resp.Diagnostics); len(errs) != 0 {
		t.Fatalf("read: %v", searchProbeDiagText(errs))
	}
	requests := probe.recorded()
	if len(requests) != 1 || requests[0].Raw != "" {
		t.Fatalf("requests = %+v, want one request with no query string", requests)
	}

	state := probe.state(resp)
	for _, name := range []string{"entities", "matching_blueprints"} {
		if !state[name].IsFullyKnown() || state[name].IsNull() {
			t.Errorf("%s = %v, want a known value", name, state[name])
		}
	}
	for _, name := range []string{"include", "exclude", "exclude_calculated_properties", "attach_title_to_relation"} {
		if !state[name].IsNull() {
			t.Errorf("%s = %v, want null (no provider default)", name, state[name])
		}
	}
}

// V-P2
func TestReviewSearch_RequestShape(t *testing.T) {
	probe := newSearchProbe(t, func(w http.ResponseWriter, _ int) { searchProbeJSON(w, http.StatusOK, searchProbeOK) })
	resp := probe.read(map[string]tftypes.Value{
		"combinator":                    searchProbeString("or"),
		"rules":                         searchProbeString(searchProbeRules),
		"include":                       searchProbeStrings("identifier", "properties.name"),
		"exclude":                       searchProbeStrings("icon"),
		"exclude_calculated_properties": tftypes.NewValue(tftypes.Bool, true),
		"attach_title_to_relation":      tftypes.NewValue(tftypes.Bool, false),
	})
	if errs := searchProbeErrors(resp.Diagnostics); len(errs) != 0 {
		t.Fatalf("read: %v", searchProbeDiagText(errs))
	}
	requests := probe.recorded()
	if len(requests) != 1 {
		t.Fatalf("requests = %+v, want exactly one (no blueprint read, no other route)", requests)
	}
	r := requests[0]
	if r.Method != http.MethodPost || r.Path != "/v1/entities/search" {
		t.Errorf("request = %s %s", r.Method, r.Path)
	}
	if got := r.Query["include"]; len(got) != 2 || got[0] != "identifier" || got[1] != "properties.name" {
		t.Errorf("include = %v", got)
	}
	if !strings.Contains(r.Raw, "include=identifier&include=properties.name") {
		t.Errorf("raw query %q does not repeat include", r.Raw)
	}
	if r.Query.Get("exclude") != "icon" || r.Query.Get("exclude_calculated_properties") != "true" || r.Query.Get("attach_title_to_relation") != "false" {
		t.Errorf("query = %v", r.Query)
	}
	want := `{"combinator":"or","rules":[{"property":"$blueprint","operator":"=","value":"service"}]}`
	if r.Body != want {
		t.Errorf("body = %s, want %s", r.Body, want)
	}
}

// V-P3
func TestReviewSearch_ReadDeterminism(t *testing.T) {
	first := `{"ok":true,"matchingBlueprints":["service"],"entities":[
	  {"identifier":"b","blueprint":"service","title":"B","team":["t2","t1"],"properties":{"name":"B","count":1.0,"gone":null},"relations":{"owner":"x","none":null}},
	  {"identifier":"a","blueprint":"service","properties":{"name":"A"}}]}`
	second := `{"matchingBlueprints":["service"],"ok":true,"entities":[
	  {"properties":{"name":"A"},"blueprint":"service","identifier":"a"},
	  {"relations":{"none":null,"owner":"x"},"properties":{"gone":null,"count":1.0,"name":"B"},"team":["t1","t2"],"title":"B","blueprint":"service","identifier":"b"}]}`
	probe := newSearchProbe(t, func(w http.ResponseWriter, n int) {
		if n == 1 {
			searchProbeJSON(w, http.StatusOK, first)
			return
		}
		searchProbeJSON(w, http.StatusOK, second)
	})
	config := map[string]tftypes.Value{"combinator": searchProbeString("and"), "rules": searchProbeString(searchProbeRules)}
	a, b := probe.read(config), probe.read(config)
	if probe.state(a) == nil || probe.state(b) == nil {
		t.Fatal("missing state")
	}
	if !bytes.Equal(a.State.MsgPack, b.State.MsgPack) {
		t.Errorf("states differ between two reads of the same entities in a different order")
	}
}

// V-P4
func TestReviewSearch_ZeroAndPartial(t *testing.T) {
	t.Run("zero matches", func(t *testing.T) {
		probe := newSearchProbe(t, func(w http.ResponseWriter, _ int) {
			searchProbeJSON(w, http.StatusOK, `{"ok":true,"entities":[],"matchingBlueprints":[],"failedBlueprints":[]}`)
		})
		resp := probe.read(map[string]tftypes.Value{"combinator": searchProbeString("and"), "rules": searchProbeString(searchProbeRules)})
		if len(resp.Diagnostics) != 0 {
			t.Fatalf("diagnostics: %v", searchProbeDiagText(resp.Diagnostics))
		}
		state := probe.state(resp)
		for _, name := range []string{"entities", "matching_blueprints"} {
			var elements []tftypes.Value
			if state[name].IsNull() || state[name].As(&elements) != nil || len(elements) != 0 {
				t.Errorf("%s = %v, want an empty list", name, state[name])
			}
		}
	})

	t.Run("failed blueprints", func(t *testing.T) {
		probe := newSearchProbe(t, func(w http.ResponseWriter, _ int) {
			searchProbeJSON(w, http.StatusOK, `{"ok":true,"entities":[{"identifier":"a"}],"matchingBlueprints":["x"],"failedBlueprints":["broken_one","broken_two"]}`)
		})
		resp := probe.read(map[string]tftypes.Value{"combinator": searchProbeString("and"), "rules": searchProbeString(searchProbeRules)})
		errs := searchProbeErrors(resp.Diagnostics)
		if len(errs) == 0 {
			t.Fatal("a failed blueprint must fail the read")
		}
		text := searchProbeDiagText(errs)
		if !strings.Contains(text, "broken_one") || !strings.Contains(text, "broken_two") {
			t.Errorf("error %q does not name the failed blueprints", text)
		}
		if resp.State != nil {
			state := probe.state(resp)
			if !state["entities"].IsNull() {
				t.Errorf("entities = %v, want no result", state["entities"])
			}
		}
	})
}

// V-P5
func TestReviewSearch_ErrorMapping(t *testing.T) {
	tests := []struct {
		status    int
		message   string
		attribute bool
		contains  string
	}{
		{http.StatusUnauthorized, "token expired", false, ""},
		{http.StatusNotFound, "blueprint nope was not found", true, ""},
		{http.StatusRequestEntityTooLarge, "payload too large", true, "1 MiB"},
		{http.StatusUnprocessableEntity, "rules[0].operator is invalid", true, ""},
		{http.StatusInternalServerError, "internal failure", false, ""},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			probe := newSearchProbe(t, func(w http.ResponseWriter, _ int) {
				w.Header().Set("X-Trace-Id", "trace-probe-1")
				searchProbeJSON(w, tt.status, `{"ok":false,"error":"x","message":"`+tt.message+`"}`)
			})
			resp := probe.read(map[string]tftypes.Value{"combinator": searchProbeString("and"), "rules": searchProbeString(searchProbeRules)})
			errs := searchProbeErrors(resp.Diagnostics)
			if len(errs) != 1 {
				t.Fatalf("errors = %v", searchProbeDiagText(resp.Diagnostics))
			}
			d := errs[0]
			text := d.Summary + " " + d.Detail
			for _, want := range []string{tt.message, strconv.Itoa(tt.status), "trace-probe-1"} {
				if !strings.Contains(text, want) {
					t.Errorf("diagnostic %q lacks %q", text, want)
				}
			}
			if tt.contains != "" && !strings.Contains(text, tt.contains) {
				t.Errorf("diagnostic %q lacks %q", text, tt.contains)
			}
			if tt.attribute {
				if d.Attribute == nil || !d.Attribute.Equal(tftypes.NewAttributePath().WithAttributeName("rules")) {
					t.Errorf("attribute = %v, want rules", d.Attribute)
				}
			} else if d.Attribute != nil {
				t.Errorf("attribute = %v, want none", d.Attribute)
			}
			if strings.Contains(text, searchProbeToken) {
				t.Errorf("diagnostic leaks the token")
			}
			if n := len(probe.recorded()); n != 1 {
				t.Errorf("requests = %d, want 1", n)
			}
		})
	}

	t.Run("429 then 200", func(t *testing.T) {
		probe := newSearchProbe(t, func(w http.ResponseWriter, n int) {
			if n == 1 {
				w.Header().Set("Retry-After", "0")
				searchProbeJSON(w, http.StatusTooManyRequests, `{"ok":false,"error":"rate_limited","message":"slow down"}`)
				return
			}
			searchProbeJSON(w, http.StatusOK, searchProbeOK)
		})
		resp := probe.read(map[string]tftypes.Value{"combinator": searchProbeString("and"), "rules": searchProbeString(searchProbeRules)})
		if errs := searchProbeErrors(resp.Diagnostics); len(errs) != 0 {
			t.Fatalf("read after 429: %v", searchProbeDiagText(errs))
		}
		if n := len(probe.recorded()); n != 2 {
			t.Errorf("requests = %d, want 2", n)
		}
	})
}

// V-P6
func TestReviewSearch_PlanTimeValidation(t *testing.T) {
	probe := newSearchProbe(t, func(w http.ResponseWriter, _ int) {
		t.Error("plan-time validation must not call Port")
		searchProbeJSON(w, http.StatusOK, searchProbeOK)
	})
	good := map[string]tftypes.Value{"combinator": searchProbeString("and"), "rules": searchProbeString(searchProbeRules)}
	with := func(overrides map[string]tftypes.Value) map[string]tftypes.Value {
		out := map[string]tftypes.Value{}
		for k, v := range good {
			out[k] = v
		}
		for k, v := range overrides {
			out[k] = v
		}
		return out
	}

	if diags := probe.validate(good); len(diags) != 0 {
		t.Fatalf("a valid config was rejected: %v", searchProbeDiagText(diags))
	}
	rejected := map[string]map[string]tftypes.Value{
		"combinator xor":        with(map[string]tftypes.Value{"combinator": searchProbeString("xor")}),
		"rules is an object":    with(map[string]tftypes.Value{"rules": searchProbeString("{}")}),
		"rules is not json":     with(map[string]tftypes.Value{"rules": searchProbeString("not json")}),
		"string rule extra key": with(map[string]tftypes.Value{"rules": searchProbeString(`[{"property":"a","operator":"=","value":"b","foo":1}]`)}),
		"include is empty":      with(map[string]tftypes.Value{"include": searchProbeStrings()}),
		"exclude has empty":     with(map[string]tftypes.Value{"exclude": searchProbeStrings("")}),
	}
	for name, config := range rejected {
		if errs := searchProbeErrors(probe.validate(config)); len(errs) == 0 {
			t.Errorf("%s: expected a validation error", name)
		}
	}

	unknownRules := with(map[string]tftypes.Value{"rules": tftypes.NewValue(tftypes.String, tftypes.UnknownValue)})
	if diags := probe.validate(unknownRules); len(diags) != 0 {
		t.Errorf("an unknown rules value must validate clean: %v", searchProbeDiagText(diags))
	}
	if n := len(probe.recorded()); n != 0 {
		t.Errorf("validation sent %d requests, want 0", n)
	}
}
