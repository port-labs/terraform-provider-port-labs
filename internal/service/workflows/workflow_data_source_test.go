// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func (h *workflowHarness) readDataSource(ds *workflowDataSource, identifier string) *datasource.ReadResponse {
	s := workflowDataSourceSchema()
	typ := s.Type().TerraformType(h.ctx)
	cfg := tfsdk.Config{Schema: s, Raw: workflowTFValue(typ, map[string]any{"identifier": identifier})}
	resp := &datasource.ReadResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(typ, nil)}}
	ds.Read(h.ctx, datasource.ReadRequest{Config: cfg}, resp)
	return resp
}

// V-A6b. The configuration lists the nodes in identifier order, the order a data source returns without one.
func TestWorkflowDataSource_readsTheResourceAttributes(t *testing.T) {
	h := newWorkflowHarness(t)
	tree := workflowResourceTree()
	tree["node"] = []any{workflowTestKafka("k"), workflowTestTrigger("t")}
	state := h.mustCreate(h.planFromTree(tree))
	resp := h.readDataSource(&workflowDataSource{client: h.client}, "wf-test")
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var got workflowResourceModel
	if diags := resp.State.Get(h.ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	var diffs []string
	workflowTreeDiff("", workflowModelTree(&state), workflowModelTree(&got), &diffs)
	if len(diffs) > 0 || !got.WorkflowVersionIdentifier.Equal(state.WorkflowVersionIdentifier) || !got.CreatedBy.Equal(state.CreatedBy) {
		t.Fatalf("data source differs from the resource: %v", diffs)
	}
}

// V-A6a' (unit part): Port answers in its own order and the data source has no configuration to follow, so nodes
// come back ordered by identifier and connections by source, target and outlet.
func TestWorkflowDataSource_ordersWithoutAConfiguration(t *testing.T) {
	h := newWorkflowHarness(t)
	h.mustCreate(h.planFromTree(workflowTestTreeWith(
		[]any{workflowTestTrigger("t"), workflowTestKafka("b"), workflowTestKafka("a")},
		workflowTestConn("t", "b"), workflowTestConn("t", "a"))))
	h.fake.onRead = func(obj map[string]any) {
		nodes := obj["nodes"].([]any)
		nodes[0], nodes[2] = nodes[2], nodes[0]
	}
	resp := h.readDataSource(&workflowDataSource{client: h.client}, "wf-test")
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var got workflowResourceModel
	if diags := resp.State.Get(h.ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	tr := workflowModelTree(&got)
	var ids []string
	for _, n := range tr["node"].([]any) {
		ids = append(ids, n.(map[string]any)["identifier"].(string))
	}
	if strings.Join(ids, ",") != "a,b,t" {
		t.Fatalf("node order = %v, want identifier order", ids)
	}
	conns := tr["connections"].([]any)
	if conns[0].(map[string]any)["target_identifier"] != "a" || conns[1].(map[string]any)["target_identifier"] != "b" {
		t.Fatalf("connection order: %v", conns)
	}
}

func TestWorkflowDataSource_notFoundIsAnError(t *testing.T) {
	h := newWorkflowHarness(t)
	resp := h.readDataSource(&workflowDataSource{client: h.client}, "missing-one")
	text := workflowErrorsText(resp.Diagnostics)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "missing-one") || !strings.Contains(text, "No port_workflow") {
		t.Fatalf("diagnostics: %q", text)
	}
	if h.fake.count(http.MethodGet) != 1 {
		t.Fatal("the data source has no list fallback")
	}
}

func TestWorkflowDataSource_identifierMismatchIsAnError(t *testing.T) {
	h := newWorkflowHarness(t)
	h.mustCreate(h.planFromTree(workflowResourceTree()))
	h.fake.onRead = func(obj map[string]any) { obj["identifier"] = "someone-else" }
	resp := h.readDataSource(&workflowDataSource{client: h.client}, "wf-test")
	text := workflowErrorsText(resp.Diagnostics)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "someone-else") {
		t.Fatalf("diagnostics: %q", text)
	}
}

// The data source exposes every resource attribute, all Computed except the identifier.
func TestWorkflowDataSource_schemaMatchesResource(t *testing.T) {
	rs := workflowResourceSchema()
	ds := workflowDataSourceSchema()
	for name := range rs.Attributes {
		a, ok := ds.Attributes[name]
		if !ok {
			t.Errorf("data source lacks %s", name)
			continue
		}
		if name == "identifier" {
			if !a.IsRequired() {
				t.Error("identifier must be Required in the data source")
			}
			continue
		}
		if !a.IsComputed() || a.IsRequired() || a.IsOptional() {
			t.Errorf("%s must be Computed only in the data source", name)
		}
	}
	for name := range rs.Blocks {
		a, ok := ds.Attributes[name]
		if !ok || !a.IsComputed() {
			t.Errorf("block %s must be a Computed attribute of the data source", name)
		}
	}
	if len(ds.Blocks) != 0 {
		t.Error("the data source has no blocks")
	}
}

// ---- list resource (V-A15b)

func (h *workflowHarness) runList(includeResource bool, limit int64, stopAfter int) []list.ListResult {
	l := &workflowListResource{client: h.client}
	req := list.ListRequest{
		IncludeResource:        includeResource,
		Limit:                  limit,
		ResourceSchema:         workflowResourceSchema(),
		ResourceIdentitySchema: workflowIdentitySchema(),
	}
	stream := &list.ListResultsStream{}
	l.List(h.ctx, req, stream)
	var out []list.ListResult
	for r := range stream.Results {
		out = append(out, r)
		if stopAfter > 0 && len(out) >= stopAfter {
			break
		}
	}
	return out
}

