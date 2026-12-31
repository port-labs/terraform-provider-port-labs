// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// folderProbeServer is the real provider over the protocol. It clears the ambient credentials first.
func folderProbeServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func folderProbeErrors(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return out
}

// folderProbeErrorPaths lists the attribute of each error diagnostic ("" for one without a path).
func folderProbeErrorPaths(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Severity != tfprotov6.DiagnosticSeverityError {
			continue
		}
		name := ""
		if d.Attribute != nil {
			if step := d.Attribute.LastStep(); step != nil {
				if attr, ok := step.(tftypes.AttributeName); ok {
					name = string(attr)
				}
			}
		}
		out = append(out, name)
	}
	return out
}

// folderProbeObject builds an object value of typ: attributes not in values are null; tftypes.UnknownValue is unknown.
func folderProbeObject(t *testing.T, typ tftypes.Type, values map[string]any) tftypes.Value {
	t.Helper()
	obj, ok := typ.(tftypes.Object)
	if !ok {
		t.Fatalf("%T is not an object type", typ)
	}
	attrs := map[string]tftypes.Value{}
	for name, attrType := range obj.AttributeTypes {
		attrs[name] = tftypes.NewValue(attrType, values[name])
	}
	return tftypes.NewValue(typ, attrs)
}

func folderProbeDV(t *testing.T, typ tftypes.Type, v tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return &dv
}

func folderProbeValidate(t *testing.T, server tfprotov6.ProviderServer, values map[string]any) []*tfprotov6.Diagnostic {
	t.Helper()
	typ := folderTestResourceType()
	resp, err := server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_folder", Config: folderProbeDV(t, typ, folderProbeObject(t, typ, values)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp.Diagnostics
}

// folderProbePlan plans a change of port_folder through the protocol and returns the response.
func folderProbePlan(t *testing.T, server tfprotov6.ProviderServer, prior, proposed, config tftypes.Value) (*tfprotov6.PlanResourceChangeResponse, tftypes.Value) {
	t.Helper()
	typ := folderTestResourceType()
	resp, err := server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: "port_folder", PriorState: folderProbeDV(t, typ, prior), ProposedNewState: folderProbeDV(t, typ, proposed), Config: folderProbeDV(t, typ, config),
	})
	if err != nil {
		t.Fatal(err)
	}
	if errs := folderProbeErrors(resp.Diagnostics); len(errs) != 0 {
		t.Fatalf("PlanResourceChange: %v", errs)
	}
	planned, err := resp.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	return resp, planned
}

func folderProbeModel(t *testing.T, v tftypes.Value) folderModel {
	t.Helper()
	var out folderModel
	if diags := (tfsdk.Plan{Schema: folderResourceSchema(), Raw: v}).Get(context.Background(), &out); diags.HasError() {
		t.Fatalf("req.Plan.Get: %v", diags)
	}
	return out
}

// folderRecordedFolder is one folder as Port records it: title, parent and icon configured, a sibling position
// that Port chose, plus the keys Port always adds.
const (
	folderRecordedExtra = `"parent":"parent-folder","icon":"Folder"`
	folderRecordedAfter = `,"after":"server-sibling"`
)

func folderRecordedRoutes() folderRoutes {
	return folderRoutes{
		Post: folderConstRoute(http.StatusCreated, folderWriteResponseJSON("example", "Example", folderRecordedExtra)),
		Get:  folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", folderRecordedExtra+folderRecordedAfter))),
	}
}

func folderRecordedPlan() folderModel {
	plan := folderTestModel("example", "Example")
	plan.Parent, plan.Icon = types.StringValue("parent-folder"), types.StringValue("Folder")
	return plan
}

