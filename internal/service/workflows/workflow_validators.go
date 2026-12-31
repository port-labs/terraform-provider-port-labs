// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// A workflowRule checks one object (a block, a list element or a nested attribute) of the configuration tree.
// Unknown values are never judged.
type workflowRule struct {
	doc   string
	check func(o map[string]any) []workflowViolation
}

type workflowViolation struct {
	attr    string
	summary string
	detail  string
}

type workflowObjectValidator struct{ rules []workflowRule }

func (v workflowObjectValidator) Description(context.Context) string {
	return "Checks the attributes of the block against each other."
}

func (v workflowObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v workflowObjectValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	tree, _ := workflowValueToTree(req.ConfigValue).(map[string]any)
	if tree == nil {
		return
	}
	for _, rule := range v.rules {
		for _, violation := range rule.check(tree) {
			target := req.Path
			if violation.attr != "" {
				target = target.AtName(violation.attr)
			}
			resp.Diagnostics.AddAttributeError(target, violation.summary, violation.detail)
		}
	}
}

// ---- helpers over configuration trees

func workflowIsSet(o map[string]any, name string) bool {
	v, ok := o[name]
	if !ok || v == nil {
		return false
	}
	if _, unknown := v.(workflowUnknown); unknown {
		return false
	}
	switch x := v.(type) {
	case []any:
		return len(x) > 0
	case map[string]any:
		return true
	}
	return true
}

func workflowIsNull(o map[string]any, name string) bool {
	v, ok := o[name]
	if !ok || v == nil {
		return true
	}
	if list, isList := v.([]any); isList && len(list) == 0 {
		return true
	}
	return false
}

func workflowStringIs(o map[string]any, name, want string) bool {
	s, ok := o[name].(string)
	return ok && s == want
}

func workflowAnyUnknown(o map[string]any, names ...string) bool {
	for _, name := range names {
		if _, unknown := o[name].(workflowUnknown); unknown {
			return true
		}
	}
	return false
}

// ---- rules

func workflowRuleOneNodeType() workflowRule {
	return workflowRule{doc: "Exactly one node type block must be set.", check: func(o map[string]any) []workflowViolation {
		count := 0
		for _, name := range workflowNodeTypeNames {
			switch o[name].(type) {
			case nil:
			case workflowUnknown:
				return nil
			default:
				count++
			}
		}
		if count != 1 {
			return []workflowViolation{{"", "Invalid node", fmt.Sprintf("A node must set exactly one type block (%s), found %d.", strings.Join(workflowNodeTypeNames, ", "), count)}}
		}
		return nil
	}}
}

func workflowRuleRequire(names []string) workflowRule {
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		var out []workflowViolation
		for _, name := range names {
			if workflowIsNull(o, name) {
				out = append(out, workflowViolation{name, "Missing required argument", fmt.Sprintf("The argument %q is required when this block is set.", name)})
			}
		}
		return out
	}}
}

func workflowRuleTwins(pairs [][2]string) workflowRule {
	docs := make([]string, len(pairs))
	for i, p := range pairs {
		docs[i] = fmt.Sprintf("`%s` and `%s` cannot both be set.", p[0], p[1])
	}
	return workflowRule{doc: strings.Join(docs, " "), check: func(o map[string]any) []workflowViolation {
		var out []workflowViolation
		for _, p := range pairs {
			if workflowIsSet(o, p[0]) && workflowIsSet(o, p[1]) {
				out = append(out, workflowViolation{p[1], "Conflicting configuration arguments", fmt.Sprintf("%q cannot be set together with %q.", p[1], p[0])})
			}
		}
		return out
	}}
}

func workflowRulePair(a, b string) workflowRule {
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		var out []workflowViolation
		if workflowIsSet(o, a) && workflowIsNull(o, b) {
			out = append(out, workflowViolation{b, "Missing required argument", fmt.Sprintf("%q must be set together with %q.", b, a)})
		}
		if workflowIsSet(o, b) && workflowIsNull(o, a) {
			out = append(out, workflowViolation{a, "Missing required argument", fmt.Sprintf("%q must be set together with %q.", a, b)})
		}
		return out
	}}
}

func workflowRuleTimerProperty() workflowRule {
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		if workflowStringIs(o, "type", "TIMER_EXPIRED") && workflowIsNull(o, "property_identifier") && !workflowAnyUnknown(o, "property_identifier") {
			return []workflowViolation{{"property_identifier", "Missing required argument", "\"property_identifier\" is required when \"type\" is \"TIMER_EXPIRED\"."}}
		}
		return nil
	}}
}

