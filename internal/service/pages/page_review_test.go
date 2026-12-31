// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const reviewPageType = "port_page"

type pageProbe struct {
	server tfprotov6.ProviderServer
	typ    tftypes.Type
}

func newPageProbe(t *testing.T, handler http.HandlerFunc) *pageProbe {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "schema", schemas.Diagnostics)
	providerConfig := pageDynamic(t, schemas.Provider.ValueType(), map[string]any{
		"base_url": srv.URL, "token": "test-token",
	})
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: providerConfig})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "configure", configured.Diagnostics)
	return &pageProbe{server: server, typ: schemas.ResourceSchemas[reviewPageType].ValueType()}
}

func pageCheckDiagnostics(t *testing.T, operation string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", operation, d.Summary, d.Detail)
		}
	}
}

func pageDynamic(t *testing.T, typ tftypes.Type, fields map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	var value tftypes.Value
	if fields == nil {
		value = tftypes.NewValue(typ, nil)
	} else {
		value = pageTerraformValue(t, typ, fields)
	}
	dynamic, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		t.Fatal(err)
	}
	return &dynamic
}

func pageTerraformValue(t *testing.T, typ tftypes.Type, input any) tftypes.Value {
	t.Helper()
	if input == nil {
		return tftypes.NewValue(typ, nil)
	}
	switch actual := typ.(type) {
	case tftypes.Object:
		fields, ok := input.(map[string]any)
		if !ok {
			t.Fatalf("expected object, got %T", input)
		}
		values := make(map[string]tftypes.Value, len(actual.AttributeTypes))
		for name, childType := range actual.AttributeTypes {
			values[name] = pageTerraformValue(t, childType, fields[name])
		}
		return tftypes.NewValue(typ, values)
	case tftypes.List:
		elements, ok := input.([]any)
		if !ok {
			t.Fatalf("expected list, got %T", input)
		}
		values := make([]tftypes.Value, len(elements))
		for i, element := range elements {
			values[i] = pageTerraformValue(t, actual.ElementType, element)
		}
		return tftypes.NewValue(typ, values)
	default:
		return tftypes.NewValue(typ, input)
	}
}

func (p *pageProbe) value(t *testing.T, fields map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	return pageDynamic(t, p.typ, fields)
}

func (p *pageProbe) model(t *testing.T, state *tfprotov6.DynamicValue) pageModel {
	t.Helper()
	raw, err := state.Unmarshal(p.typ)
	if err != nil {
		t.Fatal(err)
	}
	var model pageModel
	diags := (tfsdk.State{Schema: pageResourceSchema(), Raw: raw}).Get(context.Background(), &model)
	if diags.HasError() {
		t.Fatalf("decode state: %v", diags)
	}
	return model
}

func (p *pageProbe) replaceString(t *testing.T, state *tfprotov6.DynamicValue, name, value string) *tfprotov6.DynamicValue {
	t.Helper()
	raw, err := state.Unmarshal(p.typ)
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := raw.As(&attrs); err != nil {
		t.Fatal(err)
	}
	attrs[name] = tftypes.NewValue(tftypes.String, value)
	result, err := tfprotov6.NewDynamicValue(p.typ, tftypes.NewValue(p.typ, attrs))
	if err != nil {
		t.Fatal(err)
	}
	return &result
}

func (p *pageProbe) plan(t *testing.T, prior, proposed, config *tfprotov6.DynamicValue, private []byte) *tfprotov6.PlanResourceChangeResponse {
	t.Helper()
	resp, err := p.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: reviewPageType, PriorState: prior, ProposedNewState: proposed, Config: config, PriorPrivate: private,
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (p *pageProbe) create(t *testing.T, config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
	t.Helper()
	null := p.value(t, nil)
	plan := p.plan(t, null, config, config, nil)
	pageCheckDiagnostics(t, "create plan", plan.Diagnostics)
	resp, err := p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: reviewPageType, PriorState: null, PlannedState: plan.PlannedState,
		Config: config, PlannedPrivate: plan.PlannedPrivate,
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (p *pageProbe) read(t *testing.T, state *tfprotov6.DynamicValue, private []byte) *tfprotov6.ReadResourceResponse {
	t.Helper()
	resp, err := p.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: reviewPageType, CurrentState: state, Private: private,
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (p *pageProbe) imported(t *testing.T, id string) *tfprotov6.ImportedResource {
	t.Helper()
	ctx := context.Background()
	schemas, err := p.server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "identity schema", schemas.Diagnostics)
	identity := pageDynamic(t, schemas.IdentitySchemas[reviewPageType].ValueType(), map[string]any{"identifier": id})
	resp, err := p.server.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{
		TypeName: reviewPageType, Identity: &tfprotov6.ResourceIdentityData{IdentityData: identity},
	})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "import", resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		t.Fatalf("imported resources: %d", len(resp.ImportedResources))
	}
	return resp.ImportedResources[0]
}

