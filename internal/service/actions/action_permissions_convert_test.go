// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func testActionPermissionsStrings(t *testing.T, set types.Set) []string {
	t.Helper()
	if set.IsNull() {
		t.Fatal("the set is null")
	}
	entries, diags := actionPermissionsSetEntries(context.Background(), set)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return entries
}

func TestActionPermissionsFlattenPolicy(t *testing.T) {
	// An empty skeleton (no keys, or an empty queries object and conditions list) is no policy.
	for _, raw := range []string{"", "null", " null ", "{}", " { } ", `{"queries":{},"conditions":[]}`, `{"queries":null,"conditions":null}`, `{"conditions":[]}`} {
		if got := actionPermissionsPolicyValue(json.RawMessage(raw)); !got.IsNull() {
			t.Errorf("policy %q must be null, got %s", raw, got)
		}
	}
	// A policy with one query or one condition is a value, even when the other part is empty.
	for _, raw := range []string{`{"queries":{"a":{}},"conditions":[]}`, `{"queries":{},"conditions":["true"]}`, `{"other":{}}`} {
		if got := actionPermissionsPolicyValue(json.RawMessage(raw)); got.IsNull() {
			t.Errorf("policy %q must not be null", raw)
		}
	}
	got := actionPermissionsPolicyValue(json.RawMessage(`{ "queries": {"b": 1.50, "a": []}, "conditions": ["x"] }`))
	if got.IsNull() || got.ValueString() != `{"conditions":["x"],"queries":{"a":[],"b":1.50}}` {
		t.Errorf("policy must be compact with sorted keys and numbers kept, got %s", got)
	}
}

func TestActionPermissionsFlattenStoredKeys(t *testing.T) {
	side := portclient.ActionPermissionsSide{
		Users: []string{"b", "a", "a"}, Roles: nil, Teams: []string{}, OwnedByTeam: true,
		Policy: json.RawMessage(`{"conditions":["x"],"queries":{}}`),
	}
	flat := flattenActionPermissionsSide(side, []string{"users", "roles", "teams", "ownedByTeam"})
	if got := testActionPermissionsStrings(t, flat.Users); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("users %v: want sorted and without duplicates", got)
	}
	if got := testActionPermissionsStrings(t, flat.Roles); len(got) != 0 {
		t.Errorf("an absent list is the empty set, got %v", got)
	}
	if got := testActionPermissionsStrings(t, flat.Teams); len(got) != 0 {
		t.Errorf("an empty list is the empty set, got %v", got)
	}
	if flat.OwnedByTeam.IsNull() || !flat.OwnedByTeam.ValueBool() {
		t.Errorf("ownedByTeam: %s", flat.OwnedByTeam)
	}
	if !flat.Policy.IsNull() {
		t.Errorf("a policy that is not stored must be null, got %s", flat.Policy)
	}
	if keys := flat.setKeys("execute"); !slices.Equal(keys, []string{"ownedByTeam", "roles", "teams", "users"}) {
		t.Errorf("keys %v", keys)
	}
	// Nothing stored is a null object.
	execute, approve := flattenActionPermissions(&portclient.ActionPermissions{Execute: side}, actionPermissionsOwned{})
	if execute != nil || approve != nil {
		t.Errorf("no stored key must give null objects, got %+v %+v", execute, approve)
	}
	// An absent ownedByTeam is false when stored.
	flat = flattenActionPermissionsSide(portclient.ActionPermissionsSide{}, []string{"ownedByTeam"})
	if flat.OwnedByTeam.IsNull() || flat.OwnedByTeam.ValueBool() {
		t.Errorf("an absent ownedByTeam must be false, got %s", flat.OwnedByTeam)
	}
}

func TestActionPermissionsStoredKeys(t *testing.T) {
	prior := actionPermissionsResourceModel{Execute: &actionPermissionsExecuteModel{
		Users: actionPermissionsSet([]string{"a"}), Roles: types.SetNull(types.StringType), Teams: types.SetNull(types.StringType),
		OwnedByTeam: types.BoolNull(), Policy: jsontypes.NewNormalizedNull(),
	}}
	all := actionPermissionsStoredKeys(nil, prior)
	if !slices.Equal(all.Execute, actionPermissionsExecuteKeys) || !slices.Equal(all.Approve, actionPermissionsApproveKeys) {
		t.Errorf("without a record every key is stored, got %+v", all)
	}
	record := &actionPermissionsOwned{Execute: []string{"roles"}, Approve: []string{}}
	got := actionPermissionsStoredKeys(record, prior)
	if !slices.Equal(got.Execute, []string{"roles", "users"}) || len(got.Approve) != 0 {
		t.Errorf("a record gives the union with the prior state, got %+v", got)
	}
}

