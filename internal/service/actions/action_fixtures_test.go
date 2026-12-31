// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// ---- values: Go maps to and from tftypes

// actionUnknownValue marks a value as unknown in actionTF.
type actionUnknownValue struct{}

// actionTF builds a tftypes value of typ from nested Go values: nil is null, a map is an object or map (keys not in an
// object type panic, so a typo in a fixture fails loudly), a slice is a list or set.
func actionTF(typ tftypes.Type, v any) tftypes.Value {
	if _, ok := v.(actionUnknownValue); ok {
		return tftypes.NewValue(typ, tftypes.UnknownValue)
	}
	if v == nil {
		return tftypes.NewValue(typ, nil)
	}
	switch {
	case typ.Is(tftypes.String):
		return tftypes.NewValue(typ, v.(string))
	case typ.Is(tftypes.Bool):
		return tftypes.NewValue(typ, v.(bool))
	case typ.Is(tftypes.Object{}):
		obj := typ.(tftypes.Object)
		given := v.(map[string]any)
		for key := range given {
			if _, ok := obj.AttributeTypes[key]; !ok {
				panic(fmt.Sprintf("fixture sets %q, which the schema does not have", key))
			}
		}
		values := make(map[string]tftypes.Value, len(obj.AttributeTypes))
		for name, attrType := range obj.AttributeTypes {
			values[name] = actionTF(attrType, given[name])
		}
		return tftypes.NewValue(typ, values)
	case typ.Is(tftypes.Map{}):
		elem := typ.(tftypes.Map).ElementType
		values := map[string]tftypes.Value{}
		for key, item := range v.(map[string]any) {
			values[key] = actionTF(elem, item)
		}
		return tftypes.NewValue(typ, values)
	case typ.Is(tftypes.List{}):
		elem := typ.(tftypes.List).ElementType
		values := []tftypes.Value{}
		for _, item := range v.([]any) {
			values = append(values, actionTF(elem, item))
		}
		return tftypes.NewValue(typ, values)
	case typ.Is(tftypes.Set{}):
		elem := typ.(tftypes.Set).ElementType
		values := []tftypes.Value{}
		for _, item := range v.([]any) {
			values = append(values, actionTF(elem, item))
		}
		return tftypes.NewValue(typ, values)
	}
	panic(fmt.Sprintf("actionTF: unsupported type %s", typ))
}

// actionGo converts a tftypes value to nested Go values: null is nil, unknown is actionUnknownValue{}.
func actionGo(v tftypes.Value) any {
	if !v.IsKnown() {
		return actionUnknownValue{}
	}
	if v.IsNull() {
		return nil
	}
	switch {
	case v.Type().Is(tftypes.String):
		var s string
		_ = v.As(&s)
		return s
	case v.Type().Is(tftypes.Bool):
		var b bool
		_ = v.As(&b)
		return b
	case v.Type().Is(tftypes.Object{}), v.Type().Is(tftypes.Map{}):
		var m map[string]tftypes.Value
		_ = v.As(&m)
		out := make(map[string]any, len(m))
		for key, item := range m {
			out[key] = actionGo(item)
		}
		return out
	default:
		var l []tftypes.Value
		_ = v.As(&l)
		out := make([]any, 0, len(l))
		for _, item := range l {
			out = append(out, actionGo(item))
		}
		return out
	}
}

func actionJSONDoc(t testing.TB, doc string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("fixture is not a JSON object: %v\n%s", err, doc)
	}
	return v
}

// ---- fixtures

// actionFixture is one resource configuration with the request body Port must receive for it.
type actionFixture struct {
	name   string
	config map[string]any
	body   string
	// keepsEmpty marks a fixture that configures an empty list: it stays empty while prior state holds it, and reads as
	// null when there is no prior (import, data source, list).
	keepsEmpty bool
}

