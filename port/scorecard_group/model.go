package scorecard_group

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/port/scorecard"
)

type MemberSpecModel struct {
	Filter *scorecard.Query `tfsdk:"filter"`
	Rules  []scorecard.Rule `tfsdk:"rules"`
}

type ScorecardGroupModel struct {
	ID                   types.String                `tfsdk:"id"`
	Identifier           types.String                `tfsdk:"identifier"`
	Title                types.String                `tfsdk:"title"`
	Levels               []scorecard.Level           `tfsdk:"levels"`
	GroupProperties      types.String                `tfsdk:"group_properties"`
	ScorecardProperties  types.String                `tfsdk:"scorecard_properties"`
	GroupRelations       types.String                `tfsdk:"group_relations"`
	ScorecardRelations   types.String                `tfsdk:"scorecard_relations"`
	Blueprints           []types.String              `tfsdk:"blueprints"`
	Rules                []scorecard.Rule            `tfsdk:"rules"`
	Filters              map[string]*scorecard.Query `tfsdk:"filters"`
	Scorecards           map[string]MemberSpecModel  `tfsdk:"scorecards"`
	ConvertFromScorecard types.String                `tfsdk:"convert_from_scorecard"`
	CreatedAt            types.String                `tfsdk:"created_at"`
	CreatedBy            types.String                `tfsdk:"created_by"`
	UpdatedAt            types.String                `tfsdk:"updated_at"`
	UpdatedBy            types.String                `tfsdk:"updated_by"`
}
