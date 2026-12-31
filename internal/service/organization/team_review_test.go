// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// teamSwitchable is a fake Port API whose answer can be replaced between requests.
type teamSwitchable struct {
	answer func(r *teamHTTPRequest, w http.ResponseWriter)
}

func (s *teamSwitchable) handler() teamHandler {
	return func(_ int, r *teamHTTPRequest, w http.ResponseWriter) { s.answer(r, w) }
}

func teamStrings(v []string) []string {
	if v == nil {
		return nil
	}
	out := slices.Clone(v)
	slices.Sort(out)
	return out
}

func teamEqualValues(t *testing.T, label string, a, b teamValue) {
	t.Helper()
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s: %s != %s", label, teamDescribe(a), teamDescribe(b))
	}
}

func teamDescribe(v teamValue) string {
	p := func(s *string) string {
		if s == nil {
			return "<null>"
		}
		return *s
	}
	users := "<null>"
	if v.Users != nil {
		users = "[" + strings.Join(v.Users, ",") + "]"
	}
	return "{name=" + p(v.Name) + " desc=" + p(v.Description) + " users=" + users + " provider=" + p(v.Provider) +
		" created=" + p(v.CreatedAt) + " updated=" + p(v.UpdatedAt) + "}"
}

// TestReviewTeam_CreateReadParity: the state written by Create equals the state of Read and of Import + Read.
func TestReviewTeam_CreateReadParity(t *testing.T) {
	f := newTeamFakePort()
	h := newTeamHarness(t, f.handler())
	cfg := teamValue{Name: teamPtr("team-a"), Description: teamPtr("Platform"), Users: []string{"b@x.io", "a@x.io"}}

	created := h.create(cfg)
	createView, unknown := h.view(created.State)
	if len(unknown) != 0 {
		t.Fatalf("unknown attributes after create: %v", unknown)
	}
	if createView.Users == nil || len(createView.Users) != 2 || createView.CreatedAt == nil || createView.UpdatedAt == nil {
		t.Fatalf("create state incomplete: %s", teamDescribe(createView))
	}
	if created.Identity != "team-a" {
		t.Errorf("identity after create = %q", created.Identity)
	}

	read := h.Read(created.State, created.Private)
	h.failOnErrors(read.Diags)
	readView, _ := h.view(read.State)
	teamEqualValues(t, "create vs read", createView, readView)

	imported := h.ImportID("team-a")
	h.failOnErrors(imported.Diags)
	afterImport := h.Read(imported.State, imported.Private)
	h.failOnErrors(afterImport.Diags)
	importView, _ := h.view(afterImport.State)
	teamEqualValues(t, "create vs import+read", createView, importView)
	if afterImport.Identity != "team-a" {
		t.Errorf("identity after import+read = %q", afterImport.Identity)
	}
}

