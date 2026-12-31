// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	serviceAccountTestIdentifier   = "bot@serviceaccounts.getport.io"
	serviceAccountSentinelClientID = "sentinel-client-id-7f3a"
	serviceAccountSentinelSecret   = "sentinel-client-secret-9c1e"
	serviceAccountSentinelToken    = "sentinel-token-5d2b"
	serviceAccountTestIDSecret     = "bot_ci_client_id"
	serviceAccountTestKeySecret    = "bot_ci_client_secret"
	serviceAccountHandoffText      = "Port service account credential written by Terraform (port_service_account)"
)

type serviceAccountSeen struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   string
}

func (s serviceAccountSeen) line() string { return s.Method + " " + s.Path }

type serviceAccountRecorder struct {
	mu   sync.Mutex
	seen []serviceAccountSeen
}

func (r *serviceAccountRecorder) all() []serviceAccountSeen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]serviceAccountSeen(nil), r.seen...)
}

func (r *serviceAccountRecorder) lines() []string {
	var out []string
	for _, s := range r.all() {
		out = append(out, s.line())
	}
	return out
}

func (r *serviceAccountRecorder) count(method string) int {
	n := 0
	for _, s := range r.all() {
		if s.Method == method {
			n++
		}
	}
	return n
}

func (r *serviceAccountRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = nil
}

// serviceAccountServer serves handler and records every request.
func serviceAccountServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *serviceAccountRecorder) {
	t.Helper()
	rec := &serviceAccountRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		rec.mu.Lock()
		rec.seen = append(rec.seen, serviceAccountSeen{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: string(body)})
		rec.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// newServiceAccountTestClient serves handler behind a client with a static token and records every request.
func newServiceAccountTestClient(t *testing.T, handler http.HandlerFunc) (*portclient.Client, *serviceAccountRecorder) {
	t.Helper()
	srv, rec := serviceAccountServer(t, handler)
	return portclient.NewClient(srv.URL, "", "", "static-token"), rec
}

func serviceAccountWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func serviceAccountErrorBody(message string) string {
	return `{"ok":false,"error":"invalid_request","message":"` + strings.ReplaceAll(message, `"`, `\"`) + `"}`
}

// serviceAccountFullEntityJSON is an entity with everything Port can return: foreign keys the resource must
// ignore (team, icon, relations, moderated_blueprints, an extension property) and the owned ones.
const serviceAccountFullEntityJSON = `{"identifier":"bot@serviceaccounts.getport.io","title":"Bot","icon":"User","team":["platform"],"blueprint":"_user","relations":{"jira_user":"j"},"properties":{"port_type":"Service Account","port_role":"Moderator","status":"Active","moderated_blueprints":["svc"],"x_custom":"keep me"}}`

func serviceAccountEntityBody(entityJSON string) string {
	return `{"ok":true,"entity":` + entityJSON + `}`
}

// serviceAccountCreatedBody is a create response: the entity plus the one-time credentials.
func serviceAccountCreatedBody(entityJSON string) string {
	return `{"ok":true,"entity":` + entityJSON + `,"additionalData":{"credentials":{"clientId":"` + serviceAccountSentinelClientID + `","clientSecret":"` + serviceAccountSentinelSecret + `"}}}`
}

func serviceAccountTokenBody() string {
	return `{"ok":true,"accessToken":"` + serviceAccountSentinelToken + `","expiresIn":86400,"tokenType":"Bearer"}`
}

func serviceAccountDecodeEntity(t *testing.T, entityJSON string) *portclient.ServiceAccountEntity {
	t.Helper()
	c, _ := newServiceAccountTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		serviceAccountWriteJSON(w, http.StatusOK, serviceAccountEntityBody(entityJSON))
	})
	e, err := c.GetServiceAccount(context.Background(), "x")
	if err != nil {
		t.Fatalf("decode %s: %v", entityJSON, err)
	}
	return e
}

func serviceAccountNullTimeouts() timeouts.Value {
	return timeouts.Value{Object: types.ObjectNull(map[string]attr.Type{
		"create": types.StringType,
		"delete": types.StringType,
		"update": types.StringType,
	})}
}