func pageResponse(w http.ResponseWriter, page map[string]any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "page": page})
}

func TestReviewPage_CreateReadParity(t *testing.T) {
	foreign := map[string]any{"type": "dashboard-widget", "layout": []any{}, "widgets": []any{}}
	f := &fakePages{defaults: map[string]any{
		"description": "from Port", "locked": false, "widgets": []any{foreign}, "visibility": "org", "section": "software_catalog",
		"showInSidebar": true, "protected": false, "owner": "owner",
	}}
	p := newFakePageProbe(t, f)
	config := p.value(t, map[string]any{"identifier": "parity", "type": "dashboard", "title": "Title"})
	created := p.create(t, config)
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	refreshed := p.read(t, created.NewState, created.Private)
	pageCheckDiagnostics(t, "read", refreshed.Diagnostics)
	imported := p.imported(t, "parity")
	importRead := p.read(t, imported.State, imported.Private)
	pageCheckDiagnostics(t, "import read", importRead.Diagnostics)
	a, b, c := p.model(t, created.NewState), p.model(t, refreshed.NewState), p.model(t, importRead.NewState)
	// managed_fields is the one attribute that differs by design: a created page
	// lists its configured fields and an imported page lists none.
	if got := pageManagedSet(c.ManagedFields); len(got) != 0 || !reflect.DeepEqual(pageManagedSet(a.ManagedFields), map[string]bool{"title": true}) {
		t.Fatalf("managed_fields: created %v, imported %v", a.ManagedFields, c.ManagedFields)
	}
	c.ManagedFields = a.ManagedFields
	if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(a, c) {
		t.Fatalf("create, read and import disagree:\n%+v\n%+v\n%+v", a, b, c)
	}
	if a.Description.ValueString() != "from Port" || a.Locked.IsNull() || len(a.Widgets.Elements()) != 1 || a.Force.ValueBool() {
		t.Fatalf("unconfigured fields must show the server value and force must be false: %+v", a)
	}
}

func TestReviewPage_EmptyServerValues(t *testing.T) {
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			return
		}
		pageResponse(w, map[string]any{"identifier": "empty", "type": "dashboard", "title": "", "widgets": []any{}, "owner": nil, "pageDateFilter": map[string]any{"required": []any{}}})
	})
	config := p.value(t, map[string]any{"identifier": "empty", "type": "dashboard", "title": "", "widgets": []any{}})
	created := p.create(t, config)
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	if m := p.model(t, created.NewState); m.Title.IsNull() || m.Title.ValueString() != "" || m.Widgets.IsNull() || len(m.Widgets.Elements()) != 0 || !m.Owner.IsNull() || !m.CreatedAt.IsNull() {
		t.Fatalf("create: empty and missing values not preserved: %+v", m)
	}
	if got := p.model(t, created.NewState).PageDateFilter.ValueString(); got != `{"required":[]}` {
		t.Fatalf("a server date filter of required:[] is reported as returned, got %q", got)
	}
	imported := p.imported(t, "empty")
	for name, tc := range map[string]struct {
		response    *tfprotov6.ReadResourceResponse
		widgetsNull bool
	}{
		"refresh": {p.read(t, created.NewState, created.Private), false},
		"import":  {p.read(t, imported.State, imported.Private), true},
	} {
		pageCheckDiagnostics(t, name, tc.response.Diagnostics)
		m := p.model(t, tc.response.NewState)
		if m.Title.IsNull() || m.Title.ValueString() != "" || m.Widgets.IsNull() != tc.widgetsNull || len(m.Widgets.Elements()) != 0 || !m.Owner.IsNull() || !m.CreatedAt.IsNull() {
			t.Fatalf("%s: empty and missing values not preserved: %+v", name, m)
		}
	}
}

