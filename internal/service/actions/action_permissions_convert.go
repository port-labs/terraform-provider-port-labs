// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// actionPermissionsOwnedKey is the private state key of the ownership record.
const actionPermissionsOwnedKey = "owned_keys"

// API key names of the two sides, sorted. The execute side has ownedByTeam; the approve side has not.
var (
	actionPermissionsExecuteKeys = []string{"ownedByTeam", "policy", "roles", "teams", "users"}
	actionPermissionsApproveKeys = []string{"policy", "roles", "teams", "users"}
	actionPermissionsSideNames   = []string{"execute", "approve"}
)

// actionPermissionsAttributeName maps an API key to its attribute name.
func actionPermissionsAttributeName(key string) string {
	if key == "ownedByTeam" {
		return "owned_by_team"
	}
	return key
}

func actionPermissionsSideKeys(side string) []string {
	if side == "execute" {
		return actionPermissionsExecuteKeys
	}
	return actionPermissionsApproveKeys
}

// actionPermissionsSide holds the five keys of a side, as the one flatten of Create, Read, Update, import and the
// data source produces them, and as plan and state hold them. A key that is not set is null. The approve side
// never has OwnedByTeam.
type actionPermissionsSide struct {
	Users, Roles, Teams types.Set
	OwnedByTeam         types.Bool
	Policy              jsontypes.Normalized
}

func nullActionPermissionsSide() actionPermissionsSide {
	return actionPermissionsSide{
		Users:       types.SetNull(types.StringType),
		Roles:       types.SetNull(types.StringType),
		Teams:       types.SetNull(types.StringType),
		OwnedByTeam: types.BoolNull(),
		Policy:      jsontypes.NewNormalizedNull(),
	}
}

func actionPermissionsExecuteSide(model *actionPermissionsExecuteModel) actionPermissionsSide {
	if model == nil {
		return nullActionPermissionsSide()
	}
	return actionPermissionsSide{Users: model.Users, Roles: model.Roles, Teams: model.Teams, OwnedByTeam: model.OwnedByTeam, Policy: model.Policy}
}

func actionPermissionsApproveSide(model *actionPermissionsApproveModel) actionPermissionsSide {
	if model == nil {
		return nullActionPermissionsSide()
	}
	side := nullActionPermissionsSide()
	side.Users, side.Roles, side.Teams, side.Policy = model.Users, model.Roles, model.Teams, model.Policy
	return side
}

func (r actionPermissionsResourceModel) side(name string) actionPermissionsSide {
	if name == "execute" {
		return actionPermissionsExecuteSide(r.Execute)
	}
	return actionPermissionsApproveSide(r.Approve)
}

// executeModel returns the execute object, or nil when no key is set (a null object).
func (s actionPermissionsSide) executeModel() *actionPermissionsExecuteModel {
	if len(s.setKeys("execute")) == 0 {
		return nil
	}
	return &actionPermissionsExecuteModel{Users: s.Users, Roles: s.Roles, Teams: s.Teams, OwnedByTeam: s.OwnedByTeam, Policy: s.Policy}
}

// approveModel returns the approve object, or nil when no key is set (a null object).
func (s actionPermissionsSide) approveModel() *actionPermissionsApproveModel {
	if len(s.setKeys("approve")) == 0 {
		return nil
	}
	return &actionPermissionsApproveModel{Users: s.Users, Roles: s.Roles, Teams: s.Teams, Policy: s.Policy}
}

func (s actionPermissionsSide) isNull(key string) bool {
	switch key {
	case "users":
		return s.Users.IsNull()
	case "roles":
		return s.Roles.IsNull()
	case "teams":
		return s.Teams.IsNull()
	case "ownedByTeam":
		return s.OwnedByTeam.IsNull()
	default:
		return s.Policy.IsNull()
	}
}