func actionFixtures() []actionFixture {
	inputs := func(extra map[string]any) map[string]any {
		ui := map[string]any{"properties": map[string]any{
			"name": `{"type":"string","title":"Name"}`,
			"env":  `{"type":"string","enum":["dev","prod"]}`,
		}}
		for k, v := range extra {
			ui[k] = v
		}
		return ui
	}
	selfService := func(op string, extra map[string]any, ui map[string]any) map[string]any {
		ss := map[string]any{"operation": op, "blueprint_identifier": "example-blueprint", "user_inputs": ui}
		for k, v := range extra {
			ss[k] = v
		}
		return map[string]any{"self_service": ss}
	}
	automation := func(event map[string]any, extra map[string]any) map[string]any {
		a := map[string]any{"event": event}
		for k, v := range extra {
			a[k] = v
		}
		return map[string]any{"automation": a}
	}
	const props = `"properties":{"env":{"enum":["dev","prod"],"type":"string"},"name":{"title":"Name","type":"string"}}`

	fixtures := []actionFixture{
		{
			name: "self_service_create_kafka",
			config: map[string]any{
				"identifier":        "example-create",
				"trigger":           selfService("CREATE", nil, inputs(nil)),
				"invocation_method": map[string]any{"kafka": map[string]any{}},
			},
			body: `{"identifier":"example-create","trigger":{"type":"self-service","operation":"CREATE","blueprintIdentifier":"example-blueprint","userInputs":{` + props + `}},"invocationMethod":{"type":"KAFKA"}}`,
		},
		{
			name: "self_service_day2_webhook_order_approval",
			config: map[string]any{
				"identifier":  "example-day2",
				"title":       "Example day-2",
				"icon":        "Cloud",
				"description": "Runs on a service.",
				"trigger": selfService("DAY-2", map[string]any{
					"action_card_button_text":    "Open",
					"execute_action_button_text": "Run now",
					"condition":                  `{"type":"SEARCH","combinator":"and","rules":[{"property":"status","operator":"=","value":"active"}]}`,
				}, inputs(map[string]any{"required": `["env"]`, "order": []any{"env", "name"}})),
				"invocation_method": map[string]any{"webhook": map[string]any{
					"url": "https://example.com/hook", "method": "POST", "agent": "true", "synchronized": "false",
					"headers": map[string]any{"X-Example": "yes"},
					"body":    `{"env":"{{ .inputs.env }}"}`,
				}},
				"required_approval":         map[string]any{"user_s": map[string]any{"type": "ALL"}},
				"approval_notification":     map[string]any{"webhook": map[string]any{"url": "https://example.com/approvals", "format": "slack"}},
				"publish":                   false,
				"allow_anyone_to_view_runs": true,
			},
			body: `{"identifier":"example-day2","title":"Example day-2","icon":"Cloud","description":"Runs on a service.",` +
				`"trigger":{"type":"self-service","operation":"DAY-2","blueprintIdentifier":"example-blueprint","actionCardButtonText":"Open","executeActionButtonText":"Run now",` +
				`"condition":{"type":"SEARCH","combinator":"and","rules":[{"property":"status","operator":"=","value":"active"}]},` +
				`"userInputs":{` + props + `,"required":["env"],"order":["env","name"]}},` +
				`"invocationMethod":{"type":"WEBHOOK","url":"https://example.com/hook","method":"POST","agent":true,"synchronized":false,"headers":{"X-Example":"yes"},"body":{"env":"{{ .inputs.env }}"}},` +
				`"requiredApproval":{"type":"ALL"},"approvalNotification":{"type":"webhook","url":"https://example.com/approvals","format":"slack"},` +
				`"publish":false,"allowAnyoneToViewRuns":true}`,
		},
		{
			name: "self_service_delete_steps_github",
			config: map[string]any{
				"identifier": "example-delete",
				"trigger": selfService("DELETE", nil, inputs(map[string]any{
					"steps": []any{map[string]any{"title": "Basics", "order": []any{"env", "name"}, "visible": "true"}},
					"titles": map[string]any{"env": map[string]any{
						"title": "Environment", "description": "Where it runs", "visible": `{"jqQuery":".inputs.name == \"x\""}`,
					}},
				})),
				"invocation_method": map[string]any{"github": map[string]any{
					"org": "example-org", "repo": "example-repo", "workflow": "deploy.yml",
					"workflow_inputs": `{"env":"{{ .inputs.env }}"}`, "report_workflow_status": "true",
				}},
				"required_approval":     map[string]any{"boolean": true},
				"approval_notification": map[string]any{"none": map[string]any{}},
			},
			body: `{"identifier":"example-delete","trigger":{"type":"self-service","operation":"DELETE","blueprintIdentifier":"example-blueprint","userInputs":{` + props +
				`,"steps":[{"title":"Basics","order":["env","name"],"visible":true}],"titles":{"env":{"title":"Environment","description":"Where it runs","visible":{"jqQuery":".inputs.name == \"x\""}}}}},` +
				`"invocationMethod":{"type":"GITHUB","org":"example-org","repo":"example-repo","workflow":"deploy.yml","workflowInputs":{"env":"{{ .inputs.env }}"},"reportWorkflowStatus":true},` +
				`"requiredApproval":true,"approvalNotification":{"type":"none"}}`,
		},
		{
			name: "automation_entity_updated_gitlab",
			config: map[string]any{
				"identifier": "example-automation-gitlab",
				"trigger": automation(map[string]any{"type": "ENTITY_UPDATED", "blueprint_identifier": "example-blueprint"},
					map[string]any{"condition": map[string]any{"expressions": []any{".diff.after.status == \"ready\""}, "combinator": "or"}}),
				"invocation_method": map[string]any{"gitlab": map[string]any{
					"project_name": "example-project", "group_name": "example-group", "default_ref": "main",
					"pipeline_variables": `{"ENV":"prod"}`,
				}},
				"approval_notification": map[string]any{"email": map[string]any{}},
			},
			body: `{"identifier":"example-automation-gitlab","trigger":{"type":"automation","event":{"type":"ENTITY_UPDATED","blueprintIdentifier":"example-blueprint"},` +
				`"condition":{"type":"JQ","expressions":[".diff.after.status == \"ready\""],"combinator":"or"}},` +
				`"invocationMethod":{"type":"GITLAB","projectName":"example-project","groupName":"example-group","defaultRef":"main","pipelineVariables":{"ENV":"prod"}},` +
				`"approvalNotification":{"type":"email"}}`,
		},
		{
			name:       "automation_timer_azure_devops",
			keepsEmpty: true,
			config: map[string]any{
				"identifier": "example-automation-timer",
				"trigger": automation(map[string]any{"type": "TIMER_PROPERTY_EXPIRED", "blueprint_identifier": "example-blueprint", "property_identifier": "ttl"},
					map[string]any{"condition": map[string]any{"expressions": []any{}}}),
				"invocation_method": map[string]any{"azure_devops": map[string]any{
					"webhook": "example-hook", "org": "example-org", "payload": `{"entity":"{{ .event.diff.after }}"}`,
				}},
			},
			body: `{"identifier":"example-automation-timer","trigger":{"type":"automation","event":{"type":"TIMER_PROPERTY_EXPIRED","blueprintIdentifier":"example-blueprint","propertyIdentifier":"ttl"},` +
				`"condition":{"type":"JQ","expressions":[]}},` +
				`"invocationMethod":{"type":"AZURE_DEVOPS","webhook":"example-hook","org":"example-org","payload":{"entity":"{{ .event.diff.after }}"}}}`,
		},
		{
			name: "automation_run_updated_upsert_entity",
			config: map[string]any{
				"identifier":        "example-automation-run",
				"trigger":           automation(map[string]any{"type": "RUN_UPDATED", "action_identifier": "example-day2"}, nil),
				"invocation_method": map[string]any{"upsert_entity": map[string]any{"blueprint_identifier": "example-blueprint", "mapping": `{"identifier":"example","properties":{"status":"done"}}`}},
			},
			body: `{"identifier":"example-automation-run","trigger":{"type":"automation","event":{"type":"RUN_UPDATED","actionIdentifier":"example-day2"}},` +
				`"invocationMethod":{"type":"UPSERT_ENTITY","blueprintIdentifier":"example-blueprint","mapping":{"identifier":"example","properties":{"status":"done"}}}}`,
		},
		{
			name: "automation_any_run_change_integration_action",
			config: map[string]any{
				"identifier":        "example-automation-integration",
				"trigger":           automation(map[string]any{"type": "ANY_RUN_CHANGE", "action_identifier": "example-day2"}, nil),
				"invocation_method": map[string]any{"integration_action": map[string]any{"installation_id": "example-installation", "integration_action_type": "trigger_pipeline", "integration_action_execution_properties": `{"branch":"main"}`}},
			},
			body: `{"identifier":"example-automation-integration","trigger":{"type":"automation","event":{"type":"ANY_RUN_CHANGE","actionIdentifier":"example-day2"}},` +
				`"invocationMethod":{"type":"INTEGRATION_ACTION","installationId":"example-installation","integrationActionType":"trigger_pipeline","integrationActionExecutionProperties":{"branch":"main"}}}`,
		},
	}
	for _, event := range []string{"ENTITY_CREATED", "ENTITY_DELETED", "ANY_ENTITY_CHANGE"} {
		fixtures = append(fixtures, actionFixture{
			name: "automation_" + strings.ToLower(event) + "_kafka_payload",
			config: map[string]any{
				"identifier":        "example-" + strings.ToLower(strings.ReplaceAll(event, "_", "-")),
				"trigger":           automation(map[string]any{"type": event, "blueprint_identifier": "example-blueprint"}, nil),
				"invocation_method": map[string]any{"kafka": map[string]any{"payload": `{"entity":"{{ .event.diff }}"}`}},
			},
			body: `{"identifier":"example-` + strings.ToLower(strings.ReplaceAll(event, "_", "-")) + `","trigger":{"type":"automation","event":{"type":"` + event + `","blueprintIdentifier":"example-blueprint"}},` +
				`"invocationMethod":{"type":"KAFKA","payload":{"entity":"{{ .event.diff }}"}}}`,
		})
	}
	fixtures = append(fixtures, actionFixture{
		name: "automation_run_created_kafka",
		config: map[string]any{
			"identifier":        "example-automation-run-created",
			"trigger":           automation(map[string]any{"type": "RUN_CREATED", "action_identifier": "example-day2"}, nil),
			"invocation_method": map[string]any{"kafka": map[string]any{"payload": `[{"a":1}]`}},
		},
		body: `{"identifier":"example-automation-run-created","trigger":{"type":"automation","event":{"type":"RUN_CREATED","actionIdentifier":"example-day2"}},"invocationMethod":{"type":"KAFKA","payload":[{"a":1}]}}`,
	})
	// A self-service action with no inputs: the Required properties map is {}, never null, on every read path.
	fixtures = append(fixtures, actionFixture{
		name: "self_service_delete_no_inputs_kafka",
		config: map[string]any{
			"identifier":        "example-delete-no-inputs",
			"trigger":           selfService("DELETE", nil, map[string]any{"properties": map[string]any{}}),
			"invocation_method": map[string]any{"kafka": map[string]any{}},
		},
		body: `{"identifier":"example-delete-no-inputs","trigger":{"type":"self-service","operation":"DELETE","blueprintIdentifier":"example-blueprint","userInputs":{"properties":{}}},"invocationMethod":{"type":"KAFKA"}}`,
	})
	return fixtures
}

