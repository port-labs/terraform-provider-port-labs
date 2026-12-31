// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// workflowTwoXPaths lists every attribute (attr, required) and block (block) of the 2.x port_workflow schema, taken from the
// 2.x documentation page (sha256 ad04ee45…) with the repeated dataset rule levels collapsed to two "rules".
// The 2.x read-only "id" is the only intended removal.
var workflowTwoXPaths = workflowParseTwoXPaths(`
allow_anyone_to_view_runs attr
category attr
connections block
connections.description attr
connections.fallback attr
connections.source_identifier required
connections.source_outlet_identifier attr
connections.target_identifier required
description attr
icon attr
identifier required
node block
node.ai block
node.ai.mcp_servers attr
node.ai.mcp_servers.identifier required
node.ai.model attr
node.ai.output_schema attr
node.ai.provider attr
node.ai.system_prompt attr
node.ai.timeout_minutes attr
node.ai.tools attr
node.ai.user_prompt attr
node.ai_agent block
node.ai_agent.agent_identifier attr
node.ai_agent.model attr
node.ai_agent.output_schema attr
node.ai_agent.provider attr
node.ai_agent.timeout_minutes attr
node.ai_agent.user_prompt attr
node.condition block
node.condition.outlets block
node.condition.outlets.expression required
node.condition.outlets.identifier required
node.condition.outlets.status_label block
node.condition.outlets.status_label.text attr
node.condition.outlets.status_label.variant attr
node.condition.outlets.title attr
node.condition.outlets.workflow_status_label block
node.condition.outlets.workflow_status_label.text attr
node.condition.outlets.workflow_status_label.variant attr
node.condition.timeout_minutes attr
node.description attr
node.event_trigger block
node.event_trigger.blueprint_identifier attr
node.event_trigger.condition block
node.event_trigger.condition.combinator attr
node.event_trigger.condition.expressions attr
node.event_trigger.property_identifier attr
node.event_trigger.published attr
node.event_trigger.type attr
node.execute_workflow block
node.execute_workflow.input attr
node.execute_workflow.on_failure attr
node.execute_workflow.timeout_minutes attr
node.execute_workflow.trigger_identifier attr
node.execute_workflow.wait attr
node.execute_workflow.workflow_identifier attr
node.icon attr
node.identifier required
node.input block
node.input.description attr
node.input.notifications block
node.input.notifications.agent attr
node.input.notifications.body attr
node.input.notifications.fields block
node.input.notifications.fields.label required
node.input.notifications.fields.value required
node.input.notifications.headers attr
node.input.notifications.method attr
node.input.notifications.target required
node.input.notifications.url attr
node.input.outlets block
node.input.outlets.identifier required
node.input.outlets.num_of_responders required
node.input.outlets.status_label block
node.input.outlets.status_label.text attr
node.input.outlets.status_label.variant attr
node.input.outlets.title attr
node.input.outlets.workflow_status_label block
node.input.outlets.workflow_status_label.text attr
node.input.outlets.workflow_status_label.variant attr
node.input.responders block
node.input.responders.roles attr
node.input.responders.teams attr
node.input.responders.users attr
node.input.responders.users_query attr
node.input.timeout_minutes attr
node.input.user_inputs block
node.input.user_inputs.buttons attr
node.input.user_inputs.buttons.icon attr
node.input.user_inputs.buttons.identifier required
node.input.user_inputs.buttons.label required
node.input.user_inputs.buttons.variant required
node.input.user_inputs.order_properties attr
node.input.user_inputs.required_jq_query attr
node.input.user_inputs.steps attr
node.input.user_inputs.steps.order required
node.input.user_inputs.steps.title required
node.input.user_inputs.steps.validations attr
node.input.user_inputs.steps.validations.constraint required
node.input.user_inputs.steps.validations.message required
node.input.user_inputs.steps.visible attr
node.input.user_inputs.steps.visible_jq_query attr
node.input.user_inputs.titles attr
node.input.user_inputs.titles.description attr
node.input.user_inputs.titles.title required
node.input.user_inputs.titles.visible attr
node.input.user_inputs.titles.visible_jq_query attr
node.input.user_inputs.user_properties attr
node.input.user_inputs.user_properties.array_props attr
node.input.user_inputs.user_properties.array_props.default_jq_query attr
node.input.user_inputs.user_properties.array_props.depends_on attr
node.input.user_inputs.user_properties.array_props.description attr
node.input.user_inputs.user_properties.array_props.disabled attr
node.input.user_inputs.user_properties.array_props.disabled_jq_query attr
node.input.user_inputs.user_properties.array_props.icon attr
node.input.user_inputs.user_properties.array_props.max_items attr
node.input.user_inputs.user_properties.array_props.max_items_jq_query attr
node.input.user_inputs.user_properties.array_props.min_items attr
node.input.user_inputs.user_properties.array_props.min_items_jq_query attr
node.input.user_inputs.user_properties.array_props.number_items attr
node.input.user_inputs.user_properties.array_props.number_items.default attr
node.input.user_inputs.user_properties.array_props.number_items.enum attr
node.input.user_inputs.user_properties.array_props.number_items.enum_colors attr
node.input.user_inputs.user_properties.array_props.number_items.enum_jq_query attr
node.input.user_inputs.user_properties.array_props.object_items attr
node.input.user_inputs.user_properties.array_props.object_items.additional_properties attr
node.input.user_inputs.user_properties.array_props.object_items.default attr
node.input.user_inputs.user_properties.array_props.object_items.format attr
node.input.user_inputs.user_properties.array_props.read_only attr
node.input.user_inputs.user_properties.array_props.read_only_jq_query attr
node.input.user_inputs.user_properties.array_props.required attr
node.input.user_inputs.user_properties.array_props.sort attr
node.input.user_inputs.user_properties.array_props.sort.order attr
node.input.user_inputs.user_properties.array_props.sort.property required
node.input.user_inputs.user_properties.array_props.string_items attr
node.input.user_inputs.user_properties.array_props.string_items.blueprint attr
node.input.user_inputs.user_properties.array_props.string_items.dataset attr
node.input.user_inputs.user_properties.array_props.string_items.default attr
node.input.user_inputs.user_properties.array_props.string_items.enum attr
node.input.user_inputs.user_properties.array_props.string_items.enum_colors attr
node.input.user_inputs.user_properties.array_props.string_items.enum_jq_query attr
node.input.user_inputs.user_properties.array_props.string_items.format attr
node.input.user_inputs.user_properties.array_props.title attr
node.input.user_inputs.user_properties.array_props.unique_items attr
node.input.user_inputs.user_properties.array_props.visible attr
node.input.user_inputs.user_properties.array_props.visible_jq_query attr
node.input.user_inputs.user_properties.boolean_props attr
node.input.user_inputs.user_properties.boolean_props.default attr
node.input.user_inputs.user_properties.boolean_props.default_jq_query attr
node.input.user_inputs.user_properties.boolean_props.depends_on attr
node.input.user_inputs.user_properties.boolean_props.description attr
node.input.user_inputs.user_properties.boolean_props.disabled attr
node.input.user_inputs.user_properties.boolean_props.disabled_jq_query attr
node.input.user_inputs.user_properties.boolean_props.icon attr
node.input.user_inputs.user_properties.boolean_props.read_only attr
node.input.user_inputs.user_properties.boolean_props.read_only_jq_query attr
node.input.user_inputs.user_properties.boolean_props.required attr
node.input.user_inputs.user_properties.boolean_props.title attr
node.input.user_inputs.user_properties.boolean_props.visible attr
node.input.user_inputs.user_properties.boolean_props.visible_jq_query attr
node.input.user_inputs.user_properties.number_props attr
node.input.user_inputs.user_properties.number_props.default attr
node.input.user_inputs.user_properties.number_props.default_jq_query attr
node.input.user_inputs.user_properties.number_props.depends_on attr
node.input.user_inputs.user_properties.number_props.description attr
node.input.user_inputs.user_properties.number_props.disabled attr
node.input.user_inputs.user_properties.number_props.disabled_jq_query attr
node.input.user_inputs.user_properties.number_props.enum attr
node.input.user_inputs.user_properties.number_props.enum_jq_query attr
node.input.user_inputs.user_properties.number_props.exclusive_maximum attr
node.input.user_inputs.user_properties.number_props.exclusive_minimum attr
node.input.user_inputs.user_properties.number_props.icon attr
node.input.user_inputs.user_properties.number_props.maximum attr
node.input.user_inputs.user_properties.number_props.minimum attr
node.input.user_inputs.user_properties.number_props.read_only attr
node.input.user_inputs.user_properties.number_props.read_only_jq_query attr
node.input.user_inputs.user_properties.number_props.required attr
node.input.user_inputs.user_properties.number_props.title attr
node.input.user_inputs.user_properties.number_props.visible attr
node.input.user_inputs.user_properties.number_props.visible_jq_query attr
node.input.user_inputs.user_properties.object_props attr
node.input.user_inputs.user_properties.object_props.additional_properties attr
node.input.user_inputs.user_properties.object_props.default attr
node.input.user_inputs.user_properties.object_props.default_jq_query attr
node.input.user_inputs.user_properties.object_props.depends_on attr
node.input.user_inputs.user_properties.object_props.description attr
node.input.user_inputs.user_properties.object_props.disabled attr
node.input.user_inputs.user_properties.object_props.disabled_jq_query attr
node.input.user_inputs.user_properties.object_props.format attr
node.input.user_inputs.user_properties.object_props.icon attr
node.input.user_inputs.user_properties.object_props.read_only attr
node.input.user_inputs.user_properties.object_props.read_only_jq_query attr
node.input.user_inputs.user_properties.object_props.required attr
node.input.user_inputs.user_properties.object_props.title attr
node.input.user_inputs.user_properties.object_props.visible attr
node.input.user_inputs.user_properties.object_props.visible_jq_query attr
node.input.user_inputs.user_properties.string_props attr
node.input.user_inputs.user_properties.string_props.blueprint attr
node.input.user_inputs.user_properties.string_props.dataset attr
node.input.user_inputs.user_properties.string_props.dataset.combinator required
node.input.user_inputs.user_properties.string_props.dataset.rules required
node.input.user_inputs.user_properties.string_props.dataset.rules.blueprint attr
node.input.user_inputs.user_properties.string_props.dataset.rules.combinator attr
node.input.user_inputs.user_properties.string_props.dataset.rules.direction attr
node.input.user_inputs.user_properties.string_props.dataset.rules.operator attr
node.input.user_inputs.user_properties.string_props.dataset.rules.property attr
node.input.user_inputs.user_properties.string_props.dataset.rules.property_json attr
node.input.user_inputs.user_properties.string_props.dataset.rules.relation attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.blueprint attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.combinator attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.direction attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.operator attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.property attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.property_json attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.relation attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.value attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.value.jq_query attr
node.input.user_inputs.user_properties.string_props.dataset.rules.rules.value_json attr
node.input.user_inputs.user_properties.string_props.dataset.rules.value attr
node.input.user_inputs.user_properties.string_props.dataset.rules.value.jq_query attr
node.input.user_inputs.user_properties.string_props.dataset.rules.value_json attr
node.input.user_inputs.user_properties.string_props.default attr
node.input.user_inputs.user_properties.string_props.default_jq_query attr
node.input.user_inputs.user_properties.string_props.depends_on attr
node.input.user_inputs.user_properties.string_props.description attr
node.input.user_inputs.user_properties.string_props.disabled attr
node.input.user_inputs.user_properties.string_props.disabled_jq_query attr
node.input.user_inputs.user_properties.string_props.enum attr
node.input.user_inputs.user_properties.string_props.enum_colors attr
node.input.user_inputs.user_properties.string_props.enum_jq_query attr
node.input.user_inputs.user_properties.string_props.format attr
node.input.user_inputs.user_properties.string_props.icon attr
node.input.user_inputs.user_properties.string_props.max_length attr
node.input.user_inputs.user_properties.string_props.min_length attr
node.input.user_inputs.user_properties.string_props.pattern attr
node.input.user_inputs.user_properties.string_props.pattern_jq_query attr
node.input.user_inputs.user_properties.string_props.read_only attr
node.input.user_inputs.user_properties.string_props.read_only_jq_query attr
node.input.user_inputs.user_properties.string_props.required attr
node.input.user_inputs.user_properties.string_props.sort attr
node.input.user_inputs.user_properties.string_props.sort.order attr
node.input.user_inputs.user_properties.string_props.sort.property required
node.input.user_inputs.user_properties.string_props.title attr
node.input.user_inputs.user_properties.string_props.visible attr
node.input.user_inputs.user_properties.string_props.visible_jq_query attr
node.input.user_inputs.validations attr
node.input.user_inputs.validations.constraint required
node.input.user_inputs.validations.message required
node.integration_action block
node.integration_action.execution_properties attr
node.integration_action.installation_id attr
node.integration_action.integration_invocation_type attr
node.integration_action.integration_provider attr
node.integration_action.on_failure attr
node.integration_action.timeout_minutes attr
node.kafka block
node.kafka.on_failure attr
node.kafka.payload attr
node.kafka.timeout_minutes attr
node.links attr
node.schedule_trigger block
node.schedule_trigger.cron attr
node.schedule_trigger.published attr
node.self_serve_trigger block
node.self_serve_trigger.action_card_button_text attr
node.self_serve_trigger.contexts block
node.self_serve_trigger.contexts.blueprint_identifier attr
node.self_serve_trigger.contexts.on required
node.self_serve_trigger.contexts.user_input attr
node.self_serve_trigger.contexts.visible attr
node.self_serve_trigger.execute_action_button_text attr
node.self_serve_trigger.permissions block
node.self_serve_trigger.permissions.policy attr
node.self_serve_trigger.permissions.roles attr
node.self_serve_trigger.permissions.teams attr
node.self_serve_trigger.permissions.users attr
node.self_serve_trigger.published attr
node.self_serve_trigger.user_inputs block
node.self_serve_trigger.user_inputs.order_properties attr
node.self_serve_trigger.user_inputs.required_jq_query attr
node.self_serve_trigger.user_inputs.steps attr
node.self_serve_trigger.user_inputs.steps.order required
node.self_serve_trigger.user_inputs.steps.title required
node.self_serve_trigger.user_inputs.steps.validations attr
node.self_serve_trigger.user_inputs.steps.validations.constraint required
node.self_serve_trigger.user_inputs.steps.validations.message required
node.self_serve_trigger.user_inputs.steps.visible attr
node.self_serve_trigger.user_inputs.steps.visible_jq_query attr
node.self_serve_trigger.user_inputs.titles attr
node.self_serve_trigger.user_inputs.titles.description attr
node.self_serve_trigger.user_inputs.titles.title required
node.self_serve_trigger.user_inputs.titles.visible attr
node.self_serve_trigger.user_inputs.titles.visible_jq_query attr
node.self_serve_trigger.user_inputs.user_properties attr
node.self_serve_trigger.user_inputs.user_properties.array_props attr
node.self_serve_trigger.user_inputs.user_properties.array_props.default_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.array_props.depends_on attr
node.self_serve_trigger.user_inputs.user_properties.array_props.description attr
node.self_serve_trigger.user_inputs.user_properties.array_props.disabled attr
node.self_serve_trigger.user_inputs.user_properties.array_props.disabled_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.array_props.icon attr
node.self_serve_trigger.user_inputs.user_properties.array_props.max_items attr
node.self_serve_trigger.user_inputs.user_properties.array_props.max_items_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.array_props.min_items attr
node.self_serve_trigger.user_inputs.user_properties.array_props.min_items_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.array_props.number_items attr
node.self_serve_trigger.user_inputs.user_properties.array_props.number_items.default attr
node.self_serve_trigger.user_inputs.user_properties.array_props.number_items.enum attr
node.self_serve_trigger.user_inputs.user_properties.array_props.number_items.enum_colors attr
node.self_serve_trigger.user_inputs.user_properties.array_props.number_items.enum_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.array_props.object_items attr
node.self_serve_trigger.user_inputs.user_properties.array_props.object_items.additional_properties attr
node.self_serve_trigger.user_inputs.user_properties.array_props.object_items.default attr
node.self_serve_trigger.user_inputs.user_properties.array_props.object_items.format attr
node.self_serve_trigger.user_inputs.user_properties.array_props.read_only attr
node.self_serve_trigger.user_inputs.user_properties.array_props.read_only_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.array_props.required attr
node.self_serve_trigger.user_inputs.user_properties.array_props.sort attr
node.self_serve_trigger.user_inputs.user_properties.array_props.sort.order attr
node.self_serve_trigger.user_inputs.user_properties.array_props.sort.property required
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items attr
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items.blueprint attr
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items.dataset attr
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items.default attr
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items.enum attr
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items.enum_colors attr
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items.enum_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.array_props.string_items.format attr
node.self_serve_trigger.user_inputs.user_properties.array_props.title attr
node.self_serve_trigger.user_inputs.user_properties.array_props.unique_items attr
node.self_serve_trigger.user_inputs.user_properties.array_props.visible attr
node.self_serve_trigger.user_inputs.user_properties.array_props.visible_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.default attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.default_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.depends_on attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.description attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.disabled attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.disabled_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.icon attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.read_only attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.read_only_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.required attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.title attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.visible attr
node.self_serve_trigger.user_inputs.user_properties.boolean_props.visible_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.number_props attr
node.self_serve_trigger.user_inputs.user_properties.number_props.default attr
node.self_serve_trigger.user_inputs.user_properties.number_props.default_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.number_props.depends_on attr
node.self_serve_trigger.user_inputs.user_properties.number_props.description attr
node.self_serve_trigger.user_inputs.user_properties.number_props.disabled attr
node.self_serve_trigger.user_inputs.user_properties.number_props.disabled_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.number_props.enum attr
node.self_serve_trigger.user_inputs.user_properties.number_props.enum_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.number_props.exclusive_maximum attr
node.self_serve_trigger.user_inputs.user_properties.number_props.exclusive_minimum attr
node.self_serve_trigger.user_inputs.user_properties.number_props.icon attr
node.self_serve_trigger.user_inputs.user_properties.number_props.maximum attr
node.self_serve_trigger.user_inputs.user_properties.number_props.minimum attr
node.self_serve_trigger.user_inputs.user_properties.number_props.read_only attr
node.self_serve_trigger.user_inputs.user_properties.number_props.read_only_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.number_props.required attr
node.self_serve_trigger.user_inputs.user_properties.number_props.title attr
node.self_serve_trigger.user_inputs.user_properties.number_props.visible attr
node.self_serve_trigger.user_inputs.user_properties.number_props.visible_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.object_props attr
node.self_serve_trigger.user_inputs.user_properties.object_props.additional_properties attr
node.self_serve_trigger.user_inputs.user_properties.object_props.default attr
node.self_serve_trigger.user_inputs.user_properties.object_props.default_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.object_props.depends_on attr
node.self_serve_trigger.user_inputs.user_properties.object_props.description attr
node.self_serve_trigger.user_inputs.user_properties.object_props.disabled attr
node.self_serve_trigger.user_inputs.user_properties.object_props.disabled_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.object_props.format attr
node.self_serve_trigger.user_inputs.user_properties.object_props.icon attr
node.self_serve_trigger.user_inputs.user_properties.object_props.read_only attr
node.self_serve_trigger.user_inputs.user_properties.object_props.read_only_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.object_props.required attr
node.self_serve_trigger.user_inputs.user_properties.object_props.title attr
node.self_serve_trigger.user_inputs.user_properties.object_props.visible attr
node.self_serve_trigger.user_inputs.user_properties.object_props.visible_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props attr
node.self_serve_trigger.user_inputs.user_properties.string_props.blueprint attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.combinator required
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules required
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.blueprint attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.combinator attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.direction attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.operator attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.property attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.property_json attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.relation attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.blueprint attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.combinator attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.direction attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.operator attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.property attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.property_json attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.relation attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.value attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.value.jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.rules.value_json attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.value attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.value.jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props.dataset.rules.value_json attr
node.self_serve_trigger.user_inputs.user_properties.string_props.default attr
node.self_serve_trigger.user_inputs.user_properties.string_props.default_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props.depends_on attr
node.self_serve_trigger.user_inputs.user_properties.string_props.description attr
node.self_serve_trigger.user_inputs.user_properties.string_props.disabled attr
node.self_serve_trigger.user_inputs.user_properties.string_props.disabled_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props.enum attr
node.self_serve_trigger.user_inputs.user_properties.string_props.enum_colors attr
node.self_serve_trigger.user_inputs.user_properties.string_props.enum_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props.format attr
node.self_serve_trigger.user_inputs.user_properties.string_props.icon attr
node.self_serve_trigger.user_inputs.user_properties.string_props.max_length attr
node.self_serve_trigger.user_inputs.user_properties.string_props.min_length attr
node.self_serve_trigger.user_inputs.user_properties.string_props.pattern attr
node.self_serve_trigger.user_inputs.user_properties.string_props.pattern_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props.read_only attr
node.self_serve_trigger.user_inputs.user_properties.string_props.read_only_jq_query attr
node.self_serve_trigger.user_inputs.user_properties.string_props.required attr
node.self_serve_trigger.user_inputs.user_properties.string_props.sort attr
node.self_serve_trigger.user_inputs.user_properties.string_props.sort.order attr
node.self_serve_trigger.user_inputs.user_properties.string_props.sort.property required
node.self_serve_trigger.user_inputs.user_properties.string_props.title attr
node.self_serve_trigger.user_inputs.user_properties.string_props.visible attr
node.self_serve_trigger.user_inputs.user_properties.string_props.visible_jq_query attr
node.self_serve_trigger.user_inputs.validations attr
node.self_serve_trigger.user_inputs.validations.constraint required
node.self_serve_trigger.user_inputs.validations.message required
node.self_serve_trigger.variant attr
node.summary block
node.summary.on_failure attr
node.summary.summary attr
node.summary.timeout_minutes attr
node.title attr
node.upsert_entity block
node.upsert_entity.blueprint_identifier attr
node.upsert_entity.mapping block
node.upsert_entity.mapping.icon attr
node.upsert_entity.mapping.identifier attr
node.upsert_entity.mapping.properties attr
node.upsert_entity.mapping.relations attr
node.upsert_entity.mapping.teams attr
node.upsert_entity.mapping.title attr
node.upsert_entity.on_failure attr
node.upsert_entity.timeout_minutes attr
node.variables attr
node.verbose attr
node.webhook block
node.webhook.agent attr
node.webhook.body attr
node.webhook.headers attr
node.webhook.method attr
node.webhook.on_failure attr
node.webhook.on_timeout attr
node.webhook.synchronized attr
node.webhook.timeout_minutes attr
node.webhook.url attr
node.workflow_trigger block
node.workflow_trigger.input_schema attr
node.workflow_trigger.output attr
node.workflow_trigger.published attr
title attr
`)

