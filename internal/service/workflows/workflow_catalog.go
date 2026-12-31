// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	workflowIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_:-]+$`)
	workflowButtonTextPattern = regexp.MustCompile(`^[^\s].*[^\s]$`)
)

const (
	workflowIdentifierRule = "Between 1 and 60 characters, letters, digits and `@`, `_`, `:`, `-` only (`^[\\p{L}0-9@_:-]+$`)."
	workflowButtonTextRule = "Between 1 and 15 characters, without leading or trailing whitespace."
)

// workflowNodeTypes lists the 14 node type blocks in documentation order. The block name is the snake-cased API tag.
var workflowNodeTypeNames = []string{
	"ai", "ai_agent", "condition", "event_trigger", "execute_workflow", "input", "integration_action", "kafka",
	"schedule_trigger", "self_serve_trigger", "summary", "upsert_entity", "webhook", "workflow_trigger",
}

func workflowIdentifierAttr(name, desc string) workflowField {
	return workflowStr(name, desc).length(1, 60).matches(workflowIdentifierPattern, workflowIdentifierRule)
}

// workflowTimeoutAttr is timeout_minutes; def is the default Port applies when it is left out (0: it depends on the node).
func workflowTimeoutAttr(note string, def int64) workflowField {
	f := workflowInt("timeout_minutes", "The maximum time in minutes a run of this node may stay open before it times out. "+
		"When omitted, Port applies its default"+note+".").rangeInt(60, 43200)
	if def > 0 {
		f = f.dflt(def)
	}
	return f
}

func workflowOnFailureAttr(def string) workflowField {
	return workflowStr("on_failure", "The action to take if the node fails. Defaults to `"+def+"`.").enum("continue", "terminate").dflt(def)
}

func workflowPublishedAttr() workflowField {
	return workflowFlag("published", "Whether to publish the trigger.").dflt(true)
}

func workflowStatusLabel(name, desc string) workflowField {
	return workflowObj(name, desc,
		workflowStr("text", "The label text. Supports JQ expressions for dynamic content.").nonEmpty().whenSet(),
		workflowStr("variant", "Semantic variant controlling the label color/style.").enum("success", "alert"),
	).isBlock()
}

func workflowMethodAttr(desc string) workflowField {
	return workflowStr("method", desc).enum("GET", "POST", "PUT", "PATCH", "DELETE").dflt("POST")
}

