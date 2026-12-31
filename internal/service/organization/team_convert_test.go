// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func teamTestSet(t *testing.T, emails ...string) types.Set {
	t.Helper()
	elems := make([]attr.Value, 0, len(emails))
	for _, e := range emails {
		elems = append(elems, types.StringValue(e))
	}
	set, diags := types.SetValue(types.StringType, elems)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return set
}

func teamTestModel(name string, description *string, users types.Set) teamModel {
	m := teamModel{
		Name: types.StringValue(name), Description: types.StringNull(), Users: users,
		ProviderName: types.StringNull(), CreatedAt: timetypes.NewRFC3339Null(), UpdatedAt: timetypes.NewRFC3339Null(),
	}
	if description != nil {
		m.Description = types.StringValue(*description)
	}
	return m
}

func teamJSONBody(t *testing.T, body map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestTeamFlatten: one flatten for the POST and the GET response, absent values are null, never "null".
func TestTeamFlatten(t *testing.T) {
	var post, get portclient.Team
	postJSON := `{"name":"t","description":"d","provider":"azure","createdAt":"2026-01-02T03:04:05.000Z","updatedAt":"2026-01-03T03:04:05.000Z",
		"users":[{"email":"a@x.io","firstName":"A","lastName":"B","picture":"p","status":"Active"},{"email":"b@x.io","status":"Active"}]}`
	getJSON := `{"name":"t","description":"d","provider":"azure","createdAt":"2026-01-02T03:04:05.000Z","updatedAt":"2026-01-03T03:04:05.000Z",
		"users":[{"email":"b@x.io"},{"email":"a@x.io"}]}`
	if err := json.Unmarshal([]byte(postJSON), &post); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(getJSON), &get); err != nil {
		t.Fatal(err)
	}
	for _, managed := range []bool{true, false} {
		a, diags := flattenTeam(&post, managed)
		if diags.HasError() {
			t.Fatal(diags)
		}
		b, diags := flattenTeam(&get, managed)
		if diags.HasError() {
			t.Fatal(diags)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("managed=%v: POST flatten %+v != GET flatten %+v", managed, a, b)
		}
		if managed != !a.Users.IsNull() {
			t.Errorf("managed=%v: users null = %v", managed, a.Users.IsNull())
		}
	}

	t.Run("absent values are null", func(t *testing.T) {
		for _, raw := range []string{`{"name":"t"}`, `{"name":"t","description":null,"provider":"","users":null}`, `{"name":"t","description":""}`} {
			var team portclient.Team
			if err := json.Unmarshal([]byte(raw), &team); err != nil {
				t.Fatal(err)
			}
			unmanaged, diags := flattenTeam(&team, false)
			if diags.HasError() {
				t.Fatal(diags)
			}
			if !unmanaged.Description.IsNull() || !unmanaged.ProviderName.IsNull() || !unmanaged.CreatedAt.IsNull() ||
				!unmanaged.UpdatedAt.IsNull() || !unmanaged.Users.IsNull() {
				t.Errorf("%s: unmanaged = %+v, want all null", raw, unmanaged)
			}
			managed, _ := flattenTeam(&team, true)
			if managed.Users.IsNull() || len(managed.Users.Elements()) != 0 {
				t.Errorf("%s: managed users = %v, want an empty set", raw, managed.Users)
			}
		}
	})

	t.Run("no null strings", func(t *testing.T) {
		m, _ := flattenTeam(&post, true)
		for _, s := range []string{m.Name.ValueString(), m.Description.ValueString(), m.ProviderName.ValueString()} {
			if s == "null" {
				t.Errorf("a field holds the string \"null\"")
			}
		}
	})

	t.Run("members are deduplicated", func(t *testing.T) {
		team := portclient.Team{Name: "t", Users: []string{"a@x.io", "a@x.io", "b@x.io"}}
		m, _ := flattenTeam(&team, true)
		if got := len(m.Users.Elements()); got != 2 {
			t.Errorf("members = %d, want 2", got)
		}
	})
}

