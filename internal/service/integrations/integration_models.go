// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// integrationResourceModel is the model of the port_integration resource. The changelog destination is a
// types.Object: its plan value is unknown on create when it is not configured, which a pointer model cannot hold.
type integrationResourceModel struct {
	InstallationID            types.String         `tfsdk:"installation_id"`
	InstallationAppType       types.String         `tfsdk:"installation_app_type"`
	InstallationType          types.String         `tfsdk:"installation_type"`
	CreatePortResourcesOrigin types.String         `tfsdk:"create_port_resources_origin"`
	Title                     types.String         `tfsdk:"title"`
	Version                   types.String         `tfsdk:"version"`
	PinnedVersion             types.String         `tfsdk:"pinned_version"`
	Spec                      jsontypes.Normalized `tfsdk:"spec"`
	Config                    jsontypes.Normalized `tfsdk:"config"`
	ChangelogDestination      types.Object         `tfsdk:"changelog_destination"`
	Status                    types.String         `tfsdk:"status"`
}

// integrationDataSourceModel is the model of the port_integration data source: the resource without
// create_port_resources_origin, which Port never returns.
type integrationDataSourceModel struct {
	InstallationID       types.String         `tfsdk:"installation_id"`
	InstallationAppType  types.String         `tfsdk:"installation_app_type"`
	InstallationType     types.String         `tfsdk:"installation_type"`
	Title                types.String         `tfsdk:"title"`
	Version              types.String         `tfsdk:"version"`
	PinnedVersion        types.String         `tfsdk:"pinned_version"`
	Spec                 jsontypes.Normalized `tfsdk:"spec"`
	Config               jsontypes.Normalized `tfsdk:"config"`
	ChangelogDestination types.Object         `tfsdk:"changelog_destination"`
	Status               types.String         `tfsdk:"status"`
}

// integrationChangelogDestinationModel is the value of changelog_destination.
type integrationChangelogDestinationModel struct {
	Type  types.String `tfsdk:"type"`
	URL   types.String `tfsdk:"url"`
	Agent types.Bool   `tfsdk:"agent"`
}

// integrationIdentityModel is the resource identity.
type integrationIdentityModel struct {
	InstallationID types.String `tfsdk:"installation_id"`
}

var integrationChangelogDestinationAttrTypes = map[string]attr.Type{
	"type":  types.StringType,
	"url":   types.StringType,
	"agent": types.BoolType,
}
