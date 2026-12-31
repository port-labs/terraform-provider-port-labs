// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// TestBlueprintRelationCreateReturnsServerErrorWhenKeyAbsentAfter5xx: a 5xx on the create PATCH with the key
// not stored is returned as an error, no state is written, and the PATCH is sent exactly once.
func TestBlueprintRelationCreateReturnsServerErrorWhenKeyAbsentAfter5xx(t *testing.T) {
	ctx := context.Background()
	fake := newBlueprintRelationFake()
	var patches atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			fake.handle(w, r)
			return
		}
		patches.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"ok":false,"message":"upstream failed"}`))
	}))
	t.Cleanup(api.Close)

	s := blueprintRelationResourceSchema()
	plan := blueprintRelationReviewModel("owner")
	plan.Title = types.StringUnknown()
	plan.Description = types.StringUnknown()
	plan.Many = types.BoolUnknown()
	plan.Required = types.BoolUnknown()
	planned := tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	if diags := planned.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("building plan: %v", diags)
	}

	r := &blueprintRelationResource{client: portclient.NewClient(api.URL, "", "", "test-token")}
	resp := &resource.CreateResponse{
		State:    tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)},
		Identity: blueprintRelationReviewIdentity(ctx),
	}
	r.Create(ctx, resource.CreateRequest{Plan: planned}, resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("Create succeeded although the relation was not stored and the PATCH answered 502")
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("Create wrote state for a relation that is not in Port")
	}
	if got := patches.Load(); got != 1 {
		t.Fatalf("PATCH sent %d times, want exactly 1 (never re-send a create after 5xx)", got)
	}
}

// TestBlueprintRelationManyAndRequiredRejectedAtPlan reproduces Port's 422 invalid_many_and_required_true
// ("cannot be required because it is configured as many = true") at plan time.
func TestBlueprintRelationManyAndRequiredRejectedAtPlan(t *testing.T) {
	ctx := context.Background()
	server := blueprintRelationReviewServer(t, newBlueprintRelationFake())
	typ := blueprintRelationReviewResourceType(t, server)

	validate := func(extra map[string]tftypes.Value) string {
		t.Helper()
		config := blueprintRelationReviewConfig("owner", "team", extra)
		resp, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
			TypeName: "port_blueprint_relation",
			Config:   blueprintRelationReviewDynamic(t, typ, blueprintRelationReviewObject(typ, config)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return blueprintRelationReviewErrors(resp.Diagnostics)
	}

	errs := validate(map[string]tftypes.Value{"many": blueprintRelationReviewBool(true), "required": blueprintRelationReviewBool(true)})
	if !regexp.MustCompile("Invalid Attribute Combination").MatchString(errs) {
		t.Fatalf("many = true with required = true passed plan-time validation: %q", errs)
	}
	for name, extra := range map[string]map[string]tftypes.Value{
		"many only":     {"many": blueprintRelationReviewBool(true)},
		"required only": {"required": blueprintRelationReviewBool(true)},
		"many, not required": {
			"many": blueprintRelationReviewBool(true), "required": blueprintRelationReviewBool(false),
		},
		"required, not many": {
			"many": blueprintRelationReviewBool(false), "required": blueprintRelationReviewBool(true),
		},
		"neither": {},
	} {
		if errs := validate(extra); errs != "" {
			t.Errorf("%s: valid combination rejected: %q", name, errs)
		}
	}
}

// TestBlueprintRelationAccFixtureRemovalRetriesTransientErrors reproduces TestAccPortBlueprintRelation_disappears:
// the post-test destroy failed with "removing fixture blueprint ...: authentication failed (HTTP 502)" because
// the helper retried only 429. A 5xx answer is retried and the removal then succeeds.
func TestBlueprintRelationAccFixtureRemovalRetriesTransientErrors(t *testing.T) {
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(api.Close)

	previous := testAccBlueprintRelationBackoff
	testAccBlueprintRelationBackoff = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { testAccBlueprintRelationBackoff = previous })

	c := portclient.NewClient(api.URL, "", "", "test-token")
	if err := testAccBlueprintRelationDo(context.Background(), c, http.MethodDelete, "/v1/blueprints/x", nil); err != nil {
		t.Fatalf("a transient 502 was not retried: %v", err)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("sent %d requests, want 3 (two 502, one success)", got)
	}
}