// TestReviewFolder_CreateReadParity: the state of the real Create equals the state of the real Read and of
// ImportState followed by Read, for responses that differ in shape (the create response has no after, the
// sidebar item does).
func TestReviewFolder_CreateReadParity(t *testing.T) {
	c, _ := newFolderTestClient(t, folderHandler(folderRecordedRoutes()))
	r := &folderResource{client: c}

	created := folderRunCreate(t, r, folderRecordedPlan())
	if created.Diagnostics.HasError() {
		t.Fatal(folderDiagText(created.Diagnostics))
	}
	read := folderRunRead(t, r, created.State, created.Identity)
	if read.Diagnostics.HasError() {
		t.Fatal(folderDiagText(read.Diagnostics))
	}
	if !created.State.Raw.Equal(read.State.Raw) {
		t.Errorf("Create state != Read state:\n%s\n%s", created.State.Raw, read.State.Raw)
	}

	imported := folderRunImport(t, r, "example", nil)
	if imported.Diagnostics.HasError() {
		t.Fatal(folderDiagText(imported.Diagnostics))
	}
	importRead := folderRunRead(t, r, imported.State, imported.Identity)
	if importRead.Diagnostics.HasError() {
		t.Fatal(folderDiagText(importRead.Diagnostics))
	}
	if !created.State.Raw.Equal(importRead.State.Raw) {
		t.Errorf("Create state != ImportState+Read state:\n%s\n%s", created.State.Raw, importRead.State.Raw)
	}
	got := folderStateOf(t, created.State)
	if got.Title.ValueString() != "Example" || got.Parent.ValueString() != "parent-folder" || got.Icon.ValueString() != "Folder" || got.Sidebar.ValueString() != "catalog" || !got.After.IsNull() {
		t.Errorf("state = %+v", got)
	}
}

// TestReviewFolder_EmptyServerValues: absent, null and empty parent, after and icon give null state, never ""
// or "null".
func TestReviewFolder_EmptyServerValues(t *testing.T) {
	for name, extra := range map[string]string{
		"absent": "",
		"null":   `"parent":null,"after":null,"icon":null`,
		"empty":  `"parent":"","after":"","icon":""`,
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := newFolderTestClient(t, folderHandler(folderRoutes{
				Get: folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", extra))),
			}))
			prior := folderRecordedPlan()
			prior.After = types.StringValue("configured-sibling")
			resp := folderRunRead(t, &folderResource{client: c}, folderTestState(t, &prior), folderTestIdentity(t, "catalog", "example"))
			if resp.Diagnostics.HasError() {
				t.Fatal(folderDiagText(resp.Diagnostics))
			}
			got := folderStateOf(t, resp.State)
			if !got.Parent.IsNull() || !got.After.IsNull() || !got.Icon.IsNull() {
				t.Errorf("parent=%s after=%s icon=%s, want null", got.Parent, got.After, got.Icon)
			}
			text := resp.State.Raw.String()
			if strings.Contains(text, `""`) || strings.Contains(text, `"null"`) {
				t.Errorf("state contains an empty or \"null\" string: %s", text)
			}
		})
	}
}

