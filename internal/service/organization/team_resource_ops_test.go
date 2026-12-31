// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// teamPrivateOwned decodes the protocol private state the framework returns: {"<key>":"<base64>"}.
func teamPrivateOwned(t *testing.T, private []byte) (usersOwned, present bool) {
	t.Helper()
	if len(private) == 0 {
		return false, false
	}
	var data map[string][]byte
	if err := json.Unmarshal(private, &data); err != nil {
		t.Fatalf("private state %q: %v", private, err)
	}
	return teamDecodeOwned(data[teamOwnedKeysKey])
}

// create plans and applies a new team and fails the test on any error.
func (h *teamHarness) create(cfg teamValue) teamOpResult {
	h.t.Helper()
	plan := h.Plan(h.null(h.resType), cfg, nil)
	h.failOnErrors(plan.Diags)
	res := h.Apply(h.null(h.resType), plan.Planned, cfg, plan.Private)
	h.failOnErrors(res.Diags)
	return res
}

// update plans and applies a change and fails the test on any error.
func (h *teamHarness) update(prior teamOpResult, cfg teamValue) teamOpResult {
	h.t.Helper()
	plan := h.Plan(prior.State, cfg, prior.Private)
	h.failOnErrors(plan.Diags)
	res := h.Apply(prior.State, plan.Planned, cfg, plan.Private)
	h.failOnErrors(res.Diags)
	return res
}

func teamHandlerFunc(f func(r *teamHTTPRequest, w http.ResponseWriter)) teamHandler {
	return func(_ int, r *teamHTTPRequest, w http.ResponseWriter) { f(r, w) }
}

