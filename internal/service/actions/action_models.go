// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// actionValues is every value of an action that comes from Port, in Terraform types. Create, Read, Update, import, the
// data source and the list resource all produce it from one flatten, so they cannot disagree.
type actionValues struct {
	Identifier            types.String
	Title                 types.String
	Icon                  types.String
	Description           types.String
	Trigger               types.Object
	InvocationMethod      types.Object
	RequiredApproval      types.Object
	ApprovalNotification  types.Object
	Publish               types.Bool
	AllowAnyoneToViewRuns types.Bool
	CreatedAt             timetypes.RFC3339
	CreatedBy             types.String
	UpdatedAt             timetypes.RFC3339
	UpdatedBy             types.String
}

type actionResourceModel struct {
	Identifier            types.String      `tfsdk:"identifier"`
	Title                 types.String      `tfsdk:"title"`
	Icon                  types.String      `tfsdk:"icon"`
	Description           types.String      `tfsdk:"description"`
	Trigger               types.Object      `tfsdk:"trigger"`
	InvocationMethod      types.Object      `tfsdk:"invocation_method"`
	RequiredApproval      types.Object      `tfsdk:"required_approval"`
	ApprovalNotification  types.Object      `tfsdk:"approval_notification"`
	Publish               types.Bool        `tfsdk:"publish"`
	AllowAnyoneToViewRuns types.Bool        `tfsdk:"allow_anyone_to_view_runs"`
	CreatedAt             timetypes.RFC3339 `tfsdk:"created_at"`
	CreatedBy             types.String      `tfsdk:"created_by"`
	UpdatedAt             timetypes.RFC3339 `tfsdk:"updated_at"`
	UpdatedBy             types.String      `tfsdk:"updated_by"`
	Timeouts              timeouts.Value    `tfsdk:"timeouts"`
}

type actionDataSourceModel struct {
	Identifier            types.String      `tfsdk:"identifier"`
	Title                 types.String      `tfsdk:"title"`
	Icon                  types.String      `tfsdk:"icon"`
	Description           types.String      `tfsdk:"description"`
	Trigger               types.Object      `tfsdk:"trigger"`
	InvocationMethod      types.Object      `tfsdk:"invocation_method"`
	RequiredApproval      types.Object      `tfsdk:"required_approval"`
	ApprovalNotification  types.Object      `tfsdk:"approval_notification"`
	Publish               types.Bool        `tfsdk:"publish"`
	AllowAnyoneToViewRuns types.Bool        `tfsdk:"allow_anyone_to_view_runs"`
	CreatedAt             timetypes.RFC3339 `tfsdk:"created_at"`
	CreatedBy             types.String      `tfsdk:"created_by"`
	UpdatedAt             timetypes.RFC3339 `tfsdk:"updated_at"`
	UpdatedBy             types.String      `tfsdk:"updated_by"`
}

type actionIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}

type actionListConfigModel struct {
	ActionIdentifiers             types.List   `tfsdk:"action_identifiers"`
	BlueprintIdentifiers          types.List   `tfsdk:"blueprint_identifiers"`
	Operations                    types.List   `tfsdk:"operations"`
	Published                     types.Bool   `tfsdk:"published"`
	TriggerType                   types.String `tfsdk:"trigger_type"`
	TriggerEvents                 types.List   `tfsdk:"trigger_events"`
	TriggerEventActionIdentifiers types.List   `tfsdk:"trigger_event_action_identifiers"`
	Version                       types.String `tfsdk:"version"`
}

func (m *actionResourceModel) values() actionValues {
	return actionValues{
		Identifier: m.Identifier, Title: m.Title, Icon: m.Icon, Description: m.Description,
		Trigger: m.Trigger, InvocationMethod: m.InvocationMethod, RequiredApproval: m.RequiredApproval,
		ApprovalNotification: m.ApprovalNotification, Publish: m.Publish, AllowAnyoneToViewRuns: m.AllowAnyoneToViewRuns,
		CreatedAt: m.CreatedAt, CreatedBy: m.CreatedBy, UpdatedAt: m.UpdatedAt, UpdatedBy: m.UpdatedBy,
	}
}

// valuesForWrite is values() for a create or update. Port computes publish, allow_anyone_to_view_runs and
// approval_notification when they are not configured, so the plan holds them unknown (or, on update, as the value Port
// has now); an unknown one is not sent. Every other value is known at apply.
func (m *actionResourceModel) valuesForWrite() actionValues {
	v := m.values()
	if v.Publish.IsUnknown() {
		v.Publish = types.BoolNull()
	}
	if v.AllowAnyoneToViewRuns.IsUnknown() {
		v.AllowAnyoneToViewRuns = types.BoolNull()
	}
	if v.ApprovalNotification.IsUnknown() {
		v.ApprovalNotification = types.ObjectNull(actionSpecApprovalNotification.elementObjectType().AttrTypes)
	}
	return v
}

// apply stores flattened values in the model. The provider-only timeouts are not touched.
func (m *actionResourceModel) apply(v actionValues) {
	m.Identifier, m.Title, m.Icon, m.Description = v.Identifier, v.Title, v.Icon, v.Description
	m.Trigger, m.InvocationMethod, m.RequiredApproval, m.ApprovalNotification = v.Trigger, v.InvocationMethod, v.RequiredApproval, v.ApprovalNotification
	m.Publish, m.AllowAnyoneToViewRuns = v.Publish, v.AllowAnyoneToViewRuns
	m.CreatedAt, m.CreatedBy, m.UpdatedAt, m.UpdatedBy = v.CreatedAt, v.CreatedBy, v.UpdatedAt, v.UpdatedBy
}

func (m *actionDataSourceModel) apply(v actionValues) {
	m.Identifier, m.Title, m.Icon, m.Description = v.Identifier, v.Title, v.Icon, v.Description
	m.Trigger, m.InvocationMethod, m.RequiredApproval, m.ApprovalNotification = v.Trigger, v.InvocationMethod, v.RequiredApproval, v.ApprovalNotification
	m.Publish, m.AllowAnyoneToViewRuns = v.Publish, v.AllowAnyoneToViewRuns
	m.CreatedAt, m.CreatedBy, m.UpdatedAt, m.UpdatedBy = v.CreatedAt, v.CreatedBy, v.UpdatedAt, v.UpdatedBy
}
