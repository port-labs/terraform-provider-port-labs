// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr/xattr"
	frameworkpath "github.com/hashicorp/terraform-plugin-framework/path"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/port-experimental/port_labs_tf_provider/internal/validate"
)

// actionBaseConfig is the smallest valid configuration: a self-service CREATE action with Kafka.
func actionBaseConfig() map[string]any {
	return map[string]any{
		"identifier": "example-valid",
		"trigger": map[string]any{"self_service": map[string]any{
			"operation":   "CREATE",
			"user_inputs": map[string]any{"properties": map[string]any{"name": `{"type":"string"}`}},
		}},
		"invocation_method": map[string]any{"kafka": map[string]any{}},
	}
}

// actionSelfService returns the self_service map of a base config for mutation.
func actionSelfService(cfg map[string]any) map[string]any {
	return cfg["trigger"].(map[string]any)["self_service"].(map[string]any)
}

func actionUserInputs(cfg map[string]any) map[string]any {
	return actionSelfService(cfg)["user_inputs"].(map[string]any)
}

func actionAutomationConfig(event map[string]any) map[string]any {
	return map[string]any{
		"identifier":        "example-valid",
		"trigger":           map[string]any{"automation": map[string]any{"event": event}},
		"invocation_method": map[string]any{"kafka": map[string]any{}},
	}
}

func actionWithInvocation(variant string, body map[string]any) map[string]any {
	cfg := actionBaseConfig()
	cfg["invocation_method"] = map[string]any{variant: body}
	return cfg
}

type actionValidationCase struct {
	name   string
	config map[string]any
	// path is the attribute path of an error (a prefix); empty accepts any error.
	path string
	// want is a case-insensitive text the diagnostics must contain.
	want string
}

