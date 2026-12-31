// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// webhookTestSecurityFull builds a security object with all four non-secret settings; "" is null, version 0 is no counter.
func webhookTestSecurityFull(header, algorithm, prefix, requestPath string, version int64) types.Object {
	attrs := webhookTestSecurity(header, algorithm, version).Attributes()
	for key, value := range map[string]string{"signature_prefix": prefix, "request_identifier_path": requestPath} {
		if value != "" {
			attrs[key] = types.StringValue(value)
		}
	}
	return webhookObject(webhookSecurityAttrTypes(true), attrs)
}

func webhookTestSecurityNull() types.Object { return types.ObjectNull(webhookSecurityAttrTypes(true)) }

// TestWebhookPatchSecretMatrix is V-A7a and V-R1: the PATCH body has a secret key if and only if the planned
// secret_wo_version differs from the state value.
func TestWebhookPatchSecretMatrix(t *testing.T) {
	ctx := context.Background()
	withSecret := webhookNullModel()
	withSecret.Identifier, withSecret.Title = types.StringValue("h"), types.StringValue("T")
	withSecret.Security = webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 2)
	withoutSecret := withSecret
	withoutSecret.Security = webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 0)

	cases := []struct {
		name       string
		state      webhookModel
		mutate     func(plan *webhookModel)
		secret     types.String
		wantKey    bool        // security key present
		wantSecret bool        // secret key present
		wantValue  interface{} // value of the secret key when present
	}{
		{"title change leaves security alone", withSecret, func(p *webhookModel) { p.Title = types.StringValue("T2") }, types.StringValue("s2"), false, false, nil},
		{"version bump with a new secret", withSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 3) }, types.StringValue("s3"), true, true, "s3"},
		{"version bump with the same secret", withSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 3) }, types.StringValue("s2"), true, true, "s2"},
		{"version bump with a header change", withSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-other", "sha256", "sha256=", "$.id", 3) }, types.StringValue("s2"), true, true, "s2"},
		{"secret and version removed, security kept", withSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 0) }, types.StringNull(), true, true, nil},
		{"security removed with a counter in state", withSecret, func(p *webhookModel) { p.Security = webhookTestSecurityNull() }, types.StringNull(), true, true, nil},
		{"security removed without a counter in state", withoutSecret, func(p *webhookModel) { p.Security = webhookTestSecurityNull() }, types.StringNull(), true, false, nil},
		{"header change without a secret", withoutSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-new", "sha256", "sha256=", "$.id", 0) }, types.StringNull(), true, false, nil},
		{"algorithm change without a secret", withoutSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-sig", "sha1", "sha256=", "$.id", 0) }, types.StringNull(), true, false, nil},
		{"prefix change without a secret", withoutSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-sig", "sha256", "v1=", "$.id", 0) }, types.StringNull(), true, false, nil},
		{"path change without a secret", withoutSecret, func(p *webhookModel) {
			p.Security = webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.other", 0)
		}, types.StringNull(), true, false, nil},
		{"counter added to a webhook without one", withoutSecret, func(p *webhookModel) { p.Security = webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 1) }, types.StringValue("s1"), true, true, "s1"},
	}
	for _, c := range cases {
		plan := c.state
		c.mutate(&plan)
		body, diags := webhookExpandPatch(ctx, plan, c.state, c.secret)
		if diags.HasError() {
			t.Fatalf("%s: %v", c.name, diags)
		}
		encoded, _ := json.Marshal(body)
		security, present := body["security"].(map[string]any)
		if present != c.wantKey {
			t.Fatalf("%s: security key present = %v, want %v: %s", c.name, present, c.wantKey, encoded)
		}
		if !present {
			if strings.Contains(string(encoded), "secret") {
				t.Fatalf("%s: a write that does not touch security never carries the secret: %s", c.name, encoded)
			}
			continue
		}
		value, hasSecret := security["secret"]
		if hasSecret != c.wantSecret {
			t.Fatalf("%s: secret key present = %v, want %v: %s", c.name, hasSecret, c.wantSecret, encoded)
		}
		if hasSecret && value != c.wantValue {
			t.Fatalf("%s: secret = %v, want %v", c.name, value, c.wantValue)
		}
		for _, key := range []string{"signatureHeaderName", "signatureAlgorithm", "signaturePrefix", "requestIdentifierPath"} {
			if _, ok := security[key]; !ok {
				t.Fatalf("%s: security is written complete, %s missing: %s", c.name, key, encoded)
			}
		}
	}
}

