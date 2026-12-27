package workflow

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/consts"
)

// CURSOR_AGENT is intentionally absent: it is still a live member of the service
// invocation union, but is deprecated and not exposed through Terraform.
//
// The integration action `deferIntegrationInstallation` field is omitted for a
// different reason. It lets a workflow be saved before its integration is installed,
// but Terraform users are expected to install the integration first, so an
// integration_action node always needs an installation_id that resolves against the
// integrations installed in the organization.
var nodeTypeBlockNames = []string{
	"self_serve_trigger",
	"event_trigger",
	"schedule_trigger",
	"workflow_trigger",
	"kafka",
	"webhook",
	"integration_action",
	"upsert_entity",
	"ai",
	"ai_agent",
	"execute_workflow",
	"summary",
	"condition",
	"decision",
	"input",
}

const workflowSecretNodesCredentialsNote = "Nodes that reference organization secrets (for example `{{ .secrets.MY_TOKEN }}` in templates) " +
	"may only be added or changed through the API by Port admins or machine users. " +
	"Configure the provider with admin or machine credentials when Terraform manages those nodes."

const (
	maxIdentifierLength  = 60
	maxTitleLength       = 100
	maxDescriptionLength = 1100
	maxCategoryLength    = 40
	maxNodesCount        = 100
	minTimeoutMinutes    = 60
	maxTimeoutMinutes    = 30 * 24 * 60
)

var identifierPattern = regexp.MustCompile(`^[\p{L}0-9@_:-]+$`)

func identifierValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtMost(maxIdentifierLength),
		stringvalidator.RegexMatches(identifierPattern, "must contain only letters, digits, and the characters @ _ : -"),
	}
}

func titleValidators() []validator.String {
	return []validator.String{stringvalidator.LengthAtMost(maxTitleLength)}
}

func descriptionValidators() []validator.String {
	return []validator.String{stringvalidator.LengthAtMost(maxDescriptionLength)}
}

func onFailureAttribute(defaultValue string) schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The action to take if the node fails. One of `continue`, `terminate`. Defaults to `" + defaultValue + "`.",
		Optional:            true,
		Computed:            true,
		Default:             stringdefault.StaticString(defaultValue),
		Validators: []validator.String{
			stringvalidator.OneOf("continue", "terminate"),
		},
	}
}

const timeoutMinutesDescription = "The maximum time in minutes a run of this node may stay open before it times out. " +
	"Between `60` and `43200` (30 days). "

func timeoutMinutesAttribute() schema.Attribute {
	return schema.Int64Attribute{
		MarkdownDescription: timeoutMinutesDescription + "When omitted, Port applies its default for this node type.",
		Optional:            true,
		Computed:            true,
		Validators:          []validator.Int64{int64validator.Between(minTimeoutMinutes, maxTimeoutMinutes)},
	}
}

func publishedAttribute() schema.Attribute {
	return schema.BoolAttribute{
		MarkdownDescription: "Whether the trigger is published.",
		Optional:            true,
		Computed:            true,
		Default:             booldefault.StaticBool(true),
	}
}

func statusLabelBlock(description string) schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"text": schema.StringAttribute{
				MarkdownDescription: "The label text. Supports JQ expressions for dynamic content.",
				Optional:            true,
			},
			"variant": schema.StringAttribute{
				MarkdownDescription: "Semantic variant controlling the label color/style. One of `success`, `alert`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.OneOf("success", "alert"),
				},
			},
		},
	}
}

func principalAttributes(noun string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"users": schema.ListAttribute{
			MarkdownDescription: "The emails of the users " + noun + ". They must exist in the organization.",
			Optional:            true,
			ElementType:         types.StringType,
		},
		"roles": schema.ListAttribute{
			MarkdownDescription: "The roles " + noun + ".",
			Optional:            true,
			ElementType:         types.StringType,
		},
		"teams": schema.ListAttribute{
			MarkdownDescription: "The identifiers of the teams " + noun + ". They must exist in the organization.",
			Optional:            true,
			ElementType:         types.StringType,
		},
	}
}

func permissionsBlock(description string) schema.Block {
	attributes := principalAttributes("the permission applies to")
	attributes["policy"] = schema.StringAttribute{
		MarkdownDescription: "A JSON encoded RBAC query that dynamically resolves who is permitted, of the form " +
			"`{\"combinator\":\"and\",\"rules\":[{\"property\":{\"context\":\"user\",\"property\":\"department\"},\"operator\":\"=\",\"value\":\"engineering\"}]}`. " +
			"`context` is one of `user`, `userTeams`, `form`, `workflowRun`.",
		Optional:   true,
		Validators: []validator.String{queryValidator("Invalid permissions policy")},
	}

	return schema.SingleNestedBlock{
		MarkdownDescription: description,
		Attributes:          attributes,
	}
}

