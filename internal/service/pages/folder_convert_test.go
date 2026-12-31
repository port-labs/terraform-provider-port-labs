// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// TestFolderProviderSurface: port_folder is a resource and a data source and no list resource; the resource has
// no id and its identity is exactly the sidebar and the identifier.
func TestFolderProviderSurface(t *testing.T) {
	ctx := context.Background()
	server := folderProbeServer(t)

	resp, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if errs := folderProbeErrors(resp.Diagnostics); len(errs) != 0 {
		t.Fatalf("schema errors: %v", errs)
	}
	res, ok := resp.ResourceSchemas["port_folder"]
	if !ok {
		t.Fatal("port_folder is not a registered resource")
	}
	if _, ok := resp.DataSourceSchemas["port_folder"]; !ok {
		t.Fatal("port_folder is not a registered data source")
	}
	if _, ok := resp.ListResourceSchemas["port_folder"]; ok {
		t.Error("port_folder must not have a list resource in 3.0.0")
	}
	attrs := map[string]bool{}
	for _, a := range res.Block.Attributes {
		attrs[a.Name] = true
	}
	if attrs["id"] {
		t.Error("the resource must not have an id attribute: the API has none")
	}
	for _, want := range []string{"identifier", "title", "parent", "after", "icon", "sidebar"} {
		if !attrs[want] {
			t.Errorf("the resource schema lacks %s", want)
		}
	}

	ids, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	identity, ok := ids.IdentitySchemas["port_folder"]
	if !ok {
		t.Fatal("port_folder has no identity schema")
	}
	got := map[string]bool{}
	for _, a := range identity.IdentityAttributes {
		got[a.Name] = a.RequiredForImport
	}
	if len(got) != 2 || !got["sidebar"] || !got["identifier"] {
		t.Errorf("identity attributes = %v, want sidebar and identifier, both required for import", got)
	}
}

// TestFolderFlatten_Parity: the create response and the sidebar item of one folder flatten to the same model,
// with and without parent, after and icon, and with them null or empty.
func TestFolderFlatten_Parity(t *testing.T) {
	ctx := context.Background()
	cases := map[string]string{
		"all":     `"parent":"p","after":"a","icon":"Folder"`,
		"none":    ``,
		"null":    `"parent":null,"after":null,"icon":null`,
		"empty":   `"parent":"","after":"","icon":""`,
		"partial": `"parent":"p","icon":""`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			c, _ := newFolderTestClient(t, folderHandler(folderRoutes{
				Post: folderConstRoute(http.StatusCreated, folderWriteResponseJSON("example", "Example", extra)),
				Get:  folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", extra))),
			}))
			created, err := c.CreateFolder(ctx, "catalog", map[string]any{"identifier": "example", "title": "Example"})
			if err != nil || created == nil {
				t.Fatalf("create = %+v, %v", created, err)
			}
			fetched, err := c.GetFolderFresh(ctx, "catalog", "example")
			if err != nil {
				t.Fatal(err)
			}

			for _, prior := range []types.String{types.StringValue("configured"), types.StringNull()} {
				fromCreate, fromGet := flattenFolder(created, "catalog", prior, false), flattenFolder(fetched, "catalog", prior, false)
				if fromCreate != fromGet {
					t.Errorf("create %+v != get %+v", fromCreate, fromGet)
				}
				for label, v := range map[string]types.String{"parent": fromGet.Parent, "after": fromGet.After, "icon": fromGet.Icon} {
					if !v.IsNull() && v.ValueString() == "" {
						t.Errorf("%s is an empty string, want null", label)
					}
				}
			}
			// The resource keeps after only when the prior value is set; the data source keeps it as returned.
			if got := flattenFolder(fetched, "catalog", types.StringNull(), false).After; !got.IsNull() {
				t.Errorf("resource projection stored after %s for an unconfigured attribute", got)
			}
			ds := flattenFolder(fetched, "catalog", types.StringNull(), true)
			wantAfter := strings.Contains(extra, `"after":"a"`)
			if ds.After.IsNull() == wantAfter {
				t.Errorf("data source after = %s, want it as returned (set: %v)", ds.After, wantAfter)
			}
		})
	}
}