// TestReviewFolder_VolatileValues: Port reports an after that was never configured. The plan does not promise
// it (null, not unknown), and it is not stored by Create, Read or Import; a second plan is empty. A configured
// after that Port changes shows as drift.
func TestReviewFolder_VolatileValues(t *testing.T) {
	server := folderProbeServer(t)
	typ := folderTestResourceType()
	config := folderProbeObject(t, typ, map[string]any{"identifier": "example", "title": "Example", "parent": "parent-folder", "icon": "Folder"})

	_, planned := folderProbePlan(t, server, tftypes.NewValue(typ, nil), config, config)
	plan := folderProbeModel(t, planned)
	if !plan.After.IsNull() || plan.Sidebar.ValueString() != "catalog" {
		t.Fatalf("planned after = %s, sidebar = %s, want null and catalog", plan.After, plan.Sidebar)
	}

	c, _ := newFolderTestClient(t, folderHandler(folderRecordedRoutes()))
	r := &folderResource{client: c}
	created := folderRunCreate(t, r, plan)
	if created.Diagnostics.HasError() {
		t.Fatal(folderDiagText(created.Diagnostics))
	}
	if got := folderStateOf(t, created.State).After; !got.IsNull() {
		t.Errorf("Create stored the server's after %s", got)
	}
	read := folderRunRead(t, r, created.State, created.Identity)
	if got := folderStateOf(t, read.State).After; !got.IsNull() {
		t.Errorf("Read stored the server's after %s", got)
	}
	imported := folderRunImport(t, r, "example", nil)
	importRead := folderRunRead(t, r, imported.State, imported.Identity)
	if got := folderStateOf(t, importRead.State).After; !got.IsNull() {
		t.Errorf("Import stored the server's after %s", got)
	}

	// A second plan with the same configuration changes nothing.
	_, second := folderProbePlan(t, server, created.State.Raw, config, config)
	if !second.Equal(created.State.Raw) {
		t.Errorf("the second plan differs from the state:\n%s\n%s", second, created.State.Raw)
	}

	// A configured after that Port changes is drift.
	prior := folderRecordedPlan()
	prior.After = types.StringValue("configured-sibling")
	drift, _ := newFolderTestClient(t, folderHandler(folderRoutes{
		Get: folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Example", folderRecordedExtra+`,"after":"moved-sibling"`))),
	}))
	resp := folderRunRead(t, &folderResource{client: drift}, folderTestState(t, &prior), folderTestIdentity(t, "catalog", "example"))
	if got := folderStateOf(t, resp.State).After.ValueString(); got != "moved-sibling" {
		t.Errorf("a configured after that Port changed = %q, want the drift to show", got)
	}
}