func webhookTestModifyPlan(t *testing.T, plan, state types.Object, withState, withPlan bool) *resource.ModifyPlanResponse {
	t.Helper()
	model := webhookNullModel()
	model.Identifier, model.Title = types.StringValue("h"), types.StringValue("T")
	req := resource.ModifyPlanRequest{State: tfsdk.State{Schema: webhookResourceSchema()}, Plan: tfsdk.Plan{Schema: webhookResourceSchema()}}
	resp := &resource.ModifyPlanResponse{}
	if withState {
		model.Security = state
		req.State = webhookTestState(t, model)
	} else {
		req.State.Raw = req.State.Raw.Copy()
	}
	if withPlan {
		model.Security = plan
		req.Plan = webhookTestPlan(t, model)
	}
	(&webhookResource{}).ModifyPlan(context.Background(), req, resp)
	return resp
}

// TestWebhookModifyPlanSecurityGuard is V-A7d (plan time): a non-secret security change at an unchanged counter fails.
func TestWebhookModifyPlanSecurityGuard(t *testing.T) {
	state := webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 2)
	failing := []struct {
		name   string
		plan   types.Object
		detail string
	}{
		{"header", webhookTestSecurityFull("x-other", "sha256", "sha256=", "$.id", 2), "signature_header_name"},
		{"algorithm", webhookTestSecurityFull("x-sig", "sha1", "sha256=", "$.id", 2), "signature_algorithm"},
		{"prefix", webhookTestSecurityFull("x-sig", "sha256", "v1=", "$.id", 2), "signature_prefix"},
		{"path", webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.other", 2), "request_identifier_path"},
		{"removed setting", webhookTestSecurityFull("x-sig", "sha256", "", "$.id", 2), "signature_prefix"},
	}
	for _, c := range failing {
		resp := webhookTestModifyPlan(t, c.plan, state, true, true)
		errors := resp.Diagnostics.Errors()
		if len(errors) != 1 {
			t.Fatalf("%s: want one error, got %v", c.name, resp.Diagnostics)
		}
		if got := webhookDiagAttribute(errors[0]); got != "security.secret_wo_version" {
			t.Fatalf("%s: error path = %q", c.name, got)
		}
		if !strings.Contains(errors[0].Summary(), "requires a new secret_wo_version") || !strings.Contains(errors[0].Detail(), c.detail) {
			t.Fatalf("%s: unexpected error: %s / %s", c.name, errors[0].Summary(), errors[0].Detail())
		}
	}

	passing := []struct {
		name            string
		plan, state     types.Object
		hasState, hasPl bool
	}{
		{"version bump with a header change", webhookTestSecurityFull("x-other", "sha256", "sha256=", "$.id", 3), state, true, true},
		{"no counter in either, header change", webhookTestSecurityFull("x-new", "sha256", "", "", 0), webhookTestSecurityFull("x-sig", "sha256", "", "", 0), true, true},
		{"create", webhookTestSecurityFull("x-sig", "sha256", "", "", 1), state, false, true},
		{"destroy", state, state, true, false},
		{"title-only change", state, state, true, true},
		{"security removed", webhookTestSecurityNull(), state, true, true},
		{"planned counter removed with a header change", webhookTestSecurityFull("x-other", "sha256", "sha256=", "$.id", 0), state, true, true},
	}
	for _, c := range passing {
		if resp := webhookTestModifyPlan(t, c.plan, c.state, c.hasState, c.hasPl); resp.Diagnostics.HasError() {
			t.Fatalf("%s: unexpected error %v", c.name, resp.Diagnostics)
		}
	}

	unknown := webhookTestSecurityFull("x-sig", "sha256", "sha256=", "$.id", 2).Attributes()
	unknown["signature_header_name"] = types.StringUnknown()
	plan := webhookObject(webhookSecurityAttrTypes(true), map[string]attr.Value(unknown))
	if resp := webhookTestModifyPlan(t, plan, state, true, true); resp.Diagnostics.HasError() {
		t.Fatalf("a header unknown at plan time is left to the apply-time guard: %v", resp.Diagnostics)
	}
}

