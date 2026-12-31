// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// integrationParseJSON decodes a JSON document with exact numbers. ok is false for text that is not JSON: the
// jsontypes value reports that earlier, with "Invalid JSON String Value".
func integrationParseJSON(text string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	if dec.More() {
		return nil, false
	}
	return value, true
}

func integrationJSONKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case json.Number:
		return "a number"
	}
	return "an unknown value"
}

func integrationSortedKeys(doc map[string]any) []string {
	keys := make([]string, 0, len(doc))
	for k := range doc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// integrationSpecValidator checks the shape the create body declares for spec: an object whose only keys are
// appSpec and integrationSpec, each an object.
type integrationSpecValidator struct{}

func (integrationSpecValidator) Description(context.Context) string {
	return "spec is a JSON object whose only top-level keys are appSpec and integrationSpec, each a JSON object"
}

func (v integrationSpecValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (integrationSpecValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value, ok := integrationParseJSON(req.ConfigValue.ValueString())
	if !ok {
		return
	}
	doc, isObject := value.(map[string]any)
	if !isObject {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid integration spec",
			fmt.Sprintf("spec must be a JSON object, got %s.", integrationJSONKind(value)))
		return
	}
	for _, key := range integrationSortedKeys(doc) {
		if key != "appSpec" && key != "integrationSpec" {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid integration spec",
				fmt.Sprintf("spec has the key %q. The only top-level keys are \"appSpec\" and \"integrationSpec\".", key))
			continue
		}
		if _, isSection := doc[key].(map[string]any); !isSection {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid integration spec",
				fmt.Sprintf("spec.%s must be a JSON object, got %s.", key, integrationJSONKind(doc[key])))
		}
	}
}

// integrationConfigValidator checks the types the create body declares for config. The content of a mapping
// (jq expressions, blueprint identifiers) is Port's to judge at apply.
type integrationConfigValidator struct{}

func (integrationConfigValidator) Description(context.Context) string {
	return "config is a JSON object; deleteDependentEntities and createMissingRelatedEntities are booleans and resources is an array of mapping objects"
}

func (v integrationConfigValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (integrationConfigValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value, ok := integrationParseJSON(req.ConfigValue.ValueString())
	if !ok {
		return
	}
	for _, problem := range integrationConfigProblems(value) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid integration config", problem)
	}
}

func integrationConfigProblems(value any) []string {
	doc, isObject := value.(map[string]any)
	if !isObject {
		return []string{fmt.Sprintf("config must be a JSON object, got %s.", integrationJSONKind(value))}
	}
	var problems []string
	for _, key := range []string{"deleteDependentEntities", "createMissingRelatedEntities"} {
		if v, present := doc[key]; present {
			if _, isBool := v.(bool); !isBool {
				problems = append(problems, fmt.Sprintf("config.%s must be a boolean, got %s.", key, integrationJSONKind(v)))
			}
		}
	}
	raw, present := doc["resources"]
	if !present {
		return problems
	}
	resources, isArray := raw.([]any)
	if !isArray {
		return append(problems, fmt.Sprintf("config.resources must be an array, got %s.", integrationJSONKind(raw)))
	}
	for i, item := range resources {
		problems = append(problems, integrationResourceProblems(fmt.Sprintf("config.resources[%d]", i), item)...)
	}
	return problems
}

func integrationResourceProblems(prefix string, item any) []string {
	block, isObject := item.(map[string]any)
	if !isObject {
		return []string{fmt.Sprintf("%s must be an object, got %s.", prefix, integrationJSONKind(item))}
	}
	var problems []string
	if kind, present := block["kind"]; !present {
		problems = append(problems, prefix+" has no \"kind\".")
	} else if _, isString := kind.(string); !isString {
		problems = append(problems, fmt.Sprintf("%s.kind must be a string, got %s.", prefix, integrationJSONKind(kind)))
	}
	if selector, present := block["selector"]; !present {
		problems = append(problems, prefix+" has no \"selector\".")
	} else if sel, isSelector := selector.(map[string]any); !isSelector {
		problems = append(problems, fmt.Sprintf("%s.selector must be an object, got %s.", prefix, integrationJSONKind(selector)))
	} else if query, hasQuery := sel["query"]; hasQuery {
		if _, isString := query.(string); !isString {
			problems = append(problems, fmt.Sprintf("%s.selector.query must be a string, got %s.", prefix, integrationJSONKind(query)))
		}
	}
	portBlock, present := block["port"]
	if !present {
		return append(problems, prefix+" has no \"port\".")
	}
	port, isPort := portBlock.(map[string]any)
	if !isPort {
		return append(problems, fmt.Sprintf("%s.port must be an object, got %s.", prefix, integrationJSONKind(portBlock)))
	}
	entityValue, present := port["entity"]
	if !present {
		return append(problems, prefix+".port has no \"entity\".")
	}
	entity, isEntity := entityValue.(map[string]any)
	if !isEntity {
		return append(problems, fmt.Sprintf("%s.port.entity must be an object, got %s.", prefix, integrationJSONKind(entityValue)))
	}
	mappings, present := entity["mappings"]
	if !present {
		return append(problems, prefix+".port.entity has no \"mappings\".")
	}
	switch mappings.(type) {
	case []any, map[string]any:
	default:
		problems = append(problems, fmt.Sprintf("%s.port.entity.mappings must be an array or an object, got %s.", prefix, integrationJSONKind(mappings)))
	}
	return problems
}