// TestTeamCreateConflict: V-U8. The POST is never repeated, an existing team is never adopted.
func TestTeamCreateConflict(t *testing.T) {
	cfg := teamValue{Name: teamPtr("team-a"), Users: nil}
	runCreate := func(t *testing.T, handler func(r *teamHTTPRequest, w http.ResponseWriter)) (*teamHarness, teamOpResult) {
		h := newTeamHarness(t, teamHandlerFunc(handler))
		plan := h.Plan(h.null(h.resType), cfg, nil)
		h.failOnErrors(plan.Diags)
		return h, h.Apply(h.null(h.resType), plan.Planned, cfg, plan.Private)
	}
	noWrites := func(t *testing.T, h *teamHarness, wantPosts int) {
		t.Helper()
		reqs := h.HTTP()
		if got := teamHasMethod(reqs, http.MethodPost); got != wantPosts {
			t.Errorf("POSTs = %d, want %d", got, wantPosts)
		}
		for _, m := range []string{http.MethodPatch, http.MethodPut, http.MethodDelete} {
			if teamHasMethod(reqs, m) != 0 {
				t.Errorf("a %s was sent", m)
			}
		}
	}

	t.Run("409 gives the import hint and sends nothing else", func(t *testing.T) {
		h, res := runCreate(t, func(r *teamHTTPRequest, w http.ResponseWriter) { teamAPIError(w, 409, "exists") })
		if len(res.errors()) != 1 || !strings.Contains(res.errors()[0].Detail, "already exists in Port; import it: terraform import port_team") {
			t.Fatalf("diagnostics: %s", teamDiagText(res.Diags))
		}
		if !res.State.IsNull() {
			t.Errorf("state must stay null")
		}
		noWrites(t, h, 1)
		if len(h.HTTP()) != 1 {
			t.Errorf("requests = %d, want only the POST", len(h.HTTP()))
		}
	})

	t.Run("422 with the team found gives the import hint", func(t *testing.T) {
		h, res := runCreate(t, func(r *teamHTTPRequest, w http.ResponseWriter) {
			if r.Method == http.MethodPost {
				teamAPIError(w, 422, "bad request")
				return
			}
			teamJSON(w, 200, teamEnvelope(teamWire("team-a", nil, nil, []string{})))
		})
		if len(res.errors()) != 1 || !strings.Contains(res.errors()[0].Detail, "already exists in Port; import it") ||
			!strings.Contains(res.errors()[0].Detail, "bad request") {
			t.Fatalf("diagnostics: %s", teamDiagText(res.Diags))
		}
		if !res.State.IsNull() {
			t.Errorf("state must stay null")
		}
		noWrites(t, h, 1)
	})

	t.Run("422 naming an e-mail with the team missing is an attribute error on users", func(t *testing.T) {
		h := newTeamHarness(t, teamHandlerFunc(func(r *teamHTTPRequest, w http.ResponseWriter) {
			if r.Method == http.MethodPost {
				teamAPIError(w, 422, "User with e-mail nobody@example.com was not found")
				return
			}
			teamAPIError(w, 404, "team not found")
		}))
		usersCfg := teamValue{Name: teamPtr("team-a"), Users: []string{"nobody@example.com"}}
		plan := h.Plan(h.null(h.resType), usersCfg, nil)
		res := h.Apply(h.null(h.resType), plan.Planned, usersCfg, plan.Private)
		errs := res.errors()
		if len(errs) != 1 || errs[0].Attribute == nil || errs[0].Attribute.String() != `AttributeName("users")` {
			t.Fatalf("diagnostics: %s (attribute %v)", teamDiagText(res.Diags), errs)
		}
		noWrites(t, h, 1)
	})

	t.Run("500 with the team found is never adopted", func(t *testing.T) {
		h, res := runCreate(t, func(r *teamHTTPRequest, w http.ResponseWriter) {
			if r.Method == http.MethodPost {
				teamAPIError(w, 500, "internal")
				return
			}
			teamJSON(w, 200, teamEnvelope(teamWire("team-a", teamPtr("older"), nil, []string{})))
		})
		if len(res.errors()) != 1 || !strings.Contains(res.errors()[0].Detail, "may have been created by this request or exists already") {
			t.Fatalf("diagnostics: %s", teamDiagText(res.Diags))
		}
		if !res.State.IsNull() {
			t.Errorf("a team found after a 5xx must not be written to state")
		}
		noWrites(t, h, 1)
		if got := teamHasMethod(h.HTTP(), http.MethodGet); got != 1 {
			t.Errorf("read-back GETs = %d, want 1", got)
		}
	})

	t.Run("500 with the team missing returns the original error", func(t *testing.T) {
		h, res := runCreate(t, func(r *teamHTTPRequest, w http.ResponseWriter) {
			if r.Method == http.MethodPost {
				teamAPIError(w, 500, "internal failure")
				return
			}
			teamAPIError(w, 404, "team not found")
		})
		if len(res.errors()) != 1 || !strings.Contains(res.errors()[0].Detail, "internal failure") ||
			strings.Contains(res.errors()[0].Detail, "may have been created") {
			t.Fatalf("diagnostics: %s", teamDiagText(res.Diags))
		}
		noWrites(t, h, 1)
	})
}