// actionServerView is what Port stores and returns for a request body: the body, the audit fields, and the values Port
// fills in when they are not sent.
func actionServerView(body map[string]any, existing map[string]any) map[string]any {
	out := map[string]any{}
	raw, _ := json.Marshal(body)
	_ = json.Unmarshal(raw, &out)
	identifier, _ := out["identifier"].(string)
	out["id"] = identifier
	out["createdAt"], out["createdBy"] = "2026-01-02T03:04:05.000Z", "example-user@example.com"
	if existing != nil {
		out["createdAt"], out["createdBy"] = existing["createdAt"], existing["createdBy"]
	}
	out["updatedAt"], out["updatedBy"] = "2026-02-03T04:05:06.000Z", "example-user@example.com"
	if _, ok := out["approvalNotification"]; !ok {
		out["approvalNotification"] = map[string]any{"type": "email"}
	}
	if _, ok := out["publish"]; !ok {
		out["publish"] = true
	}
	if _, ok := out["allowAnyoneToViewRuns"]; !ok {
		out["allowAnyoneToViewRuns"] = true
	}
	if trigger, ok := out["trigger"].(map[string]any); ok {
		if condition, ok := trigger["condition"].(map[string]any); ok && trigger["type"] == "automation" {
			if _, ok := condition["combinator"]; !ok {
				condition["combinator"] = "and" // observed in the G1 proof of TF-45: Port defaults the combinator
			}
		}
		if ui, ok := trigger["userInputs"].(map[string]any); ok {
			if _, ok := ui["required"]; !ok {
				ui["required"] = []any{}
			}
		}
	}
	return out
}

