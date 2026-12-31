// SPDX-License-Identifier: MPL-2.0

package portclient

// AssigneeBlock is the Port permissions assignee shape on the wire.
type AssigneeBlock struct {
	Users       []string       `json:"users,omitempty"`
	Roles       []string       `json:"roles,omitempty"`
	Teams       []string       `json:"teams,omitempty"`
	OwnedByTeam *bool          `json:"ownedByTeam,omitempty"`
	Policy      map[string]any `json:"policy,omitempty"`
}

// PropertyPermissions maps property or relation keys to assignee blocks.
type PropertyPermissions map[string]AssigneeBlock

// BlueprintPermissionsEntities is the entities slice of blueprint permissions.
type BlueprintPermissionsEntities struct {
	Read             *AssigneeBlock      `json:"read,omitempty"`
	Register         AssigneeBlock       `json:"register"`
	Unregister       AssigneeBlock       `json:"unregister"`
	Update           AssigneeBlock       `json:"update"`
	UpdateProperties PropertyPermissions `json:"updateProperties,omitempty"`
	UpdateRelations  PropertyPermissions `json:"updateRelations,omitempty"`
}

// BlueprintPermissions is the permissions document for a blueprint.
type BlueprintPermissions struct {
	Entities BlueprintPermissionsEntities `json:"entities"`
}
