// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// saModeratorEntity is the entity JSON of a Moderator that moderates the given blueprints (a JSON array).
func saModeratorEntity(blueprints string) string {
	return strings.Replace(serviceAccountFullEntityJSON, `"moderated_blueprints":["svc"]`, `"moderated_blueprints":`+blueprints, 1)
}

// saMessage422 is Port's message in the Moderator tests: quotes, a non-ASCII character, mixed case, the name of
// the attribute and more than 300 characters. It names no other attribute of the resource.
var saMessage422 = `Moderator service accounts MUST moderate at least one blueprint ("moderated_blueprints" is empty). Bitte prüfen Sie die Rolle. ` +
	strings.Repeat("Set the blueprints this moderator may change; a Moderator without any cannot do anything. ", 4)

// saPortRefusesModerator is a Port that creates and reads accounts normally and answers every create or PATCH
// that names role Moderator with 422 and saMessage422 and a trace id.
func saPortRefusesModerator(t *testing.T, onlyPatch bool) http.HandlerFunc {
	t.Helper()
	f := &serviceAccountFake{createBody: serviceAccountCreatedBody(saModeratorEntity(`["svc"]`))}
	return func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		refuse := (r.Method == http.MethodPatch && strings.HasPrefix(path, saEntityPath+"/")) ||
			(!onlyPatch && r.Method == http.MethodPost && path == saEntityPath)
		if refuse {
			w.Header().Set("X-Trace-Id", "t-422")
			serviceAccountWriteJSON(w, http.StatusUnprocessableEntity, serviceAccountErrorBody(saMessage422))
			return
		}
		// An account that was never created is not found (the one GET of the create path).
		if !onlyPatch && r.Method == http.MethodGet && strings.HasPrefix(path, saEntityPath+"/") {
			serviceAccountWriteJSON(w, http.StatusNotFound, serviceAccountErrorBody("not found"))
			return
		}
		f.handler(w, r)
	}
}

func saPatchBodies(h *serviceAccountHarness) []string {
	var out []string
	for _, s := range h.rec.all() {
		if s.Method == http.MethodPatch && strings.HasPrefix(s.Path, saEntityPath+"/") {
			out = append(out, s.Body)
		}
	}
	return out
}

