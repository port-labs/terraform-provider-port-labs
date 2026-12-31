// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const scorecardBlueprintDescription = "Identifier of the blueprint that holds the scorecard. Use 1 to 100 characters: letters, digits, backslash and `@_.+:/-`. It cannot be `.` or `..`."
const scorecardIdentifierDescription = "Identifier of the scorecard. Use 1 to 100 characters: letters, digits, backslash and `@_.+:/='-`. It cannot be `.` or `..`."
const scorecardCombinatorDescription = "Logic that combines the conditions. Allowed values are `and` and `or`."
const scorecardColorDescription = "Color of the level in the Port UI. Allowed values are `blue`, `turquoise`, `orange`, `purple`, `pink`, `yellow`, `green`, `red`, `gold`, `silver`, `paleBlue`, `darkGray`, `lightGray`, `bronze`, `lime`, `olive`, and `brown`."
const scorecardConditionsDescription = "Conditions as JSON documents; at least 1 is required. Conditions are JSON objects with exactly one of `property` or `relation` and an `operator`. A comparison uses `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` or `doesNotEndsWith` with a string, number, boolean or list of strings as `value`. `containsAny` and `in` take a list of strings. `isEmpty` and `isNotEmpty` take no value and an optional boolean `not`. A property can use `between`, `notBetween` or `=` with a date range `{from, to}` in RFC3339 format or a `{preset}` of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. Each condition is a JSON document: use jsonencode() to build it."
const scorecardRulesDescription = "Rules of the scorecard, in the order Port evaluates them. Items cannot be null. Rule identifiers must be unique, and when `levels` is configured every rule `level` must be one of its titles."
const scorecardLevelsDescription = "Levels of the scorecard, from lowest to highest. Items cannot be null and level titles must be unique. Port applies its default levels when this is omitted, and removing it later keeps the current levels."
const scorecardFilterDescription = "Conditions that select the entities the scorecard evaluates. Omit it to evaluate every entity of the blueprint; removing it clears the filter."
const scorecardPropertiesDescription = "Custom properties of the scorecard as a JSON object, built with jsonencode(). Each key must be a property you added to the `_scorecard` blueprint. Keys use letters, digits, backslash and `@_=-`. The resource owns the whole object: keys that are not in the configuration are cleared on the next update."
const scorecardRelationsDescription = "Custom relations of the scorecard as a JSON object, built with jsonencode(). Each key must be a relation you added to the `_scorecard` blueprint, or `$team`. Keys use letters, digits, backslash and `@_=-`, or are `$team`, and the key `group` is managed by Port and cannot be set. Each value is a target identifier, a list of target identifiers or null. The resource owns the whole object: keys that are not in the configuration are cleared on the next update."
const scorecardRulePropertiesDescription = "Custom properties of the rule as a JSON object, built with jsonencode(). Each key must be a property you added to the `_rule` blueprint. Keys use letters, digits, backslash and `@_=-`. The resource owns the whole object: keys that are not in the configuration are cleared on the next update."
const scorecardRuleRelationsDescription = "Custom relations of the rule as a JSON object, built with jsonencode(). Each key must be a relation you added to the `_rule` blueprint, or `$team`. Keys use letters, digits, backslash and `@_=-`, or are `$team`, and the key `scorecard` is managed by Port and cannot be set. Each value is a target identifier, a list of target identifiers or null. The resource owns the whole object: keys that are not in the configuration are cleared on the next update."