// ---- the fake Port API

type actionRecord struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   map[string]any
}

// actionFakePort is a stateful fake of /v1/actions. before, when set, may answer a request itself (return true).
type actionFakePort struct {
	mu       sync.Mutex
	actions  map[string]map[string]any
	requests []actionRecord
	before   func(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool
	// decorate, when set, edits the stored view of an action after Port's own additions (server fillers, drift).
	decorate func(view map[string]any)
}

func newActionFakePort() *actionFakePort {
	return &actionFakePort{actions: map[string]map[string]any{}}
}

func (f *actionFakePort) record(r *http.Request, raw []byte) {
	rec := actionRecord{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &rec.Body)
	}
	f.mu.Lock()
	f.requests = append(f.requests, rec)
	f.mu.Unlock()
}

func (f *actionFakePort) all() []actionRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]actionRecord(nil), f.requests...)
}

func (f *actionFakePort) count(method string) int {
	n := 0
	for _, r := range f.all() {
		if method == "" || r.Method == method {
			n++
		}
	}
	return n
}

// put stores an action as Port would hold it after the request body, without recording a request.
func (f *actionFakePort) put(body map[string]any) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	identifier, _ := body["identifier"].(string)
	view := actionServerView(body, f.actions[identifier])
	if f.decorate != nil {
		f.decorate(view)
	}
	f.actions[identifier] = view
	return view
}

