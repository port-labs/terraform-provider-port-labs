// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"fmt"
	"sort"
)

// workflowDatasetMaxDepth is the number of nested `rules` levels the 2.x schema models for `dataset`.
const workflowDatasetMaxDepth = 11

type workflowPropKind struct {
	name    string // string, number, boolean, object, array
	apiType string
	kids    []workflowField
}

func workflowSortField(desc string) workflowField {
	return workflowObj("sort", desc,
		workflowStr("property", "The property to sort the entities by.").required(),
		workflowStr("order", "The order to sort the entities in.").enum("ASC", "DESC"),
	)
}

func workflowDatasetRulesField(depth int) workflowField {
	kids := []workflowField{
		workflowStr("blueprint", "The blueprint identifier of the rule."),
		workflowStr("combinator", "How the nested rules of a group rule are combined."),
		workflowStr("direction", "The direction of the relation the rule filters on. Set alongside `relation`."),
		workflowStr("operator", "The operator of the rule. Set on filtering rules and left out on group rules."),
		workflowStr("property", "The property identifier of the rule. For a contextual or path rule, use `property_json` instead: a JSON object passed here is sent as a plain string."),
		workflowJSONField("property_json", "The property of the rule as a JSON encoded object, for contextual rules (`{\"context\": \"user\", \"property\": \"port_role\"}`) and path rules (`{\"path\": [\"team_memberships\", \"team\"], \"fromBlueprint\": \"person\"}`). Cannot be combined with `property`.", workflowJSONAny),
		workflowStr("relation", "The relation identifier of the rule. Use instead of `property` to filter on a relation."),
		workflowObj("value", "A value resolved from the form or the trigger when the form is rendered. Cannot be combined with `value_json`.",
			workflowStr("jq_query", "The jq query resolving the value.").apiName("jqQuery")),
		workflowJSONField("value_json", "A fixed value, as a JSON encoded string. Use `value` for a value resolved by a jq query. Cannot be combined with `value`.", workflowJSONAny),
	}
	if depth < workflowDatasetMaxDepth {
		kids = append(kids, workflowDatasetRulesField(depth+1))
	}
	rules := workflowObjs("rules", "The rules of the dataset. A rule either filters on a property or groups nested rules under a combinator.", kids...)
	if depth > 1 {
		rules.desc = "The nested rules of a group rule."
	}
	rules.objTo = func(api map[string]any) error {
		if v, ok := api["propertyJson"]; ok {
			api["property"] = v
			delete(api, "propertyJson")
		}
		if v, ok := api["valueJson"]; ok {
			api["value"] = v
			delete(api, "valueJson")
		}
		return nil
	}
	rules.objFrom = func(api map[string]any) error {
		if v, ok := api["property"]; ok {
			if _, isString := v.(string); !isString {
				api["propertyJson"] = v
				delete(api, "property")
			}
		}
		if v, ok := api["value"]; ok && !workflowIsJQObject(v) {
			api["valueJson"] = v
			delete(api, "value")
		}
		if depth >= workflowDatasetMaxDepth {
			if nested, ok := api["rules"].([]any); ok && len(nested) > 0 {
				return fmt.Errorf("a dataset nested deeper than %d levels of rules cannot be represented", workflowDatasetMaxDepth)
			}
		}
		return nil
	}
	return rules.rules(workflowRuleDatasetRule())
}

func workflowDatasetField(desc string) workflowField {
	return workflowObj("dataset", desc,
		workflowStr("combinator", "How the rules are combined.").enum("and", "or").required(),
		workflowDatasetRulesField(1).required(),
	)
}

func workflowPropCommon(label string) []workflowField {
	return workflowFlat(
		[]workflowField{
			workflowStr("title", "The title of the "+label+" input.").length(0, 140),
			workflowStr("description", "The description of the "+label+" input.").length(0, 1000),
			workflowStr("icon", "The icon of the "+label+" input."),
			workflowStrs("depends_on", "The inputs this input depends on."),
			workflowFlag("required", "Whether to require the input. Only `true` is accepted, and it cannot be combined with `required_jq_query` of the form.").apiName("-"),
		},
		workflowJQTwin(workflowFlag("visible", "Whether to show the "+label+" input."), "The visibility condition jq query of the "+label+" input."),
		workflowJQTwin(workflowFlag("disabled", "Whether to grey out the "+label+" input. A disabled input is excluded from the submitted data and from `required` validation, which makes it a way to drop an input from the form based on the other answers. Use `read_only` to keep the value in the submission."),
			"The disabled condition jq query of the "+label+" input."),
		workflowJQTwin(workflowFlag("read_only", "Whether to show the value of the "+label+" input without letting the user change it. The value is still submitted with the form, unlike `disabled`."),
			"The read only condition jq query of the "+label+" input."),
	)
}

