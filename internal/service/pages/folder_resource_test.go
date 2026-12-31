// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestFolderResource_NotFoundKeepsIdentity: Read of a folder that is absent from the sidebar, and of a sidebar
// that answers 404, warns naming the folder and the sidebar, keeps the identity of the prior state and removes
// the resource.
func TestFolderResource_NotFoundKeepsIdentity(t *testing.T) {
	cases := map[string]folderRoutes{
		"folder-absent": {Get: folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("other", "Other", "")))},
		"sidebar-404":   {Get: folderConstRoute(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"sidebar not found"}`)},
	}
	for name, routes := range cases {
		t.Run(name, func(t *testing.T) {
			c, _ := newFolderTestClient(t, folderHandler(routes))
			prior := folderTestModel("example", "Example")
			prior.Sidebar = types.StringValue("catalog")
			resp := folderRunRead(t, &folderResource{client: c}, folderTestState(t, &prior), folderTestIdentity(t, "catalog", "example"))
			if resp.Diagnostics.HasError() {
				t.Fatalf("Read of a missing folder must not fail: %s", folderDiagText(resp.Diagnostics))
			}
			var warning string
			for _, d := range resp.Diagnostics {
				if d.Severity() == diag.SeverityWarning {
					warning = d.Summary() + " " + d.Detail()
				}
			}
			if !strings.Contains(warning, "example") || !strings.Contains(warning, "catalog") {
				t.Errorf("warning = %q, want it to name the folder and the sidebar", warning)
			}
			if !resp.State.Raw.IsNull() {
				t.Error("state must be removed")
			}
			if got := folderIdentityOf(t, resp.Identity); got.Sidebar.ValueString() != "catalog" || got.Identifier.ValueString() != "example" {
				t.Errorf("identity = %+v, want the one of the prior state", got)
			}
		})
	}
}

// TestFolderWriteSettle: the state of a write comes from the response; only configured values are awaited, and
// only when the response does not show them.
func TestFolderWriteSettle(t *testing.T) {
	configuredAfter := folderTestModel("example", "Example")
	configuredAfter.After = types.StringValue("sibling")

	t.Run("a-configured-after-appears-on-the-second-poll", func(t *testing.T) {
		folderShortSettle(t, 5*time.Second)
		c, rec := newFolderTestClient(t, folderHandler(folderRoutes{
			Post: folderConstRoute(http.StatusCreated, folderWriteResponseJSON("example", "Example", "")),
			Get: func(n int, _ string) (int, string) {
				if n < 2 {
					return http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", ""))
				}
				return http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", `"after":"sibling"`))
			},
		}))
		resp := folderRunCreate(t, &folderResource{client: c}, configuredAfter)
		if resp.Diagnostics.HasError() {
			t.Fatal(folderDiagText(resp.Diagnostics))
		}
		if got := folderStateOf(t, resp.State).After; got.ValueString() != "sibling" {
			t.Errorf("state after = %s, want sibling", got)
		}
		if got := rec.count(http.MethodGet); got != 2 {
			t.Errorf("sidebar reads = %d, want 2", got)
		}
	})

	t.Run("b-never-settles", func(t *testing.T) {
		folderShortSettle(t, 30*time.Millisecond)
		c, _ := newFolderTestClient(t, folderHandler(folderRoutes{
			Post: folderConstRoute(http.StatusCreated, folderWriteResponseJSON("example", "Example", "")),
			Get:  folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", ""))),
		}))
		resp := folderRunCreate(t, &folderResource{client: c}, configuredAfter)
		text := folderDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "after") {
			t.Fatalf("want an error naming after, got %q", text)
		}
		if resp.State.Raw.IsNull() {
			t.Fatal("the created folder must be saved (tainted), not lost")
		}
		if got := folderStateOf(t, resp.State); got.Identifier.ValueString() != "example" || got.Title.ValueString() != "Example" || !got.After.IsNull() {
			t.Errorf("state = %+v, want the last observed values", got)
		}
		if got := folderIdentityOf(t, resp.Identity); got.Identifier.ValueString() != "example" {
			t.Errorf("identity = %+v", got)
		}
	})

	t.Run("c-unconfigured-after-is-never-awaited", func(t *testing.T) {
		c, rec := newFolderTestClient(t, folderHandler(folderRoutes{
			Post: folderConstRoute(http.StatusCreated, folderWriteResponseJSON("example", "Example", `"after":"server-chosen"`)),
			Get:  folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", `"after":"server-chosen"`))),
		}))
		resp := folderRunCreate(t, &folderResource{client: c}, folderTestModel("example", "Example"))
		if resp.Diagnostics.HasError() {
			t.Fatal(folderDiagText(resp.Diagnostics))
		}
		if got := rec.count(http.MethodGet); got != 0 {
			t.Errorf("sidebar reads after the POST = %d, want none", got)
		}
		if got := folderStateOf(t, resp.State).After; !got.IsNull() {
			t.Errorf("state after = %s, want null although Port reports one", got)
		}
	})

	for name, body := range map[string]string{"no-folder": `{"ok":true}`, "empty-folder": `{"ok":true,"folder":{}}`} {
		t.Run("d-"+name+"-one-read", func(t *testing.T) {
			c, rec := newFolderTestClient(t, folderHandler(folderRoutes{
				Post: folderConstRoute(http.StatusCreated, body),
				Get:  folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", `"icon":"Folder"`))),
			}))
			resp := folderRunCreate(t, &folderResource{client: c}, folderTestModel("example", "Example"))
			if resp.Diagnostics.HasError() {
				t.Fatal(folderDiagText(resp.Diagnostics))
			}
			if got := rec.count(http.MethodGet); got != 1 {
				t.Errorf("sidebar reads = %d, want 1", got)
			}
			if got := folderStateOf(t, resp.State); got.Identifier.ValueString() != "example" || got.Icon.ValueString() != "Folder" {
				t.Errorf("state = %+v, want the folder read back", got)
			}
		})
	}

	t.Run("d-sidebar-404-is-an-error-not-a-removal", func(t *testing.T) {
		c, _ := newFolderTestClient(t, folderHandler(folderRoutes{
			Post: folderConstRoute(http.StatusCreated, `{"ok":true}`),
			Get:  folderConstRoute(http.StatusNotFound, `{"ok":false,"message":"sidebar not found"}`),
		}))
		resp := folderRunCreate(t, &folderResource{client: c}, folderTestModel("example", "Example"))
		text := folderDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "may exist") || !strings.Contains(text, "terraform import") {
			t.Errorf("want an error that says the folder may exist and how to import it, got %q", text)
		}
	})
}

// TestFolderWriteConfirmedButReadFails: Port answered the write with a usable folder, a configured value is not
// in it, and the settle read then fails (403, 5xx after retries, or a cancelled context). Port confirmed the
// folder, so Create saves it (tainted) with its identity and an error, and never loses it. A response
// without a usable folder and a failed read stays "no state" (D7, see TestFolderWriteSettle).
func TestFolderWriteConfirmedButReadFails(t *testing.T) {
	configuredAfter := folderTestModel("example", "Example")
	configuredAfter.After = types.StringValue("sibling")
	usable := folderConstRoute(http.StatusCreated, folderWriteResponseJSON("example", "Example", ""))

	assertSaved := func(t *testing.T, state folderModelState, text string) {
		t.Helper()
		if state.null {
			t.Fatalf("the confirmed folder must be saved, state is null; diagnostics: %s", text)
		}
		if got := state.model; got.Identifier.ValueString() != "example" || got.Title.ValueString() != "Example" || !got.After.IsNull() {
			t.Errorf("state = %+v, want the folder of the write response", got)
		}
		if got := state.identity; got.Sidebar.ValueString() != "catalog" || got.Identifier.ValueString() != "example" {
			t.Errorf("identity = %+v, want catalog/example", got)
		}
		if !strings.Contains(text, "after") || !strings.Contains(text, "tainted") {
			t.Errorf("want an error that names after and says the resource is tainted, got %q", text)
		}
	}

	failures := map[string]func(w http.ResponseWriter, _ *http.Request){
		"forbidden": func(w http.ResponseWriter, _ *http.Request) {
			folderWriteJSON(w, http.StatusForbidden, `{"ok":false,"error":"forbidden","message":"not allowed"}`)
		},
		"server-error": func(w http.ResponseWriter, _ *http.Request) {
			folderWriteJSON(w, http.StatusInternalServerError, `{"ok":false,"error":"internal","message":"boom"}`)
		},
	}
	for name, failure := range failures {
		t.Run("create-"+name, func(t *testing.T) {
			folderShortSettle(t, 30*time.Millisecond)
			handler := folderHandler(folderRoutes{Post: usable})
			c, rec := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					failure(w, r)
					return
				}
				handler(w, r)
			})
			resp := folderRunCreate(t, &folderResource{client: c}, configuredAfter)
			if !resp.Diagnostics.HasError() {
				t.Fatal("want an error")
			}
			if got := rec.count(http.MethodPost); got != 1 {
				t.Errorf("POSTs = %d, want 1", got)
			}
			assertSaved(t, newFolderModelState(t, resp.State, resp.Identity), folderDiagText(resp.Diagnostics))
		})
	}

	t.Run("create-context-cancelled-during-the-settle-wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c, _ := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				folderWriteJSON(w, http.StatusCreated, folderWriteResponseJSON("example", "Example", ""))
				return
			}
			// The user interrupts while the settle read is in flight.
			cancel()
			<-r.Context().Done()
		})
		resp := &resource.CreateResponse{State: folderTestState(t, nil), Identity: folderNullIdentity()}
		(&folderResource{client: c}).Create(ctx, resource.CreateRequest{Plan: folderTestPlan(t, configuredAfter)}, resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("want an error")
		}
		assertSaved(t, newFolderModelState(t, resp.State, resp.Identity), folderDiagText(resp.Diagnostics))
	})

	t.Run("update-keeps-what-port-confirmed", func(t *testing.T) {
		folderShortSettle(t, 30*time.Millisecond)
		prior := folderTestModel("example", "Old title")
		prior.Sidebar = types.StringValue("catalog")
		plan := configuredAfter
		plan.Sidebar = types.StringValue("catalog")
		handler := folderHandler(folderRoutes{Patch: folderConstRoute(http.StatusOK, folderWriteResponseJSON("example", "Example", ""))})
		c, _ := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				folderWriteJSON(w, http.StatusForbidden, `{"ok":false,"error":"forbidden","message":"not allowed"}`)
				return
			}
			handler(w, r)
		})
		resp := folderRunUpdate(t, &folderResource{client: c}, plan, prior)
		text := folderDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "after") {
			t.Fatalf("want an error naming after, got %q", text)
		}
		got := newFolderModelState(t, resp.State, resp.Identity)
		if got.null || got.model.Title.ValueString() != "Example" {
			t.Errorf("state = %+v, want the folder Port confirmed", got)
		}
	})
}

type folderModelState struct {
	null     bool
	model    folderModel
	identity folderIdentityModel
}

func newFolderModelState(t *testing.T, state tfsdk.State, identity *tfsdk.ResourceIdentity) folderModelState {
	t.Helper()
	if state.Raw.IsNull() {
		return folderModelState{null: true}
	}
	return folderModelState{model: folderStateOf(t, state), identity: folderIdentityOf(t, identity)}
}