func (f *actionFakePort) get(identifier string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.actions[identifier]
}

func actionWriteJSON(w http.ResponseWriter, status int, doc any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(doc)
}

func actionWriteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("X-Trace-Id", "trace-example")
	actionWriteJSON(w, status, map[string]any{"ok": false, "error": code, "message": message})
}

func (f *actionFakePort) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.record(r, raw)
	if f.before != nil && f.before(w, r, f) {
		return
	}
	const base = "/v1/actions"
	switch {
	case r.URL.Path == base && r.Method == http.MethodPost:
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			actionWriteError(w, http.StatusBadRequest, "bad_request", "the body is not JSON")
			return
		}
		identifier, _ := body["identifier"].(string)
		if f.get(identifier) != nil {
			actionWriteError(w, http.StatusConflict, "conflict", fmt.Sprintf("action %q already exists", identifier))
			return
		}
		actionWriteJSON(w, http.StatusCreated, map[string]any{"ok": true, "action": f.put(body)})
	case r.URL.Path == base && r.Method == http.MethodGet:
		f.mu.Lock()
		ids := make([]string, 0, len(f.actions))
		for id := range f.actions {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		list := make([]any, 0, len(ids))
		for _, id := range ids {
			list = append(list, f.actions[id])
		}
		f.mu.Unlock()
		actionWriteJSON(w, http.StatusOK, map[string]any{"ok": true, "actions": list})
	case strings.HasPrefix(r.URL.Path, base+"/"):
		identifier := strings.TrimPrefix(r.URL.Path, base+"/")
		existing := f.get(identifier)
		switch r.Method {
		case http.MethodGet:
			if existing == nil {
				actionWriteError(w, http.StatusNotFound, "not_found", fmt.Sprintf("action %q was not found", identifier))
				return
			}
			actionWriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": existing})
		case http.MethodPut:
			if existing == nil {
				actionWriteError(w, http.StatusNotFound, "not_found", fmt.Sprintf("action %q was not found", identifier))
				return
			}
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			actionWriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": f.put(body)})
		case http.MethodDelete:
			if existing == nil {
				actionWriteError(w, http.StatusNotFound, "not_found", fmt.Sprintf("action %q was not found", identifier))
				return
			}
			f.mu.Lock()
			delete(f.actions, identifier)
			f.mu.Unlock()
			actionWriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

// ---- the provider server

// actionHarness is a configured provider server in front of a fake Port API. It uses no Terraform binary and no
// credentials: the environment variables the provider reads are cleared for the test.
type actionHarness struct {
	t          *testing.T
	server     tfprotov6.ProviderServer
	fake       *actionFakePort
	schemas    *tfprotov6.GetProviderSchemaResponse
	resource   tftypes.Type
	dataSource tftypes.Type
	listSchema tftypes.Type
}

func newActionHarness(t *testing.T, fake *actionFakePort) *actionHarness {
	t.Helper()
	for _, name := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET", "PORT_TOKEN", "PORT_BASE_URL"} {
		t.Setenv(name, "")
	}
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)

	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	schemas, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	actionNoErrors(t, "GetProviderSchema", schemas.Diagnostics)
	providerType := schemas.Provider.ValueType()
	cfg := actionTF(providerType, map[string]any{"base_url": api.URL, "token": "test-token"})
	dv, err := tfprotov6.NewDynamicValue(providerType, cfg)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{Config: &dv})
	if err != nil {
		t.Fatalf("ConfigureProvider: %v", err)
	}
	actionNoErrors(t, "ConfigureProvider", resp.Diagnostics)
	h := &actionHarness{t: t, server: server, fake: fake, schemas: schemas}
	h.resource = schemas.ResourceSchemas["port_action"].ValueType()
	h.dataSource = schemas.DataSourceSchemas["port_action"].ValueType()
	h.listSchema = schemas.ListResourceSchemas["port_action"].ValueType()
	return h
}

