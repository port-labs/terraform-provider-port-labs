// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// saAttrs lists an object value's attributes as strings ("" for null), skipping the named ones.
func saAttrs(t *testing.T, v tftypes.Value, skip ...string) map[string]string {
	t.Helper()
	var m map[string]tftypes.Value
	if err := v.As(&m); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for name, a := range m {
		skipped := false
		for _, s := range skip {
			skipped = skipped || s == name
		}
		if skipped || name == "timeouts" {
			continue
		}
		if a.IsNull() {
			out[name] = ""
			continue
		}
		if a.Type().Is(tftypes.Set{}) {
			var elems []tftypes.Value
			if err := a.As(&elems); err != nil {
				t.Fatal(err)
			}
			parts := make([]string, 0, len(elems))
			for _, e := range elems {
				var s string
				if err := e.As(&s); err != nil {
					t.Fatal(err)
				}
				parts = append(parts, s)
			}
			sort.Strings(parts)
			out[name] = "{" + strings.Join(parts, ",") + "}"
			continue
		}
		var s string
		if err := a.As(&s); err != nil {
			t.Fatal(err)
		}
		out[name] = s
	}
	return out
}

// TestReviewServiceAccount_CreateReadParity (V-P1): the state of the real Create equals the state of the real
// Read and of ImportState followed by Read, for different create and get response shapes.
func TestReviewServiceAccount_CreateReadParity(t *testing.T) {
	createdEntity := strings.Replace(serviceAccountFullEntityJSON, `"team":["platform"]`, `"team":"platform"`, 1)
	createdEntity = strings.Replace(createdEntity, `"blueprint":"_user","relations":{"jira_user":"j"},`, "", 1)
	created := serviceAccountCreatedBody(createdEntity)
	fetched := serviceAccountEntityBody(serviceAccountFullEntityJSON)

	c, _ := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			serviceAccountWriteJSON(w, http.StatusCreated, created)
			return
		}
		serviceAccountWriteJSON(w, http.StatusOK, fetched)
	})
	r := &serviceAccountResource{client: c}
	plan := serviceAccountMinimalPlan(serviceAccountTestIdentifier)

	createResp := serviceAccountRunCreate(t, r, plan)
	if createResp.Diagnostics.HasError() {
		t.Fatal(createResp.Diagnostics)
	}
	readResp := serviceAccountRunRead(t, r, createResp.State, createResp.Identity)
	if readResp.Diagnostics.HasError() {
		t.Fatal(readResp.Diagnostics)
	}
	if !createResp.State.Raw.Equal(readResp.State.Raw) {
		t.Errorf("Create state != Read state:\n%s\n%s", createResp.State.Raw, readResp.State.Raw)
	}
	importResp := serviceAccountRunImport(r, serviceAccountTestIdentifier, nil)
	if importResp.Diagnostics.HasError() {
		t.Fatal(importResp.Diagnostics)
	}
	importRead := serviceAccountRunRead(t, r, importResp.State, importResp.Identity)
	if importRead.Diagnostics.HasError() {
		t.Fatal(importRead.Diagnostics)
	}
	// Rev 4: the client ID is known only from the create response, so an imported account has none.
	createAttrs := saAttrs(t, createResp.State.Raw, "client_id")
	if !reflect.DeepEqual(createAttrs, saAttrs(t, importRead.State.Raw, "client_id")) {
		t.Errorf("Create state != ImportState+Read state:\n%s\n%s", createResp.State.Raw, importRead.State.Raw)
	}
	got := serviceAccountStateOf(t, createResp.State)
	if got.Title.IsNull() || got.PortRole.IsNull() || got.Status.IsNull() {
		t.Errorf("title, port_role and status must be in state: %+v", got)
	}
	if got.ClientID.ValueString() != serviceAccountSentinelClientID {
		t.Errorf("Create client_id = %v, want the create response's client ID", got.ClientID)
	}
	if got.ModeratedBlueprints.IsNull() || len(got.ModeratedBlueprints.Elements()) != 1 {
		t.Errorf("moderated_blueprints = %v, want {svc} in Create, Read and Import+Read alike", got.ModeratedBlueprints)
	}
	if !serviceAccountStateOf(t, importRead.State).ClientID.IsNull() {
		t.Errorf("ImportState + Read must leave client_id null")
	}

	// With the hand-off the same holds for every attribute except credentials_secret_name, which Read keeps and
	// ImportState sets to null.
	f := &serviceAccountFake{createBody: serviceAccountCreatedBody(createdEntity)}
	h := newServiceAccountHarness(t, f.handler)
	state, private, errs, _ := h.create(saHandoffConfig())
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	readState, _, errs := h.read(state, private)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !reflect.DeepEqual(saAttrs(t, state), saAttrs(t, readState)) {
		t.Errorf("hand-off Create state != Read state:\n%v\n%v", saAttrs(t, state), saAttrs(t, readState))
	}
	impState, _, errs := h.importID(serviceAccountTestIdentifier)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	impRead, _, errs := h.read(impState, nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if !reflect.DeepEqual(saAttrs(t, state, "credentials_secret_name", "client_id"), saAttrs(t, impRead, "credentials_secret_name", "client_id")) {
		t.Errorf("hand-off Create state != ImportState+Read state")
	}
	if h.attr(state, "client_id") != serviceAccountSentinelClientID || h.attr(readState, "client_id") != serviceAccountSentinelClientID || h.attr(impRead, "client_id") != "" {
		t.Errorf("client_id: create and read hold the client ID, import + read holds none")
	}
	if h.attr(impRead, "credentials_secret_name") != "" || h.attr(readState, "credentials_secret_name") != "bot_ci" {
		t.Errorf("credentials_secret_name: read keeps it, import sets null")
	}
}

