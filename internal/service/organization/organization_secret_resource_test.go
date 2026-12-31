// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"bytes"
	"context"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

type organizationSecretCall struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type organizationSecretRecorder struct {
	mu    sync.Mutex
	calls []organizationSecretCall
}

func (r *organizationSecretRecorder) all() []organizationSecretCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]organizationSecretCall(nil), r.calls...)
}

func (r *organizationSecretRecorder) count(method string) int {
	n := 0
	for _, c := range r.all() {
		if method == "" || c.Method == method {
			n++
		}
	}
	return n
}

// organizationSecretTestServer serves recorded Port answers. Provider tests cannot shorten the client's 5xx backoff,
// so handlers answer a GET with 2xx, 404 or 403 only.
func organizationSecretTestServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body string)) (*portclient.Client, *organizationSecretRecorder) {
	t.Helper()
	prev := organizationSecretReadAfterWriteDelay
	organizationSecretReadAfterWriteDelay = time.Millisecond
	t.Cleanup(func() { organizationSecretReadAfterWriteDelay = prev })

	rec := &organizationSecretRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.calls = append(rec.calls, organizationSecretCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(raw)})
		rec.mu.Unlock()
		handler(w, r, string(raw))
	}))
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "", "", "static-token"), rec
}

func organizationSecretGetJSON(name string, description *string) string {
	desc := "null"
	if description != nil {
		desc = fmt.Sprintf("%q", *description)
	}
	return fmt.Sprintf(`{"ok":true,"secret":{"secretName":%q,"description":%s,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z"}}`, name, desc)
}

func writeOrganizationSecretJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func osStr(s string) *string { return &s }
func osInt(i int64) *int64   { return &i }

// organizationSecretFields describes one resource object; nil means null. Unknown marks created_at/updated_at
// unknown, as in a plan that has to compute them.
type organizationSecretFields struct {
	Name        string
	Value       *string
	Version     *int64
	Description *string
	CreatedAt   *string
	UpdatedAt   *string
	Unknown     bool
}

func organizationSecretObjectType() tftypes.Object {
	return organizationSecretResourceSchema().Type().TerraformType(context.Background()).(tftypes.Object)
}

func (f organizationSecretFields) value() tftypes.Value {
	typ := organizationSecretObjectType()
	str := func(s *string) tftypes.Value {
		if s == nil {
			return tftypes.NewValue(tftypes.String, nil)
		}
		return tftypes.NewValue(tftypes.String, *s)
	}
	computed := func(s *string) tftypes.Value {
		if f.Unknown {
			return tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		}
		return str(s)
	}
	version := tftypes.NewValue(tftypes.Number, nil)
	if f.Version != nil {
		version = tftypes.NewValue(tftypes.Number, *f.Version)
	}
	return tftypes.NewValue(typ, map[string]tftypes.Value{
		"secret_name":             tftypes.NewValue(tftypes.String, f.Name),
		"secret_value_wo":         str(f.Value),
		"secret_value_wo_version": version,
		"description":             str(f.Description),
		"created_at":              computed(f.CreatedAt),
		"updated_at":              computed(f.UpdatedAt),
	})
}

func organizationSecretNullObject() tftypes.Value {
	return tftypes.NewValue(organizationSecretObjectType(), nil)
}

func organizationSecretNewIdentity() *tfsdk.ResourceIdentity {
	sch := organizationSecretIdentitySchema()
	return &tfsdk.ResourceIdentity{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(context.Background()), nil)}
}

func organizationSecretState(raw tftypes.Value) tfsdk.State {
	return tfsdk.State{Schema: organizationSecretResourceSchema(), Raw: raw}
}

func organizationSecretCreate(t *testing.T, c *portclient.Client, plan, config organizationSecretFields) *resource.CreateResponse {
	t.Helper()
	s := organizationSecretResourceSchema()
	resp := &resource.CreateResponse{State: organizationSecretState(organizationSecretNullObject()), Identity: organizationSecretNewIdentity()}
	(&organizationSecretResource{client: c}).Create(context.Background(), resource.CreateRequest{
		Plan:   tfsdk.Plan{Schema: s, Raw: plan.value()},
		Config: tfsdk.Config{Schema: s, Raw: config.value()},
	}, resp)
	return resp
}

