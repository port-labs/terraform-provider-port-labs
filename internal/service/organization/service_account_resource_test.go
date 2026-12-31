// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func serviceAccountRunDataSource(t *testing.T, c *portclient.Client, identifier string) *datasource.ReadResponse {
	t.Helper()
	d := &serviceAccountDataSource{client: c}
	s := serviceAccountDataSourceSchema()
	st := tfsdk.State{Schema: s}
	if diags := st.Set(context.Background(), &serviceAccountDataSourceModel{
		Identifier: types.StringValue(identifier), Title: types.StringNull(), PortRole: types.StringNull(), Status: types.StringNull(),
	}); diags.HasError() {
		t.Fatal(diags)
	}
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}}
	d.Read(context.Background(), datasource.ReadRequest{Config: tfsdk.Config{Schema: s, Raw: st.Raw}}, resp)
	return resp
}

// TestServiceAccountIdentifierValidator (V-U5).
func TestServiceAccountIdentifierValidator(t *testing.T) {
	long := strings.Repeat("a", 1000-len(serviceAccountIdentifierDomain)) + serviceAccountIdentifierDomain
	for _, ok := range []string{"a@serviceaccounts.getport.io", "ci-bot.v2+x_1@serviceaccounts.getport.io", long, "a/b:c@serviceaccounts.getport.io"} {
		if err := validateServiceAccountIdentifier(ok); err != nil {
			t.Errorf("%.40q must be accepted: %v", ok, err)
		}
	}
	rejected := map[string]string{
		"":                                    "empty",
		".":                                   "must not be",
		"..":                                  "must not be",
		"bot@example.com":                     "must be a name followed by",
		"@serviceaccounts.getport.io":         "must be a name followed by",
		"a@b@serviceaccounts.getport.io":      "exactly one",
		"bot@serviceaccounts.getport.io.evil": "must be a name followed by",
		"CI-Bot@serviceaccounts.getport.io":   "upper-case",
		"a b@serviceaccounts.getport.io":      "may only contain",
		"a,b@serviceaccounts.getport.io":      "may only contain",
		long + "a":                            "at most 1000",
		"bot":                                 "exactly one",
	}
	for id, rule := range rejected {
		err := validateServiceAccountIdentifier(id)
		if err == nil {
			t.Errorf("%.40q must be rejected", id)
			continue
		}
		if !strings.Contains(err.Error(), rule) {
			t.Errorf("%.40q: message %q lacks the rule %q", id, err, rule)
		}
		if len(id) > 0 && len(id) < 100 && id != "." && id != ".." && !strings.Contains(err.Error(), id) {
			t.Errorf("%.40q: the message must state the received value: %v", id, err)
		}
	}
	for _, v := range []types.String{types.StringNull(), types.StringUnknown()} {
		resp := &validator.StringResponse{}
		serviceAccountIdentifierValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: v}, resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("%v must not be validated", v)
		}
	}
}

// TestServiceAccountFlatten (V-U6): create and get fixtures flatten identically, and only owned keys enter the model.
func TestServiceAccountFlatten(t *testing.T) {
	created := serviceAccountDecodeEntity(t, strings.Replace(serviceAccountFullEntityJSON, `"team":["platform"]`, `"team":"platform"`, 1))
	got := serviceAccountDecodeEntity(t, serviceAccountFullEntityJSON)
	a, b := serviceAccountStateModel(t, created), serviceAccountStateModel(t, got)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("create and get models differ:\n%+v\n%+v", a, b)
	}
	if a.Title.ValueString() != "Bot" || a.PortRole.ValueString() != "Moderator" || a.Status.ValueString() != "Active" {
		t.Errorf("model = %+v", a)
	}
	// Rev 4: moderated_blueprints is owned; client_id is never touched by the flatten.
	if got := a.ModeratedBlueprints.Elements(); len(got) != 1 || got[0].String() != `"svc"` {
		t.Errorf("moderated_blueprints = %v, want {svc}", a.ModeratedBlueprints)
	}
	keep := a
	keep.ClientID = types.StringValue("keep-me")
	flattenServiceAccount(got, &keep)
	if keep.ClientID.ValueString() != "keep-me" {
		t.Errorf("the flatten must leave client_id untouched, got %v", keep.ClientID)
	}
	for _, props := range []string{`,"moderated_blueprints":null`, `,"moderated_blueprints":[]`, ``} {
		m := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, `{"identifier":"bot@serviceaccounts.getport.io","properties":{"port_type":"Service Account"`+props+`}}`))
		if !m.ModeratedBlueprints.IsNull() {
			t.Errorf("%q must flatten to null, got %v", props, m.ModeratedBlueprints)
		}
	}
	empty := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, `{"identifier":"bot@serviceaccounts.getport.io","title":"","team":[],"relations":{},"properties":{"port_type":"Service Account","port_role":"Member","status":"Active"}}`))
	if !empty.Title.IsNull() {
		t.Errorf("an empty title must be null, got %v", empty.Title)
	}
	for _, v := range []types.String{a.Title, a.PortRole, a.Status, empty.Title} {
		if v.ValueString() == "null" || v.ValueString() == "[]" || v.ValueString() == "{}" {
			t.Errorf("a placeholder string reached the model: %v", v)
		}
	}
}