func workflowRuleOnFailureWait() workflowRule {
	return workflowRule{doc: "`on_failure` can only be set when `wait` is not `false`.", check: func(o map[string]any) []workflowViolation {
		if wait, ok := o["wait"].(bool); ok && !wait && workflowIsSet(o, "on_failure") {
			return []workflowViolation{{"on_failure", "Invalid attribute combination", "\"on_failure\" can only be set when \"wait\" is true."}}
		}
		return nil
	}}
}

func workflowRuleInstallation() workflowRule {
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		if deferred, ok := o["defer_integration_installation"].(bool); ok && deferred && workflowIsSet(o, "installation_id") {
			return []workflowViolation{{"installation_id", "Conflicting configuration arguments", "\"installation_id\" cannot be set when \"defer_integration_installation\" is true."}}
		}
		return nil
	}}
}

func workflowRuleNotification() workflowRule {
	only := func(o map[string]any, names ...string) []workflowViolation {
		var out []workflowViolation
		for _, name := range names {
			if workflowIsSet(o, name) {
				out = append(out, workflowViolation{name, "Invalid attribute combination", fmt.Sprintf("%q is not valid for this notification target.", name)})
			}
		}
		return out
	}
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		target, _ := o["target"].(string)
		switch target {
		case "slack":
			return only(o, "fields", "url", "method", "headers", "body", "agent")
		case "email":
			return only(o, "url", "method", "headers", "body", "agent")
		case "webhook":
			out := only(o, "fields")
			if workflowIsNull(o, "url") && !workflowAnyUnknown(o, "url") {
				out = append(out, workflowViolation{"url", "Missing required argument", "\"url\" is required when \"target\" is \"webhook\"."})
			}
			return out
		}
		return nil
	}}
}

func workflowRuleInputSlack() workflowRule {
	return workflowRule{doc: "At most one notification can have the `slack` target.", check: func(o map[string]any) []workflowViolation {
		list, _ := o["notifications"].([]any)
		count := 0
		for _, e := range list {
			if m, ok := e.(map[string]any); ok && workflowStringIs(m, "target", "slack") {
				count++
			}
		}
		if count > 1 {
			return []workflowViolation{{"notifications", "Duplicate notification target", "An input node can have at most one \"slack\" notification."}}
		}
		return nil
	}}
}

func workflowRuleContext() workflowRule {
	keys := []string{"blueprint_identifier", "user_input", "visible"}
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		want := map[string]string{"CREATE_ENTITY": "blueprint_identifier", "ENTITY": "user_input", "SELF_SERVICE_HUB": "visible"}
		on, _ := o["on"].(string)
		own, ok := want[on]
		if !ok {
			return nil
		}
		var out []workflowViolation
		if workflowIsNull(o, own) && !workflowAnyUnknown(o, own) {
			out = append(out, workflowViolation{own, "Missing required argument", fmt.Sprintf("%q is required when \"on\" is %q.", own, on)})
		}
		for _, key := range keys {
			if key != own && workflowIsSet(o, key) {
				out = append(out, workflowViolation{key, "Invalid attribute combination", fmt.Sprintf("%q is not valid when \"on\" is %q.", key, on)})
			}
		}
		return out
	}}
}

func workflowRuleEntityFormat() workflowRule {
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		if workflowStringIs(o, "format", "entity") && workflowIsNull(o, "blueprint") && !workflowAnyUnknown(o, "blueprint") {
			return []workflowViolation{{"blueprint", "Missing required argument", "\"blueprint\" is required when \"format\" is \"entity\"."}}
		}
		return nil
	}}
}

func workflowRuleProperty(kind string) workflowRule {
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		var out []workflowViolation
		if req, ok := o["required"].(bool); ok && !req {
			out = append(out, workflowViolation{"required", "Invalid attribute value", "Only true is accepted for \"required\": omit the attribute instead of setting it to false."})
		}
		if kind == "string" {
			out = append(out, workflowRuleEntityFormat().check(o)...)
		}
		if kind == "array" {
			count := 0
			for _, name := range []string{"string_items", "number_items", "object_items"} {
				if workflowIsSet(o, name) {
					count++
				}
			}
			if count > 1 {
				out = append(out, workflowViolation{"string_items", "Conflicting configuration arguments", "At most one of \"string_items\", \"number_items\" and \"object_items\" can be set."})
			}
			if workflowIsSet(o, "default_jq_query") {
				for _, name := range []string{"string_items", "number_items", "object_items"} {
					if items, ok := o[name].(map[string]any); ok && workflowIsSet(items, "default") {
						out = append(out, workflowViolation{name, "Conflicting configuration arguments", "\"default_jq_query\" cannot be combined with the \"default\" of the items: both set the default of the array input."})
					}
				}
			}
		}
		return out
	}}
}