func actionValidationCases() []actionValidationCase {
	var cases []actionValidationCase
	add := func(name string, cfg map[string]any, path, want string) {
		cases = append(cases, actionValidationCase{name: name, config: cfg, path: path, want: want})
	}
	mutate := func(f func(cfg map[string]any)) map[string]any {
		cfg := actionBaseConfig()
		f(cfg)
		return cfg
	}

	// exactly one variant
	add("trigger with no variant", mutate(func(c map[string]any) { c["trigger"] = map[string]any{} }), "trigger", "")
	add("trigger with two variants", mutate(func(c map[string]any) {
		c["trigger"].(map[string]any)["automation"] = map[string]any{"event": map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "b"}}
	}), "trigger", "")
	add("invocation method with no variant", mutate(func(c map[string]any) { c["invocation_method"] = map[string]any{} }), "invocation_method", "")
	add("invocation method with two variants", mutate(func(c map[string]any) {
		c["invocation_method"] = map[string]any{"kafka": map[string]any{}, "webhook": map[string]any{"url": "https://example.com"}}
	}), "invocation_method", "")
	add("notification with two variants", mutate(func(c map[string]any) {
		c["approval_notification"] = map[string]any{"email": map[string]any{}, "none": map[string]any{}}
	}), "approval_notification", "")
	add("required approval with both variants", mutate(func(c map[string]any) {
		c["required_approval"] = map[string]any{"boolean": true, "user_s": map[string]any{"type": "ANY"}}
	}), "required_approval", "")

	// a missing required child per variant
	add("self-service without operation", mutate(func(c map[string]any) { delete(actionSelfService(c), "operation") }), "trigger.self_service.operation", "")
	add("self-service without user_inputs", mutate(func(c map[string]any) { delete(actionSelfService(c), "user_inputs") }), "trigger.self_service.user_inputs", "")
	add("user_inputs without properties", mutate(func(c map[string]any) { delete(actionUserInputs(c), "properties") }), "trigger.self_service.user_inputs.properties", "")
	add("automation without event", mutate(func(c map[string]any) { c["trigger"] = map[string]any{"automation": map[string]any{}} }), "trigger.automation.event", "")
	add("event without type", actionAutomationConfig(map[string]any{"blueprint_identifier": "b"}), "trigger.automation.event.type", "")
	add("condition without expressions", mutate(func(c map[string]any) {
		c["trigger"] = map[string]any{"automation": map[string]any{"event": map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "b"}, "condition": map[string]any{"combinator": "and"}}}
	}), "trigger.automation.condition.expressions", "")
	add("webhook without url", actionWithInvocation("webhook", map[string]any{"method": "POST"}), "invocation_method.webhook.url", "")
	add("github without repo", actionWithInvocation("github", map[string]any{"org": "o", "workflow": "w"}), "invocation_method.github.repo", "")
	add("github without org", actionWithInvocation("github", map[string]any{"repo": "r", "workflow": "w"}), "invocation_method.github.org", "")
	add("github without workflow", actionWithInvocation("github", map[string]any{"org": "o", "repo": "r"}), "invocation_method.github.workflow", "")
	add("gitlab without group_name", actionWithInvocation("gitlab", map[string]any{"project_name": "p"}), "invocation_method.gitlab.group_name", "")
	add("gitlab without project_name", actionWithInvocation("gitlab", map[string]any{"group_name": "g"}), "invocation_method.gitlab.project_name", "")
	add("azure_devops without org", actionWithInvocation("azure_devops", map[string]any{"webhook": "w"}), "invocation_method.azure_devops.org", "")
	add("azure_devops without webhook", actionWithInvocation("azure_devops", map[string]any{"org": "o"}), "invocation_method.azure_devops.webhook", "")
	add("upsert_entity without mapping", actionWithInvocation("upsert_entity", map[string]any{"blueprint_identifier": "b"}), "invocation_method.upsert_entity.mapping", "")
	add("upsert_entity without blueprint", actionWithInvocation("upsert_entity", map[string]any{"mapping": `{}`}), "invocation_method.upsert_entity.blueprint_identifier", "")
	add("integration_action without installation_id", actionWithInvocation("integration_action", map[string]any{"integration_action_type": "dispatch_workflow", "integration_action_execution_properties": `{}`}), "invocation_method.integration_action.installation_id", "")
	// an empty string for a Required string is rejected at plan: flatten reads an empty string as null
	add("github org that is empty", actionWithInvocation("github", map[string]any{"org": "", "repo": "r", "workflow": "w"}), "invocation_method.github.org", "at least 1")
	add("github repo that is empty", actionWithInvocation("github", map[string]any{"org": "o", "repo": "", "workflow": "w"}), "invocation_method.github.repo", "at least 1")
	add("github workflow that is empty", actionWithInvocation("github", map[string]any{"org": "o", "repo": "r", "workflow": ""}), "invocation_method.github.workflow", "at least 1")
	add("gitlab project_name that is empty", actionWithInvocation("gitlab", map[string]any{"project_name": "", "group_name": "g"}), "invocation_method.gitlab.project_name", "at least 1")
	add("gitlab group_name that is empty", actionWithInvocation("gitlab", map[string]any{"project_name": "p", "group_name": ""}), "invocation_method.gitlab.group_name", "at least 1")
	add("gitlab default_ref that is empty", actionWithInvocation("gitlab", map[string]any{"project_name": "p", "group_name": "g", "default_ref": ""}), "invocation_method.gitlab.default_ref", "at least 1")
	add("azure_devops webhook that is empty", actionWithInvocation("azure_devops", map[string]any{"webhook": "", "org": "o"}), "invocation_method.azure_devops.webhook", "at least 1")
	add("azure_devops org that is empty", actionWithInvocation("azure_devops", map[string]any{"webhook": "w", "org": ""}), "invocation_method.azure_devops.org", "at least 1")
	add("upsert_entity blueprint_identifier that is empty", actionWithInvocation("upsert_entity", map[string]any{"blueprint_identifier": "", "mapping": `{}`}), "invocation_method.upsert_entity.blueprint_identifier", "at least 1")
	add("integration_action installation_id that is empty", actionWithInvocation("integration_action", map[string]any{"installation_id": "", "integration_action_type": "dispatch_workflow", "integration_action_execution_properties": `{}`}), "invocation_method.integration_action.installation_id", "at least 1")
	// the optional strings that read back as null when empty are rejected at plan too (F-2, every string field)
	add("input title description that is empty", mutate(func(c map[string]any) {
		actionUserInputs(c)["titles"] = map[string]any{"name": map[string]any{"description": ""}}
	}), "trigger.self_service.user_inputs.titles", "between 1 and 1000")
	add("input title description of 1001 characters", mutate(func(c map[string]any) {
		actionUserInputs(c)["titles"] = map[string]any{"name": map[string]any{"description": strings.Repeat("a", 1001)}}
	}), "trigger.self_service.user_inputs.titles", "")
	add("webhook agent that is empty", actionWithInvocation("webhook", map[string]any{"url": "https://example.com", "agent": ""}), "invocation_method.webhook.agent", "at least 1")
	add("webhook synchronized that is empty", actionWithInvocation("webhook", map[string]any{"url": "https://example.com", "synchronized": ""}), "invocation_method.webhook.synchronized", "at least 1")
	add("github report_workflow_status that is empty", actionWithInvocation("github", map[string]any{"org": "o", "repo": "r", "workflow": "w", "report_workflow_status": ""}), "invocation_method.github.report_workflow_status", "at least 1")
	add("user_s without type", mutate(func(c map[string]any) { c["required_approval"] = map[string]any{"user_s": map[string]any{}} }), "required_approval.user_s.type", "")
	add("notification webhook without url", mutate(func(c map[string]any) {
		c["approval_notification"] = map[string]any{"webhook": map[string]any{"format": "json"}}
	}), "approval_notification.webhook.url", "")

	// identifiers
	for _, id := range []string{".", "..", "a/b", "a,b", "", "has space", "a#b"} {
		add(fmt.Sprintf("identifier %q", id), mutate(func(c map[string]any) { c["identifier"] = id }), "identifier", "")
	}

	// enums, lengths and patterns
	add("bad operation", mutate(func(c map[string]any) { actionSelfService(c)["operation"] = "RUN" }), "trigger.self_service.operation", "")
	add("bad event type", actionAutomationConfig(map[string]any{"type": "ENTITY_EXPLODED", "blueprint_identifier": "b"}), "trigger.automation.event.type", "")
	add("bad combinator", mutate(func(c map[string]any) {
		c["trigger"] = map[string]any{"automation": map[string]any{"event": map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "b"}, "condition": map[string]any{"expressions": []any{"true"}, "combinator": "xor"}}}
	}), "trigger.automation.condition.combinator", "")
	add("action card button text of 16 characters", mutate(func(c map[string]any) { actionSelfService(c)["action_card_button_text"] = strings.Repeat("a", 16) }), "trigger.self_service.action_card_button_text", "")
	add("execute button text with a leading space", mutate(func(c map[string]any) { actionSelfService(c)["execute_action_button_text"] = " Run" }), "trigger.self_service.execute_action_button_text", "")
	add("empty button text", mutate(func(c map[string]any) { actionSelfService(c)["action_card_button_text"] = "" }), "trigger.self_service.action_card_button_text", "")
	add("empty blueprint_identifier", mutate(func(c map[string]any) { actionSelfService(c)["blueprint_identifier"] = "" }), "trigger.self_service.blueprint_identifier", "")
	add("empty title", mutate(func(c map[string]any) { c["title"] = "" }), "title", "")
	add("empty icon", mutate(func(c map[string]any) { c["icon"] = "" }), "icon", "")
	add("empty description", mutate(func(c map[string]any) { c["description"] = "" }), "description", "")
	add("title entry of 141 characters", mutate(func(c map[string]any) {
		actionUserInputs(c)["titles"] = map[string]any{"name": map[string]any{"title": strings.Repeat("t", 141)}}
	}), "trigger.self_service.user_inputs.titles", "")
	add("description entry of 1001 characters", mutate(func(c map[string]any) {
		actionUserInputs(c)["titles"] = map[string]any{"name": map[string]any{"description": strings.Repeat("d", 1001)}}
	}), "trigger.self_service.user_inputs.titles", "")
	add("user_s type SOME", mutate(func(c map[string]any) {
		c["required_approval"] = map[string]any{"user_s": map[string]any{"type": "SOME"}}
	}), "required_approval.user_s.type", "")
	add("notification webhook url not a URI", mutate(func(c map[string]any) {
		c["approval_notification"] = map[string]any{"webhook": map[string]any{"url": "not a uri"}}
	}), "approval_notification.webhook.url", "")
	add("notification webhook format", mutate(func(c map[string]any) {
		c["approval_notification"] = map[string]any{"webhook": map[string]any{"url": "https://example.com", "format": "xml"}}
	}), "approval_notification.webhook.format", "")
	add("bad integration_action_type", actionWithInvocation("integration_action", map[string]any{"installation_id": "i", "integration_action_type": "launch_rocket", "integration_action_execution_properties": `{}`}), "invocation_method.integration_action.integration_action_type", "")
	add("empty webhook url", actionWithInvocation("webhook", map[string]any{"url": ""}), "invocation_method.webhook.url", "")
	add("empty webhook method", actionWithInvocation("webhook", map[string]any{"url": "https://example.com", "method": ""}), "invocation_method.webhook.method", "")
	add("empty order item", mutate(func(c map[string]any) { actionUserInputs(c)["order"] = []any{""} }), "trigger.self_service.user_inputs.order", "")
	add("empty step title", mutate(func(c map[string]any) {
		actionUserInputs(c)["steps"] = []any{map[string]any{"title": ""}}
	}), "trigger.self_service.user_inputs.steps", "")

	// cross-attribute rules
	add("order and steps together", mutate(func(c map[string]any) {
		actionUserInputs(c)["order"] = []any{"name"}
		actionUserInputs(c)["steps"] = []any{map[string]any{"title": "One", "order": []any{"name"}}}
	}), "trigger.self_service.user_inputs", "")
	add("condition with CREATE", mutate(func(c map[string]any) {
		actionSelfService(c)["blueprint_identifier"] = "b"
		actionSelfService(c)["condition"] = `{"type":"SEARCH","combinator":"and","rules":[]}`
	}), "trigger.self_service.condition", "DAY-2 or DELETE")
	add("condition without a blueprint", mutate(func(c map[string]any) {
		actionSelfService(c)["operation"] = "DAY-2"
		actionSelfService(c)["condition"] = `{"type":"SEARCH","combinator":"and","rules":[]}`
	}), "trigger.self_service.condition", "blueprint_identifier")
	for _, tc := range []struct{ event, child string }{
		{"ENTITY_CREATED", "property_identifier"}, {"ENTITY_UPDATED", "action_identifier"}, {"ENTITY_DELETED", "property_identifier"},
		{"ANY_ENTITY_CHANGE", "action_identifier"}, {"TIMER_PROPERTY_EXPIRED", "action_identifier"},
		{"RUN_CREATED", "blueprint_identifier"}, {"RUN_UPDATED", "property_identifier"}, {"ANY_RUN_CHANGE", "blueprint_identifier"},
	} {
		event := map[string]any{"type": tc.event}
		switch tc.event {
		case "RUN_CREATED", "RUN_UPDATED", "ANY_RUN_CHANGE":
			event["action_identifier"] = "example-action"
		case "TIMER_PROPERTY_EXPIRED":
			event["blueprint_identifier"], event["property_identifier"] = "b", "ttl"
		default:
			event["blueprint_identifier"] = "b"
		}
		event[tc.child] = "extra"
		add(tc.event+" with an extra "+tc.child, actionAutomationConfig(event), "trigger.automation.event."+tc.child, "")
		missing := map[string]any{"type": tc.event}
		switch tc.event {
		case "TIMER_PROPERTY_EXPIRED":
			missing["blueprint_identifier"] = "b"
		}
		add(tc.event+" with no child", actionAutomationConfig(missing), "trigger.automation.event", "")
	}
	add("event action_identifier that is not an identifier", actionAutomationConfig(map[string]any{"type": "RUN_CREATED", "action_identifier": "a/b"}), "trigger.automation.event.action_identifier", "")

	// JSON documents
	add("input key with a space", mutate(func(c map[string]any) {
		actionUserInputs(c)["properties"] = map[string]any{"bad key": `{"type":"string"}`}
	}), "trigger.self_service.user_inputs.properties", "")
	add("input definition without type", mutate(func(c map[string]any) {
		actionUserInputs(c)["properties"] = map[string]any{"name": `{"title":"Name"}`}
	}), "trigger.self_service.user_inputs.properties", "")
	add("input definition with a bad type", mutate(func(c map[string]any) {
		actionUserInputs(c)["properties"] = map[string]any{"name": `{"type":"text"}`}
	}), "trigger.self_service.user_inputs.properties", "")
	add("input definition with a bad format", mutate(func(c map[string]any) {
		actionUserInputs(c)["properties"] = map[string]any{"name": `{"type":"string","format":"not-a-format"}`}
	}), "trigger.self_service.user_inputs.properties", "")
	add("input definition that is not an object", mutate(func(c map[string]any) {
		actionUserInputs(c)["properties"] = map[string]any{"name": `"string"`}
	}), "trigger.self_service.user_inputs.properties", "")
	add("input visible as a bad string", mutate(func(c map[string]any) {
		actionUserInputs(c)["properties"] = map[string]any{"name": `{"type":"string","visible":"x"}`}
	}), "trigger.self_service.user_inputs.properties", "")
	add("required as a number", mutate(func(c map[string]any) { actionUserInputs(c)["required"] = `5` }), "trigger.self_service.user_inputs.required", "")
	add("required with a non-string item", mutate(func(c map[string]any) { actionUserInputs(c)["required"] = `[1]` }), "trigger.self_service.user_inputs.required", "")
	add("step visible as a string", mutate(func(c map[string]any) {
		actionUserInputs(c)["steps"] = []any{map[string]any{"title": "One", "visible": `"x"`}}
	}), "trigger.self_service.user_inputs.steps", "")
	add("title visible as a number", mutate(func(c map[string]any) {
		actionUserInputs(c)["titles"] = map[string]any{"name": map[string]any{"visible": `3`}}
	}), "trigger.self_service.user_inputs.titles", "")
	add("title key with a space", mutate(func(c map[string]any) {
		actionUserInputs(c)["titles"] = map[string]any{"bad key": map[string]any{"title": "x"}}
	}), "trigger.self_service.user_inputs.titles", "")
	add("kafka payload that is a string", actionWithInvocation("kafka", map[string]any{"payload": `"x"`}), "invocation_method.kafka.payload", "")
	add("webhook body that is a number", actionWithInvocation("webhook", map[string]any{"url": "https://example.com", "body": `7`}), "invocation_method.webhook.body", "")
	add("github workflow_inputs that is a list", actionWithInvocation("github", map[string]any{"org": "o", "repo": "r", "workflow": "w", "workflow_inputs": `[]`}), "invocation_method.github.workflow_inputs", "")
	add("azure payload that is a string", actionWithInvocation("azure_devops", map[string]any{"webhook": "w", "org": "o", "payload": `"x"`}), "invocation_method.azure_devops.payload", "")
	add("gitlab pipeline_variables that is a list", actionWithInvocation("gitlab", map[string]any{"project_name": "p", "group_name": "g", "pipeline_variables": `[]`}), "invocation_method.gitlab.pipeline_variables", "")
	add("mapping that is a list", actionWithInvocation("upsert_entity", map[string]any{"blueprint_identifier": "b", "mapping": `[]`}), "invocation_method.upsert_entity.mapping", "")
	add("a value that is not JSON", actionWithInvocation("kafka", map[string]any{"payload": "{not json"}), "invocation_method.kafka.payload", "Invalid JSON String Value")
	add("condition that is not a search query", mutate(func(c map[string]any) {
		actionSelfService(c)["operation"] = "DAY-2"
		actionSelfService(c)["blueprint_identifier"] = "b"
		actionSelfService(c)["condition"] = `{"type":"NOPE"}`
	}), "trigger.self_service.condition", "")

	// timeouts
	add("timeout that is not a duration", mutate(func(c map[string]any) {
		c["timeouts"] = map[string]any{"create": "soon"}
	}), "timeouts.create", "")
	add("timeout of zero", mutate(func(c map[string]any) {
		c["timeouts"] = map[string]any{"update": "0s"}
	}), "timeouts.update", "positive")
	return cases
}

