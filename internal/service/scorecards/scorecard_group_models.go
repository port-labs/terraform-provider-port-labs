// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// scorecardGroupPrivateImportKey is the private state key ImportState writes. The next Read stores every key Port
// returns, then clears it.
const scorecardGroupPrivateImportKey = "scorecard_group_import"

// The names of the four custom maps in the request body.
const (
	scorecardGroupMapGroupProperties     = "groupProperties"
	scorecardGroupMapScorecardProperties = "scorecardProperties"
	scorecardGroupMapGroupRelations      = "groupRelations"
	scorecardGroupMapScorecardRelations  = "scorecardRelations"
)

// scorecardGroupModel is the state of the port_scorecard_group resource.
type scorecardGroupModel struct {
	Identifier           types.String         `tfsdk:"identifier"`
	Title                types.String         `tfsdk:"title"`
	Levels               types.List           `tfsdk:"levels"`
	Blueprints           types.Set            `tfsdk:"blueprints"`
	Rules                types.Set            `tfsdk:"rules"`
	Filters              types.Map            `tfsdk:"filters"`
	Scorecards           types.Map            `tfsdk:"scorecards"`
	GroupProperties      jsontypes.Normalized `tfsdk:"group_properties"`
	ScorecardProperties  jsontypes.Normalized `tfsdk:"scorecard_properties"`
	GroupRelations       jsontypes.Normalized `tfsdk:"group_relations"`
	ScorecardRelations   jsontypes.Normalized `tfsdk:"scorecard_relations"`
	ConvertFromScorecard types.String         `tfsdk:"convert_from_scorecard"`
	CreatedAt            timetypes.RFC3339    `tfsdk:"created_at"`
	CreatedBy            types.String         `tfsdk:"created_by"`
	UpdatedAt            timetypes.RFC3339    `tfsdk:"updated_at"`
	UpdatedBy            types.String         `tfsdk:"updated_by"`
}

// scorecardGroupDataSourceModel is the state of the port_scorecard_group data source: the resource model without
// the create-time convert_from_scorecard selector.
type scorecardGroupDataSourceModel struct {
	Identifier          types.String         `tfsdk:"identifier"`
	Title               types.String         `tfsdk:"title"`
	Levels              types.List           `tfsdk:"levels"`
	Blueprints          types.Set            `tfsdk:"blueprints"`
	Rules               types.Set            `tfsdk:"rules"`
	Filters             types.Map            `tfsdk:"filters"`
	Scorecards          types.Map            `tfsdk:"scorecards"`
	GroupProperties     jsontypes.Normalized `tfsdk:"group_properties"`
	ScorecardProperties jsontypes.Normalized `tfsdk:"scorecard_properties"`
	GroupRelations      jsontypes.Normalized `tfsdk:"group_relations"`
	ScorecardRelations  jsontypes.Normalized `tfsdk:"scorecard_relations"`
	CreatedAt           timetypes.RFC3339    `tfsdk:"created_at"`
	CreatedBy           types.String         `tfsdk:"created_by"`
	UpdatedAt           timetypes.RFC3339    `tfsdk:"updated_at"`
	UpdatedBy           types.String         `tfsdk:"updated_by"`
}

// scorecardGroupIdentityModel is the resource identity.
type scorecardGroupIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}

type scorecardGroupLevelModel struct {
	Title types.String `tfsdk:"title"`
	Color types.String `tfsdk:"color"`
}

// scorecardGroupQueryModel is a rule query, a shared filter or a member filter. Optional objects of this type use
// a pointer in their parent model.
type scorecardGroupQueryModel struct {
	Combinator types.String `tfsdk:"combinator"`
	Conditions types.List   `tfsdk:"conditions"`
}

type scorecardGroupRuleModel struct {
	Identifier  types.String              `tfsdk:"identifier"`
	Title       types.String              `tfsdk:"title"`
	Description types.String              `tfsdk:"description"`
	Level       types.String              `tfsdk:"level"`
	Query       *scorecardGroupQueryModel `tfsdk:"query"`
	Properties  jsontypes.Normalized      `tfsdk:"properties"`
	Relations   jsontypes.Normalized      `tfsdk:"relations"`
}

type scorecardGroupMemberModel struct {
	Filter *scorecardGroupQueryModel `tfsdk:"filter"`
	Rules  types.Set                 `tfsdk:"rules"`
}
