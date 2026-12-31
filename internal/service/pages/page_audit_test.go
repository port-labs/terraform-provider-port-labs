// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"net/http"
	"reflect"
	"testing"
)

func TestPageAuditCreateRefresh(t *testing.T) {
	for _, present := range []bool{false, true} {
		name := "absent"
		if present {
			name = "present"
		}
		t.Run(name, func(t *testing.T) {
			p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusCreated)
					return
				}
				page := map[string]any{"identifier": "audit", "type": "dashboard"}
				if present {
					page["owner"] = "owner"
					page["createdAt"] = "2026-01-02T03:04:05Z"
					page["createdBy"] = "creator"
					page["updatedAt"] = "2026-02-02T03:04:05Z"
					page["updatedBy"] = "updater"
				}
				pageResponse(w, page)
			})
			config := p.value(t, map[string]any{"identifier": "audit", "type": "dashboard"})
			created := p.create(t, config)
			pageCheckDiagnostics(t, "create", created.Diagnostics)
			refreshed := p.read(t, created.NewState, created.Private)
			pageCheckDiagnostics(t, "refresh", refreshed.Diagnostics)
			a, b := p.model(t, created.NewState), p.model(t, refreshed.NewState)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("audit state changed on refresh: %+v != %+v", a, b)
			}
			if present {
				if a.Owner.ValueString() != "owner" || a.CreatedBy.ValueString() != "creator" ||
					a.UpdatedBy.ValueString() != "updater" || a.CreatedAt.ValueString() != "2026-01-02T03:04:05Z" ||
					a.UpdatedAt.ValueString() != "2026-02-02T03:04:05Z" {
					t.Fatalf("returned audit values not preserved: %+v", a)
				}
			} else if !a.Owner.IsNull() || !a.CreatedBy.IsNull() || !a.UpdatedBy.IsNull() ||
				!a.CreatedAt.IsNull() || !a.UpdatedAt.IsNull() {
				t.Fatalf("absent audit values must be known null: %+v", a)
			}
		})
	}
}
