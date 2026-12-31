// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func workflowSeedNodes(h *workflowHarness, nodes []any, conns []any) {
	h.seedWorkflows(map[string]map[string]any{"wf-test": {"identifier": "wf-test", "nodes": nodes, "connections": conns}})
}

func workflowAPINode(id, typ string, cfg map[string]any) map[string]any {
	cfg["type"] = typ
	return map[string]any{"identifier": id, "config": cfg}
}

// V-A8d: a response in another order, non default values and the backend filled installation id.
func TestWorkflowFlatten_followsThePriorOrderAndKeepsRealValues(t *testing.T) {
	h := newWorkflowHarness(t)
	tree := map[string]any{"identifier": "wf-test", "node": []any{
		workflowTestTrigger("t"), workflowTestKafka("a"), workflowTestKafka("b"),
		workflowTestNode("i", "integration_action", map[string]any{"integration_provider": "p", "integration_invocation_type": "t", "execution_properties": `{"a":1}`, "defer_integration_installation": true}),
	}, "connections": []any{workflowTestConn("t", "a"), workflowTestConn("t", "b")}}
	created := h.mustCreate(h.planFromTree(tree))

	h.fake.onRead = func(obj map[string]any) {
		nodes := obj["nodes"].([]any)
		for i, j := 0, len(nodes)-1; i < j; i, j = i+1, j-1 {
			nodes[i], nodes[j] = nodes[j], nodes[i]
		}
		conns := obj["connections"].([]any)
		conns[0], conns[1] = conns[1], conns[0]
		for _, raw := range nodes {
			cfg := raw.(map[string]any)["config"].(map[string]any)
			switch cfg["type"] {
			case "KAFKA":
				cfg["timeoutMinutes"] = 120
			case "INTEGRATION_ACTION":
				cfg["installationId"] = "backend-filled"
			}
		}
	}
	read := h.read(h.stateOf(&created))
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	got := h.modelOf(read.State)
	tr := workflowModelTree(&got)
	nodes := tr["node"].([]any)
	var ids []string
	for _, n := range nodes {
		ids = append(ids, n.(map[string]any)["identifier"].(string))
	}
	if strings.Join(ids, ",") != "t,a,b,i" {
		t.Fatalf("node order = %v, want the prior order", ids)
	}
	conns := tr["connections"].([]any)
	if conns[0].(map[string]any)["target_identifier"] != "a" || conns[1].(map[string]any)["target_identifier"] != "b" {
		t.Fatalf("connection order: %v", conns)
	}
	if v := nodes[1].(map[string]any)["kafka"].(map[string]any)["timeout_minutes"]; v != int64(120) {
		t.Errorf("a non default value must be kept even with a null prior, got %v", v)
	}
	if v := nodes[3].(map[string]any)["integration_action"].(map[string]any)["installation_id"]; v != nil {
		t.Errorf("installation_id is backend filled when defer is true and must stay null, got %v", v)
	}

	// without defer, a returned installation id is real data
	h2 := newWorkflowHarness(t)
	plain := h2.mustCreate(h2.planFromTree(map[string]any{"identifier": "wf-test", "node": []any{
		workflowTestNode("i", "integration_action", map[string]any{"integration_provider": "p", "integration_invocation_type": "t", "execution_properties": `{"a":1}`}),
		workflowTestTrigger("t"),
	}}))
	h2.fake.onRead = func(obj map[string]any) {
		for _, raw := range obj["nodes"].([]any) {
			cfg := raw.(map[string]any)["config"].(map[string]any)
			cfg["installationId"] = "real"
		}
	}
	read = h2.read(h2.stateOf(&plain))
	got = h2.modelOf(read.State)
	if v := workflowModelTree(&got)["node"].([]any)[0].(map[string]any)["integration_action"].(map[string]any)["installation_id"]; v != "real" {
		t.Errorf("installation_id = %v, want real", v)
	}
}

// V-A20b
func TestWorkflowFlatten_rejectsWhatCannotBeRepresented(t *testing.T) {
	deep := func(levels int) map[string]any {
		rule := map[string]any{"property": "p", "operator": "=", "value": "x"}
		for i := 1; i < levels; i++ {
			rule = map[string]any{"combinator": "and", "rules": []any{rule}}
		}
		return map[string]any{"combinator": "and", "rules": []any{rule}}
	}
	selfServe := func(props map[string]any) []any {
		return []any{workflowAPINode("form", "SELF_SERVE_TRIGGER", map[string]any{"userInputs": map[string]any{"properties": props}})}
	}
	cases := map[string]struct {
		nodes []any
		want  []string
	}{
		"dataset 12 levels deep": {selfServe(map[string]any{"pick": map[string]any{"type": "string", "format": "entity", "blueprint": "bp", "dataset": deep(12)}}), []string{"form", "pick", "11"}},
		"input type file":        {selfServe(map[string]any{"upload": map[string]any{"type": "file"}}), []string{"form", "upload", "file"}},
		"unknown node type":      {[]any{workflowAPINode("odd", "TELEPORT", map[string]any{})}, []string{"odd", "TELEPORT"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newWorkflowHarness(t)
			workflowSeedNodes(h, c.nodes, []any{})
			resp := h.read(h.importByID("wf-test"))
			text := workflowErrorsText(resp.Diagnostics)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected an error")
			}
			for _, w := range c.want {
				if !strings.Contains(text, w) {
					t.Errorf("the error must name %q: %s", w, text)
				}
			}
		})
	}
	h := newWorkflowHarness(t)
	workflowSeedNodes(h, selfServe(map[string]any{"pick": map[string]any{"type": "string", "format": "entity", "blueprint": "bp", "dataset": deep(11)}}), []any{})
	if resp := h.read(h.importByID("wf-test")); resp.Diagnostics.HasError() {
		t.Fatalf("11 levels are representable: %v", resp.Diagnostics)
	}
}

