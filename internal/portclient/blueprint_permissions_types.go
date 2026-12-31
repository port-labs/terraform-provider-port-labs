// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"encoding/json"
	"fmt"
)

// BlueprintPermissionsAssignee is one assignee block of the blueprint permissions document.
// The three lists carry no omitempty: an empty list is sent as [] so a PATCH clears it.
type BlueprintPermissionsAssignee struct {
	Users       []string        `json:"users"`
	Roles       []string        `json:"roles"`
	Teams       []string        `json:"teams"`
	OwnedByTeam bool            `json:"ownedByTeam"`
	Policy      json.RawMessage `json:"policy,omitempty"`
}

// BlueprintPermissionsEntitiesDocument is the `entities` object. Children are pointers so a response that omits
// one can be told apart from an empty one, and a request leaves unmanaged children (read when unconfigured,
// readProperties) out of the body.
type BlueprintPermissionsEntitiesDocument struct {
	Read             *BlueprintPermissionsAssignee           `json:"read,omitempty"`
	Register         *BlueprintPermissionsAssignee           `json:"register,omitempty"`
	Unregister       *BlueprintPermissionsAssignee           `json:"unregister,omitempty"`
	Update           *BlueprintPermissionsAssignee           `json:"update,omitempty"`
	UpdateProperties map[string]BlueprintPermissionsAssignee `json:"updateProperties"`
	UpdateRelations  map[string]BlueprintPermissionsAssignee `json:"updateRelations"`
	// ReadProperties is never managed by the resource and never sent by it. It is decoded so tests can prove a
	// PATCH leaves it alone.
	ReadProperties map[string]json.RawMessage `json:"readProperties,omitempty"`
}

// BlueprintPermissionsDocument is the permissions document of one blueprint.
type BlueprintPermissionsDocument struct {
	Entities BlueprintPermissionsEntitiesDocument `json:"entities"`
}

type blueprintPermissionsEnvelope struct {
	OK          *bool                        `json:"ok"`
	Permissions BlueprintPermissionsDocument `json:"permissions"`
	Error       string                       `json:"error"`
	Message     string                       `json:"message"`
}

// BlueprintPermissionsError is a non-success answer of the permissions endpoint.
type BlueprintPermissionsError struct {
	StatusCode int
	Code       string
	Message    string
	TraceID    string
}

func (e *BlueprintPermissionsError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = "request failed"
	}
	out := fmt.Sprintf("Port API returned HTTP %d: %s", e.StatusCode, msg)
	if e.TraceID != "" {
		out += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return out
}

// Unwrap maps HTTP 404 to ErrNotFound so callers can use errors.Is.
func (e *BlueprintPermissionsError) Unwrap() error {
	if e.StatusCode == 404 {
		return ErrNotFound
	}
	return nil
}