func TestReviewPage_VolatileValues(t *testing.T) {
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) {
		pageResponse(w, map[string]any{"identifier": "volatile", "type": "dashboard", "after": "sibling", "parent": "folder", "updatedAt": "2026-02-02T03:04:05Z"})
	})
	state := p.value(t, map[string]any{"identifier": "volatile", "id": "volatile", "type": "dashboard"})
	read := p.read(t, state, nil)
	pageCheckDiagnostics(t, "read", read.Diagnostics)
	if m := p.model(t, read.NewState); !m.After.IsNull() || !m.Parent.IsNull() {
		t.Fatal("unconfigured volatile placement must not enter state")
	}
	config := p.value(t, map[string]any{"identifier": "volatile", "type": "dashboard"})
	plan := p.plan(t, read.NewState, read.NewState, config, read.Private)
	pageCheckDiagnostics(t, "volatile plan", plan.Diagnostics)
	if m := p.model(t, plan.PlannedState); !m.After.IsNull() || !m.Parent.IsNull() {
		t.Fatal("unconfigured volatile placement must not cause a planned change")
	}
	configured := p.value(t, map[string]any{"identifier": "volatile", "id": "volatile", "type": "dashboard", "after": "old", "parent": "old"})
	reread := p.read(t, configured, nil)
	pageCheckDiagnostics(t, "configured read", reread.Diagnostics)
	if m := p.model(t, reread.NewState); m.After.ValueString() != "sibling" || m.Parent.ValueString() != "folder" || m.UpdatedAt.ValueString() != "2026-02-02T03:04:05Z" {
		t.Fatalf("configured placement and audit values must take the server value: %+v", m)
	}
	attributes := pageResourceSchema().Attributes
	if got := len(attributes["id"].(rschema.StringAttribute).PlanModifiers); got != 1 {
		t.Fatalf("id must keep exactly UseStateForUnknown, has %d plan modifiers", got)
	}
	if got := len(attributes["updated_at"].(rschema.StringAttribute).PlanModifiers); got != 0 {
		t.Fatalf("updated_at must not use UseStateForUnknown, has %d plan modifiers", got)
	}
}

func TestReviewPage_NotFound(t *testing.T) {
	var deletes int
	missing := false
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && !missing:
			pageResponse(w, map[string]any{"identifier": "gone", "type": "dashboard"})
		case r.Method == http.MethodDelete:
			deletes++
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	config := p.value(t, map[string]any{"identifier": "gone", "type": "dashboard"})
	created := p.create(t, config)
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	missing = true
	read := p.read(t, created.NewState, created.Private)
	pageCheckDiagnostics(t, "read missing", read.Diagnostics)
	null, err := read.NewState.IsNull()
	if err != nil || !null {
		t.Fatalf("missing page should be removed: null=%v err=%v", null, err)
	}
	resp, err := p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: reviewPageType, PriorState: created.NewState, PlannedState: p.value(t, nil), Config: p.value(t, nil), PlannedPrivate: created.Private,
	})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "delete missing", resp.Diagnostics)
	if deletes != 1 {
		t.Fatalf("DELETE requests = %d, want 1", deletes)
	}
}

func TestReviewPage_WriteBody(t *testing.T) {
	var body, patch map[string]any
	var writes int
	title := "Title"
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			writes++
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodPatch:
			writes++
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Error(err)
			}
			title = "Changed"
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			pageResponse(w, map[string]any{"identifier": "write", "type": "dashboard", "title": title, "visibility": "org", "description": "foreign", "widgets": []any{}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	config := p.value(t, map[string]any{"identifier": "write", "type": "dashboard", "title": "Title", "force": true})
	created := p.create(t, config)
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	want := map[string]any{"identifier": "write", "type": "dashboard", "title": "Title"}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("POST body = %#v, want %#v", body, want)
	}
	updatedConfig := p.value(t, map[string]any{"identifier": "write", "type": "dashboard", "title": "Changed", "force": true})
	updatePlan := p.plan(t, created.NewState, p.replaceString(t, created.NewState, "title", "Changed"), updatedConfig, created.Private)
	pageCheckDiagnostics(t, "update plan", updatePlan.Diagnostics)
	updated, err := p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: reviewPageType, PriorState: created.NewState, PlannedState: updatePlan.PlannedState,
		Config: updatedConfig, PlannedPrivate: updatePlan.PlannedPrivate,
	})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "update", updated.Diagnostics)
	if !reflect.DeepEqual(patch, map[string]any{"title": "Changed"}) {
		t.Fatalf("PATCH body = %#v, want only changed title", patch)
	}
	if got := p.model(t, updated.NewState).Title.ValueString(); got != "Changed" {
		t.Fatalf("updated title = %q", got)
	}
	// Removing a key that the state lists as managed is refused at plan, with no write.
	removal := p.plan(t, updated.NewState, updated.NewState, p.value(t, map[string]any{"identifier": "write", "type": "dashboard", "force": true}), updated.Private)
	pageExpectError(t, "removal of a managed key", removal.Diagnostics, "Unsafe page change")
	imported := p.imported(t, "write")
	importRead := p.read(t, imported.State, imported.Private)
	pageCheckDiagnostics(t, "import read", importRead.Diagnostics)
	for _, field := range []struct {
		name  string
		value any
	}{
		{"sidebar", "other"},
		{"required_query_params", []any{"tenant"}},
	} {
		changed := p.value(t, map[string]any{"identifier": "write", "id": "write", "type": "dashboard", "title": "Changed", field.name: field.value, "force": true, "visibility": "org"})
		configChanged := p.value(t, map[string]any{"identifier": "write", "type": "dashboard", "title": "Changed", field.name: field.value, "force": true})
		plan := p.plan(t, importRead.NewState, changed, configChanged, importRead.Private)
		if len(plan.Diagnostics) == 0 || !strings.Contains(plan.Diagnostics[0].Summary, "Unsafe page change") {
			t.Errorf("%s change must be rejected during planning: %v", field.name, plan.Diagnostics)
		}
	}
	if writes != 2 {
		t.Fatalf("unsafe plans must not write: got %d writes", writes)
	}
}