// TestActionValidation runs every case through the ValidateResourceConfig RPC: the error is raised at plan, names the
// attribute, and Port is never called.
func TestActionValidation(t *testing.T) {
	for _, tc := range actionValidationCases() {
		t.Run(tc.name, func(t *testing.T) {
			fake := newActionFakePort()
			h := newActionHarness(t, fake)
			errs := actionErrorDiags(h.validate(h.config(tc.config)))
			if len(errs) == 0 {
				t.Fatalf("configuration %v was accepted", tc.config)
			}
			if tc.path != "" {
				found := false
				for _, d := range errs {
					if strings.HasPrefix(actionDiagPath(d), tc.path) {
						found = true
					}
				}
				if !found {
					var got []string
					for _, d := range errs {
						got = append(got, actionDiagPath(d)+" ("+d.Summary+")")
					}
					t.Errorf("no error at %q; errors: %v", tc.path, got)
				}
			}
			if tc.want != "" && !strings.Contains(strings.ToLower(actionDiagText(errs)), strings.ToLower(tc.want)) {
				t.Errorf("diagnostics = %q, want text %q", actionDiagText(errs), tc.want)
			}
			if n := len(fake.all()); n != 0 {
				t.Errorf("validation called Port %d times", n)
			}
		})
	}
}