// serviceAccountMinimalPlan is the plan Terraform builds for a config with only the identifier.
func serviceAccountMinimalPlan(identifier string) serviceAccountModel {
	return serviceAccountModel{
		Identifier:            types.StringValue(identifier),
		Title:                 types.StringUnknown(),
		PortRole:              types.StringUnknown(),
		ModeratedBlueprints:   types.SetUnknown(types.StringType),
		ClientID:              types.StringUnknown(),
		Status:                types.StringUnknown(),
		CredentialsSecretName: types.StringNull(),
		Timeouts:              serviceAccountNullTimeouts(),
	}
}

// serviceAccountStateModel flattens an entity into a state model with null timeouts and no secret name.
func serviceAccountStateModel(t *testing.T, e *portclient.ServiceAccountEntity) serviceAccountModel {
	t.Helper()
	m := serviceAccountModel{Timeouts: serviceAccountNullTimeouts(), CredentialsSecretName: types.StringNull(), ClientID: types.StringNull()}
	flattenServiceAccount(e, &m)
	return m
}

func serviceAccountTestState(t *testing.T, m *serviceAccountModel) tfsdk.State {
	t.Helper()
	st := tfsdk.State{Schema: serviceAccountResourceSchema(context.Background())}
	if diags := st.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("state set: %v", diags)
	}
	return st
}

func serviceAccountTestPlan(t *testing.T, m *serviceAccountModel) tfsdk.Plan {
	t.Helper()
	p := tfsdk.Plan{Schema: serviceAccountResourceSchema(context.Background())}
	if diags := p.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("plan set: %v", diags)
	}
	return p
}

func serviceAccountNullState() tfsdk.State {
	s := serviceAccountResourceSchema(context.Background())
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
}

func serviceAccountEmptyIdentity() *tfsdk.ResourceIdentity {
	s := serviceAccountIdentitySchema()
	return &tfsdk.ResourceIdentity{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
}

func serviceAccountTestIdentity(t *testing.T, identifier string) *tfsdk.ResourceIdentity {
	t.Helper()
	id := serviceAccountEmptyIdentity()
	if diags := id.Set(context.Background(), &serviceAccountIdentityModel{Identifier: types.StringValue(identifier)}); diags.HasError() {
		t.Fatalf("identity set: %v", diags)
	}
	return id
}

func serviceAccountIdentityOf(t *testing.T, id *tfsdk.ResourceIdentity) string {
	t.Helper()
	var m serviceAccountIdentityModel
	if diags := id.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("identity get: %v", diags)
	}
	return m.Identifier.ValueString()
}

func serviceAccountStateOf(t *testing.T, st tfsdk.State) serviceAccountModel {
	t.Helper()
	var m serviceAccountModel
	if diags := st.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("state get: %v", diags)
	}
	return m
}

func serviceAccountDiagText(diags diag.Diagnostics) string {
	var b strings.Builder
	for _, d := range diags {
		b.WriteString(d.Summary())
		b.WriteString(" ")
		b.WriteString(d.Detail())
		b.WriteString("\n")
	}
	return b.String()
}

func serviceAccountRunCreate(t *testing.T, r *serviceAccountResource, plan serviceAccountModel) *resource.CreateResponse {
	t.Helper()
	resp := &resource.CreateResponse{State: serviceAccountNullState(), Identity: serviceAccountEmptyIdentity()}
	r.Create(context.Background(), resource.CreateRequest{Plan: serviceAccountTestPlan(t, &plan)}, resp)
	return resp
}

func serviceAccountRunRead(t *testing.T, r *serviceAccountResource, state tfsdk.State, identity *tfsdk.ResourceIdentity) *resource.ReadResponse {
	t.Helper()
	resp := &resource.ReadResponse{State: state, Identity: identity}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)
	return resp
}

func serviceAccountRunDelete(t *testing.T, r *serviceAccountResource, state serviceAccountModel) *resource.DeleteResponse {
	t.Helper()
	st := serviceAccountTestState(t, &state)
	resp := &resource.DeleteResponse{State: st}
	r.Delete(context.Background(), resource.DeleteRequest{State: st}, resp)
	return resp
}