// TestReviewServiceAccount_EmptyServerValues (V-P2).
func TestReviewServiceAccount_EmptyServerValues(t *testing.T) {
	for _, raw := range []string{
		`{"identifier":"bot@serviceaccounts.getport.io","title":"","team":[],"relations":{},"properties":{"port_type":"Service Account","port_role":"Member","status":"Active"}}`,
		`{"identifier":"bot@serviceaccounts.getport.io","title":null,"team":[],"relations":{},"properties":{"port_type":"Service Account","port_role":"Member","status":"Active"}}`,
		`{"identifier":"bot@serviceaccounts.getport.io","properties":{"port_type":"Service Account","port_role":"Member","status":"Active"}}`,
	} {
		c, _ := newServiceAccountTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			serviceAccountWriteJSON(w, 200, serviceAccountEntityBody(raw))
		})
		prior := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, serviceAccountFullEntityJSON))
		resp := serviceAccountRunRead(t, &serviceAccountResource{client: c}, serviceAccountTestState(t, &prior), serviceAccountTestIdentity(t, prior.Identifier.ValueString()))
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		got := serviceAccountStateOf(t, resp.State)
		if !got.Title.IsNull() || got.PortRole.ValueString() != "Member" || got.Status.ValueString() != "Active" {
			t.Errorf("%s -> %+v", raw, got)
		}
		if !got.ModeratedBlueprints.IsNull() {
			t.Errorf("%s: moderated_blueprints must be null when Port returns none, got %v", raw, got.ModeratedBlueprints)
		}
	}

	// Rev 4: null, [] and absent moderated_blueprints are one value, null.
	for _, props := range []string{`,"moderated_blueprints":null`, `,"moderated_blueprints":[]`, ``} {
		raw := `{"identifier":"bot@serviceaccounts.getport.io","title":"Bot","team":[],"relations":{},"properties":{"port_type":"Service Account","port_role":"Member","status":"Active"` + props + `}}`
		c, _ := newServiceAccountTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			serviceAccountWriteJSON(w, 200, serviceAccountEntityBody(raw))
		})
		prior := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, serviceAccountFullEntityJSON))
		resp := serviceAccountRunRead(t, &serviceAccountResource{client: c}, serviceAccountTestState(t, &prior), serviceAccountTestIdentity(t, prior.Identifier.ValueString()))
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		if got := serviceAccountStateOf(t, resp.State); !got.ModeratedBlueprints.IsNull() {
			t.Errorf("%s: moderated_blueprints = %v, want null", props, got.ModeratedBlueprints)
		}
	}
}