// TestActionNoStringAttributeAcceptsEmpty walks the resource schema and requires every configurable string attribute to
// reject "" at plan: flatten reads an empty string as null, so an accepted "" would make apply fail with "Provider
// produced inconsistent result after apply" after Port has created the action.
func TestActionNoStringAttributeAcceptsEmpty(t *testing.T) {
	ctx := context.Background()
	checked := 0
	var walk func(p string, attrs map[string]rschema.Attribute)
	walk = func(p string, attrs map[string]rschema.Attribute) {
		for name, a := range attrs {
			full := name
			if p != "" {
				full = p + "." + name
			}
			switch v := a.(type) {
			case rschema.StringAttribute:
				if !v.Required && !v.Optional {
					continue
				}
				checked++
				if !actionStringRejectsEmpty(ctx, full, v) {
					t.Errorf("%s accepts an empty string at plan; add a LengthAtLeast(1) validator and say \"Must be non-empty.\" in its description", full)
				}
			case rschema.SingleNestedAttribute:
				walk(full, v.Attributes)
			case rschema.ListNestedAttribute:
				walk(full, v.NestedObject.Attributes)
			case rschema.MapNestedAttribute:
				walk(full, v.NestedObject.Attributes)
			}
		}
	}
	walk("", actionResourceSchema(ctx).Attributes)
	if checked < 40 {
		t.Fatalf("the walk checked only %d string attributes; it no longer reaches the whole schema", checked)
	}
}