// V-A21: every node is sent as {identifier, ..., config: {type: "<UPPER>", ...}}.
func TestWorkflowExpand_wireEncoding(t *testing.T) {
	skip := map[string]bool{"number_items": true, "object_items": true}
	var nodes []any
	for _, name := range workflowNodeTypeNames {
		nodes = append(nodes, workflowSampleNode(name, skip))
	}
	m := workflowTestModel(t, map[string]any{"node": nodes, "connections": []any{}})
	body, err := workflowExpand(m, false)
	if err != nil {
		t.Fatal(err)
	}
	api := body["nodes"].([]any)
	if len(api) != len(workflowNodeTypeNames) {
		t.Fatalf("nodes = %d", len(api))
	}
	for i, raw := range api {
		node := raw.(map[string]any)
		cfg, _ := node["config"].(map[string]any)
		want := strings.ToUpper(workflowNodeTypeNames[i])
		if cfg["type"] != want {
			t.Errorf("node %d: config.type = %v, want %s", i, cfg["type"], want)
		}
		for _, name := range append([]string{"type", "kind"}, workflowNodeTypeNames...) {
			if _, present := node[name]; present {
				t.Errorf("node %d has a top level %q", i, name)
			}
		}
		if _, ok := node["id"]; ok {
			t.Errorf("node %d has an id", i)
		}
		switch want {
		case "INPUT":
			for _, o := range cfg["outlets"].([]any) {
				if o.(map[string]any)["evaluationMethod"] != "button" {
					t.Error("INPUT outlets carry evaluationMethod button")
				}
			}
		case "EVENT_TRIGGER":
			event, _ := cfg["event"].(map[string]any)
			if event["type"] != "ENTITY_CREATED" || event["blueprintIdentifier"] == nil || cfg["blueprintIdentifier"] != nil {
				t.Errorf("event fields belong under config.event: %v", cfg)
			}
		case "UPSERT_ENTITY":
			if _, ok := cfg["mapping"].(map[string]any)["team"].([]any); !ok {
				t.Errorf("teams are sent as the team array: %v", cfg["mapping"])
			}
		case "SELF_SERVE_TRIGGER":
			ui := cfg["userInputs"].(map[string]any)
			if _, ok := ui["properties"].(map[string]any); !ok {
				t.Errorf("userInputs.properties missing: %v", ui)
			}
		}
	}
}

func TestWorkflowExpand_contextsSendOnlyTheirOwnKey(t *testing.T) {
	m := workflowTestModel(t, map[string]any{"node": []any{workflowTestNode("s", "self_serve_trigger", map[string]any{"contexts": []any{
		map[string]any{"on": "CREATE_ENTITY", "blueprint_identifier": "bp"},
		map[string]any{"on": "ENTITY", "user_input": "u"},
		map[string]any{"on": "SELF_SERVICE_HUB", "visible": true},
	}})}})
	body, err := workflowExpand(m, false)
	if err != nil {
		t.Fatal(err)
	}
	contexts := body["nodes"].([]any)[0].(map[string]any)["config"].(map[string]any)["contexts"].([]any)
	want := []map[string]any{
		{"on": "CREATE_ENTITY", "blueprintIdentifier": "bp"}, {"on": "ENTITY", "userInput": "u"}, {"on": "SELF_SERVICE_HUB", "visible": true},
	}
	for i, w := range want {
		got := contexts[i].(map[string]any)
		if len(got) != len(w) {
			t.Errorf("context %d = %v, want %v", i, got, w)
		}
		for k, v := range w {
			if got[k] != v {
				t.Errorf("context %d %s = %v, want %v", i, k, got[k], v)
			}
		}
	}
}

func TestWorkflowExpand_createSendsOnlyWhatIsSet(t *testing.T) {
	m := workflowTestModel(t, map[string]any{})
	body, err := workflowExpand(m, false)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range body {
		if v == nil {
			t.Errorf("create body holds a null %q", k)
		}
	}
	if len(body) != 3 || body["identifier"] != "wf-test" {
		t.Errorf("an identifier-only workflow is created with identifier, nodes and connections: %v", body)
	}
	m.AllowAnyoneToViewRuns = types.BoolValue(false)
	body, _ = workflowExpand(m, false)
	if body["allowAnyoneToViewRuns"] != false {
		t.Errorf("a configured allow_anyone_to_view_runs is sent: %v", body)
	}
}