func actionNoErrors(t testing.TB, call string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", call, d.Summary, d.Detail)
		}
	}
}

func actionErrorDiags(diags []*tfprotov6.Diagnostic) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d)
		}
	}
	return out
}

func actionDiagText(diags []*tfprotov6.Diagnostic) string {
	var parts []string
	for _, d := range diags {
		parts = append(parts, d.Summary+": "+d.Detail)
	}
	return strings.Join(parts, "\n")
}

// attributePath renders a diagnostic's attribute path as a.b.c.
func actionDiagPath(d *tfprotov6.Diagnostic) string {
	if d.Attribute == nil {
		return ""
	}
	var parts []string
	for _, step := range d.Attribute.Steps() {
		switch s := step.(type) {
		case tftypes.AttributeName:
			parts = append(parts, string(s))
		case tftypes.ElementKeyString:
			parts = append(parts, string(s))
		case tftypes.ElementKeyInt:
			parts = append(parts, fmt.Sprint(int64(s)))
		}
	}
	return strings.Join(parts, ".")
}

func (h *actionHarness) dynamic(typ tftypes.Type, v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &dv
}

func (h *actionHarness) config(values map[string]any) tftypes.Value {
	return actionTF(h.resource, values)
}

func (h *actionHarness) attrs(typ tftypes.Type, dv *tfprotov6.DynamicValue) map[string]tftypes.Value {
	h.t.Helper()
	if dv == nil {
		return nil
	}
	value, err := dv.Unmarshal(typ)
	if err != nil {
		h.t.Fatal(err)
	}
	if value.IsNull() {
		return nil
	}
	out := map[string]tftypes.Value{}
	if err := value.As(&out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *actionHarness) validate(cfg tftypes.Value) []*tfprotov6.Diagnostic {
	h.t.Helper()
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_action", Config: h.dynamic(h.resource, cfg),
	})
	if err != nil {
		h.t.Fatalf("ValidateResourceConfig: %v", err)
	}
	return resp.Diagnostics
}