// TestReviewFolder_NotFound: Read of a missing folder keeps the identity, warns and removes the state; Delete
// of a missing folder succeeds and never removes the resource itself.
func TestReviewFolder_NotFound(t *testing.T) {
	c, rec := newFolderTestClient(t, folderHandler(folderRoutes{
		Get:    folderConstRoute(http.StatusOK, folderSidebarJSON()),
		Delete: folderConstRoute(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"folder not found"}`),
	}))
	r := &folderResource{client: c}
	prior := folderRecordedPlan()

	read := folderRunRead(t, r, folderTestState(t, &prior), folderNullIdentity())
	if read.Diagnostics.HasError() {
		t.Fatal(folderDiagText(read.Diagnostics))
	}
	warned := false
	for _, d := range read.Diagnostics {
		warned = warned || (d.Severity() == diag.SeverityWarning && strings.Contains(d.Detail(), "example"))
	}
	if !warned || !read.State.Raw.IsNull() {
		t.Errorf("want a warning naming the folder and removed state, got warned=%v state=%s", warned, read.State.Raw)
	}
	if got := folderIdentityOf(t, read.Identity); got.Identifier.ValueString() != "example" || got.Sidebar.ValueString() != "catalog" {
		t.Errorf("identity = %+v, want it set from the prior state before removal", got)
	}

	del := folderRunDelete(t, r, prior)
	if del.Diagnostics.HasError() {
		t.Errorf("Delete of a missing folder must succeed: %s", folderDiagText(del.Diagnostics))
	}
	if del.State.Raw.IsNull() {
		t.Error("Delete must never remove the resource from state itself")
	}
	if rec.count(http.MethodDelete) != 1 {
		t.Errorf("DELETE requests = %d", rec.count(http.MethodDelete))
	}
}

func folderBodyMap(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("request body %q is not JSON: %v", body, err)
	}
	return out
}

// TestReviewFolder_WriteBody: create sends identifier, title and what is configured, never null and never an
// upsert; an update is one sparse PATCH; removed values are null; nothing is PUT and no GET precedes a write.
func TestReviewFolder_WriteBody(t *testing.T) {
	c, rec := newFolderTestClient(t, folderHandler(folderRoutes{
		Post: func(_ int, body string) (int, string) {
			sent := folderBodyMap(t, body)
			extra := ""
			if sent["parent"] != nil {
				extra = folderRecordedExtra
			}
			return http.StatusCreated, folderWriteResponseJSON(sent["identifier"].(string), sent["title"].(string), extra)
		},
		Patch:  func(n int, _ string) (int, string) { return http.StatusOK, patchResponse(n) },
		Delete: folderConstRoute(http.StatusOK, `{"ok":true}`),
	}))
	r := &folderResource{client: c}

	minimal := folderRunCreate(t, r, folderTestModel("minimal", "Minimal"))
	if minimal.Diagnostics.HasError() {
		t.Fatal(folderDiagText(minimal.Diagnostics))
	}
	created := folderRunCreate(t, r, folderRecordedPlan())
	if created.Diagnostics.HasError() {
		t.Fatal(folderDiagText(created.Diagnostics))
	}
	state := folderStateOf(t, created.State)

	retitled := state
	retitled.Title = types.StringValue("Renamed")
	if resp := folderRunUpdate(t, r, retitled, state); resp.Diagnostics.HasError() {
		t.Fatal(folderDiagText(resp.Diagnostics))
	}
	removed := retitled
	removed.Parent, removed.After, removed.Icon = types.StringNull(), types.StringNull(), types.StringNull()
	withAfter := retitled
	withAfter.After = types.StringValue("server-sibling")
	if resp := folderRunUpdate(t, r, removed, withAfter); resp.Diagnostics.HasError() {
		t.Fatal(folderDiagText(resp.Diagnostics))
	}
	if resp := folderRunDelete(t, r, removed); resp.Diagnostics.HasError() {
		t.Fatal(folderDiagText(resp.Diagnostics))
	}

	var methods []string
	for _, req := range rec.all() {
		methods = append(methods, req.Method)
	}
	if strings.Join(methods, " ") != "POST POST PATCH PATCH DELETE" {
		t.Fatalf("requests = %v, want POST POST PATCH PATCH DELETE (no GET before a write, no PUT)", methods)
	}
	posts, patches := rec.of(http.MethodPost), rec.of(http.MethodPatch)
	for _, req := range rec.all() {
		if strings.Contains(req.URI, "upsert") || !strings.HasPrefix(req.URI, "/v1/sidebars/catalog/folders") {
			t.Errorf("request %s %s leaves the sidebar folders path or upserts", req.Method, req.URI)
		}
	}
	if got := folderBodyMap(t, posts[0].Body); len(got) != 2 || got["identifier"] != "minimal" || got["title"] != "Minimal" {
		t.Errorf("minimal create body = %v, want only identifier and title", got)
	}
	if got := folderBodyMap(t, posts[1].Body); len(got) != 4 || got["parent"] != "parent-folder" || got["icon"] != "Folder" {
		t.Errorf("create body = %v, want identifier, title, parent, icon", got)
	}
	if got := folderBodyMap(t, patches[0].Body); len(got) != 1 || got["title"] != "Renamed" {
		t.Errorf("title update body = %v, want only the title", got)
	}
	got := folderBodyMap(t, patches[1].Body)
	for _, key := range []string{"parent", "after", "icon"} {
		if v, ok := got[key]; !ok || v != nil {
			t.Errorf("removed %s must be sent as null, got %v (present %v)", key, v, ok)
		}
	}
	if len(got) != 3 {
		t.Errorf("removal body = %v, want exactly parent, after, icon", got)
	}
	if patches[0].URI != "/v1/sidebars/catalog/folders/example" {
		t.Errorf("PATCH path = %s", patches[0].URI)
	}
}

func patchResponse(n int) string {
	if n == 1 {
		return folderWriteResponseJSON("example", "Renamed", folderRecordedExtra)
	}
	return folderWriteResponseJSON("example", "Renamed", "")
}

// TestReviewFolder_MinimalConfig: a configuration with only the required attributes validates, plans and
// converts, for the resource and the data source.
func TestReviewFolder_MinimalConfig(t *testing.T) {
	ctx := context.Background()
	server := folderProbeServer(t)
	typ := folderTestResourceType()
	values := map[string]any{"identifier": "example", "title": "Example"}

	if errs := folderProbeErrors(folderProbeValidate(t, server, values)); len(errs) != 0 {
		t.Fatalf("ValidateResourceConfig: %v", errs)
	}
	config := folderProbeObject(t, typ, values)
	_, plannedRaw := folderProbePlan(t, server, tftypes.NewValue(typ, nil), config, config)
	planned := folderProbeModel(t, plannedRaw)
	if planned.Sidebar.ValueString() != "catalog" || !planned.After.IsNull() || !planned.Parent.IsNull() || !planned.Icon.IsNull() {
		t.Errorf("planned = %+v, want sidebar catalog and the rest null", planned)
	}

	dsSchema := folderDataSourceSchema()
	dsType := dsSchema.Type().TerraformType(ctx)
	dsConfig := folderProbeObject(t, dsType, map[string]any{"identifier": "example"})
	validate, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_folder", Config: folderProbeDV(t, dsType, dsConfig)})
	if err != nil {
		t.Fatal(err)
	}
	if errs := folderProbeErrors(validate.Diagnostics); len(errs) != 0 {
		t.Fatalf("ValidateDataResourceConfig: %v", errs)
	}

	c, _ := newFolderTestClient(t, folderHandler(folderRecordedRoutes()))
	ds := &folderDataSource{client: c}
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: dsSchema, Raw: tftypes.NewValue(dsType, nil)}}
	ds.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: dsSchema, Raw: dsConfig}}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("data source Read: %s", folderDiagText(resp.Diagnostics))
	}
	var got folderModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.Title.ValueString() != "Example" || got.Sidebar.ValueString() != "catalog" {
		t.Errorf("data source state = %+v", got)
	}
}

// TestReviewFolder_CreateAmbiguous: after a 5xx or a lost connection the POST is not repeated and the folder is
// not adopted, whether or not it exists; the error says it may exist and how to import it.
func TestReviewFolder_CreateAmbiguous(t *testing.T) {
	closeConn := func(w http.ResponseWriter, _ *http.Request) {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}
	for name, failure := range map[string]http.HandlerFunc{
		"500": func(w http.ResponseWriter, _ *http.Request) {
			folderWriteJSON(w, http.StatusInternalServerError, `{"ok":false,"error":"internal","message":"boom"}`)
		},
		"502": func(w http.ResponseWriter, _ *http.Request) {
			folderWriteJSON(w, http.StatusBadGateway, `{"ok":false,"error":"bad_gateway","message":"upstream"}`)
		},
		"transport": closeConn,
	} {
		for _, existing := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/absent", true: "/exists"}[existing], func(t *testing.T) {
				sidebar := folderSidebarJSON()
				if existing {
					sidebar = folderSidebarJSON(folderItemJSON("example", "Example", ""))
				}
				c, rec := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						folderWriteJSON(w, http.StatusOK, sidebar)
						return
					}
					failure(w, r)
				})
				resp := folderRunCreate(t, &folderResource{client: c}, folderTestModel("example", "Example"))
				text := folderDiagText(resp.Diagnostics)
				if !resp.Diagnostics.HasError() || !strings.Contains(text, "may have been created") || !strings.Contains(text, "terraform import") {
					t.Errorf("want an error that says the folder may exist and how to import it, got %q", text)
				}
				if !resp.State.Raw.IsNull() {
					t.Error("the folder must not be adopted into state")
				}
				if rec.count(http.MethodPost) != 1 || rec.count(http.MethodPatch)+rec.count(http.MethodDelete) != 0 {
					t.Errorf("requests = %+v, want exactly one POST and no PATCH or DELETE", rec.all())
				}
				if rec.count(http.MethodGet) != 0 {
					t.Errorf("a GET proves existence, not ownership: no read is needed, got %d", rec.count(http.MethodGet))
				}
			})
		}
	}
}

// TestReviewFolder_CreateConflict: a 409, and a 422 while the folder is listed, name terraform import and both
// ID formats, leave no state and send one POST.
func TestReviewFolder_CreateConflict(t *testing.T) {
	cases := map[string]folderRoutes{
		"409": {Post: folderConstRoute(http.StatusConflict, `{"ok":false,"error":"conflict","message":"folder already exists"}`)},
		"422-with-the-folder-listed": {
			Post: folderConstRoute(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"identifier is taken"}`),
			Get:  folderConstRoute(http.StatusOK, folderSidebarJSON(folderItemJSON("example", "Other title", ""))),
		},
	}
	for name, routes := range cases {
		t.Run(name, func(t *testing.T) {
			c, rec := newFolderTestClient(t, folderHandler(routes))
			resp := folderRunCreate(t, &folderResource{client: c}, folderTestModel("example", "Example"))
			text := folderDiagText(resp.Diagnostics)
			if !resp.Diagnostics.HasError() || !strings.Contains(text, "terraform import port_folder.<name> example") || !strings.Contains(text, "catalog,example") {
				t.Errorf("want an import hint with both ID formats, got %q", text)
			}
			if !resp.State.Raw.IsNull() || rec.count(http.MethodPost) != 1 {
				t.Errorf("state null = %v, POSTs = %d", resp.State.Raw.IsNull(), rec.count(http.MethodPost))
			}
		})
	}
}