// workflowNodeBlocks returns the 14 type blocks (plan section 3.2). Each is Optional in the schema; the fields the API
// requires are checked only while the block is set (present-only Required).
func workflowNodeBlocks() []workflowField {
	conditionOutlets := workflowObjs("outlets", "The branches of the condition, evaluated in order.",
		workflowIdentifierAttr("identifier", "The identifier of the outlet, referenced by a connection's `source_outlet_identifier`.").required(),
		workflowStr("expression", "The JQ expression that selects this outlet.").nonEmpty().required(),
		workflowStr("title", "The title of the outlet.").length(0, 100),
		workflowStatusLabel("status_label", "A custom status label displayed on the node run."),
		workflowStatusLabel("workflow_status_label", "A custom status label displayed on the workflow run."),
	).isBlock().keyedBy("identifier")

	inputOutlets := workflowObjs("outlets", "The branches of the input node, each bound to a button.",
		workflowIdentifierAttr("identifier", "The identifier of the outlet. Must match a button identifier.").required(),
		workflowInt("num_of_responders", "How many responders must press the button before the workflow continues.").atLeast(1).required().apiName("numOfResponders"),
		workflowStr("title", "The title of the outlet.").length(0, 100),
		workflowStatusLabel("status_label", "A custom status label displayed on the node run."),
		workflowStatusLabel("workflow_status_label", "A custom status label displayed on the workflow run."),
	).isBlock().keyedBy("identifier")
	inputOutlets.objTo = func(api map[string]any) error {
		api["evaluationMethod"] = "button"
		return nil
	}

	notifications := workflowObjs("notifications", "Notifications sent when the input node starts waiting.",
		workflowStr("target", "The notification target. A `slack` notification takes no other attributes: the Port Slack app sends a direct message to each of the node's responders. "+
			"Slack delivery requires the Port Slack app to be installed in the organization, and responders who have not connected their Slack account are skipped. "+
			"An input node can have at most one `slack` notification.").enum("email", "webhook", "slack").required(),
		workflowObjs("fields", "The fields rendered in the email notification. Only valid when `target` is `email`.",
			workflowStr("label", "The label of the field.").required(),
			workflowStr("value", "The value of the field.").required(),
		).isBlock(),
		workflowStr("url", "The webhook URL. Required when `target` is `webhook`."),
		workflowMethodAttr("The webhook HTTP method. Only valid when `target` is `webhook`."),
		workflowStrMap("headers", "The webhook headers. Only valid when `target` is `webhook`. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials."),
		workflowJSONField("body", "The webhook body as a JSON encoded string. Only valid when `target` is `webhook`. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials.", workflowJSONObject),
		workflowFlag("agent", "Whether to route the webhook through the Port agent. Only valid when `target` is `webhook`."),
	).isBlock().rules(workflowRuleNotification())
	notifications.objTo = func(api map[string]any) error {
		if api["target"] == "email" {
			if _, ok := api["fields"]; !ok {
				api["fields"] = []any{}
			}
		}
		return nil
	}

	contexts := workflowObjs("contexts", "Where the trigger is surfaced in the UI.",
		workflowStr("on", "The context type.").enum("CREATE_ENTITY", "ENTITY", "SELF_SERVICE_HUB").required(),
		workflowStr("blueprint_identifier", "The blueprint the trigger creates an entity for. Required when `on` is `CREATE_ENTITY`.").nonEmpty(),
		workflowStr("user_input", "The user input the trigger is bound to. Required when `on` is `ENTITY`.").nonEmpty(),
		workflowFlag("visible", "Whether to show the trigger in the Self-Service Hub. Required when `on` is `SELF_SERVICE_HUB`. "+
			"A trigger without a `SELF_SERVICE_HUB` context is shown. A hidden trigger stays published and can still be run from entity pages, dashboards, links, the API and AI agents; this is not an access control."),
	).isBlock().rules(workflowRuleContext())
	contexts.objTo = func(api map[string]any) error {
		keep := map[string]string{"CREATE_ENTITY": "blueprintIdentifier", "ENTITY": "userInput", "SELF_SERVICE_HUB": "visible"}[fmt.Sprint(api["on"])]
		for _, key := range []string{"blueprintIdentifier", "userInput", "visible"} {
			if key != keep {
				delete(api, key)
			}
		}
		return nil
	}

	permissions := workflowObj("permissions", "Who is allowed to execute this trigger.",
		workflowStrs("users", "The emails of the users the permission applies to. They must exist in the organization."),
		workflowStrs("roles", "The roles the permission applies to."),
		workflowStrs("teams", "The identifiers of the teams the permission applies to. They must exist in the organization."),
		workflowJSONField("policy", "A JSON encoded RBAC query that dynamically resolves who is permitted, of the form "+
			"`{\"combinator\":\"and\",\"rules\":[{\"property\":{\"context\":\"user\",\"property\":\"department\"},\"operator\":\"=\",\"value\":\"engineering\"}]}`. "+
			"`context` is one of `user`, `userTeams`, `form`, `workflowRun`.", workflowJSONObject),
	).isBlock()

	mapping := workflowObj("mapping", "The entity fields to upsert.",
		workflowStr("identifier", "The identifier of the entity to upsert."),
		workflowStr("title", "The title of the entity to upsert."),
		workflowStr("icon", "The icon of the entity to upsert."),
		workflowStrs("teams", "The teams of the entity to upsert. Values may contain `{{ }}` template expressions that are resolved when the node runs.").apiName("team"),
		workflowJSONField("properties", "The properties of the entity as a JSON encoded string.", workflowJSONObject),
		workflowJSONField("relations", "The relations of the entity as a JSON encoded string.", workflowJSONObject),
	).isBlock().whenSet().forced()
	mapping.objFrom = func(api map[string]any) error {
		if team, ok := api["team"].(string); ok {
			api["team"] = []any{team}
		}
		return nil
	}

	eventCondition := workflowObj("condition", "A JQ condition gating whether the event starts the workflow.",
		workflowStrs("expressions", "The JQ expressions evaluated against the event.").whenSet(),
		workflowStr("combinator", "How the expressions are combined.").enum("and", "or"),
	).isBlock()

	ai := workflowObj("ai", "An AI node that runs a prompt through Port AI.",
		workflowStr("user_prompt", "The message or query processed by Port AI.").whenSet(),
		workflowStr("system_prompt", "Instructions describing the AI's role and operational rules."),
		workflowStr("provider", "The AI provider to use. Must be set together with `model`."),
		workflowStr("model", "The AI model to use. Must be set together with `provider`."),
		workflowStrs("tools", "Regex patterns matched against the available tool names."),
		workflowObjs("mcp_servers", "The MCP servers available to the AI node.",
			workflowStr("identifier", "The identifier of the MCP server.").required(),
		).size(5).apiName("mcpServers"),
		workflowJSONField("output_schema", "A JSON schema, encoded as a JSON string, the AI response is validated against.", workflowJSONSchema),
		workflowTimeoutAttr(" for this node type (`1440`, one day)", 1440),
	).isBlock().rules(workflowRulePair("provider", "model"))

	aiAgent := workflowObj("ai_agent", "An AI agent node that invokes a configured Port AI agent.",
		workflowStr("user_prompt", "The message or query processed by the agent.").whenSet(),
		workflowStr("agent_identifier", "The identifier of the agent to invoke.").whenSet(),
		workflowStr("provider", "The AI provider to use. Must be set together with `model`."),
		workflowStr("model", "The AI model to use. Must be set together with `provider`."),
		workflowJSONField("output_schema", "A JSON schema, encoded as a JSON string, the agent response is validated against.", workflowJSONSchema),
		workflowTimeoutAttr(" for this node type (`1440`, one day)", 1440),
	).isBlock().rules(workflowRulePair("provider", "model"))

	condition := workflowObj("condition", "A condition node that branches the workflow based on JQ expressions. Connections leaving this node must set `source_outlet_identifier` or `fallback`.",
		conditionOutlets,
		workflowTimeoutAttr(" for this node type (`60`)", 60),
	).isBlock()
	condition.objTo = func(api map[string]any) error {
		if _, ok := api["outlets"]; !ok {
			api["outlets"] = []any{}
		}
		return nil
	}

	eventTrigger := workflowObj("event_trigger", "An event trigger node that starts the workflow when an entity event occurs.",
		workflowStr("type", "The event type that triggers the workflow.").enum("ENTITY_CREATED", "ENTITY_UPDATED", "ENTITY_DELETED", "TIMER_EXPIRED", "ANY_ENTITY_CHANGE").whenSet(),
		workflowStr("blueprint_identifier", "The blueprint identifier the event relates to.").nonEmpty().whenSet(),
		workflowStr("property_identifier", "The property identifier the timer event relates to. Required for the `TIMER_EXPIRED` event type."),
		eventCondition,
		workflowPublishedAttr(),
	).isBlock().rules(workflowRuleTimerProperty())
	eventTrigger.objTo = func(api map[string]any) error {
		event := map[string]any{}
		for _, key := range []string{"type", "blueprintIdentifier", "propertyIdentifier"} {
			if v, ok := api[key]; ok {
				event[key] = v
				delete(api, key)
			}
		}
		api["event"] = event
		if cond, ok := api["condition"].(map[string]any); ok {
			cond["type"] = "JQ"
		}
		return nil
	}
	eventTrigger.objFrom = func(api map[string]any) error {
		if event, ok := api["event"].(map[string]any); ok {
			for _, key := range []string{"type", "blueprintIdentifier", "propertyIdentifier"} {
				if v, ok := event[key]; ok {
					api[key] = v
				}
			}
			delete(api, "event")
		}
		return nil
	}

	executeWorkflow := workflowObj("execute_workflow", "An execute workflow node that starts a run of another workflow through one of its `workflow_trigger` nodes. "+
		"A workflow cannot execute itself, directly or through other workflows: Port fails such a run when it starts.",
		workflowStr("workflow_identifier", "The identifier of the workflow to execute.").whenSet(),
		workflowStr("trigger_identifier", "The identifier of the `workflow_trigger` node in the executed workflow through which it is run.").whenSet(),
		workflowJSONField("input", "The input passed to the executed workflow as a JSON encoded object, available as the output of its trigger node. String values support JQ templates. Defaults to `{}`.", workflowJSONObject),
		workflowFlag("wait", "Whether to wait for the executed workflow run to conclude before continuing.").dflt(true),
		workflowStr("on_failure", "The action to take if the executed workflow run fails. Can only be set when `wait` is `true`. When omitted, the run terminates.").enum("continue", "terminate"),
		workflowTimeoutAttr(" of `1440` (1 day)", 1440),
	).isBlock().rules(workflowRuleOnFailureWait())
	executeWorkflow.objTo = func(api map[string]any) error {
		if _, ok := api["input"]; !ok {
			api["input"] = map[string]any{}
		}
		return nil
	}

	input := workflowObj("input", "An input node that pauses the workflow and waits for a human response. Connections leaving this node must set `source_outlet_identifier`.",
		workflowStr("description", "The description shown on the response form."),
		workflowUserInputsField(true),
		inputOutlets,
		notifications,
		workflowObj("responders", "Who is allowed to respond to this input node.",
			workflowStrs("users", "The emails of the users allowed to respond. They must exist in the organization."),
			workflowStrs("roles", "The roles allowed to respond."),
			workflowStrs("teams", "The identifiers of the teams allowed to respond. They must exist in the organization."),
			workflowJSONField("users_query", "A JSON encoded entity search query, run against the `_user` blueprint, resolving additional responders.", workflowJSONObject),
		).isBlock(),
		workflowTimeoutAttr(" for this node type (`10080`, 7 days)", 10080),
	).isBlock().rules(workflowRuleInputSlack())
	input.objTo = func(api map[string]any) error {
		if _, ok := api["outlets"]; !ok {
			api["outlets"] = []any{}
		}
		return nil
	}

	integrationAction := workflowObj("integration_action", "An integration action node that invokes an installed integration.",
		workflowStr("integration_provider", "The provider of the integration action.").whenSet(),
		workflowStr("integration_invocation_type", "The invocation type of the integration action.").whenSet(),
		workflowJSONField("execution_properties", "The integration action execution properties as a JSON encoded string. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials.", workflowJSONAny).
			apiName("integrationActionExecutionProperties").whenSet(),
		workflowStr("installation_id", "The installation id of the integration. Cannot be set when `defer_integration_installation` is `true`."),
		workflowFlag("defer_integration_installation", "Whether to resolve the installation when the node runs instead of when the workflow is saved."),
		workflowFlag("enable_identity_propagation", "Whether to propagate the identity of the user who started the run to the integration."),
		workflowOnFailureAttr("terminate"),
		workflowTimeoutAttr(" per run: `4320` for every `cursor-cloud-agents` action, `1440` otherwise", 0),
	).isBlock().rules(workflowRuleInstallation())
	integrationAction.norm = func(v, p map[string]any) {
		if p != nil && p["installation_id"] == nil && p["defer_integration_installation"] == true {
			v["installation_id"] = nil
		}
	}

	kafka := workflowObj("kafka", "A Kafka node that publishes a message to the organization's Kafka topic.",
		workflowJSONField("payload", "The Kafka message payload as a JSON encoded string.", workflowJSONObjectArray),
		workflowOnFailureAttr("terminate"),
		workflowTimeoutAttr(" for this node type (`60`)", 60),
	).isBlock()

	scheduleTrigger := workflowObj("schedule_trigger", "A schedule trigger node that starts the workflow on a cron schedule.",
		workflowStr("cron", "The cron expression defining when the workflow triggers (e.g. `0 9 * * 1-5`), evaluated in UTC.").nonEmpty().whenSet(),
		workflowPublishedAttr(),
	).isBlock()

	selfServe := workflowObj("self_serve_trigger", "A self service trigger node that starts the workflow from a user submitted form.",
		workflowUserInputsField(false),
		workflowStr("action_card_button_text", "The text of the button displayed on the self service card.").length(1, 15).matches(workflowButtonTextPattern, workflowButtonTextRule),
		workflowStr("execute_action_button_text", "The text of the button that executes the workflow.").length(1, 15).matches(workflowButtonTextPattern, workflowButtonTextRule),
		workflowPublishedAttr(),
		permissions,
		workflowStr("variant", "The trigger variant.").enum("DEFAULT", "ALERT"),
		contexts,
	).isBlock()

	summary := workflowObj("summary", "A summary node that writes Markdown to the workflow run page.",
		workflowStr("summary", "Markdown shown on the run page. Supports JQ templates in `{{ }}`, for example `{{ .outputs.deploy.status }}`. "+
			"The rendered text is limited to 10,000 characters, and `.secrets` is not allowed in the template.").whenSet(),
		workflowOnFailureAttr("continue"),
		workflowTimeoutAttr(" for this node type (`60`)", 60),
	).isBlock()

	upsertEntity := workflowObj("upsert_entity", "An upsert entity node that creates or updates an entity in the catalog.",
		workflowStr("blueprint_identifier", "The identifier of the blueprint to upsert into.").whenSet(),
		mapping,
		workflowOnFailureAttr("terminate"),
		workflowTimeoutAttr(" for this node type (`60`)", 60),
	).isBlock()

	webhook := workflowObj("webhook", "A webhook node that sends an HTTP request.",
		workflowStr("url", "The URL of the webhook.").whenSet(),
		workflowFlag("agent", "Whether to route the request through the Port agent.").dflt(false),
		workflowFlag("id_token_passthrough", "Whether to pass the Port ID token of the user who started the run to the endpoint."),
		workflowFlag("synchronized", "Whether to send the request synchronously.").dflt(true),
		workflowMethodAttr("The HTTP method."),
		workflowStrMap("headers", "The HTTP headers of the request. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials."),
		workflowJSONField("body", "The request body as a JSON encoded string. Stored in state and in Port: prefer `{{ .secrets.<name> }}` references over literal credentials.", workflowJSONObjectArray),
		workflowStr("on_timeout", "The action to take if the webhook times out.").enum("fail", "continue").dflt("fail"),
		workflowOnFailureAttr("terminate"),
		workflowTimeoutAttr(" per run: `1440` when `agent` is true or `synchronized` is false, `60` otherwise", 0),
	).isBlock()

	workflowTrigger := workflowObj("workflow_trigger", "A workflow trigger node that lets other workflows execute this workflow through an `execute_workflow` node. "+
		"The input passed by the calling workflow is available as the output of this node.",
		workflowPublishedAttr(),
		workflowStrMap("output", "A map of output keys to JQ expressions evaluated against the run when it concludes successfully. "+
			"The result is returned to the calling `execute_workflow` node only when it waits for completion (`wait = true`).").
			notKeys("workflowRunIdentifier", "status", "error"),
		workflowJSONField("input_schema", "A JSON schema, encoded as a JSON string, that the `input` of an `execute_workflow` node calling this trigger is validated against before the run starts. "+
			"It is compiled as a draft-07 JSON Schema on save. When the input does not match, the calling node fails and this workflow does not run. When omitted, the input is not validated.", workflowJSONSchema),
	).isBlock()

	blocks := []workflowField{ai, aiAgent, condition, eventTrigger, executeWorkflow, input, integrationAction, kafka, scheduleTrigger, selfServe, summary, upsertEntity, webhook, workflowTrigger}
	for i := range blocks {
		blocks[i].api = blocks[i].name
		blocks[i].force = true
	}
	return blocks
}