func workflowPropKinds() []workflowPropKind {
	stringProps := workflowFlat(
		workflowPropCommon("string"),
		workflowOne(workflowStr("blueprint", "The blueprint the entities are taken from. Required when `format` is `entity`.")),
		workflowOne(workflowDatasetField("The dataset filtering the entities the user can pick from.")),
		workflowJQTwin(workflowStr("default", "The default of the string input."), "The default jq query of the string input."),
		workflowJQTwin(workflowStrs("enum", "The values the user can pick from."), "A jq query resolving the values the user can pick from."),
		workflowOne(workflowStrMap("enum_colors", "The colors of the enum values.")),
		workflowOne(workflowStr("format", "The format of the string input.")),
		workflowOne(workflowInt("max_length", "The max length of the string input.").atLeast(1)),
		workflowOne(workflowInt("min_length", "The min length of the string input.").atLeast(1)),
		workflowJQTwin(workflowStr("pattern", "The regex pattern the value has to match."), "A jq query resolving the pattern of the string input, either a regex string or a list of allowed values."),
		workflowOne(workflowSortField("How the entities are sorted in the form.")),
	)
	numberProps := workflowFlat(
		workflowPropCommon("number"),
		workflowJQTwin(workflowNum("default", "The default of the number input."), "The default jq query of the number input."),
		workflowJQTwin(workflowNums("enum", "The values the user can pick from."), "A jq query resolving the values the user can pick from."),
		workflowOne(workflowNum("exclusive_maximum", "The value the input has to be strictly smaller than.")),
		workflowOne(workflowNum("exclusive_minimum", "The value the input has to be strictly greater than.")),
		workflowOne(workflowNum("maximum", "The largest value the input accepts.")),
		workflowOne(workflowNum("minimum", "The smallest value the input accepts.")),
	)
	booleanProps := workflowFlat(
		workflowPropCommon("boolean"),
		workflowJQTwin(workflowFlag("default", "Whether to select the boolean input by default."), "The default jq query of the boolean input."),
	)
	objectProps := workflowFlat(
		workflowPropCommon("object"),
		workflowOne(workflowJSONField("additional_properties", "JSON Schema `additionalProperties` for the object input, as a JSON encoded boolean or schema. `true` allows any extra keys, `false` rejects them, and an object is the schema those keys must match.", workflowJSONBoolObject)),
		workflowJQTwin(workflowJSONField("default", "The default of the object input, as a JSON encoded string.", workflowJSONObject), "The default jq query of the object input."),
		workflowOne(workflowStr("format", "The format of the object input. `labeled-url` renders a url with a display text. Leave it out for a free form object.")),
	)
	stringItems := workflowObj("string_items", "The string items of the array input.",
		workflowStr("blueprint", "The blueprint the entities are taken from. Required when `format` is `entity`."),
		workflowJSONField("dataset", "The dataset filtering the entities of the items, as a JSON encoded string.", workflowJSONObject),
		workflowStrs("default", "The default value of the items."),
		workflowStrs("enum", "The values the user can pick from.").twinned(),
		workflowJQOnly("enum_jq_query", "enum", "A jq query resolving the values the user can pick from."),
		workflowStrMap("enum_colors", "The colors of the enum values."),
		workflowStr("format", "The format of each item."),
	).rules(workflowRuleEntityFormat())
	numberItems := workflowObj("number_items", "The number items of the array input.",
		workflowNums("default", "The default value of the items."),
		workflowNums("enum", "The values the user can pick from.").twinned(),
		workflowJQOnly("enum_jq_query", "enum", "A jq query resolving the values the user can pick from."),
		workflowStrMap("enum_colors", "The colors of the enum values."),
	)
	objectItems := workflowObj("object_items", "The object items of the array input.",
		workflowJSONField("additional_properties", "JSON Schema `additionalProperties` for each object item, as a JSON encoded boolean or schema. `true` allows any extra keys, `false` rejects them, and an object is the schema those keys must match.", workflowJSONBoolObject),
		workflowMapsList("default", "The default value of the items."),
		workflowStr("format", "The format of each item."),
	)
	arrayProps := workflowFlat(
		workflowPropCommon("array"),
		workflowOne(workflowJQOnly("default_jq_query", "default", "The default jq query of the array input.")),
		workflowJQTwin(workflowInt("max_items", "The max items of the array input.").atLeast(0), "The max items jq query of the array input."),
		workflowJQTwin(workflowInt("min_items", "The min items of the array input.").atLeast(0), "The min items jq query of the array input."),
		workflowOne(numberItems),
		workflowOne(objectItems),
		workflowOne(workflowSortField("How the entities are sorted in the form.")),
		workflowOne(stringItems),
		workflowOne(workflowFlag("unique_items", "Whether to require the values of the array to be unique.")),
	)
	return []workflowPropKind{
		{"string", "string", stringProps},
		{"number", "number", numberProps},
		{"boolean", "boolean", booleanProps},
		{"object", "object", objectProps},
		{"array", "array", arrayProps},
	}
}

