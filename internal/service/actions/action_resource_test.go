// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func actionMinimalConfig(identifier string) map[string]any {
	cfg := actionBaseConfig()
	cfg["identifier"] = identifier
	return cfg
}

// createExpectingError applies a create and returns its error diagnostics and the resulting state.
func (h *actionHarness) createExpectingError(cfg map[string]any) ([]*tfprotov6.Diagnostic, map[string]tftypes.Value) {
	h.t.Helper()
	prior := tftypes.NewValue(h.resource, nil)
	config := h.config(cfg)
	plan := h.plan(prior, config)
	actionNoErrors(h.t, "PlanResourceChange", plan.Diagnostics)
	resp := h.apply(prior, config, plan)
	errs := actionErrorDiags(resp.Diagnostics)
	if len(errs) == 0 {
		h.t.Fatalf("apply succeeded, want an error")
	}
	return errs, h.attrs(h.resource, resp.NewState)
}

// TestActionAmbiguousCreate: after a failure that may have created the action, the POST was sent once, Port is asked
// once, the original error is returned, and an action that is there is never adopted.
func TestActionAmbiguousCreate(t *testing.T) {
	existing := actionBody(t, actionFixtures()[0].body)
	existing["identifier"] = "example-ambiguous"

	failures := map[string]struct {
		before func(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool
		config func(cfg map[string]any)
	}{
		"HTTP 500": {before: func(w http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
			if r.Method != http.MethodPost {
				return false
			}
			actionWriteError(w, http.StatusInternalServerError, "internal", "something broke")
			return true
		}},
		"HTTP 503": {before: func(w http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
			if r.Method != http.MethodPost {
				return false
			}
			actionWriteError(w, http.StatusServiceUnavailable, "unavailable", "try later")
			return true
		}},
		"connection closed": {before: func(w http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
			if r.Method != http.MethodPost {
				return false
			}
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return true
		}},
		"timeout": {
			before: func(_ http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
				if r.Method != http.MethodPost {
					return false
				}
				select {
				case <-time.After(5 * time.Second):
				case <-r.Context().Done():
				}
				return true
			},
			config: func(cfg map[string]any) { cfg["timeouts"] = map[string]any{"create": "300ms"} },
		},
	}
	for name, tc := range failures {
		for _, exists := range []bool{true, false} {
			label := name + " and the action does not exist"
			if exists {
				label = name + " and the action exists"
			}
			t.Run(label, func(t *testing.T) {
				fake := newActionFakePort()
				fake.before = tc.before
				if exists {
					fake.put(existing)
				}
				h := newActionHarness(t, fake)
				cfg := actionMinimalConfig("example-ambiguous")
				if tc.config != nil {
					tc.config(cfg)
				}
				errs, state := h.createExpectingError(cfg)

				if got := fake.count(http.MethodPost); got != 1 {
					t.Errorf("POST requests = %d, want exactly 1", got)
				}
				if got := fake.count(http.MethodGet); got != 1 {
					t.Errorf("GET requests = %d, want exactly 1 (one look, never a replay)", got)
				}
				if got := fake.count(http.MethodPut) + fake.count(http.MethodDelete); got != 0 {
					t.Errorf("PUT and DELETE requests = %d, want 0 (the action is never adopted or changed)", got)
				}
				text := actionDiagText(errs)
				if !strings.Contains(text, "terraform import port_action.<name> example-ambiguous") && exists {
					t.Errorf("diagnostics = %q, want the import command", text)
				}
				if exists && !strings.Contains(text, "did not adopt") {
					t.Errorf("diagnostics = %q, want it to say the action was not adopted", text)
				}
				if !exists && !strings.Contains(text, "No action with this identifier exists") {
					t.Errorf("diagnostics = %q, want it to say no action exists", text)
				}
				if state != nil && !state["identifier"].IsNull() {
					t.Errorf("state after a failed create holds %v, want none", state["identifier"])
				}
			})
		}
	}
}

func TestActionAmbiguousCreateWhenTheLookupFails(t *testing.T) {
	fake := newActionFakePort()
	fake.before = func(w http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
		if r.Method == http.MethodPost {
			actionWriteError(w, http.StatusBadGateway, "bad_gateway", "upstream")
			return true
		}
		actionWriteError(w, http.StatusForbidden, "forbidden", "missing scope read:actions")
		return true
	}
	h := newActionHarness(t, fake)
	errs, _ := h.createExpectingError(actionMinimalConfig("example-lookup"))
	text := actionDiagText(errs)
	if !strings.Contains(text, "could not check whether the action exists") || !strings.Contains(text, "upstream") {
		t.Errorf("diagnostics = %q, want the original error and the failed check", text)
	}
	if fake.count(http.MethodPost) != 1 {
		t.Errorf("POST requests = %d, want 1", fake.count(http.MethodPost))
	}
}

func TestActionCreateAfterRateLimit(t *testing.T) {
	fake := newActionFakePort()
	limited := false
	fake.before = func(w http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
		if r.Method == http.MethodPost && !limited {
			limited = true
			w.Header().Set("Retry-After", "0")
			actionWriteError(w, http.StatusTooManyRequests, "rate_limited", "slow down")
			return true
		}
		return false
	}
	h := newActionHarness(t, fake)
	applied := h.create(actionMinimalConfig("example-limited"))
	if got := fake.count(http.MethodPost); got != 2 {
		t.Errorf("POST requests = %d, want 2 (a 429 means Port did not process the request, so it is sent again)", got)
	}
	if actionGo(applied.state["identifier"]) != "example-limited" {
		t.Errorf("identifier = %v", applied.state["identifier"])
	}
}

// TestActionCreateWithoutEnvelope: a 2xx without the {ok, action} envelope is not a failure: the identity is kept and the
// action is read back; when it cannot be read the resource stays in state, tainted.
func TestActionCreateWithoutEnvelope(t *testing.T) {
	originalWindow, originalStep := actionReadAfterWriteWindow, actionReadAfterWriteStep
	actionReadAfterWriteWindow, actionReadAfterWriteStep = 60*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { actionReadAfterWriteWindow, actionReadAfterWriteStep = originalWindow, originalStep })

	t.Run("read back succeeds", func(t *testing.T) {
		fake := newActionFakePort()
		fake.before = func(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool {
			if r.Method == http.MethodPost {
				raw := f.requests[len(f.requests)-1].Body
				f.put(raw)
				w.WriteHeader(http.StatusCreated)
				return true
			}
			return false
		}
		h := newActionHarness(t, fake)
		applied := h.create(actionMinimalConfig("example-empty-body"))
		if actionGo(applied.state["identifier"]) != "example-empty-body" || applied.state["created_at"].IsNull() {
			t.Errorf("state = %v, want the action read back", applied.state)
		}
		if got := fake.count(http.MethodGet); got < 1 {
			t.Errorf("GET requests = %d, want the read back", got)
		}
	})

	t.Run("read back fails", func(t *testing.T) {
		fake := newActionFakePort()
		fake.before = func(w http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
			if r.Method == http.MethodPost {
				actionWriteJSON(w, http.StatusCreated, map[string]any{"unexpected": true})
				return true
			}
			if r.Method == http.MethodGet {
				actionWriteError(w, http.StatusNotFound, "not_found", "not yet")
				return true
			}
			return false
		}
		h := newActionHarness(t, fake)
		errs, state := h.createExpectingError(actionMinimalConfig("example-never-read"))
		if !strings.Contains(actionDiagText(errs), "tainted") {
			t.Errorf("diagnostics = %q, want the taint explained", actionDiagText(errs))
		}
		if state == nil || actionGo(state["identifier"]) != "example-never-read" {
			t.Errorf("state = %v, want the identifier kept so the resource is tainted, not orphaned", state)
		}
		if fake.count(http.MethodPost) != 1 {
			t.Errorf("POST requests = %d, want 1", fake.count(http.MethodPost))
		}
	})
}

// TestActionAPIErrorDiagnostics (plan V11, quality bar C10).
func TestActionAPIErrorDiagnostics(t *testing.T) {
	const sentinel = "sentinel-header-value-7f3a"
	cases := []struct {
		name       string
		status     int
		code       string
		message    string
		wantPath   string
		wantText   string
		wantNoPath bool
	}{
		{"422 naming invocationMethod", 422, "invalid", "invocationMethod.url must be a valid url", "invocation_method", "invocationMethod.url", false},
		{"400 naming the trigger", 400, "invalid", "trigger.blueprintIdentifier does not exist", "trigger", "does not exist", false},
		{"404 naming the blueprint", 404, "not_found", "Blueprint \"missing\" was not found", "identifier", "was not found", false},
		{"409 conflict", 409, "conflict", "action already exists", "identifier", "terraform import port_action.<name> example-errors", false},
		{"401", 401, "unauthorized", "token expired", "", "token expired", true},
		{"403", 403, "forbidden", "missing scope create:actions", "", "missing scope create:actions", true},
		{"500", 500, "internal", "boom", "", "boom", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newActionFakePort()
			fake.before = func(w http.ResponseWriter, r *http.Request, _ *actionFakePort) bool {
				if r.Method == http.MethodPost {
					actionWriteError(w, tc.status, tc.code, tc.message)
					return true
				}
				return false
			}
			h := newActionHarness(t, fake)
			cfg := actionWithInvocation("webhook", map[string]any{"url": "https://example.com", "headers": map[string]any{"X-Secret": sentinel}})
			cfg["identifier"] = "example-errors"
			errs, _ := h.createExpectingError(cfg)
			text := actionDiagText(errs)
			if !strings.Contains(text, tc.wantText) {
				t.Errorf("diagnostics = %q, want %q", text, tc.wantText)
			}
			if !strings.Contains(text, "trace_id=trace-example") {
				t.Errorf("diagnostics = %q, want the trace id", text)
			}
			if strings.Contains(text, sentinel) {
				t.Errorf("diagnostics echo a request header value: %q", text)
			}
			got := actionDiagPath(errs[0])
			switch {
			case tc.wantNoPath && got != "":
				t.Errorf("error is attached to %q, want a general error", got)
			case !tc.wantNoPath && got != tc.wantPath:
				t.Errorf("error is attached to %q, want %q", got, tc.wantPath)
			}
		})
	}
}