// TestServiceAccountWriteBodies (V-U7): create and update bodies.
func TestServiceAccountWriteBodies(t *testing.T) {
	min := serviceAccountMinimalPlan("bot@serviceaccounts.getport.io")
	if got := serviceAccountEncodeJSON(t, expandServiceAccountCreate(context.Background(), &min)); got != `{"identifier":"bot@serviceaccounts.getport.io","properties":{"port_type":"Service Account","status":"Active"}}` {
		t.Errorf("minimal create body = %s", got)
	}
	full := min
	full.Title, full.PortRole = types.StringValue("Bot"), types.StringValue("Moderator")
	if got := serviceAccountEncodeJSON(t, expandServiceAccountCreate(context.Background(), &full)); got != `{"identifier":"bot@serviceaccounts.getport.io","properties":{"port_role":"Moderator","port_type":"Service Account","status":"Active"},"title":"Bot"}` {
		t.Errorf("full create body = %s", got)
	}

	withBlueprints := min
	withBlueprints.PortRole = types.StringValue("Moderator")
	withBlueprints.ModeratedBlueprints = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("_scorecard")})
	if got := serviceAccountEncodeJSON(t, expandServiceAccountCreate(context.Background(), &withBlueprints)); got != `{"identifier":"bot@serviceaccounts.getport.io","properties":{"moderated_blueprints":["_scorecard"],"port_role":"Moderator","port_type":"Service Account","status":"Active"}}` {
		t.Errorf("create body with blueprints = %s", got)
	}

	state := serviceAccountModel{Identifier: types.StringValue("bot@serviceaccounts.getport.io"), Title: types.StringValue("A"), PortRole: types.StringValue("Member"), Status: types.StringValue("Active"), ModeratedBlueprints: types.SetNull(types.StringType)}
	cases := []struct {
		name  string
		title types.String
		role  types.String
		want  string
	}{
		{"nothing changed", types.StringValue("A"), types.StringValue("Member"), `{}`},
		{"title only", types.StringValue("B"), types.StringValue("Member"), `{"title":"B"}`},
		{"role only", types.StringValue("A"), types.StringValue("Admin"), `{"properties":{"port_role":"Admin"}}`},
		{"both", types.StringValue("B"), types.StringValue("Admin"), `{"properties":{"port_role":"Admin"},"title":"B"}`},
		{"unconfigured (unknown)", types.StringUnknown(), types.StringUnknown(), `{}`},
		{"unconfigured (null)", types.StringNull(), types.StringNull(), `{}`},
	}
	for _, tc := range cases {
		plan := state
		plan.Title, plan.PortRole, plan.Status = tc.title, tc.role, types.StringUnknown()
		plan.ModeratedBlueprints = types.SetUnknown(types.StringType)
		got := serviceAccountEncodeJSON(t, expandServiceAccountPatch(context.Background(), &plan, &state))
		if got != tc.want {
			t.Errorf("%s: patch = %s, want %s", tc.name, got, tc.want)
		}
		for _, forbidden := range []string{"identifier", "port_type", "status", "team", "relations", "null"} {
			if strings.Contains(got, forbidden) {
				t.Errorf("%s: the patch names %q: %s", tc.name, forbidden, got)
			}
		}
	}
}

