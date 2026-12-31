// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/port-experimental/port_labs_tf_provider/internal/validate"
)

// Pointers into the pinned POST /v1/actions request schema (action_pinned_schema.json). Trigger variants are
// 0 = DAY-2 and DELETE, 1 = CREATE, 2 = automation; user input variants are 0 = default order, 1 = order, 2 = steps.
const (
	actionPtrCondition    = "/properties/trigger/oneOf/0/properties/condition"
	actionPtrInput        = "/properties/trigger/oneOf/1/properties/userInputs/oneOf/0/properties/properties/additionalProperties"
	actionPtrInputsReq    = "/properties/trigger/oneOf/1/properties/userInputs/oneOf/0/properties/required"
	actionPtrStepVisible  = "/properties/trigger/oneOf/1/properties/userInputs/oneOf/2/properties/steps/items/properties/visible"
	actionPtrTitleVisible = "/properties/trigger/oneOf/1/properties/userInputs/oneOf/0/properties/titles/additionalProperties/properties/visible"
	actionPtrKafkaPayload = "/properties/invocationMethod/oneOf/0/properties/payload"
	actionPtrWebhookBody  = "/properties/invocationMethod/oneOf/1/properties/body"
	actionPtrGithubInputs = "/properties/invocationMethod/oneOf/2/properties/workflowInputs"
	actionPtrIntegration  = "/properties/invocationMethod/oneOf/3/properties/integrationActionExecutionProperties"
	actionPtrGitlabVars   = "/properties/invocationMethod/oneOf/4/properties/pipelineVariables"
	actionPtrAzurePayload = "/properties/invocationMethod/oneOf/5/properties/payload"
	actionPtrUpsertMap    = "/properties/invocationMethod/oneOf/6/properties/mapping"
)

// actionKeyPattern is the pattern of the pinned schema for input identifiers (the keys of `properties` and `titles`).
var actionKeyPattern = regexp.MustCompile(`^[A-Za-z0-9@_=\\-]+$`)

// actionButtonTextPattern is the pattern of the pinned schema for the two button texts.
var actionButtonTextPattern = regexp.MustCompile(`^[^\s].*[^\s]$`)

const (
	actionJSONWording      = "Use jsonencode() to build it. The document is checked at plan against the Port API schema; its keys are the API's (camelCase)."
	actionBoolOrJQWording  = "Set it to `true` or `false`, or to a JQ template string. Must be non-empty."
	actionIdentifierRule   = "Must be a Port action identifier: letters, digits, and `@_.+:=-`, and not `.` or `..` alone."
	actionKeyRule          = "Keys must match `^[A-Za-z0-9@_=\\-]+$`."
	actionOperationEnum    = "Allowed values are `CREATE`, `DAY-2`, and `DELETE`."
	actionEventTypeEnum    = "Allowed values are `ENTITY_CREATED`, `ENTITY_UPDATED`, `ENTITY_DELETED`, `TIMER_PROPERTY_EXPIRED`, `ANY_ENTITY_CHANGE`, `RUN_CREATED`, `RUN_UPDATED`, and `ANY_RUN_CHANGE`."
	actionButtonTextRule   = "Must be 1 to 15 characters, must not start or end with whitespace, and must match `^[^\\s].*[^\\s]$`."
	actionBlueprintIDRule  = "Must be non-empty."
	actionIntegrationTypes = "Allowed values are `dispatch_workflow`, `trigger_pipeline`, and `update_repo_external_custom_properties`."
)

var actionEventTypes = []string{
	"ENTITY_CREATED", "ENTITY_UPDATED", "ENTITY_DELETED", "TIMER_PROPERTY_EXPIRED",
	"ANY_ENTITY_CHANGE", "RUN_CREATED", "RUN_UPDATED", "ANY_RUN_CHANGE",
}

var actionOperations = []string{"CREATE", "DAY-2", "DELETE"}

// actionURIValidator requires an absolute URI such as https://example.com/hook (the pinned schema's "uri" format).
type actionURIValidator struct{}

var _ validator.String = actionURIValidator{}

func (actionURIValidator) Description(_ context.Context) string {
	return "must be an absolute URI"
}

func (v actionURIValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (actionURIValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	u, err := url.Parse(req.ConfigValue.ValueString())
	if err != nil || u.Scheme == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid URI", "url must be an absolute URI such as https://example.com/hook")
	}
}

func actionNonEmptyStrings() validator.List {
	return listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))
}