const scorecardResourceNotes = "\n\n~> **Note:** Changing `blueprint` or `identifier` replaces the scorecard. Every other attribute is updated in place.\n\n" +
	"~> **Note:** The resource owns the whole scorecard, including its custom `properties` and `relations` and those of its rules. A key that is not in the configuration is cleared on the next update, and the last writer wins because Port has no concurrency token. The `group` relation of a scorecard and the `scorecard` relation of a rule are managed by Port and are never set; the provider never enables scorecard groups.\n\n" +
	"-> **Note:** Creating a scorecard whose identifier exists fails instead of adopting it; import it first. Import reads the whole scorecard from Port. Port checks what depends on the blueprint, such as unknown custom keys or condition properties, when the scorecard is applied, not at plan.\n\n" +
	"-> **Note:** Omitting `levels` stores the default levels of Port. Rule order is significant, and removing `filter` clears it. Destroying the resource deletes only the scorecard, never its blueprint. Identity import needs Terraform 1.12.0 or later.\n\n" +
	"-> **Note:** To list scorecards, see the [`port_scorecard` list resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/list-resources/scorecard), which needs Terraform 1.14.0 or later. Scorecard concepts are in the [Port documentation](https://docs.port.io/governance/standards-and-compliance/overview)."

func scorecardConditionTypes() attr.Type { return types.ListType{ElemType: jsontypes.NormalizedType{}} }

func scorecardQueryAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{"combinator": types.StringType, "conditions": scorecardConditionTypes()}
}

func scorecardRuleAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"identifier":  types.StringType,
		"title":       types.StringType,
		"description": types.StringType,
		"level":       types.StringType,
		"query":       types.ObjectType{AttrTypes: scorecardQueryAttrTypes()},
		"properties":  jsontypes.NormalizedType{},
		"relations":   jsontypes.NormalizedType{},
	}
}

func scorecardLevelAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{"title": types.StringType, "color": types.StringType}
}

func scorecardResourceQueryAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"combinator": schema.StringAttribute{Required: true, Description: scorecardCombinatorDescription, MarkdownDescription: scorecardCombinatorDescription, Validators: []validator.String{stringvalidator.OneOf("and", "or")}},
		"conditions": schema.ListAttribute{Required: true, ElementType: jsontypes.NormalizedType{}, Description: scorecardConditionsDescription, MarkdownDescription: scorecardConditionsDescription, Validators: []validator.List{listvalidator.SizeAtLeast(1), scorecardConditionsValidator{}}},
	}
}

