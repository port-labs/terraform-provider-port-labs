// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"regexp"
	"strings"
	"testing"
)

func workflowRepeat(s string, n int) string { return strings.Repeat(s, n) }

func workflowTestSelfServe(userInputs map[string]any) map[string]any {
	return workflowTestNode("s", "self_serve_trigger", map[string]any{"user_inputs": userInputs})
}

func workflowTestStringProp(name string, prop map[string]any) map[string]any {
	return map[string]any{"user_properties": map[string]any{"string_props": map[string]any{name: prop}}}
}

func workflowTestInput(outlets []any, buttons []any, extra map[string]any) map[string]any {
	block := map[string]any{"outlets": outlets, "user_inputs": map[string]any{"buttons": buttons}}
	for k, v := range extra {
		block[k] = v
	}
	return workflowTestNode("i", "input", block)
}

func workflowTestButton(id string) map[string]any {
	return map[string]any{"identifier": id, "label": "Go", "variant": "PRIMARY"}
}

func workflowTestOutlet(id string) map[string]any {
	return map[string]any{"identifier": id, "num_of_responders": int64(1)}
}

func workflowTestMany(n int) []any {
	nodes := make([]any, n)
	for i := range nodes {
		nodes[i] = workflowTestKafka("n" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + strings.Repeat("y", i/26))
	}
	return nodes
}