// TestWebhookUpdateSecurityGuardSendsNothing is V-A7d (apply time): Update refuses the change before any request.
func TestWebhookUpdateSecurityGuardSendsNothing(t *testing.T) {
	fake := newWebhookFakePort()
	r := &webhookResource{client: webhookTestClient(t, fake)}
	plan := webhookMinimalPlan("secret-hook")
	plan.Security = webhookTestSecurity("x-sig", "sha256", 1)
	config := plan
	config.Security = webhookConfigWithSecret("x-sig", "sha256", 1, "first")
	if resp, _ := webhookTestCreate(t, r, plan, config); resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics.Errors())
	}
	_, created := webhookTestRead(t, r, webhookUnknownComputed(plan))
	before := len(fake.log())

	next := created
	next.Security = webhookTestSecurity("x-other", "sha256", 1)
	nextConfig := next
	nextConfig.Security = webhookConfigWithSecret("x-other", "sha256", 1, "first")
	resp, _ := webhookTestUpdate(t, r, next, created, nextConfig)
	errors := resp.Diagnostics.Errors()
	if len(errors) != 1 || webhookDiagAttribute(errors[0]) != "security.secret_wo_version" || !strings.Contains(errors[0].Detail(), "signature_header_name") {
		t.Fatalf("expected the secret_wo_version attribute error, got %v", resp.Diagnostics)
	}
	if after := len(fake.log()); after != before {
		t.Fatalf("the guard must send no request, %d new: %v", after-before, fake.log()[before:])
	}
}

// TestWebhookUpdateSecretLifecycle runs the secret lifecycle through the real resource: the secret is sent on create and
// on a counter change only.
func TestWebhookUpdateSecretLifecycle(t *testing.T) {
	fake := newWebhookFakePort()
	r := &webhookResource{client: webhookTestClient(t, fake)}
	plan := webhookMinimalPlan("secret-hook")
	plan.Security = webhookTestSecurity("x-sig", "sha256", 1)
	config := plan
	config.Security = webhookConfigWithSecret("x-sig", "sha256", 1, "first")
	resp, created := webhookTestCreate(t, r, plan, config)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics.Errors())
	}
	if !created.Security.Attributes()["secret_wo"].IsNull() || created.Security.Attributes()["secret_wo_version"].String() != "1" {
		t.Fatalf("the secret never enters state and the counter does: %v", created.Security)
	}
	if secret := fake.hooks["secret-hook"]["security"].(map[string]any)["secret"]; secret != "first" {
		t.Fatalf("the secret is sent on create: %v", secret)
	}

	lastPatch := func() map[string]any {
		logged := fake.log()
		last := logged[len(logged)-2] // the PATCH before the read-back GET
		if last.Method != "PATCH" {
			t.Fatalf("expected a PATCH, got %s", last.Method)
		}
		return last.Body
	}

	// A title change never carries security or the secret.
	title := created
	title.Title = types.StringValue("Renamed")
	title.UpdatedAt, title.UpdatedBy = webhookUnknownComputed(title).UpdatedAt, types.StringUnknown()
	if upd, _ := webhookTestUpdate(t, r, title, created, title); upd.Diagnostics.HasError() {
		t.Fatalf("Update title: %v", upd.Diagnostics.Errors())
	}
	if encoded, _ := json.Marshal(lastPatch()); strings.Contains(string(encoded), "security") || strings.Contains(string(encoded), "secret") {
		t.Fatalf("a title change sends no security: %s", encoded)
	}

	// A header change together with a counter bump sends the secret once, with the complete security object.
	next := title
	next.Security = webhookTestSecurity("x-other", "sha256", 2)
	next.UpdatedAt, next.UpdatedBy = webhookUnknownComputed(next).UpdatedAt, types.StringUnknown()
	nextConfig := next
	nextConfig.Security = webhookConfigWithSecret("x-other", "sha256", 2, "first")
	upd, updated := webhookTestUpdate(t, r, next, title, nextConfig)
	if upd.Diagnostics.HasError() {
		t.Fatalf("Update: %v", upd.Diagnostics.Errors())
	}
	stored := fake.hooks["secret-hook"]["security"].(map[string]any)
	if stored["secret"] != "first" || stored["signatureHeaderName"] != "x-other" {
		t.Fatalf("the bumped counter sends the secret with the new header: %v", stored)
	}
	if !updated.Security.Equal(next.Security) {
		t.Fatalf("state after update = %v, want %v", updated.Security, next.Security)
	}
}