// TestReviewTeam_EmptyServerValues: absent, null and empty answers become null (or an empty set when members are managed).
func TestReviewTeam_EmptyServerValues(t *testing.T) {
	sw := &teamSwitchable{}
	f := newTeamFakePort()
	sw.answer = func(r *teamHTTPRequest, w http.ResponseWriter) { f.handler()(0, r, w) }
	h := newTeamHarness(t, sw.handler())

	unmanaged := h.create(teamValue{Name: teamPtr("team-a")})
	managed := h.create(teamValue{Name: teamPtr("team-b"), Users: []string{}})

	answers := map[string]string{
		"absent":         `{"ok":true,"team":{"name":"NAME"}}`,
		"null and empty": `{"ok":true,"team":{"name":"NAME","description":null,"provider":"","users":null}}`,
		"empty strings":  `{"ok":true,"team":{"name":"NAME","description":"","provider":"","createdAt":"","updatedAt":"","users":[]}}`,
	}
	for label, body := range answers {
		sw.answer = func(r *teamHTTPRequest, w http.ResponseWriter) {
			name := strings.TrimPrefix(r.Path, "/v1/teams/")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(strings.ReplaceAll(body, "NAME", name)))
		}
		res := h.Read(unmanaged.State, unmanaged.Private)
		if len(res.errors()) != 0 {
			t.Fatalf("%s: unmanaged read failed: %s", label, teamDiagText(res.Diags))
		}
		v, unknown := h.view(res.State)
		if len(unknown) != 0 || v.Description != nil || v.Users != nil || v.Provider != nil || v.CreatedAt != nil || v.UpdatedAt != nil {
			t.Errorf("%s: unmanaged state = %s (unknown %v), want everything but name null", label, teamDescribe(v), unknown)
		}
		res = h.Read(managed.State, managed.Private)
		if len(res.errors()) != 0 {
			t.Fatalf("%s: managed read failed: %s", label, teamDiagText(res.Diags))
		}
		v, _ = h.view(res.State)
		if v.Users == nil || len(v.Users) != 0 || v.Description != nil || v.Provider != nil {
			t.Errorf("%s: managed state = %s, want an empty users set and null others", label, teamDescribe(v))
		}
	}
}

// TestReviewTeam_VolatileValues: updated_at refreshes without a diff, an update keeps the stable computed values,
// and a member added outside Terraform to a team whose users are unset causes no diff.
func TestReviewTeam_VolatileValues(t *testing.T) {
	f := newTeamFakePort()
	h := newTeamHarness(t, f.handler())
	cfg := teamValue{Name: teamPtr("team-a"), Description: teamPtr("one")}
	created := h.create(cfg)
	createView, _ := h.view(created.State)

	// updated_at changes outside Terraform: Read stores it and the plan stays empty.
	f.mu.Lock()
	f.teams["team-a"]["updatedAt"] = "2027-05-05T05:05:05.000Z"
	f.mu.Unlock()
	read := h.Read(created.State, created.Private)
	readView, _ := h.view(read.State)
	if readView.UpdatedAt == nil || *readView.UpdatedAt != "2027-05-05T05:05:05.000Z" {
		t.Fatalf("Read did not store the new updated_at: %s", teamDescribe(readView))
	}
	plan := h.Plan(read.State, cfg, read.Private)
	planned, unknown := h.view(plan.Planned)
	if len(unknown) != 0 {
		t.Errorf("an unchanged configuration plans unknown values: %v", unknown)
	}
	teamEqualValues(t, "empty plan", readView, planned)

	// A change of description only: stable computed values stay known, updated_at becomes unknown.
	changed := teamValue{Name: teamPtr("team-a"), Description: teamPtr("two")}
	plan = h.Plan(read.State, changed, read.Private)
	planned, unknown = h.view(plan.Planned)
	if !slices.Equal(unknown, []string{"updated_at"}) {
		t.Errorf("unknown attributes in an update plan = %v, want [updated_at]", unknown)
	}
	if planned.CreatedAt == nil || *planned.CreatedAt != *createView.CreatedAt {
		t.Errorf("created_at in the plan = %v, want the state value", planned.CreatedAt)
	}

	// A member added in Port to a team whose users are unset: no diff, because users is not owned.
	f.mu.Lock()
	f.users["team-a"] = []string{"sso@x.io"}
	f.mu.Unlock()
	read = h.Read(read.State, read.Private)
	readView, _ = h.view(read.State)
	if readView.Users != nil {
		t.Fatalf("members of an unmanaged team were stored: %v", readView.Users)
	}
	plan = h.Plan(read.State, cfg, read.Private)
	planned, _ = h.view(plan.Planned)
	teamEqualValues(t, "plan after foreign member", readView, planned)
}