// TestFolderImportID: both import ID formats, split on the first comma; everything else is an error that names
// both formats and quotes the input.
func TestFolderImportID(t *testing.T) {
	for id, want := range map[string][2]string{"x": {"catalog", "x"}, "s,x": {"s", "x"}, "a@b_c=d-e": {"catalog", "a@b_c=d-e"}} {
		sidebar, identifier, err := parseFolderImportID(id)
		if err != nil || sidebar != want[0] || identifier != want[1] {
			t.Errorf("parseFolderImportID(%q) = %q, %q, %v, want %v", id, sidebar, identifier, err, want)
		}
	}
	for _, id := range []string{"", ",x", "s,", " x", "x ", "s,a,b", "a.b", ","} {
		_, _, err := parseFolderImportID(id)
		if err == nil {
			t.Errorf("parseFolderImportID(%q) succeeded, want an error", id)
			continue
		}
		if !strings.Contains(err.Error(), "<identifier>") || !strings.Contains(err.Error(), "<sidebar>,<identifier>") || !strings.Contains(err.Error(), id) {
			t.Errorf("error for %q must name both formats and quote the input: %v", id, err)
		}
	}
}

// TestFolderExpandPatch: one changed attribute is the only key; removed values are explicit nulls; the
// identifier is never sent; nothing changed is an empty body.
func TestFolderExpandPatch(t *testing.T) {
	state := folderTestModel("example", "Old")
	state.Parent, state.After, state.Icon = types.StringValue("p"), types.StringValue("a"), types.StringValue("Folder")

	plan := state
	plan.Title = types.StringValue("New")
	if got := expandFolderPatch(plan, state); len(got) != 1 || got["title"] != "New" {
		t.Errorf("title change = %v, want only the title", got)
	}

	plan = state
	plan.Parent, plan.After, plan.Icon = types.StringNull(), types.StringNull(), types.StringNull()
	got := expandFolderPatch(plan, state)
	if len(got) != 3 {
		t.Fatalf("removal = %v, want three keys", got)
	}
	for _, key := range []string{"parent", "after", "icon"} {
		if v, ok := got[key]; !ok || v != nil {
			t.Errorf("removed %s = %v (present %v), want an explicit null", key, v, ok)
		}
	}

	plan = state
	plan.Identifier = types.StringValue("renamed")
	if got := expandFolderPatch(plan, state); len(got) != 0 {
		t.Errorf("an identifier change must not reach the body (it replaces the folder): %v", got)
	}
	if got := expandFolderPatch(state, state); len(got) != 0 {
		t.Errorf("no change = %v, want an empty body", got)
	}

	create := state
	create.Icon = types.StringNull()
	body := expandFolderCreate(create)
	if body["identifier"] != "example" || body["title"] != "Old" || body["parent"] != "p" || body["after"] != "a" {
		t.Errorf("create body = %v", body)
	}
	if _, ok := body["icon"]; ok {
		t.Errorf("an unset icon must not be sent, not even as null: %v", body)
	}
}

