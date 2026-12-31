// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/validate"
)

const actionIdentifierDescription = "Identifier of the action. Must be a Port action identifier: letters, digits, and `@_.+:=-`, and not `.` or `..` alone."

const actionDataSourceIdentifierDescription = "Identifier of the action to read. Must be a Port action identifier: letters, digits, and `@_.+:=-`, and not `.` or `..` alone."

const actionListActionIDsDescription = "Identifiers of the actions to list. Each item must be non-empty. Must be a Port action identifier: letters, digits, and `@_.+:=-`, and not `.` or `..` alone."

const actionListEventActionsDescription = "Identifiers of the actions whose runs trigger the automations to list. Each item must be non-empty. Must be a Port action identifier: letters, digits, and `@_.+:=-`, and not `.` or `..` alone."

const actionTitleDescription = "Title of the action. Must be non-empty. Removing it from configuration clears the title."

const actionIconDescription = "Icon of the action. Must be non-empty. Removing it from configuration clears the icon."

const actionDescriptionText = "Description of the action. Must be non-empty. Removing it from configuration clears the description."

const actionListOperationsDescription = "Operations of the actions to list. Only self-service actions have an operation. Allowed values are `CREATE`, `DAY-2`, and `DELETE`."

const actionListTriggerTypeDescription = "Type of trigger of the actions to list. Allowed values are `self-service` and `automation`."

const actionListEventsDescription = "Events of the automations to list. Allowed values are `ENTITY_CREATED`, `ENTITY_UPDATED`, `ENTITY_DELETED`, `TIMER_PROPERTY_EXPIRED`, `ANY_ENTITY_CHANGE`, `RUN_CREATED`, `RUN_UPDATED`, and `ANY_RUN_CHANGE`."

const actionListVersionDescription = "Version of the Port API to list with. Allowed values are `v1` and `v2`. Port recommends `v2`; when it is not set, Port chooses."

const (
	actionPublishDescription   = "Whether to publish the action or automation. Port sets a value when it is not configured. Removing it from the configuration sends no value, so Port chooses the value, and Terraform records what Port returns."
	actionAllowRunsDescription = "Whether to let anyone in the organization view the runs of the action. Port sets a value when it is not configured. Removing it from the configuration sends no value, so Port chooses the value, and Terraform records what Port returns."
	actionCreatedAtDescription = "Time the action was created, in RFC 3339 format."
	actionCreatedByDescription = "Identifier of the user or service account that created the action."
	actionUpdatedAtDescription = "Time the action was last updated, in RFC 3339 format."
	actionUpdatedByDescription = "Identifier of the user or service account that last updated the action."

	actionResourceDescription   = "Manages a Port action or automation: one definition with a trigger and an invocation method, identified by its action identifier."
	actionDataSourceDescription = "Provides details about a Port action or automation, looked up by its identifier. The read fails when no action has the identifier."
	actionListDescription       = "Lists Port actions and automations. A list returns every action that matches the filters; the route is not paginated."

	actionTimeoutDescription = "Positive duration such as `30s` or `10m`. Default value: `5m`."
)