func workflowRuleDatasetRule() workflowRule {
	return workflowRule{check: func(o map[string]any) []workflowViolation {
		var out []workflowViolation
		if workflowIsSet(o, "property") && workflowIsSet(o, "property_json") {
			out = append(out, workflowViolation{"property_json", "Conflicting configuration arguments", "\"property_json\" cannot be set together with \"property\"."})
		}
		if workflowIsSet(o, "value") && workflowIsSet(o, "value_json") {
			out = append(out, workflowViolation{"value_json", "Conflicting configuration arguments", "\"value_json\" cannot be set together with \"value\"."})
		}
		return out
	}}
}

func workflowRuleUserInputs() workflowRule {
	return workflowRule{
		doc: "`order_properties` and `validations` cannot be combined with `steps`. `required_jq_query` cannot be combined with `required` on an input. Input names are unique across all input types.",
		check: func(o map[string]any) []workflowViolation {
			var out []workflowViolation
			if workflowIsSet(o, "steps") {
				for _, name := range []string{"order_properties", "validations"} {
					if workflowIsSet(o, name) {
						out = append(out, workflowViolation{name, "Conflicting configuration arguments", fmt.Sprintf("%q cannot be combined with \"steps\".", name)})
					}
				}
			}
			props, _ := o["user_properties"].(map[string]any)
			seen := map[string]string{}
			var names []string
			for kind, raw := range props {
				group, _ := raw.(map[string]any)
				for name := range group {
					names = append(names, kind+"\x00"+name)
				}
			}
			sort.Strings(names)
			requiredProp := false
			for _, joined := range names {
				kind, name, _ := strings.Cut(joined, "\x00")
				if other, dup := seen[name]; dup {
					out = append(out, workflowViolation{"user_properties", "Duplicate input name", fmt.Sprintf("The input %q is defined in both %s and %s.", name, other, kind)})
				}
				seen[name] = kind
				group, _ := props[kind].(map[string]any)
				if pm, ok := group[name].(map[string]any); ok && pm["required"] == true {
					requiredProp = true
				}
			}
			if requiredProp && workflowIsSet(o, "required_jq_query") {
				out = append(out, workflowViolation{"required_jq_query", "Conflicting configuration arguments", "\"required_jq_query\" cannot be combined with \"required\" on an input."})
			}
			return out
		}}
}

// ---- attribute validators

type workflowJSONKindValidator struct{ kind string }

func (v workflowJSONKindValidator) Description(context.Context) string {
	return "The value must be JSON of the documented kind."
}

func (v workflowJSONKindValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v workflowJSONKindValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	decoded, err := workflowDecodeJSON(req.ConfigValue.ValueString())
	if err != nil {
		return // the jsontypes value reports invalid JSON
	}
	obj, isObj := decoded.(map[string]any)
	_, isArr := decoded.([]any)
	_, isBool := decoded.(bool)
	var ok bool
	var want string
	switch v.kind {
	case workflowJSONObject:
		ok, want = isObj, "a JSON object"
	case workflowJSONObjectArray:
		ok, want = isObj || isArr, "a JSON object or array"
	case workflowJSONBoolObject:
		ok, want = isObj || isBool, "a JSON boolean or object"
	case workflowJSONSchema:
		ok, want = isObj && obj["type"] == "object", "a JSON object whose \"type\" is \"object\""
	default:
		ok = true
	}
	if !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON value", fmt.Sprintf("%s must be %s.", req.Path, want))
	}
}

type workflowMapKeysValidator struct{ reserved []string }

func (v workflowMapKeysValidator) Description(context.Context) string {
	return "Reserved keys are rejected."
}

func (v workflowMapKeysValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v workflowMapKeysValidator) ValidateMap(_ context.Context, req validator.MapRequest, resp *validator.MapResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for key := range req.ConfigValue.Elements() {
		for _, reserved := range v.reserved {
			if key == reserved {
				resp.Diagnostics.AddAttributeError(req.Path.AtMapKey(key), "Reserved key", fmt.Sprintf("The key %q is reserved and cannot be used.", key))
			}
		}
	}
}

