// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"net/http"
	"reflect"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// pageCore drives the provider server the way Terraform core does, so a probe
// cannot pass on data that core would discard (Review F1): the private data of
// a step comes only from an import, a refresh or an apply, never from an
// unapplied plan; the proposed new state is built from the configuration and
// the prior state; and a plan that changes nothing is never applied.
type pageCore struct {
	p       *pageProbe
	state   *tfprotov6.DynamicValue
	private []byte
}

func (p *pageProbe) core(t *testing.T) *pageCore {
	t.Helper()
	return &pageCore{p: p, state: p.value(t, nil)}
}

func (p *pageProbe) attrs(t *testing.T, value *tfprotov6.DynamicValue) map[string]tftypes.Value {
	t.Helper()
	raw, err := value.Unmarshal(p.typ)
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if raw.IsNull() {
		return nil
	}
	if err := raw.As(&attrs); err != nil {
		t.Fatal(err)
	}
	return attrs
}

func (p *pageProbe) managedFields(t *testing.T, value *tfprotov6.DynamicValue) []string {
	t.Helper()
	model := p.model(t, value)
	if model.ManagedFields.IsNull() || model.ManagedFields.IsUnknown() {
		t.Fatalf("managed_fields must be known and non-null: %v", model.ManagedFields)
	}
	names := []string{}
	for _, element := range model.ManagedFields.Elements() {
		names = append(names, element.(types.String).ValueString())
	}
	return names
}

// proposed builds the proposed new state as Terraform core does: the
// configuration where it is set, the prior value for a computed attribute that
// is not configured, and null otherwise.
func (c *pageCore) proposed(t *testing.T, config *tfprotov6.DynamicValue) *tfprotov6.DynamicValue {
	t.Helper()
	cfg := c.p.attrs(t, config)
	prior := c.p.attrs(t, c.state)
	schema := pageResourceSchema()
	out := map[string]tftypes.Value{}
	for name, value := range cfg {
		out[name] = value
		if !value.IsNull() {
			continue
		}
		if attribute, ok := schema.Attributes[name]; ok && attribute.IsComputed() && prior != nil {
			out[name] = prior[name]
		}
	}
	result, err := tfprotov6.NewDynamicValue(c.p.typ, tftypes.NewValue(c.p.typ, out))
	if err != nil {
		t.Fatal(err)
	}
	return &result
}

func (c *pageCore) importPage(t *testing.T, id string) {
	t.Helper()
	imported := c.p.imported(t, id)
	read := c.p.read(t, imported.State, imported.Private)
	pageCheckDiagnostics(t, "import read", read.Diagnostics)
	c.state, c.private = read.NewState, read.Private
}

func (c *pageCore) refresh(t *testing.T) {
	t.Helper()
	read := c.p.read(t, c.state, c.private)
	pageCheckDiagnostics(t, "refresh", read.Diagnostics)
	c.state, c.private = read.NewState, read.Private
}

func (c *pageCore) plan(t *testing.T, config *tfprotov6.DynamicValue) *tfprotov6.PlanResourceChangeResponse {
	t.Helper()
	return c.p.plan(t, c.state, c.proposed(t, config), config, c.private)
}

// noop reports whether core would skip the apply: nothing in the plan differs.
func (c *pageCore) noop(t *testing.T, plan *tfprotov6.PlanResourceChangeResponse) bool {
	t.Helper()
	prior, err := c.state.Unmarshal(c.p.typ)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := plan.PlannedState.Unmarshal(c.p.typ)
	if err != nil {
		t.Fatal(err)
	}
	return prior.Equal(planned)
}

// apply runs ApplyResourceChange for an applied plan and keeps the returned
// state and private data, whether or not it carries errors.
func (c *pageCore) apply(t *testing.T, plan *tfprotov6.PlanResourceChangeResponse, config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	t.Helper()
	resp, err := c.p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: reviewPageType, PriorState: c.state, PlannedState: plan.PlannedState,
		Config: config, PlannedPrivate: plan.PlannedPrivate,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.NewState != nil {
		c.state = resp.NewState
	}
	if resp.Private != nil {
		c.private = resp.Private
	}
	return resp
}