// TestReviewFolder_ImportIdentity: the identity wins over a conflicting ID; an ID alone sets the identity;
// Create, Update and a failed Update keep the identity.
func TestReviewFolder_ImportIdentity(t *testing.T) {
	r := &folderResource{}

	resp := folderRunImport(t, r, "other,ignored", folderTestIdentity(t, "side", "from-identity"))
	if resp.Diagnostics.HasError() {
		t.Fatal(folderDiagText(resp.Diagnostics))
	}
	if got := folderStateOf(t, resp.State); got.Sidebar.ValueString() != "side" || got.Identifier.ValueString() != "from-identity" {
		t.Errorf("state = %+v, want the identity values", got)
	}
	if got := folderIdentityOf(t, resp.Identity); got.Sidebar.ValueString() != "side" || got.Identifier.ValueString() != "from-identity" {
		t.Errorf("identity = %+v", got)
	}

	for id, want := range map[string][2]string{"x": {"catalog", "x"}, "s,x": {"s", "x"}} {
		resp := folderRunImport(t, r, id, nil)
		if resp.Diagnostics.HasError() {
			t.Fatal(folderDiagText(resp.Diagnostics))
		}
		if got := folderIdentityOf(t, resp.Identity); got.Sidebar.ValueString() != want[0] || got.Identifier.ValueString() != want[1] {
			t.Errorf("import %q: identity = %+v, want %v", id, got, want)
		}
		if got := folderStateOf(t, resp.State); got.Sidebar.ValueString() != want[0] || got.Identifier.ValueString() != want[1] {
			t.Errorf("import %q: state = %+v, want %v", id, got, want)
		}
	}
	if bad := folderRunImport(t, r, "a.b", nil); !bad.Diagnostics.HasError() {
		t.Error("an identifier outside the grammar must fail")
	}

	c, _ := newFolderTestClient(t, folderHandler(folderRoutes{
		Post: folderConstRoute(http.StatusCreated, folderWriteResponseJSON("example", "Example", "")),
		Patch: func(n int, _ string) (int, string) {
			if n == 1 {
				return http.StatusOK, folderWriteResponseJSON("example", "Renamed", "")
			}
			return http.StatusUnprocessableEntity, `{"ok":false,"message":"rejected"}`
		},
	}))
	res := &folderResource{client: c}
	created := folderRunCreate(t, res, folderTestModel("example", "Example"))
	if got := folderIdentityOf(t, created.Identity); got.Identifier.ValueString() != "example" || got.Sidebar.ValueString() != "catalog" {
		t.Errorf("identity after Create = %+v", got)
	}
	state := folderStateOf(t, created.State)
	plan := state
	plan.Title = types.StringValue("Renamed")
	updated := folderRunUpdate(t, res, plan, state)
	if got := folderIdentityOf(t, updated.Identity); got.Identifier.ValueString() != "example" {
		t.Errorf("identity after Update = %+v", got)
	}
	plan.Title = types.StringValue("Rejected")
	failed := folderRunUpdate(t, res, plan, folderStateOf(t, updated.State))
	if !failed.Diagnostics.HasError() {
		t.Fatal("the second update must fail")
	}
	if got := folderIdentityOf(t, failed.Identity); got.Identifier.ValueString() != "example" {
		t.Errorf("identity after a failed Update = %+v", got)
	}
	if got := folderStateOf(t, failed.State); got.Title.ValueString() != "Renamed" {
		t.Errorf("state after a failed Update = %+v, want the prior state", got)
	}
}