// TestServiceAccountModeratedBlueprints (V-U22): the role and its blueprints travel in the same request.
func TestServiceAccountModeratedBlueprints(t *testing.T) {
	t.Run("create sends one POST with both properties", func(t *testing.T) {
		f := &serviceAccountFake{createBody: serviceAccountCreatedBody(saModeratorEntity(`["_scorecard"]`))}
		h := newServiceAccountHarness(t, f.handler)
		cfg := map[string]string{"identifier": serviceAccountTestIdentifier, "port_role": "Moderator", "moderated_blueprints": "_scorecard"}
		state, private, errs, _ := h.create(cfg)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		seen := h.rec.all()
		if len(seen) != 1 || seen[0].Method != http.MethodPost || seen[0].Path != saEntityPath {
			t.Fatalf("want exactly one POST, got %v", h.rec.lines())
		}
		want := `{"identifier":"` + serviceAccountTestIdentifier + `","properties":{"moderated_blueprints":["_scorecard"],"port_role":"Moderator","port_type":"Service Account","status":"Active"}}`
		if seen[0].Body != want {
			t.Errorf("create body = %s\nwant %s", seen[0].Body, want)
		}
		if got, ok := h.setAttr(state, "moderated_blueprints"); !ok || !reflect.DeepEqual(got, []string{"_scorecard"}) {
			t.Errorf("state moderated_blueprints = %v", got)
		}

		// (c) destroy of a Moderator sends the disable body only: no role and no blueprints.
		h.rec.reset()
		if errs := h.destroy(state, private); len(errs) > 0 {
			t.Fatal(errs)
		}
		bodies := saPatchBodies(h)
		if len(bodies) != 1 || bodies[0] != `{"properties":{"status":"Disabled"}}` {
			t.Errorf("destroy PATCH bodies = %v", bodies)
		}
	})

	t.Run("update sends one PATCH holding every changed property", func(t *testing.T) {
		cases := []struct {
			name   string
			values map[string]string
			want   string // the single PATCH body, or "" for no request
		}{
			{"blueprints only", map[string]string{"moderated_blueprints": "svc,b"}, `{"properties":{"moderated_blueprints":["b","svc"]}}`},
			{"role and blueprints in one properties map", map[string]string{"port_role": "Admin", "moderated_blueprints": "x"}, `{"properties":{"moderated_blueprints":["x"],"port_role":"Admin"}}`},
			{"title, role and blueprints", map[string]string{"title": "T", "port_role": "Admin", "moderated_blueprints": "x"}, `{"properties":{"moderated_blueprints":["x"],"port_role":"Admin"},"title":"T"}`},
			{"role only", map[string]string{"port_role": "Admin"}, `{"properties":{"port_role":"Admin"}}`},
			{"unconfigured blueprints are never sent", map[string]string{}, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := newServiceAccountHarness(t, (&serviceAccountFake{}).handler)
				state, private, errs, _ := h.create(map[string]string{"identifier": serviceAccountTestIdentifier})
				if len(errs) > 0 {
					t.Fatal(errs)
				}
				values := map[string]string{"identifier": serviceAccountTestIdentifier}
				for k, v := range tc.values {
					values[k] = v
				}
				cfg := h.config(values)
				h.rec.reset()
				planned, plannedPrivate, presp := h.plan(state, cfg, private)
				if errs := serviceAccountProtoErrors(presp.Diagnostics); len(errs) > 0 {
					t.Fatal(errs)
				}
				if _, _, errs := h.apply(state, planned, cfg, plannedPrivate); tc.want != "" && len(errs) > 0 {
					t.Fatal(errs)
				}
				bodies := saPatchBodies(h)
				switch {
				case tc.want == "" && len(h.rec.all()) != 0:
					t.Errorf("no request expected, got %v", h.rec.lines())
				case tc.want != "" && (len(h.rec.all()) != 1 || len(bodies) != 1 || bodies[0] != tc.want):
					t.Errorf("want exactly one PATCH %s, got %v %v", tc.want, h.rec.lines(), bodies)
				}
				for _, b := range bodies {
					if strings.Contains(b, "null") || strings.Contains(b, "[]") {
						t.Errorf("a body holds null or []: %s", b)
					}
				}
			})
		}
	})

	t.Run("the same set in another order sends nothing", func(t *testing.T) {
		f := &serviceAccountFake{createBody: serviceAccountCreatedBody(saModeratorEntity(`["a","b"]`)), getBody: serviceAccountEntityBody(saModeratorEntity(`["b","a"]`))}
		h := newServiceAccountHarness(t, f.handler)
		cfgValues := map[string]string{"identifier": serviceAccountTestIdentifier, "moderated_blueprints": "a,b"}
		state, private, errs, _ := h.create(cfgValues)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		refreshed, _, errs := h.read(state, private)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		h.rec.reset()
		cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "moderated_blueprints": "b,a"})
		planned, _, _ := h.plan(refreshed, cfg, private)
		if !planned.Equal(refreshed) || len(h.rec.all()) != 0 {
			t.Errorf("a reordered set must plan no change and send nothing: %v", h.rec.lines())
		}
	})

	t.Run("duplicates returned by Port collapse", func(t *testing.T) {
		model := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, saModeratorEntity(`["b","a","a"]`)))
		var got []string
		model.ModeratedBlueprints.ElementsAs(context.Background(), &got, false)
		if len(got) != 2 {
			t.Errorf("moderated_blueprints = %v, want the set {a, b}", got)
		}
	})
}

