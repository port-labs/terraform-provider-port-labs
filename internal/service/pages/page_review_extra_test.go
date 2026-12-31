// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type fakePageRequest struct {
	method string
	path   string
	body   map[string]any
}

// fakePages is a small stateful Port: POST stores the body plus server defaults
// and optional server-generated widget metadata, PATCH merges, DELETE removes.
type fakePages struct {
	mu       sync.Mutex
	page     map[string]any
	defaults map[string]any
	addMeta  bool
	requests []fakePageRequest
	// onGet runs under the lock before each GET is answered, so a test can model
	// a foreign writer that changes the page while the provider reads it.
	onGet func(page map[string]any)
	// postFail makes every POST fail with this status and message.
	postStatus  int
	postMessage string
}

func (f *fakePages) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body map[string]any
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode %s body: %v", r.Method, err)
			}
		}
		f.requests = append(f.requests, fakePageRequest{r.Method, r.URL.Path, body})
		switch r.Method {
		case http.MethodGet:
			if f.page == nil {
				http.NotFound(w, r)
				return
			}
			if f.onGet != nil {
				f.onGet(f.page)
			}
			pageResponse(w, f.page)
		case http.MethodPost:
			if f.postStatus != 0 {
				w.WriteHeader(f.postStatus)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_request", "message": f.postMessage})
				return
			}
			f.page = map[string]any{}
			for k, v := range f.defaults {
				f.page[k] = v
			}
			for k, v := range body {
				f.page[k] = v
			}
			if widgets, ok := f.page["widgets"].([]any); ok && f.addMeta {
				for _, widget := range widgets {
					if object, ok := widget.(map[string]any); ok {
						object["createdAt"] = "2026-01-02T03:04:05Z"
					}
				}
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodPatch:
			if f.page == nil {
				http.NotFound(w, r)
				return
			}
			for k, v := range body {
				f.page[k] = v
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		case http.MethodDelete:
			f.page = nil
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}
}

func (f *fakePages) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r.method == method {
			n++
		}
	}
	return n
}

func (f *fakePages) bodies(method string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, r := range f.requests {
		if r.method == method {
			out = append(out, r.body)
		}
	}
	return out
}

func newFakePageProbe(t *testing.T, f *fakePages) *pageProbe {
	t.Helper()
	return newPageProbe(t, f.handler(t))
}

func (p *pageProbe) override(t *testing.T, state *tfprotov6.DynamicValue, fields map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	raw, err := state.Unmarshal(p.typ)
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := raw.As(&attrs); err != nil {
		t.Fatal(err)
	}
	object := p.typ.(tftypes.Object)
	for name, value := range fields {
		attrs[name] = pageTerraformValue(t, object.AttributeTypes[name], value)
	}
	result, err := tfprotov6.NewDynamicValue(p.typ, tftypes.NewValue(p.typ, attrs))
	if err != nil {
		t.Fatal(err)
	}
	return &result
}

// update plans and, when the plan has no error, applies it.
func (p *pageProbe) update(t *testing.T, prior, proposed, config *tfprotov6.DynamicValue, private []byte) (*tfprotov6.PlanResourceChangeResponse, *tfprotov6.ApplyResourceChangeResponse) {
	t.Helper()
	plan := p.plan(t, prior, proposed, config, private)
	if pageHasError(plan.Diagnostics) {
		return plan, nil
	}
	applied, err := p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: reviewPageType, PriorState: prior, PlannedState: plan.PlannedState, Config: config, PlannedPrivate: plan.PlannedPrivate,
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan, applied
}

func (p *pageProbe) destroy(t *testing.T, state *tfprotov6.DynamicValue, private []byte) *tfprotov6.ApplyResourceChangeResponse {
	t.Helper()
	resp, err := p.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: reviewPageType, PriorState: state, PlannedState: p.value(t, nil), Config: p.value(t, nil), PlannedPrivate: private,
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func pageHasError(diags []*tfprotov6.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return true
		}
	}
	return false
}

func pageDiagnosticSummaries(diags []*tfprotov6.Diagnostic) string {
	var out []string
	for _, d := range diags {
		out = append(out, d.Summary+": "+d.Detail)
	}
	return strings.Join(out, "; ")
}

func pageExpectError(t *testing.T, operation string, diags []*tfprotov6.Diagnostic, summary string) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError && strings.Contains(d.Summary, summary) {
			return
		}
	}
	t.Fatalf("%s: want an error containing %q, got %s", operation, summary, pageDiagnosticSummaries(diags))
}

