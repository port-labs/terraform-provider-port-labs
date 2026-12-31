// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/list"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func actionDecodeAction(t testing.TB, doc map[string]any) *portclient.Action {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var action portclient.Action
	if err := json.Unmarshal(raw, &action); err != nil {
		t.Fatalf("decoding the action fixture: %v", err)
	}
	return &action
}

// actionNormalizeJSONStrings re-encodes every string that holds a JSON object or list, so values that mean the same
// compare equal whatever their key order or spacing.
func actionNormalizeJSONStrings(v any) any {
	switch t := v.(type) {
	case string:
		trimmed := strings.TrimSpace(t)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var doc any
			if json.Unmarshal([]byte(t), &doc) == nil {
				out, _ := json.Marshal(doc)
				return string(out)
			}
		}
		return t
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = actionNormalizeJSONStrings(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = actionNormalizeJSONStrings(item)
		}
		return out
	}
	return v
}

func actionValueGo(t testing.TB, v attr.Value) any {
	t.Helper()
	tf, err := v.ToTerraformValue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return actionNormalizeJSONStrings(actionGo(tf))
}

// actionValuesGo renders every attribute of flattened values as nested Go values.
func actionValuesGo(t testing.TB, v actionValues) map[string]any {
	t.Helper()
	return map[string]any{
		"identifier": actionValueGo(t, v.Identifier), "title": actionValueGo(t, v.Title), "icon": actionValueGo(t, v.Icon),
		"description": actionValueGo(t, v.Description), "trigger": actionValueGo(t, v.Trigger),
		"invocation_method": actionValueGo(t, v.InvocationMethod), "required_approval": actionValueGo(t, v.RequiredApproval),
		"approval_notification": actionValueGo(t, v.ApprovalNotification), "publish": actionValueGo(t, v.Publish),
		"allow_anyone_to_view_runs": actionValueGo(t, v.AllowAnyoneToViewRuns), "created_at": actionValueGo(t, v.CreatedAt),
		"created_by": actionValueGo(t, v.CreatedBy), "updated_at": actionValueGo(t, v.UpdatedAt), "updated_by": actionValueGo(t, v.UpdatedBy),
	}
}

func actionJSONEqual(t testing.TB, label string, got map[string]any, wantJSON string) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var gotDoc any
	_ = json.Unmarshal(raw, &gotDoc)
	var wantDoc any
	if err := json.Unmarshal([]byte(wantJSON), &wantDoc); err != nil {
		t.Fatalf("%s: expected body is not JSON: %v", label, err)
	}
	if !reflect.DeepEqual(gotDoc, wantDoc) {
		g, _ := json.MarshalIndent(gotDoc, "", " ")
		w, _ := json.MarshalIndent(wantDoc, "", " ")
		t.Errorf("%s:\n got: %s\nwant: %s", label, g, w)
	}
}

// TestActionExpandBody: the exact request body for every variant. Key sets are equal, not subsets.
func TestActionExpandBody(t *testing.T) {
	t.Parallel()
	for _, fx := range actionFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()
			body, incomplete := expandAction(actionConfigValues(t, fx.config))
			if incomplete {
				t.Fatal("expand reported an incomplete body for a fully known configuration")
			}
			actionJSONEqual(t, fx.name, body, fx.body)
			for _, forbidden := range []string{"id", "createdAt", "createdBy", "updatedAt", "updatedBy", "timeouts", "permissions"} {
				if _, ok := body[forbidden]; ok {
					t.Errorf("body has %q, which Terraform must never send", forbidden)
				}
			}
		})
	}
}