// TestServiceAccountModerator422 (V-U23): Port's 422 for a Moderator without a blueprint reaches the user
// unchanged, and nothing is checked at plan time.
func TestServiceAccountModerator422(t *testing.T) {
	detailOf := func(diags diag.Diagnostics) (string, path.Path, bool) {
		var errs []diag.Diagnostic
		for _, d := range diags {
			if d.Severity() == diag.SeverityError {
				errs = append(errs, d)
			}
		}
		if len(errs) != 1 {
			t.Fatalf("want exactly one error, got %d: %s", len(errs), serviceAccountDiagText(diags))
		}
		if withPath, ok := errs[0].(diag.DiagnosticWithPath); ok {
			return errs[0].Detail(), withPath.Path(), true
		}
		return errs[0].Detail(), path.Empty(), false
	}

	createPlan := func() serviceAccountModel {
		plan := serviceAccountMinimalPlan(serviceAccountTestIdentifier)
		plan.PortRole = types.StringValue("Moderator")
		return plan
	}

	t.Run("a create without hand-off", func(t *testing.T) {
		c, rec := newServiceAccountTestClient(t, saPortRefusesModerator(t, false))
		resp := serviceAccountRunCreate(t, &serviceAccountResource{client: c}, createPlan())
		if !resp.State.Raw.IsNull() {
			t.Error("a failed create saves no state")
		}
		detail, p, hasPath := detailOf(resp.Diagnostics)
		if !strings.Contains(detail, "HTTP 422") || !strings.Contains(detail, saMessage422) {
			t.Errorf("the detail must hold HTTP 422 and Port's message byte for byte:\n%s", detail)
		}
		if !hasPath || !p.Equal(path.Root("moderated_blueprints")) {
			t.Errorf("the attribute path = %v, want moderated_blueprints", p)
		}
		if got := rec.lines(); !reflect.DeepEqual(got, []string{"POST " + saEntityPath, "GET " + saOneEntity}) {
			t.Errorf("requests = %v, want the POST and the one GET of the create path", got)
		}
	})

	t.Run("a create with hand-off stops before any secret is written", func(t *testing.T) {
		h := newServiceAccountHarness(t, saPortRefusesModerator(t, false))
		state, private, errs, _ := h.create(map[string]string{"identifier": serviceAccountTestIdentifier, "port_role": "Moderator", "credentials_secret_name": "bot_ci"})
		saMustBeNullState(t, h, state)
		if len(errs) != 1 || !strings.Contains(errs[0], "HTTP 422") || !strings.Contains(errs[0], saMessage422) {
			t.Fatalf("errors: %v", errs)
		}
		for _, l := range h.rec.lines() {
			if l == "POST "+saSecretsPath || l == "POST /v1/auth/access_token" || strings.HasPrefix(l, "DELETE ") {
				t.Errorf("no secret write and no rollback after a refused create: %v", h.rec.lines())
			}
		}
		if len(serviceAccountPrivateNamesOf(t, private)) != 0 {
			t.Errorf("private = %s", private)
		}
	})

	t.Run("an update to Moderator keeps the prior state", func(t *testing.T) {
		h := newServiceAccountHarness(t, saPortRefusesModerator(t, true))
		state, private, errs, _ := h.create(map[string]string{"identifier": serviceAccountTestIdentifier, "port_role": "Member"})
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "port_role": "Moderator", "moderated_blueprints": "svc,b"})
		planned, plannedPrivate, presp := h.plan(state, cfg, private)
		if errs := serviceAccountProtoErrors(presp.Diagnostics); len(errs) > 0 {
			t.Fatal(errs)
		}
		after, _, errs := h.apply(state, planned, cfg, plannedPrivate)
		if len(errs) != 1 || !strings.Contains(errs[0], "HTTP 422") || !strings.Contains(errs[0], saMessage422) {
			t.Fatalf("errors: %v", errs)
		}
		if !after.Equal(state) {
			t.Errorf("a failed update must keep the prior state:\n%v\n%v", after, state)
		}
	})

	t.Run("a message that names no attribute stays intact", func(t *testing.T) {
		message := "Role Moderator needs a scope: Überprüfung \"fehlgeschlagen\" - Mixed CASE and more text"
		c, _ := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				serviceAccountWriteJSON(w, http.StatusNotFound, serviceAccountErrorBody("nf"))
				return
			}
			w.Header().Set("X-Trace-Id", "t-422")
			serviceAccountWriteJSON(w, http.StatusUnprocessableEntity, serviceAccountErrorBody(message))
		})
		resp := serviceAccountRunCreate(t, &serviceAccountResource{client: c}, createPlan())
		detail, _, hasPath := detailOf(resp.Diagnostics)
		if !strings.Contains(detail, "HTTP 422") || !strings.Contains(detail, message) || hasPath {
			t.Errorf("want a plain error with the message intact, got %q (path=%v)", detail, hasPath)
		}
	})

	t.Run("nothing is checked at plan time", func(t *testing.T) {
		h := newServiceAccountHarness(t, (&serviceAccountFake{}).handler)
		cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "port_role": "Moderator"})
		vresp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_service_account", Config: h.dyn(cfg)})
		if err != nil || len(vresp.Diagnostics) != 0 {
			t.Fatalf("validate: %v %v", err, vresp.Diagnostics)
		}
		_, _, presp := h.plan(h.null(), cfg, nil)
		if len(presp.Diagnostics) != 0 {
			t.Errorf("plan diagnostics: %v", presp.Diagnostics)
		}
		if len(h.rec.all()) != 0 {
			t.Errorf("validation and planning send no request: %v", h.rec.lines())
		}
	})
}