// workflowNodeField is the repeatable `node` block: node level fields plus exactly one type block.
func workflowNodeField() workflowField {
	kids := []workflowField{
		workflowIdentifierAttr("identifier", "The identifier of the node. Unique within the workflow.").required(),
		workflowStr("title", "The title of the node.").length(0, 100),
		workflowStr("description", "The description of the node.").length(0, 1100),
		workflowStr("icon", "The icon of the node."),
		workflowStrs("links", "Link templates (supporting `{{ .result.field }}` interpolation) evaluated when the node run completes.").size(3),
		workflowStrMap("variables", "Named expressions made available to the node at run time."),
		workflowFlag("verbose", "Whether to write extended per-node run logs in the workflow service.").dflt(false),
	}
	kids = append(kids, workflowNodeBlocks()...)
	node := workflowObjs("node", "A node of the workflow graph. Exactly one node config block must be set. A workflow needs at least one trigger node: set one `event_trigger`, `schedule_trigger`, `self_serve_trigger` or `workflow_trigger` block on one node, because Port rejects a workflow without a trigger node.", kids...).isBlock().keyedBy("identifier").canonical().size(100).rules(workflowRuleOneNodeType())
	node.api = "nodes"
	node.objTo = workflowNodeToAPI
	node.objFrom = workflowNodeFromAPI
	return node
}