var workflowItemKinds = []struct{ key, apiType string }{
	{"stringItems", "string"}, {"numberItems", "number"}, {"objectItems", "object"},
}

// workflowArrayItemsTo and workflowArrayItemsFrom move the three typed item objects to and from the API's single `items` object.
// The `default` of an items object is not part of Port's `items` schema: Port keeps the default list of an array input on
// the array property itself and drops it from `items`, so it travels there.
func workflowArrayItemsTo(api map[string]any) error {
	for _, kind := range workflowItemKinds {
		if items, ok := api[kind.key].(map[string]any); ok {
			items["type"] = kind.apiType
			if def, ok := items["default"]; ok {
				delete(items, "default")
				if _, taken := api["default"]; !taken {
					api["default"] = def
				}
			}
			api["items"] = items
			delete(api, kind.key)
		}
	}
	return nil
}

func workflowArrayItemsFrom(api map[string]any) error {
	items, ok := api["items"].(map[string]any)
	if !ok {
		return nil
	}
	typ, _ := items["type"].(string)
	for _, kind := range workflowItemKinds {
		if kind.apiType == typ {
			inner := make(map[string]any, len(items))
			for k, v := range items {
				if k != "type" {
					inner[k] = v
				}
			}
			if def, ok := api["default"].([]any); ok {
				inner["default"] = def
				delete(api, "default")
			}
			api[kind.key] = inner
			delete(api, "items")
			return nil
		}
	}
	return fmt.Errorf("array items of type %q cannot be represented", typ)
}

// workflowUserInputsField builds the form of an `input` (with buttons) or `self_serve_trigger` node, one table for both.
func workflowUserInputsField(withButtons bool) workflowField {
	validations := workflowObjs("validations", "Validation rules evaluated against the whole form when it is submitted. Cannot be combined with `steps`, add the rules to the individual steps instead.",
		workflowStr("constraint", "A jq expression that has to evaluate to `true` for the form to be valid.").required(),
		workflowStr("message", "The error message shown when the constraint evaluates to `false`.").length(0, 100).required(),
	).size(10)
	stepValidations := workflowObjs("validations", "Validation rules evaluated when the step is submitted.",
		workflowStr("constraint", "A jq expression that has to evaluate to `true` for the form to be valid.").required(),
		workflowStr("message", "The error message shown when the constraint evaluates to `false`.").length(0, 100).required(),
	).size(10)
	steps := workflowObjs("steps", "Splits the form into steps. Cannot be combined with `order_properties`.",
		workflowFlat(
			workflowOne(workflowStr("title", "The step's title.").length(0, 25).required()),
			workflowOne(workflowStrs("order", "The order of the inputs in this step.").required()),
			workflowJQTwin(workflowFlag("visible", "Whether to show the step."), "The visibility condition jq query of the step."),
			workflowOne(stepValidations),
		)...,
	)
	titles := workflowObjMap("titles", "Static titles rendered between the inputs of the form.",
		workflowFlat(
			workflowOne(workflowStr("title", "The title text.").length(1, 140).required()),
			workflowOne(workflowStr("description", "The title description.").length(0, 1000)),
			workflowJQTwin(workflowFlag("visible", "Whether to show the title."), "The visibility condition jq query of the title."),
		)...,
	)

	var propFields []workflowField
	kinds := workflowPropKinds()
	for _, k := range kinds {
		kids := k.kids
		prop := workflowObjMap(k.name+"_props", "The "+k.name+" inputs of the form.", kids...).rules(workflowRuleProperty(k.name))
		if k.name == "array" {
			prop.objTo = workflowArrayItemsTo
			prop.objFrom = workflowArrayItemsFrom
		}
		propFields = append(propFields, prop)
	}
	userProperties := workflowObj("user_properties", "The user inputs the form collects.", propFields...)

	kids := []workflowField{}
	if withButtons {
		kids = append(kids, workflowObjs("buttons", "The buttons rendered on the response form. Each outlet must reference one of these identifiers.",
			workflowIdentifierAttr("identifier", "The identifier of the button.").required(),
			workflowStr("label", "The label of the button.").required(),
			workflowStr("variant", "The button variant.").enum("PRIMARY", "SECONDARY", "DANGER").required(),
			workflowStr("icon", "The icon of the button."),
		).keyedBy("identifier"))
	}
	kids = append(kids,
		workflowStrs("order_properties", "The order the inputs are rendered in. Cannot be combined with `steps`.").apiName("order"),
		workflowStr("required_jq_query", "A jq query resolving which inputs are required."),
		steps,
		titles,
		userProperties,
		validations,
	)
	desc := "The form presented to the user when triggering the workflow."
	if withButtons {
		desc = "The form presented to the responders."
	}
	ui := workflowObj("user_inputs", desc, kids...).isBlock().rules(workflowRuleUserInputs())

	var rest []workflowField
	for _, k := range kids {
		if k.name != "user_properties" && k.name != "required_jq_query" {
			rest = append(rest, k)
		}
	}
	ui.customTo = func(tf map[string]any) (any, error) { return workflowUserInputsToAPI(rest, kinds, withButtons, tf) }
	ui.customFrom = func(api any) (map[string]any, error) { return workflowUserInputsFromAPI(rest, kinds, api) }
	return ui
}