// ---- graph rules (nodes and connections), run from ValidateConfig without a client

type workflowGraphIssue struct {
	path    path.Path
	summary string
	detail  string
}

func workflowNodeKind(node map[string]any) string {
	for _, name := range workflowNodeTypeNames {
		if v, ok := node[name]; ok && v != nil {
			return name
		}
	}
	return ""
}

func workflowListOf(o map[string]any, name string) ([]any, bool) {
	v := o[name]
	if _, unknown := v.(workflowUnknown); unknown {
		return nil, false
	}
	list, _ := v.([]any)
	return list, true
}

// workflowTriggerKinds are the node type blocks Port counts as a trigger node.
var workflowTriggerKinds = map[string]bool{"event_trigger": true, "schedule_trigger": true, "self_serve_trigger": true, "workflow_trigger": true}

// workflowValidateTrigger checks rule V23: Port rejects a workflow without a trigger node with HTTP 422 ("Workflow must
// have a trigger node"), so the configuration needs at least one trigger node. A node whose type or presence is still
// unknown is never judged.
func workflowValidateTrigger(nodes []any) []workflowGraphIssue {
	for _, raw := range nodes {
		node, _ := raw.(map[string]any)
		if node == nil {
			return nil
		}
		if workflowTriggerKinds[workflowNodeKind(node)] {
			return nil
		}
	}
	return []workflowGraphIssue{{path.Root("node"), "Missing trigger node",
		"A workflow needs at least one trigger node: add a node with a self_serve_trigger, event_trigger, schedule_trigger or workflow_trigger block. Port rejects a workflow without one."}}
}