func workflowNodeToAPI(api map[string]any) error {
	var blocks []string
	for _, name := range workflowNodeTypeNames {
		if _, ok := api[name]; ok {
			blocks = append(blocks, name)
		}
	}
	if len(blocks) != 1 {
		return fmt.Errorf("node %q must set exactly one type block, found %d", api["identifier"], len(blocks))
	}
	cfg, _ := api[blocks[0]].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfg["type"] = workflowUpperSnake(blocks[0])
	delete(api, blocks[0])
	api["config"] = cfg
	return nil
}

func workflowNodeFromAPI(api map[string]any) error {
	cfg, _ := api["config"].(map[string]any)
	tag, _ := cfg["type"].(string)
	block := strings.ToLower(tag)
	known := false
	for _, name := range workflowNodeTypeNames {
		if name == block {
			known = true
		}
	}
	if !known {
		return &workflowUnsupportedNodeError{node: fmt.Sprint(api["identifier"]), tag: tag}
	}
	inner := make(map[string]any, len(cfg))
	for k, v := range cfg {
		if k != "type" {
			inner[k] = v
		}
	}
	delete(api, "config")
	api[block] = inner
	return nil
}

// workflowUnsupportedNodeError is returned for a node type the provider does not model (R16: never dropped silently).
type workflowUnsupportedNodeError struct {
	node string
	tag  string
}

