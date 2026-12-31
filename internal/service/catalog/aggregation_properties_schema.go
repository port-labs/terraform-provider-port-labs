// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/boolvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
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

	"github.com/port-experimental/port_labs_tf_provider/internal/validate"
)

// Attribute descriptions. The rules that validators enforce are stated in the descriptions.
const aggregationPropertiesBlueprintRule = "Must be 1 to 100 characters from letters, digits, and `@_.+:\\/-`, and must not be `.` or `..`."

const aggregationPropertiesBlueprintDesc = "Identifier of the existing blueprint whose aggregation properties this resource manages. " +
	"Changing it replaces the resource. " + aggregationPropertiesBlueprintRule

const aggregationPropertiesForceDesc = "Whether to take over an aggregation property key that already exists on the blueprint and is not managed here. " +
	"Without it, Create fails when a key in `properties` already exists. Port never returns it, so it is null after import, " +
	"and a change to it alone sends no request."

const aggregationPropertiesPropertiesDesc = "Aggregation properties to manage, by key. Must hold at least one key; a key must be 1 to 100 characters " +
	"from letters, digits, and `@_=-`. Only the keys named here are written and removed; every other key of the blueprint is left alone."

const aggregationPropertiesTitleDesc = "Title of the aggregation property shown in the Port UI. Must be 1 to 100 characters."

const aggregationPropertiesIconDesc = "Icon of the aggregation property. Must be non-empty. Removing it from the configuration removes it from Port."

const aggregationPropertiesDescriptionDesc = "Description of the aggregation property. Must be non-empty. Removing it from the configuration removes it from Port."

const aggregationPropertiesTargetDesc = "Identifier of the blueprint whose entities are aggregated. It must be related to the blueprint that holds the " +
	"aggregation property; Port checks this when the property is written. " + aggregationPropertiesBlueprintRule

const aggregationPropertiesQueryDesc = "JSON object, as a string, that filters the target entities before they are aggregated, in the Port query format " +
	"(`combinator` and `rules`). Must be a JSON object: arrays, scalars and null are rejected. Key order and whitespace do not matter. " +
	"Removing it from the configuration removes it from Port."

const aggregationPropertiesPathFilterDesc = "Filter that follows a relation path from the target blueprint to the source blueprint. When set it must hold exactly one entry: " +
	"Port accepts at most one, and an empty list is rejected. Removing it from the configuration removes it from Port."

const aggregationPropertiesPathDesc = "Relation identifiers to follow, in order. Must hold at least one element, and no element may be empty."

const aggregationPropertiesFromBlueprintDesc = "Blueprint the path starts from. " + aggregationPropertiesBlueprintRule

const aggregationPropertiesMethodDesc = "How the property is calculated. Set exactly one of the five method attributes below."

const aggregationPropertiesCountEntitiesDesc = "Whether to count the target entities. Selects the method by being `true`; `false` is rejected."

const aggregationPropertiesCountDistinctDesc = "Count the distinct values of a property of the target entities."

const aggregationPropertiesAverageEntitiesDesc = "Average the number of target entities over time."

const aggregationPropertiesAverageByPropertyDesc = "Average a number property of the target entities over time."

const aggregationPropertiesAggregateByPropertyDesc = "Sum, minimum, maximum or median of a number property of the target entities."

const aggregationPropertiesPropertyDesc = "Identifier of the property of the target blueprint to calculate from. Must be non-empty."

const aggregationPropertiesAverageOfDesc = "Time unit to average over. Must be one of `hour`, `day`, `week`, `month` or `total`."

const aggregationPropertiesMeasureTimeByDesc = "Date property of the target entities that places each one in time, for example `$createdAt`. Must be non-empty. " +
	"When it is not set, Port chooses one and it is read back. Removing it from the configuration keeps the value Port stores."

const aggregationPropertiesFuncDesc = "Calculation to run. Must be one of `sum`, `min`, `max` or `median`."

const aggregationPropertiesIdentityDesc = "Identifier of the blueprint whose aggregation properties are managed."

const aggregationPropertiesDataBlueprintDesc = "Identifier of the blueprint to read the aggregation properties of. " + aggregationPropertiesBlueprintRule