// step plans and, unless the plan has an error or changes nothing, applies it.
func (c *pageCore) step(t *testing.T, config *tfprotov6.DynamicValue) (*tfprotov6.PlanResourceChangeResponse, *tfprotov6.ApplyResourceChangeResponse) {
	t.Helper()
	plan := c.plan(t, config)
	if pageHasError(plan.Diagnostics) || c.noop(t, plan) {
		return plan, nil
	}
	return plan, c.apply(t, plan, config)
}

func (c *pageCore) cfg(t *testing.T, fields map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	return c.p.value(t, fields)
}

// onlyManagedFieldsDiffer asserts that the plan changes nothing but managed_fields.
func (c *pageCore) onlyManagedFieldsDiffer(t *testing.T, plan *tfprotov6.PlanResourceChangeResponse, want []string) {
	t.Helper()
	prior := c.p.attrs(t, c.state)
	planned := c.p.attrs(t, plan.PlannedState)
	for name, value := range prior {
		if name == "managed_fields" {
			continue
		}
		if !value.Equal(planned[name]) {
			t.Fatalf("attribute %s differs in the claim plan: %s -> %s", name, value, planned[name])
		}
	}
	if got := c.p.managedFields(t, plan.PlannedState); !reflect.DeepEqual(got, want) {
		t.Fatalf("planned managed_fields = %v, want %v", got, want)
	}
}

func pageRequestsSince(f *fakePages, start int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests[start:] {
		out = append(out, r.method)
	}
	return out
}

func pageRequestCount(f *fakePages) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func pageWriteCount(f *fakePages) int { return f.count(http.MethodPatch) + f.count(http.MethodPost) }

// TestReviewPage_ImportEmptyPlanOwnership: the claim is an apply that the
// plan shows, and it persists without any write.
func TestReviewPage_ImportEmptyPlanOwnership(t *testing.T) {
	f := &fakePages{page: map[string]any{
		"identifier": "imported", "type": "dashboard", "title": "Title", "description": "foreign", "locked": false,
		"updatedAt": "2026-01-01T00:00:00Z",
		"widgets":   []any{map[string]any{"type": "markdown", "title": "Foreign"}},
	}}
	p := newFakePageProbe(t, f)
	c := p.core(t)
	c.importPage(t, "imported")
	if got := p.managedFields(t, c.state); len(got) != 0 {
		t.Fatalf("an imported page starts with no managed fields, got %v", got)
	}

	// (a) No managed key is configured: the first plan is empty.
	bare := c.cfg(t, map[string]any{"identifier": "imported", "type": "dashboard"})
	plan := c.plan(t, bare)
	pageCheckDiagnostics(t, "bare plan", plan.Diagnostics)
	if !c.noop(t, plan) {
		t.Fatalf("a configuration with no managed key must plan no change after import")
	}

	// (b) A configured key equal to Port's value: only the claim is planned.
	config := c.cfg(t, map[string]any{"identifier": "imported", "type": "dashboard", "title": "Title"})
	plan = c.plan(t, config)
	pageCheckDiagnostics(t, "claim plan", plan.Diagnostics)
	if c.noop(t, plan) {
		t.Fatal("the claim must be visible in the plan: core would skip a no-op plan and the claim would be lost")
	}
	c.onlyManagedFieldsDiffer(t, plan, []string{"title"})

	// (c) The claim apply writes nothing. A foreign writer changes the page while
	// the provider reads it: the new state must still equal the plan.
	f.mu.Lock()
	f.onGet = func(page map[string]any) {
		page["updatedAt"] = "2026-02-02T00:00:00Z"
		page["description"] = "foreign, edited meanwhile"
	}
	f.mu.Unlock()
	start := pageRequestCount(f)
	applied := c.apply(t, plan, config)
	pageCheckDiagnostics(t, "claim apply", applied.Diagnostics)
	requests := pageRequestsSince(f, start)
	if f.count(http.MethodPatch) != 0 || len(requests) > 1 {
		t.Fatalf("a claim writes nothing and reads at most once: %v", requests)
	}
	plannedState, _ := plan.PlannedState.Unmarshal(p.typ)
	newState, _ := applied.NewState.Unmarshal(p.typ)
	if !plannedState.Equal(newState) {
		t.Fatalf("a claim-only apply must return the planned state:\nplanned %s\nnew     %s", plannedState, newState)
	}
	f.mu.Lock()
	f.onGet = nil
	f.mu.Unlock()

	// (d) After a refresh the same configuration plans no change.
	c.refresh(t)
	plan = c.plan(t, config)
	pageCheckDiagnostics(t, "plan after claim", plan.Diagnostics)
	if !c.noop(t, plan) {
		t.Fatal("the plan after the claim must be empty")
	}
	if got := p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"title"}) {
		t.Fatalf("the claim must persist: %v", got)
	}
	if f.count(http.MethodPatch) != 0 {
		t.Fatal("no write may be sent for equal values")
	}
}