// TestServiceAccountCreateConflict (V-U8).
func TestServiceAccountCreateConflict(t *testing.T) {
	id := "bot@serviceaccounts.getport.io"
	t.Run("a 409", func(t *testing.T) {
		c, rec := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			serviceAccountWriteJSON(w, http.StatusConflict, serviceAccountErrorBody("exists"))
		})
		resp := serviceAccountRunCreate(t, &serviceAccountResource{client: c}, serviceAccountMinimalPlan(id))
		text := serviceAccountDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, id) || !strings.Contains(text, "terraform import") {
			t.Errorf("diagnostics: %s", text)
		}
		if len(rec.all()) != 1 {
			t.Errorf("no further request after a 409: %v", rec.lines())
		}
	})
	t.Run("b 422 and the entity exists", func(t *testing.T) {
		c, rec := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				serviceAccountWriteJSON(w, 422, serviceAccountErrorBody("something is wrong"))
				return
			}
			serviceAccountWriteJSON(w, 200, serviceAccountEntityBody(serviceAccountFullEntityJSON))
		})
		resp := serviceAccountRunCreate(t, &serviceAccountResource{client: c}, serviceAccountMinimalPlan(id))
		if !strings.Contains(serviceAccountDiagText(resp.Diagnostics), "terraform import") {
			t.Errorf("diagnostics: %s", serviceAccountDiagText(resp.Diagnostics))
		}
		if rec.count("PATCH")+rec.count("PUT")+rec.count("DELETE") != 0 {
			t.Errorf("an existing entity must never be changed: %v", rec.lines())
		}
	})
	t.Run("c 422 and no entity", func(t *testing.T) {
		c, _ := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				serviceAccountWriteJSON(w, 422, serviceAccountErrorBody("title is invalid"))
				return
			}
			serviceAccountWriteJSON(w, 404, serviceAccountErrorBody("not found"))
		})
		resp := serviceAccountRunCreate(t, &serviceAccountResource{client: c}, serviceAccountMinimalPlan(id))
		text := serviceAccountDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || strings.Contains(text, "terraform import") || !strings.Contains(text, "422") {
			t.Errorf("diagnostics: %s", text)
		}
	})
	t.Run("d 500", func(t *testing.T) {
		c, rec := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			serviceAccountWriteJSON(w, 500, serviceAccountErrorBody("down"))
		})
		resp := serviceAccountRunCreate(t, &serviceAccountResource{client: c}, serviceAccountMinimalPlan(id))
		if !strings.Contains(serviceAccountDiagText(resp.Diagnostics), "may have been created") {
			t.Errorf("diagnostics: %s", serviceAccountDiagText(resp.Diagnostics))
		}
		if len(rec.all()) != 1 {
			t.Errorf("exactly one POST and no adoption: %v", rec.lines())
		}
	})
}

// TestServiceAccountNotServiceAccount (V-U9): a human user is never read, imported or deleted.
func TestServiceAccountNotServiceAccount(t *testing.T) {
	human := serviceAccountEntityBody(`{"identifier":"bot@serviceaccounts.getport.io","title":"A human","properties":{"port_type":"Standard","port_role":"Admin","status":"Active"}}`)
	c, rec := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		serviceAccountWriteJSON(w, 200, human)
	})
	r := &serviceAccountResource{client: c}
	prior := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, serviceAccountFullEntityJSON))

	read := serviceAccountRunRead(t, r, serviceAccountTestState(t, &prior), serviceAccountTestIdentity(t, prior.Identifier.ValueString()))
	if text := serviceAccountDiagText(read.Diagnostics); !read.Diagnostics.HasError() || !strings.Contains(text, "not a service account") || !strings.Contains(text, prior.Identifier.ValueString()) {
		t.Errorf("read diagnostics: %s", text)
	}
	if read.State.Raw.IsNull() {
		t.Errorf("Read must keep the state, so that Terraform stops before any delete")
	}
	if rec.count("DELETE") != 0 || rec.count("PATCH") != 0 {
		t.Errorf("no write may be sent: %v", rec.lines())
	}

	imp := serviceAccountRunImport(r, prior.Identifier.ValueString(), nil)
	if text := serviceAccountDiagText(imp.Diagnostics); !imp.Diagnostics.HasError() || !strings.Contains(text, "not a service account") {
		t.Errorf("import diagnostics: %s", text)
	}
	if !imp.State.Raw.IsNull() {
		t.Errorf("import must write no state")
	}

	ds := serviceAccountRunDataSource(t, c, prior.Identifier.ValueString())
	if text := serviceAccountDiagText(ds.Diagnostics); !ds.Diagnostics.HasError() || !strings.Contains(text, "not a service account") {
		t.Errorf("data source diagnostics: %s", text)
	}
}