func workflowValidateGraph(nodes, connections []any) []workflowGraphIssue {
	var issues []workflowGraphIssue
	nodePath := func(i int) path.Path { return path.Root("node").AtListIndex(i) }
	connPath := func(i int) path.Path { return path.Root("connections").AtListIndex(i) }

	nodeIDs := map[string]int{}
	allNodeIDsKnown := true
	nodeKinds := map[string]string{}
	nodeOutlets := map[string]map[string]bool{}
	for i, raw := range nodes {
		node, _ := raw.(map[string]any)
		if node == nil {
			continue
		}
		switch id := node["identifier"].(type) {
		case string:
			if first, dup := nodeIDs[id]; dup {
				issues = append(issues, workflowGraphIssue{nodePath(i).AtName("identifier"), "Duplicate node identifier",
					fmt.Sprintf("The node identifier %q is also used by node[%d]. Node identifiers must be unique.", id, first)})
				continue
			}
			nodeIDs[id] = i
			kind := workflowNodeKind(node)
			nodeKinds[id] = kind
			block, _ := node[kind].(map[string]any)
			outlets := map[string]bool{}
			outletsKnown := true
			if kind == "condition" || kind == "input" {
				list, known := workflowListOf(block, "outlets")
				outletsKnown = known
				seen := map[string]int{}
				for j, o := range list {
					om, _ := o.(map[string]any)
					switch oid := om["identifier"].(type) {
					case string:
						if _, dup := seen[oid]; dup {
							issues = append(issues, workflowGraphIssue{nodePath(i).AtName(kind).AtName("outlets").AtListIndex(j).AtName("identifier"),
								"Duplicate outlet identifier", fmt.Sprintf("The outlet identifier %q is used twice in node %q.", oid, id)})
						}
						seen[oid] = j
						outlets[oid] = true
					case workflowUnknown:
						outletsKnown = false
					}
				}
				if kind == "input" {
					issues = append(issues, workflowValidateButtons(nodePath(i), block)...)
				}
			}
			if outletsKnown {
				nodeOutlets[id] = outlets
			}
		case workflowUnknown:
			allNodeIDsKnown = false
		}
	}

	for i, raw := range connections {
		conn, _ := raw.(map[string]any)
		if conn == nil {
			continue
		}
		src, srcKnown := conn["source_identifier"].(string)
		tgt, tgtKnown := conn["target_identifier"].(string)
		if srcKnown && allNodeIDsKnown {
			if _, ok := nodeIDs[src]; !ok {
				issues = append(issues, workflowGraphIssue{connPath(i).AtName("source_identifier"), "Unknown source node", fmt.Sprintf("No node has the identifier %q.", src)})
			}
		}
		if tgtKnown && allNodeIDsKnown {
			if _, ok := nodeIDs[tgt]; !ok {
				issues = append(issues, workflowGraphIssue{connPath(i).AtName("target_identifier"), "Unknown target node", fmt.Sprintf("No node has the identifier %q.", tgt)})
			}
		}
		if fb, ok := conn["fallback"].(bool); ok && !fb {
			issues = append(issues, workflowGraphIssue{connPath(i).AtName("fallback"), "Invalid fallback", "Only true is accepted for \"fallback\": omit the attribute instead of setting it to false."})
		}
		if !srcKnown || workflowAnyUnknown(conn, "source_outlet_identifier", "fallback") {
			continue
		}
		kind, found := nodeKinds[src]
		if !found {
			continue
		}
		outlet, hasOutlet := conn["source_outlet_identifier"].(string)
		hasOutlet = hasOutlet && outlet != ""
		fallback, _ := conn["fallback"].(bool)
		switch kind {
		case "condition":
			switch {
			case hasOutlet == fallback:
				issues = append(issues, workflowGraphIssue{connPath(i), "Invalid connection from a condition node",
					fmt.Sprintf("A connection leaving the condition node %q must set exactly one of \"source_outlet_identifier\" and \"fallback = true\".", src)})
			case hasOutlet:
				if outlets, ok := nodeOutlets[src]; ok && !outlets[outlet] {
					issues = append(issues, workflowGraphIssue{connPath(i).AtName("source_outlet_identifier"), "Unknown outlet",
						fmt.Sprintf("The condition node %q has no outlet %q.", src, outlet)})
				}
			}
		case "input":
			if fallback {
				issues = append(issues, workflowGraphIssue{connPath(i).AtName("fallback"), "Invalid connection from an input node",
					fmt.Sprintf("\"fallback\" is only valid for connections leaving a condition node, not the input node %q.", src)})
			}
			if !hasOutlet {
				issues = append(issues, workflowGraphIssue{connPath(i).AtName("source_outlet_identifier"), "Missing outlet",
					fmt.Sprintf("A connection leaving the input node %q must set \"source_outlet_identifier\".", src)})
			} else if outlets, ok := nodeOutlets[src]; ok && !outlets[outlet] {
				issues = append(issues, workflowGraphIssue{connPath(i).AtName("source_outlet_identifier"), "Unknown outlet",
					fmt.Sprintf("The input node %q has no outlet %q.", src, outlet)})
			}
		default:
			if hasOutlet {
				issues = append(issues, workflowGraphIssue{connPath(i).AtName("source_outlet_identifier"), "Invalid source_outlet_identifier",
					fmt.Sprintf("Node %q (%s) has no outlets: do not set \"source_outlet_identifier\".", src, kind)})
			}
			if fallback {
				issues = append(issues, workflowGraphIssue{connPath(i).AtName("fallback"), "Invalid fallback",
					fmt.Sprintf("\"fallback\" is only valid for connections leaving a condition node, not %q (%s).", src, kind)})
			}
		}
	}
	return issues
}

// workflowValidateButtons checks the buttons of an input node: unique identifiers, and every outlet matches a button.
func workflowValidateButtons(nodePath path.Path, input map[string]any) []workflowGraphIssue {
	var issues []workflowGraphIssue
	ui, _ := input["user_inputs"].(map[string]any)
	buttons, known := workflowListOf(ui, "buttons")
	if !known {
		return nil
	}
	seen := map[string]int{}
	allKnown := true
	for j, b := range buttons {
		bm, _ := b.(map[string]any)
		switch id := bm["identifier"].(type) {
		case string:
			if _, dup := seen[id]; dup {
				issues = append(issues, workflowGraphIssue{nodePath.AtName("input").AtName("user_inputs").AtName("buttons").AtListIndex(j).AtName("identifier"),
					"Duplicate button identifier", fmt.Sprintf("The button identifier %q is used twice.", id)})
			}
			seen[id] = j
		case workflowUnknown:
			allKnown = false
		}
	}
	if !allKnown {
		return issues
	}
	list, _ := workflowListOf(input, "outlets")
	for j, o := range list {
		om, _ := o.(map[string]any)
		if id, ok := om["identifier"].(string); ok {
			if _, match := seen[id]; !match {
				issues = append(issues, workflowGraphIssue{nodePath.AtName("input").AtName("outlets").AtListIndex(j).AtName("identifier"),
					"Outlet without a button", fmt.Sprintf("The outlet %q does not match any identifier in user_inputs.buttons.", id)})
			}
		}
	}
	return issues
}