func workflowParseTwoXPaths(table string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(table), "\n") {
		fields := strings.Fields(line)
		out[fields[0]] = fields[1]
	}
	return out
}

var workflowAdditivePaths = []string{
	"created_at", "created_by", "updated_at", "updated_by", "workflow_version_identifier",
	"node.integration_action.defer_integration_installation", "node.integration_action.enable_identity_propagation", "node.webhook.id_token_passthrough",
}

var workflowCollapseRules = regexp.MustCompile(`(\.rules){2,}`)

type workflowSchemaEntry struct {
	kind      string // block, required, attr
	computed  bool
	hasModify []string
}

func workflowWalkSchema(prefix string, attrs map[string]schema.Attribute, blocks map[string]schema.Block, out map[string]workflowSchemaEntry, errs *[]string) {
	for name, a := range attrs {
		p := prefix + name
		e := workflowSchemaEntry{kind: "attr", computed: a.IsComputed()}
		if a.IsRequired() {
			e.kind = "required"
		}
		e.hasModify = workflowModifiers(a)
		out[p] = e
		switch x := a.(type) {
		case schema.SingleNestedAttribute:
			workflowWalkSchema(p+".", x.Attributes, nil, out, errs)
		case schema.ListNestedAttribute:
			workflowWalkSchema(p+".", x.NestedObject.Attributes, nil, out, errs)
		case schema.MapNestedAttribute:
			workflowWalkSchema(p+".", x.NestedObject.Attributes, nil, out, errs)
		}
	}
	for name, b := range blocks {
		p := prefix + name
		out[p] = workflowSchemaEntry{kind: "block"}
		switch x := b.(type) {
		case schema.SingleNestedBlock:
			for child, a := range x.Attributes {
				if a.IsRequired() {
					*errs = append(*errs, p+"."+child)
				}
			}
			workflowWalkSchema(p+".", x.Attributes, x.Blocks, out, errs)
		case schema.ListNestedBlock:
			workflowWalkSchema(p+".", x.NestedObject.Attributes, x.NestedObject.Blocks, out, errs)
		}
	}
}