// proposed mimics Terraform core: a computed attribute the configuration leaves null keeps its prior value, except the
// Optional+Computed nested attribute approval_notification, which core proposes as null (observed with Terraform 1.12.2
// and 1.17.2 in the TestAccPortAction_automation run of TF-45).
func (h *actionHarness) proposed(prior, cfg tftypes.Value) tftypes.Value {
	if prior.IsNull() {
		return cfg
	}
	var priorAttrs, cfgAttrs map[string]tftypes.Value
	_ = prior.As(&priorAttrs)
	_ = cfg.As(&cfgAttrs)
	out := map[string]tftypes.Value{}
	for name, v := range cfgAttrs {
		out[name] = v
		switch name {
		case "created_at", "created_by", "updated_at", "updated_by", "publish", "allow_anyone_to_view_runs":
			if v.IsNull() {
				out[name] = priorAttrs[name]
			}
		}
	}
	// An Optional+Computed attribute nested in a configured object also keeps its prior value when the configuration
	// leaves it null: the automation condition combinator.
	combinator := tftypes.NewAttributePath().WithAttributeName("trigger").WithAttributeName("automation").
		WithAttributeName("condition").WithAttributeName("combinator")
	if kept, _, err := tftypes.WalkAttributePath(prior, combinator); err == nil {
		if keptValue, ok := kept.(tftypes.Value); ok && !keptValue.IsNull() {
			trigger, err := tftypes.Transform(out["trigger"], func(p *tftypes.AttributePath, v tftypes.Value) (tftypes.Value, error) {
				if p.Equal(tftypes.NewAttributePath().WithAttributeName("automation").WithAttributeName("condition").WithAttributeName("combinator")) && v.IsNull() {
					return keptValue, nil
				}
				return v, nil
			})
			if err == nil {
				out["trigger"] = trigger
			}
		}
	}
	return tftypes.NewValue(h.resource, out)
}

func (h *actionHarness) plan(prior, cfg tftypes.Value) *tfprotov6.PlanResourceChangeResponse {
	h.t.Helper()
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_action",
		PriorState:       h.dynamic(h.resource, prior),
		ProposedNewState: h.dynamic(h.resource, h.proposed(prior, cfg)),
		Config:           h.dynamic(h.resource, cfg),
	})
	if err != nil {
		h.t.Fatalf("PlanResourceChange: %v", err)
	}
	return resp
}

func (h *actionHarness) apply(prior, cfg tftypes.Value, plan *tfprotov6.PlanResourceChangeResponse) *tfprotov6.ApplyResourceChangeResponse {
	h.t.Helper()
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_action",
		PriorState:     h.dynamic(h.resource, prior),
		PlannedState:   plan.PlannedState,
		Config:         h.dynamic(h.resource, cfg),
		PlannedPrivate: plan.PlannedPrivate,
	})
	if err != nil {
		h.t.Fatalf("ApplyResourceChange: %v", err)
	}
	return resp
}

// applied is the outcome of a create or update through the real RPCs.
type actionApplied struct {
	planned  map[string]tftypes.Value
	state    map[string]tftypes.Value
	stateRaw tftypes.Value
	private  []byte
	identity *tfprotov6.ResourceIdentityData
}

func (h *actionHarness) planAndApply(prior, cfg tftypes.Value) actionApplied {
	h.t.Helper()
	plan := h.plan(prior, cfg)
	actionNoErrors(h.t, "PlanResourceChange", plan.Diagnostics)
	resp := h.apply(prior, cfg, plan)
	actionNoErrors(h.t, "ApplyResourceChange", resp.Diagnostics)
	value, err := resp.NewState.Unmarshal(h.resource)
	if err != nil {
		h.t.Fatal(err)
	}
	out := actionApplied{
		planned:  h.attrs(h.resource, plan.PlannedState),
		state:    h.attrs(h.resource, resp.NewState),
		stateRaw: value,
		private:  resp.Private,
		identity: resp.NewIdentity,
	}
	actionAssertConsistent(h.t, "planned", actionGo(planValue(h, plan.PlannedState)), actionGo(value))
	return out
}