// TestReviewTeam_NotFound: a vanished team leaves state with a warning and keeps its identity; destroying it succeeds.
func TestReviewTeam_NotFound(t *testing.T) {
	f := newTeamFakePort()
	h := newTeamHarness(t, f.handler())
	created := h.create(teamValue{Name: teamPtr("team-a")})

	f.mu.Lock()
	delete(f.teams, "team-a")
	f.mu.Unlock()

	read := h.Read(created.State, created.Private)
	if len(read.errors()) != 0 {
		t.Fatalf("read of a missing team failed: %s", teamDiagText(read.Diags))
	}
	if !read.State.IsNull() {
		t.Errorf("state was not removed")
	}
	if w := read.warnings(); len(w) != 1 || !strings.Contains(w[0].Detail, `"team-a"`) {
		t.Errorf("warnings: %s", teamDiagText(read.Diags))
	}
	if read.Identity != "team-a" {
		t.Errorf("identity after removal = %q, want team-a", read.Identity)
	}

	destroyed := h.Destroy(created.State, created.Private)
	if len(destroyed.errors()) != 0 {
		t.Errorf("destroy of a missing team failed: %s", teamDiagText(destroyed.Diags))
	}
	if !destroyed.State.IsNull() {
		t.Errorf("destroy must leave a null state")
	}
}

// TestReviewTeam_WriteBody: one POST, one sparse PATCH, never a PUT, only /v1/teams, DELETE without a query.
func TestReviewTeam_WriteBody(t *testing.T) {
	f := newTeamFakePort()
	h := newTeamHarness(t, f.handler())

	created := h.create(teamValue{Name: teamPtr("team-a"), Description: teamPtr("one")})
	if got := teamHasMethod(h.HTTP(), http.MethodPost); got != 1 {
		t.Fatalf("POSTs on create = %d", got)
	}
	h.resetHTTP()

	updated := h.update(created, teamValue{Name: teamPtr("team-a")})
	reqs := h.HTTP()
	if len(reqs) != 1 || reqs[0].Method != http.MethodPatch || reqs[0].Body != `{"description":null}` {
		t.Fatalf("update requests = %+v, want one PATCH with a null description", reqs)
	}
	if uv, _ := h.view(updated.State); uv.Description != nil {
		t.Errorf("description after removal = %v", uv.Description)
	}
	h.resetHTTP()

	// users never appears in a body while it is unset.
	updated = h.update(updated, teamValue{Name: teamPtr("team-a"), Description: teamPtr("two")})
	for _, r := range h.HTTP() {
		if strings.Contains(r.Body, "users") {
			t.Errorf("an unmanaged users key was sent: %s", r.Body)
		}
	}
	h.resetHTTP()

	destroyed := h.Destroy(updated.State, updated.Private)
	h.failOnErrors(destroyed.Diags)

	all := h.HTTP()
	for _, r := range all {
		if r.Method == http.MethodPut {
			t.Errorf("a PUT was sent: %+v", r)
		}
		if !strings.HasPrefix(r.Path, "/v1/teams") {
			t.Errorf("request outside /v1/teams: %s", r.Path)
		}
	}
	if len(all) != 1 || all[0].Method != http.MethodDelete || all[0].RawQuery != "" {
		t.Errorf("destroy requests = %+v, want one DELETE without a query", all)
	}
}