func workflowModifiers(a schema.Attribute) []string {
	var mods []planmodifier.String
	switch x := a.(type) {
	case schema.StringAttribute:
		mods = x.PlanModifiers
	default:
		return nil
	}
	var out []string
	for _, m := range mods {
		out = append(out, m.Description(context.Background()))
	}
	return out
}

func TestWorkflowSchemaImplementation(t *testing.T) {
	ctx := context.Background()
	rs := workflowResourceSchema()
	if diags := rs.ValidateImplementation(ctx); diags.HasError() {
		t.Fatalf("resource schema: %v", diags)
	}
	ds := workflowDataSourceSchema()
	if diags := ds.ValidateImplementation(ctx); diags.HasError() {
		t.Fatalf("data source schema: %v", diags)
	}
	if diags := workflowIdentitySchema().ValidateImplementation(ctx); diags.HasError() {
		t.Fatalf("identity schema: %v", diags)
	}

	var meta resource.MetadataResponse
	NewWorkflowResource().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "port"}, &meta)
	if meta.TypeName != "port_workflow" {
		t.Fatalf("resource type name = %q", meta.TypeName)
	}
	var dmeta datasource.MetadataResponse
	NewWorkflowDataSource().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "port"}, &dmeta)
	if dmeta.TypeName != "port_workflow" {
		t.Fatalf("data source type name = %q", dmeta.TypeName)
	}
}