func actionStringRejectsEmpty(ctx context.Context, path string, a rschema.StringAttribute) bool {
	empty := types.StringValue("")
	if a.CustomType != nil {
		// A JSON attribute: the custom type rejects a document that is not JSON.
		val, diags := a.CustomType.ValueFromString(ctx, empty)
		if diags.HasError() {
			return true
		}
		if v, ok := val.(xattr.ValidateableAttribute); ok {
			resp := xattr.ValidateAttributeResponse{}
			v.ValidateAttribute(ctx, xattr.ValidateAttributeRequest{Path: frameworkpath.Root(path)}, &resp)
			if resp.Diagnostics.HasError() {
				return true
			}
		}
	}
	for _, v := range a.Validators {
		resp := validator.StringResponse{}
		v.ValidateString(ctx, validator.StringRequest{Path: frameworkpath.Root(path), PathExpression: frameworkpath.MatchRoot(path), ConfigValue: empty}, &resp)
		if resp.Diagnostics.HasError() {
			return true
		}
	}
	return false
}

// TestActionAccValidationCasesMatchProviderDiagnostics keeps the patterns of the acceptance validation test honest: each
// one must match the text of the diagnostics the provider returns for its configuration, which Terraform prints.
func TestActionAccValidationCasesMatchProviderDiagnostics(t *testing.T) {
	for _, c := range testAccActionInvalidCases() {
		t.Run(c.name, func(t *testing.T) {
			h := newActionHarness(t, newActionFakePort())
			errs := actionErrorDiags(h.validate(h.config(c.config)))
			if len(errs) == 0 {
				t.Fatalf("configuration %v was accepted", c.config)
			}
			var text strings.Builder
			for _, d := range errs {
				text.WriteString(d.Summary + "\n" + d.Detail + "\n")
			}
			if !c.regexp().MatchString(text.String()) {
				t.Errorf("pattern %q does not match the diagnostics:\n%s", c.pattern, text.String())
			}
		})
	}
}

