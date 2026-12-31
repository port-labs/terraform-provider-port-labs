// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const scorecardGroupDocsURL = "https://docs.port.io/governance/standards-and-compliance/manage-scorecard-groups/"

const scorecardGroupResourceDescription = "Manages a scorecard group: one `_scorecard_group` entity and the member scorecards it owns, one per blueprint. " +
	"Port creates each member scorecard as `{blueprint}_{group identifier}` and links it to the group. " +
	"Configure either shared rules (`blueprints` with `rules` and optional `filters`) or per-blueprint `scorecards`, never both.\n\n" +
	"-> **Note:** Scorecard groups are a closed beta feature of Port. See [Manage scorecard groups](" + scorecardGroupDocsURL + ") for how they work.\n\n" +
	"~> **Note:** Scorecard groups must already be enabled in your Port organization. Terraform never enables them, because enabling is organization-wide and cannot be undone. " +
	"An organization admin enables them once with `POST /v1/scorecards/enable-groups` (the `create:blueprints` scope is needed). Until then, creating a group fails with the error `Scorecard groups are not enabled`.\n\n" +
	"!> **Note:** Destroying this resource deletes the group and every member scorecard, including their rules and results. This cannot be undone. " +
	"Changing `identifier` replaces the group with the same effect. Any other change updates the group in place.\n\n" +
	"-> **Note:** This resource owns the group entity and every member scorecard. Do not manage the same scorecards with `port_scorecard`. " +
	"To turn an existing standalone scorecard into a member, use `convert_from_scorecard` and first remove the scorecard from the state of `port_scorecard`. " +
	"Port allows one member per blueprint, and all members share the same levels.\n\n" +
	"~> **Note:** Every update sends the complete group definition, so a value set elsewhere in the group is replaced. " +
	"`group_properties`, `scorecard_properties`, `group_relations`, `scorecard_relations` and a rule's `properties` and `relations` are maps of keys. " +
	"A map you set in the configuration, including `{}`, is owned whole: Port replaces the whole map on every update, so the state shows every key Port holds in it, and a key you do not configure, " +
	"such as `$team` (the team that owns the group), a default Port set or a key another tool wrote, is shown in the plan as removed and is removed when you apply. " +
	"To keep such a key, add it to the map with its current value. Set a map to `{}` to clear it. A key someone adds in Port between the plan and the apply is replaced by the apply.\n\n" +
	"~> **Note:** A map you do not set is left as Port holds it: Terraform does not send it, the state shows its keys, and they never cause a plan change. " +
	"Removing a map from the configuration stops managing it and does not clear it in Port. " +
	"The exception is a rule's `properties` and `relations`: Port clears a rule map that an update leaves out, so they are always owned whole, set or not, and leaving one out of a rule removes its keys in Port. " +
	"Importing stores every key that has a value in each map; a custom property or relation that nobody set is returned by Port as `null` or an empty list and is not stored. " +
	"If Port keeps a key that the apply removes, adds a key to a map you set, or removes a key from a map Terraform did not send, the apply fails with an error that names the key.\n\n" +
	"~> **Note:** Shrinking a group of two or more blueprints to one blueprint can disband the group: Port may convert it to a standalone scorecard that keeps its rules and results. Terraform then reports a warning, and the group leaves the state at the next refresh. Import the remaining scorecard with `port_scorecard`.\n\n" +
	"-> **Note:** A group with per-blueprint `scorecards` whose members end up with identical rules is read back from Port as shared rules. Terraform keeps the shape you configured. " +
	"When the configuration sets no `filters`, filters added elsewhere are not shown.\n\n" +
	"-> **Note:** Rules are a set, so their order is not significant: Port does not keep the order in which rules are sent. Refer to a rule with a `for` expression keyed by `identifier`, not by index.\n\n" +
	"-> **Note:** Custom properties and relations must exist on the `_scorecard_group`, `_scorecard` and `_rule` system blueprints before you use them. Extend those blueprints with `port_system_blueprint` first and use `depends_on`. " +
	"Terraform does not check at plan time that a key exists. Port may accept a key that does not exist on the blueprint and drop it, in which case the apply fails with a \"Port stored a different scorecard group configuration\" error for that attribute that names the key. Team names used with `$team` come from the teams that `port_team` manages.\n\n" +
	"-> **Note:** Import by resource identity needs Terraform 1.12 or later."