// V-A13: every 2.x attribute and block still exists with the same kind, and only the read-only "id" is gone.
func TestWorkflowSchemaCovers2xAttributes(t *testing.T) {
	s := workflowResourceSchema()
	got := map[string]workflowSchemaEntry{}
	var errs []string
	workflowWalkSchema("", s.Attributes, s.Blocks, got, &errs)

	collapsed := map[string]workflowSchemaEntry{}
	for p, e := range got {
		collapsed[workflowCollapseRules.ReplaceAllString(p, ".rules.rules")] = e
	}
	var problems []string
	for p, want := range workflowTwoXPaths {
		e, ok := collapsed[p]
		switch {
		case !ok:
			problems = append(problems, "missing: "+p)
		case e.kind != want:
			problems = append(problems, "kind of "+p+": got "+e.kind+", 2.x had "+want)
		}
	}
	for p := range collapsed {
		if _, ok := workflowTwoXPaths[p]; ok {
			continue
		}
		found := false
		for _, add := range workflowAdditivePaths {
			if add == p {
				found = true
			}
		}
		if !found {
			problems = append(problems, "unlisted addition: "+p)
		}
	}
	if _, ok := got["id"]; ok {
		problems = append(problems, "the 2.x id attribute must be removed")
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("schema differs from 2.x:\n%s", strings.Join(problems, "\n"))
	}
}

