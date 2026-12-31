// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// workflowRootSpec is the field table of the top-level attributes and blocks the generic engine converts.
var workflowRootSpec = workflowRootFields()

func workflowSpecField(name string) workflowField {
	return *workflowFind(workflowRootSpec, name)
}

// workflowModelTree is the configuration tree of the converted top-level attributes of a model (nil model: all null).
func workflowModelTree(m *workflowResourceModel) map[string]any {
	if m == nil {
		return nil
	}
	return map[string]any{
		"title":       workflowValueToTree(m.Title),
		"icon":        workflowValueToTree(m.Icon),
		"description": workflowValueToTree(m.Description),
		"category":    workflowValueToTree(m.Category),
		"node":        workflowValueToTree(m.Node),
		"connections": workflowValueToTree(m.Connections),
	}
}

// workflowExpand builds the request body from the model. A create sends only what is set; an update sends the
// complete object, with the nullable top-level strings as explicit null when unset (a PUT replaces the whole object).
func workflowExpand(m *workflowResourceModel, update bool) (map[string]any, error) {
	body := map[string]any{"identifier": m.Identifier.ValueString()}
	tree := workflowModelTree(m)
	for _, name := range []string{"title", "icon", "description", "category"} {
		switch v := tree[name].(type) {
		case nil:
			if update {
				body[name] = nil
			}
		case string:
			body[name] = v
		default:
			return nil, fmt.Errorf("%s is not known yet", name)
		}
	}
	if !m.AllowAnyoneToViewRuns.IsNull() && !m.AllowAnyoneToViewRuns.IsUnknown() {
		body["allowAnyoneToViewRuns"] = m.AllowAnyoneToViewRuns.ValueBool()
	}
	for _, name := range []string{"node", "connections"} {
		f := workflowSpecField(name)
		if _, unknown := tree[name].(workflowUnknown); unknown {
			return nil, fmt.Errorf("%s is not known yet", name)
		}
		api, err := workflowToAPIValue(f, tree[name])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if api == nil {
			api = []any{}
		}
		body[f.apiKey()] = api
	}
	return body, nil
}

// workflowCanonicalBody copies a request body with its nodes sorted by identifier and its connections by source,
// target, outlet and fallback: Port treats the order of both lists as non-semantic, so a body that differs
// only in that order is the same workflow. Everything inside a node or connection keeps its order.
func workflowCanonicalBody(body map[string]any) map[string]any {
	out := make(map[string]any, len(body))
	for k, v := range body {
		out[k] = v
	}
	if nodes, ok := body["nodes"].([]any); ok {
		sorted := append([]any(nil), nodes...)
		workflowSortCanonical(sorted, []string{"identifier"})
		out["nodes"] = sorted
	}
	if conns, ok := body["connections"].([]any); ok {
		sorted := append([]any(nil), conns...)
		workflowSortCanonical(sorted, []string{"sourceIdentifier", "targetIdentifier", "sourceOutletIdentifier", "fallback"})
		out["connections"] = sorted
	}
	return out
}

// workflowBodiesEqual compares two request bodies as canonical bodies.
func workflowBodiesEqual(a, b map[string]any) bool {
	ja, errA := json.Marshal(workflowCanonicalBody(a))
	jb, errB := json.Marshal(workflowCanonicalBody(b))
	return errA == nil && errB == nil && string(ja) == string(jb)
}

// workflowFlatten is the one flatten of the resource: Create, Read, Update, Import, the data source and the list
// resource all call it (prior is the plan or state, nil for import, data source and list).
func workflowFlatten(wf *portclient.Workflow, prior *workflowResourceModel) (workflowResourceModel, error) {
	var out workflowResourceModel
	api := map[string]any{"identifier": wf.Identifier}
	for key, v := range map[string]*string{"title": wf.Title, "icon": wf.Icon, "description": wf.Description, "category": wf.Category} {
		if v != nil {
			api[key] = *v
		}
	}
	nodes := make([]any, len(wf.Nodes))
	for i, n := range wf.Nodes {
		nodes[i] = n
	}
	conns := make([]any, len(wf.Connections))
	for i, c := range wf.Connections {
		conns[i] = c
	}
	api["nodes"] = nodes
	api["connections"] = conns

	fresh, err := workflowFromAPIObject(workflowRootSpec, api)
	if err != nil {
		var unsupported *workflowUnsupportedNodeError
		if errors.As(err, &unsupported) {
			return out, fmt.Errorf("port_workflow %q: %w", wf.Identifier, unsupported)
		}
		return out, fmt.Errorf("port_workflow %q: %w", wf.Identifier, err)
	}
	normalized := workflowNormalizeObject(workflowRootSpec, fresh, workflowModelTree(prior))

	out.Identifier = types.StringValue(wf.Identifier)
	for name, target := range map[string]*types.String{"title": &out.Title, "icon": &out.Icon, "description": &out.Description, "category": &out.Category} {
		if s, ok := normalized[name].(string); ok {
			*target = types.StringValue(s)
		} else {
			*target = types.StringNull()
		}
	}
	for name, target := range map[string]*types.List{"node": &out.Node, "connections": &out.Connections} {
		f := workflowSpecField(name)
		v, err := workflowTreeToValue(workflowAttrType(f), normalized[name])
		if err != nil {
			return out, fmt.Errorf("port_workflow %q: %s: %w", wf.Identifier, name, err)
		}
		*target = v.(types.List)
	}
	switch {
	case wf.AllowAnyoneToViewRuns != nil:
		out.AllowAnyoneToViewRuns = types.BoolValue(*wf.AllowAnyoneToViewRuns)
	case prior != nil && !prior.AllowAnyoneToViewRuns.IsUnknown():
		out.AllowAnyoneToViewRuns = prior.AllowAnyoneToViewRuns
	default:
		out.AllowAnyoneToViewRuns = types.BoolNull()
	}
	out.WorkflowVersionIdentifier = types.StringPointerValue(wf.WorkflowVersionIdentifier)
	out.CreatedAt = workflowTimestamp(wf.CreatedAt)
	out.CreatedBy = types.StringPointerValue(wf.CreatedBy)
	out.UpdatedAt = workflowTimestamp(wf.UpdatedAt)
	out.UpdatedBy = types.StringPointerValue(wf.UpdatedBy)
	return out, nil
}

func workflowTimestamp(s *string) timetypes.RFC3339 {
	if s == nil {
		return timetypes.NewRFC3339Null()
	}
	v, diags := timetypes.NewRFC3339Value(*s)
	if diags.HasError() {
		return timetypes.NewRFC3339Null()
	}
	return v
}