const scorecardGroupDataSourceDescription = "Provides details about a Port scorecard group: the `_scorecard_group` entity and its member scorecards. " +
	"The group is returned in the shape Port stores: shared `blueprints` with `rules` when every member has the same rules, otherwise per-blueprint `scorecards`.\n\n" +
	"-> **Note:** Scorecard groups are a closed beta feature of Port. See [Manage scorecard groups](" + scorecardGroupDocsURL + ") for how they work.\n\n" +
	"-> **Note:** The data source reads every key of the property and relation maps that Port returns with a value, which is what the resource shows in its state. Reading fails with an error when the group does not exist."

const scorecardGroupIdentifierCharsText = "1 to 100 characters long, containing letters, digits and the characters `@_.+:\\/='-`; `.` and `..` are not allowed"

const scorecardGroupDescIdentifier = "Identifier of the scorecard group, " + scorecardGroupIdentifierCharsText + ". Changing this replaces the scorecard group."

const scorecardGroupDescTitle = "Title of the scorecard group, applied to every member scorecard. Must be non-empty."

const scorecardGroupDescLevels = "Levels shared by all member scorecards, ordered from the lowest to the highest. Must have at least 1 level, and level titles must be unique. " +
	"When omitted, Port applies its default levels and this attribute reports them."

const scorecardGroupDescLevelTitle = "Title of the level. Must be non-empty."

const scorecardGroupDescLevelColor = "Color of the level in the Port UI. Allowed values are `blue`, `turquoise`, `orange`, `purple`, `pink`, `yellow`, `green`, `red`, `gold`, `silver`, `paleBlue`, `darkGray`, `lightGray`, `bronze`, `lime`, `olive`, and `brown`."

const scorecardGroupDescBlueprints = "Identifiers of the blueprints the group scores, one member scorecard per blueprint. Must have at least 1 item; each item is " + scorecardGroupIdentifierCharsText + ". " +
	"Requires `rules` and cannot be combined with `scorecards`."

const scorecardGroupDescRules = "Rules shared by every member scorecard. The order of rules is not significant: Port does not keep it, and Terraform compares rules by content. Requires `blueprints`. Rule identifiers must be unique."

const scorecardGroupDescFilters = "Filters that limit which entities a member scorecard evaluates, keyed by blueprint identifier. Each key must be listed in `blueprints` and is " + scorecardGroupIdentifierCharsText + ". " +
	"Values must not be null. Requires `blueprints` and cannot be combined with `scorecards`."

const scorecardGroupDescScorecards = "Member scorecards keyed by blueprint identifier, each with its own rules and optional filter. Must have at least 1 entry; each key is " + scorecardGroupIdentifierCharsText + ". " +
	"Cannot be combined with `blueprints`, `rules` or `filters`."

const scorecardGroupDescMemberFilter = "Filter that limits which entities this member scorecard evaluates."

const scorecardGroupDescMemberRules = "Rules of this member scorecard. The order of rules is not significant: Port does not keep it, and Terraform compares rules by content. Rule identifiers must be unique within the member."

const scorecardGroupDescRuleIdentifier = "Identifier of the rule, 1 to 100 characters long, containing letters, digits and the characters `@_=\\-`."

const scorecardGroupDescRuleTitle = "Title of the rule. Must be non-empty."

const scorecardGroupDescRuleText = "Description of the rule. Must be non-empty."

const scorecardGroupDescRuleLevel = "Title of the level the rule belongs to. Must be non-empty. When `levels` is configured, it must be one of its level titles. Port rejects a rule at the first (lowest) level, because entities stay at that level when they pass no rule, so assign rules to the second level or higher."

const scorecardGroupDescRuleQuery = "Query that decides whether an entity passes the rule."

const scorecardGroupDescRuleProperties = "JSON document of values for custom properties of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`. " +
	"The state shows every key Port holds in the map. " + scorecardGroupDescRuleMapOwned

const scorecardGroupDescDSRuleProperties = "JSON document of values for custom properties of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`. " +
	"The value shows every key Port returns with a value."