// TestReviewFolder_SidebarReplace: changing sidebar or identifier plans a replace of that attribute; leaving
// sidebar out after an explicit catalog plans no change.
func TestReviewFolder_SidebarReplace(t *testing.T) {
	server := folderProbeServer(t)
	typ := folderTestResourceType()
	prior := folderProbeObject(t, typ, map[string]any{"identifier": "example", "title": "Example", "sidebar": "catalog"})

	for attr, changed := range map[string]string{"sidebar": "other", "identifier": "renamed"} {
		values := map[string]any{"identifier": "example", "title": "Example", "sidebar": "catalog"}
		values[attr] = changed
		config := folderProbeObject(t, typ, values)
		resp, _ := folderProbePlan(t, server, prior, config, config)
		found := false
		for _, p := range resp.RequiresReplace {
			found = found || p.String() == `AttributeName("`+attr+`")`
		}
		if !found {
			t.Errorf("changing %s must require a replace, got %v", attr, resp.RequiresReplace)
		}
	}

	config := folderProbeObject(t, typ, map[string]any{"identifier": "example", "title": "Example"})
	proposed := folderProbeObject(t, typ, map[string]any{"identifier": "example", "title": "Example", "sidebar": "catalog"})
	resp, planned := folderProbePlan(t, server, prior, proposed, config)
	if len(resp.RequiresReplace) != 0 || !planned.Equal(prior) {
		t.Errorf("leaving sidebar out after catalog must change nothing: replace %v, planned %s", resp.RequiresReplace, planned)
	}
}