func (e *workflowUnsupportedNodeError) Error() string {
	return fmt.Sprintf("node %q has type %q, which this provider version cannot manage; remove the node in Port or manage the workflow outside Terraform", e.node, e.tag)
}

func workflowConnectionsField() workflowField {
	return workflowObjs("connections", "A directed connection between two nodes.",
		workflowStr("source_identifier", "The identifier of the source node.").required(),
		workflowStr("target_identifier", "The identifier of the target node.").required(),
		workflowStr("source_outlet_identifier", "The outlet of the source node this connection leaves from. Required for `condition` and `input` nodes, and not allowed for any other node type."),
		workflowStr("description", "The description of the connection."),
		workflowFlag("fallback", "Whether to mark this connection as the fallback branch of a `condition` node, taken when no outlet matches. Cannot be combined with `source_outlet_identifier`. Only `true` is accepted: omit the attribute instead of setting it to `false`."),
	).isBlock().keyedBy("source_identifier", "target_identifier", "source_outlet_identifier", "fallback").canonical()
}

// workflowRootFields are the top-level attributes and blocks the generic engine converts (identifier and the Computed
// attributes are handled by the resource).
func workflowRootFields() []workflowField {
	return []workflowField{
		workflowStr("title", "The title of the workflow.").length(0, 100),
		workflowStr("icon", "The icon of the workflow."),
		workflowStr("description", "The description of the workflow.").length(0, 1100),
		workflowStr("category", "A free-form category used to group the workflow.").length(0, 40),
		workflowNodeField(),
		workflowConnectionsField(),
	}
}