const scorecardGroupDescRuleRelations = "JSON document of values for custom relations of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`, or are `$team`; " +
	"each value is an identifier, a list of identifiers or `null` to clear the relation. The `scorecard` key is managed by Port and cannot be set. The state shows every key Port holds in the map. " + scorecardGroupDescRuleMapOwned

const scorecardGroupDescDSRuleRelations = "JSON document of values for custom relations of the `_rule` blueprint, set on the rule. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`, or are `$team`; " +
	"each value is an identifier, a list of identifiers or `null` to clear the relation. The `scorecard` key is managed by Port and cannot be set. The value shows every key Port returns with a value."

// scorecardGroupDescRuleMapOwned ends the description of a rule's properties and relations. Port replaces a rule as
// a whole on every update, so a rule's maps are always owned, set or not.
const scorecardGroupDescRuleMapOwned = "A rule's map is always owned whole, because Port replaces the whole rule on every update: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply, and leaving the map out removes every key it holds. Set `{}` to clear it."

// scorecardGroupDescMapOwned ends the description of each of the six JSON map attributes.
const scorecardGroupDescMapOwned = "A map you set is owned whole: a key you do not configure, including `$team`, is shown in the plan as removed and is removed on apply. A map you do not set is left as Port holds it. Set `{}` to clear it."

const scorecardGroupDescCombinator = "How Port combines the conditions. Allowed values are `and` and `or`."

const scorecardGroupDescConditions = "List of conditions, each a JSON document. Use jsonencode() to build each condition. Must have at least 1 item, and no item may be null. " +
	"Each condition is a JSON object that sets `property` or `relation` together with an `operator`. " +
	"The operators `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` and `doesNotEndsWith` take a `value` that is a string, number, boolean or list of strings. " +
	"The operators `containsAny` and `in` take a list of strings. " +
	"The operators `between`, `notBetween` and `=` on a property also take `{from, to}` dates or `{preset}` with one of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. " +
	"The operators `isEmpty` and `isNotEmpty` take no value and accept an optional boolean `not`."

const scorecardGroupDescGroupProperties = "JSON document of values for custom properties of the `_scorecard_group` blueprint, set on the group entity. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`. " +
	"The state shows every key Port holds in the map. " + scorecardGroupDescMapOwned

const scorecardGroupDescDSGroupProperties = "JSON document of values for custom properties of the `_scorecard_group` blueprint, set on the group entity. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`. " +
	"The value shows every key Port returns with a value."

const scorecardGroupDescScorecardProperties = "JSON document of values for custom properties of the `_scorecard` blueprint, set on every member scorecard. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`. " +
	"The state shows every key Port holds in the map. " + scorecardGroupDescMapOwned

const scorecardGroupDescDSScorecardProperties = "JSON document of values for custom properties of the `_scorecard` blueprint, set on every member scorecard. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`. " +
	"The value shows every key Port returns with a value."

const scorecardGroupDescGroupRelations = "JSON document of values for custom relations of the `_scorecard_group` blueprint, set on the group entity. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`, or are `$team`; " +
	"each value is an identifier, a list of identifiers or `null` to clear the relation. The state shows every key Port holds in the map. " + scorecardGroupDescMapOwned

const scorecardGroupDescDSGroupRelations = "JSON document of values for custom relations of the `_scorecard_group` blueprint, set on the group entity. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`, or are `$team`; " +
	"each value is an identifier, a list of identifiers or `null` to clear the relation. The value shows every key Port returns with a value."

const scorecardGroupDescScorecardRelations = "JSON document of values for custom relations of the `_scorecard` blueprint, set on every member scorecard. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`, or are `$team`; " +
	"each value is an identifier, a list of identifiers or `null` to clear the relation. The `group` key is managed by Port and cannot be set. The state shows every key Port holds in the map. " + scorecardGroupDescMapOwned

const scorecardGroupDescDSScorecardRelations = "JSON document of values for custom relations of the `_scorecard` blueprint, set on every member scorecard. Use jsonencode() to build it. Must be a JSON object whose keys contain letters, digits and the characters `@_=\\-`, or are `$team`; " +
	"each value is an identifier, a list of identifiers or `null` to clear the relation. The `group` key is managed by Port and cannot be set. The value shows every key Port returns with a value."