// aggregationPropertiesPathFilterType is the element type of path_filter.
func aggregationPropertiesPathFilterType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"path":           types.ListType{ElemType: types.StringType},
		"from_blueprint": types.StringType,
	}}
}

// aggregationPropertiesMethodType is the type of method.
func aggregationPropertiesMethodType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"count_entities":        types.BoolType,
		"count_distinct":        aggregationPropertiesCountDistinctType(),
		"average_entities":      aggregationPropertiesAverageEntitiesType(),
		"average_by_property":   aggregationPropertiesAverageByPropertyType(),
		"aggregate_by_property": aggregationPropertiesAggregateByPropertyType(),
	}}
}

func aggregationPropertiesCountDistinctType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{"property": types.StringType}}
}

func aggregationPropertiesAverageEntitiesType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{"average_of": types.StringType, "measure_time_by": types.StringType}}
}

func aggregationPropertiesAverageByPropertyType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"property": types.StringType, "average_of": types.StringType, "measure_time_by": types.StringType,
	}}
}

func aggregationPropertiesAggregateByPropertyType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{"func": types.StringType, "property": types.StringType}}
}

// aggregationPropertiesPropertyType is the element type of properties, shared by the resource and the data
// source.
func aggregationPropertiesPropertyType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"title":       types.StringType,
		"icon":        types.StringType,
		"description": types.StringType,
		"target":      types.StringType,
		"query":       jsontypes.NormalizedType{},
		"path_filter": types.ListType{ElemType: aggregationPropertiesPathFilterType()},
		"method":      aggregationPropertiesMethodType(),
	}}
}

func aggregationPropertiesVariantSiblings(self string) []path.Expression {
	var out []path.Expression
	for _, name := range []string{"count_entities", "count_distinct", "average_entities", "average_by_property", "aggregate_by_property"} {
		if name != self {
			out = append(out, path.MatchRelative().AtParent().AtName(name))
		}
	}
	return out
}

func aggregationPropertiesResourceSchema() schema.Schema {
	return schema.Schema{
		Description: "Manages aggregation properties of an existing Port blueprint, written with a PATCH of the configured keys only.",
		MarkdownDescription: "Manages aggregation properties of an existing Port blueprint, written with a PATCH of the configured keys only. " +
			"Use it when the target blueprint of an aggregation is created after, or depends on, the blueprint that holds it.",
		Version: 0,
		Attributes: map[string]schema.Attribute{
			"blueprint": schema.StringAttribute{
				Description:         aggregationPropertiesBlueprintDesc,
				MarkdownDescription: aggregationPropertiesBlueprintDesc,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{validate.AggregationPropertiesBlueprintIdentifier{}},
			},
			"force": schema.BoolAttribute{
				Description:         aggregationPropertiesForceDesc,
				MarkdownDescription: aggregationPropertiesForceDesc,
				Optional:            true,
			},
			"properties": schema.MapNestedAttribute{
				Description:         aggregationPropertiesPropertiesDesc,
				MarkdownDescription: aggregationPropertiesPropertiesDesc,
				Required:            true,
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					mapvalidator.KeysAre(validate.AggregationPropertiesKey{}),
				},
				NestedObject: schema.NestedAttributeObject{Attributes: aggregationPropertiesResourcePropertyAttributes()},
			},
		},
	}
}

func aggregationPropertiesResourcePropertyAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"title": schema.StringAttribute{
			Description:         aggregationPropertiesTitleDesc,
			MarkdownDescription: aggregationPropertiesTitleDesc,
			Required:            true,
			Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 100)},
		},
		"icon": schema.StringAttribute{
			Description:         aggregationPropertiesIconDesc,
			MarkdownDescription: aggregationPropertiesIconDesc,
			Optional:            true,
			Validators:          []validator.String{stringvalidator.UTF8LengthAtLeast(1)},
		},
		"description": schema.StringAttribute{
			Description:         aggregationPropertiesDescriptionDesc,
			MarkdownDescription: aggregationPropertiesDescriptionDesc,
			Optional:            true,
			Validators:          []validator.String{stringvalidator.UTF8LengthAtLeast(1)},
		},
		"target": schema.StringAttribute{
			Description:         aggregationPropertiesTargetDesc,
			MarkdownDescription: aggregationPropertiesTargetDesc,
			Required:            true,
			Validators:          []validator.String{validate.AggregationPropertiesBlueprintIdentifier{}},
		},
		"query": schema.StringAttribute{
			Description:         aggregationPropertiesQueryDesc,
			MarkdownDescription: aggregationPropertiesQueryDesc,
			Optional:            true,
			CustomType:          jsontypes.NormalizedType{},
			Validators:          []validator.String{validate.AggregationPropertiesJSONObject{}},
		},
		"path_filter": schema.ListNestedAttribute{
			Description:         aggregationPropertiesPathFilterDesc,
			MarkdownDescription: aggregationPropertiesPathFilterDesc,
			Optional:            true,
			Validators:          []validator.List{listvalidator.SizeBetween(1, 1)},
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"path": schema.ListAttribute{
					Description:         aggregationPropertiesPathDesc,
					MarkdownDescription: aggregationPropertiesPathDesc,
					ElementType:         types.StringType,
					Required:            true,
					Validators: []validator.List{
						listvalidator.SizeAtLeast(1),
						listvalidator.ValueStringsAre(stringvalidator.UTF8LengthAtLeast(1)),
					},
				},
				"from_blueprint": schema.StringAttribute{
					Description:         aggregationPropertiesFromBlueprintDesc,
					MarkdownDescription: aggregationPropertiesFromBlueprintDesc,
					Optional:            true,
					Validators:          []validator.String{validate.AggregationPropertiesBlueprintIdentifier{}},
				},
			}},
		},
		"method": schema.SingleNestedAttribute{
			Description:         aggregationPropertiesMethodDesc,
			MarkdownDescription: aggregationPropertiesMethodDesc,
			Required:            true,
			Attributes: map[string]schema.Attribute{
				"count_entities": schema.BoolAttribute{
					Description:         aggregationPropertiesCountEntitiesDesc,
					MarkdownDescription: aggregationPropertiesCountEntitiesDesc,
					Optional:            true,
					Validators: []validator.Bool{
						validate.AggregationPropertiesTrue{},
						boolvalidator.ExactlyOneOf(aggregationPropertiesVariantSiblings("count_entities")...),
					},
				},
				"count_distinct": schema.SingleNestedAttribute{
					Description:         aggregationPropertiesCountDistinctDesc,
					MarkdownDescription: aggregationPropertiesCountDistinctDesc,
					Optional:            true,
					Validators:          []validator.Object{objectvalidator.ExactlyOneOf(aggregationPropertiesVariantSiblings("count_distinct")...)},
					Attributes: map[string]schema.Attribute{
						"property": aggregationPropertiesRequiredProperty(),
					},
				},
				"average_entities": schema.SingleNestedAttribute{
					Description:         aggregationPropertiesAverageEntitiesDesc,
					MarkdownDescription: aggregationPropertiesAverageEntitiesDesc,
					Optional:            true,
					Validators:          []validator.Object{objectvalidator.ExactlyOneOf(aggregationPropertiesVariantSiblings("average_entities")...)},
					Attributes: map[string]schema.Attribute{
						"average_of":      aggregationPropertiesRequiredAverageOf(),
						"measure_time_by": aggregationPropertiesMeasureTimeBy(),
					},
				},
				"average_by_property": schema.SingleNestedAttribute{
					Description:         aggregationPropertiesAverageByPropertyDesc,
					MarkdownDescription: aggregationPropertiesAverageByPropertyDesc,
					Optional:            true,
					Validators:          []validator.Object{objectvalidator.ExactlyOneOf(aggregationPropertiesVariantSiblings("average_by_property")...)},
					Attributes: map[string]schema.Attribute{
						"property":        aggregationPropertiesRequiredProperty(),
						"average_of":      aggregationPropertiesRequiredAverageOf(),
						"measure_time_by": aggregationPropertiesMeasureTimeBy(),
					},
				},
				"aggregate_by_property": schema.SingleNestedAttribute{
					Description:         aggregationPropertiesAggregateByPropertyDesc,
					MarkdownDescription: aggregationPropertiesAggregateByPropertyDesc,
					Optional:            true,
					Validators:          []validator.Object{objectvalidator.ExactlyOneOf(aggregationPropertiesVariantSiblings("aggregate_by_property")...)},
					Attributes: map[string]schema.Attribute{
						"func": schema.StringAttribute{
							Description:         aggregationPropertiesFuncDesc,
							MarkdownDescription: aggregationPropertiesFuncDesc,
							Required:            true,
							Validators:          []validator.String{stringvalidator.OneOf("sum", "min", "max", "median")},
						},
						"property": aggregationPropertiesRequiredProperty(),
					},
				},
			},
		},
	}
}