func pageUnknownFields(m pageModel) []string {
	var unknown []string
	value := reflect.ValueOf(m)
	for i := 0; i < value.NumField(); i++ {
		if v, ok := value.Field(i).Interface().(attr.Value); ok && v.IsUnknown() {
			unknown = append(unknown, value.Type().Field(i).Name)
		}
	}
	return unknown
}

const reviewWidgetJSON = `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"w","size":12}]}],"widgets":[{"id":"w","type":"markdown","title":"A"}]}`
const reviewOtherWidgetJSON = `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"w","size":12}]}],"widgets":[{"id":"w","type":"markdown","title":"B"}]}`

func reviewWidgetObject(t *testing.T, text string) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(text), &object); err != nil {
		t.Fatal(err)
	}
	return object
}

func TestReviewPage_UpdateUnconfiguredWidgets(t *testing.T) {
	foreign := map[string]any{"type": "dashboard-widget", "layout": []any{}, "widgets": []any{}}
	f := &fakePages{defaults: map[string]any{"widgets": []any{foreign}, "visibility": "org"}}
	p := newFakePageProbe(t, f)
	config := p.value(t, map[string]any{"identifier": "unconfigured", "type": "dashboard", "title": "Title"})
	created := p.create(t, config)
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	updatedConfig := p.value(t, map[string]any{"identifier": "unconfigured", "type": "dashboard", "title": "Changed"})
	plan, updated := p.update(t, created.NewState, p.override(t, created.NewState, map[string]any{"title": "Changed"}), updatedConfig, created.Private)
	pageCheckDiagnostics(t, "update plan", plan.Diagnostics)
	pageCheckDiagnostics(t, "update", updated.Diagnostics)
	patches := f.bodies(http.MethodPatch)
	if len(patches) != 1 || !reflect.DeepEqual(patches[0], map[string]any{"title": "Changed"}) {
		t.Fatalf("PATCH bodies = %#v, want only the changed title", patches)
	}
	state := p.model(t, updated.NewState)
	if len(state.Widgets.Elements()) != 1 || len(pageUnknownFields(state)) != 0 {
		t.Fatalf("unconfigured widgets must show the server value without unknowns: %+v (unknown %v)", state.Widgets, pageUnknownFields(state))
	}
	next := p.plan(t, updated.NewState, updated.NewState, updatedConfig, updated.Private)
	pageCheckDiagnostics(t, "next plan", next.Diagnostics)
	before, _ := updated.NewState.Unmarshal(p.typ)
	after, _ := next.PlannedState.Unmarshal(p.typ)
	if !before.Equal(after) {
		t.Fatalf("the next plan must not diff widgets: %s vs %s", before, after)
	}
}

func TestReviewPage_PortCreatedPageCreateRefused(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"home":   {"identifier": "my-home", "type": "home"},
		"entity": {"identifier": "my-entity", "type": "entity"},
		"$home":  {"identifier": "$home", "type": "dashboard"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakePages{}
			p := newFakePageProbe(t, f)
			config := p.value(t, fields)
			plan := p.plan(t, p.value(t, nil), config, config, nil)
			pageExpectError(t, "create plan", plan.Diagnostics, "Page must be imported")
			if plan.Diagnostics[0].Attribute == nil {
				t.Fatal("the refusal must name an attribute")
			}
			if f.count(http.MethodPost) != 0 {
				t.Fatal("a refused create must not POST")
			}
		})
	}
}