func TestWorkflowValidate_unknownValuesAreNeverJudged(t *testing.T) {
	unknown := workflowUnknown{}
	trees := map[string]map[string]any{
		"unknown identifier":  {"identifier": unknown, "node": []any{workflowTestTrigger("t")}},
		"unknown title":       {"identifier": "wf", "title": unknown, "node": []any{workflowTestTrigger("t")}},
		"unknown node list":   {"identifier": "wf", "node": unknown, "connections": []any{workflowTestConn("a", "b")}},
		"unknown connections": {"identifier": "wf", "node": []any{workflowTestKafka("k")}, "connections": unknown},
		"unknown node id":     workflowTestTreeWith([]any{workflowTestNode("placeholder", "kafka", map[string]any{}), workflowTestTrigger("t")}, workflowTestConn("a", "b")),
		"unknown block field": workflowTestTreeWith([]any{workflowTestNode("w", "webhook", map[string]any{"url": unknown, "method": unknown}), workflowTestKafka("k"), workflowTestTrigger("t")}, workflowTestConn("w", "k")),
		"unknown timeout":     workflowTestTreeWith([]any{workflowTestNode("k", "kafka", map[string]any{"timeout_minutes": unknown}), workflowTestTrigger("t")}),
		"unknown outlet":      workflowTestTreeWith([]any{workflowTestNode("c", "condition", map[string]any{"outlets": unknown}), workflowTestKafka("k"), workflowTestTrigger("t")}, map[string]any{"source_identifier": "c", "target_identifier": "k", "source_outlet_identifier": "o"}),
		"unknown context on":  workflowTestTreeWith([]any{workflowTestNode("s", "self_serve_trigger", map[string]any{"contexts": []any{map[string]any{"on": unknown}}})}),
	}
	for name, tree := range trees {
		if name == "unknown node id" {
			tree["node"].([]any)[0].(map[string]any)["identifier"] = unknown
		}
		if diags := workflowValidateTree(t, tree); len(diags) > 0 {
			t.Errorf("%s: %v", name, diags)
		}
	}
}

func TestWorkflowValidate_validConfigurationsPass(t *testing.T) {
	trees := map[string]map[string]any{
		"jq strings and empty lists": workflowTestTreeWith([]any{
			workflowTestTrigger("t"),
			map[string]any{"identifier": "k", "links": []any{}, "kafka": map[string]any{"payload": `{"a":"{{ .event.x }}"}`}},
			workflowTestNode("c", "condition", map[string]any{"outlets": []any{map[string]any{"identifier": "o", "expression": ".a == 1"}}}),
		}, map[string]any{"source_identifier": "c", "target_identifier": "k", "source_outlet_identifier": "o"}, map[string]any{"source_identifier": "c", "target_identifier": "k", "fallback": true}),
		"input with button and outlet": workflowTestTreeWith([]any{
			workflowTestTrigger("t"),
			workflowTestInput([]any{workflowTestOutlet("go")}, []any{workflowTestButton("go")}, map[string]any{"notifications": []any{map[string]any{"target": "slack"}, map[string]any{"target": "email", "fields": []any{map[string]any{"label": "l", "value": "v"}}}}}),
			workflowTestKafka("k"),
		}, map[string]any{"source_identifier": "i", "target_identifier": "k", "source_outlet_identifier": "go"}),
		"user inputs with a jq twin": workflowTestTreeWith([]any{workflowTestSelfServe(workflowTestStringProp("p", map[string]any{"default_jq_query": ".a", "required": true}))}),
		"event trigger and dataset": workflowTestTreeWith([]any{
			workflowTestNode("e", "event_trigger", map[string]any{"type": "TIMER_EXPIRED", "blueprint_identifier": "bp", "property_identifier": "p"}),
			workflowTestSelfServe(workflowTestStringProp("p", map[string]any{"format": "entity", "blueprint": "bp", "dataset": map[string]any{"combinator": "and", "rules": []any{map[string]any{"property": "a", "operator": "=", "value_json": "1"}}}})),
		}),
	}
	for name, tree := range trees {
		if diags := workflowValidateTree(t, tree); len(diags) > 0 {
			t.Errorf("%s: %v", name, diags)
		}
	}
}

func TestWorkflowResource_neverPatchesOrListsOnWrite(t *testing.T) {
	h := newWorkflowHarness(t)
	state := h.mustCreate(h.planFromTree(workflowResourceTree()))
	h.update(h.nextPlan(&state, func(m *workflowResourceModel) { m.Title = types.StringValue("x") }), h.stateOf(&state))
	for _, r := range h.fake.requests {
		if r.path == "/v1/auth/access_token" {
			continue
		}
		switch r.method {
		case http.MethodPost, http.MethodPut, http.MethodGet, http.MethodDelete:
		default:
			t.Errorf("unexpected %s %s", r.method, r.path)
		}
		if !strings.HasPrefix(r.path, "/v1/workflows") {
			t.Errorf("unexpected path %s", r.path)
		}
	}
}
