// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// webhookDiagAttribute returns the attribute path of a diagnostic, "" for a general error.
func webhookDiagAttribute(d diag.Diagnostic) string {
	if withPath, ok := d.(diag.DiagnosticWithPath); ok {
		return withPath.Path().String()
	}
	return ""
}

func webhookMinimalPlan(identifier string) webhookModel {
	plan := webhookNullModel()
	plan.Title = types.StringValue("Unit")
	if identifier != "" {
		plan.Identifier = types.StringValue(identifier)
	}
	return plan
}

// TestWebhookCreateDecodesIdentifier is V-A1b: the identifier Port generates is read from the answer wherever it is, and
// an answer without one is an error that sends no second POST.
func TestWebhookCreateDecodesIdentifier(t *testing.T) {
	for _, key := range []string{"integration", "webhook", ""} {
		fake := newWebhookFakePort()
		fake.envelopeKey = key
		r := &webhookResource{client: webhookTestClient(t, fake)}
		resp, state := webhookTestCreate(t, r, webhookMinimalPlan(""), webhookMinimalPlan(""))
		if resp.Diagnostics.HasError() {
			t.Fatalf("envelope %q: %v", key, resp.Diagnostics.Errors())
		}
		if state.Identifier.ValueString() != "generated-1" || state.WebhookKey.ValueString() != "key-generated-1" || !state.Enabled.ValueBool() {
			t.Fatalf("envelope %q: state %+v", key, state)
		}
		var identity webhookIdentityModel
		if diags := resp.Identity.Get(context.Background(), &identity); diags.HasError() || identity.Identifier.ValueString() != "generated-1" {
			t.Fatalf("identity: %v %v", identity, diags)
		}
	}

	fake := newWebhookFakePort()
	fake.noIdentity = true
	r := &webhookResource{client: webhookTestClient(t, fake)}
	resp, _ := webhookTestCreate(t, r, webhookMinimalPlan(""), webhookMinimalPlan(""))
	if !resp.Diagnostics.HasError() {
		t.Fatal("an answer without an identifier and no configured one must fail")
	}
	if fake.count("POST") != 1 {
		t.Fatalf("exactly one POST is sent, got %d", fake.count("POST"))
	}
}

// TestWebhookCreateRefusesAnExistingWebhook is V-A6b.
func TestWebhookCreateRefusesAnExistingWebhook(t *testing.T) {
	// The pre-check finds it: no POST.
	fake := newWebhookFakePort()
	fake.seed(map[string]any{"identifier": "taken", "title": "Original", "enabled": true})
	r := &webhookResource{client: webhookTestClient(t, fake)}
	resp, _ := webhookTestCreate(t, r, webhookMinimalPlan("taken"), webhookMinimalPlan("taken"))
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "already exists") || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "terraform import port_webhook") {
		t.Fatalf("expected an already-exists error with the import command, got %v", resp.Diagnostics)
	}
	if fake.count("POST") != 0 {
		t.Fatal("no POST when the webhook exists")
	}
	if fake.hooks["taken"]["title"] != "Original" {
		t.Fatal("the existing webhook must not change")
	}

	// A POST 409 (created between the check and the write) gives the same diagnostic.
	conflict := &webhookScript{get: http.StatusNotFound, post: http.StatusConflict, postBody: `{"ok":false,"error":"conflict","message":"exists"}`}
	r = &webhookResource{client: webhookTestClient(t, conflict)}
	resp, _ = webhookTestCreate(t, r, webhookMinimalPlan("raced"), webhookMinimalPlan("raced"))
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "already exists") {
		t.Fatalf("expected an already-exists error for a POST 409, got %v", resp.Diagnostics)
	}

	// A POST 500 is sent once; the webhook is not looked up and adopted.
	broken := &webhookScript{get: http.StatusNotFound, post: http.StatusInternalServerError, postBody: `{"ok":false,"error":"server_error","message":"boom"}`}
	r = &webhookResource{client: webhookTestClient(t, broken)}
	resp, _ = webhookTestCreate(t, r, webhookMinimalPlan("maybe"), webhookMinimalPlan("maybe"))
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "may have created") {
		t.Fatalf("expected an error that says Port may have created the webhook, got %v", resp.Diagnostics)
	}
	if broken.calls("POST") != 1 || broken.calls("GET") != 1 {
		t.Fatalf("one pre-check GET and one POST, no retry and no adoption: GET %d POST %d", broken.calls("GET"), broken.calls("POST"))
	}
}

// webhookScript answers every GET and POST with a fixed status and body, and counts the calls.
type webhookScript struct {
	mu       sync.Mutex
	get      int
	post     int
	postBody string
	seen     []string
}