func TestReviewPage_PortCreatedPageRetained(t *testing.T) {
	f := &fakePages{page: map[string]any{"identifier": "$home", "type": "home", "title": "Home"}}
	p := newFakePageProbe(t, f)
	c := p.core(t)
	c.importPage(t, "$home")
	config := c.cfg(t, map[string]any{"identifier": "$home", "type": "home", "title": "Home"})
	plan, applied := c.step(t, config)
	pageCheckDiagnostics(t, "claim plan", plan.Diagnostics)
	pageCheckDiagnostics(t, "claim apply", applied.Diagnostics)
	destroyed := p.destroy(t, c.state, c.private)
	pageCheckDiagnostics(t, "destroy", destroyed.Diagnostics)
	if f.count(http.MethodDelete) != 0 {
		t.Fatal("a Port-created page must never be deleted")
	}
	found := false
	for _, d := range destroyed.Diagnostics {
		found = found || (d.Severity == tfprotov6.DiagnosticSeverityWarning && d.Summary == "Page retained" && strings.Contains(d.Detail, "remain in Port: title."))
	}
	if !found {
		t.Fatalf("destroy must warn and name exactly the managed fields: %s", pageDiagnosticSummaries(destroyed.Diagnostics))
	}
	// An imported ordinary page that manages nothing is retained without naming fields.
	f2 := &fakePages{page: map[string]any{"identifier": "ordinary", "type": "dashboard"}}
	p2 := newFakePageProbe(t, f2)
	c2 := p2.core(t)
	c2.importPage(t, "ordinary")
	pageCheckDiagnostics(t, "destroy imported", p2.destroy(t, c2.state, c2.private).Diagnostics)
	if f2.count(http.MethodDelete) != 0 {
		t.Fatal("an imported page must not be deleted")
	}
	// A page created by this resource is deleted exactly once.
	f3 := &fakePages{}
	p3 := newFakePageProbe(t, f3)
	created := p3.create(t, p3.value(t, map[string]any{"identifier": "mine", "type": "dashboard"}))
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	pageCheckDiagnostics(t, "destroy created", p3.destroy(t, created.NewState, created.Private).Diagnostics)
	if f3.count(http.MethodDelete) != 1 {
		t.Fatalf("DELETE requests = %d, want 1", f3.count(http.MethodDelete))
	}
}
func TestReviewPage_UnsafeChanges(t *testing.T) {
	f := &fakePages{}
	p := newFakePageProbe(t, f)
	base := map[string]any{
		"identifier": "unsafe", "type": "dashboard", "title": "Title", "sidebar": "catalog",
		"required_query_params": []any{"a"}, "widgets": []any{reviewWidgetJSON},
		"page_date_filter": `{"range":{"type":"quickRange","quickRange":"7d"}}`,
	}
	created := p.create(t, p.value(t, base))
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	withBase := func(extra map[string]any) map[string]any {
		fields := map[string]any{}
		for k, v := range base {
			fields[k] = v
		}
		for k, v := range extra {
			fields[k] = v
		}
		return fields
	}
	cases := map[string]map[string]any{
		"sidebar":               {"sidebar": "other"},
		"required_query_params": {"required_query_params": []any{"b"}},
		"widgets":               {"widgets": []any{reviewOtherWidgetJSON}},
		"page_date_filter":      {"page_date_filter": `{"range":{"type":"quickRange","quickRange":"30d"}}`},
		"type":                  {"type": "user"},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			plan := p.plan(t, created.NewState, p.override(t, created.NewState, change), p.value(t, withBase(change)), created.Private)
			pageExpectError(t, name, plan.Diagnostics, "Unsafe page change")
		})
	}
	t.Run("adding a root widget id to a stored widget without one (R-n)", func(t *testing.T) {
		change := map[string]any{"widgets": []any{reviewWidgetJSONWithRootID(t, "rootWidget")}}
		plan := p.plan(t, created.NewState, p.override(t, created.NewState, change), p.value(t, withBase(change)), created.Private)
		pageExpectError(t, "added id", plan.Diagnostics, "Unsafe page change")
	})
	t.Run("owned title removal", func(t *testing.T) {
		fields := withBase(nil)
		delete(fields, "title")
		plan := p.plan(t, created.NewState, created.NewState, p.value(t, fields), created.Private)
		pageExpectError(t, "title removal", plan.Diagnostics, "Unsafe page change")
	})
	if f.count(http.MethodPatch) != 0 || f.count(http.MethodPost) != 1 {
		t.Fatalf("refused plans must not write: POST=%d PATCH=%d", f.count(http.MethodPost), f.count(http.MethodPatch))
	}
	for _, body := range f.bodies(http.MethodPost) {
		for _, key := range []string{"force", "protected", "id", "createdAt", "createdBy", "updatedAt", "updatedBy", "displayPageDateFilter"} {
			if _, ok := body[key]; ok {
				t.Fatalf("request body carries %q: %#v", key, body)
			}
		}
	}
}