const scorecardGroupDescConvert = "Identifier of an existing standalone scorecard that Port converts into a member of this group when the group is created, " + scorecardGroupIdentifierCharsText + ". " +
	"The scorecard keeps its identifier and rule results, and its blueprint must be one of the group's blueprints. " +
	"Port never returns this value. It applies on create only: changing or removing it later has no effect in Port, and Terraform keeps your configured value."

const scorecardGroupDescCreatedAt = "Timestamp of when Port created the scorecard group, in RFC 3339 format."

const scorecardGroupDescCreatedBy = "Identifier of the user or service account that created the scorecard group."

const scorecardGroupDescUpdatedAt = "Timestamp of the last change of the scorecard group, in RFC 3339 format."

const scorecardGroupDescUpdatedBy = "Identifier of the user or service account that last changed the scorecard group."

const scorecardGroupDescDSIdentifier = "Identifier of the scorecard group to read."

func scorecardGroupQueryObjectType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"combinator": types.StringType,
		"conditions": types.ListType{ElemType: jsontypes.NormalizedType{}},
	}}
}

func scorecardGroupLevelObjectType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"title": types.StringType,
		"color": types.StringType,
	}}
}

func scorecardGroupRuleObjectType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"identifier":  types.StringType,
		"title":       types.StringType,
		"description": types.StringType,
		"level":       types.StringType,
		"query":       scorecardGroupQueryObjectType(),
		"properties":  jsontypes.NormalizedType{},
		"relations":   jsontypes.NormalizedType{},
	}}
}

func scorecardGroupMemberObjectType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"filter": scorecardGroupQueryObjectType(),
		"rules":  types.SetType{ElemType: scorecardGroupRuleObjectType()},
	}}
}

func scorecardGroupQueryResourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"combinator": schema.StringAttribute{
			Description:         scorecardGroupDescCombinator,
			MarkdownDescription: scorecardGroupDescCombinator,
			Required:            true,
			Validators:          []validator.String{stringvalidator.OneOf("and", "or")},
		},
		"conditions": schema.ListAttribute{
			Description:         scorecardGroupDescConditions,
			MarkdownDescription: scorecardGroupDescConditions,
			Required:            true,
			ElementType:         jsontypes.NormalizedType{},
			Validators: []validator.List{
				listvalidator.SizeAtLeast(1),
				listvalidator.NoNullValues(),
				listvalidator.ValueStringsAre(scorecardGroupConditionValidator{}),
			},
		},
	}
}

func scorecardGroupRuleResourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"identifier": schema.StringAttribute{
			Description:         scorecardGroupDescRuleIdentifier,
			MarkdownDescription: scorecardGroupDescRuleIdentifier,
			Required:            true,
			Validators:          scorecardGroupRuleIdentifierValidators(),
		},
		"title": schema.StringAttribute{
			Description:         scorecardGroupDescRuleTitle,
			MarkdownDescription: scorecardGroupDescRuleTitle,
			Required:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"description": schema.StringAttribute{
			Description:         scorecardGroupDescRuleText,
			MarkdownDescription: scorecardGroupDescRuleText,
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"level": schema.StringAttribute{
			Description:         scorecardGroupDescRuleLevel,
			MarkdownDescription: scorecardGroupDescRuleLevel,
			Required:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"query": schema.SingleNestedAttribute{
			Description:         scorecardGroupDescRuleQuery,
			MarkdownDescription: scorecardGroupDescRuleQuery,
			Required:            true,
			Attributes:          scorecardGroupQueryResourceAttributes(),
		},
		"properties": schema.StringAttribute{
			Description:         scorecardGroupDescRuleProperties,
			MarkdownDescription: scorecardGroupDescRuleProperties,
			Optional:            true,
			CustomType:          jsontypes.NormalizedType{},
			Validators:          []validator.String{scorecardGroupJSONMapValidator{}},
		},
		"relations": schema.StringAttribute{
			Description:         scorecardGroupDescRuleRelations,
			MarkdownDescription: scorecardGroupDescRuleRelations,
			Optional:            true,
			CustomType:          jsontypes.NormalizedType{},
			Validators:          []validator.String{scorecardGroupJSONMapValidator{Relations: true, Forbidden: "scorecard"}},
		},
	}
}

func scorecardGroupResourceSchema() schema.Schema {
	return schema.Schema{
		Description:         scorecardGroupResourceDescription,
		MarkdownDescription: scorecardGroupResourceDescription,
		Version:             0,
		Attributes: map[string]schema.Attribute{
			"identifier": schema.StringAttribute{
				Description:         scorecardGroupDescIdentifier,
				MarkdownDescription: scorecardGroupDescIdentifier,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          scorecardGroupIdentifierValidators(),
			},
			"title": schema.StringAttribute{
				Description:         scorecardGroupDescTitle,
				MarkdownDescription: scorecardGroupDescTitle,
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"levels": schema.ListNestedAttribute{
				Description:         scorecardGroupDescLevels,
				MarkdownDescription: scorecardGroupDescLevels,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.List{listvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"title": schema.StringAttribute{
							Description:         scorecardGroupDescLevelTitle,
							MarkdownDescription: scorecardGroupDescLevelTitle,
							Required:            true,
							Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
						},
						"color": schema.StringAttribute{
							Description:         scorecardGroupDescLevelColor,
							MarkdownDescription: scorecardGroupDescLevelColor,
							Required:            true,
							Validators: []validator.String{stringvalidator.OneOf(
								"blue", "turquoise", "orange", "purple", "pink", "yellow", "green", "red", "gold", "silver",
								"paleBlue", "darkGray", "lightGray", "bronze", "lime", "olive", "brown")},
						},
					},
				},
			},
			"blueprints": schema.SetAttribute{
				Description:         scorecardGroupDescBlueprints,
				MarkdownDescription: scorecardGroupDescBlueprints,
				Optional:            true,
				ElementType:         types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.NoNullValues(),
					setvalidator.ValueStringsAre(scorecardGroupIdentifierValidators()...),
				},
			},
			"rules": schema.SetNestedAttribute{
				Description:         scorecardGroupDescRules,
				MarkdownDescription: scorecardGroupDescRules,
				Optional:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: scorecardGroupRuleResourceAttributes()},
			},
			"filters": schema.MapNestedAttribute{
				Description:         scorecardGroupDescFilters,
				MarkdownDescription: scorecardGroupDescFilters,
				Optional:            true,
				NestedObject:        schema.NestedAttributeObject{Attributes: scorecardGroupQueryResourceAttributes()},
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
					mapvalidator.KeysAre(scorecardGroupIdentifierValidators()...),
					mapvalidator.AlsoRequires(path.MatchRoot("blueprints")),
				},
			},
			"scorecards": schema.MapNestedAttribute{
				Description:         scorecardGroupDescScorecards,
				MarkdownDescription: scorecardGroupDescScorecards,
				Optional:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"filter": schema.SingleNestedAttribute{
							Description:         scorecardGroupDescMemberFilter,
							MarkdownDescription: scorecardGroupDescMemberFilter,
							Optional:            true,
							Attributes:          scorecardGroupQueryResourceAttributes(),
						},
						"rules": schema.SetNestedAttribute{
							Description:         scorecardGroupDescMemberRules,
							MarkdownDescription: scorecardGroupDescMemberRules,
							Required:            true,
							NestedObject:        schema.NestedAttributeObject{Attributes: scorecardGroupRuleResourceAttributes()},
						},
					},
				},
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					mapvalidator.NoNullValues(),
					mapvalidator.KeysAre(scorecardGroupIdentifierValidators()...),
				},
			},
			"group_properties": schema.StringAttribute{
				Description:         scorecardGroupDescGroupProperties,
				MarkdownDescription: scorecardGroupDescGroupProperties,
				Optional:            true,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{scorecardGroupJSONMapValidator{}},
			},
			"scorecard_properties": schema.StringAttribute{
				Description:         scorecardGroupDescScorecardProperties,
				MarkdownDescription: scorecardGroupDescScorecardProperties,
				Optional:            true,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{scorecardGroupJSONMapValidator{}},
			},
			"group_relations": schema.StringAttribute{
				Description:         scorecardGroupDescGroupRelations,
				MarkdownDescription: scorecardGroupDescGroupRelations,
				Optional:            true,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{scorecardGroupJSONMapValidator{Relations: true}},
			},
			"scorecard_relations": schema.StringAttribute{
				Description:         scorecardGroupDescScorecardRelations,
				MarkdownDescription: scorecardGroupDescScorecardRelations,
				Optional:            true,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators:          []validator.String{scorecardGroupJSONMapValidator{Relations: true, Forbidden: "group"}},
			},
			"convert_from_scorecard": schema.StringAttribute{
				Description:         scorecardGroupDescConvert,
				MarkdownDescription: scorecardGroupDescConvert,
				Optional:            true,
				Validators:          scorecardGroupIdentifierValidators(),
			},
			"created_at": schema.StringAttribute{
				Description:         scorecardGroupDescCreatedAt,
				MarkdownDescription: scorecardGroupDescCreatedAt,
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_by": schema.StringAttribute{
				Description:         scorecardGroupDescCreatedBy,
				MarkdownDescription: scorecardGroupDescCreatedBy,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				Description:         scorecardGroupDescUpdatedAt,
				MarkdownDescription: scorecardGroupDescUpdatedAt,
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
			},
			"updated_by": schema.StringAttribute{
				Description:         scorecardGroupDescUpdatedBy,
				MarkdownDescription: scorecardGroupDescUpdatedBy,
				Computed:            true,
			},
		},
	}
}

func scorecardGroupIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Version: 0,
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				Description:       "Identifier of the scorecard group.",
				RequiredForImport: true,
			},
		},
	}
}

func scorecardGroupQueryDataSourceAttributes() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"combinator": dschema.StringAttribute{
			Description:         scorecardGroupDescCombinator,
			MarkdownDescription: scorecardGroupDescCombinator,
			Computed:            true,
		},
		"conditions": dschema.ListAttribute{
			Description:         scorecardGroupDescConditions,
			MarkdownDescription: scorecardGroupDescConditions,
			Computed:            true,
			ElementType:         jsontypes.NormalizedType{},
		},
	}
}

func scorecardGroupRuleDataSourceAttributes() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"identifier": dschema.StringAttribute{
			Description:         scorecardGroupDescRuleIdentifier,
			MarkdownDescription: scorecardGroupDescRuleIdentifier,
			Computed:            true,
		},
		"title": dschema.StringAttribute{
			Description:         scorecardGroupDescRuleTitle,
			MarkdownDescription: scorecardGroupDescRuleTitle,
			Computed:            true,
		},
		"description": dschema.StringAttribute{
			Description:         scorecardGroupDescRuleText,
			MarkdownDescription: scorecardGroupDescRuleText,
			Computed:            true,
		},
		"level": dschema.StringAttribute{
			Description:         scorecardGroupDescRuleLevel,
			MarkdownDescription: scorecardGroupDescRuleLevel,
			Computed:            true,
		},
		"query": dschema.SingleNestedAttribute{
			Description:         scorecardGroupDescRuleQuery,
			MarkdownDescription: scorecardGroupDescRuleQuery,
			Computed:            true,
			Attributes:          scorecardGroupQueryDataSourceAttributes(),
		},
		"properties": dschema.StringAttribute{
			Description:         scorecardGroupDescDSRuleProperties,
			MarkdownDescription: scorecardGroupDescDSRuleProperties,
			Computed:            true,
			CustomType:          jsontypes.NormalizedType{},
		},
		"relations": dschema.StringAttribute{
			Description:         scorecardGroupDescDSRuleRelations,
			MarkdownDescription: scorecardGroupDescDSRuleRelations,
			Computed:            true,
			CustomType:          jsontypes.NormalizedType{},
		},
	}
}

func scorecardGroupDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		Description:         scorecardGroupDataSourceDescription,
		MarkdownDescription: scorecardGroupDataSourceDescription,
		Attributes: map[string]dschema.Attribute{
			"identifier": dschema.StringAttribute{
				Description:         scorecardGroupDescDSIdentifier,
				MarkdownDescription: scorecardGroupDescDSIdentifier,
				Required:            true,
				Validators:          scorecardGroupIdentifierValidators(),
			},
			"title": dschema.StringAttribute{
				Description:         scorecardGroupDescTitle,
				MarkdownDescription: scorecardGroupDescTitle,
				Computed:            true,
			},
			"levels": dschema.ListNestedAttribute{
				Description:         scorecardGroupDescLevels,
				MarkdownDescription: scorecardGroupDescLevels,
				Computed:            true,
				NestedObject: dschema.NestedAttributeObject{
					Attributes: map[string]dschema.Attribute{
						"title": dschema.StringAttribute{
							Description:         scorecardGroupDescLevelTitle,
							MarkdownDescription: scorecardGroupDescLevelTitle,
							Computed:            true,
						},
						"color": dschema.StringAttribute{
							Description:         scorecardGroupDescLevelColor,
							MarkdownDescription: scorecardGroupDescLevelColor,
							Computed:            true,
						},
					},
				},
			},
			"blueprints": dschema.SetAttribute{
				Description:         scorecardGroupDescBlueprints,
				MarkdownDescription: scorecardGroupDescBlueprints,
				Computed:            true,
				ElementType:         types.StringType,
			},
			"rules": dschema.SetNestedAttribute{
				Description:         scorecardGroupDescRules,
				MarkdownDescription: scorecardGroupDescRules,
				Computed:            true,
				NestedObject:        dschema.NestedAttributeObject{Attributes: scorecardGroupRuleDataSourceAttributes()},
			},
			"filters": dschema.MapNestedAttribute{
				Description:         scorecardGroupDescFilters,
				MarkdownDescription: scorecardGroupDescFilters,
				Computed:            true,
				NestedObject:        dschema.NestedAttributeObject{Attributes: scorecardGroupQueryDataSourceAttributes()},
			},
			"scorecards": dschema.MapNestedAttribute{
				Description:         scorecardGroupDescScorecards,
				MarkdownDescription: scorecardGroupDescScorecards,
				Computed:            true,
				NestedObject: dschema.NestedAttributeObject{
					Attributes: map[string]dschema.Attribute{
						"filter": dschema.SingleNestedAttribute{
							Description:         scorecardGroupDescMemberFilter,
							MarkdownDescription: scorecardGroupDescMemberFilter,
							Computed:            true,
							Attributes:          scorecardGroupQueryDataSourceAttributes(),
						},
						"rules": dschema.SetNestedAttribute{
							Description:         scorecardGroupDescMemberRules,
							MarkdownDescription: scorecardGroupDescMemberRules,
							Computed:            true,
							NestedObject:        dschema.NestedAttributeObject{Attributes: scorecardGroupRuleDataSourceAttributes()},
						},
					},
				},
			},
			"group_properties": dschema.StringAttribute{
				Description:         scorecardGroupDescDSGroupProperties,
				MarkdownDescription: scorecardGroupDescDSGroupProperties,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"scorecard_properties": dschema.StringAttribute{
				Description:         scorecardGroupDescDSScorecardProperties,
				MarkdownDescription: scorecardGroupDescDSScorecardProperties,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"group_relations": dschema.StringAttribute{
				Description:         scorecardGroupDescDSGroupRelations,
				MarkdownDescription: scorecardGroupDescDSGroupRelations,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"scorecard_relations": dschema.StringAttribute{
				Description:         scorecardGroupDescDSScorecardRelations,
				MarkdownDescription: scorecardGroupDescDSScorecardRelations,
				Computed:            true,
				CustomType:          jsontypes.NormalizedType{},
			},
			"created_at": dschema.StringAttribute{
				Description:         scorecardGroupDescCreatedAt,
				MarkdownDescription: scorecardGroupDescCreatedAt,
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
			},
			"created_by": dschema.StringAttribute{
				Description:         scorecardGroupDescCreatedBy,
				MarkdownDescription: scorecardGroupDescCreatedBy,
				Computed:            true,
			},
			"updated_at": dschema.StringAttribute{
				Description:         scorecardGroupDescUpdatedAt,
				MarkdownDescription: scorecardGroupDescUpdatedAt,
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
			},
			"updated_by": dschema.StringAttribute{
				Description:         scorecardGroupDescUpdatedBy,
				MarkdownDescription: scorecardGroupDescUpdatedBy,
				Computed:            true,
			},
		},
	}
}