func (s *webhookScript) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.seen = append(s.seen, r.Method)
	s.mu.Unlock()
	status, body := s.get, `{"ok":false,"error":"not_found","message":"webhook not found"}`
	if r.Method == http.MethodPost {
		status, body = s.post, s.postBody
	}
	w.Header().Set("X-Trace-Id", "trace-9")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (s *webhookScript) calls(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, seen := range s.seen {
		if seen == method {
			n++
		}
	}
	return n
}

// TestWebhookWriteErrorDiagnostics is V-A11b and the secret half of V-A7c.
func TestWebhookWriteErrorDiagnostics(t *testing.T) {
	cases := []struct {
		status   int
		message  string
		attrPath string // "" for a general error
	}{
		{422, "body/title must NOT have more than 30 characters", "title"},
		{422, "/mappings/0/blueprint is required", "mappings"},
		{400, "body/integrationType must be equal to one of the allowed values", "integration_type"},
		{413, "payload too large", ""},
		{401, "invalid token", ""},
		{422, "something unrelated", ""},
	}
	for _, c := range cases {
		body := `{"ok":false,"error":"invalid_request","message":"` + c.message + `","received":{"security":{"secret":"TOPSECRET"}}}`
		script := &webhookScript{get: http.StatusNotFound, post: c.status, postBody: body}
		r := &webhookResource{client: webhookTestClient(t, script)}
		plan := webhookMinimalPlan("unit")
		plan.Security = webhookTestSecurity("h", "", 1)
		resp, _ := webhookTestCreate(t, r, plan, plan)
		if !resp.Diagnostics.HasError() {
			t.Fatalf("status %d: expected an error", c.status)
		}
		diag := resp.Diagnostics.Errors()[0]
		text := diag.Summary() + " " + diag.Detail()
		if !strings.Contains(text, c.message) || !strings.Contains(text, "trace_id=trace-9") {
			t.Fatalf("status %d: the diagnostic needs Port's message and trace id: %s", c.status, text)
		}
		if strings.Contains(text, "TOPSECRET") {
			t.Fatalf("status %d: the diagnostic must not carry the request or response body: %s", c.status, text)
		}
		if got := webhookDiagAttribute(diag); got != c.attrPath {
			t.Fatalf("status %d: attribute path %q, want %q", c.status, got, c.attrPath)
		}
	}
}

func TestWebhookDataSourceRead(t *testing.T) {
	fake := newWebhookFakePort()
	fake.seed(map[string]any{"identifier": "ds", "title": "Data", "enabled": true, "description": "d", "integrationType": "custom",
		"mappings": []any{map[string]any{"blueprint": "service", "operation": "create", "entity": map[string]any{"identifier": ".id"}}},
		"security": map[string]any{"signatureHeaderName": "x-sig", "signatureAlgorithm": "sha256", "secret": "never"}})
	d := &webhookDataSource{client: webhookTestClient(t, fake)}
	ctx := context.Background()
	schema := webhookDataSourceSchema()
	state := tfsdk.State{Schema: schema}
	nullModel := webhookNullModel()
	nullModel.Identifier = types.StringValue("ds")
	nullModel.Security = types.ObjectNull(webhookSecurityAttrTypes(false))
	plan := tfsdk.Plan{Schema: schema}
	if diags := plan.Set(ctx, &nullModel); diags.HasError() {
		t.Fatal(diags)
	}
	resp := &datasource.ReadResponse{State: state}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: schema, Raw: plan.Raw}}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read: %v", resp.Diagnostics.Errors())
	}
	var got webhookModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.Title.ValueString() != "Data" || got.WebhookKey.ValueString() != "key-ds" || got.Description.ValueString() != "d" || got.IntegrationType.ValueString() != "custom" || got.Enabled.ValueBool() != true {
		t.Fatalf("data source state: %+v", got)
	}
	if _, present := got.Security.Attributes()["secret_wo"]; present || got.Security.Attributes()["signature_header_name"].String() != `"x-sig"` {
		t.Fatalf("the security object has the four non-secret settings only: %v", got.Security)
	}
	if len(got.Mappings.Elements()) != 1 {
		t.Fatalf("mappings: %v", got.Mappings)
	}
}

// TestWebhookDataSourceNotFound is V-A13: an unknown identifier is an error naming it, never an empty result.
func TestWebhookDataSourceNotFound(t *testing.T) {
	d := &webhookDataSource{client: webhookTestClient(t, newWebhookFakePort())}
	ctx := context.Background()
	schema := webhookDataSourceSchema()
	model := webhookNullModel()
	model.Identifier = types.StringValue("does-not-exist")
	model.Security = types.ObjectNull(webhookSecurityAttrTypes(false))
	plan := tfsdk.Plan{Schema: schema}
	if diags := plan.Set(ctx, &model); diags.HasError() {
		t.Fatal(diags)
	}
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: schema}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: schema, Raw: plan.Raw}}, resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "does-not-exist") {
		t.Fatalf("expected an error naming the identifier, got %v", resp.Diagnostics)
	}
}