func actionResourceSchema(ctx context.Context) rschema.Schema {
	timeoutAttr := timeouts.Attributes(ctx, timeouts.Opts{
		Create: true, Read: true, Update: true, Delete: true,
		CreateDescription: "Time to wait for the create operation. " + actionTimeoutDescription,
		ReadDescription:   "Time to wait for the read operation. " + actionTimeoutDescription,
		UpdateDescription: "Time to wait for the update operation. " + actionTimeoutDescription,
		DeleteDescription: "Time to wait for the delete operation. " + actionTimeoutDescription,
	}).(rschema.SingleNestedAttribute)
	timeoutAttr.Description = "Timeouts of the create, read, update, and delete operations. Each is a positive duration; the default is `5m` for each."
	timeoutAttr.MarkdownDescription = timeoutAttr.Description

	return rschema.Schema{
		MarkdownDescription: actionResourceDescription,
		Description:         actionResourceDescription,
		Attributes: map[string]rschema.Attribute{
			"identifier": rschema.StringAttribute{
				Description:         actionIdentifierDescription + " Changing this replaces the action.",
				MarkdownDescription: actionIdentifierDescription + " Changing this replaces the action.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{validate.ActionIdentifier{}},
			},
			"title": rschema.StringAttribute{
				Description:         actionTitleDescription,
				MarkdownDescription: actionTitleDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"icon": rschema.StringAttribute{
				Description:         actionIconDescription,
				MarkdownDescription: actionIconDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"description": rschema.StringAttribute{
				Description:         actionDescriptionText,
				MarkdownDescription: actionDescriptionText,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"trigger":               actionSpecTrigger.resourceAttribute(),
			"invocation_method":     actionSpecInvocationMethod.resourceAttribute(),
			"required_approval":     actionSpecRequiredApproval.resourceAttribute(),
			"approval_notification": actionSpecApprovalNotification.resourceAttribute(),
			"publish": rschema.BoolAttribute{
				Description:         actionPublishDescription,
				MarkdownDescription: actionPublishDescription,
				Optional:            true,
				Computed:            true,
			},
			"allow_anyone_to_view_runs": rschema.BoolAttribute{
				Description:         actionAllowRunsDescription,
				MarkdownDescription: actionAllowRunsDescription,
				Optional:            true,
				Computed:            true,
			},
			"created_at": rschema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         actionCreatedAtDescription,
				MarkdownDescription: actionCreatedAtDescription,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_by": rschema.StringAttribute{
				Description:         actionCreatedByDescription,
				MarkdownDescription: actionCreatedByDescription,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": rschema.StringAttribute{
				CustomType:          timetypes.RFC3339Type{},
				Description:         actionUpdatedAtDescription,
				MarkdownDescription: actionUpdatedAtDescription,
				Computed:            true,
			},
			"updated_by": rschema.StringAttribute{
				Description:         actionUpdatedByDescription,
				MarkdownDescription: actionUpdatedByDescription,
				Computed:            true,
			},
			"timeouts": timeoutAttr,
		},
	}
}

func actionDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		MarkdownDescription: actionDataSourceDescription,
		Description:         actionDataSourceDescription,
		Attributes: map[string]dschema.Attribute{
			"identifier": dschema.StringAttribute{
				Description:         actionDataSourceIdentifierDescription,
				MarkdownDescription: actionDataSourceIdentifierDescription,
				Required:            true,
				Validators:          []validator.String{validate.ActionIdentifier{}},
			},
			"title":                     dschema.StringAttribute{Computed: true, Description: "Title of the action.", MarkdownDescription: "Title of the action."},
			"icon":                      dschema.StringAttribute{Computed: true, Description: "Icon of the action.", MarkdownDescription: "Icon of the action."},
			"description":               dschema.StringAttribute{Computed: true, Description: "Description of the action.", MarkdownDescription: "Description of the action."},
			"trigger":                   actionSpecTrigger.dataSourceAttribute(),
			"invocation_method":         actionSpecInvocationMethod.dataSourceAttribute(),
			"required_approval":         actionSpecRequiredApproval.dataSourceAttribute(),
			"approval_notification":     actionSpecApprovalNotification.dataSourceAttribute(),
			"publish":                   dschema.BoolAttribute{Computed: true, Description: "Whether the action or automation is published.", MarkdownDescription: "Whether the action or automation is published."},
			"allow_anyone_to_view_runs": dschema.BoolAttribute{Computed: true, Description: "Whether anyone in the organization can view the runs of the action.", MarkdownDescription: "Whether anyone in the organization can view the runs of the action."},
			"created_at":                dschema.StringAttribute{CustomType: timetypes.RFC3339Type{}, Computed: true, Description: actionCreatedAtDescription, MarkdownDescription: actionCreatedAtDescription},
			"created_by":                dschema.StringAttribute{Computed: true, Description: actionCreatedByDescription, MarkdownDescription: actionCreatedByDescription},
			"updated_at":                dschema.StringAttribute{CustomType: timetypes.RFC3339Type{}, Computed: true, Description: actionUpdatedAtDescription, MarkdownDescription: actionUpdatedAtDescription},
			"updated_by":                dschema.StringAttribute{Computed: true, Description: actionUpdatedByDescription, MarkdownDescription: actionUpdatedByDescription},
		},
	}
}

func actionIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				Description:       "Identifier of the action.",
				RequiredForImport: true,
			},
		},
	}
}

const (
	actionListBlueprintsDescription = "Identifiers of the blueprints whose actions to list. Each item must be non-empty."
	actionListPublishedDescription  = "Whether to list only published automations. Only automations are published."
)

func actionListSchema() schema.Schema {
	nonEmpty := []validator.List{listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))}
	return schema.Schema{
		MarkdownDescription: actionListDescription,
		Description:         actionListDescription,
		Attributes: map[string]schema.Attribute{
			"action_identifiers": schema.ListAttribute{
				ElementType: types.StringType, Optional: true,
				Description: actionListActionIDsDescription, MarkdownDescription: actionListActionIDsDescription,
				Validators: []validator.List{listvalidator.ValueStringsAre(validate.ActionIdentifier{})},
			},
			"blueprint_identifiers": schema.ListAttribute{
				ElementType: types.StringType, Optional: true,
				Description: actionListBlueprintsDescription, MarkdownDescription: actionListBlueprintsDescription,
				Validators: nonEmpty,
			},
			"operations": schema.ListAttribute{
				ElementType: types.StringType, Optional: true,
				Description: actionListOperationsDescription, MarkdownDescription: actionListOperationsDescription,
				Validators: []validator.List{listvalidator.ValueStringsAre(stringvalidator.OneOf("CREATE", "DAY-2", "DELETE"))},
			},
			"published": schema.BoolAttribute{
				Optional: true, Description: actionListPublishedDescription, MarkdownDescription: actionListPublishedDescription,
			},
			"trigger_type": schema.StringAttribute{
				Optional: true, Description: actionListTriggerTypeDescription, MarkdownDescription: actionListTriggerTypeDescription,
				Validators: []validator.String{stringvalidator.OneOf("self-service", "automation")},
			},
			"trigger_events": schema.ListAttribute{
				ElementType: types.StringType, Optional: true,
				Description: actionListEventsDescription, MarkdownDescription: actionListEventsDescription,
				Validators: []validator.List{listvalidator.ValueStringsAre(stringvalidator.OneOf("ENTITY_CREATED", "ENTITY_UPDATED", "ENTITY_DELETED", "TIMER_PROPERTY_EXPIRED", "ANY_ENTITY_CHANGE", "RUN_CREATED", "RUN_UPDATED", "ANY_RUN_CHANGE"))},
			},
			"trigger_event_action_identifiers": schema.ListAttribute{
				ElementType: types.StringType, Optional: true,
				Description: actionListEventActionsDescription, MarkdownDescription: actionListEventActionsDescription,
				Validators: []validator.List{listvalidator.ValueStringsAre(validate.ActionIdentifier{})},
			},
			"version": schema.StringAttribute{
				Optional: true, Description: actionListVersionDescription, MarkdownDescription: actionListVersionDescription,
				Validators: []validator.String{stringvalidator.OneOf("v1", "v2")},
			},
		},
	}
}