func TestActionUpdateOfAMissingAction(t *testing.T) {
	fake := newActionFakePort()
	h := newActionHarness(t, fake)
	applied := h.create(actionMinimalConfig("example-update-missing"))
	fake.mu.Lock()
	delete(fake.actions, "example-update-missing")
	fake.mu.Unlock()

	cfg := actionMinimalConfig("example-update-missing")
	cfg["title"] = "New title"
	config := h.config(cfg)
	plan := h.plan(applied.stateRaw, config)
	actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	resp := h.apply(applied.stateRaw, config, plan)
	errs := actionErrorDiags(resp.Diagnostics)
	if len(errs) == 0 || !strings.Contains(actionDiagText(errs), "no longer exists") {
		t.Fatalf("diagnostics = %q, want the action reported as gone", actionDiagText(resp.Diagnostics))
	}
	if got := fake.count(http.MethodPost); got != 1 {
		t.Errorf("POST requests = %d, want 1: an update never creates", got)
	}
}

// TestActionImportState.
func TestActionImportState(t *testing.T) {
	fake := newActionFakePort()
	h := newActionHarness(t, fake)

	for _, bad := range []string{"", ".", "..", "a/b", "a,b", "has space"} {
		_, diags := h.importID(bad)
		errs := actionErrorDiags(diags)
		if len(errs) == 0 || !strings.Contains(actionDiagText(errs), "expected <action identifier>") {
			t.Errorf("import ID %q: diagnostics = %q, want an error containing 'expected <action identifier>'", bad, actionDiagText(diags))
		}
	}
	if len(fake.all()) != 0 {
		t.Errorf("import called Port %d times; the import itself reads nothing", len(fake.all()))
	}

	imported, diags := h.importID("example-import")
	actionNoErrors(t, "ImportResourceState", diags)
	state := h.attrs(h.resource, imported.State)
	if actionGo(state["identifier"]) != "example-import" {
		t.Errorf("identifier = %v, want example-import", state["identifier"])
	}
	if imported.Identity == nil {
		t.Fatal("import returned no identity")
	}

	// A resource identity is used and the ID is ignored.
	identityTypes, err := h.server.GetResourceIdentitySchemas(context.Background(), &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	identityType := identityTypes.IdentitySchemas["port_action"].ValueType()
	idValue := actionTF(identityType, map[string]any{"identifier": "example-from-identity"})
	dv, err := tfprotov6.NewDynamicValue(identityType, idValue)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_action", ID: "ignored/because/identity", Identity: &tfprotov6.ResourceIdentityData{IdentityData: &dv},
	})
	if err != nil {
		t.Fatal(err)
	}
	actionNoErrors(t, "ImportResourceState with identity", resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		t.Fatalf("imported %d resources", len(resp.ImportedResources))
	}
	fromIdentity := h.attrs(h.resource, resp.ImportedResources[0].State)
	if actionGo(fromIdentity["identifier"]) != "example-from-identity" {
		t.Errorf("identifier = %v, want the one in the identity", fromIdentity["identifier"])
	}
}