// setKeys returns the API keys of the side that are not null, sorted.
func (s actionPermissionsSide) setKeys(side string) []string {
	var keys []string
	for _, key := range actionPermissionsSideKeys(side) {
		if !s.isNull(key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// actionPermissionsNormalize returns the entries sorted and without duplicates, never nil.
// Case is kept: Port treats user and team names as written.
func actionPermissionsNormalize(entries []string) []string {
	out := make([]string, 0, len(entries))
	out = append(out, entries...)
	sort.Strings(out)
	return slices.Compact(out)
}

func actionPermissionsSet(entries []string) types.Set {
	elements := make([]attr.Value, len(entries))
	for i, entry := range entries {
		elements[i] = types.StringValue(entry)
	}
	return types.SetValueMust(types.StringType, elements)
}

// actionPermissionsPolicyValue maps the raw policy of a response to a state value. An absent policy, JSON null and
// an object without keys are null, never the strings "null" or "{}". An object is re-encoded with sorted
// keys; the semantic equality of jsontypes keeps the planned string when the two are equal.
func actionPermissionsPolicyValue(raw json.RawMessage) jsontypes.Normalized {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return jsontypes.NewNormalizedNull()
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return jsontypes.NewNormalizedValue(string(trimmed))
	}
	if object, ok := parsed.(map[string]any); ok && actionPermissionsEmptyPolicy(object) {
		return jsontypes.NewNormalizedNull()
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		return jsontypes.NewNormalizedValue(string(trimmed))
	}
	return jsontypes.NewNormalizedValue(string(encoded))
}

// actionPermissionsEmptyPolicy reports whether a policy object holds nothing: no keys, or only a queries object
// and a conditions list that are both empty or null. Port can answer such a skeleton for an action that has no
// policy. A configured policy needs at least one query (the validator and the API require it), so the skeleton
// can never be a configured value and means "no policy".
func actionPermissionsEmptyPolicy(object map[string]any) bool {
	for key, value := range object {
		switch typed := value.(type) {
		case nil:
		case map[string]any:
			if key != "queries" || len(typed) != 0 {
				return false
			}
		case []any:
			if key != "conditions" || len(typed) != 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// flattenActionPermissionsSide is the one flatten. Only the stored keys are known; the others are null. A
// stored list that Port leaves out is the empty set, a stored ownedByTeam that Port leaves out is false.
func flattenActionPermissionsSide(side portclient.ActionPermissionsSide, stored []string) actionPermissionsSide {
	out := nullActionPermissionsSide()
	for _, key := range stored {
		switch key {
		case "users":
			out.Users = actionPermissionsSet(actionPermissionsNormalize(side.Users))
		case "roles":
			out.Roles = actionPermissionsSet(actionPermissionsNormalize(side.Roles))
		case "teams":
			out.Teams = actionPermissionsSet(actionPermissionsNormalize(side.Teams))
		case "ownedByTeam":
			out.OwnedByTeam = types.BoolValue(side.OwnedByTeam)
		case "policy":
			out.Policy = actionPermissionsPolicyValue(side.Policy)
		}
	}
	return out
}

// actionPermissionsOwned is the record of the owned keys per side, as API key names, sorted. It is stored in
// private state: a key another writer adds later never enters state, and a key present at import is not owned.
type actionPermissionsOwned struct {
	Execute []string `json:"execute"`
	Approve []string `json:"approve"`
}

func (o actionPermissionsOwned) side(name string) []string {
	if name == "execute" {
		return o.Execute
	}
	return o.Approve
}

// actionPermissionsAllKeys is every key of both sides, the stored set of an import read and the data source.
func actionPermissionsAllKeys() actionPermissionsOwned {
	return actionPermissionsOwned{
		Execute: slices.Clone(actionPermissionsExecuteKeys),
		Approve: slices.Clone(actionPermissionsApproveKeys),
	}
}

// ownedFromModel records the keys that a plan or state sets.
func actionPermissionsOwnedFromModel(model actionPermissionsResourceModel) actionPermissionsOwned {
	owned := actionPermissionsOwned{Execute: []string{}, Approve: []string{}}
	for _, name := range actionPermissionsSideNames {
		keys := model.side(name).setKeys(name)
		if keys == nil {
			keys = []string{}
		}
		if name == "execute" {
			owned.Execute = keys
		} else {
			owned.Approve = keys
		}
	}
	return owned
}

// actionPermissionsReadOwned reads the record from private state. A nil record with no diagnostics means there
// is none: the resource was just imported, or the record was lost (import mode).
func actionPermissionsReadOwned(ctx context.Context, private interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}) (*actionPermissionsOwned, diag.Diagnostics) {
	var diags diag.Diagnostics
	if private == nil {
		return nil, diags
	}
	raw, getDiags := private.GetKey(ctx, actionPermissionsOwnedKey)
	diags.Append(getDiags...)
	if diags.HasError() || len(raw) == 0 {
		return nil, diags
	}
	var record actionPermissionsOwned
	if err := json.Unmarshal(raw, &record); err != nil {
		diags.AddError("Invalid action permissions ownership record", "Cannot tell which keys this resource owns: "+err.Error()+". Remove the resource from state and import it again.")
		return nil, diags
	}
	return &record, diags
}

// actionPermissionsWriteOwned stores the record in private state.
func actionPermissionsWriteOwned(ctx context.Context, private interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}, record actionPermissionsOwned) diag.Diagnostics {
	var diags diag.Diagnostics
	if private == nil {
		diags.AddError("Missing private state", "Cannot record which action permission keys this resource owns.")
		return diags
	}
	if record.Execute == nil {
		record.Execute = []string{}
	}
	if record.Approve == nil {
		record.Approve = []string{}
	}
	raw, err := json.Marshal(record)
	if err != nil {
		diags.AddError("Invalid action permissions ownership record", err.Error())
		return diags
	}
	diags.Append(private.SetKey(ctx, actionPermissionsOwnedKey, raw)...)
	return diags
}

// actionPermissionsStoredKeys is the set of keys a Read stores: with no record (import read) every key; with a
// record the keys in it plus the keys that the prior state holds.
func actionPermissionsStoredKeys(record *actionPermissionsOwned, prior actionPermissionsResourceModel) actionPermissionsOwned {
	if record == nil {
		return actionPermissionsAllKeys()
	}
	stored := actionPermissionsOwned{}
	for _, name := range actionPermissionsSideNames {
		union := map[string]bool{}
		for _, key := range record.side(name) {
			union[key] = true
		}
		for _, key := range prior.side(name).setKeys(name) {
			union[key] = true
		}
		var keys []string
		for _, key := range actionPermissionsSideKeys(name) {
			if union[key] {
				keys = append(keys, key)
			}
		}
		if name == "execute" {
			stored.Execute = keys
		} else {
			stored.Approve = keys
		}
	}
	return stored
}

// flattenActionPermissions maps a Port response to the execute and approve objects of the stored keys.
func flattenActionPermissions(permissions *portclient.ActionPermissions, stored actionPermissionsOwned) (*actionPermissionsExecuteModel, *actionPermissionsApproveModel) {
	if permissions == nil {
		permissions = &portclient.ActionPermissions{}
	}
	execute := flattenActionPermissionsSide(permissions.Execute, stored.Execute)
	approve := flattenActionPermissionsSide(permissions.Approve, stored.Approve)
	return execute.executeModel(), approve.approveModel()
}

func actionPermissionsSetEntries(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	var entries []string
	diags := set.ElementsAs(ctx, &entries, false)
	return actionPermissionsNormalize(entries), diags
}

// actionPermissionsKeyEqual reports whether two non-null values of a key are equal: set equality for lists,
// equality for the flag, semantic JSON equality for the policy.
func actionPermissionsKeyEqual(ctx context.Context, key string, a, b actionPermissionsSide) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	switch key {
	case "users", "roles", "teams":
		sets := map[string][2]types.Set{"users": {a.Users, b.Users}, "roles": {a.Roles, b.Roles}, "teams": {a.Teams, b.Teams}}[key]
		left, leftDiags := actionPermissionsSetEntries(ctx, sets[0])
		right, rightDiags := actionPermissionsSetEntries(ctx, sets[1])
		diags.Append(leftDiags...)
		diags.Append(rightDiags...)
		return slices.Equal(left, right), diags
	case "ownedByTeam":
		return a.OwnedByTeam.ValueBool() == b.OwnedByTeam.ValueBool(), diags
	default:
		equal, semDiags := a.Policy.StringSemanticEquals(ctx, b.Policy)
		diags.Append(semDiags...)
		return equal, diags
	}
}

// actionPermissionsBuildPatch builds the PATCH body of a write: the sparse set of owned keys that changed.
// Every key that the plan sets is sent when it differs from the prior state (Create has none, so every set key
// is sent). A key that the plan does not set is never sent, except that a policy removed from the configuration
// is sent as null when the previous ownership record had it. An empty list is sent as [].
func actionPermissionsBuildPatch(ctx context.Context, plan actionPermissionsResourceModel, prior *actionPermissionsResourceModel, record *actionPermissionsOwned) (portclient.ActionPermissionsPatch, diag.Diagnostics) {
	var diags diag.Diagnostics
	var patch portclient.ActionPermissionsPatch
	for _, name := range actionPermissionsSideNames {
		planned := plan.side(name)
		before := nullActionPermissionsSide()
		if prior != nil {
			before = prior.side(name)
		}
		side := &portclient.ActionPermissionsSidePatch{}
		for _, key := range actionPermissionsSideKeys(name) {
			if planned.isNull(key) {
				if key == "policy" && record != nil && slices.Contains(record.side(name), "policy") {
					side.Policy = portclient.ActionPermissionsPolicy(nil)
				}
				continue
			}
			if planned.unknown(key) {
				diags.AddAttributeError(path.Root(name).AtName(actionPermissionsAttributeName(key)), "Unknown action permissions",
					"The configured value must be known before it can be written.")
				continue
			}
			if !before.isNull(key) {
				equal, eqDiags := actionPermissionsKeyEqual(ctx, key, planned, before)
				diags.Append(eqDiags...)
				if equal {
					continue
				}
			}
			diags.Append(setActionPermissionsPatchKey(ctx, side, key, planned)...)
		}
		if isEmptyActionPermissionsSidePatch(side) {
			continue
		}
		if name == "execute" {
			patch.Execute = side
		} else {
			patch.Approve = side
		}
	}
	return patch, diags
}

// setActionPermissionsPatchKey writes the planned value of a key into a side of a patch.
func setActionPermissionsPatchKey(ctx context.Context, side *portclient.ActionPermissionsSidePatch, key string, planned actionPermissionsSide) diag.Diagnostics {
	var diags diag.Diagnostics
	switch key {
	case "users", "roles", "teams":
		set := map[string]types.Set{"users": planned.Users, "roles": planned.Roles, "teams": planned.Teams}[key]
		entries, setDiags := actionPermissionsSetEntries(ctx, set)
		diags.Append(setDiags...)
		list := portclient.ActionPermissionsList(entries)
		switch key {
		case "users":
			side.Users = list
		case "roles":
			side.Roles = list
		default:
			side.Teams = list
		}
	case "ownedByTeam":
		value := planned.OwnedByTeam.ValueBool()
		side.OwnedByTeam = &value
	default:
		side.Policy = portclient.ActionPermissionsPolicy([]byte(planned.Policy.ValueString()))
	}
	return diags
}

// actionPermissionsCompletePatch turns the sparse patch of the changed keys into the body that is sent (a
// read-modify-write). For each side that the patch carries, the body holds every key the plan sets
// (owned keys, changed or not) and, for each other key, the value Port holds now (current, read just before the
// write), so that a write to one key of a side can neither clear a configured key that did not change (for example
// the policy) nor a key that another writer set. A side the patch does not carry is not touched. A key the patch
// already carries, including a policy that is cleared with null, is kept as it is.
func actionPermissionsCompletePatch(ctx context.Context, plan actionPermissionsResourceModel, patch portclient.ActionPermissionsPatch, current *portclient.ActionPermissions) (portclient.ActionPermissionsPatch, diag.Diagnostics) {
	var diags diag.Diagnostics
	if current == nil {
		current = &portclient.ActionPermissions{}
	}
	for _, name := range actionPermissionsSideNames {
		side, held := patch.Execute, current.Execute
		if name == "approve" {
			side, held = patch.Approve, current.Approve
		}
		if side == nil {
			continue
		}
		planned := plan.side(name)
		for _, key := range actionPermissionsSideKeys(name) {
			if actionPermissionsPatchHasKey(side, key) {
				continue
			}
			if !planned.isNull(key) && !planned.unknown(key) {
				diags.Append(setActionPermissionsPatchKey(ctx, side, key, planned)...)
				continue
			}
			copyActionPermissionsHeldKey(side, key, held)
		}
	}
	return patch, diags
}

func actionPermissionsPatchHasKey(side *portclient.ActionPermissionsSidePatch, key string) bool {
	switch key {
	case "users":
		return side.Users != nil
	case "roles":
		return side.Roles != nil
	case "teams":
		return side.Teams != nil
	case "ownedByTeam":
		return side.OwnedByTeam != nil
	default:
		return side.Policy != nil
	}
}

// copyActionPermissionsHeldKey copies the value Port holds for a key that the configuration does not own into a
// side of a patch, verbatim. A key Port holds no value for (an empty list, false, no policy) is left out: Port
// answers the same for it whether it is sent or not.
func copyActionPermissionsHeldKey(side *portclient.ActionPermissionsSidePatch, key string, held portclient.ActionPermissionsSide) {
	switch key {
	case "users":
		if len(held.Users) > 0 {
			side.Users = portclient.ActionPermissionsList(held.Users)
		}
	case "roles":
		if len(held.Roles) > 0 {
			side.Roles = portclient.ActionPermissionsList(held.Roles)
		}
	case "teams":
		if len(held.Teams) > 0 {
			side.Teams = portclient.ActionPermissionsList(held.Teams)
		}
	case "ownedByTeam":
		if held.OwnedByTeam {
			value := true
			side.OwnedByTeam = &value
		}
	default:
		if !actionPermissionsPolicyValue(held.Policy).IsNull() {
			side.Policy = portclient.ActionPermissionsPolicy(bytes.TrimSpace(held.Policy))
		}
	}
}

func (s actionPermissionsSide) unknown(key string) bool {
	switch key {
	case "users":
		return s.Users.IsUnknown()
	case "roles":
		return s.Roles.IsUnknown()
	case "teams":
		return s.Teams.IsUnknown()
	case "ownedByTeam":
		return s.OwnedByTeam.IsUnknown()
	default:
		return s.Policy.IsUnknown()
	}
}

// actionPermissionsSentKeys lists the keys of a patch as side.attribute paths, sorted.
func actionPermissionsSentKeys(patch portclient.ActionPermissionsPatch) []string {
	var out []string
	add := func(side string, p *portclient.ActionPermissionsSidePatch) {
		if p == nil {
			return
		}
		for _, entry := range []struct {
			key  string
			sent bool
		}{
			{"users", p.Users != nil}, {"roles", p.Roles != nil}, {"teams", p.Teams != nil},
			{"ownedByTeam", p.OwnedByTeam != nil}, {"policy", p.Policy != nil},
		} {
			if entry.sent {
				out = append(out, side+"."+actionPermissionsAttributeName(entry.key))
			}
		}
	}
	add("execute", patch.Execute)
	add("approve", patch.Approve)
	return out
}

// actionPermissionsMismatches compares every key that the plan sets with what Port returned after the write.
// Port may reject, drop or normalize a value (for example ownedByTeam on an action that is not DAY-2 or DELETE);
// the mismatch is reported on the attribute instead of as an opaque inconsistent-result error.
func actionPermissionsMismatches(ctx context.Context, plan actionPermissionsResourceModel, stored actionPermissionsResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, name := range actionPermissionsSideNames {
		planned, got := plan.side(name), stored.side(name)
		for _, key := range actionPermissionsSideKeys(name) {
			if planned.isNull(key) || planned.unknown(key) {
				continue
			}
			equal := false
			if !got.isNull(key) {
				var eqDiags diag.Diagnostics
				equal, eqDiags = actionPermissionsKeyEqual(ctx, key, planned, got)
				diags.Append(eqDiags...)
			}
			if !equal {
				diags.AddAttributeError(
					path.Root(name).AtName(actionPermissionsAttributeName(key)),
					"Port stored different action permissions",
					fmt.Sprintf("The configured %s.%s is %s but Port returned %s. Port may reject, drop or normalize values it does not support for this action.",
						name, actionPermissionsAttributeName(key), actionPermissionsDescribe(key, planned), actionPermissionsDescribe(key, got)),
				)
			}
		}
	}
	return diags
}

// actionPermissionsDescribe renders one key of a side for a diagnostic.
func actionPermissionsDescribe(key string, side actionPermissionsSide) string {
	switch key {
	case "users", "roles", "teams":
		set := map[string]types.Set{"users": side.Users, "roles": side.Roles, "teams": side.Teams}[key]
		if set.IsNull() {
			return "unset"
		}
		var entries []string
		for _, element := range set.Elements() {
			if text, ok := element.(types.String); ok {
				entries = append(entries, text.ValueString())
			}
		}
		sort.Strings(entries)
		return "[" + strings.Join(entries, ", ") + "]"
	case "ownedByTeam":
		if side.OwnedByTeam.IsNull() {
			return "unset"
		}
		return fmt.Sprintf("%t", side.OwnedByTeam.ValueBool())
	default:
		if side.Policy.IsNull() {
			return "unset"
		}
		return side.Policy.ValueString()
	}
}
