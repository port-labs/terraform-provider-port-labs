// SPDX-License-Identifier: MPL-2.0

package pages

import "github.com/hashicorp/terraform-plugin-framework/types"

// pagePermissionsScopeModel is the read or update scope. A list that is not configured is null.
type pagePermissionsScopeModel struct {
	Users types.Set `tfsdk:"users"`
	Roles types.Set `tfsdk:"roles"`
	Teams types.Set `tfsdk:"teams"`
}

// pagePermissionsResourceModel is the port_page_permissions resource. A scope that is not configured is nil,
// which the framework stores as null.
type pagePermissionsResourceModel struct {
	ID             types.String               `tfsdk:"id"`
	PageIdentifier types.String               `tfsdk:"page_identifier"`
	Read           *pagePermissionsScopeModel `tfsdk:"read"`
	Update         *pagePermissionsScopeModel `tfsdk:"update"`
}

// pagePermissionsDataSourceModel is the port_page_permissions data source: both scopes and every list are always known.
type pagePermissionsDataSourceModel struct {
	ID             types.String              `tfsdk:"id"`
	PageIdentifier types.String              `tfsdk:"page_identifier"`
	Read           pagePermissionsScopeModel `tfsdk:"read"`
	Update         pagePermissionsScopeModel `tfsdk:"update"`
}