// TestReviewPage_ForceConflict (V12, Review F1 regression): a change to a key
// claimed after import needs no force; a differing foreign key still does.
func TestReviewPage_ForceConflict(t *testing.T) {
	newPage := func() *fakePages {
		return &fakePages{page: map[string]any{
			"identifier": "conflict", "type": "dashboard", "title": "Before", "description": "foreign", "locked": false,
			"widgets": []any{reviewWidgetObject(t, reviewWidgetJSON)},
		}}
	}
	base := func(extra map[string]any) map[string]any {
		fields := map[string]any{"identifier": "conflict", "type": "dashboard"}
		for k, v := range extra {
			fields[k] = v
		}
		return fields
	}
	claimed := func(t *testing.T) (*fakePages, *pageCore) {
		f := newPage()
		p := newFakePageProbe(t, f)
		c := p.core(t)
		c.importPage(t, "conflict")
		plan, applied := c.step(t, c.cfg(t, base(map[string]any{"title": "Before"})))
		pageCheckDiagnostics(t, "claim plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "claim apply", applied.Diagnostics)
		if f.count(http.MethodPatch) != 0 {
			t.Fatal("the claim must not write")
		}
		return f, c
	}

	t.Run("claimed key changes without force", func(t *testing.T) {
		f, c := claimed(t)
		plan, applied := c.step(t, c.cfg(t, base(map[string]any{"title": "After"})))
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		if applied == nil {
			t.Fatal("the change must be applied")
		}
		pageCheckDiagnostics(t, "apply", applied.Diagnostics)
		patches := f.bodies(http.MethodPatch)
		if len(patches) != 1 || !reflect.DeepEqual(patches[0], map[string]any{"title": "After"}) {
			t.Fatalf("PATCH bodies = %#v, want one {title}", patches)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.page["description"] != "foreign" || len(f.page["widgets"].([]any)) != 1 {
			t.Fatalf("foreign keys must survive: %#v", f.page)
		}
	})

	t.Run("foreign differing key conflicts and persists nothing", func(t *testing.T) {
		f, c := claimed(t)
		before := c.state
		config := c.cfg(t, base(map[string]any{"title": "Before", "description": "mine"}))
		plan := c.plan(t, config)
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		if got := c.p.managedFields(t, plan.PlannedState); !reflect.DeepEqual(got, []string{"description", "title"}) {
			t.Fatalf("the plan must show the claim of description: managed_fields = %v", got)
		}
		applied := c.apply(t, plan, config)
		pageExpectError(t, "conflict", applied.Diagnostics, "Page field owned by another writer")
		if f.count(http.MethodPatch) != 0 {
			t.Fatal("a refused conflict must not PATCH")
		}
		old, _ := before.Unmarshal(c.p.typ)
		now, _ := c.state.Unmarshal(c.p.typ)
		if !old.Equal(now) {
			t.Fatal("a refused apply must leave the prior state, so the claim is not persisted")
		}
		if got := c.p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"title"}) {
			t.Fatalf("managed_fields = %v, want [title]", got)
		}
	})

	t.Run("force writes and claims", func(t *testing.T) {
		f, c := claimed(t)
		forced := c.cfg(t, base(map[string]any{"title": "Before", "description": "mine", "force": true}))
		plan, applied := c.step(t, forced)
		pageCheckDiagnostics(t, "forced plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "forced apply", applied.Diagnostics)
		patches := f.bodies(http.MethodPatch)
		if len(patches) != 1 || !reflect.DeepEqual(patches[0], map[string]any{"description": "mine"}) {
			t.Fatalf("PATCH bodies = %#v, want one {description}", patches)
		}
		if got := c.p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"description", "title"}) {
			t.Fatalf("managed_fields = %v", got)
		}
		// The claimed key now changes without force.
		next := c.cfg(t, base(map[string]any{"title": "Before", "description": "mine again"}))
		plan, applied = c.step(t, next)
		pageCheckDiagnostics(t, "owned plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "owned apply", applied.Diagnostics)
		if f.count(http.MethodPatch) != 2 {
			t.Fatalf("PATCH requests = %d, want 2", f.count(http.MethodPatch))
		}
	})

	t.Run("newly configured key Port does not hold is written", func(t *testing.T) {
		f, c := claimed(t)
		plan, applied := c.step(t, c.cfg(t, base(map[string]any{"title": "Before", "icon": "Star"})))
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "apply", applied.Diagnostics)
		patches := f.bodies(http.MethodPatch)
		if len(patches) != 1 || !reflect.DeepEqual(patches[0], map[string]any{"icon": "Star"}) {
			t.Fatalf("PATCH bodies = %#v, want one {icon}", patches)
		}
		if got := c.p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"icon", "title"}) {
			t.Fatalf("managed_fields = %v", got)
		}
	})

	t.Run("newly configured key equal to Port is claimed without a write", func(t *testing.T) {
		f, c := claimed(t)
		plan, applied := c.step(t, c.cfg(t, base(map[string]any{"title": "Before", "locked": false})))
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		if applied == nil {
			t.Fatal("the claim must be applied")
		}
		pageCheckDiagnostics(t, "apply", applied.Diagnostics)
		if f.count(http.MethodPatch) != 0 {
			t.Fatal("an equal value must not be written")
		}
		if got := c.p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"locked", "title"}) {
			t.Fatalf("managed_fields = %v", got)
		}
	})

	t.Run("nested key changed by a foreign writer before apply is refused even with force", func(t *testing.T) {
		f, c := claimed(t)
		config := c.cfg(t, base(map[string]any{"title": "Before", "widgets": []any{reviewWidgetJSON}, "force": true}))
		plan := c.plan(t, config)
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		f.mu.Lock()
		f.page["widgets"] = []any{reviewWidgetObject(t, reviewOtherWidgetJSON)}
		f.mu.Unlock()
		applied := c.apply(t, plan, config)
		pageExpectError(t, "nested drift", applied.Diagnostics, "Unsafe page change")
		if f.count(http.MethodPatch) != 0 {
			t.Fatal("a nested key must never be written for an unowned key")
		}
	})

	t.Run("exclusive page: a newly configured key is written without a conflict check", func(t *testing.T) {
		f := &fakePages{defaults: map[string]any{"locked": false, "visibility": "org"}}
		p := newFakePageProbe(t, f)
		c := p.core(t)
		plan, applied := c.step(t, c.cfg(t, map[string]any{"identifier": "mine", "type": "dashboard", "title": "T"}))
		pageCheckDiagnostics(t, "create plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "create", applied.Diagnostics)
		start := pageRequestCount(f)
		plan, applied = c.step(t, c.cfg(t, map[string]any{"identifier": "mine", "type": "dashboard", "title": "T", "locked": true}))
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "apply", applied.Diagnostics)
		if got := pageRequestsSince(f, start); !reflect.DeepEqual(got, []string{"PATCH", "GET"}) {
			t.Fatalf("requests = %v, want the PATCH and the read-back only", got)
		}
		patches := f.bodies(http.MethodPatch)
		if len(patches) != 1 || !reflect.DeepEqual(patches[0], map[string]any{"locked": true}) {
			t.Fatalf("PATCH bodies = %#v", patches)
		}
	})
}