// TestReviewServiceAccount_VolatileValues (V-P3): nothing carries state over blindly, and a status that
// changed in Port is read without a diff.
func TestReviewServiceAccount_VolatileValues(t *testing.T) {
	// Rev 4: the only attribute with UseStateForUnknown is client_id, a value that never changes after create.
	s := serviceAccountResourceSchema(context.Background())
	for name, a := range s.Attributes {
		if sa, ok := a.(schema.StringAttribute); ok {
			for _, pm := range sa.PlanModifiers {
				if strings.Contains(pm.Description(context.Background()), "will not change") && name != "client_id" {
					t.Errorf("%s carries UseStateForUnknown", name)
				}
			}
		}
		if set, ok := a.(schema.SetAttribute); ok && len(set.PlanModifiers) > 0 {
			t.Errorf("%s carries a plan modifier", name)
		}
	}

	f := &serviceAccountFake{}
	h := newServiceAccountHarness(t, f.handler)
	state, private, errs, _ := h.create(map[string]string{"identifier": serviceAccountTestIdentifier})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	// A title-only change keeps the identifier known and the status unknown or equal to state.
	cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "title": "Other"})
	planned, _, _ := h.plan(state, cfg, private)
	if h.attr(planned, "identifier") != serviceAccountTestIdentifier {
		t.Errorf("identifier = %q", h.attr(planned, "identifier"))
	}
	if st := h.attr(planned, "status"); st != "<unknown>" && st != h.attr(state, "status") {
		t.Errorf("status = %q", st)
	}

	// An administrator disabled the account: the refreshed state has no diff against the same configuration.
	f.getBody = serviceAccountEntityBody(strings.Replace(serviceAccountFullEntityJSON, `"status":"Active"`, `"status":"Disabled"`, 1))
	readState, _, errs := h.read(state, private)
	if len(errs) > 0 || h.attr(readState, "status") != "Disabled" {
		t.Fatalf("read: %v %q", errs, h.attr(readState, "status"))
	}
	same := h.config(map[string]string{"identifier": serviceAccountTestIdentifier})
	h.rec.reset()
	planned2, _, _ := h.plan(readState, same, private)
	if !planned2.Equal(readState) {
		t.Errorf("a status changed in Port must give an empty plan:\n%v\n%v", planned2, readState)
	}
	if len(h.rec.all()) != 0 {
		t.Errorf("planning sends no request: %v", h.rec.lines())
	}

	// Rev 4: moderated_blueprints set in the UI (the attribute is unconfigured) gives an empty plan as well.
	f.getBody = serviceAccountEntityBody(strings.Replace(serviceAccountFullEntityJSON, `"moderated_blueprints":["svc"]`, `"moderated_blueprints":["svc","other"]`, 1))
	moved, _, errs := h.read(state, private)
	if errs != nil {
		t.Fatal(errs)
	}
	if got, _ := h.setAttr(moved, "moderated_blueprints"); !reflect.DeepEqual(got, []string{"other", "svc"}) {
		t.Fatalf("moderated_blueprints after the UI change = %v", got)
	}
	planned3, _, _ := h.plan(moved, same, private)
	if !planned3.Equal(moved) {
		t.Errorf("a moderated_blueprints change in Port must give an empty plan:\n%v\n%v", planned3, moved)
	}
}

// TestReviewServiceAccount_NotFound (V-P4).
func TestReviewServiceAccount_NotFound(t *testing.T) {
	f := &serviceAccountFake{patchStatus: 404}
	c, rec := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			serviceAccountWriteJSON(w, 404, serviceAccountErrorBody("gone"))
			return
		}
		f.handler(w, r)
	})
	r := &serviceAccountResource{client: c}
	prior := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, serviceAccountFullEntityJSON))

	resp := serviceAccountRunRead(t, r, serviceAccountTestState(t, &prior), serviceAccountEmptyIdentity())
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 || !strings.Contains(serviceAccountDiagText(resp.Diagnostics), prior.Identifier.ValueString()) {
		t.Errorf("read diagnostics: %s", serviceAccountDiagText(resp.Diagnostics))
	}
	if serviceAccountIdentityOf(t, resp.Identity) != prior.Identifier.ValueString() {
		t.Errorf("the identity must be set from the prior state")
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("the state must be removed")
	}

	rec.reset()
	del := serviceAccountRunDelete(t, r, prior)
	if del.Diagnostics.HasError() || rec.count("DELETE") != 0 || del.State.Raw.IsNull() {
		t.Errorf("delete of a gone account: %s %v", serviceAccountDiagText(del.Diagnostics), rec.lines())
	}
}