// TestTeamErrorMapping: V-U10.
func TestTeamErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		message  string
		wantAttr string
		wantText string
	}{
		{"e-mail", 422, "user with e-mail x@y.io not found", `AttributeName("users")`, ""},
		{"name", 422, "name must match the pattern", `AttributeName("name")`, ""},
		{"description", 400, "description is too long", `AttributeName("description")`, ""},
		{"scope", 403, "forbidden", "", "create:teams"},
		{"server", 503, "unavailable", "", "HTTP 503"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newTeamHarness(t, teamHandlerFunc(func(r *teamHTTPRequest, w http.ResponseWriter) {
				if r.Method == http.MethodPost {
					w.Header().Set("X-Trace-Id", "trace-7")
					teamAPIError(w, tc.status, tc.message)
					return
				}
				teamAPIError(w, 404, "team not found")
			}))
			cfg := teamValue{Name: teamPtr("team-a")}
			plan := h.Plan(h.null(h.resType), cfg, nil)
			res := h.Apply(h.null(h.resType), plan.Planned, cfg, plan.Private)
			errs := res.errors()
			if len(errs) != 1 {
				t.Fatalf("diagnostics: %s", teamDiagText(res.Diags))
			}
			if tc.wantAttr != "" && (errs[0].Attribute == nil || errs[0].Attribute.String() != tc.wantAttr) {
				t.Errorf("attribute = %v, want %s", errs[0].Attribute, tc.wantAttr)
			}
			if tc.wantAttr == "" && errs[0].Attribute != nil {
				t.Errorf("unexpected attribute %v", errs[0].Attribute)
			}
			if tc.wantText != "" && !strings.Contains(errs[0].Detail, tc.wantText) {
				t.Errorf("detail %q lacks %q", errs[0].Detail, tc.wantText)
			}
			if tc.status == 503 && !strings.Contains(errs[0].Detail, "trace-7") {
				t.Errorf("detail %q lacks the trace id", errs[0].Detail)
			}
		})
	}
}

// TestTeamImportState: V-U11.
func TestTeamImportState(t *testing.T) {
	h := newTeamHarness(t, teamHandlerFunc(func(r *teamHTTPRequest, w http.ResponseWriter) { http.NotFound(w, nil) }))

	byID := h.ImportID("example-team")
	h.failOnErrors(byID.Diags)
	if v, _ := h.view(byID.State); v.Name == nil || *v.Name != "example-team" || byID.Identity != "example-team" {
		t.Errorf("import by ID: state %+v identity %q", v, byID.Identity)
	}
	if _, present := teamPrivateOwned(t, byID.Private); present {
		t.Errorf("import must not write the owned_team_keys private key")
	}

	byIdentity := h.ImportIdentity("example-team")
	h.failOnErrors(byIdentity.Diags)
	if v, _ := h.view(byIdentity.State); v.Name == nil || *v.Name != "example-team" || byIdentity.Identity != "example-team" {
		t.Errorf("import by identity: state %+v identity %q", v, byIdentity.Identity)
	}

	bad := h.ImportID("a/b")
	if len(bad.errors()) != 1 || !strings.Contains(bad.errors()[0].Detail, `expected a Port team name`) ||
		!strings.Contains(bad.errors()[0].Detail, `"a/b"`) {
		t.Errorf("invalid ID diagnostics: %s", teamDiagText(bad.Diags))
	}
	if !bad.State.IsNull() {
		t.Errorf("an invalid ID must not import")
	}
}

// TestTeamModifyPlan: a rename plans a replacement with a warning, and ModifyPlan changes no planned value.
func TestTeamModifyPlan(t *testing.T) {
	f := newTeamFakePort()
	h := newTeamHarness(t, f.handler())
	created := h.create(teamValue{Name: teamPtr("team-a"), Description: teamPtr("one")})

	plan := h.Plan(created.State, teamValue{Name: teamPtr("team-b"), Description: teamPtr("one")}, created.Private)
	h.failOnErrors(plan.Diags)
	if !slices.Contains(plan.Replace, `AttributeName("name")`) {
		t.Errorf("RequiresReplace = %v, want name", plan.Replace)
	}
	var warned bool
	for _, d := range plan.Diags {
		if d.Severity == tfprotov6.DiagnosticSeverityWarning && d.Attribute != nil && d.Attribute.String() == `AttributeName("name")` &&
			strings.Contains(d.Detail, `deletes team "team-a" and creates "team-b"`) {
			warned = true
		}
	}
	if !warned {
		t.Errorf("no rename warning: %s", teamDiagText(plan.Diags))
	}
	if v, _ := h.view(plan.Planned); v.Name == nil || *v.Name != "team-b" || v.Description == nil || *v.Description != "one" {
		t.Errorf("planned value changed: %s", teamDescribe(v))
	}
}
