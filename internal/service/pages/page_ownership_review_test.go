// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"net/http"
	"reflect"
	"testing"
)

// TestReviewPage_ImportOwnership: on an imported page a configured key that
// differs from Port is written only with force, and only that key is sent.
func TestReviewPage_ImportOwnership(t *testing.T) {
	f := &fakePages{page: map[string]any{
		"identifier": "import-ownership", "type": "dashboard", "title": "Original",
		"description": "foreign", "widgets": []any{map[string]any{"type": "markdown", "title": "Foreign"}},
	}}
	p := newFakePageProbe(t, f)
	c := p.core(t)
	c.importPage(t, "import-ownership")
	config := c.cfg(t, map[string]any{"identifier": "import-ownership", "type": "dashboard", "title": "Changed", "force": true})
	plan, applied := c.step(t, config)
	pageCheckDiagnostics(t, "plan", plan.Diagnostics)
	if applied == nil {
		t.Fatal("the change must be applied")
	}
	pageCheckDiagnostics(t, "apply", applied.Diagnostics)
	patches := f.bodies(http.MethodPatch)
	if len(patches) != 1 || !reflect.DeepEqual(patches[0], map[string]any{"title": "Changed"}) {
		t.Fatalf("update must send only the configured title: %#v", patches)
	}
	state := p.model(t, c.state)
	// Unconfigured foreign fields are shown as Port reports them but were
	// never sent: the PATCH above carried only the configured title.
	if state.Description.ValueString() != "foreign" || len(state.Widgets.Elements()) != 1 {
		t.Fatalf("unconfigured foreign fields must be shown as Port reports them: %+v", state)
	}
	if got := p.managedFields(t, c.state); !reflect.DeepEqual(got, []string{"title"}) {
		t.Fatalf("managed_fields = %v, want [title]", got)
	}
}