// TestActionApprovalNotificationPlan.
func TestActionApprovalNotificationPlan(t *testing.T) {
	notified := func(variant string, body map[string]any) map[string]any {
		cfg := actionMinimalConfig("example-notified")
		cfg["approval_notification"] = map[string]any{variant: body}
		return cfg
	}
	cases := []struct {
		name      string
		prior     map[string]any
		next      map[string]any
		wantState any // expected planned approval_notification: actionUnknownValue{} or the Go value
	}{
		{"removed while Port holds a webhook", notified("webhook", map[string]any{"url": "https://example.com/approvals"}), actionMinimalConfig("example-notified"), actionUnknownValue{}},
		{"removed while Port holds none", notified("none", map[string]any{}), actionMinimalConfig("example-notified"), actionUnknownValue{}},
		{"removed while Port holds email", notified("email", map[string]any{}), actionMinimalConfig("example-notified"),
			map[string]any{"webhook": nil, "email": map[string]any{}, "none": nil}},
		{"removed when Port holds its default", actionMinimalConfig("example-notified"), actionMinimalConfig("example-notified"),
			map[string]any{"webhook": nil, "email": map[string]any{}, "none": nil}},
		{"configured", actionMinimalConfig("example-notified"), notified("none", map[string]any{}),
			map[string]any{"webhook": nil, "email": nil, "none": map[string]any{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newActionHarness(t, newActionFakePort())
			prior := h.create(tc.prior)
			plan := h.plan(prior.stateRaw, h.config(tc.next))
			actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
			planned := h.attrs(h.resource, plan.PlannedState)
			actionExpectGo(t, "planned approval_notification", actionGo(planned["approval_notification"]), tc.wantState)
		})
	}

	t.Run("the update does not send the removed notification and state takes Port's answer", func(t *testing.T) {
		fake := newActionFakePort()
		h := newActionHarness(t, fake)
		prior := h.create(notified("webhook", map[string]any{"url": "https://example.com/approvals"}))
		next := h.planAndApply(prior.stateRaw, h.config(actionMinimalConfig("example-notified")))
		puts := 0
		for _, r := range fake.all() {
			if r.Method == http.MethodPut {
				puts++
				if _, sent := r.Body["approvalNotification"]; sent {
					t.Errorf("the PUT sends approvalNotification %v, want it omitted", r.Body["approvalNotification"])
				}
			}
		}
		if puts != 1 {
			t.Fatalf("PUT requests = %d, want 1", puts)
		}
		actionExpectGo(t, "state approval_notification", actionGo(next.state["approval_notification"]),
			map[string]any{"webhook": nil, "email": map[string]any{}, "none": nil})
	})
}

// TestActionNoChangePlanWhenPortFillsNotification is the regression of the TestAccPortAction_automation failure of TF-45:
// Terraform core proposes null for the Optional+Computed approval_notification when configuration leaves it out, so an
// action for which Port held its default notification planned an update straight after apply.
func TestActionNoChangePlanWhenPortFillsNotification(t *testing.T) {
	h := newActionHarness(t, newActionFakePort())
	cfg := actionMinimalConfig("example-defaulted")
	prior := h.create(cfg)
	actionExpectGo(t, "state approval_notification", actionGo(prior.state["approval_notification"]),
		map[string]any{"webhook": nil, "email": map[string]any{}, "none": nil})

	plan := h.plan(prior.stateRaw, h.config(cfg))
	actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	if planned := planValue(h, plan.PlannedState); !planned.Equal(prior.stateRaw) {
		t.Fatalf("planned state differs from the prior state although nothing changed:\nplanned %s\nprior   %s", planned, prior.stateRaw)
	}

	t.Run("a configured change still plans an update", func(t *testing.T) {
		changed := actionMinimalConfig("example-defaulted")
		changed["title"] = "Changed title"
		plan := h.plan(prior.stateRaw, h.config(changed))
		actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
		planned := h.attrs(h.resource, plan.PlannedState)
		actionExpectGo(t, "planned title", actionGo(planned["title"]), "Changed title")
		actionExpectGo(t, "planned updated_at", actionGo(planned["updated_at"]), actionUnknownValue{})
	})

	t.Run("a configured publish that differs still plans an update", func(t *testing.T) {
		changed := actionMinimalConfig("example-defaulted")
		changed["publish"] = false
		plan := h.plan(prior.stateRaw, h.config(changed))
		actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
		planned := h.attrs(h.resource, plan.PlannedState)
		actionExpectGo(t, "planned publish", actionGo(planned["publish"]), false)
	})
}

// TestActionRegistration.
func TestActionRegistration(t *testing.T) {
	t.Parallel()
	if framework.RegisteredResources["port_action"] == nil || framework.RegisteredDataSources["port_action"] == nil || framework.RegisteredListResources["port_action"] == nil {
		t.Fatalf("port_action is not registered as resource (%v), data source (%v) and list resource (%v)",
			framework.RegisteredResources["port_action"] != nil, framework.RegisteredDataSources["port_action"] != nil, framework.RegisteredListResources["port_action"] != nil)
	}
	ctx := context.Background()
	schema := actionIdentitySchema()
	attrs := schema.Attributes
	if len(attrs) != 1 || attrs["identifier"] == nil || !attrs["identifier"].IsRequiredForImport() {
		t.Errorf("identity schema = %v, want one attribute, identifier, required for import", attrs)
	}
	_ = ctx
	resourceSchema := actionResourceSchema(ctx)
	if _, ok := resourceSchema.Attributes["id"]; ok {
		t.Error("the resource has an id attribute; the identifier is the only key")
	}
	if len(resourceSchema.Blocks) != 0 {
		t.Error("the resource uses blocks; only attributes are allowed")
	}
	for name, a := range resourceSchema.Attributes {
		if name == "identifier" {
			if !a.IsRequired() {
				t.Error("identifier must be Required")
			}
			continue
		}
		if a.IsRequired() && name != "trigger" && name != "invocation_method" {
			t.Errorf("attribute %s is Required, only trigger and invocation_method are", name)
		}
	}
}

func TestActionResourceMetadata(t *testing.T) {
	t.Parallel()
	h := newActionRegistrationProbe(t)
	if h.ListResourceSchemas["port_action"] == nil || h.ResourceSchemas["port_action"] == nil || h.DataSourceSchemas["port_action"] == nil {
		t.Fatal("GetProviderSchema lacks a port_action resource, data source or list resource")
	}
}

func newActionRegistrationProbe(t *testing.T) *tfprotov6.GetProviderSchemaResponse {
	t.Helper()
	resp, err := actionProviderServer(t).GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	actionNoErrors(t, "GetProviderSchema", resp.Diagnostics)
	return resp
}