func TestActionExpandOmitsNullAndUnknown(t *testing.T) {
	t.Parallel()
	base := map[string]any{
		"identifier":        "example-minimal",
		"trigger":           map[string]any{"self_service": map[string]any{"operation": "CREATE", "user_inputs": map[string]any{"properties": map[string]any{}}}},
		"invocation_method": map[string]any{"kafka": map[string]any{}},
	}
	body, incomplete := expandAction(actionConfigValues(t, base))
	if incomplete {
		t.Fatal("minimal configuration reported incomplete")
	}
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	if len(keys) != 3 {
		t.Fatalf("minimal body keys = %v, want identifier, trigger and invocationMethod only (null means omitted)", keys)
	}

	withUnknown := map[string]any{}
	for k, v := range base {
		withUnknown[k] = v
	}
	withUnknown["title"] = actionUnknownValue{}
	body, incomplete = expandAction(actionConfigValues(t, withUnknown))
	if !incomplete {
		t.Fatal("an unknown title did not mark the body incomplete")
	}
	if _, ok := body["title"]; ok {
		t.Fatal("an unknown title was sent")
	}

	invalidJSON := map[string]any{
		"identifier":        "example-minimal",
		"trigger":           base["trigger"],
		"invocation_method": map[string]any{"kafka": map[string]any{"payload": "{not json"}},
	}
	if _, incomplete := expandAction(actionConfigValues(t, invalidJSON)); !incomplete {
		t.Fatal("a payload that is not JSON did not mark the body incomplete")
	}
}

func TestActionExpandRequiredApprovalIsNeverAString(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		approval map[string]any
		want     any
	}{
		"true":  {map[string]any{"boolean": true}, true},
		"false": {map[string]any{"boolean": false}, false},
		"user":  {map[string]any{"user_s": map[string]any{"type": "ANY"}}, map[string]any{"type": "ANY"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := map[string]any{
				"identifier":        "example-approval",
				"trigger":           map[string]any{"self_service": map[string]any{"operation": "CREATE", "user_inputs": map[string]any{"properties": map[string]any{}}}},
				"invocation_method": map[string]any{"kafka": map[string]any{}},
				"required_approval": tc.approval,
			}
			body, _ := expandAction(actionConfigValues(t, cfg))
			if !reflect.DeepEqual(body["requiredApproval"], tc.want) {
				t.Fatalf("requiredApproval = %#v, want %#v", body["requiredApproval"], tc.want)
			}
		})
	}
}

// TestActionFlattenParity: the response of a create, of a get, of the import read, of the data source and of the list
// all flatten to the same values (plan V4, quality bar C6).
func TestActionFlattenParity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, fx := range actionFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()
			prior := actionConfigValues(t, fx.config)
			view := actionServerView(actionBody(t, fx.body), nil)
			id := view["identifier"].(string)

			fromCreate, err := flattenAction(actionDecodeAction(t, view), id, &prior)
			if err != nil {
				t.Fatalf("flatten create response: %v", err)
			}
			fromGet, err := flattenAction(actionDecodeAction(t, view), id, &fromCreate)
			if err != nil {
				t.Fatalf("flatten get response: %v", err)
			}
			if !reflect.DeepEqual(actionValuesGo(t, fromCreate), actionValuesGo(t, fromGet)) {
				t.Fatalf("create and get flatten differ:\ncreate=%v\nget=%v", actionValuesGo(t, fromCreate), actionValuesGo(t, fromGet))
			}
			fromImport, err := flattenAction(actionDecodeAction(t, view), id, nil)
			if err != nil {
				t.Fatalf("flatten with no prior: %v", err)
			}
			want := actionValuesGo(t, fromCreate)
			if !fx.keepsEmpty {
				actionExpectGo(t, "import flatten", actionValuesGo(t, fromImport), want)
			}

			// The data source and the list resource use the same flatten.
			var ds actionDataSourceModel
			ds.apply(fromImport)
			dsFlat, err := flattenAction(actionDecodeAction(t, view), "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !fx.keepsEmpty {
				actionExpectGo(t, "list flatten", actionValuesGo(t, dsFlat), want)
			}

			// What the user configured comes back as configured (no 'inconsistent result').
			got := actionValuesGo(t, fromCreate)
			wantConfig := actionValuesGo(t, prior)
			// The automation condition combinator is Optional+Computed: Port answers "and" when it is not
			// configured, so only a configured combinator is compared.
			actionClearUnconfiguredCombinator(got, wantConfig)
			for _, key := range []string{"identifier", "title", "icon", "description", "trigger", "invocation_method", "required_approval", "publish", "allow_anyone_to_view_runs"} {
				if wantConfig[key] != nil {
					actionExpectGo(t, "configured "+key, got[key], wantConfig[key])
				}
			}
			if got["created_at"] == nil || got["updated_at"] == nil {
				t.Errorf("timestamps are null: %v %v", got["created_at"], got["updated_at"])
			}

			// A list result with include_resource carries the same values.
			ls := actionListSchema()
			req := list.ListRequest{IncludeResource: true, ResourceSchema: actionResourceSchema(ctx), ResourceIdentitySchema: actionIdentitySchema()}
			_ = ls
			result := actionListResult(ctx, req, actionDecodeAction(t, view))
			if result.Diagnostics.HasError() {
				t.Fatalf("list result: %v", result.Diagnostics)
			}
			var listed actionResourceModel
			if diags := result.Resource.Get(ctx, &listed); diags.HasError() {
				t.Fatalf("list resource: %v", diags)
			}
			if !fx.keepsEmpty {
				actionExpectGo(t, "list resource", actionValuesGo(t, listed.values()), want)
			}
		})
	}
}