// TestReviewFolder_DataSource: an unknown folder and a duplicated one are errors; a known folder has the
// attributes of the resource state plus after as returned; a null sidebar means catalog.
func TestReviewFolder_DataSource(t *testing.T) {
	ctx := context.Background()
	dsSchema := folderDataSourceSchema()
	dsType := dsSchema.Type().TerraformType(ctx)
	read := func(t *testing.T, routes folderRoutes, values map[string]any) (*datasource.ReadResponse, folderModel) {
		t.Helper()
		c, _ := newFolderTestClient(t, folderHandler(routes))
		resp := &datasource.ReadResponse{State: tfsdk.State{Schema: dsSchema, Raw: tftypes.NewValue(dsType, nil)}}
		(&folderDataSource{client: c}).Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: dsSchema, Raw: folderProbeObject(t, dsType, values)}}, resp)
		var got folderModel
		if !resp.Diagnostics.HasError() {
			if diags := resp.State.Get(ctx, &got); diags.HasError() {
				t.Fatal(diags)
			}
		}
		return resp, got
	}

	resp, _ := read(t, folderRoutes{Get: folderConstRoute(http.StatusOK, folderSidebarJSON())}, map[string]any{"identifier": "missing-one"})
	if !resp.Diagnostics.HasError() || !strings.Contains(folderDiagText(resp.Diagnostics), "missing-one") {
		t.Errorf("an unknown folder must be an error naming it: %s", folderDiagText(resp.Diagnostics))
	}
	dup := folderSidebarJSON(folderItemJSON("example", "One", ""), folderItemJSON("example", "Two", ""))
	if resp, _ := read(t, folderRoutes{Get: folderConstRoute(http.StatusOK, dup)}, map[string]any{"identifier": "example"}); !resp.Diagnostics.HasError() {
		t.Error("two folders with one identifier must be an error")
	}

	resp, got := read(t, folderRecordedRoutes(), map[string]any{"identifier": "example"})
	if resp.Diagnostics.HasError() {
		t.Fatal(folderDiagText(resp.Diagnostics))
	}
	c, _ := newFolderTestClient(t, folderHandler(folderRecordedRoutes()))
	r := &folderResource{client: c}
	imported := folderRunImport(t, r, "example", nil)
	fromResource := folderStateOf(t, folderRunRead(t, r, imported.State, imported.Identity).State)
	if got.After.ValueString() != "server-sibling" || !fromResource.After.IsNull() {
		t.Errorf("after: data source %s, resource %s, want the data source to report it as returned", got.After, fromResource.After)
	}
	got.After = types.StringNull()
	if got != fromResource || got.Sidebar.ValueString() != "catalog" {
		t.Errorf("data source %+v != resource %+v", got, fromResource)
	}
}