func TestActionValidationAcceptsValidConfigs(t *testing.T) {
	configs := map[string]map[string]any{"base": actionBaseConfig()}
	for _, fx := range actionFixtures() {
		configs[fx.name] = fx.config
	}
	for name, cfg := range configs {
		t.Run(name, func(t *testing.T) {
			h := newActionHarness(t, newActionFakePort())
			actionNoErrors(t, "ValidateResourceConfig", h.validate(h.config(cfg)))
		})
	}
}

// TestActionValidationSkipsUnknownValues: a value that is not known at plan is never an error and is not validated as
// part of the whole definition.
func TestActionValidationSkipsUnknownValues(t *testing.T) {
	unknown := actionUnknownValue{}
	cases := map[string]map[string]any{
		"identifier": {"identifier": unknown},
		"title":      {"title": unknown},
		"operation":  {"trigger": map[string]any{"self_service": map[string]any{"operation": unknown, "user_inputs": map[string]any{"properties": map[string]any{}}}}},
		"input JSON": {"trigger": map[string]any{"self_service": map[string]any{"operation": "CREATE", "user_inputs": map[string]any{"properties": map[string]any{"name": unknown}}}}},
		"payload":    {"invocation_method": map[string]any{"kafka": map[string]any{"payload": unknown}}},
		"condition with an unknown operation": {"trigger": map[string]any{"self_service": map[string]any{
			"operation": unknown, "condition": `{"type":"SEARCH","combinator":"and","rules":[]}`, "blueprint_identifier": "b", "user_inputs": map[string]any{"properties": map[string]any{}},
		}}},
		"event type": {"trigger": map[string]any{"automation": map[string]any{"event": map[string]any{"type": unknown, "blueprint_identifier": "b"}}}},
		"timeouts":   {"timeouts": map[string]any{"create": unknown}},
	}
	for name, overrides := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := actionBaseConfig()
			maps.Copy(cfg, overrides)
			h := newActionHarness(t, newActionFakePort())
			actionNoErrors(t, "ValidateResourceConfig", h.validate(h.config(cfg)))
		})
	}
}