// TestReviewTeam_MinimalConfig: a configuration with only name validates and plans for all three constructs.
func TestReviewTeam_MinimalConfig(t *testing.T) {
	h := newTeamHarness(t, teamHandlerFunc(func(r *teamHTTPRequest, w http.ResponseWriter) { http.NotFound(w, nil) }))
	cfg := teamValue{Name: teamPtr("team-a")}

	rv, err := h.server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_team", Config: h.dv(h.resType, h.tf(h.resType, cfg)),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.failOnErrors(rv.Diagnostics)

	dv, err := h.server.ValidateDataResourceConfig(t.Context(), &tfprotov6.ValidateDataResourceConfigRequest{
		TypeName: "port_team", Config: h.dv(h.dsType, h.tf(h.dsType, cfg)),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.failOnErrors(dv.Diagnostics)

	lister := h.server.(teamListServer)
	lv, err := lister.ValidateListResourceConfig(t.Context(), &tfprotov6.ValidateListResourceConfigRequest{
		TypeName: "port_team", Config: h.dv(h.listType, h.tfList()),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.failOnErrors(lv.Diagnostics)

	plan := h.Plan(h.null(h.resType), cfg, nil)
	h.failOnErrors(plan.Diags)
	v, unknown := h.view(plan.Planned)
	if v.Description != nil || v.Users != nil || !slices.Contains(unknown, "created_at") {
		t.Errorf("minimal plan = %s unknown %v", teamDescribe(v), unknown)
	}
}

// TestReviewTeam_DestroyWarning: destroy sends exactly one DELETE without a query and warns about the _team entity.
func TestReviewTeam_DestroyWarning(t *testing.T) {
	for _, missing := range []bool{false, true} {
		f := newTeamFakePort()
		h := newTeamHarness(t, f.handler())
		created := h.create(teamValue{Name: teamPtr("team:a b")})
		if missing {
			f.mu.Lock()
			delete(f.teams, "team:a b")
			f.mu.Unlock()
		}
		h.resetHTTP()

		res := h.Destroy(created.State, created.Private)
		reqs := h.HTTP()
		if len(reqs) != 1 || reqs[0].Method != http.MethodDelete || reqs[0].RequestURI != "/v1/teams/team:a%20b" || reqs[0].RawQuery != "" {
			t.Fatalf("missing=%v: destroy requests = %+v", missing, reqs)
		}
		if len(res.errors()) != 0 {
			t.Fatalf("missing=%v: destroy failed: %s", missing, teamDiagText(res.Diags))
		}
		w := res.warnings()
		if len(w) != 1 || !strings.Contains(w[0].Detail, "_team entity") || !strings.Contains(w[0].Detail, "does not delete that entity") {
			t.Errorf("missing=%v: warnings = %s", missing, teamDiagText(res.Diags))
		}
		if !res.State.IsNull() {
			t.Errorf("missing=%v: destroy must leave a null state", missing)
		}
	}
}

// TestReviewTeam_ImportOwnership: members are never taken over silently. After an import every member is stored;
// the first apply drops unconfigured members from state without sending them, or adopts configured ones once.
func TestReviewTeam_ImportOwnership(t *testing.T) {
	newImported := func(t *testing.T) (*teamHarness, *teamFakePort, teamOpResult) {
		f := newTeamFakePort()
		f.put("team-a", teamPtr("older"), nil, []string{"a@x.io", "sso@x.io"})
		h := newTeamHarness(t, f.handler())
		imp := h.ImportID("team-a")
		h.failOnErrors(imp.Diags)
		read := h.Read(imp.State, imp.Private)
		h.failOnErrors(read.Diags)
		v, _ := h.view(read.State)
		if !slices.Equal(v.Users, []string{"a@x.io", "sso@x.io"}) || v.Description == nil {
			t.Fatalf("import + read state = %s, want description and every member", teamDescribe(v))
		}
		if _, present := teamPrivateOwned(t, read.Private); present {
			t.Fatalf("ownership must not be recorded by Read")
		}
		h.resetHTTP()
		return h, f, read
	}

	t.Run("config without users", func(t *testing.T) {
		h, f, read := newImported(t)
		cfg := teamValue{Name: teamPtr("team-a")}
		plan := h.Plan(read.State, cfg, read.Private)
		if v, _ := h.view(plan.Planned); v.Users != nil || v.Description != nil {
			t.Fatalf("plan = %s, want users and description dropped", teamDescribe(v))
		}
		var warned bool
		for _, d := range plan.Diags {
			if d.Severity == tfprotov6.DiagnosticSeverityWarning && strings.Contains(d.Detail, "no longer manages users") {
				warned = true
			}
		}
		if !warned {
			t.Errorf("plan lacks the members-stay warning: %s", teamDiagText(plan.Diags))
		}
		res := h.Apply(read.State, plan.Planned, cfg, plan.Private)
		h.failOnErrors(res.Diags)
		reqs := h.HTTP()
		if len(reqs) != 1 || reqs[0].Method != http.MethodPatch || reqs[0].Body != `{"description":null}` {
			t.Fatalf("requests = %+v, want one PATCH clearing only the description", reqs)
		}
		if owned, present := teamPrivateOwned(t, res.Private); owned || !present {
			t.Errorf("private owned = %v, present = %v, want [] recorded", owned, present)
		}
		if v, _ := h.view(res.State); v.Users != nil {
			t.Errorf("state users = %v, want null", v.Users)
		}
		if got := teamStrings(f.users["team-a"]); !slices.Equal(got, []string{"a@x.io", "sso@x.io"}) {
			t.Errorf("members in Port = %v, want unchanged", got)
		}
	})

	t.Run("config adopting the members", func(t *testing.T) {
		h, _, read := newImported(t)
		cfg := teamValue{Name: teamPtr("team-a"), Description: teamPtr("older"), Users: []string{"a@x.io", "sso@x.io"}}
		res := h.update(teamOpResult{State: read.State, Private: read.Private}, cfg)
		reqs := h.HTTP()
		if len(reqs) != 1 || reqs[0].Method != http.MethodPatch || reqs[0].Body != `{"users":["a@x.io","sso@x.io"]}` {
			t.Fatalf("requests = %+v, want one PATCH with the configured members", reqs)
		}
		if owned, present := teamPrivateOwned(t, res.Private); !owned || !present {
			t.Errorf("private owned = %v, present = %v, want [\"users\"]", owned, present)
		}
	})
}

// TestReviewTeam_OwnedDrift: when members are configured, members added in Port appear in state.
func TestReviewTeam_OwnedDrift(t *testing.T) {
	f := newTeamFakePort()
	h := newTeamHarness(t, f.handler())
	created := h.create(teamValue{Name: teamPtr("team-a"), Users: []string{"a@x.io"}})
	f.mu.Lock()
	f.users["team-a"] = []string{"a@x.io", "b@x.io"}
	f.mu.Unlock()
	read := h.Read(created.State, created.Private)
	h.failOnErrors(read.Diags)
	if v, _ := h.view(read.State); !slices.Equal(v.Users, []string{"a@x.io", "b@x.io"}) {
		t.Errorf("owned members after drift = %v", v.Users)
	}
}

// TestReviewTeam_ListStream: the list resource reads once, streams identity and display name, and honours the consumer.
func TestReviewTeam_ListStream(t *testing.T) {
	newList := func(t *testing.T) *teamHarness {
		f := newTeamFakePort()
		f.put("team-a", teamPtr("Alpha"), nil, []string{"a@x.io"})
		f.put("team-b", nil, teamPtr("azure"), []string{"b@x.io"})
		f.put("team-c", teamPtr("Gamma"), nil, nil)
		return newTeamHarness(t, f.handler())
	}

	t.Run("without resource values", func(t *testing.T) {
		h := newList(t)
		got := h.List(false, 0, 0)
		if len(got) != 3 {
			t.Fatalf("results = %d, want 3", len(got))
		}
		names := []string{}
		for _, e := range got {
			if e.Identity == "" || e.DisplayName != e.Identity || e.Resource != nil || len(e.Diags) != 0 {
				t.Errorf("result = %+v", e)
			}
			names = append(names, e.Identity)
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{"team-a", "team-b", "team-c"}) {
			t.Errorf("names = %v", names)
		}
		reqs := h.HTTP()
		if len(reqs) != 1 || reqs[0].Method != http.MethodGet || reqs[0].Path != "/v1/teams" {
			t.Errorf("requests = %+v, want exactly one GET /v1/teams", reqs)
		}
	})

	t.Run("with resource values", func(t *testing.T) {
		h := newList(t)
		for _, e := range h.List(true, 0, 0) {
			if e.Resource == nil {
				t.Fatalf("%s has no resource value", e.Identity)
			}
			if e.Resource.Users != nil {
				t.Errorf("%s lists users %v, want null", e.Identity, e.Resource.Users)
			}
			if e.Resource.Name == nil || *e.Resource.Name != e.Identity || e.Resource.CreatedAt == nil {
				t.Errorf("%s resource = %s", e.Identity, teamDescribe(*e.Resource))
			}
			if e.Identity == "team-a" && (e.Resource.Description == nil || *e.Resource.Description != "Alpha") {
				t.Errorf("team-a description = %v", e.Resource.Description)
			}
			if e.Identity == "team-b" && (e.Resource.Provider == nil || *e.Resource.Provider != "azure") {
				t.Errorf("team-b provider = %v", e.Resource.Provider)
			}
		}
	})

	t.Run("limit and early stop", func(t *testing.T) {
		h := newList(t)
		if got := h.List(false, 2, 0); len(got) != 2 {
			t.Errorf("limit 2 returned %d results", len(got))
		}
		if got := h.List(false, 0, 1); len(got) != 1 {
			t.Errorf("a consumer that stops after one result got %d", len(got))
		}
	})

	t.Run("a team without a name is an error result", func(t *testing.T) {
		sw := &teamSwitchable{}
		sw.answer = func(r *teamHTTPRequest, w http.ResponseWriter) {
			teamJSON(w, 200, map[string]any{"ok": true, "teams": []any{
				map[string]any{"name": "team-a"}, map[string]any{"description": "nameless"}, map[string]any{"name": "team-c"},
			}})
		}
		h := newTeamHarness(t, sw.handler())
		got := h.List(false, 0, 0)
		if len(got) != 3 {
			t.Fatalf("results = %d, want 3", len(got))
		}
		if len(teamDiagsOf(got[1].Diags, tfprotov6.DiagnosticSeverityError)) != 1 || got[0].Identity != "team-a" || got[2].Identity != "team-c" {
			t.Errorf("results = %+v", got)
		}
	})

	t.Run("an HTTP error is one diagnostics result", func(t *testing.T) {
		sw := &teamSwitchable{}
		sw.answer = func(r *teamHTTPRequest, w http.ResponseWriter) { teamAPIError(w, 500, "boom") }
		h := newTeamHarness(t, sw.handler())
		got := h.List(false, 0, 0)
		if len(got) != 1 || len(teamDiagsOf(got[0].Diags, tfprotov6.DiagnosticSeverityError)) != 1 {
			t.Errorf("results = %+v", got)
		}
	})
}

// TestReviewTeam_DataSource: the data source lists every member and reports a missing team.
func TestReviewTeam_DataSource(t *testing.T) {
	f := newTeamFakePort()
	f.put("team-a", teamPtr("Alpha"), teamPtr("azure"), []string{"b@x.io", "a@x.io"})
	h := newTeamHarness(t, f.handler())

	v, diags := h.ReadDataSource("team-a")
	h.failOnErrors(diags)
	if !slices.Equal(v.Users, []string{"a@x.io", "b@x.io"}) || v.Description == nil || *v.Description != "Alpha" ||
		v.Provider == nil || *v.Provider != "azure" || v.CreatedAt == nil {
		t.Errorf("data source = %s", teamDescribe(v))
	}

	_, diags = h.ReadDataSource("team-missing")
	errs := teamDiagsOf(diags, tfprotov6.DiagnosticSeverityError)
	if len(errs) != 1 || !strings.Contains(errs[0].Detail, `team "team-missing" not found`) {
		t.Errorf("diagnostics: %s", teamDiagText(diags))
	}
}