func organizationSecretUpdate(t *testing.T, c *portclient.Client, plan, state, config organizationSecretFields) *resource.UpdateResponse {
	t.Helper()
	s := organizationSecretResourceSchema()
	resp := &resource.UpdateResponse{State: organizationSecretState(state.value()), Identity: organizationSecretNewIdentity()}
	(&organizationSecretResource{client: c}).Update(context.Background(), resource.UpdateRequest{
		Plan:   tfsdk.Plan{Schema: s, Raw: plan.value()},
		State:  organizationSecretState(state.value()),
		Config: tfsdk.Config{Schema: s, Raw: config.value()},
	}, resp)
	return resp
}

func organizationSecretRead(t *testing.T, c *portclient.Client, state organizationSecretFields) *resource.ReadResponse {
	t.Helper()
	resp := &resource.ReadResponse{State: organizationSecretState(state.value()), Identity: organizationSecretNewIdentity()}
	(&organizationSecretResource{client: c}).Read(context.Background(), resource.ReadRequest{State: organizationSecretState(state.value())}, resp)
	return resp
}

func organizationSecretModelOf(t *testing.T, state tfsdk.State) organizationSecretResourceModel {
	t.Helper()
	var m organizationSecretResourceModel
	if diags := state.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("reading state: %v", diags)
	}
	return m
}

func organizationSecretIdentityOf(t *testing.T, identity *tfsdk.ResourceIdentity) organizationSecretIdentityModel {
	t.Helper()
	var m organizationSecretIdentityModel
	if diags := identity.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("reading identity: %v", diags)
	}
	return m
}

// organizationSecretDiagText joins severity, summary, detail and attribute path of every diagnostic.
func organizationSecretDiagText(diags diag.Diagnostics) string {
	var out []string
	for _, d := range diags {
		line := d.Severity().String() + ": " + d.Summary() + ": " + d.Detail()
		if withPath, ok := d.(diag.DiagnosticWithPath); ok {
			line += " @" + withPath.Path().String()
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// ---- unit tests ----

func TestOrganizationSecretResource_ModifyPlan(t *testing.T) {
	s := organizationSecretResourceSchema()
	run := func(plan, state *organizationSecretFields, config organizationSecretFields) *resource.ModifyPlanResponse {
		planRaw, stateRaw := organizationSecretNullObject(), organizationSecretNullObject()
		if plan != nil {
			planRaw = plan.value()
		}
		if state != nil {
			stateRaw = state.value()
		}
		resp := &resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: planRaw}}
		(&organizationSecretResource{}).ModifyPlan(context.Background(), resource.ModifyPlanRequest{
			Plan: tfsdk.Plan{Schema: s, Raw: planRaw}, State: organizationSecretState(stateRaw), Config: tfsdk.Config{Schema: s, Raw: config.value()},
		}, resp)
		return resp
	}
	base := organizationSecretFields{Name: "example", Unknown: true}

	t.Run("create without a value is an attribute error", func(t *testing.T) {
		resp := run(&base, nil, organizationSecretFields{Name: "example"})
		text := organizationSecretDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "secret_value_wo is required when creating") || !strings.Contains(text, "@secret_value_wo") {
			t.Fatalf("diagnostics = %s", text)
		}
	})
	t.Run("create with a value has no diagnostic", func(t *testing.T) {
		if resp := run(&base, nil, organizationSecretFields{Name: "example", Value: osStr("v")}); len(resp.Diagnostics) != 0 {
			t.Fatalf("diagnostics = %s", organizationSecretDiagText(resp.Diagnostics))
		}
	})
	t.Run("create with an unknown value has no diagnostic", func(t *testing.T) {
		typ := organizationSecretObjectType()
		raw := organizationSecretFields{Name: "example"}.value()
		vals := map[string]tftypes.Value{}
		_ = raw.As(&vals)
		vals["secret_value_wo"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		resp := &resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: base.value()}}
		(&organizationSecretResource{}).ModifyPlan(context.Background(), resource.ModifyPlanRequest{
			Plan: tfsdk.Plan{Schema: s, Raw: base.value()}, State: organizationSecretState(organizationSecretNullObject()),
			Config: tfsdk.Config{Schema: s, Raw: tftypes.NewValue(typ, vals)},
		}, resp)
		if len(resp.Diagnostics) != 0 {
			t.Fatalf("diagnostics = %s", organizationSecretDiagText(resp.Diagnostics))
		}
	})
	t.Run("destroy does nothing", func(t *testing.T) {
		resp := run(nil, &organizationSecretFields{Name: "example"}, organizationSecretFields{Name: "example"})
		if len(resp.Diagnostics) != 0 {
			t.Fatalf("diagnostics = %s", organizationSecretDiagText(resp.Diagnostics))
		}
	})
	t.Run("counter change without a value warns", func(t *testing.T) {
		state := organizationSecretFields{Name: "example", Version: osInt(1)}
		plan := organizationSecretFields{Name: "example", Version: osInt(2)}
		resp := run(&plan, &state, organizationSecretFields{Name: "example", Version: osInt(2)})
		if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 || !strings.Contains(organizationSecretDiagText(resp.Diagnostics), "@secret_value_wo") {
			t.Fatalf("diagnostics = %s", organizationSecretDiagText(resp.Diagnostics))
		}
	})
	t.Run("update without a counter change is silent", func(t *testing.T) {
		state := organizationSecretFields{Name: "example", Version: osInt(1)}
		plan := organizationSecretFields{Name: "example", Version: osInt(1), Description: osStr("x")}
		resp := run(&plan, &state, organizationSecretFields{Name: "example", Version: osInt(1), Description: osStr("x")})
		if len(resp.Diagnostics) != 0 {
			t.Fatalf("diagnostics = %s", organizationSecretDiagText(resp.Diagnostics))
		}
	})
	t.Run("the plan is never altered", func(t *testing.T) {
		resp := run(&base, nil, organizationSecretFields{Name: "example", Value: osStr("v")})
		if !resp.Plan.Raw.Equal(base.value()) {
			t.Fatal("ModifyPlan changed the plan")
		}
	})
}