// actionClearUnconfiguredCombinator nulls the combinator in got when want does not configure one.
func actionClearUnconfiguredCombinator(got, want map[string]any) {
	condition := func(values map[string]any) map[string]any {
		trigger, _ := values["trigger"].(map[string]any)
		automation, _ := trigger["automation"].(map[string]any)
		c, _ := automation["condition"].(map[string]any)
		return c
	}
	if g, w := condition(got), condition(want); g != nil && w != nil && w["combinator"] == nil {
		g["combinator"] = nil
	}
}

func TestActionFlattenEquivalences(t *testing.T) {
	t.Parallel()
	cfg := map[string]any{
		"identifier": "example-equal",
		"trigger": map[string]any{"self_service": map[string]any{"operation": "CREATE", "user_inputs": map[string]any{
			"properties": map[string]any{"name": "{ \"type\" : \"string\" ,\n \"title\":\"Name\" }"},
		}}},
		"invocation_method": map[string]any{"webhook": map[string]any{
			"url": "https://example.com", "agent": "true", "synchronized": "{{ .inputs.sync }}",
			"body": "{ \"b\": 1, \"a\": [1, 2] }",
		}},
	}
	prior := actionConfigValues(t, cfg)
	view := map[string]any{
		"identifier": "example-equal",
		"trigger": map[string]any{"type": "self-service", "operation": "CREATE", "userInputs": map[string]any{
			"properties": map[string]any{"name": map[string]any{"title": "Name", "type": "string"}},
		}},
		"invocationMethod": map[string]any{"type": "WEBHOOK", "url": "https://example.com", "agent": true, "synchronized": "{{ .inputs.sync }}", "body": map[string]any{"a": []any{1, 2}, "b": 1}},
	}
	got, err := flattenAction(actionDecodeAction(t, view), "example-equal", &prior)
	if err != nil {
		t.Fatal(err)
	}
	// JSON that means the same keeps the string the user wrote, and true equals "true".
	if !got.Trigger.Equal(prior.Trigger) || !got.InvocationMethod.Equal(prior.InvocationMethod) {
		t.Fatalf("equivalent values did not keep the prior representation:\ntrigger %v\nwant    %v\nmethod  %v\nwant    %v", got.Trigger, prior.Trigger, got.InvocationMethod, prior.InvocationMethod)
	}

	// With no prior, a returned boolean is "true" and JSON is canonical.
	fresh, err := flattenAction(actionDecodeAction(t, view), "example-equal", nil)
	if err != nil {
		t.Fatal(err)
	}
	webhook := actionValueGo(t, fresh.InvocationMethod).(map[string]any)["webhook"].(map[string]any)
	if webhook["agent"] != "true" {
		t.Errorf("agent = %#v, want the string true", webhook["agent"])
	}
	if webhook["body"] != `{"a":[1,2],"b":1}` {
		t.Errorf("body = %#v, want canonical JSON", webhook["body"])
	}
}