func TestReviewPage_MinimalConfig(t *testing.T) {
	ctx := context.Background()
	defaults := map[string]any{
		"visibility": "org", "section": "software_catalog", "showInSidebar": true, "locked": false, "widgets": []any{},
	}
	validate := func(t *testing.T, p *pageProbe, config *tfprotov6.DynamicValue) {
		t.Helper()
		valid, err := p.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: reviewPageType, Config: config})
		if err != nil {
			t.Fatal(err)
		}
		pageCheckDiagnostics(t, "resource validation", valid.Diagnostics)
	}

	t.Run("a page type that needs no widgets: identifier and type only", func(t *testing.T) {
		f := &fakePages{defaults: defaults}
		p := newFakePageProbe(t, f)
		config := p.value(t, map[string]any{"identifier": "minimal", "type": "users-and-teams"})
		validate(t, p, config)
		created := p.create(t, config)
		pageCheckDiagnostics(t, "create", created.Diagnostics)
		posts := f.bodies(http.MethodPost)
		if len(posts) != 1 || !reflect.DeepEqual(posts[0], map[string]any{"identifier": "minimal", "type": "users-and-teams"}) {
			t.Fatalf("POST bodies = %#v, want exactly identifier and type", posts)
		}
		m := p.model(t, created.NewState)
		if m.Visibility.ValueString() != "org" || m.Section.ValueString() != "software_catalog" || m.Locked.IsNull() || m.Locked.ValueBool() ||
			!m.ShowInSidebar.ValueBool() || !m.Widgets.IsNull() || !m.Description.IsNull() || len(pageUnknownFields(m)) != 0 {
			t.Fatalf("computed fields must come from the GET, empty widgets stay null and nothing may be unknown: %+v (unknown %v)", m, pageUnknownFields(m))
		}
		if len(m.ManagedFields.Elements()) != 0 {
			t.Fatalf("identifier and type claim no field: %v", m.ManagedFields)
		}
		dsType := pageDataSourceSchema().Type().TerraformType(ctx)
		dsConfig := pageDynamic(t, dsType, map[string]any{"identifier": "minimal"})
		ds, err := p.server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: reviewPageType, Config: dsConfig})
		if err != nil {
			t.Fatal(err)
		}
		pageCheckDiagnostics(t, "data source validation", ds.Diagnostics)
	})

	t.Run("a dashboard with title and widgets: exactly the four configured keys", func(t *testing.T) {
		f := &fakePages{defaults: defaults}
		p := newFakePageProbe(t, f)
		config := p.value(t, map[string]any{"identifier": "dash", "type": "dashboard", "title": "Dash", "widgets": []any{reviewWidgetJSON}})
		validate(t, p, config)
		created := p.create(t, config)
		pageCheckDiagnostics(t, "create", created.Diagnostics)
		posts := f.bodies(http.MethodPost)
		if len(posts) != 1 || len(posts[0]) != 4 || posts[0]["identifier"] != "dash" || posts[0]["type"] != "dashboard" || posts[0]["title"] != "Dash" || posts[0]["widgets"] == nil {
			t.Fatalf("POST bodies = %#v, want exactly identifier, type, title and widgets", posts)
		}
		if got := p.model(t, created.NewState).ManagedFields.Elements(); len(got) != 2 {
			t.Fatalf("title and widgets are the claimed fields: %v", got)
		}
	})

	t.Run("a dashboard with a title and without widgets: no plan check, no injected key, Port's error is shown", func(t *testing.T) {
		f := &fakePages{defaults: defaults, postStatus: http.StatusUnprocessableEntity, postMessage: "\"widgets\" is required for page type `dashboard`"}
		p := newFakePageProbe(t, f)
		config := p.value(t, map[string]any{"identifier": "bare", "type": "dashboard", "title": "Bare"})
		validate(t, p, config)
		null := p.value(t, nil)
		plan := p.plan(t, null, config, config, nil)
		if len(plan.Diagnostics) != 0 {
			t.Fatalf("there is no plan-time check for dashboard widgets: %s", pageDiagnosticSummaries(plan.Diagnostics))
		}
		created, err := p.server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: reviewPageType, PriorState: null, PlannedState: plan.PlannedState, Config: config, PlannedPrivate: plan.PlannedPrivate,
		})
		if err != nil {
			t.Fatal(err)
		}
		pageExpectError(t, "create", created.Diagnostics, "Creating page")
		if detail := pageDiagnosticSummaries(created.Diagnostics); !strings.Contains(detail, "Port page API HTTP 422") || !strings.Contains(detail, "widgets") {
			t.Fatalf("the error must carry Port's status and message: %s", detail)
		}
		if isNull, _ := created.NewState.IsNull(); !isNull {
			t.Fatal("a failed create must not leave state")
		}
		posts := f.bodies(http.MethodPost)
		if len(posts) != 1 || !reflect.DeepEqual(posts[0], map[string]any{"identifier": "bare", "type": "dashboard", "title": "Bare"}) {
			t.Fatalf("POST bodies = %#v, want one POST of exactly identifier, type and title (no injected widgets)", posts)
		}
	})
}
func TestPageImportStringID(t *testing.T) {
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	resp, err := p.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: reviewPageType, ID: "by-id",
	})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "string ID import", resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		t.Fatalf("imported resources: %d", len(resp.ImportedResources))
	}
	if got := p.model(t, resp.ImportedResources[0].State).Identifier.ValueString(); got != "by-id" {
		t.Fatalf("identifier = %q, want by-id", got)
	}
}