func workflowListIdentity(t *testing.T, r list.ListResult) string {
	t.Helper()
	var id workflowIdentityModel
	if diags := r.Identity.Get(context.Background(), &id); diags.HasError() {
		t.Fatalf("identity: %v", diags)
	}
	return id.Identifier.ValueString()
}

func (h *workflowHarness) seedWorkflows(items map[string]map[string]any) {
	h.fake.mu.Lock()
	defer h.fake.mu.Unlock()
	h.fake.items = items
}

func TestWorkflowListResource_listsIdentityAndDisplayName(t *testing.T) {
	h := newWorkflowHarness(t)
	h.seedWorkflows(map[string]map[string]any{
		"alpha": {"identifier": "alpha", "title": "Alpha", "nodes": []any{}, "connections": []any{}},
		"beta":  {"identifier": "beta", "nodes": []any{}, "connections": []any{}},
	})
	results := h.runList(false, 0, 0)
	if len(results) != 2 {
		t.Fatalf("results = %d", len(results))
	}
	names := map[string]string{}
	for _, r := range results {
		if r.Diagnostics.HasError() {
			t.Fatal(r.Diagnostics)
		}
		names[workflowListIdentity(t, r)] = r.DisplayName
		if !r.Resource.Raw.IsNull() {
			t.Error("the resource must not be set without include_resource")
		}
	}
	if names["alpha"] != "Alpha" || names["beta"] != "beta" {
		t.Fatalf("display names: %v", names)
	}
	if h.fake.count(http.MethodGet) != 1 {
		t.Fatalf("one unpaginated list request and no GET per item, got %d requests", h.fake.count(http.MethodGet))
	}
}

func TestWorkflowListResource_includeResourceReadsEachWorkflow(t *testing.T) {
	h := newWorkflowHarness(t)
	h.mustCreate(h.planFromTree(workflowResourceTree()))
	results := h.runList(true, 0, 0)
	if len(results) != 1 || results[0].Diagnostics.HasError() {
		t.Fatalf("results: %+v", results)
	}
	var m workflowResourceModel
	if diags := results[0].Resource.Get(h.ctx, &m); diags.HasError() {
		t.Fatal(diags)
	}
	if m.Identifier.ValueString() != "wf-test" || m.Title.ValueString() != "Original" || m.Node.Elements()[0] == nil || len(m.Node.Elements()) != 2 {
		t.Fatalf("resource: %+v", m)
	}
	if !strings.HasPrefix(m.WorkflowVersionIdentifier.ValueString(), "wfv_") {
		t.Errorf("computed attributes missing: %+v", m)
	}
}

func TestWorkflowListResource_skipsDeletedAndReportsUnsupported(t *testing.T) {
	h := newWorkflowHarness(t)
	h.seedWorkflows(map[string]map[string]any{
		"a-gone": {"identifier": "a-gone", "nodes": []any{}, "connections": []any{}},
		"b-odd":  {"identifier": "b-odd", "nodes": []any{map[string]any{"identifier": "d", "config": map[string]any{"type": "DECISION"}}}, "connections": []any{}},
		"c-fine": {"identifier": "c-fine", "nodes": []any{}, "connections": []any{}},
	})
	h.fake.override = func(method, p string) (int, string, bool) {
		if method == http.MethodGet && strings.HasSuffix(p, "/a-gone") {
			return 404, `{"ok":false}`, true
		}
		return 0, "", false
	}
	results := h.runList(true, 0, 0)
	seen := map[string]bool{}
	var failed int
	for _, r := range results {
		if r.Diagnostics.HasError() {
			failed++
			continue
		}
		seen[workflowListIdentity(t, r)] = true
	}
	if seen["a-gone"] || !seen["c-fine"] || failed != 1 {
		t.Fatalf("seen %v, failed %d, results %d", seen, failed, len(results))
	}
}

func TestWorkflowListResource_limitAndStop(t *testing.T) {
	h := newWorkflowHarness(t)
	h.seedWorkflows(map[string]map[string]any{
		"a": {"identifier": "a"}, "b": {"identifier": "b"}, "c": {"identifier": "c"},
	})
	if got := h.runList(false, 2, 0); len(got) != 2 {
		t.Errorf("limit 2 gave %d results", len(got))
	}
	if got := h.runList(false, 0, 1); len(got) != 1 {
		t.Errorf("stopping after the first gave %d results", len(got))
	}
}

func TestWorkflowListResource_emptyIdentifierIsAResultError(t *testing.T) {
	h := newWorkflowHarness(t)
	h.seedWorkflows(map[string]map[string]any{"x": {"identifier": ""}})
	got := h.runList(false, 0, 0)
	if len(got) != 1 || !got[0].Diagnostics.HasError() {
		t.Fatalf("results: %+v", got)
	}
}

func TestWorkflowListResource_listErrorIsAStreamError(t *testing.T) {
	h := newWorkflowHarness(t)
	h.fake.override = func(method, p string) (int, string, bool) {
		return 403, `{"ok":false,"message":"nope"}`, p == "/v1/workflows"
	}
	got := h.runList(false, 0, 0)
	if len(got) != 1 || !got[0].Diagnostics.HasError() {
		t.Fatalf("results: %+v", got)
	}
}

func TestWorkflowListResource_schemaAndMetadata(t *testing.T) {
	l := NewWorkflowListResource()
	var meta resource.MetadataResponse
	l.Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "port"}, &meta)
	var schema list.ListResourceSchemaResponse
	l.ListResourceConfigSchema(context.Background(), list.ListResourceSchemaRequest{}, &schema)
	if meta.TypeName != "port_workflow" || len(schema.Schema.Attributes) != 0 || !strings.HasPrefix(schema.Schema.MarkdownDescription, "Lists ") {
		t.Fatalf("metadata %q, schema %+v", meta.TypeName, schema.Schema)
	}
}
