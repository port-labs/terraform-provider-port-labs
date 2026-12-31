// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func testPagePermissionsDecode(t *testing.T, body string) *portclient.PagePermissions {
	t.Helper()
	var envelope struct {
		Permissions *portclient.PagePermissions `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Permissions
}

func TestPagePermissionsFlatten_Parity(t *testing.T) {
	// The PATCH response and the GET response of one object, with lists in another order, a duplicate,
	// a missing list and a missing scope, flatten to equal values.
	patchResponse := `{"ok":true,"permissions":{"read":{"users":["b@example.com","a@example.com"],"roles":["Member","Admin"]},"update":{"teams":["t"]}}}`
	getResponse := `{"ok":true,"permissions":{"update":{"teams":["t","t"]},"read":{"roles":["Admin","Member","Admin"],"users":["a@example.com","b@example.com"]}}}`
	a := flattenPagePermissions(testPagePermissionsDecode(t, patchResponse))
	b := flattenPagePermissions(testPagePermissionsDecode(t, getResponse))
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("PATCH and GET responses must flatten equal:\n%+v\n%+v", a, b)
	}
	want := pagePermissionsValues{
		Read:   pagePermissionsScopeValues{Users: []string{"a@example.com", "b@example.com"}, Roles: []string{"Admin", "Member"}, Teams: []string{}},
		Update: pagePermissionsScopeValues{Users: []string{}, Roles: []string{}, Teams: []string{"t"}},
	}
	if !reflect.DeepEqual(a, want) {
		t.Fatalf("got %+v, want %+v", a, want)
	}

	// A missing permissions object, scope or list is an empty list, never nil.
	empty := flattenPagePermissions(nil)
	for _, scope := range []pagePermissionsScopeValues{empty.Read, empty.Update} {
		if scope.Users == nil || scope.Roles == nil || scope.Teams == nil || len(scope.Users)+len(scope.Roles)+len(scope.Teams) != 0 {
			t.Fatalf("missing lists must be empty and not nil: %+v", scope)
		}
	}

	// The owned projection keeps only the recorded lists; the all projection has six known sets.
	record := &pagePermissionsRecord{Version: 1, Scopes: map[string][]string{"read": {"roles"}, "update": {}}}
	read, update := pagePermissionsProject(a, record)
	if read == nil || update == nil || read.Roles.IsNull() || !read.Users.IsNull() || !read.Teams.IsNull() {
		t.Fatalf("owned projection of read: %+v", read)
	}
	if !update.Users.IsNull() || !update.Roles.IsNull() || !update.Teams.IsNull() {
		t.Fatalf("owned projection of update: %+v", update)
	}
	onlyRead, onlyUpdate := pagePermissionsProject(a, &pagePermissionsRecord{Version: 1, Scopes: map[string][]string{"read": {"users"}}})
	if onlyRead == nil || onlyUpdate != nil {
		t.Fatal("a scope that is not in the record is null")
	}
	allRead, allUpdate := pagePermissionsProject(a, nil)
	for _, set := range []types.Set{allRead.Users, allRead.Roles, allRead.Teams, allUpdate.Users, allUpdate.Roles, allUpdate.Teams} {
		if set.IsNull() || set.IsUnknown() {
			t.Fatal("import mode makes all six lists known")
		}
	}
}

// testPagePermissionsPrivate is a private state store for the record tests.
type testPagePermissionsPrivate map[string][]byte

func (p testPagePermissionsPrivate) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return p[key], nil
}

func (p testPagePermissionsPrivate) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	p[key] = value
	return nil
}

func testPagePermissionsModel(read, update *pagePermissionsScopeModel) pagePermissionsResourceModel {
	return pagePermissionsResourceModel{PageIdentifier: types.StringValue("example-page"), Read: read, Update: update}
}

func testPagePermissionsScope(users, roles, teams []string) *pagePermissionsScopeModel {
	scope := &pagePermissionsScopeModel{Users: types.SetNull(types.StringType), Roles: types.SetNull(types.StringType), Teams: types.SetNull(types.StringType)}
	if users != nil {
		scope.Users = pagePermissionsSet(users)
	}
	if roles != nil {
		scope.Roles = pagePermissionsSet(roles)
	}
	if teams != nil {
		scope.Teams = pagePermissionsSet(teams)
	}
	return scope
}

func TestPagePermissionsOwnershipRecord(t *testing.T) {
	ctx := context.Background()

	// Round trip.
	store := testPagePermissionsPrivate{}
	model := testPagePermissionsModel(testPagePermissionsScope(nil, []string{"Admin"}, nil), testPagePermissionsScope([]string{}, nil, []string{"t"}))
	record := pagePermissionsRecordFromModel(model)
	if diags := pagePermissionsWriteRecord(ctx, store, record); diags.HasError() {
		t.Fatal(diags)
	}
	if got := string(store[pagePermissionsOwnedKey]); got != `{"v":1,"scopes":{"read":["roles"],"update":["teams","users"]}}` {
		t.Fatalf("record %s", got)
	}
	back, diags := pagePermissionsReadRecord(ctx, store)
	if diags.HasError() || back == nil || !reflect.DeepEqual(*back, record) {
		t.Fatalf("round trip: %+v %v", back, diags)
	}

	// A scope object with no list configured is recorded as an empty array.
	empty := pagePermissionsRecordFromModel(testPagePermissionsModel(testPagePermissionsScope(nil, nil, nil), nil))
	raw, _ := empty.encode()
	if string(raw) != `{"v":1,"scopes":{"read":[]}}` {
		t.Fatalf("record of read = {}: %s", raw)
	}
	none := pagePermissionsRecordFromModel(testPagePermissionsModel(nil, nil))
	raw, _ = none.encode()
	if string(raw) != `{"v":1,"scopes":{}}` {
		t.Fatalf("record of no scopes: %s", raw)
	}

	// Corrupt JSON and another version are errors; an absent record is import mode.
	for name, value := range map[string]string{"corrupt": "{", "version 2": `{"v":2,"scopes":{}}`} {
		bad := testPagePermissionsPrivate{pagePermissionsOwnedKey: []byte(value)}
		if rec, diags := pagePermissionsReadRecord(ctx, bad); !diags.HasError() || rec != nil {
			t.Errorf("%s: want an error diagnostic, got %+v %v", name, rec, diags)
		}
	}
	if rec, diags := pagePermissionsReadRecord(ctx, testPagePermissionsPrivate{}); rec != nil || diags.HasError() {
		t.Fatalf("absent record: %+v %v", rec, diags)
	}
	if rec, diags := pagePermissionsReadRecord(ctx, nil); rec != nil || diags.HasError() {
		t.Fatalf("no private store: %+v %v", rec, diags)
	}
}

func TestPagePermissionsPatchSelection(t *testing.T) {
	ctx := context.Background()
	type tc struct {
		name        string
		plan, prior *pagePermissionsResourceModel
		want        string // the PATCH body, "" for no request
	}
	m := func(read, update *pagePermissionsScopeModel) *pagePermissionsResourceModel {
		model := testPagePermissionsModel(read, update)
		return &model
	}
	cases := []tc{
		{"create sends every configured list", m(testPagePermissionsScope(nil, []string{"Admin"}, nil), testPagePermissionsScope([]string{}, nil, nil)), nil,
			`{"read":{"roles":["Admin"]},"update":{"users":[]}}`},
		{"create with nothing configured sends nothing", m(nil, nil), nil, ""},
		{"create with read = {} sends nothing", m(testPagePermissionsScope(nil, nil, nil), nil), nil, ""},
		{"a changed list is sent in full, an unchanged one is not",
			m(testPagePermissionsScope(nil, []string{"Admin", "Member"}, []string{"t"}), nil),
			m(testPagePermissionsScope(nil, []string{"Admin"}, []string{"t"}), nil),
			`{"read":{"roles":["Admin","Member"]}}`},
		{"a newly configured list (prior null) is sent",
			m(testPagePermissionsScope(nil, []string{"Admin"}, nil), nil),
			m(nil, nil),
			`{"read":{"roles":["Admin"]}}`},
		{"a list removed from the configuration is not sent",
			m(testPagePermissionsScope(nil, []string{"Admin"}, nil), nil),
			m(testPagePermissionsScope([]string{"a@example.com"}, []string{"Admin"}, nil), nil),
			""},
		{"import mode prior equal to the plan sends nothing",
			m(testPagePermissionsScope(nil, []string{"Admin"}, nil), nil),
			m(testPagePermissionsScope([]string{}, []string{"Admin"}, []string{}), testPagePermissionsScope([]string{}, []string{}, []string{})),
			""},
		{"emptying a list sends []",
			m(testPagePermissionsScope([]string{}, nil, nil), nil),
			m(testPagePermissionsScope([]string{"a@example.com"}, nil, nil), nil),
			`{"read":{"users":[]}}`},
		{"order is not a change",
			m(testPagePermissionsScope(nil, []string{"Member", "Admin"}, nil), nil),
			m(testPagePermissionsScope(nil, []string{"Admin", "Member"}, nil), nil),
			""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			selection, diags := pagePermissionsSelect(ctx, *c.plan, c.prior)
			if diags.HasError() {
				t.Fatal(diags)
			}
			patch := pagePermissionsPatch(selection)
			if c.want == "" {
				if !patch.Empty() {
					t.Fatalf("want no request, got %+v", selection)
				}
				return
			}
			raw, _ := json.Marshal(patch)
			if string(raw) != c.want {
				t.Fatalf("body %s, want %s", raw, c.want)
			}
			if strings.Contains(string(raw), "null") {
				t.Fatal("a body never holds null")
			}
		})
	}
}