// TestReviewServiceAccount_WriteBody (V-P5): every request path and body of the resource.
func TestReviewServiceAccount_WriteBody(t *testing.T) {
	check := func(t *testing.T, h *serviceAccountHarness, allowed func(string) bool) {
		t.Helper()
		for _, s := range h.rec.all() {
			if s.Method == "PUT" {
				t.Errorf("PUT is never sent: %s", s.Path)
			}
			for _, bad := range []string{"/v1/users", "/v1/apps", "/v1/rotate-credentials"} {
				if strings.HasPrefix(s.Path, bad) {
					t.Errorf("forbidden path %s", s.Path)
				}
			}
			if s.Method == "PATCH" && strings.HasPrefix(s.Path, "/v1/organization/secrets") {
				t.Errorf("a secret is never overwritten: %s", s.Path)
			}
			if !allowed(s.Method + " " + s.Path) {
				t.Errorf("unexpected request %s %s", s.Method, s.Path)
			}
			if strings.Contains(s.Body, "team") || strings.Contains(s.Body, "relations") || strings.Contains(s.Body, "moderated_blueprints") || strings.Contains(s.Body, "x_custom") || strings.Contains(s.Body, "null") {
				t.Errorf("a body names a foreign key or a null: %s %s", s.Path, s.Body)
			}
			if s.Method == "POST" && s.Path == saEntityPath && s.Query != "upsert=false" {
				t.Errorf("create query = %q", s.Query)
			}
		}
	}
	entityOnly := func(line string) bool {
		return strings.Contains(line, saEntityPath)
	}

	t.Run("without hand-off", func(t *testing.T) {
		h := newServiceAccountHarness(t, (&serviceAccountFake{}).handler)
		state, private, errs, _ := h.create(map[string]string{"identifier": serviceAccountTestIdentifier})
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "title": "Bot 2"})
		h.rec.reset()
		planned, plannedPrivate, _ := h.plan(state, cfg, private)
		updated, _, errs := h.apply(state, planned, cfg, plannedPrivate)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		seen := h.rec.all()
		if len(seen) != 1 || seen[0].Method != "PATCH" || seen[0].Body != `{"title":"Bot 2"}` {
			t.Errorf("an update is one PATCH of the changed key: %+v", seen)
		}
		if h.attr(updated, "title") != "Bot 2" {
			t.Errorf("title = %q", h.attr(updated, "title"))
		}
		h.rec.reset()
		if errs := h.destroy(updated, private); len(errs) > 0 {
			t.Fatal(errs)
		}
		seen = h.rec.all()
		if len(seen) != 2 || seen[0].Body != `{"properties":{"status":"Disabled"}}` || seen[1].Method != "DELETE" || seen[1].Query != "delete_dependents=false" {
			t.Errorf("destroy: %+v", seen)
		}
		check(t, h, entityOnly)
	})

	t.Run("with hand-off", func(t *testing.T) {
		h := newServiceAccountHarness(t, (&serviceAccountFake{}).handler)
		state, private, errs, _ := h.create(saHandoffConfig())
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		if errs := h.destroy(state, private); len(errs) > 0 {
			t.Fatal(errs)
		}
		allowed := func(line string) bool {
			switch line {
			case "GET " + saSecretsPath + "/" + serviceAccountTestIDSecret, "GET " + saSecretsPath + "/" + serviceAccountTestKeySecret,
				"DELETE " + saSecretsPath + "/" + serviceAccountTestIDSecret, "DELETE " + saSecretsPath + "/" + serviceAccountTestKeySecret,
				"POST " + saSecretsPath, "POST /v1/auth/access_token":
				return true
			}
			return entityOnly(line)
		}
		check(t, h, allowed)
		posts := 0
		for _, l := range h.rec.lines() {
			if l == "POST "+saSecretsPath {
				posts++
			}
		}
		if posts != 2 {
			t.Errorf("each secret name is written once, got %d POSTs", posts)
		}
	})
}