func actionKeys() validator.Map {
	return mapvalidator.KeysAre(stringvalidator.RegexMatches(actionKeyPattern, "must match ^[A-Za-z0-9@_=\\-]+$"))
}

func actionButtonText(tf, api, desc string) *actionField {
	return actionString(tf, api, desc+" "+actionButtonTextRule,
		actionStrVal(stringvalidator.LengthBetween(1, 15), stringvalidator.RegexMatches(actionButtonTextPattern, "must not start or end with whitespace")))
}

func actionUserInputsSpec() *actionField {
	return actionObject("user_inputs", "userInputs",
		"Inputs the user fills in when running the action. Set `properties`, and optionally `required`, `titles`, and either `order` or `steps`.",
		[]*actionField{
			actionJSONMap("properties", "properties",
				"Map of input identifiers to the JSON document that defines each input. Use jsonencode() to build each value. "+actionKeyRule+
					" Each value is an object with a `type` of `string`, `number`, `boolean`, `object`, or `array`, and any other setting of the input Port accepts, such as `title`, `description`, `default`, `enum`, `format`, `blueprint`, `dependsOn`, `visible`, `dataset`, and `sort`. "+
					"Each value is checked at plan against the Port API schema; its keys are the API's (camelCase).",
				actionReq(), actionPointer(actionPtrInput), actionMapVal(actionKeys())),
			actionJSON("required", "required",
				"JSON document of the required inputs: a list of input identifiers, or an object with a `jqQuery` string that resolves to such a list. "+actionJSONWording,
				actionPointer(actionPtrInputsReq)),
			actionStringList("order", "order",
				"Order the inputs appear in, as a list of input identifiers. Each item must be non-empty. Conflicts with `steps`.",
				actionListVal(actionNonEmptyStrings(), listvalidator.ConflictsWith(path.MatchRelative().AtParent().AtName("steps")))),
			actionObjectList("steps", "steps",
				"Steps the inputs are split into. Conflicts with `order`.",
				[]*actionField{
					actionString("title", "title", "Title of the step. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
					actionStringList("order", "order", "Order of the inputs in the step, as a list of input identifiers. Each item must be non-empty.", actionListVal(actionNonEmptyStrings())),
					actionJSON("visible", "visible",
						"JSON document that sets whether the step is visible: `true`, `false`, or an object with a `jqQuery` string. "+actionJSONWording,
						actionPointer(actionPtrStepVisible)),
				},
				actionListVal(listvalidator.ConflictsWith(path.MatchRelative().AtParent().AtName("order")))),
			actionObjectMap("titles", "titles",
				"Map of input identifiers to the title settings of the input. "+actionKeyRule,
				[]*actionField{
					actionString("title", "title", "Title shown for the input. Must be 1 to 140 characters.", actionStrVal(stringvalidator.LengthBetween(1, 140))),
					actionString("description", "description", "Description shown for the input. Must be 1 to 1000 characters.", actionStrVal(stringvalidator.LengthBetween(1, 1000))),
					actionJSON("visible", "visible",
						"JSON document that sets whether the input is visible: `true`, `false`, or an object with a `jqQuery` string. "+actionJSONWording,
						actionPointer(actionPtrTitleVisible)),
				},
				actionMapVal(actionKeys())),
		},
		actionReq())
}

func actionTriggerSpec() *actionField {
	selfService := actionObject("self_service", "", "Self-service trigger: users run the action from the Port UI. Exactly one of `self_service` and `automation` must be set.",
		[]*actionField{
			actionString("operation", "operation", "Operation the action performs. "+actionOperationEnum+" `CREATE` actions create a new entity; `DAY-2` and `DELETE` actions run on an existing entity.",
				actionReq(), actionStrVal(stringvalidator.OneOf(actionOperations...))),
			actionString("blueprint_identifier", "blueprintIdentifier",
				"Identifier of the blueprint the action belongs to. "+actionBlueprintIDRule+" Actions do not have to belong to a blueprint. Port checks that the blueprint exists when the action is applied.",
				actionStrVal(stringvalidator.LengthAtLeast(1))),
			actionButtonText("action_card_button_text", "actionCardButtonText", "Text of the button on the action card."),
			actionButtonText("execute_action_button_text", "executeActionButtonText", "Text of the button that runs the action."),
			actionJSON("condition", "condition",
				"JSON document of the search query that decides which entities the action is available for: `type` set to `SEARCH`, `combinator` (`and` or `or`), and `rules`. "+
					"Allowed only when `operation` is `DAY-2` or `DELETE`, and requires `blueprint_identifier`. "+actionJSONWording,
				actionPointer(actionPtrCondition)),
			actionUserInputsSpec(),
		}, actionVariant("self-service"))

	automation := actionObject("automation", "", "Automation trigger: Port runs the action when an event happens. Exactly one of `self_service` and `automation` must be set.",
		[]*actionField{
			actionObject("event", "event", "Event that triggers the automation.", []*actionField{
				actionString("type", "type", "Type of the event. "+actionEventTypeEnum, actionReq(), actionClosed(actionEventTypes), actionStrVal(stringvalidator.OneOf(actionEventTypes...))),
				actionString("blueprint_identifier", "blueprintIdentifier",
					"Identifier of the blueprint whose entities raise the event. Required, and allowed only, for the entity events and `TIMER_PROPERTY_EXPIRED`. "+actionBlueprintIDRule,
					actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("property_identifier", "propertyIdentifier",
					"Identifier of the timer property that expires. Required, and allowed only, when `type` is `TIMER_PROPERTY_EXPIRED`. "+actionBlueprintIDRule,
					actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("action_identifier", "actionIdentifier",
					"Identifier of the action whose runs raise the event. Required, and allowed only, when `type` is `RUN_CREATED`, `RUN_UPDATED`, or `ANY_RUN_CHANGE`. "+actionIdentifierRule,
					actionStrVal(validate.ActionIdentifier{})),
			}, actionReq()),
			actionObject("condition", "condition", "JQ condition that must hold for the automation to run.", []*actionField{
				actionStringList("expressions", "expressions", "JQ expressions to evaluate. They combine as set in `combinator`.", actionReq()),
				actionString("combinator", "combinator", "How the expressions combine. Allowed values are `and` and `or`. Port sets `and` when it is not configured, so the attribute is read back as `and`; removing it from the configuration resets it to `and`.",
					actionComputed(), actionStrVal(stringvalidator.OneOf("and", "or"))),
			}, actionConst(map[string]any{"type": "JQ"})),
		}, actionVariant("automation"))

	return actionUnion("trigger", "trigger", "Trigger of the action: a self-service trigger or an automation trigger. Set exactly one of `self_service` and `automation`.",
		[]*actionField{selfService, automation}, actionReq())
}

func actionInvocationSpec() *actionField {
	return actionUnion("invocation_method", "invocationMethod",
		"How Port runs the action: set exactly one of `kafka`, `webhook`, `github`, `gitlab`, `azure_devops`, `upsert_entity`, and `integration_action`.",
		[]*actionField{
			actionObject("kafka", "", "Publishes the run to the Port Kafka topic of the organization.", []*actionField{
				actionJSON("payload", "payload", "JSON document sent as the run payload: an object or a list. "+actionJSONWording, actionPointer(actionPtrKafkaPayload)),
			}, actionVariant("KAFKA")),
			actionObject("webhook", "", "Calls a webhook.", []*actionField{
				actionString("url", "url", "URL of the webhook. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("method", "method", "HTTP method of the call. Must be non-empty.", actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionBoolString("agent", "agent", "Whether the Port agent calls the webhook. "+actionBoolOrJQWording, actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionBoolString("synchronized", "synchronized", "Whether Port waits for the webhook to finish the run. "+actionBoolOrJQWording, actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionStringMap("headers", "headers", "HTTP headers of the call. Headers are stored in Terraform state and in Port in plain text: use Port secret templates for credentials."),
				actionJSON("body", "body", "JSON document sent as the body of the call: an object or a list. "+actionJSONWording, actionPointer(actionPtrWebhookBody)),
			}, actionVariant("WEBHOOK")),
			actionObject("github", "", "Dispatches a GitHub workflow.", []*actionField{
				actionString("org", "org", "GitHub organization that owns the repository. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("repo", "repo", "Repository that holds the workflow. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("workflow", "workflow", "Name of the workflow file to dispatch. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionJSON("workflow_inputs", "workflowInputs", "JSON object of the workflow inputs. "+actionJSONWording, actionPointer(actionPtrGithubInputs)),
				actionBoolString("report_workflow_status", "reportWorkflowStatus", "Whether Port reports the workflow status back to the run. "+actionBoolOrJQWording, actionStrVal(stringvalidator.LengthAtLeast(1))),
			}, actionVariant("GITHUB")),
			actionObject("gitlab", "", "Triggers a GitLab pipeline.", []*actionField{
				actionString("project_name", "projectName", "Name of the GitLab project. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("group_name", "groupName", "Name of the GitLab group that owns the project. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("default_ref", "defaultRef", "Branch or tag the pipeline runs on. Must be non-empty.", actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionJSON("pipeline_variables", "pipelineVariables", "JSON object of the pipeline variables. "+actionJSONWording, actionPointer(actionPtrGitlabVars)),
			}, actionVariant("GITLAB")),
			actionObject("azure_devops", "", "Triggers an Azure DevOps pipeline through a webhook.", []*actionField{
				actionString("webhook", "webhook", "Name of the Azure DevOps webhook. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("org", "org", "Azure DevOps organization. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionJSON("payload", "payload", "JSON document sent as the payload: an object or a list. "+actionJSONWording, actionPointer(actionPtrAzurePayload)),
			}, actionVariant("AZURE_DEVOPS")),
			actionObject("upsert_entity", "", "Creates or updates an entity in the Port catalog.", []*actionField{
				actionString("blueprint_identifier", "blueprintIdentifier", "Identifier of the blueprint of the entity. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionJSON("mapping", "mapping",
					"JSON object that maps the run to the entity, with the optional keys `identifier`, `title`, `icon`, `team`, `properties`, and `relations`. "+actionJSONWording,
					actionReq(), actionPointer(actionPtrUpsertMap)),
			}, actionVariant("UPSERT_ENTITY")),
			actionObject("integration_action", "", "Runs an action of an Ocean integration installation.", []*actionField{
				actionString("installation_id", "installationId", "Identifier of the integration installation. Must be non-empty.", actionReq(), actionStrVal(stringvalidator.LengthAtLeast(1))),
				actionString("integration_action_type", "integrationActionType", "Type of the integration action. "+actionIntegrationTypes,
					actionReq(), actionStrVal(stringvalidator.OneOf("dispatch_workflow", "trigger_pipeline", "update_repo_external_custom_properties"))),
				actionJSON("integration_action_execution_properties", "integrationActionExecutionProperties",
					"JSON object of the properties the integration action runs with. "+actionJSONWording,
					actionReq(), actionPointer(actionPtrIntegration)),
			}, actionVariant("INTEGRATION_ACTION")),
		}, actionReq())
}

func actionRequiredApprovalSpec() *actionField {
	return actionUnion("required_approval", "requiredApproval",
		"Approval that a run needs before it starts: set `boolean` or `user_s`, not both. Leave it out when runs need no approval.",
		[]*actionField{
			actionBool("boolean", "", "Whether to require approval for runs. Set it to `true` to require approval from any user, or to `false` to require none."),
			actionObject("user_s", "", "Requires approval from users.", []*actionField{
				actionString("type", "type", "How many approvals a run needs. Allowed values are `ANY` (one approver is enough) and `ALL` (every approver must approve).",
					actionReq(), actionStrVal(stringvalidator.OneOf("ANY", "ALL"))),
			}),
		})
}

func actionApprovalNotificationSpec() *actionField {
	return actionUnion("approval_notification", "approvalNotification",
		"How approvers are notified: set exactly one of `webhook`, `email`, and `none`. Port sends email notifications when it is not set. Set `none = {}` to turn notifications off.",
		[]*actionField{
			actionObject("webhook", "", "Notifies approvers through a webhook.", []*actionField{
				actionString("url", "url", "URL of the webhook. Must be an absolute URI.", actionReq(), actionStrVal(actionURIValidator{})),
				actionString("format", "format", "Format of the notification. Allowed values are `json` and `slack`.", actionStrVal(stringvalidator.OneOf("json", "slack"))),
			}, actionVariant("webhook")),
			actionObject("email", "", "Notifies approvers by email. Set it to `{}`.", nil, actionVariant("email")),
			actionObject("none", "", "Sends no notification. Set it to `{}`.", nil, actionVariant("none")),
		}, actionComputed())
}

// Package-level spec, built once.
var (
	actionSpecTrigger              = actionTriggerSpec()
	actionSpecInvocationMethod     = actionInvocationSpec()
	actionSpecRequiredApproval     = actionRequiredApprovalSpec()
	actionSpecApprovalNotification = actionApprovalNotificationSpec()
)