func TestOrganizationSecretResource_CreateAmbiguous(t *testing.T) {
	plan := organizationSecretFields{Name: "example", Unknown: true}
	config := organizationSecretFields{Name: "example", Value: osStr("s3cr3t-value")}

	t.Run("5xx then found", func(t *testing.T) {
		c, rec := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.Method == http.MethodPost {
				writeOrganizationSecretJSON(w, 500, `{"ok":false,"message":"internal error"}`)
				return
			}
			writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("example", nil))
		})
		resp := organizationSecretCreate(t, c, plan, config)
		text := organizationSecretDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "may have been created") || !strings.Contains(text, "terraform import port_organization_secret.") {
			t.Fatalf("diagnostics = %s", text)
		}
		if rec.count("POST") != 1 || rec.count("GET") > 1 || rec.count("PATCH") != 0 || rec.count("DELETE") != 0 {
			t.Fatalf("calls = %+v", rec.all())
		}
		if !resp.State.Raw.IsNull() {
			t.Fatal("state must not be written")
		}
	})
	t.Run("5xx then not found", func(t *testing.T) {
		c, rec := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.Method == http.MethodPost {
				writeOrganizationSecretJSON(w, 500, `{"ok":false,"message":"internal error"}`)
				return
			}
			writeOrganizationSecretJSON(w, 404, `{"ok":false}`)
		})
		resp := organizationSecretCreate(t, c, plan, config)
		text := organizationSecretDiagText(resp.Diagnostics)
		if !strings.Contains(text, "HTTP 500") || !strings.Contains(text, "internal error") || strings.Contains(text, "may have been created") {
			t.Fatalf("diagnostics = %s", text)
		}
		if rec.count("POST") != 1 || rec.count("GET") != 1 || !resp.State.Raw.IsNull() {
			t.Fatalf("calls = %+v", rec.all())
		}
	})
	t.Run("transport error", func(t *testing.T) {
		c, rec := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.Method == http.MethodPost {
				hj, _ := w.(http.Hijacker)
				conn, _, _ := hj.Hijack()
				_ = conn.Close()
				return
			}
			writeOrganizationSecretJSON(w, 404, `{"ok":false}`)
		})
		resp := organizationSecretCreate(t, c, plan, config)
		if !resp.Diagnostics.HasError() || rec.count("POST") != 1 || rec.count("GET") != 1 || !resp.State.Raw.IsNull() {
			t.Fatalf("diagnostics = %s, calls = %+v", organizationSecretDiagText(resp.Diagnostics), rec.all())
		}
	})
}