// TestServiceAccountImportState (V-U10).
func TestServiceAccountImportState(t *testing.T) {
	c, rec := newServiceAccountTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.EscapedPath(), "missing") {
			serviceAccountWriteJSON(w, 404, serviceAccountErrorBody("nope"))
			return
		}
		serviceAccountWriteJSON(w, 200, serviceAccountEntityBody(serviceAccountFullEntityJSON))
	})
	r := &serviceAccountResource{client: c}

	odd := "a/b:c@serviceaccounts.getport.io"
	resp := serviceAccountRunImport(r, odd, nil)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if got := serviceAccountStateOf(t, resp.State).Identifier.ValueString(); got != odd {
		t.Errorf("state identifier = %q", got)
	}
	if got := serviceAccountIdentityOf(t, resp.Identity); got != odd {
		t.Errorf("identity identifier = %q", got)
	}

	rec.reset()
	resp = serviceAccountRunImport(r, "other@serviceaccounts.getport.io", serviceAccountTestIdentity(t, "id-wins@serviceaccounts.getport.io"))
	if got := serviceAccountStateOf(t, resp.State).Identifier.ValueString(); got != "id-wins@serviceaccounts.getport.io" {
		t.Errorf("the identity must win, got %q", got)
	}
	if !strings.Contains(rec.lines()[0], "id-wins@serviceaccounts.getport.io") {
		t.Errorf("requests: %v", rec.lines())
	}

	resp = serviceAccountRunImport(r, "missing@serviceaccounts.getport.io", nil)
	if text := serviceAccountDiagText(resp.Diagnostics); !resp.Diagnostics.HasError() || !strings.Contains(text, "missing@serviceaccounts.getport.io") {
		t.Errorf("a missing account: %s", text)
	}

	rec.reset()
	resp = serviceAccountRunImport(r, "bot@example.com", nil)
	if text := serviceAccountDiagText(resp.Diagnostics); !resp.Diagnostics.HasError() || !strings.Contains(text, "serviceaccounts.getport.io") {
		t.Errorf("an invalid ID must state the expected format: %s", text)
	}
	if len(rec.all()) != 0 {
		t.Errorf("an invalid ID must send no request: %v", rec.lines())
	}
}

// TestServiceAccountErrorMapping (V-U11).
func TestServiceAccountErrorMapping(t *testing.T) {
	attrErr := func(diags diag.Diagnostics) string {
		for _, d := range diags.Errors() {
			if w, ok := d.(diag.DiagnosticWithPath); ok {
				return w.Path().String()
			}
		}
		return ""
	}
	apiErr := func(status int, message string) error {
		return &portclient.ServiceAccountError{Status: status, Code: "c", Message: message, TraceID: "t-1"}
	}

	var d diag.Diagnostics
	serviceAccountAddError(&d, "s", apiErr(422, "port_role must be one of the allowed values"), true)
	if attrErr(d) != "port_role" {
		t.Errorf("422 naming port_role: attribute = %q", attrErr(d))
	}
	d = nil
	serviceAccountAddError(&d, "s", apiErr(422, "nothing known is named"), true)
	if !d.HasError() || attrErr(d) != "" {
		t.Errorf("422 naming nothing: %v", d)
	}
	d = nil
	serviceAccountAddError(&d, "s", apiErr(403, "forbidden"), true)
	if !strings.Contains(serviceAccountDiagText(d), "permission to create and delete users") {
		t.Errorf("403: %s", serviceAccountDiagText(d))
	}
	d = nil
	serviceAccountAddError(&d, "s", apiErr(404, "no blueprint"), true)
	if !strings.Contains(serviceAccountDiagText(d), "_user") {
		t.Errorf("404 on create: %s", serviceAccountDiagText(d))
	}
	for _, status := range []int{401, 500} {
		d = nil
		serviceAccountAddError(&d, "s", apiErr(status, "bad"), false)
		text := serviceAccountDiagText(d)
		if !strings.Contains(text, "HTTP") || !strings.Contains(text, "t-1") {
			t.Errorf("%d: %s", status, text)
		}
	}
	if errors.Is(apiErr(404, ""), portclient.ErrNotFound) {
		t.Errorf("a hand-built error has no cause")
	}
}

