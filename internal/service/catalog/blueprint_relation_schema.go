// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// Blueprint identifier grammar (port-api section 7): letters, digits and `@_.+:\/-`, 1 to 100 characters. The
// `.` and `..` exclusion is a lookahead in Port's pattern, which Go cannot express, so NoneOf covers it.
var (
	blueprintRelationBlueprintPattern  = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/-]+$`)
	blueprintRelationIdentifierPattern = regexp.MustCompile(`^[A-Za-z0-9@_=\-]+$`)
)

const blueprintRelationBlueprintDescription = "Identifier of the blueprint that holds the relation."

const blueprintRelationIdentifierDescription = "Identifier of the relation, the key under `relations` of the blueprint."

const blueprintRelationBlueprintAttrDesc = "Identifier of the blueprint that holds the relation. Changing this replaces the relation. " +
	"Must be 1 to 100 characters from letters, digits, and `@_.+:\\/-`, and must not be `.` or `..`."

const blueprintRelationIdentifierAttrDesc = "Identifier of the relation, the key under `relations` of the blueprint. Changing this replaces the relation. " +
	"Must be 1 to 100 characters from letters, digits, and `@_=-`."

const blueprintRelationTargetAttrDesc = "Identifier of the blueprint the relation points to. The blueprint must exist when the relation is written. " +
	"Must be 1 to 100 characters from letters, digits, and `@_.+:\\/-`, and must not be `.` or `..`."

const blueprintRelationTitleAttrDesc = "Title of the relation shown in the Port UI. Must be 1 to 100 characters. " +
	"Removing it from configuration leaves the existing title in place."

const blueprintRelationDescriptionAttrDesc = "Description of the relation. Must be non-empty. " +
	"Removing it from configuration leaves the existing description in place."

const blueprintRelationManyAttrDesc = "Whether to allow the relation to point to several target entities. Default value: `false`. " +
	"Cannot be `true` when `required` is `true`."

const blueprintRelationRequiredAttrDesc = "Whether to require every entity of the blueprint to set the relation. Default value: `false`. " +
	"Cannot be `true` when `many` is `true`. " +
	"Port rejects a required relation whose target already has a required relation back, " +
	"so at most one direction of a circular pair can be required; this fails at apply."

const blueprintRelationForceAttrDesc = "Whether to take over a relation key that already exists on the blueprint. " +
	"Without it, Create fails when the key exists. Port never returns it, and a change alone sends no request. " +
	"Default value: `false`."

const blueprintRelationDataBlueprintAttrDesc = "Identifier of the blueprint that holds the relation. " +
	"Must be 1 to 100 characters from letters, digits, and `@_.+:\\/-`, and must not be `.` or `..`."

const blueprintRelationDataIdentifierAttrDesc = "Identifier of the relation, the key under `relations` of the blueprint. " +
	"Must be 1 to 100 characters from letters, digits, and `@_=-`."

func blueprintRelationResourceSchema() schema.Schema {
	return schema.Schema{
		Description: "Manages one relation of a Port blueprint, written with a PATCH of that relation key only.",
		MarkdownDescription: "Manages one relation of a Port blueprint, written with a PATCH of that relation key only. " +
			"Use it to break a creation cycle between blueprints that point at each other.",
		Version: 0,
		Attributes: map[string]schema.Attribute{
			"blueprint": schema.StringAttribute{
				Description:         blueprintRelationBlueprintAttrDesc,
				MarkdownDescription: blueprintRelationBlueprintAttrDesc,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(blueprintRelationBlueprintPattern, "must contain only letters, digits, and @_.+:\\/-"),
					stringvalidator.NoneOf(".", ".."),
				},
			},
			"description": schema.StringAttribute{
				Description:         blueprintRelationDescriptionAttrDesc,
				MarkdownDescription: blueprintRelationDescriptionAttrDesc,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"force": schema.BoolAttribute{
				Description:         blueprintRelationForceAttrDesc,
				MarkdownDescription: blueprintRelationForceAttrDesc,
				Optional:            true,
			},
			"identifier": schema.StringAttribute{
				Description:         blueprintRelationIdentifierAttrDesc,
				MarkdownDescription: blueprintRelationIdentifierAttrDesc,
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(blueprintRelationIdentifierPattern, "must contain only letters, digits, and @_=-"),
				},
			},
			"many": schema.BoolAttribute{
				Description:         blueprintRelationManyAttrDesc,
				MarkdownDescription: blueprintRelationManyAttrDesc,
				Optional:            true,
				Computed:            true,
			},
			"required": schema.BoolAttribute{
				Description:         blueprintRelationRequiredAttrDesc,
				MarkdownDescription: blueprintRelationRequiredAttrDesc,
				Optional:            true,
				Computed:            true,
			},
			"target": schema.StringAttribute{
				Description:         blueprintRelationTargetAttrDesc,
				MarkdownDescription: blueprintRelationTargetAttrDesc,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(blueprintRelationBlueprintPattern, "must contain only letters, digits, and @_.+:\\/-"),
					stringvalidator.NoneOf(".", ".."),
				},
			},
			"title": schema.StringAttribute{
				Description:         blueprintRelationTitleAttrDesc,
				MarkdownDescription: blueprintRelationTitleAttrDesc,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
		},
	}
}

func blueprintRelationDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		Description: "Provides details about one relation of a Port blueprint. The read fails when the blueprint or the relation does not exist.",
		MarkdownDescription: "Provides details about one relation of a Port blueprint, looked up by the blueprint and the relation identifier. " +
			"The read fails when the blueprint or the relation does not exist.",
		Attributes: map[string]dschema.Attribute{
			"blueprint": dschema.StringAttribute{
				Description:         blueprintRelationDataBlueprintAttrDesc,
				MarkdownDescription: blueprintRelationDataBlueprintAttrDesc,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(blueprintRelationBlueprintPattern, "must contain only letters, digits, and @_.+:\\/-"),
					stringvalidator.NoneOf(".", ".."),
				},
			},
			"description": dschema.StringAttribute{
				Description:         "Description of the relation.",
				MarkdownDescription: "Description of the relation.",
				Computed:            true,
			},
			"identifier": dschema.StringAttribute{
				Description:         blueprintRelationDataIdentifierAttrDesc,
				MarkdownDescription: blueprintRelationDataIdentifierAttrDesc,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(blueprintRelationIdentifierPattern, "must contain only letters, digits, and @_=-"),
				},
			},
			"many": dschema.BoolAttribute{
				Description:         "Whether the relation can point to several target entities.",
				MarkdownDescription: "Whether the relation can point to several target entities.",
				Computed:            true,
			},
			"required": dschema.BoolAttribute{
				Description:         "Whether every entity of the blueprint must set the relation.",
				MarkdownDescription: "Whether every entity of the blueprint must set the relation.",
				Computed:            true,
			},
			"target": dschema.StringAttribute{
				Description:         "Identifier of the blueprint the relation points to.",
				MarkdownDescription: "Identifier of the blueprint the relation points to.",
				Computed:            true,
			},
			"title": dschema.StringAttribute{
				Description:         "Title of the relation shown in the Port UI.",
				MarkdownDescription: "Title of the relation shown in the Port UI.",
				Computed:            true,
			},
		},
	}
}

func blueprintRelationIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"blueprint": identityschema.StringAttribute{
				Description:       blueprintRelationBlueprintDescription,
				RequiredForImport: true,
			},
			"identifier": identityschema.StringAttribute{
				Description:       blueprintRelationIdentifierDescription,
				RequiredForImport: true,
			},
		},
	}
}