// V-A7b: schema modes that decide plan behaviour.
func TestWorkflowSchemaModes(t *testing.T) {
	ctx := context.Background()
	s := workflowResourceSchema()
	got := map[string]workflowSchemaEntry{}
	var requiredUnderBlock []string
	workflowWalkSchema("", s.Attributes, s.Blocks, got, &requiredUnderBlock)

	if len(requiredUnderBlock) > 0 {
		t.Errorf("Required attributes directly under a single nested block: %v", requiredUnderBlock)
	}
	if _, ok := s.Attributes["id"]; ok {
		t.Error("the id attribute must not exist")
	}
	anyone, ok := s.Attributes["allow_anyone_to_view_runs"].(schema.BoolAttribute)
	if !ok || anyone.Default != nil || !anyone.Optional || !anyone.Computed {
		t.Errorf("allow_anyone_to_view_runs must be Optional+Computed without a Default: %#v", anyone)
	}
	for p, e := range got {
		if len(e.hasModify) > 0 && p != "identifier" {
			t.Errorf("%s has plan modifiers %v: only identifier replaces (Port gives every version its own created_at and created_by)", p, e.hasModify)
		}
	}
	ident, _ := s.Attributes["identifier"].(schema.StringAttribute)
	if len(ident.PlanModifiers) != 1 || !strings.Contains(ident.PlanModifiers[0].Description(ctx), "destroy and recreate") {
		t.Errorf("identifier must carry exactly RequiresReplace, has %v", workflowModifiers(ident))
	}
	for _, name := range []string{"created_at", "created_by", "updated_at", "updated_by", "workflow_version_identifier"} {
		a := s.Attributes[name]
		if !a.IsComputed() || a.IsOptional() || len(workflowModifiers(a)) != 0 {
			t.Errorf("%s must be computed without plan modifiers", name)
		}
	}
	if len(workflowModifiers(s.Attributes["allow_anyone_to_view_runs"])) != 0 {
		t.Error("allow_anyone_to_view_runs must have no plan modifier")
	}
	// created_* are the creation time and author of the current version (Port stamps every version): resource and data source say so
	ds := workflowDataSourceSchema()
	for _, name := range []string{"created_at", "created_by"} {
		for kind, desc := range map[string]string{"resource": s.Attributes[name].GetDescription(), "data source": ds.Attributes[name].GetDescription()} {
			if !strings.Contains(desc, "current version") {
				t.Errorf("%s %s description must say it is the current version's value, got %q", kind, name, desc)
			}
		}
	}
	for name, block := range s.Blocks {
		if _, ok := block.(schema.ListNestedBlock); !ok {
			t.Errorf("top level block %s must be a list block", name)
		}
	}
}

// The attribute types the converter builds (workflowAttrType) must equal the types the schema declares.
func TestWorkflowSchemaAttrTypesMatch(t *testing.T) {
	obj, ok := workflowResourceSchema().Type().(types.ObjectType)
	if !ok {
		t.Fatal("schema type is not an object")
	}
	for _, name := range []string{"node", "connections"} {
		want := workflowAttrType(workflowSpecField(name))
		if !obj.AttrTypes[name].Equal(want) {
			t.Errorf("%s: schema type %s differs from converter type %s", name, obj.AttrTypes[name], want)
		}
	}
	// The data source model is the resource model: the same attribute types.
	dobj, ok := workflowDataSourceSchema().Type().(types.ObjectType)
	if !ok {
		t.Fatal("data source schema type is not an object")
	}
	for name, typ := range obj.AttrTypes {
		if !dobj.AttrTypes[name].Equal(typ) {
			t.Errorf("data source %s: type %s differs from resource type %s", name, dobj.AttrTypes[name], typ)
		}
	}
	if len(dobj.AttrTypes) != len(obj.AttrTypes) {
		t.Errorf("data source has %d attributes, resource %d", len(dobj.AttrTypes), len(obj.AttrTypes))
	}
}
