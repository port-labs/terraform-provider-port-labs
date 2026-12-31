// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// workflowResourceModel is the state of the resource and of the data source. The node and connection trees are held
// as lists of objects and converted by the field table (workflow_spec.go), so no per-block Go model exists to drift.
type workflowResourceModel struct {
	Identifier                types.String      `tfsdk:"identifier"`
	Title                     types.String      `tfsdk:"title"`
	Icon                      types.String      `tfsdk:"icon"`
	Description               types.String      `tfsdk:"description"`
	Category                  types.String      `tfsdk:"category"`
	AllowAnyoneToViewRuns     types.Bool        `tfsdk:"allow_anyone_to_view_runs"`
	Node                      types.List        `tfsdk:"node"`
	Connections               types.List        `tfsdk:"connections"`
	WorkflowVersionIdentifier types.String      `tfsdk:"workflow_version_identifier"`
	CreatedAt                 timetypes.RFC3339 `tfsdk:"created_at"`
	CreatedBy                 types.String      `tfsdk:"created_by"`
	UpdatedAt                 timetypes.RFC3339 `tfsdk:"updated_at"`
	UpdatedBy                 types.String      `tfsdk:"updated_by"`
}

type workflowIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}