func serviceAccountRunImport(r *serviceAccountResource, id string, identity *tfsdk.ResourceIdentity) *resource.ImportStateResponse {
	resp := &resource.ImportStateResponse{State: serviceAccountNullState(), Identity: serviceAccountEmptyIdentity()}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: id, Identity: identity}, resp)
	return resp
}

// serviceAccountFake is a scripted Port for the hand-off tests. Zero values mean the happy answer.
type serviceAccountFake struct {
	mu sync.Mutex
	// secretGet is the GET status per secret name (default 404); secretGetAll overrides it for every name.
	secretGet    map[string]int
	secretGetAll int
	createStatus int
	createBody   string
	getBody      string
	// secretPost is the POST status per secret name (default 201).
	secretPost        map[string]int
	secretPostMessage string
	// tokenSeq is the sequence of token statuses; the last one repeats. Default: 200.
	tokenSeq   []int
	tokenCalls int
	// tokenNoRetryAfter drops the Retry-After header of failed token answers, so the client's own waits apply.
	tokenNoRetryAfter bool
	secretDel         map[string]int
	patchStatus       int
	delStatus         int
}

func (f *serviceAccountFake) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.EscapedPath()
	switch {
	case strings.HasPrefix(path, "/v1/organization/secrets/") && r.Method == http.MethodGet:
		name := strings.TrimPrefix(path, "/v1/organization/secrets/")
		status := f.secretGet[name]
		if f.secretGetAll != 0 {
			status = f.secretGetAll
		}
		if status == 0 {
			status = http.StatusNotFound
		}
		if status == http.StatusOK {
			serviceAccountWriteJSON(w, 200, `{"ok":true,"secret":{"secretName":"`+name+`"}}`)
			return
		}
		serviceAccountWriteJSON(w, status, serviceAccountErrorBody("secret lookup"))
	case path == "/v1/organization/secrets" && r.Method == http.MethodPost:
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			SecretName string `json:"secretName"`
		}
		_ = json.Unmarshal(raw, &body)
		status := f.secretPost[body.SecretName]
		if status == 0 {
			status = http.StatusCreated
		}
		if status >= 300 {
			w.Header().Set("X-Trace-Id", "trace-secret")
			serviceAccountWriteJSON(w, status, serviceAccountErrorBody(f.secretPostMessage))
			return
		}
		serviceAccountWriteJSON(w, status, `{"ok":true}`)
	case strings.HasPrefix(path, "/v1/organization/secrets/") && r.Method == http.MethodDelete:
		name := strings.TrimPrefix(path, "/v1/organization/secrets/")
		status := f.secretDel[name]
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 300 {
			serviceAccountWriteJSON(w, status, serviceAccountErrorBody("secret delete "+serviceAccountSentinelSecret))
			return
		}
		serviceAccountWriteJSON(w, status, `{"ok":true}`)
	case path == "/v1/auth/access_token" && r.Method == http.MethodPost:
		status := http.StatusOK
		if len(f.tokenSeq) > 0 {
			i := f.tokenCalls
			if i >= len(f.tokenSeq) {
				i = len(f.tokenSeq) - 1
			}
			status = f.tokenSeq[i]
		}
		f.tokenCalls++
		if status == http.StatusOK {
			serviceAccountWriteJSON(w, 200, serviceAccountTokenBody())
			return
		}
		if !f.tokenNoRetryAfter {
			w.Header().Set("Retry-After", "0")
		}
		w.Header().Set("X-Trace-Id", "trace-token")
		serviceAccountWriteJSON(w, status, serviceAccountErrorBody("bad pair "+serviceAccountSentinelSecret))
	case path == "/v1/blueprints/_user/entities" && r.Method == http.MethodPost:
		status := f.createStatus
		if status == 0 {
			status = http.StatusCreated
		}
		body := f.createBody
		if body == "" {
			body = serviceAccountCreatedBody(serviceAccountFullEntityJSON)
		}
		serviceAccountWriteJSON(w, status, body)
	case strings.HasPrefix(path, "/v1/blueprints/_user/entities/") && r.Method == http.MethodGet:
		body := f.getBody
		if body == "" {
			body = serviceAccountEntityBody(serviceAccountFullEntityJSON)
		}
		serviceAccountWriteJSON(w, 200, body)
	case strings.HasPrefix(path, "/v1/blueprints/_user/entities/") && r.Method == http.MethodPatch:
		status := f.patchStatus
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 300 {
			w.Header().Set("X-Trace-Id", "trace-patch")
			serviceAccountWriteJSON(w, status, serviceAccountErrorBody("patch failed "+serviceAccountSentinelSecret))
			return
		}
		serviceAccountWriteJSON(w, status, serviceAccountEntityBody(serviceAccountPatched(r)))
	case strings.HasPrefix(path, "/v1/blueprints/_user/entities/") && r.Method == http.MethodDelete:
		status := f.delStatus
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 300 {
			w.Header().Set("X-Trace-Id", "trace-delete")
			serviceAccountWriteJSON(w, status, serviceAccountErrorBody("delete failed"))
			return
		}
		serviceAccountWriteJSON(w, status, `{"ok":true}`)
	default:
		serviceAccountWriteJSON(w, http.StatusTeapot, `{"ok":false}`)
	}
}