func TestOrganizationSecretResource_CreateExisting(t *testing.T) {
	plan := organizationSecretFields{Name: "example", Unknown: true}
	config := organizationSecretFields{Name: "example", Value: osStr("v")}
	for _, status := range []int{409, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c, rec := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
				if r.Method == http.MethodPost {
					writeOrganizationSecretJSON(w, status, `{"ok":false,"message":"secret already exists"}`)
					return
				}
				writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("example", osStr("someone else's")))
			})
			resp := organizationSecretCreate(t, c, plan, config)
			text := organizationSecretDiagText(resp.Diagnostics)
			if !resp.Diagnostics.HasError() || !strings.Contains(text, "terraform import port_organization_secret.<name> example") {
				t.Fatalf("diagnostics = %s", text)
			}
			if rec.count("PATCH") != 0 || rec.count("DELETE") != 0 || rec.count("POST") != 1 || !resp.State.Raw.IsNull() {
				t.Fatalf("calls = %+v", rec.all())
			}
		})
	}
}

func TestOrganizationSecretResource_CreateReadAfterWrite(t *testing.T) {
	plan := organizationSecretFields{Name: "example", Unknown: true}
	config := organizationSecretFields{Name: "example", Value: osStr("v")}

	t.Run("eventually consistent read", func(t *testing.T) {
		gets := 0
		c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.Method == http.MethodPost {
				writeOrganizationSecretJSON(w, 200, `{"ok":true}`)
				return
			}
			if gets++; gets < 3 {
				writeOrganizationSecretJSON(w, 404, `{"ok":false}`)
				return
			}
			writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("example", nil))
		})
		resp := organizationSecretCreate(t, c, plan, config)
		if resp.Diagnostics.HasError() {
			t.Fatalf("diagnostics = %s", organizationSecretDiagText(resp.Diagnostics))
		}
		m := organizationSecretModelOf(t, resp.State)
		if m.CreatedAt.ValueString() != "2026-01-01T00:00:00Z" || m.UpdatedAt.IsUnknown() || !m.SecretValueWO.IsNull() {
			t.Fatalf("state = %+v", m)
		}
		if id := organizationSecretIdentityOf(t, resp.Identity); id.SecretName.ValueString() != "example" {
			t.Fatalf("identity = %+v", id)
		}
	})
	t.Run("unreadable after create keeps the secret tracked", func(t *testing.T) {
		c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.Method == http.MethodPost {
				writeOrganizationSecretJSON(w, 200, `{"ok":true}`)
				return
			}
			writeOrganizationSecretJSON(w, 403, `{"ok":false,"message":"missing scope"}`)
		})
		resp := organizationSecretCreate(t, c, plan, config)
		if !resp.Diagnostics.HasError() {
			t.Fatal("want an error")
		}
		if resp.State.Raw.IsNull() {
			t.Fatal("state must be set so Terraform tracks the created secret")
		}
		m := organizationSecretModelOf(t, resp.State)
		if m.SecretName.ValueString() != "example" || m.CreatedAt.IsUnknown() || m.UpdatedAt.IsUnknown() {
			t.Fatalf("state = %+v", m)
		}
		if id := organizationSecretIdentityOf(t, resp.Identity); id.SecretName.ValueString() != "example" {
			t.Fatalf("identity = %+v", id)
		}
	})
	t.Run("not found after every attempt", func(t *testing.T) {
		c, rec := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.Method == http.MethodPost {
				writeOrganizationSecretJSON(w, 200, `{"ok":true}`)
				return
			}
			writeOrganizationSecretJSON(w, 404, `{"ok":false}`)
		})
		resp := organizationSecretCreate(t, c, plan, config)
		if !resp.Diagnostics.HasError() || rec.count("GET") != organizationSecretReadAfterWriteAttempts || resp.State.Raw.IsNull() {
			t.Fatalf("gets = %d, diagnostics = %s", rec.count("GET"), organizationSecretDiagText(resp.Diagnostics))
		}
	})
}