func scorecardResourceSchema() schema.Schema {
	return schema.Schema{
		Description:         "Manages a Port scorecard of a blueprint, with its rules, levels and filter.",
		MarkdownDescription: "Manages a Port scorecard of a blueprint, with its rules, levels and filter. To read a scorecard, see the [`port_scorecard` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/scorecard)." + scorecardResourceNotes,
		Version:             0,
		Attributes: map[string]schema.Attribute{
			"blueprint":  schema.StringAttribute{Required: true, Description: scorecardBlueprintDescription + " Changing this replaces the scorecard.", MarkdownDescription: scorecardBlueprintDescription + " Changing this replaces the scorecard.", Validators: []validator.String{scorecardBlueprintValidator{}}, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"identifier": schema.StringAttribute{Required: true, Description: scorecardIdentifierDescription + " Changing this replaces the scorecard.", MarkdownDescription: scorecardIdentifierDescription + " Changing this replaces the scorecard.", Validators: []validator.String{scorecardIdentifierValidator{}}, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"title":      schema.StringAttribute{Required: true, Description: "Title of the scorecard.", MarkdownDescription: "Title of the scorecard."},
			"rules": schema.ListNestedAttribute{Required: true, Description: scorecardRulesDescription, MarkdownDescription: scorecardRulesDescription, Validators: []validator.List{listvalidator.NoNullValues()}, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"identifier":  schema.StringAttribute{Required: true, Description: scorecardRuleIdentifierRule, MarkdownDescription: scorecardRuleIdentifierRule, Validators: []validator.String{scorecardRuleIdentifierValidator{}}},
				"title":       schema.StringAttribute{Required: true, Description: "Title of the rule.", MarkdownDescription: "Title of the rule."},
				"description": schema.StringAttribute{Optional: true, Description: "Description of the rule.", MarkdownDescription: "Description of the rule."},
				"level":       schema.StringAttribute{Required: true, Description: "Title of the level the rule belongs to. It must be one of the levels of the scorecard.", MarkdownDescription: "Title of the level the rule belongs to. It must be one of the levels of the scorecard."},
				"query":       schema.SingleNestedAttribute{Required: true, Description: "Query that decides whether an entity passes the rule.", MarkdownDescription: "Query that decides whether an entity passes the rule.", Attributes: scorecardResourceQueryAttributes()},
				"properties":  schema.StringAttribute{Optional: true, CustomType: jsontypes.NormalizedType{}, Description: scorecardRulePropertiesDescription, MarkdownDescription: scorecardRulePropertiesDescription, Validators: []validator.String{scorecardCustomFieldsValidator{}}},
				"relations":   schema.StringAttribute{Optional: true, CustomType: jsontypes.NormalizedType{}, Description: scorecardRuleRelationsDescription, MarkdownDescription: scorecardRuleRelationsDescription, Validators: []validator.String{scorecardCustomFieldsValidator{relations: true, reserved: "scorecard"}}},
			}}},
			"filter": schema.SingleNestedAttribute{Optional: true, Description: scorecardFilterDescription, MarkdownDescription: scorecardFilterDescription, Attributes: scorecardResourceQueryAttributes()},
			"levels": schema.ListNestedAttribute{Optional: true, Computed: true, Description: scorecardLevelsDescription, MarkdownDescription: scorecardLevelsDescription, Validators: []validator.List{listvalidator.NoNullValues()}, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"title": schema.StringAttribute{Required: true, Description: "Title of the level.", MarkdownDescription: "Title of the level."},
				"color": schema.StringAttribute{Required: true, Description: scorecardColorDescription, MarkdownDescription: scorecardColorDescription, Validators: []validator.String{stringvalidator.OneOf("blue", "turquoise", "orange", "purple", "pink", "yellow", "green", "red", "gold", "silver", "paleBlue", "darkGray", "lightGray", "bronze", "lime", "olive", "brown")}},
			}}},
			"properties": schema.StringAttribute{Optional: true, CustomType: jsontypes.NormalizedType{}, Description: scorecardPropertiesDescription, MarkdownDescription: scorecardPropertiesDescription, Validators: []validator.String{scorecardCustomFieldsValidator{}}},
			"relations":  schema.StringAttribute{Optional: true, CustomType: jsontypes.NormalizedType{}, Description: scorecardRelationsDescription, MarkdownDescription: scorecardRelationsDescription, Validators: []validator.String{scorecardCustomFieldsValidator{relations: true, reserved: "group"}}},
			"created_at": schema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: "Time the scorecard was created, in RFC3339 format.", MarkdownDescription: "Time the scorecard was created, in RFC3339 format.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"created_by": schema.StringAttribute{Computed: true, Description: "Identifier of the user or app that created the scorecard.", MarkdownDescription: "Identifier of the user or app that created the scorecard.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"updated_at": schema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: "Time the scorecard was last updated, in RFC3339 format.", MarkdownDescription: "Time the scorecard was last updated, in RFC3339 format."},
			"updated_by": schema.StringAttribute{Computed: true, Description: "Identifier of the user or app that last updated the scorecard.", MarkdownDescription: "Identifier of the user or app that last updated the scorecard."},
		},
	}
}

func scorecardDataSourceQueryAttributes() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"combinator": dschema.StringAttribute{Computed: true, Description: "Logic that combines the conditions.", MarkdownDescription: "Logic that combines the conditions."},
		"conditions": dschema.ListAttribute{Computed: true, ElementType: jsontypes.NormalizedType{}, Description: "Conditions as JSON documents.", MarkdownDescription: "Conditions as JSON documents."},
	}
}

func scorecardDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		Description:         "Provides details about a Port scorecard of a blueprint.",
		MarkdownDescription: "Provides details about a Port scorecard of a blueprint. To manage a scorecard, see the [`port_scorecard` resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/resources/scorecard).",
		Attributes: map[string]dschema.Attribute{
			"blueprint":  dschema.StringAttribute{Required: true, Description: scorecardBlueprintDescription, MarkdownDescription: scorecardBlueprintDescription, Validators: []validator.String{scorecardBlueprintValidator{}}},
			"identifier": dschema.StringAttribute{Required: true, Description: scorecardIdentifierDescription, MarkdownDescription: scorecardIdentifierDescription, Validators: []validator.String{scorecardIdentifierValidator{}}},
			"title":      dschema.StringAttribute{Computed: true, Description: "Title of the scorecard.", MarkdownDescription: "Title of the scorecard."},
			"rules": dschema.ListNestedAttribute{Computed: true, Description: "Rules of the scorecard, in the order Port evaluates them.", MarkdownDescription: "Rules of the scorecard, in the order Port evaluates them.", NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
				"identifier":  dschema.StringAttribute{Computed: true, Description: "Identifier of the rule.", MarkdownDescription: "Identifier of the rule."},
				"title":       dschema.StringAttribute{Computed: true, Description: "Title of the rule.", MarkdownDescription: "Title of the rule."},
				"description": dschema.StringAttribute{Computed: true, Description: "Description of the rule.", MarkdownDescription: "Description of the rule."},
				"level":       dschema.StringAttribute{Computed: true, Description: "Title of the level the rule belongs to.", MarkdownDescription: "Title of the level the rule belongs to."},
				"query":       dschema.SingleNestedAttribute{Computed: true, Description: "Query that decides whether an entity passes the rule.", MarkdownDescription: "Query that decides whether an entity passes the rule.", Attributes: scorecardDataSourceQueryAttributes()},
				"properties":  dschema.StringAttribute{Computed: true, CustomType: jsontypes.NormalizedType{}, Description: "Custom properties of the rule as a JSON object.", MarkdownDescription: "Custom properties of the rule as a JSON object."},
				"relations":   dschema.StringAttribute{Computed: true, CustomType: jsontypes.NormalizedType{}, Description: "Custom relations of the rule as a JSON object.", MarkdownDescription: "Custom relations of the rule as a JSON object."},
			}}},
			"filter": dschema.SingleNestedAttribute{Computed: true, Description: "Conditions that select the entities the scorecard evaluates.", MarkdownDescription: "Conditions that select the entities the scorecard evaluates.", Attributes: scorecardDataSourceQueryAttributes()},
			"levels": dschema.ListNestedAttribute{Computed: true, Description: "Levels of the scorecard, from lowest to highest.", MarkdownDescription: "Levels of the scorecard, from lowest to highest.", NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
				"title": dschema.StringAttribute{Computed: true, Description: "Title of the level.", MarkdownDescription: "Title of the level."},
				"color": dschema.StringAttribute{Computed: true, Description: "Color of the level in the Port UI.", MarkdownDescription: "Color of the level in the Port UI."},
			}}},
			"properties": dschema.StringAttribute{Computed: true, CustomType: jsontypes.NormalizedType{}, Description: "Custom properties of the scorecard as a JSON object.", MarkdownDescription: "Custom properties of the scorecard as a JSON object."},
			"relations":  dschema.StringAttribute{Computed: true, CustomType: jsontypes.NormalizedType{}, Description: "Custom relations of the scorecard as a JSON object.", MarkdownDescription: "Custom relations of the scorecard as a JSON object."},
			"created_at": dschema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: "Time the scorecard was created, in RFC3339 format.", MarkdownDescription: "Time the scorecard was created, in RFC3339 format."},
			"created_by": dschema.StringAttribute{Computed: true, Description: "Identifier of the user or app that created the scorecard.", MarkdownDescription: "Identifier of the user or app that created the scorecard."},
			"updated_at": dschema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: "Time the scorecard was last updated, in RFC3339 format.", MarkdownDescription: "Time the scorecard was last updated, in RFC3339 format."},
			"updated_by": dschema.StringAttribute{Computed: true, Description: "Identifier of the user or app that last updated the scorecard.", MarkdownDescription: "Identifier of the user or app that last updated the scorecard."},
		},
	}
}