func TestReviewPage_CreateRecoveryMismatch(t *testing.T) {
	for name, tc := range map[string]struct {
		remote  map[string]any
		wantErr bool
	}{
		"different title":         {map[string]any{"identifier": "recover", "type": "dashboard", "title": "someone else's"}, true},
		"unrequested non-default": {map[string]any{"identifier": "recover", "type": "dashboard", "title": "ours", "icon": "Foreign"}, true},
		"exact match":             {map[string]any{"identifier": "recover", "type": "dashboard", "title": "ours", "visibility": "org", "widgets": []any{}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var posts, gets int
			p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodPost:
					posts++
					http.Error(w, "ambiguous", http.StatusInternalServerError)
				case http.MethodGet:
					gets++
					pageResponse(w, tc.remote)
				}
			})
			config := p.value(t, map[string]any{"identifier": "recover", "type": "dashboard", "title": "ours"})
			null := p.value(t, nil)
			plan := p.plan(t, null, config, config, nil)
			pageCheckDiagnostics(t, "create plan", plan.Diagnostics)
			result, err := p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: reviewPageType, PriorState: null, PlannedState: plan.PlannedState, Config: config, PlannedPrivate: plan.PlannedPrivate,
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr {
				if !pageHasError(result.Diagnostics) || !strings.Contains(pageDiagnosticSummaries(result.Diagnostics), "could not be proven to match") {
					t.Fatalf("mismatched recovery must fail: %s", pageDiagnosticSummaries(result.Diagnostics))
				}
				if isNull, _ := result.NewState.IsNull(); !isNull {
					t.Fatal("a failed recovery must not leave state")
				}
				if posts != 1 || gets != 1 {
					t.Fatalf("recovery requests: POST=%d GET=%d; want one each", posts, gets)
				}
				return
			}
			pageCheckDiagnostics(t, "exact recovery", result.Diagnostics)
			warned := false
			for _, d := range result.Diagnostics {
				warned = warned || d.Summary == "Recovered page after server error"
			}
			if !warned || posts != 1 {
				t.Fatalf("an exact match is adopted with a warning and no second POST: warned=%t POST=%d", warned, posts)
			}
		})
	}
}
