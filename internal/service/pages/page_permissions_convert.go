// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	// pagePermissionsOwnedKey is the private state key of the ownership record.
	pagePermissionsOwnedKey = "page_permissions_owned"
	// pagePermissionsOwnedVersion is the version of the record format.
	pagePermissionsOwnedVersion = 1
)

var (
	pagePermissionsScopeNames = []string{"read", "update"}
	pagePermissionsListNames  = []string{"users", "roles", "teams"}
)

// pagePermissionsScopeValues holds the entries of the three lists of a scope. Every list is a sorted
// slice without duplicates and is never nil.
type pagePermissionsScopeValues struct {
	Users, Roles, Teams []string
}

// pagePermissionsValues is the permissions of a page, as the one flatten of Create, Read, Update, import
// and the data source produces it.
type pagePermissionsValues struct {
	Read, Update pagePermissionsScopeValues
}

func (v pagePermissionsScopeValues) list(name string) []string {
	switch name {
	case "users":
		return v.Users
	case "roles":
		return v.Roles
	default:
		return v.Teams
	}
}

func (v pagePermissionsValues) scope(name string) pagePermissionsScopeValues {
	if name == "read" {
		return v.Read
	}
	return v.Update
}

// pagePermissionsNormalize returns the entries sorted and without duplicates, never nil.
// Case is kept: Port treats user and team names as written.
func pagePermissionsNormalize(entries []string) []string {
	out := make([]string, 0, len(entries))
	out = append(out, entries...)
	sort.Strings(out)
	return slices.Compact(out)
}

func flattenPagePermissionsScope(scope *portclient.PagePermissionsScope) pagePermissionsScopeValues {
	if scope == nil {
		scope = &portclient.PagePermissionsScope{}
	}
	return pagePermissionsScopeValues{
		Users: pagePermissionsNormalize(scope.Users),
		Roles: pagePermissionsNormalize(scope.Roles),
		Teams: pagePermissionsNormalize(scope.Teams),
	}
}

// flattenPagePermissions maps a Port response to values. A missing permissions object, scope or list is
// an empty list, never null.
func flattenPagePermissions(permissions *portclient.PagePermissions) pagePermissionsValues {
	if permissions == nil {
		permissions = &portclient.PagePermissions{}
	}
	return pagePermissionsValues{
		Read:   flattenPagePermissionsScope(permissions.Read),
		Update: flattenPagePermissionsScope(permissions.Update),
	}
}

func pagePermissionsSet(entries []string) types.Set {
	elements := make([]attr.Value, len(entries))
	for i, entry := range entries {
		elements[i] = types.StringValue(entry)
	}
	return types.SetValueMust(types.StringType, elements)
}

// pagePermissionsAllScope is the scope with all three lists known (import mode and the data source).
func pagePermissionsAllScope(values pagePermissionsScopeValues) pagePermissionsScopeModel {
	return pagePermissionsScopeModel{
		Users: pagePermissionsSet(values.Users),
		Roles: pagePermissionsSet(values.Roles),
		Teams: pagePermissionsSet(values.Teams),
	}
}

// pagePermissionsOwnedScope is the scope with the owned lists known and the others null.
func pagePermissionsOwnedScope(values pagePermissionsScopeValues, owned []string) *pagePermissionsScopeModel {
	scope := &pagePermissionsScopeModel{
		Users: types.SetNull(types.StringType),
		Roles: types.SetNull(types.StringType),
		Teams: types.SetNull(types.StringType),
	}
	for _, name := range owned {
		switch name {
		case "users":
			scope.Users = pagePermissionsSet(values.Users)
		case "roles":
			scope.Roles = pagePermissionsSet(values.Roles)
		case "teams":
			scope.Teams = pagePermissionsSet(values.Teams)
		}
	}
	return scope
}

func (s *pagePermissionsScopeModel) set(name string) types.Set {
	switch name {
	case "users":
		return s.Users
	case "roles":
		return s.Roles
	default:
		return s.Teams
	}
}

func (m pagePermissionsResourceModel) scope(name string) *pagePermissionsScopeModel {
	if name == "read" {
		return m.Read
	}
	return m.Update
}

// pagePermissionsRecord is the private state record of the owned lists: a key present in scopes means that
// scope object is configured, its array holds the configured lists, sorted. It is written only by a
// successful Create or Update, because a plan persists no provider data.
type pagePermissionsRecord struct {
	Version int                 `json:"v"`
	Scopes  map[string][]string `json:"scopes"`
}