// serviceAccountHarness drives the provider through the Terraform protocol, so private state and the framework's
// create/taint semantics are real.
type serviceAccountHarness struct {
	t      *testing.T
	server tfprotov6.ProviderServer
	typ    tftypes.Object
	rec    *serviceAccountRecorder
}

func newServiceAccountHarness(t *testing.T, handler http.HandlerFunc) *serviceAccountHarness {
	t.Helper()
	srv, rec := serviceAccountServer(t, handler)
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "static-token")
	t.Setenv("PORT_BASE_URL", srv.URL)
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	schemaResp, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	provType := schemaResp.Provider.ValueType()
	cfg, err := tfprotov6.NewDynamicValue(provType, serviceAccountNullObject(provType))
	if err != nil {
		t.Fatal(err)
	}
	cresp, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &cfg, TerraformVersion: "1.12.2"})
	if err != nil || len(serviceAccountProtoErrors(cresp.Diagnostics)) > 0 {
		t.Fatalf("configure: %v %v", err, cresp.Diagnostics)
	}
	rs := schemaResp.ResourceSchemas["port_service_account"]
	if rs == nil {
		t.Fatal("port_service_account is not in the provider schema")
	}
	return &serviceAccountHarness{t: t, server: server, typ: rs.ValueType().(tftypes.Object), rec: rec}
}

// serviceAccountNullObject is an object value with every attribute null.
func serviceAccountNullObject(typ tftypes.Type) tftypes.Value {
	obj := typ.(tftypes.Object)
	attrs := map[string]tftypes.Value{}
	for name, at := range obj.AttributeTypes {
		attrs[name] = tftypes.NewValue(at, nil)
	}
	return tftypes.NewValue(typ, attrs)
}

func serviceAccountProtoErrors(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return out
}

// config builds a resource config: every attribute null except the given ones.
func (h *serviceAccountHarness) config(values map[string]string) tftypes.Value {
	attrs := map[string]tftypes.Value{}
	for name, at := range h.typ.AttributeTypes {
		if v, ok := values[name]; ok && name == "moderated_blueprints" {
			// A comma-separated list of blueprint identifiers becomes a set.
			// "[]" is the empty set.
			elems := []tftypes.Value{}
			if v != "[]" {
				for _, e := range strings.Split(v, ",") {
					elems = append(elems, tftypes.NewValue(tftypes.String, e))
				}
			}
			attrs[name] = tftypes.NewValue(at, elems)
		} else if ok {
			attrs[name] = tftypes.NewValue(at, v)
		} else {
			attrs[name] = tftypes.NewValue(at, nil)
		}
	}
	return tftypes.NewValue(h.typ, attrs)
}