// TestReviewFolder_PlanValidation: every plan-time rule rejects with an attribute error at the right path, and
// unknown values pass.
func TestReviewFolder_PlanValidation(t *testing.T) {
	server := folderProbeServer(t)
	valid := func(extra map[string]any) map[string]any {
		values := map[string]any{"identifier": "example", "title": "Example"}
		for k, v := range extra {
			values[k] = v
		}
		return values
	}
	cases := []struct {
		name   string
		values map[string]any
		path   string
	}{
		{"identifier-grammar", valid(map[string]any{"identifier": "bad id"}), "identifier"},
		{"identifier-empty", valid(map[string]any{"identifier": ""}), "identifier"},
		{"parent-grammar", valid(map[string]any{"parent": "bad/parent"}), "parent"},
		{"after-grammar", valid(map[string]any{"after": "bad after"}), "after"},
		{"title-empty", valid(map[string]any{"title": ""}), "title"},
		{"icon-empty", valid(map[string]any{"icon": ""}), "icon"},
		{"sidebar-empty", valid(map[string]any{"sidebar": ""}), "sidebar"},
		{"parent-is-identifier", valid(map[string]any{"parent": "example"}), "parent"},
		{"after-is-identifier", valid(map[string]any{"after": "example"}), "after"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paths := folderProbeErrorPaths(folderProbeValidate(t, server, tc.values))
			if len(paths) != 1 || paths[0] != tc.path {
				t.Errorf("error paths = %v, want one at %s", paths, tc.path)
			}
		})
	}
	unknown := valid(map[string]any{"identifier": tftypes.UnknownValue, "parent": tftypes.UnknownValue, "after": "sibling", "title": tftypes.UnknownValue})
	if errs := folderProbeErrors(folderProbeValidate(t, server, unknown)); len(errs) != 0 {
		t.Errorf("unknown values must pass validation: %v", errs)
	}

	ctx := context.Background()
	dsType := folderDataSourceSchema().Type().TerraformType(ctx)
	for name, values := range map[string]map[string]any{
		"data-source-identifier": {"identifier": "bad id"},
		"data-source-sidebar":    {"identifier": "example", "sidebar": ""},
	} {
		resp, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_folder", Config: folderProbeDV(t, dsType, folderProbeObject(t, dsType, values))})
		if err != nil {
			t.Fatal(err)
		}
		if len(folderProbeErrors(resp.Diagnostics)) != 1 {
			t.Errorf("%s: errors = %v, want one", name, folderProbeErrors(resp.Diagnostics))
		}
	}
}