// pagePermissionsRecordFromModel records the configured shape of a plan or state.
func pagePermissionsRecordFromModel(model pagePermissionsResourceModel) pagePermissionsRecord {
	record := pagePermissionsRecord{Version: pagePermissionsOwnedVersion, Scopes: map[string][]string{}}
	for _, name := range pagePermissionsScopeNames {
		scope := model.scope(name)
		if scope == nil {
			continue
		}
		lists := []string{}
		for _, list := range pagePermissionsListNames {
			if value := scope.set(list); !value.IsNull() {
				lists = append(lists, list)
			}
		}
		sort.Strings(lists)
		record.Scopes[name] = lists
	}
	return record
}

func (r pagePermissionsRecord) encode() ([]byte, error) { return json.Marshal(r) }

// pagePermissionsReadRecord reads the record from private state. A nil record with no diagnostics means
// there is none: the resource was just imported, or the record was lost (import mode).
func pagePermissionsReadRecord(ctx context.Context, private interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}) (*pagePermissionsRecord, diag.Diagnostics) {
	var diags diag.Diagnostics
	if private == nil {
		return nil, diags
	}
	raw, getDiags := private.GetKey(ctx, pagePermissionsOwnedKey)
	diags.Append(getDiags...)
	if diags.HasError() || len(raw) == 0 {
		return nil, diags
	}
	var record pagePermissionsRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		diags.AddError("Invalid page permissions ownership record", "Cannot tell which lists this resource owns: "+err.Error()+". Remove the resource from state and import it again.")
		return nil, diags
	}
	if record.Version != pagePermissionsOwnedVersion {
		diags.AddError("Invalid page permissions ownership record", fmt.Sprintf("Unsupported record version %d. Remove the resource from state and import it again.", record.Version))
		return nil, diags
	}
	if record.Scopes == nil {
		record.Scopes = map[string][]string{}
	}
	return &record, diags
}

// pagePermissionsWriteRecord stores the record in private state.
func pagePermissionsWriteRecord(ctx context.Context, private interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}, record pagePermissionsRecord) diag.Diagnostics {
	var diags diag.Diagnostics
	if private == nil {
		diags.AddError("Missing private state", "Cannot record which page permission lists this resource owns.")
		return diags
	}
	raw, err := record.encode()
	if err != nil {
		diags.AddError("Invalid page permissions ownership record", err.Error())
		return diags
	}
	diags.Append(private.SetKey(ctx, pagePermissionsOwnedKey, raw)...)
	return diags
}

// pagePermissionsProject builds the resource state for the page: the owned projection when a record exists,
// else import mode (every list of both scopes known).
func pagePermissionsProject(values pagePermissionsValues, record *pagePermissionsRecord) (read, update *pagePermissionsScopeModel) {
	if record == nil {
		r, u := pagePermissionsAllScope(values.Read), pagePermissionsAllScope(values.Update)
		return &r, &u
	}
	if lists, ok := record.Scopes["read"]; ok {
		read = pagePermissionsOwnedScope(values.Read, lists)
	}
	if lists, ok := record.Scopes["update"]; ok {
		update = pagePermissionsOwnedScope(values.Update, lists)
	}
	return read, update
}

// pagePermissionsSetEntries returns the entries of a configured set, normalized. The second result is false
// for a null set; an unknown set is reported as an error by the caller before this is used.
func pagePermissionsSetEntries(ctx context.Context, set types.Set) ([]string, bool, diag.Diagnostics) {
	if set.IsNull() {
		return nil, false, nil
	}
	var entries []string
	diags := set.ElementsAs(ctx, &entries, false)
	return pagePermissionsNormalize(entries), true, diags
}

// pagePermissionsSelection says which lists a write sends, as scope -> list -> entries.
type pagePermissionsSelection map[string]map[string][]string

func (s pagePermissionsSelection) add(scope, list string, entries []string) {
	if s[scope] == nil {
		s[scope] = map[string][]string{}
	}
	s[scope][list] = entries
}

func (s pagePermissionsSelection) sent(scope, list string) bool {
	_, ok := s[scope][list]
	return ok
}

// pagePermissionsSelect decides which configured lists to send. With no prior state (Create) every configured
// list is sent. With a prior state (Update) a configured list is sent when its planned entries differ from the
// prior ones; a prior null counts as different. A list that is not configured is never sent.
func pagePermissionsSelect(ctx context.Context, plan pagePermissionsResourceModel, prior *pagePermissionsResourceModel) (pagePermissionsSelection, diag.Diagnostics) {
	var diags diag.Diagnostics
	selection := pagePermissionsSelection{}
	for _, name := range pagePermissionsScopeNames {
		scope := plan.scope(name)
		if scope == nil {
			continue
		}
		for _, list := range pagePermissionsListNames {
			planned := scope.set(list)
			if planned.IsNull() {
				continue
			}
			if planned.IsUnknown() {
				diags.AddAttributeError(path.Root(name).AtName(list), "Unknown page permissions", "The configured list must be known before it can be written.")
				continue
			}
			entries, _, entryDiags := pagePermissionsSetEntries(ctx, planned)
			diags.Append(entryDiags...)
			if prior != nil {
				if before := prior.scope(name); before != nil {
					previous, configured, priorDiags := pagePermissionsSetEntries(ctx, before.set(list))
					diags.Append(priorDiags...)
					if configured && slices.Equal(entries, previous) {
						continue
					}
				}
			}
			selection.add(name, list, entries)
		}
	}
	return selection, diags
}

