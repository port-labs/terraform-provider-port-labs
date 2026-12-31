// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// teamOwnedKeysKey is the private state key that records which object keys the configuration manages.
// Only `users` is tracked: Port members change outside Terraform, so they are stored and written only when configured.
const teamOwnedKeysKey = "owned_team_keys"

const teamUsersKey = "users"

// teamPrivateStore is the private state of a resource operation.
type teamPrivateStore interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// teamEncodeOwned is the private state value: `["users"]` when users is managed, `[]` otherwise.
func teamEncodeOwned(usersOwned bool) []byte {
	keys := []string{}
	if usersOwned {
		keys = append(keys, teamUsersKey)
	}
	raw, _ := json.Marshal(keys)
	return raw
}

// teamDecodeOwned reads the private state value. present is false when no value was ever written, which is the
// case only after an import.
func teamDecodeOwned(raw []byte) (usersOwned, present bool) {
	if len(raw) == 0 {
		return false, false
	}
	var keys []string
	if err := json.Unmarshal(raw, &keys); err != nil {
		return false, false
	}
	return slices.Contains(keys, teamUsersKey), true
}

func teamSetOwned(ctx context.Context, private teamPrivateStore, usersOwned bool) diag.Diagnostics {
	return private.SetKey(ctx, teamOwnedKeysKey, teamEncodeOwned(usersOwned))
}

func teamGetOwned(ctx context.Context, private teamPrivateStore) (usersOwned, present bool, diags diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, teamOwnedKeysKey)
	usersOwned, present = teamDecodeOwned(raw)
	return usersOwned, present, diags
}

// flattenTeam is the one writer of team state, used by Create, Read, Update, ImportState, the data source and
// the list resource. Absent, null and empty values become null (never the string "null"). usersManaged false
// stores no members, because members are changed by other tools unless the configuration sets them.
func flattenTeam(team *portclient.Team, usersManaged bool) (teamModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	model := teamModel{
		Name:         types.StringValue(team.Name),
		Description:  teamStringOrNull(team.Description),
		Users:        types.SetNull(types.StringType),
		ProviderName: teamStringOrNull(team.Provider),
		CreatedAt:    timetypes.NewRFC3339Null(),
		UpdatedAt:    timetypes.NewRFC3339Null(),
	}
	for _, ts := range []struct {
		raw string
		dst *timetypes.RFC3339
	}{{team.CreatedAt, &model.CreatedAt}, {team.UpdatedAt, &model.UpdatedAt}} {
		if ts.raw == "" {
			continue
		}
		v, d := timetypes.NewRFC3339Value(ts.raw)
		diags.Append(d...)
		*ts.dst = v
	}
	if usersManaged {
		elems := make([]attr.Value, 0, len(team.Users))
		seen := make(map[string]bool, len(team.Users))
		emails := slices.Clone(team.Users)
		slices.Sort(emails)
		for _, email := range emails {
			if seen[email] {
				continue
			}
			seen[email] = true
			elems = append(elems, types.StringValue(email))
		}
		set, d := types.SetValue(types.StringType, elems)
		diags.Append(d...)
		model.Users = set
	}
	return model, diags
}

func teamStringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

// teamUserEmails returns the members of a set, sorted so request bodies are stable.
func teamUserEmails(set types.Set) []string {
	out := make([]string, 0, len(set.Elements()))
	for _, el := range set.Elements() {
		if s, ok := el.(types.String); ok && !s.IsNull() && !s.IsUnknown() {
			out = append(out, s.ValueString())
		}
	}
	slices.Sort(out)
	return out
}

// teamCreateBody is the POST body: name always, description and users only when configured.
func teamCreateBody(plan teamModel) map[string]any {
	body := map[string]any{"name": plan.Name.ValueString()}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		body["description"] = plan.Description.ValueString()
	}
	if !plan.Users.IsNull() && !plan.Users.IsUnknown() {
		body[teamUsersKey] = teamUserEmails(plan.Users)
	}
	return body
}

// teamPatchBody is the sparse PATCH body: only the keys that changed. A removed description is sent as null.
// Members are the complete configured set (Port replaces membership) and are sent only when configured and
// either changed or not yet managed. usersDropped reports that members were managed and are no longer configured:
// nothing is sent, because the API cannot reset them, and the caller warns.
func teamPatchBody(plan, state teamModel, usersWereOwned bool) (body map[string]any, usersDropped bool) {
	body = map[string]any{}
	if !plan.Description.Equal(state.Description) {
		if plan.Description.IsNull() {
			body["description"] = nil
		} else {
			body["description"] = plan.Description.ValueString()
		}
	}
	switch {
	case !plan.Users.IsNull() && !plan.Users.IsUnknown():
		if !usersWereOwned || !plan.Users.Equal(state.Users) {
			body[teamUsersKey] = teamUserEmails(plan.Users)
		}
	case usersWereOwned && !state.Users.IsNull():
		usersDropped = true
	}
	return body, usersDropped
}

func teamSetIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, name string) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, &teamIdentityModel{Name: types.StringValue(name)})
}

var (
	teamUserMessage        = regexp.MustCompile(`(?i)\buser|e-?mail`)
	teamNameMessage        = regexp.MustCompile(`(?i)\bname\b`)
	teamDescriptionMessage = regexp.MustCompile(`(?i)\bdescription\b`)
)

// teamScope is the scope each operation needs.
var teamScope = map[string]string{
	"create": "create:teams",
	"read":   "read:teams",
	"update": "update:teams",
	"delete": "delete:teams",
}

// teamAddAPIError reports a failed teams request. A 400, 404 or 422 whose message names a user, the name or the
// description is attached to that attribute; a 403 names the missing scope.
func teamAddAPIError(diags *diag.Diagnostics, summary, op string, err error) {
	var apiErr *portclient.TeamAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, err.Error())
		return
	}
	switch apiErr.Status {
	case 400, 404, 422:
		msg := apiErr.Message
		switch {
		case teamUserMessage.MatchString(msg):
			diags.AddAttributeError(path.Root(teamUsersKey), summary, err.Error())
			return
		case teamNameMessage.MatchString(msg):
			diags.AddAttributeError(path.Root("name"), summary, err.Error())
			return
		case teamDescriptionMessage.MatchString(msg):
			diags.AddAttributeError(path.Root("description"), summary, err.Error())
			return
		}
	case 403:
		diags.AddError(summary, err.Error()+"\n\nPort denied the request. The credentials need the `"+teamScope[op]+"` scope.")
		return
	}
	diags.AddError(summary, err.Error())
}