func TestOrganizationSecretResource_ErrorMapping(t *testing.T) {
	plan := organizationSecretFields{Name: "example", Description: osStr("d"), Unknown: true}
	config := organizationSecretFields{Name: "example", Description: osStr("d"), Value: osStr("v")}
	cases := []struct {
		name    string
		status  int
		body    string
		wantAt  string
		wantStr string
	}{
		{"413", 413, `{"ok":false}`, "@secret_value_wo", "1 MiB"},
		{"422 description", 422, `{"ok":false,"message":"description must be shorter"}`, "@description", "HTTP 422"},
		{"422 secretValue", 422, `{"ok":false,"message":"secretValue is invalid"}`, "@secret_value_wo", "HTTP 422"},
		{"422 generic", 422, `{"ok":false,"message":"nope"}`, "", "nope"},
		{"403", 403, `{"ok":false,"message":"forbidden"}`, "", "create:secrets"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
				w.Header().Set("X-Trace-Id", "trace-abc")
				if r.Method == http.MethodPost {
					writeOrganizationSecretJSON(w, tc.status, tc.body)
					return
				}
				writeOrganizationSecretJSON(w, 404, `{"ok":false}`)
			})
			text := organizationSecretDiagText(organizationSecretCreate(t, c, plan, config).Diagnostics)
			if !strings.Contains(text, tc.wantStr) || !strings.Contains(text, "trace_id=trace-abc") || !strings.Contains(text, "port_organization_secret") {
				t.Fatalf("diagnostics = %s", text)
			}
			if tc.wantAt != "" && !strings.Contains(text, tc.wantAt) {
				t.Fatalf("want attribute %s in %s", tc.wantAt, text)
			}
			if tc.wantAt == "" && strings.Contains(text, " @") {
				t.Fatalf("want an error without attribute path, got %s", text)
			}
		})
	}
}

func TestOrganizationSecretResource_SecretNeverInDiagnostics(t *testing.T) {
	const secret = "hunter2-very-secret"
	plan := organizationSecretFields{Name: "example", Unknown: true}
	config := organizationSecretFields{Name: "example", Value: osStr(secret)}
	for _, status := range []int{422, 500, 413} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
				if r.Method == http.MethodPost {
					writeOrganizationSecretJSON(w, status, fmt.Sprintf(`{"ok":false,"message":"secretValue %s rejected"}`, secret))
					return
				}
				writeOrganizationSecretJSON(w, 404, `{"ok":false}`)
			})
			text := organizationSecretDiagText(organizationSecretCreate(t, c, plan, config).Diagnostics)
			if strings.Contains(text, secret) || !strings.Contains(text, "***") {
				t.Fatalf("diagnostics must redact the value: %s", text)
			}
		})
	}
	t.Run("update", func(t *testing.T) {
		c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
			writeOrganizationSecretJSON(w, 422, fmt.Sprintf(`{"ok":false,"message":"bad %s"}`, secret))
		})
		state := organizationSecretFields{Name: "example", Version: osInt(1)}
		resp := organizationSecretUpdate(t, c, organizationSecretFields{Name: "example", Version: osInt(2), Unknown: true}, state, organizationSecretFields{Name: "example", Version: osInt(2), Value: osStr(secret)})
		if text := organizationSecretDiagText(resp.Diagnostics); strings.Contains(text, secret) || !resp.Diagnostics.HasError() {
			t.Fatalf("diagnostics = %s", text)
		}
	})
}

func TestOrganizationSecretResource_ImportState(t *testing.T) {
	run := func(id string, identityName *string) *resource.ImportStateResponse {
		resp := &resource.ImportStateResponse{State: organizationSecretState(organizationSecretNullObject()), Identity: organizationSecretNewIdentity()}
		req := resource.ImportStateRequest{ID: id}
		if identityName != nil {
			req.Identity = organizationSecretNewIdentity()
			if diags := req.Identity.Set(context.Background(), organizationSecretIdentityModel{SecretName: types.StringValue(*identityName)}); diags.HasError() {
				t.Fatalf("identity: %v", diags)
			}
		}
		(&organizationSecretResource{}).ImportState(context.Background(), req, resp)
		return resp
	}

	resp := run("my-secret", nil)
	if resp.Diagnostics.HasError() || organizationSecretModelOf(t, resp.State).SecretName.ValueString() != "my-secret" ||
		organizationSecretIdentityOf(t, resp.Identity).SecretName.ValueString() != "my-secret" {
		t.Fatalf("import by id: %s", organizationSecretDiagText(resp.Diagnostics))
	}
	resp = run("", osStr("from-identity"))
	if resp.Diagnostics.HasError() || organizationSecretModelOf(t, resp.State).SecretName.ValueString() != "from-identity" ||
		organizationSecretIdentityOf(t, resp.Identity).SecretName.ValueString() != "from-identity" {
		t.Fatalf("import by identity: %s", organizationSecretDiagText(resp.Diagnostics))
	}
	for _, bad := range []string{" my-secret", "a/b", "", strings.Repeat("a", 101), "my-secret\n", "my secret"} {
		resp := run(bad, nil)
		text := organizationSecretDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "expected <secret_name>") || !strings.Contains(text, fmt.Sprintf("%q", bad)) {
			t.Fatalf("import %q: %s", bad, text)
		}
	}
	if resp := run(strings.Repeat("a", 100), nil); resp.Diagnostics.HasError() {
		t.Fatalf("100 characters must import: %s", organizationSecretDiagText(resp.Diagnostics))
	}
}