func TestPageJSONMetadataEquality(t *testing.T) {
	ctx := context.Background()
	configured := types.ListValueMust(types.StringType, []attr.Value{types.StringValue(reviewWidgetJSON)})
	prior := pageModel{Widgets: configured}
	flatten := func(widget map[string]any) types.List {
		result, diags := flattenPage(ctx, map[string]any{"identifier": "x", "type": "dashboard", "widgets": []any{widget}}, prior)
		if diags.HasError() {
			t.Fatal(diags)
		}
		return result.Widgets
	}
	meta := reviewWidgetObject(t, reviewWidgetJSON)
	meta["id"] = "generated"
	meta["createdAt"] = "2026-01-02T03:04:05Z"
	meta["updatedBy"] = "someone"
	meta["widgets"].([]any)[0].(map[string]any)["createdBy"] = "nested"
	if got := flatten(meta); !got.Equal(configured) {
		t.Fatalf("server metadata must keep the configured string: %v", got)
	}
	changed := reviewWidgetObject(t, reviewWidgetJSON)
	changed["widgets"].([]any)[0].(map[string]any)["title"] = "Different"
	if got := flatten(changed); got.Equal(configured) {
		t.Fatal("a changed configured value must be returned as server JSON")
	}
	extra := reviewWidgetObject(t, reviewWidgetJSON)
	extra["unexpected"] = true
	if got := flatten(extra); got.Equal(configured) {
		t.Fatal("a non-metadata key must be returned as server JSON")
	}
	// A key the configuration contains is not metadata: its value must match.
	withID := reviewWidgetObject(t, reviewWidgetJSON)
	withID["widgets"].([]any)[0].(map[string]any)["id"] = "other"
	if got := flatten(withID); got.Equal(configured) {
		t.Fatal("a configured id must match the server id")
	}
}

// An imported page reports Port's metadata; configuring the same widget without
// it is not a change, sends nothing and claims ownership.
func TestReviewPage_ImportedWidgetMetadata(t *testing.T) {
	widget := reviewWidgetObject(t, reviewWidgetJSON)
	widget["createdAt"] = "2026-01-02T03:04:05Z"
	f := &fakePages{page: map[string]any{"identifier": "meta", "type": "dashboard", "widgets": []any{widget}}}
	p := newFakePageProbe(t, f)
	imported := p.imported(t, "meta")
	read := p.read(t, imported.State, imported.Private)
	pageCheckDiagnostics(t, "read", read.Diagnostics)
	config := p.value(t, map[string]any{"identifier": "meta", "type": "dashboard", "widgets": []any{reviewWidgetJSON}})
	plan, applied := p.update(t, read.NewState, p.override(t, read.NewState, map[string]any{"widgets": []any{reviewWidgetJSON}}), config, read.Private)
	pageCheckDiagnostics(t, "plan", plan.Diagnostics)
	pageCheckDiagnostics(t, "apply", applied.Diagnostics)
	if f.count(http.MethodPatch) != 0 {
		t.Fatal("metadata-equal widgets must not be sent")
	}
	if got := p.model(t, applied.NewState).Widgets.Elements()[0].(types.String).ValueString(); got != reviewWidgetJSON {
		t.Fatalf("state must hold the configured string, got %s", got)
	}
	// Create keeps the configured string although Port adds metadata.
	f2 := &fakePages{addMeta: true}
	p2 := newFakePageProbe(t, f2)
	created := p2.create(t, p2.value(t, map[string]any{"identifier": "meta2", "type": "dashboard", "widgets": []any{reviewWidgetJSON}}))
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	if got := p2.model(t, created.NewState).Widgets.Elements()[0].(types.String).ValueString(); got != reviewWidgetJSON {
		t.Fatalf("create must keep the configured string, got %s", got)
	}
}

func TestPageFilterQueryRefused(t *testing.T) {
	validate := func(kind, value string, index int) *validator.StringResponse {
		response := &validator.StringResponse{}
		pageJSONValidator(kind).ValidateString(context.Background(), validator.StringRequest{
			Path: path.Root(kind).AtListIndex(index), ConfigValue: types.StringValue(value),
		}, response)
		return response
	}
	refused := map[string][2]string{
		"filter with query":    {"page_filters", `{"identifier":"f","title":"F","query":{"combinator":"and","rules":[]}}`},
		"filter without query": {"page_filters", `{"identifier":"f","title":"F"}`},
		"preset with query":    {"page_filter_presets", `{"identifier":"p","title":"P","filters":[{"identifier":"f","title":"F","query":{"combinator":"and","rules":[]}}]}`},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			response := validate(tc[0], tc[1], 0)
			if !response.Diagnostics.HasError() {
				t.Fatal("expected the E4 refusal")
			}
			d := response.Diagnostics[0]
			if d.Summary() != "Page filters are not supported" || !strings.Contains(d.Detail(), "not supported in 3.0.0") {
				t.Fatalf("unexpected diagnostic: %s: %s", d.Summary(), d.Detail())
			}
		})
	}
	if response := validate("page_filter_presets", `{"identifier":"p","title":"P","filters":[]}`, 0); response.Diagnostics.HasError() {
		t.Fatalf("a preset with no filters must pass: %v", response.Diagnostics)
	}
	// A non-object element is left to the schema check, not the E4 refusal.
	if response := validate("page_filters", `[]`, 0); !response.Diagnostics.HasError() || response.Diagnostics[0].Summary() == "Page filters are not supported" {
		t.Fatalf("a non-object element is a schema error: %v", response.Diagnostics)
	}
	// An empty list has no elements, so the list-level configuration is accepted.
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	config := p.value(t, map[string]any{"identifier": "f", "type": "dashboard", "page_filters": []any{}})
	valid, err := p.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: reviewPageType, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "empty page_filters", valid.Diagnostics)
}