// TestReviewPage_ImportPlacementClaim: a configured parent on an imported
// page is claimed without a write when it equals Port's value.
func TestReviewPage_ImportPlacementClaim(t *testing.T) {
	newCore := func(t *testing.T) (*fakePages, *pageCore) {
		f := &fakePages{page: map[string]any{"identifier": "placed", "type": "dashboard", "title": "T", "parent": "folder"}}
		p := newFakePageProbe(t, f)
		c := p.core(t)
		c.importPage(t, "placed")
		return f, c
	}
	fields := func(parent string, force bool) map[string]any {
		out := map[string]any{"identifier": "placed", "type": "dashboard", "parent": parent}
		if force {
			out["force"] = true
		}
		return out
	}
	t.Run("equal parent", func(t *testing.T) {
		f, c := newCore(t)
		config := c.cfg(t, fields("folder", false))
		plan := c.plan(t, config)
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		prior, planned := c.p.attrs(t, c.state), c.p.attrs(t, plan.PlannedState)
		var before, after string
		if err := prior["parent"].As(&before); err == nil && !prior["parent"].IsNull() {
			t.Fatalf("state holds placement only when configured: %v", prior["parent"])
		}
		if err := planned["parent"].As(&after); err != nil || after != "folder" {
			t.Fatalf("the claim plan shows the configured parent: %v %v", planned["parent"], err)
		}
		if got := c.p.managedFields(t, plan.PlannedState); !reflect.DeepEqual(got, []string{"parent"}) {
			t.Fatalf("planned managed_fields = %v", got)
		}
		applied := c.apply(t, plan, config)
		pageCheckDiagnostics(t, "apply", applied.Diagnostics)
		if f.count(http.MethodPatch) != 0 {
			t.Fatal("an equal parent must not be written")
		}
		next := c.plan(t, config)
		pageCheckDiagnostics(t, "next plan", next.Diagnostics)
		if !c.noop(t, next) {
			t.Fatal("the plan after the claim must be empty")
		}
	})
	t.Run("different parent", func(t *testing.T) {
		f, c := newCore(t)
		config := c.cfg(t, fields("other", false))
		plan := c.plan(t, config)
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		applied := c.apply(t, plan, config)
		pageExpectError(t, "different parent", applied.Diagnostics, "Page field owned by another writer")
		if f.count(http.MethodPatch) != 0 {
			t.Fatal("a conflict must not write")
		}
		forced := c.cfg(t, fields("other", true))
		plan, applied = c.step(t, forced)
		pageCheckDiagnostics(t, "forced plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "forced apply", applied.Diagnostics)
		patches := f.bodies(http.MethodPatch)
		if len(patches) != 1 || !reflect.DeepEqual(patches[0], map[string]any{"parent": "other"}) {
			t.Fatalf("PATCH bodies = %#v, want one {parent}", patches)
		}
	})
}

// TestReviewPage_ManagedFieldsPlan: how managed_fields is planned,
// stored and read.
func TestReviewPage_ManagedFieldsPlan(t *testing.T) {
	t.Run("create plan lists the configured writable fields, sorted", func(t *testing.T) {
		f := &fakePages{}
		p := newFakePageProbe(t, f)
		c := p.core(t)
		plan := c.plan(t, c.cfg(t, map[string]any{
			"identifier": "managed", "type": "dashboard", "title": "T", "description": "D", "force": true,
		}))
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		if got := p.managedFields(t, plan.PlannedState); !reflect.DeepEqual(got, []string{"description", "title"}) {
			t.Fatalf("managed_fields = %v; identifier, type and force are never listed", got)
		}
		bare := c.plan(t, c.cfg(t, map[string]any{"identifier": "managed", "type": "dashboard"}))
		if got := p.managedFields(t, bare.PlannedState); len(got) != 0 {
			t.Fatalf("identifier and type alone claim nothing, got %v", got)
		}
	})

	t.Run("an unknown configured value plans managed_fields unknown and create stores the applied set", func(t *testing.T) {
		f := &fakePages{}
		p := newFakePageProbe(t, f)
		c := p.core(t)
		unknown := c.cfg(t, map[string]any{"identifier": "managed", "type": "dashboard", "title": tftypes.UnknownValue})
		plan := c.plan(t, unknown)
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		if !p.model(t, plan.PlannedState).ManagedFields.IsUnknown() {
			t.Fatal("managed_fields must be unknown while a configured value is unknown")
		}
		known := c.cfg(t, map[string]any{"identifier": "managed", "type": "dashboard", "title": "T"})
		plan, applied := c.step(t, known)
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		pageCheckDiagnostics(t, "create", applied.Diagnostics)
		if got := p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"title"}) {
			t.Fatalf("created managed_fields = %v", got)
		}
	})

	t.Run("a null prior managed_fields is empty and a removal of a listed key is refused", func(t *testing.T) {
		f := &fakePages{page: map[string]any{"identifier": "managed", "type": "dashboard", "title": "T"}}
		p := newFakePageProbe(t, f)
		c := p.core(t)
		c.importPage(t, "managed")
		c.state = p.override(t, c.state, map[string]any{"managed_fields": nil})
		config := c.cfg(t, map[string]any{"identifier": "managed", "type": "dashboard", "title": "T"})
		plan := c.plan(t, config)
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
		if got := p.managedFields(t, plan.PlannedState); !reflect.DeepEqual(got, []string{"title"}) {
			t.Fatalf("a null prior list is empty, so the plan claims title: %v", got)
		}
		c.state = p.override(t, c.state, map[string]any{"managed_fields": []any{"title"}})
		removed := c.plan(t, c.cfg(t, map[string]any{"identifier": "managed", "type": "dashboard"}))
		pageExpectError(t, "removal of a listed key", removed.Diagnostics, "Unsafe page change")
		c.state = p.override(t, c.state, map[string]any{"managed_fields": []any{}})
		released := c.plan(t, c.cfg(t, map[string]any{"identifier": "managed", "type": "dashboard"}))
		pageCheckDiagnostics(t, "removal of an unlisted key", released.Diagnostics)
		if !c.noop(t, released) || pageWriteCount(f) != 0 {
			t.Fatal("removing a key that is not listed releases it without a plan change or a write")
		}
	})

	t.Run("an old owned map in private data is ignored", func(t *testing.T) {
		reader := pageFakePrivate{pageOwnershipKey: []byte(`{"exclusive":false,"owned":{"title":true}}`)}
		ownership, diags := pageReadOwnership(context.Background(), reader)
		if diags.HasError() || ownership.Exclusive {
			t.Fatalf("old private data must read as a non-exclusive page: %+v %v", ownership, diags)
		}
		f := &fakePages{page: map[string]any{"identifier": "managed", "type": "dashboard", "title": "T"}}
		p := newFakePageProbe(t, f)
		c := p.core(t)
		c.importPage(t, "managed")
		plan := c.plan(t, c.cfg(t, map[string]any{"identifier": "managed", "type": "dashboard"}))
		pageCheckDiagnostics(t, "plan", plan.Diagnostics)
	})

	t.Run("import sets an empty list and read keeps the prior list", func(t *testing.T) {
		f := &fakePages{page: map[string]any{"identifier": "managed", "type": "dashboard", "title": "T"}}
		p := newFakePageProbe(t, f)
		imported := p.imported(t, "managed")
		model := p.model(t, imported.State)
		if model.ManagedFields.IsNull() || model.ManagedFields.IsUnknown() || len(model.ManagedFields.Elements()) != 0 {
			t.Fatalf("import must set managed_fields to an empty list: %v", model.ManagedFields)
		}
		c := p.core(t)
		c.importPage(t, "managed")
		c.state = p.override(t, c.state, map[string]any{"managed_fields": []any{"title"}})
		f.mu.Lock()
		f.page["title"] = "Changed in Port"
		f.page["description"] = "added in Port"
		f.mu.Unlock()
		c.refresh(t)
		if got := p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"title"}) {
			t.Fatalf("read must keep the prior managed_fields: %v", got)
		}
		if p.model(t, c.state).Title.ValueString() != "Changed in Port" {
			t.Fatal("read must show Port's values")
		}
	})
}