// pagePermissionsPatch builds the PATCH body of a selection. Unselected lists are left out; an empty
// selected list is sent as [].
func pagePermissionsPatch(selection pagePermissionsSelection) portclient.PagePermissionsPatch {
	var patch portclient.PagePermissionsPatch
	for _, name := range pagePermissionsScopeNames {
		lists := selection[name]
		if len(lists) == 0 {
			continue
		}
		scope := &portclient.PagePermissionsScopePatch{}
		if entries, ok := lists["users"]; ok {
			scope.Users = portclient.PagePermissionsList(entries)
		}
		if entries, ok := lists["roles"]; ok {
			scope.Roles = portclient.PagePermissionsList(entries)
		}
		if entries, ok := lists["teams"]; ok {
			scope.Teams = portclient.PagePermissionsList(entries)
		}
		if name == "read" {
			patch.Read = scope
		} else {
			patch.Update = scope
		}
	}
	return patch
}

// pagePermissionsStateAfterWrite builds the resource state after a write: every configured list takes
// Port's response when it was sent and the planned value otherwise (equal to the last refresh).
func pagePermissionsStateAfterWrite(plan pagePermissionsResourceModel, selection pagePermissionsSelection, stored pagePermissionsValues) pagePermissionsResourceModel {
	state := plan
	for _, name := range pagePermissionsScopeNames {
		scope := plan.scope(name)
		if scope == nil {
			continue
		}
		next := *scope
		for _, list := range pagePermissionsListNames {
			if scope.set(list).IsNull() || !selection.sent(name, list) {
				continue
			}
			value := pagePermissionsSet(stored.scope(name).list(list))
			switch list {
			case "users":
				next.Users = value
			case "roles":
				next.Roles = value
			default:
				next.Teams = value
			}
		}
		if name == "read" {
			state.Read = &next
		} else {
			state.Update = &next
		}
	}
	return state
}

// pagePermissionsMismatches reports every sent list whose stored entries differ from the planned ones
// (Port rejected, dropped or normalized something).
func pagePermissionsMismatches(selection pagePermissionsSelection, stored pagePermissionsValues) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, name := range pagePermissionsScopeNames {
		for _, list := range pagePermissionsListNames {
			planned, ok := selection[name][list]
			if !ok {
				continue
			}
			got := stored.scope(name).list(list)
			if slices.Equal(planned, got) {
				continue
			}
			diags.AddAttributeError(
				path.Root(name).AtName(list),
				"Port stored different page permissions",
				fmt.Sprintf("The configured %s.%s is [%s] but Port stored [%s]. Port may reject, drop or normalize users, roles or teams that do not exist.",
					name, list, strings.Join(planned, ", "), strings.Join(got, ", ")),
			)
		}
	}
	return diags
}

// pagePermissionsSentPaths lists the sent lists as scope.list paths, sorted.
func pagePermissionsSentPaths(selection pagePermissionsSelection) []string {
	var paths []string
	for _, name := range pagePermissionsScopeNames {
		for _, list := range pagePermissionsListNames {
			if selection.sent(name, list) {
				paths = append(paths, name+"."+list)
			}
		}
	}
	return paths
}

// pagePermissionsWriteErrorPath returns the attribute path a rejected write is attributed to: the one list
// when exactly one was sent, else the scope when every sent list is in one scope. The second result is false
// when no single path fits.
func pagePermissionsWriteErrorPath(selection pagePermissionsSelection) (path.Path, bool) {
	paths := pagePermissionsSentPaths(selection)
	if len(paths) == 1 {
		parts := strings.SplitN(paths[0], ".", 2)
		return path.Root(parts[0]).AtName(parts[1]), true
	}
	scopes := map[string]bool{}
	for _, p := range paths {
		scopes[strings.SplitN(p, ".", 2)[0]] = true
	}
	if len(scopes) == 1 {
		for name := range scopes {
			return path.Root(name), true
		}
	}
	return path.Empty(), false
}

// pagePermissionsStateLists names the lists a state holds, as scope.list paths, for the destroy warning.
func pagePermissionsStateLists(state pagePermissionsResourceModel) []string {
	var paths []string
	for _, name := range pagePermissionsScopeNames {
		scope := state.scope(name)
		if scope == nil {
			continue
		}
		for _, list := range pagePermissionsListNames {
			if !scope.set(list).IsNull() {
				paths = append(paths, name+"."+list)
			}
		}
	}
	return paths
}