func respondersBlock(description string) schema.Block {
	attributes := principalAttributes("allowed to respond")
	attributes["users_query"] = schema.StringAttribute{
		MarkdownDescription: "A JSON encoded entity search query, run against the `_user` blueprint, " +
			"resolving additional responders.",
		Optional:   true,
		Validators: []validator.String{queryValidator("Invalid responders query")},
	}

	return schema.SingleNestedBlock{
		MarkdownDescription: description,
		Attributes:          attributes,
	}
}

func userInputsAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"user_properties": userPropertiesSchema(),
		"titles": schema.MapNestedAttribute{
			MarkdownDescription: "Static titles rendered between the inputs of the form.",
			Optional:            true,
			NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"title": schema.StringAttribute{
						MarkdownDescription: "The title text.",
						Required:            true,
					},
					"description": schema.StringAttribute{
						MarkdownDescription: "The title description.",
						Optional:            true,
					},
					"visible": schema.BoolAttribute{
						MarkdownDescription: "The visibility of the title.",
						Optional:            true,
					},
					"visible_jq_query": schema.StringAttribute{
						MarkdownDescription: "The visibility condition jq query of the title.",
						Optional:            true,
						Validators: []validator.String{
							stringvalidator.ConflictsWith(path.MatchRelative().AtParent().AtName("visible")),
						},
					},
				},
			},
		},
		"required_jq_query": schema.StringAttribute{
			MarkdownDescription: "A jq query resolving which inputs are required.",
			Optional:            true,
		},
		"order_properties": schema.ListAttribute{
			MarkdownDescription: "The order the inputs are rendered in. Cannot be combined with `steps`.",
			Optional:            true,
			ElementType:         types.StringType,
		},
		"steps": schema.ListNestedAttribute{
			MarkdownDescription: "Splits the form into steps. Cannot be combined with `order_properties`.",
			Optional:            true,
			NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"title": schema.StringAttribute{
						MarkdownDescription: "The step's title (max 25 characters).",
						Required:            true,
						Validators: []validator.String{
							stringvalidator.LengthAtMost(25),
						},
					},
					"order": schema.ListAttribute{
						MarkdownDescription: "The order of the inputs in this step.",
						Required:            true,
						ElementType:         types.StringType,
					},
					"visible": schema.BoolAttribute{
						MarkdownDescription: "The visibility of the step.",
						Optional:            true,
					},
					"visible_jq_query": schema.StringAttribute{
						MarkdownDescription: "The visibility condition jq query of the step.",
						Optional:            true,
						Validators: []validator.String{
							stringvalidator.ConflictsWith(path.MatchRelative().AtParent().AtName("visible")),
						},
					},
					"validations": validationsSchema("Validation rules evaluated when the step is submitted."),
				},
			},
			Validators: []validator.List{
				listvalidator.ConflictsWith(
					path.MatchRelative().AtParent().AtName("order_properties"),
					path.MatchRelative().AtParent().AtName("validations"),
				),
			},
		},
		"validations": validationsSchema(
			"Validation rules evaluated against the whole form when it is submitted. " +
				"Cannot be combined with `steps`, add the rules to the individual steps instead.",
		),
	}
}

func validationsSchema(description string) schema.ListNestedAttribute {
	return schema.ListNestedAttribute{
		MarkdownDescription: description + " Up to 10 rules are allowed.",
		Optional:            true,
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"constraint": schema.StringAttribute{
					MarkdownDescription: "A jq expression that has to evaluate to `true` for the form to be valid.",
					Required:            true,
				},
				"message": schema.StringAttribute{
					MarkdownDescription: "The error message shown when the constraint evaluates to `false` (max 100 characters).",
					Required:            true,
					Validators: []validator.String{
						stringvalidator.LengthAtMost(100),
					},
				},
			},
		},
		Validators: []validator.List{
			listvalidator.SizeAtLeast(1),
			listvalidator.SizeAtMost(10),
		},
	}
}

func selfServeTriggerBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "A self service trigger node that starts the workflow from a user submitted form.",
		Attributes: map[string]schema.Attribute{
			"action_card_button_text": schema.StringAttribute{
				MarkdownDescription: "The text of the button displayed on the self service card (max 15 characters).",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 15),
				},
			},
			"execute_action_button_text": schema.StringAttribute{
				MarkdownDescription: "The text of the button that executes the workflow (max 15 characters).",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 15),
				},
			},
			"variant": schema.StringAttribute{
				MarkdownDescription: "The trigger variant. One of `DEFAULT`, `ALERT`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.OneOf("DEFAULT", "ALERT"),
				},
			},
			"published": publishedAttribute(),
		},
		Blocks: map[string]schema.Block{
			"user_inputs": schema.SingleNestedBlock{
				MarkdownDescription: "The form presented to the user when triggering the workflow.",
				Attributes:          userInputsAttributes(),
			},
			"permissions": permissionsBlock("Who is allowed to execute this trigger."),
			"contexts": schema.ListNestedBlock{
				MarkdownDescription: "Where the trigger is surfaced in the UI.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"on": schema.StringAttribute{
							MarkdownDescription: "The context type. One of `CREATE_ENTITY`, `ENTITY`, `SELF_SERVICE_HUB`.",
							Required:            true,
							Validators: []validator.String{
								stringvalidator.OneOf(consts.CreateEntityContext, consts.EntityContext, consts.SelfServiceHubContext),
							},
						},
						"visible": schema.BoolAttribute{
							MarkdownDescription: "Whether the trigger is shown in the Self-Service Hub. Required when `on` is `SELF_SERVICE_HUB`. " +
								"A trigger without a `SELF_SERVICE_HUB` context is shown. A hidden trigger stays published and can still be run " +
								"from entity pages, dashboards, links, the API and AI agents; this is not an access control.",
							Optional: true,
						},
						"blueprint_identifier": schema.StringAttribute{
							MarkdownDescription: "The blueprint the trigger creates an entity for. Required when `on` is `CREATE_ENTITY`.",
							Optional:            true,
						},
						"user_input": schema.StringAttribute{
							MarkdownDescription: "The user input the trigger is bound to. Required when `on` is `ENTITY`.",
							Optional:            true,
						},
					},
				},
			},
		},
	}
}

func eventTriggerBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An event trigger node that starts the workflow when an entity event occurs.",
		Attributes: map[string]schema.Attribute{
			"type": schema.StringAttribute{
				MarkdownDescription: "The event type that triggers the workflow. One of `ENTITY_CREATED`, `ENTITY_UPDATED`, `ENTITY_DELETED`, `TIMER_EXPIRED`, `ANY_ENTITY_CHANGE`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.OneOf(
						consts.EntityCreated,
						consts.EntityUpdated,
						consts.EntityDeleted,
						consts.WorkflowTimerExpired,
						consts.AnyEntityChange,
					),
				},
			},
			"blueprint_identifier": schema.StringAttribute{
				MarkdownDescription: "The blueprint identifier the event relates to.",
				Optional:            true,
			},
			"property_identifier": schema.StringAttribute{
				MarkdownDescription: "The property identifier the timer event relates to. Required for the `TIMER_EXPIRED` event type.",
				Optional:            true,
			},
			"published": publishedAttribute(),
		},
		Blocks: map[string]schema.Block{
			"condition": schema.SingleNestedBlock{
				MarkdownDescription: "A JQ condition gating whether the event starts the workflow.",
				Attributes: map[string]schema.Attribute{
					"expressions": schema.ListAttribute{
						MarkdownDescription: "The JQ expressions evaluated against the event.",
						Optional:            true,
						ElementType:         types.StringType,
					},
					"combinator": schema.StringAttribute{
						MarkdownDescription: "How the expressions are combined. One of `and`, `or`.",
						Optional:            true,
						Validators: []validator.String{
							stringvalidator.OneOf("and", "or"),
						},
					},
				},
			},
		},
	}
}

func scheduleTriggerBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "A schedule trigger node that starts the workflow on a cron schedule.",
		Attributes: map[string]schema.Attribute{
			"cron": schema.StringAttribute{
				MarkdownDescription: "The cron expression defining when the workflow triggers (e.g. `0 9 * * 1-5`), evaluated in UTC.",
				Optional:            true,
				Validators:          []validator.String{cronValidator()},
			},
			"published": publishedAttribute(),
		},
	}
}

// The execute_workflow node output already carries these keys, so the API
// rejects a workflow trigger output that declares them.
var executeWorkflowReservedOutputKeys = []string{"workflowRunIdentifier", "status", "error"}

func workflowTriggerBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "A workflow trigger node that lets other workflows execute this workflow through an " +
			"`execute_workflow` node. The input passed by the calling workflow is available as the output of this node.",
		Attributes: map[string]schema.Attribute{
			"published": schema.BoolAttribute{
				MarkdownDescription: "Whether the trigger is published. When `false`, other workflows cannot execute this workflow through this trigger.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"output": schema.MapAttribute{
				MarkdownDescription: "A map of output keys to JQ expressions evaluated against the run when it concludes successfully. " +
					"The result is returned to the calling `execute_workflow` node only when it waits for completion (`wait = true`). " +
					"The keys `workflowRunIdentifier`, `status` and `error` are reserved.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.Map{
					mapvalidator.KeysAre(stringvalidator.NoneOf(executeWorkflowReservedOutputKeys...)),
				},
			},
			"input_schema": schema.StringAttribute{
				MarkdownDescription: "A JSON schema, encoded as a JSON string, that the `input` of an `execute_workflow` node calling this trigger is validated against " +
					"before the run starts. Its `type` must be `object`, and it is compiled as a draft-07 JSON Schema on save. " +
					"When the input does not match, the calling node fails and this workflow does not run. When omitted, the input is not validated.",
				Optional:   true,
				Validators: []validator.String{objectSchemaValidator("input schema")},
			},
		},
	}
}

func executeWorkflowBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An execute workflow node that starts a run of another workflow through one of its `workflow_trigger` nodes. " +
			"A workflow cannot execute itself, directly or through other workflows: Port fails such a run when it starts.",
		Attributes: map[string]schema.Attribute{
			"workflow_identifier": schema.StringAttribute{
				MarkdownDescription: "The identifier of the workflow to execute.",
				Optional:            true,
			},
			"trigger_identifier": schema.StringAttribute{
				MarkdownDescription: "The identifier of the `workflow_trigger` node in the executed workflow through which it is run.",
				Optional:            true,
			},
			"input": schema.StringAttribute{
				MarkdownDescription: "The input passed to the executed workflow as a JSON encoded object, available as the output of its trigger node. " +
					"String values support JQ templates. Defaults to `{}`.",
				Optional:   true,
				Computed:   true,
				Default:    stringdefault.StaticString("{}"),
				Validators: []validator.String{jsonObjectValidator()},
			},
			"wait": schema.BoolAttribute{
				MarkdownDescription: "Whether to wait for the executed workflow run to conclude before continuing.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"on_failure": schema.StringAttribute{
				MarkdownDescription: "The action to take if the executed workflow run fails. One of `continue`, `terminate`. " +
					"Can only be set when `wait` is `true`. When omitted, the run terminates.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.OneOf("continue", "terminate"),
				},
			},
			"timeout_minutes": schema.Int64Attribute{
				MarkdownDescription: timeoutMinutesDescription + "When omitted, Port applies its default of `1440` (1 day).",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Int64{int64validator.Between(minTimeoutMinutes, maxTimeoutMinutes)},
			},
		},
	}
}

func summaryBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "A summary node that writes Markdown to the workflow run page.",
		Attributes: map[string]schema.Attribute{
			"summary": schema.StringAttribute{
				MarkdownDescription: "Markdown shown on the run page. Supports JQ templates in `{{ }}`, for example `{{ .outputs.deploy.status }}`. " +
					"The rendered text is limited to 10,000 characters, and `.secrets` is not allowed in the template.",
				Optional: true,
			},
			"on_failure":      onFailureAttribute("continue"),
			"timeout_minutes": timeoutMinutesAttribute(),
		},
	}
}

func decisionBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An AI decision node that asks Port AI a yes/no (`boolean`), multiple-choice (`choice`) or `score` question about `state` and continues down the matching outlet. " +
			"Connections leaving a `boolean` or `choice` decision node must set `source_outlet_identifier` (`yes`/`no`, or the `criteria` keys). `fallback` is not supported.",
		Attributes: map[string]schema.Attribute{
			"state": schema.StringAttribute{
				MarkdownDescription: "The context the AI evaluates the questions against. Accepts text or a JQ template in `{{ }}`. Exactly one of `state` or `state_json` must be set.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
					stringvalidator.ConflictsWith(path.MatchRelative().AtParent().AtName("state_json")),
				},
			},
			"state_json": schema.StringAttribute{
				MarkdownDescription: "The context the AI evaluates the questions against, as a JSON encoded object. Exactly one of `state` or `state_json` must be set.",
				Optional:            true,
				Validators:          []validator.String{jsonObjectValidator()},
			},
			"questions": schema.MapNestedAttribute{
				MarkdownDescription: "The question the node asks, keyed by an identifier. Exactly one question must be set. Use the key `decision`: the API accepts other keys, but Port's workflow builder and the `answers.decision` output reference expect `decision`. Required when the node is declared.",
				Optional:            true,
				Validators: []validator.Map{
					mapvalidator.SizeBetween(1, 1),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							MarkdownDescription: "The type of the question: `boolean` routes to the `yes` or `no` outlet, `choice` routes to one outlet per `criteria` key, and `score` picks one of the `score_levels` without branching.",
							Required:            true,
							Validators: []validator.String{
								stringvalidator.OneOf(consts.DecisionQuestionBoolean, consts.DecisionQuestionChoice, consts.DecisionQuestionScore),
							},
						},
						"instructions": schema.StringAttribute{
							MarkdownDescription: "The question the AI answers.",
							Required:            true,
							Validators: []validator.String{
								stringvalidator.LengthAtLeast(1),
							},
						},
						"criteria": schema.MapAttribute{
							MarkdownDescription: "For `boolean` questions, the optional description of the `true` and `false` answers (keys `true` and `false`). " +
								"For `choice` questions, the options keyed by outlet identifier, at least two. Cannot be combined with `score_levels`.",
							Optional:    true,
							ElementType: types.StringType,
							Validators: []validator.Map{
								mapvalidator.KeysAre(stringvalidator.LengthAtLeast(1)),
							},
						},
						"score_levels": schema.ListAttribute{
							MarkdownDescription: "For `score` questions, the levels the AI picks from, at least two. Cannot be combined with `criteria`.",
							Optional:            true,
							ElementType:         types.StringType,
							Validators: []validator.List{
								listvalidator.SizeAtLeast(2),
								listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
							},
						},
					},
				},
			},
			"timeout_minutes": timeoutMinutesAttribute(),
		},
	}
}

func kafkaBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "A Kafka node that publishes a message to the organization's Kafka topic.",
		Attributes: map[string]schema.Attribute{
			"payload": schema.StringAttribute{
				MarkdownDescription: "The Kafka message payload as a JSON encoded string.",
				Optional:            true,
			},
			"on_failure":      onFailureAttribute("terminate"),
			"timeout_minutes": timeoutMinutesAttribute(),
		},
	}
}

func webhookBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "A webhook node that sends an HTTP request. " + workflowSecretNodesCredentialsNote,
		Attributes: map[string]schema.Attribute{
			"url": schema.StringAttribute{
				MarkdownDescription: "The URL of the webhook.",
				Optional:            true,
			},
			"agent": schema.BoolAttribute{
				MarkdownDescription: "Whether the request is routed through the Port agent.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"synchronized": schema.BoolAttribute{
				MarkdownDescription: "Whether the request is sent synchronously.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"method": schema.StringAttribute{
				MarkdownDescription: "The HTTP method. One of `GET`, `POST`, `PUT`, `PATCH`, `DELETE`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("POST"),
				Validators: []validator.String{
					stringvalidator.OneOf("GET", "POST", "PUT", "PATCH", "DELETE"),
				},
			},
			"headers": schema.MapAttribute{
				MarkdownDescription: "The HTTP headers of the request.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"body": schema.StringAttribute{
				MarkdownDescription: "The request body as a JSON encoded string.",
				Optional:            true,
			},
			"on_timeout": schema.StringAttribute{
				MarkdownDescription: "The action to take if the webhook times out. One of `fail`, `continue`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("fail"),
				Validators: []validator.String{
					stringvalidator.OneOf("fail", "continue"),
				},
			},
			"on_failure": onFailureAttribute("terminate"),
			"timeout_minutes": schema.Int64Attribute{
				MarkdownDescription: timeoutMinutesDescription + "When omitted, Port applies its default per run: " +
					"`1440` when `agent` is true or `synchronized` is false, `60` otherwise.",
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(minTimeoutMinutes, maxTimeoutMinutes)},
			},
		},
	}
}

func integrationActionBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An integration action node that invokes an installed integration. " + workflowSecretNodesCredentialsNote,
		Attributes: map[string]schema.Attribute{
			"installation_id": schema.StringAttribute{
				MarkdownDescription: "The installation id of the integration.",
				Optional:            true,
			},
			"integration_provider": schema.StringAttribute{
				MarkdownDescription: "The provider of the integration action.",
				Optional:            true,
			},
			"integration_invocation_type": schema.StringAttribute{
				MarkdownDescription: "The invocation type of the integration action.",
				Optional:            true,
			},
			"execution_properties": schema.StringAttribute{
				MarkdownDescription: "The integration action execution properties as a JSON encoded string.",
				Optional:            true,
			},
			"on_failure": onFailureAttribute("terminate"),
			"timeout_minutes": schema.Int64Attribute{
				MarkdownDescription: timeoutMinutesDescription + "When omitted, Port applies its default per run: " +
					"`4320` for every `cursor-cloud-agents` action, `1440` otherwise.",
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(minTimeoutMinutes, maxTimeoutMinutes)},
			},
		},
	}
}

func upsertEntityBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An upsert entity node that creates or updates an entity in the catalog.",
		Attributes: map[string]schema.Attribute{
			"blueprint_identifier": schema.StringAttribute{
				MarkdownDescription: "The identifier of the blueprint to upsert into.",
				Optional:            true,
			},
			"on_failure":      onFailureAttribute("terminate"),
			"timeout_minutes": timeoutMinutesAttribute(),
		},
		Blocks: map[string]schema.Block{
			"mapping": schema.SingleNestedBlock{
				MarkdownDescription: "The entity fields to upsert.",
				Attributes: map[string]schema.Attribute{
					"identifier": schema.StringAttribute{
						MarkdownDescription: "The identifier of the entity to upsert.",
						Optional:            true,
					},
					"title": schema.StringAttribute{
						MarkdownDescription: "The title of the entity to upsert.",
						Optional:            true,
					},
					"icon": schema.StringAttribute{
						MarkdownDescription: "The icon of the entity to upsert.",
						Optional:            true,
					},
					"teams": schema.ListAttribute{
						MarkdownDescription: "The teams of the entity to upsert. Values may contain " +
							"`{{ }}` template expressions that are resolved when the node runs.",
						Optional:    true,
						ElementType: types.StringType,
					},
					"properties": schema.StringAttribute{
						MarkdownDescription: "The properties of the entity as a JSON encoded string.",
						Optional:            true,
					},
					"relations": schema.StringAttribute{
						MarkdownDescription: "The relations of the entity as a JSON encoded string.",
						Optional:            true,
					},
				},
			},
		},
	}
}

func aiBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An AI node that runs a prompt through Port AI.",
		Attributes: map[string]schema.Attribute{
			"timeout_minutes": timeoutMinutesAttribute(),
			"user_prompt": schema.StringAttribute{
				MarkdownDescription: "The message or query processed by Port AI.",
				Optional:            true,
			},
			"system_prompt": schema.StringAttribute{
				MarkdownDescription: "Instructions describing the AI's role and operational rules.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(""),
			},
			"provider": schema.StringAttribute{
				MarkdownDescription: "The AI provider to use. Must be set together with `model`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("model")),
				},
			},
			"model": schema.StringAttribute{
				MarkdownDescription: "The AI model to use. Must be set together with `provider`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("provider")),
				},
			},
			"tools": schema.ListAttribute{
				MarkdownDescription: "Regex patterns matched against the available tool names.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"mcp_servers": schema.ListNestedAttribute{
				MarkdownDescription: "The MCP servers available to the AI node (max 5).",
				Optional:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"identifier": schema.StringAttribute{
							MarkdownDescription: "The identifier of the MCP server.",
							Required:            true,
						},
					},
				},
				Validators: []validator.List{
					listvalidator.SizeAtMost(5),
				},
			},
			"output_schema": schema.StringAttribute{
				MarkdownDescription: "A JSON schema, encoded as a JSON string, the AI response is validated against.",
				Optional:            true,
				Validators:          []validator.String{objectSchemaValidator("output schema")},
			},
		},
	}
}

func aiAgentBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An AI agent node that invokes a configured Port AI agent.",
		Attributes: map[string]schema.Attribute{
			"timeout_minutes": timeoutMinutesAttribute(),
			"user_prompt": schema.StringAttribute{
				MarkdownDescription: "The message or query processed by the agent.",
				Optional:            true,
			},
			"agent_identifier": schema.StringAttribute{
				MarkdownDescription: "The identifier of the agent to invoke.",
				Optional:            true,
			},
			"provider": schema.StringAttribute{
				MarkdownDescription: "The AI provider to use. Must be set together with `model`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("model")),
				},
			},
			"model": schema.StringAttribute{
				MarkdownDescription: "The AI model to use. Must be set together with `provider`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("provider")),
				},
			},
			"output_schema": schema.StringAttribute{
				MarkdownDescription: "A JSON schema, encoded as a JSON string, the agent response is validated against.",
				Optional:            true,
				Validators:          []validator.String{objectSchemaValidator("output schema")},
			},
		},
	}
}

func conditionBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "A condition node that branches the workflow based on JQ expressions. Connections leaving this node must set `source_outlet_identifier` or `fallback`.",
		Attributes: map[string]schema.Attribute{
			"timeout_minutes": timeoutMinutesAttribute(),
		},
		Blocks: map[string]schema.Block{
			"outlets": schema.ListNestedBlock{
				MarkdownDescription: "The branches of the condition, evaluated in order.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"identifier": schema.StringAttribute{
							MarkdownDescription: "The identifier of the outlet, referenced by a connection's `source_outlet_identifier`.",
							Required:            true,
							Validators:          identifierValidators(),
						},
						"title": schema.StringAttribute{
							MarkdownDescription: "The title of the outlet.",
							Optional:            true,
							Computed:            true,
							Default:             stringdefault.StaticString(""),
							Validators:          titleValidators(),
						},
						"expression": schema.StringAttribute{
							MarkdownDescription: "The JQ expression that selects this outlet.",
							Required:            true,
						},
					},
					Blocks: map[string]schema.Block{
						"status_label":          statusLabelBlock("A custom status label displayed on the node run."),
						"workflow_status_label": statusLabelBlock("A custom status label displayed on the workflow run."),
					},
				},
			},
		},
	}
}