func (h *serviceAccountHarness) dyn(v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	d, err := tfprotov6.NewDynamicValue(h.typ, v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &d
}

func (h *serviceAccountHarness) decode(d *tfprotov6.DynamicValue) tftypes.Value {
	h.t.Helper()
	if d == nil {
		return tftypes.NewValue(h.typ, nil)
	}
	v, err := d.Unmarshal(h.typ)
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

func (h *serviceAccountHarness) null() tftypes.Value { return tftypes.NewValue(h.typ, nil) }

// plan plans prior -> config (a create when prior is null).
func (h *serviceAccountHarness) plan(prior, config tftypes.Value, priorPrivate []byte) (tftypes.Value, []byte, *tfprotov6.PlanResourceChangeResponse) {
	h.t.Helper()
	proposed := config
	if !prior.IsNull() {
		proposed = serviceAccountProposed(h.typ, prior, config)
	}
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: "port_service_account", PriorState: h.dyn(prior), ProposedNewState: h.dyn(proposed), Config: h.dyn(config), PriorPrivate: priorPrivate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.decode(resp.PlannedState), resp.PlannedPrivate, resp
}

// serviceAccountProposed mimics Terraform's proposed new state: config values win, and null optional+computed
// config values keep the prior value.
func serviceAccountProposed(typ tftypes.Object, prior, config tftypes.Value) tftypes.Value {
	var p, c map[string]tftypes.Value
	_ = prior.As(&p)
	_ = config.As(&c)
	out := map[string]tftypes.Value{}
	for name, at := range typ.AttributeTypes {
		switch name {
		case "title", "port_role", "status", "moderated_blueprints":
			if c[name].IsNull() {
				out[name] = p[name]
			} else {
				out[name] = c[name]
			}
		case "client_id":
			// Computed only: the proposed value is the prior one.
			out[name] = p[name]
		default:
			out[name] = tftypes.NewValue(at, nil)
			if !c[name].IsNull() {
				out[name] = c[name]
			}
		}
	}
	return tftypes.NewValue(typ, out)
}

// apply applies a planned state. The new state is null after a delete or a failed create.
func (h *serviceAccountHarness) apply(prior, planned, config tftypes.Value, plannedPrivate []byte) (tftypes.Value, []byte, []string) {
	h.t.Helper()
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: "port_service_account", PriorState: h.dyn(prior), PlannedState: h.dyn(planned), Config: h.dyn(config), PlannedPrivate: plannedPrivate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.decode(resp.NewState), resp.Private, serviceAccountProtoErrors(resp.Diagnostics)
}

// create plans and applies a create.
func (h *serviceAccountHarness) create(values map[string]string) (tftypes.Value, []byte, []string, tftypes.Value) {
	h.t.Helper()
	cfg := h.config(values)
	planned, plannedPrivate, presp := h.plan(h.null(), cfg, nil)
	if errs := serviceAccountProtoErrors(presp.Diagnostics); len(errs) > 0 {
		h.t.Fatalf("plan failed: %v", errs)
	}
	state, private, errs := h.apply(h.null(), planned, cfg, plannedPrivate)
	return state, private, errs, cfg
}

func (h *serviceAccountHarness) read(state tftypes.Value, private []byte) (tftypes.Value, []byte, []string) {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: "port_service_account", CurrentState: h.dyn(state), Private: private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.decode(resp.NewState), resp.Private, serviceAccountProtoErrors(resp.Diagnostics)
}

func (h *serviceAccountHarness) destroy(state tftypes.Value, private []byte) []string {
	h.t.Helper()
	_, _, errs := h.apply(state, h.null(), h.null(), private)
	return errs
}

// attr reads one attribute of an object value as a string ("" for null).
func (h *serviceAccountHarness) attr(v tftypes.Value, name string) string {
	h.t.Helper()
	if v.IsNull() {
		return "<null state>"
	}
	var m map[string]tftypes.Value
	if err := v.As(&m); err != nil {
		h.t.Fatal(err)
	}
	if m[name].IsNull() {
		return ""
	}
	if !m[name].IsKnown() {
		return "<unknown>"
	}
	var s string
	if err := m[name].As(&s); err != nil {
		h.t.Fatal(err)
	}
	return s
}

// serviceAccountPrivateJSON builds provider private state bytes that hold the given hand-off secret names.
func serviceAccountPrivateJSON(names []string) []byte {
	list, _ := json.Marshal(names)
	out, _ := json.Marshal(map[string][]byte{serviceAccountPrivateKey: list})
	return out
}

// serviceAccountPrivateNamesOf reads the hand-off secret names from private bytes.
func serviceAccountPrivateNamesOf(t *testing.T, private []byte) []string {
	t.Helper()
	if len(private) == 0 {
		return nil
	}
	var m map[string][]byte
	if err := json.Unmarshal(private, &m); err != nil {
		t.Fatalf("private state %s: %v", private, err)
	}
	raw, ok := m[serviceAccountPrivateKey]
	if !ok {
		return nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatal(err)
	}
	return names
}

// serviceAccountNoSentinels fails when text holds a credential sentinel, the token, or a response key name.
func serviceAccountNoSentinels(t *testing.T, label, text string, extra ...string) {
	t.Helper()
	for _, s := range append([]string{serviceAccountSentinelClientID, serviceAccountSentinelSecret, serviceAccountSentinelToken}, extra...) {
		if strings.Contains(text, s) {
			t.Errorf("%s contains %q", label, s)
		}
	}
}

// serviceAccountNoSecrets fails when text holds the client secret, the access token or a response key name. The
// client ID is not a secret: where a client ID may appear on purpose, this is the check to use.
func serviceAccountNoSecrets(t *testing.T, label, text string, extra ...string) {
	t.Helper()
	for _, s := range append([]string{serviceAccountSentinelSecret, serviceAccountSentinelToken}, extra...) {
		if strings.Contains(text, s) {
			t.Errorf("%s contains %q", label, s)
		}
	}
}

// serviceAccountPatched is the full entity with the title, port_role and moderated_blueprints of a PATCH body
// applied.
func serviceAccountPatched(r *http.Request) string {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Title      string `json:"title"`
		Properties struct {
			PortRole            string   `json:"port_role"`
			ModeratedBlueprints []string `json:"moderated_blueprints"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(raw, &body)
	out := serviceAccountFullEntityJSON
	if body.Title != "" {
		out = strings.Replace(out, `"title":"Bot"`, `"title":`+strconv.Quote(body.Title), 1)
	}
	if body.Properties.PortRole != "" {
		out = strings.Replace(out, `"port_role":"Moderator"`, `"port_role":`+strconv.Quote(body.Properties.PortRole), 1)
	}
	if body.Properties.ModeratedBlueprints != nil {
		out = strings.Replace(out, `"moderated_blueprints":["svc"]`, `"moderated_blueprints":`+serviceAccountMarshalJSON(body.Properties.ModeratedBlueprints), 1)
	}
	return out
}

// importID runs ImportResourceState and returns the imported state and private bytes.
func (h *serviceAccountHarness) importID(id string) (tftypes.Value, []byte, []string) {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: "port_service_account", ID: id})
	if err != nil {
		h.t.Fatal(err)
	}
	if len(resp.ImportedResources) == 0 {
		return h.null(), nil, serviceAccountProtoErrors(resp.Diagnostics)
	}
	return h.decode(resp.ImportedResources[0].State), resp.ImportedResources[0].Private, serviceAccountProtoErrors(resp.Diagnostics)
}

// withTimeout returns the config with timeouts.create set.
func (h *serviceAccountHarness) withTimeout(cfg tftypes.Value, create string) tftypes.Value {
	var m map[string]tftypes.Value
	_ = cfg.As(&m)
	tt := h.typ.AttributeTypes["timeouts"]
	attrs := map[string]tftypes.Value{}
	for name, at := range tt.(tftypes.Object).AttributeTypes {
		attrs[name] = tftypes.NewValue(at, nil)
	}
	attrs["create"] = tftypes.NewValue(tftypes.String, create)
	m["timeouts"] = tftypes.NewValue(tt, attrs)
	return tftypes.NewValue(h.typ, m)
}

func serviceAccountMarshalJSON(v any) string {
	out, _ := json.Marshal(v)
	return string(out)
}

// setAttr reads one set-of-strings attribute of an object value, sorted ("<null>" marker as nil, ok=false).
func (h *serviceAccountHarness) setAttr(v tftypes.Value, name string) ([]string, bool) {
	h.t.Helper()
	var m map[string]tftypes.Value
	if err := v.As(&m); err != nil {
		h.t.Fatal(err)
	}
	if m[name].IsNull() {
		return nil, false
	}
	var elems []tftypes.Value
	if err := m[name].As(&elems); err != nil {
		h.t.Fatal(err)
	}
	out := make([]string, 0, len(elems))
	for _, e := range elems {
		var s string
		if err := e.As(&s); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out, true
}

func serviceAccountEncodeJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