func TestOrganizationSecretResource_IdentitySetOnEveryPath(t *testing.T) {
	c, _ := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if r.Method == http.MethodGet {
			writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("example", nil))
			return
		}
		writeOrganizationSecretJSON(w, 200, `{"ok":true}`)
	})
	prior := organizationSecretFields{Name: "example", Version: osInt(1), CreatedAt: osStr("2026-01-01T00:00:00Z"), UpdatedAt: osStr("2026-01-02T00:00:00Z")}

	create := organizationSecretCreate(t, c, organizationSecretFields{Name: "example", Unknown: true}, organizationSecretFields{Name: "example", Value: osStr("v")})
	read := organizationSecretRead(t, c, prior)
	update := organizationSecretUpdate(t, c, organizationSecretFields{Name: "example", Version: osInt(2), Unknown: true}, prior, organizationSecretFields{Name: "example", Version: osInt(2), Value: osStr("v2")})
	for name, id := range map[string]*tfsdk.ResourceIdentity{"create": create.Identity, "read": read.Identity, "update": update.Identity} {
		if got := organizationSecretIdentityOf(t, id); got.SecretName.ValueString() != "example" {
			t.Fatalf("%s identity = %+v", name, got)
		}
	}
	for name, diags := range map[string]diag.Diagnostics{"create": create.Diagnostics, "read": read.Diagnostics, "update": update.Diagnostics} {
		if diags.HasError() {
			t.Fatalf("%s: %s", name, organizationSecretDiagText(diags))
		}
	}

	var idResp resource.IdentitySchemaResponse
	(&organizationSecretResource{}).IdentitySchema(context.Background(), resource.IdentitySchemaRequest{}, &idResp)
	attr, ok := idResp.IdentitySchema.Attributes["secret_name"]
	if !ok || idResp.IdentitySchema.Version != 0 || !attr.IsRequiredForImport() || len(idResp.IdentitySchema.Attributes) != 1 {
		t.Fatalf("identity schema = %+v", idResp.IdentitySchema)
	}
}

func TestOrganizationSecretResource_UpdateNoOpBody(t *testing.T) {
	c, rec := organizationSecretTestServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		writeOrganizationSecretJSON(w, 200, organizationSecretGetJSON("example", nil))
	})
	state := organizationSecretFields{Name: "example", Version: osInt(1), CreatedAt: osStr("2026-01-01T00:00:00Z"), UpdatedAt: osStr("2026-01-02T00:00:00Z")}
	resp := organizationSecretUpdate(t, c, organizationSecretFields{Name: "example", Version: osInt(2), Unknown: true}, state, organizationSecretFields{Name: "example", Version: osInt(2)})
	if resp.Diagnostics.HasError() {
		t.Fatal(organizationSecretDiagText(resp.Diagnostics))
	}
	if rec.count("PATCH") != 0 || rec.count("GET") != 1 {
		t.Fatalf("calls = %+v, want exactly one GET and no PATCH", rec.all())
	}
	m := organizationSecretModelOf(t, resp.State)
	if m.SecretValueWOVersion.ValueInt64() != 2 || m.UpdatedAt.IsUnknown() {
		t.Fatalf("state = %+v", m)
	}
}