func inputBlock() schema.Block {
	return schema.SingleNestedBlock{
		MarkdownDescription: "An input node that pauses the workflow and waits for a human response. Connections leaving this node must set `source_outlet_identifier` or `fallback`.",
		Attributes: map[string]schema.Attribute{
			"timeout_minutes": timeoutMinutesAttribute(),
			"description": schema.StringAttribute{
				MarkdownDescription: "The description shown on the response form.",
				Optional:            true,
			},
		},
		Blocks: map[string]schema.Block{
			"user_inputs": schema.SingleNestedBlock{
				MarkdownDescription: "The form presented to the responders.",
				Attributes: func() map[string]schema.Attribute {
					attributes := userInputsAttributes()
					attributes["buttons"] = schema.ListNestedAttribute{
						MarkdownDescription: "The buttons rendered on the response form. Each outlet must reference one of these identifiers.",
						Optional:            true,
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"identifier": schema.StringAttribute{
									MarkdownDescription: "The identifier of the button.",
									Required:            true,
									Validators:          identifierValidators(),
								},
								"label": schema.StringAttribute{
									MarkdownDescription: "The label of the button.",
									Required:            true,
								},
								"variant": schema.StringAttribute{
									MarkdownDescription: "The button variant. One of `PRIMARY`, `SECONDARY`, `DANGER`.",
									Required:            true,
									Validators: []validator.String{
										stringvalidator.OneOf("PRIMARY", "SECONDARY", "DANGER"),
									},
								},
								"icon": schema.StringAttribute{
									MarkdownDescription: "The icon of the button.",
									Optional:            true,
								},
							},
						},
					}
					return attributes
				}(),
			},
			"outlets": schema.ListNestedBlock{
				MarkdownDescription: "The branches of the input node, each bound to a button.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"identifier": schema.StringAttribute{
							MarkdownDescription: "The identifier of the outlet. Must match a button identifier.",
							Required:            true,
							Validators:          identifierValidators(),
						},
						"title": schema.StringAttribute{
							MarkdownDescription: "The title of the outlet.",
							Optional:            true,
							Computed:            true,
							Default:             stringdefault.StaticString(""),
							Validators:          titleValidators(),
						},
						"num_of_responders": schema.Int64Attribute{
							MarkdownDescription: "How many responders must press the button before the workflow continues.",
							Required:            true,
							Validators: []validator.Int64{
								int64validator.AtLeast(1),
							},
						},
					},
					Blocks: map[string]schema.Block{
						"status_label":          statusLabelBlock("A custom status label displayed on the node run."),
						"workflow_status_label": statusLabelBlock("A custom status label displayed on the workflow run."),
					},
				},
			},
			"notifications": schema.ListNestedBlock{
				MarkdownDescription: "Notifications sent when the input node starts waiting.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"target": schema.StringAttribute{
							MarkdownDescription: "The notification target. One of `email`, `webhook`, `slack`. A `slack` notification takes no other attributes: the Port Slack app sends a direct message to each of the node's responders. Slack delivery requires the Port Slack app to be installed in the organization, and responders who have not connected their Slack account are skipped. An input node can have at most one `slack` notification.",
							Required:            true,
							Validators: []validator.String{
								stringvalidator.OneOf(consts.EmailNotification, consts.WebhookNotification, consts.SlackNotification),
							},
						},
						"url": schema.StringAttribute{
							MarkdownDescription: "The webhook URL. Required when `target` is `webhook`.",
							Optional:            true,
						},
						"method": schema.StringAttribute{
							MarkdownDescription: "The webhook HTTP method. One of `GET`, `POST`, `PUT`, `PATCH`, `DELETE`.",
							Optional:            true,
							Validators: []validator.String{
								stringvalidator.OneOf("GET", "POST", "PUT", "PATCH", "DELETE"),
							},
						},
						"headers": schema.MapAttribute{
							MarkdownDescription: "The webhook headers.",
							Optional:            true,
							ElementType:         types.StringType,
						},
						"body": schema.StringAttribute{
							MarkdownDescription: "The webhook body as a JSON encoded string.",
							Optional:            true,
						},
						"agent": schema.BoolAttribute{
							MarkdownDescription: "Whether the webhook is routed through the Port agent.",
							Optional:            true,
						},
					},
					Blocks: map[string]schema.Block{
						"fields": schema.ListNestedBlock{
							MarkdownDescription: "The fields rendered in the email notification. Only valid when `target` is `email`.",
							NestedObject: schema.NestedBlockObject{
								Attributes: map[string]schema.Attribute{
									"label": schema.StringAttribute{
										MarkdownDescription: "The label of the field.",
										Required:            true,
									},
									"value": schema.StringAttribute{
										MarkdownDescription: "The value of the field.",
										Required:            true,
									},
								},
							},
						},
					},
				},
			},
			"responders": respondersBlock("Who is allowed to respond to this input node."),
		},
	}
}