func TestActionFlattenFailsClosed(t *testing.T) {
	t.Parallel()
	good := func() map[string]any {
		return map[string]any{
			"identifier":       "example-x",
			"trigger":          map[string]any{"type": "self-service", "operation": "CREATE", "userInputs": map[string]any{"properties": map[string]any{}}},
			"invocationMethod": map[string]any{"type": "KAFKA"},
			"createdAt":        "2026-01-02T03:04:05.000Z",
		}
	}
	if _, err := flattenAction(actionDecodeAction(t, good()), "example-x", nil); err != nil {
		t.Fatalf("the good fixture failed: %v", err)
	}
	for name, mutate := range map[string]func(m map[string]any){
		"unknown trigger type":      func(m map[string]any) { m["trigger"].(map[string]any)["type"] = "cron" },
		"unknown invocation type":   func(m map[string]any) { m["invocationMethod"].(map[string]any)["type"] = "CARRIER_PIGEON" },
		"missing trigger":           func(m map[string]any) { delete(m, "trigger") },
		"missing invocation method": func(m map[string]any) { delete(m, "invocationMethod") },
		"different identifier":      func(m map[string]any) { m["identifier"] = "example-other" },
		"timestamp not RFC 3339":    func(m map[string]any) { m["createdAt"] = "yesterday" },
		"unknown notification type": func(m map[string]any) { m["approvalNotification"] = map[string]any{"type": "pager"} },
		"automation condition not JQ": func(m map[string]any) {
			m["trigger"] = map[string]any{"type": "automation", "event": map[string]any{"type": "ENTITY_CREATED", "blueprintIdentifier": "b"}, "condition": map[string]any{"type": "SEARCH", "expressions": []any{}}}
		},
		"unknown event type": func(m map[string]any) {
			m["trigger"] = map[string]any{"type": "automation", "event": map[string]any{"type": "SOMETHING"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := good()
			mutate(m)
			values, err := flattenAction(actionDecodeAction(t, m), "example-x", nil)
			if err == nil {
				t.Fatalf("flatten accepted %v and returned %v, want an error (never an empty state)", m, actionValuesGo(t, values))
			}
		})
	}
	if _, err := flattenAction(nil, "x", nil); err == nil {
		t.Error("flatten of no action returned no error")
	}
}

func TestActionFlattenEmptyValuesAreNull(t *testing.T) {
	t.Parallel()
	view := map[string]any{
		"identifier":       "example-empty",
		"title":            "",
		"trigger":          map[string]any{"type": "self-service", "operation": "CREATE", "userInputs": map[string]any{"properties": map[string]any{}, "required": []any{}, "titles": map[string]any{}, "order": []any{}}},
		"invocationMethod": map[string]any{"type": "WEBHOOK", "url": "https://example.com", "headers": map[string]any{}, "body": nil},
	}
	got, err := flattenAction(actionDecodeAction(t, view), "example-empty", nil)
	if err != nil {
		t.Fatal(err)
	}
	values := actionValuesGo(t, got)
	if values["title"] != nil {
		t.Errorf("title = %#v, want null for an empty string", values["title"])
	}
	ui := values["trigger"].(map[string]any)["self_service"].(map[string]any)["user_inputs"].(map[string]any)
	for _, key := range []string{"required", "titles", "order"} {
		if ui[key] != nil {
			t.Errorf("user_inputs.%s = %#v, want null for an empty server value", key, ui[key])
		}
	}
	webhook := values["invocation_method"].(map[string]any)["webhook"].(map[string]any)
	if webhook["headers"] != nil || webhook["body"] != nil {
		t.Errorf("headers = %#v, body = %#v, want null", webhook["headers"], webhook["body"])
	}
}

// TestActionFlattenRequiredEmptyMap: user_inputs.properties is Required, so an empty or missing properties map is
// the empty map with or without a prior value, never null.
func TestActionFlattenRequiredEmptyMap(t *testing.T) {
	t.Parallel()
	for name, inputs := range map[string]map[string]any{
		"empty":   {"properties": map[string]any{}},
		"missing": {},
	} {
		t.Run(name, func(t *testing.T) {
			view := map[string]any{
				"identifier":       "example-no-inputs",
				"trigger":          map[string]any{"type": "self-service", "operation": "DELETE", "blueprintIdentifier": "example-blueprint", "userInputs": inputs},
				"invocationMethod": map[string]any{"type": "KAFKA"},
			}
			got, err := flattenAction(actionDecodeAction(t, view), "example-no-inputs", nil)
			if err != nil {
				t.Fatal(err)
			}
			ui := actionValuesGo(t, got)["trigger"].(map[string]any)["self_service"].(map[string]any)["user_inputs"].(map[string]any)
			props, ok := ui["properties"].(map[string]any)
			if !ok || len(props) != 0 {
				t.Errorf("user_inputs.properties = %#v, want the empty map", ui["properties"])
			}
		})
	}
}

// ---- data source

type actionAttrNode struct {
	computed, required, optional bool
	typ                          attr.Type
	children                     map[string]actionAttrNode
}

func actionResourceNode(a rschema.Attribute) actionAttrNode {
	n := actionAttrNode{computed: a.IsComputed(), required: a.IsRequired(), optional: a.IsOptional(), typ: a.GetType()}
	switch t := a.(type) {
	case rschema.SingleNestedAttribute:
		n.children = actionResourceNodes(t.Attributes)
	case rschema.ListNestedAttribute:
		n.children = actionResourceNodes(t.NestedObject.Attributes)
	case rschema.MapNestedAttribute:
		n.children = actionResourceNodes(t.NestedObject.Attributes)
	}
	return n
}

func actionResourceNodes(m map[string]rschema.Attribute) map[string]actionAttrNode {
	out := map[string]actionAttrNode{}
	for k, v := range m {
		out[k] = actionResourceNode(v)
	}
	return out
}

func actionDataSourceNode(a dschema.Attribute) actionAttrNode {
	n := actionAttrNode{computed: a.IsComputed(), required: a.IsRequired(), optional: a.IsOptional(), typ: a.GetType()}
	switch t := a.(type) {
	case dschema.SingleNestedAttribute:
		n.children = actionDataSourceNodes(t.Attributes)
	case dschema.ListNestedAttribute:
		n.children = actionDataSourceNodes(t.NestedObject.Attributes)
	case dschema.MapNestedAttribute:
		n.children = actionDataSourceNodes(t.NestedObject.Attributes)
	}
	return n
}

func actionDataSourceNodes(m map[string]dschema.Attribute) map[string]actionAttrNode {
	out := map[string]actionAttrNode{}
	for k, v := range m {
		out[k] = actionDataSourceNode(v)
	}
	return out
}

// TestActionDataSourceSchemaParity: every resource attribute except timeouts exists in the data source with the same
// type, Computed everywhere except the Required identifier.
func TestActionDataSourceSchemaParity(t *testing.T) {
	t.Parallel()
	res := actionResourceNodes(actionResourceSchema(context.Background()).Attributes)
	ds := actionDataSourceNodes(actionDataSourceSchema().Attributes)
	var compare func(path string, r, d map[string]actionAttrNode, top bool)
	compare = func(path string, r, d map[string]actionAttrNode, top bool) {
		for name, rn := range r {
			if top && name == "timeouts" {
				continue
			}
			dn, ok := d[name]
			if !ok {
				t.Errorf("%s%s is missing in the data source", path, name)
				continue
			}
			if !rn.typ.Equal(dn.typ) {
				t.Errorf("%s%s: type %s in the resource, %s in the data source", path, name, rn.typ, dn.typ)
			}
			if !dn.computed && (!top || name != "identifier") {
				t.Errorf("%s%s: data source attribute is not Computed", path, name)
			}
			if top && name == "identifier" && !dn.required {
				t.Errorf("identifier must be Required in the data source")
			}
			compare(path+name+".", rn.children, dn.children, false)
		}
		for name := range d {
			if _, ok := r[name]; !ok {
				t.Errorf("%s%s exists only in the data source", path, name)
			}
		}
	}
	compare("", res, ds, true)
	if _, ok := ds["timeouts"]; ok {
		t.Error("the data source has timeouts")
	}
}

func TestActionDataSourceRead(t *testing.T) {
	cases := map[string]struct {
		before  func(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool
		wantErr string
	}{
		"not found": {wantErr: "No action with identifier"},
		"different identifier": {
			before: func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
				actionWriteJSON(w, 200, map[string]any{"ok": true, "action": actionServerView(map[string]any{
					"identifier": "example-other", "trigger": map[string]any{"type": "self-service", "operation": "CREATE", "userInputs": map[string]any{"properties": map[string]any{}}},
					"invocationMethod": map[string]any{"type": "KAFKA"},
				}, nil)})
				return true
			},
			wantErr: "returned action",
		},
		"unrecognized envelope": {
			before: func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
				actionWriteJSON(w, 200, map[string]any{"data": map[string]any{"identifier": "example-missing"}})
				return true
			},
			wantErr: "empty or not recognized",
		},
		"server error": {
			before: func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
				actionWriteError(w, 403, "forbidden", "missing scope read:actions")
				return true
			},
			wantErr: "missing scope read:actions",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newActionFakePort()
			fake.before = tc.before
			h := newActionHarness(t, fake)
			cfg := actionTF(h.dataSource, map[string]any{"identifier": "example-missing"})
			resp, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: "port_action", Config: h.dynamic(h.dataSource, cfg)})
			if err != nil {
				t.Fatal(err)
			}
			errs := actionErrorDiags(resp.Diagnostics)
			if len(errs) == 0 || !strings.Contains(actionDiagText(errs), tc.wantErr) {
				t.Fatalf("diagnostics = %q, want an error containing %q", actionDiagText(resp.Diagnostics), tc.wantErr)
			}
		})
	}
}

func TestActionDataSourceReadsFlattenedValues(t *testing.T) {
	fake := newActionFakePort()
	fx := actionFixtures()[1]
	fake.put(actionBody(t, fx.body))
	h := newActionHarness(t, fake)
	cfg := actionTF(h.dataSource, map[string]any{"identifier": "example-day2"})
	resp, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: "port_action", Config: h.dynamic(h.dataSource, cfg)})
	if err != nil {
		t.Fatal(err)
	}
	actionNoErrors(t, "ReadDataSource", resp.Diagnostics)
	state := h.attrs(h.dataSource, resp.State)
	if got := actionGo(state["title"]); got != "Example day-2" {
		t.Errorf("title = %#v", got)
	}
	if got := actionGo(state["publish"]); got != false {
		t.Errorf("publish = %#v, want false", got)
	}
	trigger := actionGo(state["trigger"]).(map[string]any)
	if trigger["automation"] != nil || trigger["self_service"] == nil {
		t.Errorf("trigger = %#v, want only self_service", trigger)
	}
	for _, request := range fake.all() {
		if request.Method != http.MethodGet {
			t.Errorf("data source sent %s %s, want only GET", request.Method, request.Path)
		}
	}
}

var _ = types.StringNull
var _ = tftypes.String