type pageFakePrivate map[string][]byte

func (f pageFakePrivate) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return f[key], nil
}

// TestReviewPage_ReplaceSkipsInPlaceRefusals (V6, V24, Review F3): the
// in-place refusals govern PATCH only. A plan that replaces the page
// (identifier change) deletes the old page and creates the new one with exactly
// the configured keys, so nested values, a type change and a dropped owned key
// are allowed there; the same changes without an identifier change stay refused.
func TestReviewPage_ReplaceSkipsInPlaceRefusals(t *testing.T) {
	base := func() map[string]any {
		return map[string]any{"identifier": "one", "type": "dashboard", "title": "T", "widgets": []any{reviewWidgetJSON}}
	}
	cases := []struct {
		name    string
		change  func(fields map[string]any)
		keys    []string
		managed []string
	}{
		{"widgets change", func(m map[string]any) { m["widgets"] = []any{reviewOtherWidgetJSON} }, []string{"identifier", "title", "type", "widgets"}, []string{"title", "widgets"}},
		{"type change", func(m map[string]any) { m["type"] = "user"; delete(m, "widgets") }, []string{"identifier", "title", "type"}, []string{"title"}},
		{"dropped owned key", func(m map[string]any) { delete(m, "widgets") }, []string{"identifier", "title", "type"}, []string{"title"}},
		{"dropped title and new description", func(m map[string]any) { delete(m, "title"); m["description"] = "D" }, []string{"description", "identifier", "type", "widgets"}, []string{"description", "widgets"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePages{}
			p := newFakePageProbe(t, f)
			c := p.core(t)
			plan, applied := c.step(t, c.cfg(t, base()))
			pageCheckDiagnostics(t, "create plan", plan.Diagnostics)
			pageCheckDiagnostics(t, "create apply", applied.Diagnostics)

			next := base()
			tc.change(next)
			// Without an identifier change the change stays refused.
			refused := c.plan(t, c.cfg(t, next))
			pageExpectError(t, "in-place "+tc.name, refused.Diagnostics, "Unsafe page change")
			next["identifier"] = "two"
			config := c.cfg(t, next)
			replace := c.plan(t, config)
			pageCheckDiagnostics(t, "replace plan", replace.Diagnostics)
			if len(replace.RequiresReplace) == 0 {
				t.Fatal("an identifier change must require replacement")
			}

			// Terraform deletes the old page, then plans and applies the create
			// with no prior state.
			start := pageRequestCount(f)
			destroyed := p.destroy(t, c.state, c.private)
			pageCheckDiagnostics(t, "destroy", destroyed.Diagnostics)
			fresh := p.core(t)
			plan2, applied2 := fresh.step(t, config)
			pageCheckDiagnostics(t, "create plan after delete", plan2.Diagnostics)
			pageCheckDiagnostics(t, "create apply after delete", applied2.Diagnostics)
			if got := f.count(http.MethodDelete); got != 1 {
				t.Fatalf("DELETE count = %d, want 1", got)
			}
			if got := f.count(http.MethodPatch); got != 0 {
				t.Fatalf("PATCH count = %d, want 0", got)
			}
			posts := f.bodies(http.MethodPost)
			if len(posts) != 2 {
				t.Fatalf("POST count = %d, want 2 (%v)", len(posts), pageRequestsSince(f, start))
			}
			var keys []string
			for k := range posts[1] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if !reflect.DeepEqual(keys, tc.keys) {
				t.Fatalf("replacement POST keys = %v, want %v", keys, tc.keys)
			}
			if got := p.managedFields(t, fresh.state); !reflect.DeepEqual(got, tc.managed) {
				t.Fatalf("managed_fields after replacement = %v, want %v", got, tc.managed)
			}
		})
	}
}