// TestFolderWriteErrorAttribution: Port's rejections of a configured value become attribute errors; nothing
// else is dropped or relabelled.
func TestFolderWriteErrorAttribution(t *testing.T) {
	create := func(t *testing.T, plan folderModel, routes folderRoutes) (*folderTestRecorder, string, []string) {
		t.Helper()
		c, rec := newFolderTestClient(t, folderHandler(routes))
		resp := folderRunCreate(t, &folderResource{client: c}, plan)
		if !resp.Diagnostics.HasError() {
			t.Fatal("Create must fail")
		}
		if !resp.State.Raw.IsNull() {
			t.Error("a failed create must not write state")
		}
		return rec, folderDiagText(resp.Diagnostics), folderAttributeErrors(resp.Diagnostics)
	}
	withParent := folderTestModel("example", "Example")
	withParent.Parent = types.StringValue("missing-parent")

	t.Run("422-names-parent", func(t *testing.T) {
		_, text, attrs := create(t, withParent, folderRoutes{
			Post: folderConstRoute(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"parent folder does not exist"}`),
			Get:  folderConstRoute(http.StatusOK, folderSidebarJSON()),
		})
		if len(attrs) != 1 || attrs[0] != "parent" {
			t.Errorf("attribute errors = %v, want one at parent: %s", attrs, text)
		}
	})
	t.Run("422-names-parent-in-capitals", func(t *testing.T) {
		_, text, attrs := create(t, withParent, folderRoutes{
			Post: folderConstRoute(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"Parent folder does not exist"}`),
			Get:  folderConstRoute(http.StatusOK, folderSidebarJSON()),
		})
		if len(attrs) != 1 || attrs[0] != "parent" {
			t.Errorf("attribute errors = %v, want one at parent: %s", attrs, text)
		}
	})
	t.Run("404-with-missing-sidebar", func(t *testing.T) {
		_, text, attrs := create(t, folderTestModel("example", "Example"), folderRoutes{
			Post: folderConstRoute(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"not found"}`),
			Get:  folderConstRoute(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"sidebar not found"}`),
		})
		if len(attrs) != 1 || attrs[0] != "sidebar" || !strings.Contains(text, "catalog") {
			t.Errorf("attribute errors = %v, want one at sidebar naming it: %s", attrs, text)
		}
	})
	// Observed live: Port answers 422 for a sidebar other than "catalog" and names the path parameter
	// sidebar_identifier. The word "identifier" inside it must not be read as the identifier attribute.
	t.Run("422-unknown-sidebar-names-sidebar-identifier", func(t *testing.T) {
		_, text, attrs := create(t, folderTestModel("example", "Example"), folderRoutes{
			Post: folderConstRoute(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"\"sidebar_identifier\" must be equal to one of the allowed values: \"\"catalog\"\""}`),
			Get:  folderConstRoute(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"\"sidebar_identifier\" must be equal to one of the allowed values: \"\"catalog\"\""}`),
		})
		if len(attrs) != 1 || attrs[0] != "" || !strings.Contains(text, "sidebar_identifier") || !strings.Contains(text, "allowed values") {
			t.Errorf("want one general error carrying Port's sidebar_identifier message: %v %s", attrs, text)
		}
	})
	t.Run("404-with-existing-sidebar-and-after", func(t *testing.T) {
		plan := folderTestModel("example", "Example")
		plan.After = types.StringValue("missing-sibling")
		_, text, attrs := create(t, plan, folderRoutes{
			Post: folderConstRoute(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"not found"}`),
			Get:  folderConstRoute(http.StatusOK, folderSidebarJSON()),
		})
		if len(attrs) != 1 || attrs[0] != "after" {
			t.Errorf("attribute errors = %v, want one at after: %s", attrs, text)
		}
	})
	t.Run("422-names-nothing", func(t *testing.T) {
		plan := withParent
		plan.After = types.StringValue("missing-sibling")
		_, text, attrs := create(t, plan, folderRoutes{
			Post: folderConstRoute(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"something is off"}`),
			Get:  folderConstRoute(http.StatusOK, folderSidebarJSON()),
		})
		if len(attrs) != 1 || attrs[0] != "" || !strings.Contains(text, "parent, after") || !strings.Contains(text, "something is off") {
			t.Errorf("want one general error listing both sent attributes: %v %s", attrs, text)
		}
	})
	t.Run("403", func(t *testing.T) {
		c, _ := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Trace-Id", "trace-403")
			folderWriteJSON(w, http.StatusForbidden, `{"ok":false,"error":"forbidden","message":"not allowed"}`)
		})
		resp := folderRunCreate(t, &folderResource{client: c}, withParent)
		text := folderDiagText(resp.Diagnostics)
		attrs := folderAttributeErrors(resp.Diagnostics)
		if len(attrs) != 1 || attrs[0] != "" || !strings.Contains(text, "trace-403") || !strings.Contains(text, "create:pages") {
			t.Errorf("403 = %v %s, want a general error with the trace id and the scope", attrs, text)
		}
	})
	t.Run("update-422-names-icon", func(t *testing.T) {
		c, _ := newFolderTestClient(t, folderHandler(folderRoutes{
			Patch: folderConstRoute(http.StatusUnprocessableEntity, `{"ok":false,"message":"icon is not a known icon"}`),
		}))
		state := folderTestModel("example", "Example")
		plan := state
		plan.Icon = types.StringValue("Nope")
		resp := folderRunUpdate(t, &folderResource{client: c}, plan, state)
		if attrs := folderAttributeErrors(resp.Diagnostics); len(attrs) != 1 || attrs[0] != "icon" {
			t.Errorf("attribute errors = %v, want one at icon", attrs)
		}
		if got := folderStateOf(t, resp.State); got != state {
			t.Errorf("a failed update must keep the prior state, got %+v", got)
		}
		if got := folderIdentityOf(t, resp.Identity); got.Identifier.ValueString() != "example" {
			t.Errorf("identity = %+v", got)
		}
	})
}