// TestServiceAccountSchema (V-U13).
func TestServiceAccountSchema(t *testing.T) {
	server := newServiceAccountSchemaServer(t)
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rs, ok := resp.ResourceSchemas["port_service_account"]
	if !ok {
		t.Fatal("port_service_account is not a resource")
	}
	ds, ok := resp.DataSourceSchemas["port_service_account"]
	if !ok {
		t.Fatal("port_service_account is not a data source")
	}
	if _, listed := resp.ListResourceSchemas["port_service_account"]; listed {
		t.Error("port_service_account must not be a list resource")
	}
	attrs := map[string]*tfprotov6.SchemaAttribute{}
	for _, a := range rs.Block.Attributes {
		attrs[a.Name] = a
	}
	check := func(name string, required, optional, computed bool) {
		a := attrs[name]
		if a == nil {
			t.Fatalf("attribute %q missing", name)
		}
		if a.Required != required || a.Optional != optional || a.Computed != computed || a.Sensitive || a.WriteOnly {
			t.Errorf("%s: required=%v optional=%v computed=%v sensitive=%v writeOnly=%v", name, a.Required, a.Optional, a.Computed, a.Sensitive, a.WriteOnly)
		}
	}
	check("identifier", true, false, false)
	check("title", false, true, true)
	check("port_role", false, true, true)
	check("status", false, false, true)
	check("credentials_secret_name", false, true, false)
	// Ticket K2: the client ID is Computed only and not sensitive. Ticket R6: moderated_blueprints is a set.
	check("client_id", false, false, true)
	check("moderated_blueprints", false, true, true)
	if got := attrs["moderated_blueprints"].Type; !got.Equal(tftypes.Set{ElementType: tftypes.String}) {
		t.Errorf("moderated_blueprints type = %v, want a set of strings", got)
	}
	for _, a := range ds.Block.Attributes {
		if a.Name == "credentials_secret_name" || a.Name == "client_id" || a.Name == "moderated_blueprints" || a.Sensitive {
			t.Errorf("the data source must have no %q", a.Name)
		}
	}
	if _, listed := resp.ResourceSchemas["port_service_account"]; !listed || len(rs.Block.Attributes) != 8 {
		t.Errorf("the resource has %d attributes, want 8", len(rs.Block.Attributes))
	}

	// No default on the schema attributes; the only state carry-over is client_id.
	s := serviceAccountResourceSchema(context.Background())
	for _, name := range []string{"title", "port_role", "credentials_secret_name"} {
		a := s.Attributes[name].(schema.StringAttribute)
		if a.Default != nil {
			t.Errorf("%s has a default", name)
		}
	}
	if s.Attributes["moderated_blueprints"].(schema.SetAttribute).Default != nil {
		t.Error("moderated_blueprints has a default")
	}
	for name, a := range s.Attributes {
		carriesState := false
		switch typed := a.(type) {
		case schema.StringAttribute:
			for _, pm := range typed.PlanModifiers {
				if strings.Contains(pm.Description(context.Background()), "will not change") {
					carriesState = true
				}
			}
		case schema.SetAttribute:
			carriesState = len(typed.PlanModifiers) > 0
		}
		if carriesState != (name == "client_id") {
			t.Errorf("%s: UseStateForUnknown = %v, want only client_id", name, carriesState)
		}
	}

	// Plans that replace.
	h := newServiceAccountHarness(t, (&serviceAccountFake{}).handler)
	replaces := func(prior, cfg map[string]string, attr string) bool {
		priorV := h.config(prior)
		var pm map[string]tftypes.Value
		_ = priorV.As(&pm)
		pm["status"] = tftypes.NewValue(tftypes.String, "Active")
		priorV = tftypes.NewValue(h.typ, pm)
		_, _, presp := h.plan(priorV, h.config(cfg), nil)
		for _, p := range presp.RequiresReplace {
			if p.String() == "AttributeName(\""+attr+"\")" {
				return true
			}
		}
		return false
	}
	base := map[string]string{"identifier": serviceAccountTestIdentifier}
	withName := func(n string) map[string]string {
		return map[string]string{"identifier": serviceAccountTestIdentifier, "credentials_secret_name": n}
	}
	if !replaces(base, map[string]string{"identifier": "other@serviceaccounts.getport.io"}, "identifier") {
		t.Error("an identifier change must replace")
	}
	if !replaces(base, withName("a"), "credentials_secret_name") {
		t.Error("null -> a must replace")
	}
	if !replaces(withName("a"), withName("b"), "credentials_secret_name") {
		t.Error("a -> b must replace")
	}
	if !replaces(withName("a"), base, "credentials_secret_name") {
		t.Error("a -> null must replace")
	}

	// client_id: a plan that changes only the title keeps it equal to state (UseStateForUnknown).
	priorV := h.config(base)
	var pm map[string]tftypes.Value
	_ = priorV.As(&pm)
	pm["status"] = tftypes.NewValue(tftypes.String, "Active")
	pm["client_id"] = tftypes.NewValue(tftypes.String, "state-client-id")
	priorV = tftypes.NewValue(h.typ, pm)
	planned, _, presp := h.plan(priorV, h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "title": "New"}), nil)
	if errs := serviceAccountProtoErrors(presp.Diagnostics); len(errs) > 0 {
		t.Fatalf("plan: %v", errs)
	}
	if got := h.attr(planned, "client_id"); got != "state-client-id" {
		t.Errorf("planned client_id = %q, want the state value", got)
	}
	if got := h.attr(planned, "status"); got != "<unknown>" && got != "Active" {
		t.Errorf("planned status = %q", got)
	}

	// moderated_blueprints validators: [] and [""] fail at plan; a Moderator without blueprints does
	// not (R5: Port's 422 is the check).
	validate := func(values map[string]string) []string {
		resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_service_account", Config: h.dyn(h.config(values))})
		if err != nil {
			t.Fatal(err)
		}
		return serviceAccountProtoErrors(resp.Diagnostics)
	}
	for name, v := range map[string]string{"empty set": "[]", "empty element": ""} {
		errs := validate(map[string]string{"identifier": serviceAccountTestIdentifier, "moderated_blueprints": v})
		if len(errs) == 0 {
			t.Errorf("%s: want a plan-time error", name)
		}
	}
	if errs := validate(map[string]string{"identifier": serviceAccountTestIdentifier, "port_role": "Moderator"}); len(errs) != 0 {
		t.Errorf("a Moderator without moderated_blueprints must not fail at plan: %v", errs)
	}
	if errs := validate(map[string]string{"identifier": serviceAccountTestIdentifier, "port_role": "Moderator", "moderated_blueprints": "_scorecard"}); len(errs) != 0 {
		t.Errorf("a Moderator with moderated_blueprints must validate: %v", errs)
	}

}

func newServiceAccountSchemaServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	return newServiceAccountHarness(t, (&serviceAccountFake{}).handler).server
}

// TestServiceAccountDelete (V-U14): destroy without hand-off secrets is a disable and a delete.
func TestServiceAccountDelete(t *testing.T) {
	state := serviceAccountStateModel(t, serviceAccountDecodeEntity(t, serviceAccountFullEntityJSON))
	state.CredentialsSecretName = types.StringValue("bot_ci") // state alone never triggers a secrets call
	run := func(t *testing.T, patch, del int) (*serviceAccountRecorder, string, bool) {
		f := &serviceAccountFake{patchStatus: patch, delStatus: del}
		c, rec := newServiceAccountTestClient(t, f.handler)
		resp := serviceAccountRunDelete(t, &serviceAccountResource{client: c}, state)
		return rec, serviceAccountDiagText(resp.Diagnostics), resp.Diagnostics.HasError() || resp.State.Raw.IsNull()
	}

	rec, text, bad := run(t, 0, 0)
	if bad {
		t.Fatalf("diagnostics: %s", text)
	}
	seen := rec.all()
	if len(seen) != 2 || seen[0].Method != "PATCH" || seen[0].Body != `{"properties":{"status":"Disabled"}}` ||
		seen[1].Method != "DELETE" || seen[1].Query != "delete_dependents=false" {
		t.Errorf("requests: %+v", seen)
	}
	for _, s := range seen {
		if strings.Contains(s.Path, "secrets") || strings.Contains(s.Path, "auth") {
			t.Errorf("no secrets call: %s", s.Path)
		}
	}

	rec, text, bad = run(t, 404, 0)
	if bad || len(rec.all()) != 1 {
		t.Errorf("PATCH 404: want one request and no error, got %v %s", rec.lines(), text)
	}
	rec, text, _ = run(t, 500, 0)
	if !strings.Contains(text, "500") || len(rec.all()) != 1 || rec.count("DELETE") != 0 {
		t.Errorf("PATCH 500: %v %s", rec.lines(), text)
	}
	rec, text, bad = run(t, 0, 404)
	if bad || len(rec.all()) != 2 {
		t.Errorf("DELETE 404: %v %s", rec.lines(), text)
	}
	_, text, _ = run(t, 0, 500)
	if !strings.Contains(text, "disabled but still exists") {
		t.Errorf("DELETE 500: %s", text)
	}
}