// TestServiceAccountClientID (V-U21): the client ID is kept from the create response, never re-read, and never
// a credential.
func TestServiceAccountClientID(t *testing.T) {
	f := &serviceAccountFake{}
	h := newServiceAccountHarness(t, f.handler)
	cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier})
	planned, plannedPrivate, _ := h.plan(h.null(), cfg, nil)
	if got := h.attr(planned, "client_id"); got != "<unknown>" {
		t.Fatalf("planned client_id = %q, want unknown before apply", got)
	}
	state, private, errs := h.apply(h.null(), planned, cfg, plannedPrivate)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if got := h.attr(state, "client_id"); got != serviceAccountSentinelClientID {
		t.Fatalf("client_id = %q, want %q", got, serviceAccountSentinelClientID)
	}

	// Read: the GET has no credentials, so client_id stays byte-equal to state.
	read, _, errs := h.read(state, private)
	if len(errs) > 0 || h.attr(read, "client_id") != serviceAccountSentinelClientID {
		t.Errorf("read: %v client_id=%q", errs, h.attr(read, "client_id"))
	}

	// Update of the title: the planned client_id equals state (no unknown) and the new state keeps it.
	ucfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "title": "Other"})
	uplanned, uprivate, _ := h.plan(state, ucfg, private)
	if got := h.attr(uplanned, "client_id"); got != serviceAccountSentinelClientID {
		t.Errorf("planned client_id after a title change = %q, want the state value", got)
	}
	updated, _, errs := h.apply(state, uplanned, ucfg, uprivate)
	if len(errs) > 0 || h.attr(updated, "client_id") != serviceAccountSentinelClientID || h.attr(updated, "title") != "Other" {
		t.Errorf("update: %v client_id=%q title=%q", errs, h.attr(updated, "client_id"), h.attr(updated, "title"))
	}

	// Import and Read: no client ID.
	imported, _, errs := h.importID(serviceAccountTestIdentifier)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	importRead, _, errs := h.read(imported, nil)
	if len(errs) > 0 || h.attr(importRead, "client_id") != "" {
		t.Errorf("import + read: %v client_id=%q", errs, h.attr(importRead, "client_id"))
	}

	t.Run("a create response without credentials gives a known null", func(t *testing.T) {
		nf := &serviceAccountFake{createBody: serviceAccountEntityBody(serviceAccountFullEntityJSON)}
		nh := newServiceAccountHarness(t, nf.handler)
		st, _, errs, _ := nh.create(map[string]string{"identifier": serviceAccountTestIdentifier})
		if len(errs) > 0 || st.IsNull() || nh.attr(st, "client_id") != "" {
			t.Errorf("errors %v, state null=%v, client_id=%q", errs, st.IsNull(), nh.attr(st, "client_id"))
		}
	})

	t.Run("with the hand-off the client ID, the secret value and the token request agree", func(t *testing.T) {
		hf := &serviceAccountFake{}
		hh := newServiceAccountHarness(t, hf.handler)
		st, private, errs, _ := hh.create(saHandoffConfig())
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		var secretValue, tokenClientID string
		for _, s := range hh.rec.all() {
			switch {
			case s.Method == http.MethodPost && s.Path == saSecretsPath && strings.Contains(s.Body, serviceAccountTestIDSecret):
				secretValue = saJSONField(t, s.Body, "secretValue")
			case s.Path == "/v1/auth/access_token":
				tokenClientID = saJSONField(t, s.Body, "clientId")
			}
		}
		if got := hh.attr(st, "client_id"); got != serviceAccountSentinelClientID || secretValue != got || tokenClientID != got {
			t.Errorf("client_id %q, secret value %q, token clientId %q must be equal", got, secretValue, tokenClientID)
		}
		serviceAccountNoSecrets(t, "state and private state", st.String()+string(private), "clientSecret", "accessToken")
	})
}

func saJSONField(t *testing.T, body, key string) string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	return m[key]
}

// TestServiceAccountClientIDRollbackFailed (V-U24): the tainted state saved after a failed rollback holds the
// client ID and no secret.
func TestServiceAccountClientIDRollbackFailed(t *testing.T) {
	f := &serviceAccountFake{secretPost: map[string]int{serviceAccountTestIDSecret: 422}, patchStatus: 500}
	h := newServiceAccountHarness(t, f.handler)
	state, private, errs, _ := h.create(saHandoffConfig())
	if state.IsNull() || len(errs) != 1 {
		t.Fatalf("state null=%v errors=%v", state.IsNull(), errs)
	}
	if got := h.attr(state, "client_id"); got != serviceAccountSentinelClientID {
		t.Errorf("tainted state client_id = %q, want the client ID", got)
	}
	serviceAccountNoSecrets(t, "tainted state, private state and error", state.String()+string(private)+errs[0], "clientSecret", "accessToken")
}