// TestTeamPatchBody: the sparse PATCH body for each state/plan/ownership combination.
func TestTeamPatchBody(t *testing.T) {
	d1, d2 := "one", "two"
	cases := []struct {
		name        string
		plan, state teamModel
		wasOwned    bool
		want        string
		dropped     bool
	}{
		{"description changed", teamTestModel("t", &d2, types.SetNull(types.StringType)), teamTestModel("t", &d1, types.SetNull(types.StringType)), false, `{"description":"two"}`, false},
		{"description removed", teamTestModel("t", nil, types.SetNull(types.StringType)), teamTestModel("t", &d1, types.SetNull(types.StringType)), false, `{"description":null}`, false},
		{"description added", teamTestModel("t", &d1, types.SetNull(types.StringType)), teamTestModel("t", nil, types.SetNull(types.StringType)), false, `{"description":"one"}`, false},
		{"users changed sends the full set", teamTestModel("t", &d1, teamTestSet(t, "b@x.io", "a@x.io")), teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), true, `{"users":["a@x.io","b@x.io"]}`, false},
		{"users cleared", teamTestModel("t", &d1, teamTestSet(t)), teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), true, `{"users":[]}`, false},
		{"users removed from config sends nothing", teamTestModel("t", &d1, types.SetNull(types.StringType)), teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), true, `{}`, true},
		{"users unchanged but not yet owned (after import)", teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), false, `{"users":["a@x.io"]}`, false},
		{"users unset and not owned", teamTestModel("t", &d2, types.SetNull(types.StringType)), teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), false, `{"description":"two"}`, false},
		{"nothing changed", teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), teamTestModel("t", &d1, teamTestSet(t, "a@x.io")), true, `{}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, dropped := teamPatchBody(tc.plan, tc.state, tc.wasOwned)
			if got := teamJSONBody(t, body); got != tc.want {
				t.Errorf("body = %s, want %s", got, tc.want)
			}
			if dropped != tc.dropped {
				t.Errorf("usersDropped = %v, want %v", dropped, tc.dropped)
			}
			if _, ok := body["name"]; ok {
				t.Errorf("name must never be in a PATCH body")
			}
		})
	}
}

func TestTeamCreateBody(t *testing.T) {
	d := "desc"
	cases := []struct {
		name string
		plan teamModel
		want string
	}{
		{"minimal", teamTestModel("t", nil, types.SetNull(types.StringType)), `{"name":"t"}`},
		{"full", teamTestModel("t", &d, teamTestSet(t, "b@x.io", "a@x.io")), `{"description":"desc","name":"t","users":["a@x.io","b@x.io"]}`},
		{"empty users", teamTestModel("t", nil, teamTestSet(t)), `{"name":"t","users":[]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := teamJSONBody(t, teamCreateBody(tc.plan)); got != tc.want {
				t.Errorf("body = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestTeamOwnedKeys(t *testing.T) {
	for _, owned := range []bool{true, false} {
		raw := teamEncodeOwned(owned)
		got, present := teamDecodeOwned(raw)
		if got != owned || !present {
			t.Errorf("round trip of %s = %v, %v", raw, got, present)
		}
	}
	if string(teamEncodeOwned(true)) != `["users"]` || string(teamEncodeOwned(false)) != `[]` {
		t.Errorf("encodings = %s, %s", teamEncodeOwned(true), teamEncodeOwned(false))
	}
	if owned, present := teamDecodeOwned(nil); owned || present {
		t.Errorf("absent key = %v, %v", owned, present)
	}
}

func TestTeamNameValidator(t *testing.T) {
	ctx := context.Background()
	nameAttr := teamResourceSchema().Attributes["name"].(schema.StringAttribute)
	if len(nameAttr.Validators) != 1 {
		t.Fatalf("name has %d validators, want 1", len(nameAttr.Validators))
	}
	check := func(v types.String) bool {
		resp := &validator.StringResponse{}
		nameAttr.Validators[0].ValidateString(ctx, validator.StringRequest{ConfigValue: v}, resp)
		return !resp.Diagnostics.HasError()
	}
	for _, ok := range []string{"ab", "a b", "team-1", "é-x", "Team.Name_1"} {
		if !check(types.StringValue(ok)) {
			t.Errorf("%q rejected, want accepted", ok)
		}
	}
	for _, bad := range []string{"a", " ab", "ab ", "a/b", "a;b", "a#b", "a?b", ""} {
		if check(types.StringValue(bad)) {
			t.Errorf("%q accepted, want rejected", bad)
		}
	}
	if !check(types.StringNull()) || !check(types.StringUnknown()) {
		t.Errorf("null and unknown names must not be validated")
	}
}

func teamStringAttrNames[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// TestTeamSchema_Attributes: the exact attributes of the resource, data source, list and identity schemas.
func TestTeamSchema_Attributes(t *testing.T) {
	want := []string{"created_at", "description", "name", "provider_name", "updated_at", "users"}

	rs := teamResourceSchema()
	if got := teamStringAttrNames(rs.Attributes); !slices.Equal(got, want) {
		t.Errorf("resource attributes = %v, want %v", got, want)
	}
	ds := teamDataSourceSchema()
	if got := teamStringAttrNames(ds.Attributes); !slices.Equal(got, want) {
		t.Errorf("data source attributes = %v, want %v", got, want)
	}
	if got := teamListConfigSchema().Attributes; len(got) != 0 {
		t.Errorf("list config attributes = %v, want none", teamStringAttrNames(got))
	}
	id := teamIdentitySchema()
	if got := teamStringAttrNames(id.Attributes); !slices.Equal(got, []string{"name"}) {
		t.Errorf("identity attributes = %v", got)
	}
	if !id.Attributes["name"].IsRequiredForImport() || id.Attributes["name"].GetDescription() == "" {
		t.Errorf("identity name must be RequiredForImport with a description")
	}

	for name, a := range rs.Attributes {
		if name == "identifier" || name == "id" {
			t.Errorf("resource has an %q attribute", name)
		}
		if a.GetDescription() == "" || a.GetMarkdownDescription() == "" {
			t.Errorf("resource attribute %s lacks a description", name)
		}
	}
	for name, a := range ds.Attributes {
		if a.GetDescription() == "" || a.GetMarkdownDescription() == "" {
			t.Errorf("data source attribute %s lacks a description", name)
		}
	}
	for _, name := range []string{"name", "description", "users", "provider_name", "created_at", "updated_at"} {
		switch a := rs.Attributes[name].(type) {
		case schema.StringAttribute:
			if a.Default != nil {
				t.Errorf("%s has a Default", name)
			}
		case schema.SetAttribute:
			if a.Default != nil {
				t.Errorf("%s has a Default", name)
			}
		}
	}

	nameAttr := rs.Attributes["name"].(schema.StringAttribute)
	if len(nameAttr.PlanModifiers) != 1 || !strings.Contains(nameAttr.PlanModifiers[0].Description(context.Background()), "recreate") {
		t.Errorf("name must have only RequiresReplace, got %v", nameAttr.PlanModifiers)
	}
	updated := rs.Attributes["updated_at"].(schema.StringAttribute)
	if len(updated.PlanModifiers) != 0 {
		t.Errorf("updated_at must have no plan modifier (it changes on every write)")
	}
	for _, name := range []string{"provider_name", "created_at"} {
		a := rs.Attributes[name].(schema.StringAttribute)
		if len(a.PlanModifiers) != 1 || !teamHasUseStateForUnknown(a.PlanModifiers) {
			t.Errorf("%s must use UseStateForUnknown only", name)
		}
	}
	if !strings.HasPrefix(rs.MarkdownDescription, "Manages a Port team.") ||
		!strings.HasPrefix(ds.MarkdownDescription, "Provides details about") ||
		!strings.HasPrefix(teamListConfigSchema().MarkdownDescription, "Lists ") {
		t.Errorf("description openers are wrong")
	}
}

func teamHasUseStateForUnknown(mods []planmodifier.String) bool {
	for _, m := range mods {
		if strings.Contains(m.Description(context.Background()), "will not change") {
			return true
		}
	}
	return false
}