// TestReviewPage_ReplaceKeepsCreateRefusals (D5, V10, Review F5): a replacement
// is a create, so a replacement into a page kind Port creates is refused at plan,
// before the old page is deleted: nothing is deleted or posted.
func TestReviewPage_ReplaceKeepsCreateRefusals(t *testing.T) {
	cases := []struct {
		name   string
		change func(fields map[string]any)
	}{
		{"identifier change and type entity", func(m map[string]any) { m["identifier"] = "two"; m["type"] = "entity"; delete(m, "widgets") }},
		{"identifier change and type home", func(m map[string]any) { m["identifier"] = "two"; m["type"] = "home"; delete(m, "widgets") }},
		{"identifier to $home", func(m map[string]any) { m["identifier"] = "$home" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePages{}
			p := newFakePageProbe(t, f)
			c := p.core(t)
			plan, applied := c.step(t, c.cfg(t, map[string]any{"identifier": "one", "type": "dashboard", "title": "T", "widgets": []any{reviewWidgetJSON}}))
			pageCheckDiagnostics(t, "create plan", plan.Diagnostics)
			pageCheckDiagnostics(t, "create apply", applied.Diagnostics)
			deletes, posts := f.count(http.MethodDelete), f.count(http.MethodPost)

			next := map[string]any{"identifier": "one", "type": "dashboard", "title": "T", "widgets": []any{reviewWidgetJSON}}
			tc.change(next)
			refused := c.plan(t, c.cfg(t, next))
			pageExpectError(t, tc.name, refused.Diagnostics, "Page must be imported")
			if got := f.count(http.MethodDelete); got != deletes {
				t.Fatalf("DELETE count = %d, want %d", got, deletes)
			}
			if got := f.count(http.MethodPost); got != posts {
				t.Fatalf("POST count = %d, want %d", got, posts)
			}
		})
	}
}