func planValue(h *actionHarness, dv *tfprotov6.DynamicValue) tftypes.Value {
	v, err := dv.Unmarshal(h.resource)
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

// actionAssertConsistent is the rule Terraform core applies to an apply: every known planned value must come back as
// planned ("Provider produced inconsistent result after apply").
func actionAssertConsistent(t testing.TB, path string, planned, applied any) {
	t.Helper()
	if _, unknown := planned.(actionUnknownValue); unknown {
		if _, still := applied.(actionUnknownValue); still {
			t.Errorf("%s: value is still unknown after apply", path)
		}
		return
	}
	switch p := planned.(type) {
	case map[string]any:
		a, ok := applied.(map[string]any)
		if !ok {
			t.Errorf("%s: planned an object, applied %#v", path, applied)
			return
		}
		for key, pv := range p {
			actionAssertConsistent(t, path+"."+key, pv, a[key])
		}
	case []any:
		a, ok := applied.([]any)
		if !ok || len(a) != len(p) {
			t.Errorf("%s: planned %#v, applied %#v", path, planned, applied)
			return
		}
		for i := range p {
			actionAssertConsistent(t, fmt.Sprintf("%s[%d]", path, i), p[i], a[i])
		}
	default:
		if !reflect.DeepEqual(planned, applied) {
			t.Errorf("%s: planned %#v, applied %#v (Terraform core reports 'Provider produced inconsistent result after apply')", path, planned, applied)
		}
	}
}

func (h *actionHarness) read(state tftypes.Value, private []byte, identity *tfprotov6.ResourceIdentityData) (*tfprotov6.ReadResourceResponse, map[string]tftypes.Value) {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:        "port_action",
		CurrentState:    h.dynamic(h.resource, state),
		Private:         private,
		CurrentIdentity: identity,
	})
	if err != nil {
		h.t.Fatalf("ReadResource: %v", err)
	}
	return resp, h.attrs(h.resource, resp.NewState)
}

func (h *actionHarness) importID(id string) (*tfprotov6.ImportedResource, []*tfprotov6.Diagnostic) {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: "port_action", ID: id})
	if err != nil {
		h.t.Fatalf("ImportResourceState: %v", err)
	}
	if len(resp.ImportedResources) == 0 {
		return nil, resp.Diagnostics
	}
	return resp.ImportedResources[0], resp.Diagnostics
}

// createFromFixture applies a fixture and returns the applied state.
func (h *actionHarness) create(cfg map[string]any) actionApplied {
	h.t.Helper()
	return h.planAndApply(tftypes.NewValue(h.resource, nil), h.config(cfg))
}

// actionExpectGo compares nested Go values and reports the first difference.
func actionExpectGo(t testing.TB, label string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.MarshalIndent(got, "", " ")
		w, _ := json.MarshalIndent(want, "", " ")
		t.Errorf("%s:\n got: %s\nwant: %s", label, g, w)
	}
}

// actionBody decodes a JSON object that a test expects Port to receive.
func actionBody(t testing.TB, doc string) map[string]any {
	t.Helper()
	return actionJSONDoc(t, doc)
}

// actionModelFromConfig decodes a fixture configuration into the resource model.
func actionModelFromConfig(t testing.TB, cfg map[string]any) actionResourceModel {
	t.Helper()
	ctx := context.Background()
	s := actionResourceSchema(ctx)
	raw := actionTF(s.Type().TerraformType(ctx), cfg)
	var model actionResourceModel
	if diags := (tfsdk.Config{Schema: s, Raw: raw}).Get(ctx, &model); diags.HasError() {
		t.Fatalf("decoding the fixture configuration: %v", diags)
	}
	return model
}

func actionConfigValues(t testing.TB, cfg map[string]any) actionValues {
	t.Helper()
	model := actionModelFromConfig(t, cfg)
	return model.values()
}

func actionProviderServer(t testing.TB) tfprotov6.ProviderServer {
	t.Helper()
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	return server
}