// TestActionListValidation: the list filters are validated at plan too (plan V5, list schema).
func TestActionListValidation(t *testing.T) {
	h := newActionHarness(t, newActionFakePort())
	server, ok := h.server.(tfprotov6.ProviderServerWithListResource) //nolint:staticcheck // the only interface that carries ListResource in this plugin-go version
	if !ok {
		t.Fatal("the provider server has no list resource support")
	}
	validate := func(cfg map[string]any) []*tfprotov6.Diagnostic {
		resp, err := server.ValidateListResourceConfig(context.Background(), &tfprotov6.ValidateListResourceConfigRequest{
			TypeName: "port_action", Config: h.dynamic(h.listSchema, actionTF(h.listSchema, cfg)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Diagnostics
	}
	actionNoErrors(t, "valid list config", validate(map[string]any{
		"action_identifiers": []any{"a", "b"}, "blueprint_identifiers": []any{"bp"}, "operations": []any{"CREATE", "DAY-2", "DELETE"},
		"published": true, "trigger_type": "automation", "trigger_events": []any{"ENTITY_CREATED", "ANY_RUN_CHANGE"},
		"trigger_event_action_identifiers": []any{"c"}, "version": "v2",
	}))
	for name, cfg := range map[string]map[string]any{
		"bad operation":               {"operations": []any{"RUN"}},
		"bad trigger type":            {"trigger_type": "cron"},
		"bad trigger event":           {"trigger_events": []any{"SOMETHING"}},
		"bad version":                 {"version": "v3"},
		"bad action identifier":       {"action_identifiers": []any{"a/b"}},
		"empty action identifier":     {"action_identifiers": []any{""}},
		"empty blueprint identifier":  {"blueprint_identifiers": []any{""}},
		"bad event action identifier": {"trigger_event_action_identifiers": []any{".."}},
	} {
		t.Run(name, func(t *testing.T) {
			if len(actionErrorDiags(validate(cfg))) == 0 {
				t.Fatalf("list config %v was accepted", cfg)
			}
		})
	}
	if n := len(h.fake.all()); n != 0 {
		t.Errorf("list validation called Port %d times", n)
	}
}

// ---- the pinned schema

func actionSpecPointers() []string {
	var out []string
	var walk func(f *actionField)
	walk = func(f *actionField) {
		if f.Pointer != "" {
			out = append(out, f.Pointer)
		}
		for _, child := range f.Fields {
			walk(child)
		}
	}
	for _, root := range []*actionField{actionSpecTrigger, actionSpecInvocationMethod, actionSpecRequiredApproval, actionSpecApprovalNotification} {
		walk(root)
	}
	return out
}

// TestActionPinnedSchemaCoverage: the embedded schema is the pinned one, uses only keywords the validator implements,
// every pattern compiles, every pointer the schema tree names resolves, and every fixture body validates.
func TestActionPinnedSchemaCoverage(t *testing.T) {
	doc := actionPinnedOnce()
	if actionPinnedSpecSHA256 != "4987f92b4a61e8af4a9f83e8eda9f6d6929e2a67683bdb523b8d0b83d54123bc" {
		t.Errorf("actionPinnedSpecSHA256 = %s, want the pinned spec sha 4987f92b...", actionPinnedSpecSHA256)
	}
	if doc.Source.SHA256 != actionPinnedSpecSHA256 {
		t.Errorf("embedded schema records sha %s, the constant says %s", doc.Source.SHA256, actionPinnedSpecSHA256)
	}
	if unsupported := doc.unsupportedKeywords(); len(unsupported) > 0 {
		t.Errorf("the pinned schema uses keywords without a handler: %v (a silent pass would hide a rule)", unsupported)
	}
	for _, p := range doc.patterns() {
		if p == actionIdentifierSpecPattern {
			continue
		}
		if _, err := regexp.Compile(p); err != nil {
			t.Errorf("pattern %q does not compile: %v", p, err)
		}
	}
	for _, p := range actionSpecPointers() {
		if _, err := doc.schemaAt(p); err != nil {
			t.Errorf("pointer %s: %v", p, err)
		}
	}
	for _, fx := range actionFixtures() {
		body, err := actionDecodeJSON(fx.body)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range doc.Validate(doc.Schema, body, "") {
			t.Errorf("fixture %s breaks the pinned schema: %s", fx.name, v)
		}
	}
}

func TestActionPinnedSchemaRejectsBadBodies(t *testing.T) {
	doc := actionPinnedOnce()
	mutate := func(fixture int, f func(body map[string]any)) map[string]any {
		body := actionJSONDoc(t, actionFixtures()[fixture].body)
		f(body)
		return body
	}
	cases := []struct {
		name    string
		body    map[string]any
		pointer string
	}{
		{"no identifier", mutate(0, func(b map[string]any) { delete(b, "identifier") }), ""},
		{"bad identifier", mutate(0, func(b map[string]any) { b["identifier"] = ".." }), "/identifier"},
		{"unknown trigger type", mutate(0, func(b map[string]any) { b["trigger"].(map[string]any)["type"] = "cron" }), "/trigger"},
		{"unknown invocation type", mutate(0, func(b map[string]any) { b["invocationMethod"].(map[string]any)["type"] = "FAX" }), "/invocationMethod"},
		{"title that is a number", mutate(0, func(b map[string]any) { b["title"] = 3 }), "/title"},
		{"approval notification type", mutate(0, func(b map[string]any) { b["approvalNotification"] = map[string]any{"type": "pager"} }), "/approvalNotification"},
		{"approval webhook without url", mutate(0, func(b map[string]any) { b["approvalNotification"] = map[string]any{"type": "webhook"} }), "/approvalNotification"},
		{"button text too long", mutate(1, func(b map[string]any) {
			b["trigger"].(map[string]any)["actionCardButtonText"] = strings.Repeat("x", 16)
		}), "/trigger"},
		{"input key with a space", mutate(0, func(b map[string]any) {
			b["trigger"].(map[string]any)["userInputs"].(map[string]any)["properties"].(map[string]any)["bad key"] = map[string]any{"type": "string"}
		}), "/trigger"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := actionMarshalJSON(tc.body)
			if err != nil {
				t.Fatal(err)
			}
			body, err := actionDecodeJSON(raw)
			if err != nil {
				t.Fatal(err)
			}
			violations := doc.Validate(doc.Schema, body, "")
			if len(violations) == 0 {
				t.Fatalf("the pinned schema accepted %s", raw)
			}
			if tc.pointer != "" {
				ok := false
				for _, v := range violations {
					ok = ok || strings.HasPrefix(v.Pointer, tc.pointer)
				}
				if !ok {
					t.Errorf("violations %v are not at %s", violations, tc.pointer)
				}
			}
		})
	}
}

// TestActionPinnedSchemaNeedsEveryKeywordHandler: removing a keyword handler is reported, never ignored.
func TestActionPinnedSchemaNeedsEveryKeywordHandler(t *testing.T) {
	doc := actionPinnedOnce()
	original := actionKeywordHandlers
	t.Cleanup(func() { actionKeywordHandlers = original })
	for keyword := range original {
		reduced := maps.Clone(original)
		delete(reduced, keyword)
		actionKeywordHandlers = reduced
		found := false
		for _, k := range doc.unsupportedKeywords() {
			found = found || k == keyword
		}
		if !found {
			t.Errorf("removing the handler of %q did not make the coverage walk report it", keyword)
		}
	}
}

func TestActionIdentifierRuleMatchesTheSpec(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{"a": true, "a.b": true, "a:b=c+d@e_f-g": true, "é": true, ".": false, "..": false, "a/b": false, "": false, "a b": false, "a,b": false, "...": true} {
		if got := validate.ValidActionIdentifier(id); got != want {
			t.Errorf("ValidActionIdentifier(%q) = %v, want %v", id, got, want)
		}
	}
}

var _ = http.StatusOK