func aggregationPropertiesRequiredProperty() schema.StringAttribute {
	return schema.StringAttribute{
		Description:         aggregationPropertiesPropertyDesc,
		MarkdownDescription: aggregationPropertiesPropertyDesc,
		Required:            true,
		Validators:          []validator.String{stringvalidator.UTF8LengthAtLeast(1)},
	}
}

func aggregationPropertiesRequiredAverageOf() schema.StringAttribute {
	return schema.StringAttribute{
		Description:         aggregationPropertiesAverageOfDesc,
		MarkdownDescription: aggregationPropertiesAverageOfDesc,
		Required:            true,
		Validators:          []validator.String{stringvalidator.OneOf("hour", "day", "week", "month", "total")},
	}
}

// aggregationPropertiesMeasureTimeBy is Optional and Computed with no provider default and no plan modifier:
// Port chooses a value when it is omitted and can change it. ModifyPlan keeps it for keys that do
// not change.
func aggregationPropertiesMeasureTimeBy() schema.StringAttribute {
	return schema.StringAttribute{
		Description:         aggregationPropertiesMeasureTimeByDesc,
		MarkdownDescription: aggregationPropertiesMeasureTimeByDesc,
		Optional:            true,
		Computed:            true,
		Validators:          []validator.String{stringvalidator.UTF8LengthAtLeast(1)},
	}
}

func aggregationPropertiesIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"blueprint": identityschema.StringAttribute{
				Description:       aggregationPropertiesIdentityDesc,
				RequiredForImport: true,
			},
		},
	}
}

const aggregationPropertiesDataPropertiesDesc = "Every aggregation property of the blueprint, by key, including keys written by other tools."
const aggregationPropertiesDataTitleDesc = "Title of the aggregation property."
const aggregationPropertiesDataIconDesc = "Icon of the aggregation property."
const aggregationPropertiesDataDescriptionDesc = "Description of the aggregation property."
const aggregationPropertiesDataTargetDesc = "Identifier of the blueprint whose entities are aggregated."
const aggregationPropertiesDataQueryDesc = "JSON object, as a string, that filters the target entities."
const aggregationPropertiesDataPathFilterDesc = "Relation path filter, with at most one entry."
const aggregationPropertiesDataPathDesc = "Relation identifiers followed, in order."
const aggregationPropertiesDataFromDesc = "Blueprint the path starts from."
const aggregationPropertiesDataMethodDesc = "How the property is calculated. Exactly one method attribute is set."
const aggregationPropertiesDataCountDesc = "Whether the property counts the target entities."
const aggregationPropertiesDataDistinctDesc = "Set when the property counts the distinct values of a property."
const aggregationPropertiesDataAvgEntDesc = "Set when the property averages the number of target entities over time."
const aggregationPropertiesDataAvgPropDesc = "Set when the property averages a number property over time."
const aggregationPropertiesDataAggDesc = "Set when the property sums, or takes the minimum, maximum or median of, a number property."
const aggregationPropertiesDataPropertyDesc = "Identifier of the property of the target blueprint the calculation reads."
const aggregationPropertiesDataAverageOfDesc = "Time unit averaged over."
const aggregationPropertiesDataMeasureDesc = "Date property of the target entities that places each one in time."
const aggregationPropertiesDataFuncDesc = "Calculation run: `sum`, `min`, `max` or `median`."

func aggregationPropertiesComputedString(desc string) dschema.StringAttribute {
	return dschema.StringAttribute{Description: desc, MarkdownDescription: desc, Computed: true}
}

func aggregationPropertiesDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		Description: "Provides details about the aggregation properties of one Port blueprint. The read fails when the blueprint does not exist or has no aggregation properties.",
		MarkdownDescription: "Provides details about the aggregation properties of one Port blueprint, looked up by the blueprint identifier. " +
			"The read fails when the blueprint does not exist or has no aggregation properties.",
		Attributes: map[string]dschema.Attribute{
			"blueprint": dschema.StringAttribute{
				Description:         aggregationPropertiesDataBlueprintDesc,
				MarkdownDescription: aggregationPropertiesDataBlueprintDesc,
				Required:            true,
				Validators:          []validator.String{validate.AggregationPropertiesBlueprintIdentifier{}},
			},
			"properties": dschema.MapNestedAttribute{
				Description:         aggregationPropertiesDataPropertiesDesc,
				MarkdownDescription: aggregationPropertiesDataPropertiesDesc,
				Computed:            true,
				NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
					"title":       aggregationPropertiesComputedString(aggregationPropertiesDataTitleDesc),
					"icon":        aggregationPropertiesComputedString(aggregationPropertiesDataIconDesc),
					"description": aggregationPropertiesComputedString(aggregationPropertiesDataDescriptionDesc),
					"target":      aggregationPropertiesComputedString(aggregationPropertiesDataTargetDesc),
					"query": dschema.StringAttribute{
						Description:         aggregationPropertiesDataQueryDesc,
						MarkdownDescription: aggregationPropertiesDataQueryDesc,
						Computed:            true,
						CustomType:          jsontypes.NormalizedType{},
					},
					"path_filter": dschema.ListNestedAttribute{
						Description:         aggregationPropertiesDataPathFilterDesc,
						MarkdownDescription: aggregationPropertiesDataPathFilterDesc,
						Computed:            true,
						NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
							"path": dschema.ListAttribute{
								Description:         aggregationPropertiesDataPathDesc,
								MarkdownDescription: aggregationPropertiesDataPathDesc,
								ElementType:         types.StringType,
								Computed:            true,
							},
							"from_blueprint": aggregationPropertiesComputedString(aggregationPropertiesDataFromDesc),
						}},
					},
					"method": dschema.SingleNestedAttribute{
						Description:         aggregationPropertiesDataMethodDesc,
						MarkdownDescription: aggregationPropertiesDataMethodDesc,
						Computed:            true,
						Attributes: map[string]dschema.Attribute{
							"count_entities": dschema.BoolAttribute{
								Description:         aggregationPropertiesDataCountDesc,
								MarkdownDescription: aggregationPropertiesDataCountDesc,
								Computed:            true,
							},
							"count_distinct": dschema.SingleNestedAttribute{
								Description:         aggregationPropertiesDataDistinctDesc,
								MarkdownDescription: aggregationPropertiesDataDistinctDesc,
								Computed:            true,
								Attributes: map[string]dschema.Attribute{
									"property": aggregationPropertiesComputedString(aggregationPropertiesDataPropertyDesc),
								},
							},
							"average_entities": dschema.SingleNestedAttribute{
								Description:         aggregationPropertiesDataAvgEntDesc,
								MarkdownDescription: aggregationPropertiesDataAvgEntDesc,
								Computed:            true,
								Attributes: map[string]dschema.Attribute{
									"average_of":      aggregationPropertiesComputedString(aggregationPropertiesDataAverageOfDesc),
									"measure_time_by": aggregationPropertiesComputedString(aggregationPropertiesDataMeasureDesc),
								},
							},
							"average_by_property": dschema.SingleNestedAttribute{
								Description:         aggregationPropertiesDataAvgPropDesc,
								MarkdownDescription: aggregationPropertiesDataAvgPropDesc,
								Computed:            true,
								Attributes: map[string]dschema.Attribute{
									"property":        aggregationPropertiesComputedString(aggregationPropertiesDataPropertyDesc),
									"average_of":      aggregationPropertiesComputedString(aggregationPropertiesDataAverageOfDesc),
									"measure_time_by": aggregationPropertiesComputedString(aggregationPropertiesDataMeasureDesc),
								},
							},
							"aggregate_by_property": dschema.SingleNestedAttribute{
								Description:         aggregationPropertiesDataAggDesc,
								MarkdownDescription: aggregationPropertiesDataAggDesc,
								Computed:            true,
								Attributes: map[string]dschema.Attribute{
									"func":     aggregationPropertiesComputedString(aggregationPropertiesDataFuncDesc),
									"property": aggregationPropertiesComputedString(aggregationPropertiesDataPropertyDesc),
								},
							},
						},
					},
				}},
			},
		},
	}
}
