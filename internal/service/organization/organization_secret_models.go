// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// organizationSecretResourceModel is the port_organization_secret resource model.
type organizationSecretResourceModel struct {
	SecretName           types.String      `tfsdk:"secret_name"`
	SecretValueWO        types.String      `tfsdk:"secret_value_wo"`
	SecretValueWOVersion types.Int64       `tfsdk:"secret_value_wo_version"`
	Description          types.String      `tfsdk:"description"`
	CreatedAt            timetypes.RFC3339 `tfsdk:"created_at"`
	UpdatedAt            timetypes.RFC3339 `tfsdk:"updated_at"`
}

// organizationSecretReadModel holds what Port returns for a secret. It is the one shape every read path (Create,
// Read, Update, import and the data source) flattens into, and it has no write-only field.
type organizationSecretReadModel struct {
	SecretName  types.String      `tfsdk:"secret_name"`
	Description types.String      `tfsdk:"description"`
	CreatedAt   timetypes.RFC3339 `tfsdk:"created_at"`
	UpdatedAt   timetypes.RFC3339 `tfsdk:"updated_at"`
}

// organizationSecretIdentityModel is the resource identity.
type organizationSecretIdentityModel struct {
	SecretName types.String `tfsdk:"secret_name"`
}