func TestOrganizationSecretSchema_Validators(t *testing.T) {
	s := organizationSecretResourceSchema()
	nameAttr := s.Attributes["secret_name"].(rschema.StringAttribute)
	descAttr := s.Attributes["description"].(rschema.StringAttribute)
	check := func(attr rschema.StringAttribute, value types.String) bool {
		failed := false
		for _, v := range attr.Validators {
			resp := &validator.StringResponse{}
			v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("x"), ConfigValue: value}, resp)
			failed = failed || resp.Diagnostics.HasError()
		}
		return failed
	}
	for _, bad := range []string{"", strings.Repeat("a", 101), "a b", "a,b", "a/b", "a.b"} {
		if !check(nameAttr, types.StringValue(bad)) {
			t.Errorf("secret_name %q must be rejected", bad)
		}
	}
	for _, good := range []string{"a-b_C9", strings.Repeat("a", 100), "x"} {
		if check(nameAttr, types.StringValue(good)) {
			t.Errorf("secret_name %q must be accepted", good)
		}
	}
	for _, bad := range []string{"", strings.Repeat("d", 201)} {
		if !check(descAttr, types.StringValue(bad)) {
			t.Errorf("description of %d characters must be rejected", len(bad))
		}
	}
	if check(descAttr, types.StringValue(strings.Repeat("d", 200))) {
		t.Error("200-character description must be accepted")
	}
	for _, a := range []rschema.StringAttribute{nameAttr, descAttr} {
		if check(a, types.StringUnknown()) || check(a, types.StringNull()) {
			t.Error("unknown and null values must produce no diagnostic")
		}
	}
	if v := s.Attributes["secret_value_wo"].(rschema.StringAttribute); len(v.Validators) != 0 || !v.WriteOnly || v.Sensitive {
		t.Errorf("secret_value_wo must be write-only, not sensitive, without validators: %+v", v)
	}
	if v := s.Attributes["secret_value_wo_version"].(rschema.Int64Attribute); len(v.Validators) != 0 || len(v.PlanModifiers) != 0 || v.Computed {
		t.Errorf("secret_value_wo_version must be a plain optional counter: %+v", v)
	}
}

func TestOrganizationSecretRegistration(t *testing.T) {
	ctx := context.Background()
	p := framework.New("test")()
	var resources, dataSources, lists []string
	for _, f := range p.Resources(ctx) {
		var resp resource.MetadataResponse
		f().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "port"}, &resp)
		resources = append(resources, resp.TypeName)
	}
	for _, f := range p.DataSources(ctx) {
		var resp datasource.MetadataResponse
		f().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "port"}, &resp)
		dataSources = append(dataSources, resp.TypeName)
	}
	for _, f := range p.(provider.ProviderWithListResources).ListResources(ctx) {
		var resp resource.MetadataResponse
		f().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "port"}, &resp)
		lists = append(lists, resp.TypeName)
	}
	has := func(list []string, name string) bool {
		for _, n := range list {
			if n == name {
				return true
			}
		}
		return false
	}
	if !has(resources, "port_organization_secret") || !has(dataSources, "port_organization_secret") {
		t.Fatalf("resources = %v, data sources = %v", resources, dataSources)
	}
	if has(lists, "port_organization_secret") {
		t.Fatal("port_organization_secret has no list resource (standards section 22 exclusion)")
	}
}

func TestOrganizationSecretResource_UpgradeFrom2xState(t *testing.T) {
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	server := providerserver.NewProtocol6(framework.New("test")())()
	raw := `{"id":"example","secret_name":"example","secret_value":"plaintext-from-2x","description":"d"}`
	resp, err := server.UpgradeResourceState(context.Background(), &tfprotov6.UpgradeResourceStateRequest{
		TypeName: "port_organization_secret", Version: 0, RawState: &tfprotov6.RawState{JSON: []byte(raw)},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("upgrade error: %s: %s", d.Summary, d.Detail)
		}
	}
	if resp.UpgradedState == nil {
		t.Fatal("no upgraded state")
	}
	if bytes.Contains(resp.UpgradedState.MsgPack, []byte("plaintext-from-2x")) || bytes.Contains(resp.UpgradedState.JSON, []byte("plaintext-from-2x")) {
		t.Fatal("the 2.x plaintext value survived the state upgrade")
	}
	val, err := resp.UpgradedState.Unmarshal(organizationSecretObjectType())
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := val.As(&attrs); err != nil {
		t.Fatal(err)
	}
	var name, desc string
	_ = attrs["secret_name"].As(&name)
	_ = attrs["description"].As(&desc)
	if name != "example" || desc != "d" {
		t.Fatalf("upgraded secret_name = %q, description = %q", name, desc)
	}
	if _, ok := attrs["secret_value"]; ok {
		t.Fatal("secret_value must not exist in the 3.0.0 schema")
	}
	if _, ok := attrs["id"]; ok {
		t.Fatal("id must not exist in the 3.0.0 schema")
	}
}