func WorkflowSchema() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: "The identifier of the workflow (computed)",
			Computed:            true,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		"identifier": schema.StringAttribute{
			MarkdownDescription: "The identifier of the workflow",
			Required:            true,
			Validators:          identifierValidators(),
		},
		"title": schema.StringAttribute{
			MarkdownDescription: "The title of the workflow",
			Optional:            true,
			Validators:          titleValidators(),
		},
		"icon": schema.StringAttribute{
			MarkdownDescription: "The icon of the workflow",
			Optional:            true,
		},
		"description": schema.StringAttribute{
			MarkdownDescription: "The description of the workflow",
			Optional:            true,
			Validators:          descriptionValidators(),
		},
		"category": schema.StringAttribute{
			MarkdownDescription: "A free-form category used to group the workflow (max 40 characters)",
			Optional:            true,
			Validators: []validator.String{
				stringvalidator.LengthAtMost(maxCategoryLength),
			},
		},
		"allow_anyone_to_view_runs": schema.BoolAttribute{
			MarkdownDescription: "Whether any user can view this workflow's runs",
			Optional:            true,
			Computed:            true,
			Default:             booldefault.StaticBool(true),
		},
	}
}

func WorkflowBlocks() map[string]schema.Block {
	return map[string]schema.Block{
		"node": schema.ListNestedBlock{
			MarkdownDescription: "A node of the workflow graph. Exactly one node config block must be set.",
			Validators: []validator.List{
				listvalidator.SizeAtMost(maxNodesCount),
			},
			NestedObject: schema.NestedBlockObject{
				Attributes: map[string]schema.Attribute{
					"identifier": schema.StringAttribute{
						MarkdownDescription: "The identifier of the node",
						Required:            true,
						Validators:          identifierValidators(),
					},
					"title": schema.StringAttribute{
						MarkdownDescription: "The title of the node",
						Optional:            true,
						Validators:          titleValidators(),
					},
					"icon": schema.StringAttribute{
						MarkdownDescription: "The icon of the node",
						Optional:            true,
					},
					"description": schema.StringAttribute{
						MarkdownDescription: "The description of the node",
						Optional:            true,
						Validators:          descriptionValidators(),
					},
					"verbose": schema.BoolAttribute{
						MarkdownDescription: "When true, the workflow service writes extended per-node run logs",
						Optional:            true,
						Computed:            true,
						Default:             booldefault.StaticBool(false),
					},
					"links": schema.ListAttribute{
						MarkdownDescription: "Link templates (supporting `{{ .result.field }}` interpolation) evaluated when the node run completes (max 3)",
						Optional:            true,
						ElementType:         types.StringType,
						Validators: []validator.List{
							listvalidator.SizeAtMost(3),
						},
					},
					"variables": schema.MapAttribute{
						MarkdownDescription: "Named expressions made available to the node at run time",
						Optional:            true,
						ElementType:         types.StringType,
					},
				},
				Blocks: map[string]schema.Block{
					"self_serve_trigger": selfServeTriggerBlock(),
					"event_trigger":      eventTriggerBlock(),
					"schedule_trigger":   scheduleTriggerBlock(),
					"workflow_trigger":   workflowTriggerBlock(),
					"kafka":              kafkaBlock(),
					"webhook":            webhookBlock(),
					"integration_action": integrationActionBlock(),
					"upsert_entity":      upsertEntityBlock(),
					"ai":                 aiBlock(),
					"ai_agent":           aiAgentBlock(),
					"execute_workflow":   executeWorkflowBlock(),
					"summary":            summaryBlock(),
					"condition":          conditionBlock(),
					"decision":           decisionBlock(),
					"input":              inputBlock(),
				},
			},
		},
		"connections": schema.ListNestedBlock{
			MarkdownDescription: "A directed connection between two nodes",
			NestedObject: schema.NestedBlockObject{
				Attributes: map[string]schema.Attribute{
					"source_identifier": schema.StringAttribute{
						MarkdownDescription: "The identifier of the source node",
						Required:            true,
					},
					"target_identifier": schema.StringAttribute{
						MarkdownDescription: "The identifier of the target node",
						Required:            true,
					},
					"description": schema.StringAttribute{
						MarkdownDescription: "The description of the connection",
						Optional:            true,
					},
					"source_outlet_identifier": schema.StringAttribute{
						MarkdownDescription: "The outlet of the source node this connection leaves from. Connections leaving a `condition` or `input` node must set either this or `fallback`. Required for `decision` nodes whose question is `boolean` or `choice`. Not allowed for any other node type.",
						Optional:            true,
						Validators: []validator.String{
							stringvalidator.ConflictsWith(path.MatchRelative().AtParent().AtName("fallback")),
						},
					},
					"fallback": schema.BoolAttribute{
						MarkdownDescription: "Marks this connection as the fallback branch of a `condition` node, taken when no outlet matches, or as the \"On timeout\" branch of an `input` node, taken when no response arrives before `timeout_minutes`. Cannot be combined with `source_outlet_identifier`. Not allowed on connections leaving any other node type.",
						Optional:            true,
					},
				},
			},
		},
	}
}

func (r *WorkflowResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Workflow resource for managing Port workflows and their node/connection graph. " + workflowSecretNodesCredentialsNote,
		Attributes:          WorkflowSchema(),
		Blocks:              WorkflowBlocks(),
	}
}