func workflowUserInputsToAPI(rest []workflowField, kinds []workflowPropKind, withButtons bool, tf map[string]any) (any, error) {
	out, err := workflowToAPIObject(rest, tf)
	if err != nil {
		return nil, err
	}
	properties := map[string]any{}
	var required []string
	if up, ok := tf["user_properties"].(map[string]any); ok {
		for _, kind := range kinds {
			props, _ := up[kind.name+"_props"].(map[string]any)
			for name, raw := range props {
				pm, _ := raw.(map[string]any)
				if pm == nil {
					pm = map[string]any{}
				}
				api, err := workflowToAPIObject(kind.kids, pm)
				if err != nil {
					return nil, fmt.Errorf("user_properties.%s_props[%q]: %w", kind.name, name, err)
				}
				if kind.name == "array" {
					if err := workflowArrayItemsTo(api); err != nil {
						return nil, err
					}
				}
				api["type"] = kind.apiType
				if pm["required"] == true {
					required = append(required, name)
				}
				properties[name] = api
			}
		}
	}
	out["properties"] = properties
	if q, ok := tf["required_jq_query"].(string); ok {
		out["required"] = map[string]any{"jqQuery": q}
	} else if len(required) > 0 {
		sort.Strings(required)
		list := make([]any, len(required))
		for i, name := range required {
			list[i] = name
		}
		out["required"] = list
	}
	if withButtons {
		if _, ok := out["buttons"]; !ok {
			out["buttons"] = []any{}
		}
	}
	return out, nil
}

func workflowUserInputsFromAPI(rest []workflowField, kinds []workflowPropKind, raw any) (map[string]any, error) {
	api, ok := raw.(map[string]any)
	if !ok {
		return nil, nil
	}
	tf, err := workflowFromAPIObject(rest, api)
	if err != nil {
		return nil, err
	}
	required := map[string]bool{}
	switch req := api["required"].(type) {
	case []any:
		for _, name := range req {
			if s, ok := name.(string); ok {
				required[s] = true
			}
		}
	case map[string]any:
		if q, ok := req["jqQuery"].(string); ok {
			tf["required_jq_query"] = q
		}
	}
	byType := map[string]workflowPropKind{}
	for _, kind := range kinds {
		byType[kind.apiType] = kind
	}
	props, _ := api["properties"].(map[string]any)
	userProps := map[string]any{}
	for name, praw := range props {
		pm, _ := praw.(map[string]any)
		typ, _ := pm["type"].(string)
		kind, ok := byType[typ]
		if !ok {
			return nil, fmt.Errorf("user input %q has type %q, which this provider version cannot manage", name, typ)
		}
		copyMap := make(map[string]any, len(pm))
		for k, v := range pm {
			copyMap[k] = v
		}
		if kind.name == "array" {
			if err := workflowArrayItemsFrom(copyMap); err != nil {
				return nil, fmt.Errorf("user input %q: %w", name, err)
			}
		}
		prop, err := workflowFromAPIObject(kind.kids, copyMap)
		if err != nil {
			return nil, fmt.Errorf("user input %q: %w", name, err)
		}
		if required[name] {
			prop["required"] = true
		}
		key := kind.name + "_props"
		group, _ := userProps[key].(map[string]any)
		if group == nil {
			group = map[string]any{}
			userProps[key] = group
		}
		group[name] = prop
	}
	if len(userProps) > 0 {
		tf["user_properties"] = userProps
	}
	return tf, nil
}