// V-A11b: every plan-time rule V1 to V22 rejects its invalid case at the expected path.
func TestWorkflowValidate_rulesRejectInvalidConfig(t *testing.T) {
	withNodes := func(nodes ...any) map[string]any { return workflowTestTreeWith(nodes) }
	withConns := func(nodes []any, conns ...any) map[string]any { return workflowTestTreeWith(nodes, conns...) }
	root := func(k string, v any) map[string]any {
		tree := workflowTestTree()
		tree[k] = v
		return tree
	}
	cond := func(outlets ...any) map[string]any {
		return workflowTestNode("c", "condition", map[string]any{"outlets": outlets})
	}
	outletExpr := func(id string) map[string]any { return map[string]any{"identifier": id, "expression": ".x == 1"} }
	uiSteps := func(extra map[string]any) map[string]any {
		ui := map[string]any{"steps": []any{map[string]any{"title": "S", "order": []any{"a"}}}}
		for k, v := range extra {
			ui[k] = v
		}
		return ui
	}

	cases := []struct {
		rule, name string
		tree       map[string]any
		path       string
		msg        string
	}{
		{"V1", "workflow identifier pattern", root("identifier", "bad id"), "identifier", "(?i)identifier|match"},
		{"V1", "workflow identifier length", root("identifier", workflowRepeat("a", 61)), "identifier", ""},
		{"V1", "node identifier pattern", withNodes(workflowTestKafka("bad id")), "node[0].identifier", ""},
		{"V1", "outlet identifier pattern", withNodes(cond(outletExpr("bad id"))), "node[0].condition.outlets[0].identifier", ""},
		{"V1", "button identifier pattern", withNodes(workflowTestInput([]any{}, []any{workflowTestButton("bad id")}, nil)), "node[0].input.user_inputs.buttons[0].identifier", ""},
		{"V2", "workflow title length", root("title", workflowRepeat("a", 101)), "title", ""},
		{"V2", "workflow description length", root("description", workflowRepeat("a", 1101)), "description", ""},
		{"V2", "category length", root("category", workflowRepeat("a", 41)), "category", ""},
		{"V2", "node title length", withNodes(map[string]any{"identifier": "k", "title": workflowRepeat("a", 101), "kafka": map[string]any{}}), "node[0].title", ""},
		{"V2", "outlet title length", withNodes(cond(map[string]any{"identifier": "o", "expression": ".a", "title": workflowRepeat("a", 101)})), "node[0].condition.outlets[0].title", ""},
		{"V3", "more than 100 nodes", withNodes(workflowTestMany(101)...), "node", ""},
		{"V3", "more than 3 links", withNodes(map[string]any{"identifier": "k", "links": []any{"a", "b", "c", "d"}, "kafka": map[string]any{}}), "node[0].links", ""},
		{"V3", "more than 5 mcp servers", withNodes(workflowTestNode("a", "ai", map[string]any{"user_prompt": "p", "mcp_servers": []any{
			map[string]any{"identifier": "1"}, map[string]any{"identifier": "2"}, map[string]any{"identifier": "3"},
			map[string]any{"identifier": "4"}, map[string]any{"identifier": "5"}, map[string]any{"identifier": "6"}}})), "node[0].ai.mcp_servers", ""},
		{"V3", "more than 10 form validations", withNodes(workflowTestSelfServe(map[string]any{"validations": []any{
			map[string]any{"constraint": ".a", "message": "m"}, map[string]any{"constraint": ".a", "message": "m"}, map[string]any{"constraint": ".a", "message": "m"},
			map[string]any{"constraint": ".a", "message": "m"}, map[string]any{"constraint": ".a", "message": "m"}, map[string]any{"constraint": ".a", "message": "m"},
			map[string]any{"constraint": ".a", "message": "m"}, map[string]any{"constraint": ".a", "message": "m"}, map[string]any{"constraint": ".a", "message": "m"},
			map[string]any{"constraint": ".a", "message": "m"}, map[string]any{"constraint": ".a", "message": "m"}}})), "node[0].self_serve_trigger.user_inputs.validations", ""},
		{"V4", "two type blocks", withNodes(map[string]any{"identifier": "k", "kafka": map[string]any{}, "summary": map[string]any{"summary": "s"}}), "node[0]", "exactly one"},
		{"V4", "no type block", withNodes(map[string]any{"identifier": "k"}), "node[0]", "exactly one"},
		{"V5", "duplicate node identifier", withNodes(workflowTestKafka("k"), workflowTestKafka("k")), "node[1].identifier", "(?i)duplicate"},
		{"V5", "duplicate outlet identifier", withNodes(cond(outletExpr("o"), outletExpr("o"))), "node[0].condition.outlets[1].identifier", "(?i)duplicate"},
		{"V5", "duplicate button identifier", withNodes(workflowTestInput([]any{}, []any{workflowTestButton("b"), workflowTestButton("b")}, nil)), "node[0].input.user_inputs.buttons[1].identifier", "(?i)duplicate"},
		{"V6", "unknown source node", withConns(workflowTestTree()["node"].([]any), workflowTestConn("nope", "k")), "connections[0].source_identifier", "nope"},
		{"V6", "unknown target node", withConns(workflowTestTree()["node"].([]any), workflowTestConn("t", "nope")), "connections[0].target_identifier", "nope"},
		{"V7", "condition source without outlet or fallback", withConns([]any{cond(outletExpr("o")), workflowTestKafka("k")}, workflowTestConn("c", "k")), "connections[0]", ""},
		{"V7", "condition source with both outlet and fallback", withConns([]any{cond(outletExpr("o")), workflowTestKafka("k")},
			map[string]any{"source_identifier": "c", "target_identifier": "k", "source_outlet_identifier": "o", "fallback": true}), "connections[0]", ""},
		{"V7", "condition source with an unknown outlet", withConns([]any{cond(outletExpr("o")), workflowTestKafka("k")},
			map[string]any{"source_identifier": "c", "target_identifier": "k", "source_outlet_identifier": "nope"}), "connections[0].source_outlet_identifier", "nope"},
		{"V7", "input source with fallback", withConns([]any{workflowTestInput([]any{workflowTestOutlet("b")}, []any{workflowTestButton("b")}, nil), workflowTestKafka("k")},
			map[string]any{"source_identifier": "i", "target_identifier": "k", "fallback": true}), "connections[0].fallback", ""},
		{"V7", "plain source with an outlet", withConns(workflowTestTree()["node"].([]any),
			map[string]any{"source_identifier": "t", "target_identifier": "k", "source_outlet_identifier": "o"}), "connections[0].source_outlet_identifier", ""},
		{"V8", "fallback false", withConns([]any{cond(outletExpr("o")), workflowTestKafka("k")},
			map[string]any{"source_identifier": "c", "target_identifier": "k", "fallback": false}), "connections[0].fallback", ""},
		{"V9", "webhook without url", withNodes(workflowTestNode("w", "webhook", map[string]any{})), "node[0].webhook.url", ""},
		{"V9", "ai without user_prompt", withNodes(workflowTestNode("a", "ai", map[string]any{})), "node[0].ai.user_prompt", ""},
		{"V9", "ai_agent without agent_identifier", withNodes(workflowTestNode("a", "ai_agent", map[string]any{"user_prompt": "p"})), "node[0].ai_agent.agent_identifier", ""},
		{"V9", "upsert_entity without mapping", withNodes(workflowTestNode("u", "upsert_entity", map[string]any{"blueprint_identifier": "bp"})), "node[0].upsert_entity.mapping", ""},
		{"V9", "timer event without property", withNodes(workflowTestNode("e", "event_trigger", map[string]any{"type": "TIMER_EXPIRED", "blueprint_identifier": "bp"})), "node[0].event_trigger.property_identifier", ""},
		{"V9", "event condition without expressions", withNodes(workflowTestNode("e", "event_trigger", map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "bp", "condition": map[string]any{"combinator": "and"}})), "node[0].event_trigger.condition.expressions", ""},
		{"V9", "label without text", withNodes(cond(map[string]any{"identifier": "o", "expression": ".a", "status_label": map[string]any{"variant": "success"}})), "node[0].condition.outlets[0].status_label.text", ""},
		{"V9", "summary without summary", withNodes(workflowTestNode("s", "summary", map[string]any{})), "node[0].summary.summary", ""},
		{"V9", "execute_workflow without trigger", withNodes(workflowTestNode("x", "execute_workflow", map[string]any{"workflow_identifier": "w"})), "node[0].execute_workflow.trigger_identifier", ""},
		{"V10", "empty cron", withNodes(workflowTestNode("c", "schedule_trigger", map[string]any{"cron": ""})), "node[0].schedule_trigger.cron", ""},
		{"V10", "empty expression", withNodes(cond(map[string]any{"identifier": "o", "expression": ""})), "node[0].condition.outlets[0].expression", ""},
		{"V10", "empty label text", withNodes(cond(map[string]any{"identifier": "o", "expression": ".a", "status_label": map[string]any{"text": ""}})), "node[0].condition.outlets[0].status_label.text", ""},
		{"V11", "bad on_failure", withNodes(workflowTestNode("k", "kafka", map[string]any{"on_failure": "boom"})), "node[0].kafka.on_failure", ""},
		{"V11", "bad webhook method", withNodes(workflowTestNode("w", "webhook", map[string]any{"url": "u", "method": "TRACE"})), "node[0].webhook.method", ""},
		{"V11", "bad event type", withNodes(workflowTestNode("e", "event_trigger", map[string]any{"type": "NOPE", "blueprint_identifier": "bp"})), "node[0].event_trigger.type", ""},
		{"V11", "bad label variant", withNodes(cond(map[string]any{"identifier": "o", "expression": ".a", "status_label": map[string]any{"text": "t", "variant": "pink"}})), "node[0].condition.outlets[0].status_label.variant", ""},
		{"V11", "bad button variant", withNodes(workflowTestInput([]any{}, []any{map[string]any{"identifier": "b", "label": "l", "variant": "RED"}}, nil)), "node[0].input.user_inputs.buttons[0].variant", ""},
		{"V11", "bad notification target", withNodes(workflowTestInput([]any{}, []any{}, map[string]any{"notifications": []any{map[string]any{"target": "sms"}}})), "node[0].input.notifications[0].target", ""},
		{"V11", "bad context on", withNodes(workflowTestNode("s", "self_serve_trigger", map[string]any{"contexts": []any{map[string]any{"on": "NOWHERE"}}})), "node[0].self_serve_trigger.contexts[0].on", ""},
		{"V12", "provider without model", withNodes(workflowTestNode("a", "ai", map[string]any{"user_prompt": "p", "provider": "x"})), "node[0].ai.model", ""},
		{"V12", "model without provider", withNodes(workflowTestNode("a", "ai_agent", map[string]any{"user_prompt": "p", "agent_identifier": "a", "model": "m"})), "node[0].ai_agent.provider", ""},
		{"V13", "timeout below 60", withNodes(workflowTestNode("k", "kafka", map[string]any{"timeout_minutes": int64(59)})), "node[0].kafka.timeout_minutes", ""},
		{"V13", "timeout above 43200", withNodes(workflowTestNode("k", "kafka", map[string]any{"timeout_minutes": int64(43201)})), "node[0].kafka.timeout_minutes", ""},
		{"V13", "zero responders", withNodes(workflowTestInput([]any{map[string]any{"identifier": "b", "num_of_responders": int64(0)}}, []any{workflowTestButton("b")}, nil)), "node[0].input.outlets[0].num_of_responders", ""},
		{"V14", "invalid JSON", withNodes(workflowTestNode("k", "kafka", map[string]any{"payload": "{"})), "node[0].kafka.payload", "Invalid JSON String Value"},
		{"V14", "payload must be an object", withNodes(workflowTestNode("u", "upsert_entity", map[string]any{"blueprint_identifier": "bp", "mapping": map[string]any{"properties": "[1]"}})), "node[0].upsert_entity.mapping.properties", ""},
		{"V14", "output_schema type must be object", withNodes(workflowTestNode("a", "ai", map[string]any{"user_prompt": "p", "output_schema": `{"type":"string"}`})), "node[0].ai.output_schema", ""},
		{"V14", "input_schema type must be object", withNodes(workflowTestNode("w", "workflow_trigger", map[string]any{"input_schema": `{"type":"array"}`})), "node[0].workflow_trigger.input_schema", ""},
		{"V14", "additional_properties must be boolean or object", withNodes(workflowTestSelfServe(map[string]any{"user_properties": map[string]any{"object_props": map[string]any{"o": map[string]any{"additional_properties": "3"}}}})), "node[0].self_serve_trigger.user_inputs.user_properties.object_props[\"o\"].additional_properties", ""},
		{"V15", "reserved output key", withNodes(workflowTestNode("w", "workflow_trigger", map[string]any{"output": map[string]any{"status": ".x"}})), "node[0].workflow_trigger.output[\"status\"]", "status"},
		{"V16", "on_failure with wait false", withNodes(workflowTestNode("x", "execute_workflow", map[string]any{"workflow_identifier": "w", "trigger_identifier": "t", "wait": false, "on_failure": "continue"})), "node[0].execute_workflow.on_failure", ""},
		{"V17", "installation_id with defer", withNodes(workflowTestNode("i", "integration_action", map[string]any{"integration_provider": "p", "integration_invocation_type": "t", "execution_properties": "{}", "installation_id": "x", "defer_integration_installation": true})), "node[0].integration_action.installation_id", ""},
		{"V18", "slack notification with other attribute", withNodes(workflowTestInput([]any{}, []any{}, map[string]any{"notifications": []any{map[string]any{"target": "slack", "url": "u"}}})), "node[0].input.notifications[0].url", ""},
		{"V18", "two slack notifications", withNodes(workflowTestInput([]any{}, []any{}, map[string]any{"notifications": []any{map[string]any{"target": "slack"}, map[string]any{"target": "slack"}}})), "node[0].input.notifications", ""},
		{"V18", "webhook notification without url", withNodes(workflowTestInput([]any{}, []any{}, map[string]any{"notifications": []any{map[string]any{"target": "webhook"}}})), "node[0].input.notifications[0].url", ""},
		{"V18", "email notification with url", withNodes(workflowTestInput([]any{}, []any{}, map[string]any{"notifications": []any{map[string]any{"target": "email", "url": "u"}}})), "node[0].input.notifications[0].url", ""},
		{"V18", "fields on a webhook notification", withNodes(workflowTestInput([]any{}, []any{}, map[string]any{"notifications": []any{map[string]any{"target": "webhook", "url": "u", "fields": []any{map[string]any{"label": "l", "value": "v"}}}}})), "node[0].input.notifications[0].fields", ""},
		{"V19", "outlet without a button", withNodes(workflowTestInput([]any{workflowTestOutlet("approve")}, []any{workflowTestButton("reject")}, nil)), "node[0].input.outlets[0].identifier", "approve"},
		{"V20", "CREATE_ENTITY without blueprint", withNodes(workflowTestNode("s", "self_serve_trigger", map[string]any{"contexts": []any{map[string]any{"on": "CREATE_ENTITY"}}})), "node[0].self_serve_trigger.contexts[0].blueprint_identifier", ""},
		{"V20", "ENTITY without user_input", withNodes(workflowTestNode("s", "self_serve_trigger", map[string]any{"contexts": []any{map[string]any{"on": "ENTITY"}}})), "node[0].self_serve_trigger.contexts[0].user_input", ""},
		{"V20", "SELF_SERVICE_HUB without visible", withNodes(workflowTestNode("s", "self_serve_trigger", map[string]any{"contexts": []any{map[string]any{"on": "SELF_SERVICE_HUB"}}})), "node[0].self_serve_trigger.contexts[0].visible", ""},
		{"V20", "context with a foreign key", withNodes(workflowTestNode("s", "self_serve_trigger", map[string]any{"contexts": []any{map[string]any{"on": "SELF_SERVICE_HUB", "visible": true, "user_input": "x"}}})), "node[0].self_serve_trigger.contexts[0].user_input", ""},
		{"V21", "button text too long", withNodes(workflowTestNode("s", "self_serve_trigger", map[string]any{"action_card_button_text": workflowRepeat("a", 16)})), "node[0].self_serve_trigger.action_card_button_text", ""},
		{"V21", "button text with leading space", withNodes(workflowTestNode("s", "self_serve_trigger", map[string]any{"execute_action_button_text": " go"})), "node[0].self_serve_trigger.execute_action_button_text", ""},
		{"V22", "order_properties with steps", withNodes(workflowTestSelfServe(uiSteps(map[string]any{"order_properties": []any{"a"}}))), "node[0].self_serve_trigger.user_inputs.order_properties", ""},
		{"V22", "validations with steps", withNodes(workflowTestSelfServe(uiSteps(map[string]any{"validations": []any{map[string]any{"constraint": ".a", "message": "m"}}}))), "node[0].self_serve_trigger.user_inputs.validations", ""},
		{"V22", "step title too long", withNodes(workflowTestSelfServe(map[string]any{"steps": []any{map[string]any{"title": workflowRepeat("a", 26), "order": []any{"a"}}}})), "node[0].self_serve_trigger.user_inputs.steps[0].title", ""},
		{"V22", "validation message too long", withNodes(workflowTestSelfServe(map[string]any{"validations": []any{map[string]any{"constraint": ".a", "message": workflowRepeat("a", 101)}}})), "node[0].self_serve_trigger.user_inputs.validations[0].message", ""},
		{"V22", "required false", withNodes(workflowTestSelfServe(workflowTestStringProp("p", map[string]any{"required": false}))), "node[0].self_serve_trigger.user_inputs.user_properties.string_props[\"p\"].required", ""},
		{"V22", "entity format without blueprint", withNodes(workflowTestSelfServe(workflowTestStringProp("p", map[string]any{"format": "entity"}))), "node[0].self_serve_trigger.user_inputs.user_properties.string_props[\"p\"].blueprint", ""},
		{"V22", "default with its jq twin", withNodes(workflowTestSelfServe(workflowTestStringProp("p", map[string]any{"default": "a", "default_jq_query": ".a"}))), "node[0].self_serve_trigger.user_inputs.user_properties.string_props[\"p\"].default_jq_query", ""},
		{"V22", "property and property_json", withNodes(workflowTestSelfServe(workflowTestStringProp("p", map[string]any{"dataset": map[string]any{"combinator": "and", "rules": []any{map[string]any{"property": "a", "property_json": "{}"}}}}))), "node[0].self_serve_trigger.user_inputs.user_properties.string_props[\"p\"].dataset.rules[0].property_json", ""},
		{"V22", "value and value_json", withNodes(workflowTestSelfServe(workflowTestStringProp("p", map[string]any{"dataset": map[string]any{"combinator": "and", "rules": []any{map[string]any{"value": map[string]any{"jq_query": ".a"}, "value_json": "1"}}}}))), "node[0].self_serve_trigger.user_inputs.user_properties.string_props[\"p\"].dataset.rules[0].value_json", ""},
		{"V22", "two kinds of array items", withNodes(workflowTestSelfServe(map[string]any{"user_properties": map[string]any{"array_props": map[string]any{"a": map[string]any{
			"string_items": map[string]any{"format": "x"}, "number_items": map[string]any{"default": []any{1.5}}}}}})), "node[0].self_serve_trigger.user_inputs.user_properties.array_props[\"a\"].string_items", ""},
		{"V22", "same input name in two kinds", withNodes(workflowTestSelfServe(map[string]any{"user_properties": map[string]any{
			"string_props": map[string]any{"p": map[string]any{}}, "number_props": map[string]any{"p": map[string]any{}}}})), "node[0].self_serve_trigger.user_inputs.user_properties", "both"},
	}

	seen := map[string]bool{}
	for _, c := range cases {
		seen[c.rule] = true
		t.Run(c.rule+" "+c.name, func(t *testing.T) {
			diags := workflowValidateTree(t, c.tree)
			for _, d := range diags {
				if d.path == c.path && (c.msg == "" || regexp.MustCompile(c.msg).MatchString(d.summary+" "+d.detail)) {
					return
				}
			}
			t.Errorf("want an error at %s (%s), got %v", c.path, c.msg, diags)
		})
	}
	for i := 1; i <= 22; i++ {
		if !seen["V"+strings.TrimSpace(strings.Repeat(" ", 0))+workflowItoa(i)] {
			t.Errorf("rule V%d has no case", i)
		}
	}
}