func TestActionPermissionsOwnedRecordRoundTrip(t *testing.T) {
	model := actionPermissionsResourceModel{
		Execute: &actionPermissionsExecuteModel{
			Users: types.SetNull(types.StringType), Roles: actionPermissionsSet([]string{"Admin"}), Teams: types.SetNull(types.StringType),
			OwnedByTeam: types.BoolValue(false), Policy: jsontypes.NewNormalizedNull(),
		},
	}
	owned := actionPermissionsOwnedFromModel(model)
	if !slices.Equal(owned.Execute, []string{"ownedByTeam", "roles"}) || owned.Approve == nil || len(owned.Approve) != 0 {
		t.Fatalf("owned %+v", owned)
	}
	raw, err := json.Marshal(owned)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"execute":["ownedByTeam","roles"],"approve":[]}` {
		t.Fatalf("record %s", raw)
	}
}

func testActionPermissionsExecute(roles []string, owned types.Bool, policy string) *actionPermissionsExecuteModel {
	model := &actionPermissionsExecuteModel{
		Users: types.SetNull(types.StringType), Roles: types.SetNull(types.StringType), Teams: types.SetNull(types.StringType),
		OwnedByTeam: owned, Policy: jsontypes.NewNormalizedNull(),
	}
	if roles != nil {
		model.Roles = actionPermissionsSet(roles)
	}
	if policy != "" {
		model.Policy = jsontypes.NewNormalizedValue(policy)
	}
	return model
}

func TestActionPermissionsBuildPatch(t *testing.T) {
	ctx := context.Background()
	marshal := func(patch portclient.ActionPermissionsPatch) string {
		raw, err := json.Marshal(patch)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	build := func(plan actionPermissionsResourceModel, prior *actionPermissionsResourceModel, record *actionPermissionsOwned) string {
		patch, diags := actionPermissionsBuildPatch(ctx, plan, prior, record)
		if diags.HasError() {
			t.Fatal(diags)
		}
		return marshal(patch)
	}

	plan := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolValue(true), testActionPermissionsPolicy)}
	if got := build(plan, nil, nil); !strings.HasPrefix(got, `{"execute":{"roles":["Admin"],"ownedByTeam":true,"policy":{`) {
		t.Errorf("create body %s", got)
	}

	// The same values again send nothing, even when the policy is written differently.
	prior := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolValue(true), testActionPermissionsPolicySpaced)}
	if got := build(plan, &prior, &actionPermissionsOwned{Execute: []string{"ownedByTeam", "policy", "roles"}}); got != "{}" {
		t.Errorf("an unchanged plan sends nothing, got %s", got)
	}

	// A changed key is sent alone.
	changed := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin", "Member"}, types.BoolValue(true), testActionPermissionsPolicy)}
	if got := build(changed, &prior, nil); got != `{"execute":{"roles":["Admin","Member"]}}` {
		t.Errorf("changed body %s", got)
	}

	// A key that the plan does not set is never sent, unless it is an owned policy.
	dropped := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolNull(), "")}
	if got := build(dropped, &prior, &actionPermissionsOwned{Execute: []string{"ownedByTeam", "roles"}}); got != "{}" {
		t.Errorf("a dropped key that was not an owned policy sends nothing, got %s", got)
	}
	if got := build(dropped, &prior, &actionPermissionsOwned{Execute: []string{"ownedByTeam", "policy", "roles"}}); got != `{"execute":{"policy":null}}` {
		t.Errorf("a dropped owned policy sends null, got %s", got)
	}
	if got := build(dropped, &prior, nil); got != "{}" {
		t.Errorf("without a record nothing is owned, got %s", got)
	}

	// An unknown value is an attribute error.
	unknown := actionPermissionsResourceModel{Execute: testActionPermissionsExecute(nil, types.BoolUnknown(), "")}
	if _, diags := actionPermissionsBuildPatch(ctx, unknown, nil, nil); !diags.HasError() {
		t.Error("an unknown value must be an error")
	}
}

// TestActionPermissionsCompletePatch: the body of a write carries each side it names whole: every key the
// plan sets, and the value Port holds now for every other key; a side the patch does not name stays out; a policy
// that is cleared stays null.
func TestActionPermissionsCompletePatch(t *testing.T) {
	ctx := context.Background()
	complete := func(plan actionPermissionsResourceModel, prior *actionPermissionsResourceModel, record *actionPermissionsOwned, held *portclient.ActionPermissions) string {
		t.Helper()
		sparse, diags := actionPermissionsBuildPatch(ctx, plan, prior, record)
		if diags.HasError() {
			t.Fatal(diags)
		}
		patch, diags := actionPermissionsCompletePatch(ctx, plan, sparse, held)
		if diags.HasError() {
			t.Fatal(diags)
		}
		raw, err := json.Marshal(patch)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	held := &portclient.ActionPermissions{
		Execute: portclient.ActionPermissionsSide{
			Users: []string{"a@example.com"}, Teams: []string{"t1"}, OwnedByTeam: true,
			Policy: json.RawMessage(testActionPermissionsPolicyOther),
		},
		Approve: portclient.ActionPermissionsSide{Roles: []string{"Admin"}, Policy: json.RawMessage(`{"queries":{},"conditions":[]}`)},
	}

	// A changed role is sent with the configured policy that did not change, and with what Port holds for the keys
	// that are not configured; Port's empty policy skeleton is not copied; the approve side is not named.
	prior := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolNull(), testActionPermissionsPolicy)}
	plan := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin", "Member"}, types.BoolNull(), testActionPermissionsPolicySpaced)}
	got := complete(plan, &prior, nil, held)
	want := `{"execute":{"users":["a@example.com"],"roles":["Admin","Member"],"teams":["t1"],"ownedByTeam":true,"policy":` + testActionPermissionsCompact(t, testActionPermissionsPolicySpaced) + `}}`
	if got != want {
		t.Errorf("complete body: got %s, want %s", got, want)
	}

	// A policy removed from the configuration is sent as null and is not copied back from Port.
	dropped := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolNull(), "")}
	got = complete(dropped, &prior, &actionPermissionsOwned{Execute: []string{"policy", "roles"}}, held)
	if got != `{"execute":{"users":["a@example.com"],"roles":["Admin"],"teams":["t1"],"ownedByTeam":true,"policy":null}}` {
		t.Errorf("removed policy body %s", got)
	}

	// Nothing changed: nothing is sent, whatever Port holds.
	same := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolNull(), testActionPermissionsPolicy)}
	if got := complete(same, &prior, nil, held); got != "{}" {
		t.Errorf("an unchanged plan sends nothing, got %s", got)
	}

	// No answer from Port (nil) leaves only the configured keys.
	if got := complete(plan, &prior, nil, nil); !strings.HasPrefix(got, `{"execute":{"roles":["Admin","Member"],"policy":{`) {
		t.Errorf("without a read only the configured keys are sent, got %s", got)
	}
}

func TestActionPermissionsMismatches(t *testing.T) {
	ctx := context.Background()
	plan := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolValue(true), testActionPermissionsPolicySpaced)}
	same := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolValue(true), testActionPermissionsPolicy)}
	if diags := actionPermissionsMismatches(ctx, plan, same); diags.HasError() {
		t.Errorf("equal values (a semantically equal policy included) must not mismatch: %v", diags)
	}
	other := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Member"}, types.BoolValue(false), testActionPermissionsPolicyOther)}
	if diags := actionPermissionsMismatches(ctx, plan, other); len(diags.Errors()) != 3 {
		t.Errorf("want three mismatches, got %v", diags)
	}
	missing := actionPermissionsResourceModel{}
	if diags := actionPermissionsMismatches(ctx, plan, missing); len(diags.Errors()) != 3 {
		t.Errorf("a key Port does not return is a mismatch, got %v", diags)
	}
}

func TestActionPermissionsIdentifierRule(t *testing.T) {
	for id, want := range map[string]bool{"": false, ".": false, "..": false, "...": true, "a b": false, "a/b": false, "ok-id_1.2": true, "é": true, "a,b": false} {
		if got := validActionPermissionsIdentifier(id); got != want {
			t.Errorf("identifier %q: got %t, want %t", id, got, want)
		}
	}
}

// TestActionPermissionsSettle: a read that still returns the previous values right after a write is repeated until
// it matches the plan; a read that never matches ends after the bounded number of reads and returns the last one.
func TestActionPermissionsSettle(t *testing.T) {
	previous := actionPermissionsReadBackWait
	actionPermissionsReadBackWait = time.Millisecond
	t.Cleanup(func() { actionPermissionsReadBackWait = previous })
	ctx := context.Background()
	plan := actionPermissionsResourceModel{Execute: testActionPermissionsExecute([]string{"Admin"}, types.BoolNull(), "")}
	owned := actionPermissionsOwned{Execute: []string{"roles"}}
	stale := &portclient.ActionPermissions{}
	fresh := &portclient.ActionPermissions{Execute: portclient.ActionPermissionsSide{Roles: []string{"Admin"}}}

	reads := 0
	got := actionPermissionsSettle(ctx, plan, owned, stale, func(context.Context) (*portclient.ActionPermissions, error) {
		reads++
		if reads < 3 {
			return stale, nil
		}
		return fresh, nil
	})
	if got != fresh || reads != 3 {
		t.Errorf("a stale read must be repeated until it matches: got fresh=%t after %d reads", got == fresh, reads)
	}

	reads = 0
	got = actionPermissionsSettle(ctx, plan, owned, stale, func(context.Context) (*portclient.ActionPermissions, error) {
		reads++
		return stale, nil
	})
	if got != stale || reads != actionPermissionsReadBackAttempts-1 {
		t.Errorf("a read that never matches is bounded: got %d reads, want %d", reads, actionPermissionsReadBackAttempts-1)
	}

	reads = 0
	got = actionPermissionsSettle(ctx, plan, owned, fresh, func(context.Context) (*portclient.ActionPermissions, error) {
		reads++
		return stale, nil
	})
	if got != fresh || reads != 0 {
		t.Errorf("a read that matches the plan is not repeated: %d extra reads", reads)
	}

	got = actionPermissionsSettle(ctx, plan, owned, stale, func(context.Context) (*portclient.ActionPermissions, error) {
		return nil, errors.New("boom")
	})
	if got != stale {
		t.Error("a failing read keeps the last answer")
	}
}