func TestPageValidateIdentifierAndEnums(t *testing.T) {
	for id, want := range map[string]bool{
		"": false, ".": false, "..": false, "$homes": false, "a$home": true, "é": false, "a/b:c": true,
		"$home": true, "a.b": true, "a b": false, "$team": true,
	} {
		if got := pageValidIdentifier(id); got != want {
			t.Errorf("pageValidIdentifier(%q) = %t, want %t", id, got, want)
		}
	}
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	for name, fields := range map[string]map[string]any{
		"type":       {"identifier": "e", "type": "nonsense"},
		"visibility": {"identifier": "e", "type": "dashboard", "visibility": "public"},
		"section":    {"identifier": "e", "type": "dashboard", "section": "other"},
	} {
		valid, err := p.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: reviewPageType, Config: p.value(t, fields)})
		if err != nil {
			t.Fatal(err)
		}
		if !pageHasError(valid.Diagnostics) {
			t.Errorf("%s: an invalid enum value must be rejected", name)
		}
	}
}

func TestPageDataSourceErrors(t *testing.T) {
	ctx := context.Background()
	for name, page := range map[string]map[string]any{
		"not found":  nil,
		"mismatched": {"identifier": "other", "type": "dashboard"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) {
				if page == nil {
					http.NotFound(w, r)
					return
				}
				pageResponse(w, page)
			})
			dsType := pageDataSourceSchema().Type().TerraformType(ctx)
			config := pageDynamic(t, dsType, map[string]any{"identifier": "wanted"})
			resp, err := p.server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{TypeName: reviewPageType, Config: config})
			if err != nil {
				t.Fatal(err)
			}
			if !pageHasError(resp.Diagnostics) {
				t.Fatalf("the data source must fail, got state %v", resp.State)
			}
		})
	}
	schema := pageDataSourceSchema()
	if _, ok := schema.Attributes["force"]; ok {
		t.Fatal("the data source must not expose force")
	}
	if _, ok := schema.Attributes["managed_fields"]; ok {
		t.Fatal("the data source must not expose managed_fields")
	}
	if attribute := pageResourceSchema().Attributes["managed_fields"]; !attribute.IsComputed() || attribute.IsOptional() || attribute.IsRequired() {
		t.Fatal("managed_fields must be computed only in the resource")
	}
	for name, attribute := range schema.Attributes {
		if name == "identifier" {
			if !attribute.IsRequired() {
				t.Fatal("identifier must be required")
			}
			continue
		}
		if !attribute.IsComputed() || attribute.IsOptional() || attribute.IsRequired() {
			t.Errorf("data source attribute %s must be computed only", name)
		}
	}
}

func TestPageProtectedComputedOnly(t *testing.T) {
	resource := pageResourceSchema().Attributes["protected"]
	if !resource.IsComputed() || resource.IsOptional() || resource.IsRequired() {
		t.Fatal("protected must be computed only in the resource")
	}
	data := pageDataSourceSchema().Attributes["protected"]
	if !data.IsComputed() || data.IsOptional() || data.IsRequired() {
		t.Fatal("protected must be computed only in the data source")
	}
	body, diags := expandPage(context.Background(), pageModel{Identifier: types.StringValue("x"), Type: types.StringValue("dashboard"), Protected: types.BoolValue(true)})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if _, ok := body["protected"]; ok {
		t.Fatal("protected must never be sent")
	}
	f := &fakePages{defaults: map[string]any{"protected": true}}
	p := newFakePageProbe(t, f)
	created := p.create(t, p.value(t, map[string]any{"identifier": "prot", "type": "dashboard"}))
	pageCheckDiagnostics(t, "create", created.Diagnostics)
	if !p.model(t, created.NewState).Protected.ValueBool() {
		t.Fatal("protected must be read from Port")
	}
	if _, ok := f.bodies(http.MethodPost)[0]["protected"]; ok {
		t.Fatal("protected must not be in the POST body")
	}
}