func workflowItoa(i int) string {
	if i >= 10 {
		return string(rune('0'+i/10)) + string(rune('0'+i%10))
	}
	return string(rune('0' + i))
}

// V23: Port answers HTTP 422 "Workflow must have a trigger node" to a workflow without one (live evidence of gate:smoke,
// CodeBuild 04912934-7cab-49f4-822a-18543277d47e), so the configuration is refused at plan time.
func TestWorkflowValidate_requiresTriggerNode(t *testing.T) {
	missing := map[string]map[string]any{
		"identifier only":  {"identifier": "wf-test"},
		"empty node list":  workflowTestTreeWith([]any{}),
		"no trigger node":  workflowTestTreeWith([]any{workflowTestKafka("k")}),
		"only non-trigger": workflowTestTreeWith([]any{workflowTestKafka("k"), workflowTestNode("c", "condition", map[string]any{})}),
	}
	for name, tree := range missing {
		t.Run(name, func(t *testing.T) {
			for _, d := range workflowValidateTree(t, tree) {
				if d.path == "node" && d.summary == "Missing trigger node" {
					return
				}
			}
			t.Errorf("want a Missing trigger node error at node")
		})
	}
	for _, kind := range []string{"event_trigger", "schedule_trigger", "self_serve_trigger", "workflow_trigger"} {
		t.Run(kind, func(t *testing.T) {
			block := workflowMinimalBlocks()[kind]
			for _, d := range workflowValidateTree(t, workflowTestTreeWith([]any{workflowTestNode("t", kind, block)})) {
				t.Errorf("a %s node is a trigger node: %v", kind, d)
			}
		})
	}
}

func TestWorkflowValidate_validTreesPass(t *testing.T) {
	trees := map[string]map[string]any{
		"trigger only":      workflowTestTreeWith([]any{workflowTestNode("s", "self_serve_trigger", map[string]any{})}),
		"trigger and kafka": workflowTestTree(),
	}
	for name, tree := range trees {
		if diags := workflowValidateTree(t, tree); len(diags) > 0 {
			t.Errorf("%s: unexpected errors: %v", name, diags)
		}
	}
}

// The acceptance ExpectError cases cover every rule V1 to V22.
func TestWorkflowValidationCasesCoverEveryRule(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range workflowValidationCases() {
		seen[c.rule] = true
		if c.pattern == nil || !strings.Contains(c.hcl, "port_workflow") {
			t.Errorf("%s %s: incomplete case", c.rule, c.name)
		}
	}
	for i := 1; i <= 23; i++ {
		if rule := "V" + workflowItoa(i); !seen[rule] {
			t.Errorf("the acceptance test has no case for %s", rule)
		}
	}
}