// integrationChangelogDestinationValidator checks the three variants of changelog_destination: {}, KAFKA with no
// other key, and WEBHOOK with a url and an optional agent. It reports on the nested attribute that breaks the
// variant (no ExactlyOneOf on the wrapper).
type integrationChangelogDestinationValidator struct{}

func (integrationChangelogDestinationValidator) Description(context.Context) string {
	return "changelog_destination is exactly one variant: {}, type KAFKA without url and agent, or type WEBHOOK with a url and an optional agent"
}

func (v integrationChangelogDestinationValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (integrationChangelogDestinationValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	attrs := req.ConfigValue.Attributes()
	kind, link, agent := attrs["type"], attrs["url"], attrs["agent"]
	if kind == nil || link == nil || agent == nil {
		return
	}
	kindString, _ := kind.(types.String)
	linkString, _ := link.(types.String)
	unknown := kind.IsUnknown() || link.IsUnknown() || agent.IsUnknown()
	if unknown {
		return
	}
	switch {
	case kind.IsNull():
		if !link.IsNull() {
			resp.Diagnostics.AddAttributeError(req.Path.AtName("url"), "Invalid changelog destination", "url needs type = \"WEBHOOK\". Without a type the only valid value is {}.")
		}
		if !agent.IsNull() {
			resp.Diagnostics.AddAttributeError(req.Path.AtName("agent"), "Invalid changelog destination", "agent needs type = \"WEBHOOK\". Without a type the only valid value is {}.")
		}
	case kindString.ValueString() == "KAFKA":
		if !link.IsNull() {
			resp.Diagnostics.AddAttributeError(req.Path.AtName("url"), "Invalid changelog destination", "url is not allowed when type is \"KAFKA\".")
		}
		if !agent.IsNull() {
			resp.Diagnostics.AddAttributeError(req.Path.AtName("agent"), "Invalid changelog destination", "agent is not allowed when type is \"KAFKA\".")
		}
	case kindString.ValueString() == "WEBHOOK":
		if link.IsNull() || linkString.ValueString() == "" {
			resp.Diagnostics.AddAttributeError(req.Path.AtName("url"), "Invalid changelog destination", "url is required when type is \"WEBHOOK\".")
		}
	}
}

// integrationWebhookURLValidator accepts only an absolute http or https URI.
type integrationWebhookURLValidator struct{}

func (integrationWebhookURLValidator) Description(context.Context) string {
	return "url is an absolute http or https URI"
}

func (v integrationWebhookURLValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (integrationWebhookURLValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	parsed, err := url.Parse(req.ConfigValue.ValueString())
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid changelog destination url",
			fmt.Sprintf("url must be an absolute http or https URI, got %q.", req.ConfigValue.ValueString()))
	}
}

// integrationHostedIDValidator is the conditional rule of the create body: for the installation types Saas and
// SaasOAuth2 the installation id is 1 to 20 characters matching ^[a-z][a-z0-9-]*[a-z0-9]$.
type integrationHostedIDValidator struct{}

func (integrationHostedIDValidator) Description(context.Context) string {
	return "installation_id is 1 to 20 characters matching ^[a-z][a-z0-9-]*[a-z0-9]$ when installation_type is Saas or SaasOAuth2"
}

func (v integrationHostedIDValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (integrationHostedIDValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var installationType, installationID types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("installation_type"), &installationType)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("installation_id"), &installationID)...)
	if resp.Diagnostics.HasError() || installationType.IsNull() || installationType.IsUnknown() || installationID.IsNull() || installationID.IsUnknown() {
		return
	}
	if installationType.ValueString() != "Saas" && installationType.ValueString() != "SaasOAuth2" {
		return
	}
	id := installationID.ValueString()
	if id == "" || len(id) <= 20 && integrationHostedIDPattern.MatchString(id) {
		return
	}
	resp.Diagnostics.AddAttributeError(path.Root("installation_id"), "Invalid installation_id for a Port-hosted integration",
		fmt.Sprintf("installation_type %q needs an installation_id of 1 to 20 characters that starts with a lowercase letter, ends with a letter or digit and contains only lowercase letters, digits and hyphens, got %q.",
			installationType.ValueString(), id))
}

// integrationJSONCompact re-encodes a document the way jsonencode does: compact, sorted keys.
func integrationJSONCompact(value any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(true)
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}