// TestReviewServiceAccount_MinimalConfig (V-P6): only the identifier is needed.
func TestReviewServiceAccount_MinimalConfig(t *testing.T) {
	h := newServiceAccountHarness(t, (&serviceAccountFake{}).handler)
	ctx := context.Background()
	cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier})
	vresp, err := h.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_service_account", Config: h.dyn(cfg)})
	if err != nil || len(serviceAccountProtoErrors(vresp.Diagnostics)) > 0 {
		t.Fatalf("validate: %v %v", err, vresp.Diagnostics)
	}
	planned, _, presp := h.plan(h.null(), cfg, nil)
	if errs := serviceAccountProtoErrors(presp.Diagnostics); len(errs) > 0 {
		t.Fatal(errs)
	}
	if h.attr(planned, "title") != "<unknown>" || h.attr(planned, "port_role") != "<unknown>" {
		t.Errorf("title and port_role must plan as unknown, not as errors: %v", planned)
	}

	schemaResp, _ := h.server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	dsType := schemaResp.DataSourceSchemas["port_service_account"].ValueType().(tftypes.Object)
	attrs := map[string]tftypes.Value{}
	for name, at := range dsType.AttributeTypes {
		attrs[name] = tftypes.NewValue(at, nil)
	}
	attrs["identifier"] = tftypes.NewValue(tftypes.String, serviceAccountTestIdentifier)
	dv, err := tfprotov6.NewDynamicValue(dsType, tftypes.NewValue(dsType, attrs))
	if err != nil {
		t.Fatal(err)
	}
	dresp, err := h.server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_service_account", Config: &dv})
	if err != nil || len(serviceAccountProtoErrors(dresp.Diagnostics)) > 0 {
		t.Fatalf("data source validate: %v %v", err, dresp.Diagnostics)
	}
}

// TestReviewServiceAccount_ImportOwnership (V-P7): an import without title or port_role in the configuration
// plans no change and sends nothing; configuring a title sends one PATCH of that key.
func TestReviewServiceAccount_ImportOwnership(t *testing.T) {
	f := &serviceAccountFake{}
	h := newServiceAccountHarness(t, f.handler)
	imported, _, errs := h.importID(serviceAccountTestIdentifier)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	state, private, errs := h.read(imported, nil)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if h.attr(state, "title") != "Bot" || h.attr(state, "port_role") != "Moderator" {
		t.Fatalf("state = %v", state)
	}

	h.rec.reset()
	cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier})
	planned, _, presp := h.plan(state, cfg, private)
	if errs := serviceAccountProtoErrors(presp.Diagnostics); len(errs) > 0 {
		t.Fatal(errs)
	}
	if !planned.Equal(state) {
		t.Errorf("an unconfigured import must plan no change:\n%v\n%v", planned, state)
	}
	if len(h.rec.all()) != 0 {
		t.Errorf("no request is sent: %v", h.rec.lines())
	}

	cfg2 := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "title": "Bot 2"})
	planned2, plannedPrivate, _ := h.plan(state, cfg2, private)
	if _, _, errs := h.apply(state, planned2, cfg2, plannedPrivate); len(errs) > 0 {
		t.Fatal(errs)
	}
	seen := h.rec.all()
	if len(seen) != 1 || seen[0].Method != "PATCH" || seen[0].Body != `{"title":"Bot 2"}` {
		t.Errorf("want exactly one PATCH of the title: %+v", seen)
	}

	// Rev 4: the imported entity holds moderated_blueprints ["svc"]: state holds it, client_id is null.
	if got, ok := h.setAttr(state, "moderated_blueprints"); !ok || !reflect.DeepEqual(got, []string{"svc"}) {
		t.Errorf("imported moderated_blueprints = %v", got)
	}
	if h.attr(state, "client_id") != "" {
		t.Errorf("an imported account has no client_id, got %q", h.attr(state, "client_id"))
	}
	// The same set configured: no request. A bigger set: exactly one PATCH of the properties.
	h.rec.reset()
	same := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "moderated_blueprints": "svc"})
	plannedSame, _, _ := h.plan(state, same, private)
	if !plannedSame.Equal(state) || len(h.rec.all()) != 0 {
		t.Errorf("the configured set equals the imported one: want an empty plan and no request, got %v", h.rec.lines())
	}
	bigger := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "moderated_blueprints": "svc,_scorecard"})
	plannedBigger, plannedBiggerPrivate, _ := h.plan(state, bigger, private)
	if _, _, errs := h.apply(state, plannedBigger, bigger, plannedBiggerPrivate); len(errs) > 0 {
		t.Fatal(errs)
	}
	seen = h.rec.all()
	if len(seen) != 1 || seen[0].Method != "PATCH" || seen[0].Body != `{"properties":{"moderated_blueprints":["_scorecard","svc"]}}` {
		t.Errorf("want exactly one PATCH of moderated_blueprints: %+v", seen)
	}
}
