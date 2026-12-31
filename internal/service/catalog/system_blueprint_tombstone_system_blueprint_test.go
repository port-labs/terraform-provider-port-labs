// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Tests for the port_system_blueprint tombstone: a schema-only placeholder whose every
// operation returns one error naming port_blueprint_extension. Shared helpers here are used by the review probe too.

const systemBlueprintTypeName = "port_system_blueprint"

// systemBlueprintGolden is every attribute of the 2.x resource (upstream f161e7e, port/system_blueprint/schema.go and
// port/blueprint/schema.go) as path|kind|flag, flag R required, O optional, C computed. It is written from that source,
// not from the implementation, so a dropped or retyped attribute fails SchemaParity.
var systemBlueprintGolden = []string{
	"id|string|C",
	"identifier|string|R",
	"properties|single|O",
	"properties.string_props|mapnested|O",
	"properties.string_props.default|string|O",
	"properties.string_props.format|string|O",
	"properties.string_props.date_format|string|O",
	"properties.string_props.min_length|int64|O",
	"properties.string_props.max_length|int64|O",
	"properties.string_props.pattern|string|O",
	"properties.string_props.spec|string|O",
	"properties.string_props.spec_authentication|single|O",
	"properties.string_props.spec_authentication.client_id|string|R",
	"properties.string_props.spec_authentication.token_url|string|R",
	"properties.string_props.spec_authentication.authorization_url|string|R",
	"properties.string_props.enum|list(string)|O",
	"properties.string_props.enum_colors|map(string)|O",
	"properties.string_props.title|string|O",
	"properties.string_props.icon|string|O",
	"properties.string_props.required|bool|O",
	"properties.string_props.description|string|O",
	"properties.number_props|mapnested|O",
	"properties.number_props.default|float64|O",
	"properties.number_props.maximum|float64|O",
	"properties.number_props.minimum|float64|O",
	"properties.number_props.enum|list(float64)|O",
	"properties.number_props.enum_colors|map(string)|O",
	"properties.number_props.title|string|O",
	"properties.number_props.icon|string|O",
	"properties.number_props.required|bool|O",
	"properties.number_props.description|string|O",
	"properties.boolean_props|mapnested|O",
	"properties.boolean_props.default|bool|O",
	"properties.boolean_props.title|string|O",
	"properties.boolean_props.icon|string|O",
	"properties.boolean_props.required|bool|O",
	"properties.boolean_props.description|string|O",
	"properties.array_props|mapnested|O",
	"properties.array_props.min_items|int64|O",
	"properties.array_props.max_items|int64|O",
	"properties.array_props.string_items|single|O",
	"properties.array_props.string_items.format|string|O",
	"properties.array_props.string_items.default|list(string)|O",
	"properties.array_props.string_items.pattern|string|O",
	"properties.array_props.string_items.enum|list(string)|O",
	"properties.array_props.string_items.enum_colors|map(string)|O",
	"properties.array_props.number_items|single|O",
	"properties.array_props.number_items.default|list(float64)|O",
	"properties.array_props.boolean_items|single|O",
	"properties.array_props.boolean_items.default|list(bool)|O",
	"properties.array_props.object_items|single|O",
	"properties.array_props.object_items.format|string|O",
	"properties.array_props.object_items.default|list(string)|O",
	"properties.array_props.title|string|O",
	"properties.array_props.icon|string|O",
	"properties.array_props.required|bool|O",
	"properties.array_props.description|string|O",
	"properties.object_props|mapnested|O",
	"properties.object_props.spec|string|O",
	"properties.object_props.format|string|O",
	"properties.object_props.default|string|O",
	"properties.object_props.title|string|O",
	"properties.object_props.icon|string|O",
	"properties.object_props.required|bool|O",
	"properties.object_props.description|string|O",
	"relations|mapnested|O",
	"relations.title|string|O",
	"relations.description|string|O",
	"relations.target|string|R",
	"relations.many|bool|O",
	"relations.required|bool|O",
	"mirror_properties|mapnested|O",
	"mirror_properties.path|string|R",
	"mirror_properties.title|string|O",
	"calculation_properties|mapnested|O",
	"calculation_properties.calculation|string|R",
	"calculation_properties.type|string|R",
	"calculation_properties.title|string|O",
	"calculation_properties.description|string|O",
	"calculation_properties.icon|string|O",
	"calculation_properties.format|string|O",
	"calculation_properties.date_format|string|O",
	"calculation_properties.colorized|bool|O",
	"calculation_properties.colors|map(string)|O",
	"calculation_properties.spec|string|O",
	"calculation_properties.spec_authentication|single|O",
	"calculation_properties.spec_authentication.client_id|string|R",
	"calculation_properties.spec_authentication.token_url|string|R",
	"calculation_properties.spec_authentication.authorization_url|string|R",
	"calculation_properties.items|single|O",
	"calculation_properties.items.type|string|O",
	"calculation_properties.items.format|string|O",
	"include_in_global_search|bool|O",
}

// systemBlueprintFullConfig sets every attribute of the 2.x schema at least once.
func systemBlueprintFullConfig() map[string]any {
	meta := func(m map[string]any) map[string]any {
		m["title"], m["icon"], m["required"], m["description"] = "T", "Icon", true, "D"
		return m
	}
	auth := map[string]any{"client_id": "c", "token_url": "https://t", "authorization_url": "https://a"}
	return map[string]any{
		"identifier": "_user",
		"properties": map[string]any{
			"string_props": map[string]any{"s": meta(map[string]any{
				"default": "x", "format": "url", "date_format": "24-hour", "min_length": 1, "max_length": 5, "pattern": "^a", "spec": "open-api",
				"spec_authentication": auth, "enum": []any{"a", "b"}, "enum_colors": map[string]any{"a": "red"},
			})},
			"number_props": map[string]any{"n": meta(map[string]any{
				"default": 1.5, "maximum": 9.0, "minimum": 1.0, "enum": []any{1.0, 2.0}, "enum_colors": map[string]any{"1": "blue"},
			})},
			"boolean_props": map[string]any{"b": meta(map[string]any{"default": true})},
			"array_props": map[string]any{"a": meta(map[string]any{
				"min_items": 1, "max_items": 3,
				"string_items":  map[string]any{"format": "url", "default": []any{"x"}, "pattern": "^a", "enum": []any{"x"}, "enum_colors": map[string]any{"x": "red"}},
				"number_items":  map[string]any{"default": []any{1.0}},
				"boolean_items": map[string]any{"default": []any{true}},
				"object_items":  map[string]any{"format": "yaml", "default": []any{"{}"}},
			})},
			"object_props": map[string]any{"o": meta(map[string]any{"spec": "async-api", "format": "yaml", "default": "{}"})},
		},
		"relations": map[string]any{"r": map[string]any{
			"title": "R", "description": "D", "target": "team", "many": true, "required": true,
		}},
		"mirror_properties": map[string]any{"m": map[string]any{"path": "r.name", "title": "M"}},
		"calculation_properties": map[string]any{"c": map[string]any{
			"calculation": ".x", "type": "string", "title": "C", "description": "D", "icon": "Icon", "format": "url", "date_format": "24-hour",
			"colorized": true, "colors": map[string]any{"a": "red"}, "spec": "embedded-url", "spec_authentication": auth,
			"items": map[string]any{"type": "string", "format": "url"},
		}},
		"include_in_global_search": true,
	}
}

// tombstoneValue builds a value of the schema type from plain Go values; absent attributes are null.
func tombstoneValue(t *testing.T, typ tftypes.Type, v any) tftypes.Value {
	t.Helper()
	if v == nil {
		return tftypes.NewValue(typ, nil)
	}
	switch tt := typ.(type) {
	case tftypes.Object:
		m := v.(map[string]any)
		for k := range m {
			if _, ok := tt.AttributeTypes[k]; !ok {
				t.Fatalf("config sets %q, which is not an attribute", k)
			}
		}
		vals := map[string]tftypes.Value{}
		for k, at := range tt.AttributeTypes {
			vals[k] = tombstoneValue(t, at, m[k])
		}
		return tftypes.NewValue(typ, vals)
	case tftypes.Map:
		vals := map[string]tftypes.Value{}
		for k, e := range v.(map[string]any) {
			vals[k] = tombstoneValue(t, tt.ElementType, e)
		}
		return tftypes.NewValue(typ, vals)
	case tftypes.List:
		var vals []tftypes.Value
		for _, e := range v.([]any) {
			vals = append(vals, tombstoneValue(t, tt.ElementType, e))
		}
		return tftypes.NewValue(typ, vals)
	default:
		return tftypes.NewValue(typ, v)
	}
}

func systemBlueprintType(t *testing.T) tftypes.Type {
	t.Helper()
	s := systemBlueprintTombstoneSchema()
	return s.Type().TerraformType(context.Background())
}

func systemBlueprintDynamic(t *testing.T, cfg map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	typ := systemBlueprintType(t)
	var raw any
	if cfg != nil {
		raw = cfg
	}
	dv, err := tfprotov6.NewDynamicValue(typ, tombstoneValue(t, typ, raw))
	if err != nil {
		t.Fatalf("dynamic value: %v", err)
	}
	return &dv
}

func systemBlueprintErrors(diags []*tfprotov6.Diagnostic) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d)
		}
	}
	return out
}

// requireTombstoneError fails unless diags hold exactly one error with the D6 summary, naming the replacement and the fragment.
func requireTombstoneError(t *testing.T, what string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	errs := systemBlueprintErrors(diags)
	if len(diags) != 1 || len(errs) != 1 {
		t.Fatalf("%s: want exactly one error diagnostic, got %d (%d errors)", what, len(diags), len(errs))
	}
	if errs[0].Summary != systemBlueprintTombstoneSummary {
		t.Errorf("%s: summary %q, want %q", what, errs[0].Summary, systemBlueprintTombstoneSummary)
	}
	for _, want := range []string{"port_blueprint_extension", "guides/3.0-upgrade"} {
		if !strings.Contains(errs[0].Detail, want) {
			t.Errorf("%s: detail does not name %q: %s", what, want, errs[0].Detail)
		}
	}
	if errs[0].Attribute != nil {
		t.Errorf("%s: the error must not point at an attribute, got %v", what, errs[0].Attribute)
	}
}

func newSystemBlueprintServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	return server
}

// countingPortServer listens on a local port and counts every connection attempt, so a request, an authentication
// call or even a TLS handshake is counted. The provider requires an HTTPS base URL, hence the raw listener.
func countingPortServer(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var n atomic.Int64
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			_ = c.Close()
		}
	}()
	t.Cleanup(func() { _ = l.Close() })
	return "https://" + l.Addr().String(), &n
}

// configureSystemBlueprintProvider configures the provider with dummy credentials pointed at base. Ambient credentials
// are cleared first (unit-ambient, FM-20).
func configureSystemBlueprintProvider(t *testing.T, server tfprotov6.ProviderServer, base string) {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	t.Setenv("PORT_BASE_URL", "")
	typ := tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"client_id": tftypes.String, "client_secret": tftypes.String, "base_url": tftypes.String, "token": tftypes.String,
	}}
	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, map[string]tftypes.Value{
		"client_id": tftypes.NewValue(tftypes.String, "dummy-id"), "client_secret": tftypes.NewValue(tftypes.String, "dummy-secret"),
		"base_url": tftypes.NewValue(tftypes.String, base), "token": tftypes.NewValue(tftypes.String, nil),
	}))
	if err != nil {
		t.Fatalf("provider config: %v", err)
	}
	resp, err := server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{Config: &dv})
	if err != nil || len(systemBlueprintErrors(resp.Diagnostics)) > 0 {
		t.Fatalf("configure provider: %v %+v", err, resp.Diagnostics[0])
	}
}

func walkSystemBlueprintSchema(t *testing.T, prefix string, attrs map[string]schema.Attribute, out *[]string) {
	t.Helper()
	for name, a := range attrs {
		path := prefix + name
		kind := ""
		var nested map[string]schema.Attribute
		switch v := a.(type) {
		case schema.StringAttribute:
			kind = "string"
		case schema.BoolAttribute:
			kind = "bool"
		case schema.Int64Attribute:
			kind = "int64"
		case schema.Float64Attribute:
			kind = "float64"
		case schema.ListAttribute:
			kind = "list(" + tombstoneElem(v.ElementType) + ")"
		case schema.MapAttribute:
			kind = "map(" + tombstoneElem(v.ElementType) + ")"
		case schema.SingleNestedAttribute:
			kind, nested = "single", v.Attributes
		case schema.MapNestedAttribute:
			kind, nested = "mapnested", v.NestedObject.Attributes
		default:
			t.Fatalf("%s: unexpected attribute type %T", path, a)
		}
		flag := "O"
		switch {
		case a.IsRequired():
			flag = "R"
		case a.IsComputed():
			flag = "C"
		}
		*out = append(*out, path+"|"+kind+"|"+flag)

		// A tombstone carries no plan modifier, validator or default, and states its text once.
		rv := reflect.ValueOf(a)
		for _, f := range []string{"PlanModifiers", "Validators"} {
			if fv := rv.FieldByName(f); fv.IsValid() && fv.Len() != 0 {
				t.Errorf("%s: has %s", path, f)
			}
		}
		if fv := rv.FieldByName("Default"); fv.IsValid() && !fv.IsNil() {
			t.Errorf("%s: has a Default", path)
		}
		if a.GetDescription() == "" || a.GetDescription() != a.GetMarkdownDescription() {
			t.Errorf("%s: Description %q and MarkdownDescription %q must be equal and non-empty", path, a.GetDescription(), a.GetMarkdownDescription())
		}
		if nested != nil {
			walkSystemBlueprintSchema(t, path+".", nested, out)
		}
	}
}

func TestSystemBlueprintTombstone_SchemaParity(t *testing.T) {
	t.Parallel()
	s := systemBlueprintTombstoneSchema()
	if s.Version != 0 {
		t.Errorf("schema Version = %d, want 0 (2.x state is version 0)", s.Version)
	}
	var got []string
	walkSystemBlueprintSchema(t, "", s.Attributes, &got)
	want := append([]string(nil), systemBlueprintGolden...)
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		in := func(a, b []string) []string {
			set := map[string]bool{}
			for _, x := range b {
				set[x] = true
			}
			var d []string
			for _, x := range a {
				if !set[x] {
					d = append(d, x)
				}
			}
			return d
		}
		t.Errorf("schema differs from the 2.x tree:\n  missing: %v\n  unexpected: %v", in(want, got), in(got, want))
	}
	if s.MarkdownDescription == "" || !strings.HasPrefix(s.MarkdownDescription, "Removed in 3.0.0.") {
		t.Errorf("the schema description must open `Removed in 3.0.0.`, got %q", s.MarkdownDescription)
	}
}

func TestSystemBlueprintTombstone_AcceptsV2Config(t *testing.T) {
	t.Parallel()
	server := newSystemBlueprintServer(t)
	for name, cfg := range map[string]map[string]any{
		"full":    systemBlueprintFullConfig(),
		"minimal": {"identifier": "_user"},
	} {
		resp, err := server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
			TypeName: systemBlueprintTypeName, Config: systemBlueprintDynamic(t, cfg),
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if errs := systemBlueprintErrors(resp.Diagnostics); len(errs) > 0 {
			t.Errorf("%s config must validate, got %s: %s", name, errs[0].Summary, errs[0].Detail)
		}
	}
}

func TestSystemBlueprintTombstone_Registered(t *testing.T) {
	t.Parallel()
	if _, ok := framework.RegisteredResources[systemBlueprintTypeName]; !ok {
		t.Error("port_system_blueprint is not registered as a resource")
	}
	if _, ok := framework.RegisteredDataSources[systemBlueprintTypeName]; ok {
		t.Error("a data source port_system_blueprint must not exist: 2.x had none")
	}
	if _, ok := framework.RegisteredListResources[systemBlueprintTypeName]; ok {
		t.Error("a list resource port_system_blueprint must not exist (standards section 22 D3)")
	}
	resp, err := newSystemBlueprintServer(t).GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.ResourceSchemas[systemBlueprintTypeName]; !ok {
		t.Error("the provider schema does not list the resource")
	}
	if _, ok := resp.DataSourceSchemas[systemBlueprintTypeName]; ok {
		t.Error("the provider schema lists a data source port_system_blueprint")
	}
}

// Each operation, called directly with a populated request, adds one error and leaves state as it found it.
type tombstoneOpResult struct {
	diags diag.Diagnostics
	state tftypes.Value
}

func runSystemBlueprintOp(t *testing.T, op string) (tombstoneOpResult, tftypes.Value) {
	t.Helper()
	ctx := context.Background()
	r := NewSystemBlueprintTombstoneResource()
	s := systemBlueprintTombstoneSchema()
	typ := systemBlueprintType(t)
	populated := tombstoneValue(t, typ, systemBlueprintFullConfig())
	null := tftypes.NewValue(typ, nil)
	state := func(raw tftypes.Value) tfsdk.State { return tfsdk.State{Schema: s, Raw: raw} }
	plan := tfsdk.Plan{Schema: s, Raw: populated}
	switch op {
	case "Create":
		resp := &resource.CreateResponse{State: state(null)}
		r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
		return tombstoneOpResult{resp.Diagnostics, resp.State.Raw}, null
	case "Read":
		resp := &resource.ReadResponse{State: state(populated)}
		r.Read(ctx, resource.ReadRequest{State: state(populated)}, resp)
		return tombstoneOpResult{resp.Diagnostics, resp.State.Raw}, populated
	case "Update":
		resp := &resource.UpdateResponse{State: state(populated)}
		r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state(populated)}, resp)
		return tombstoneOpResult{resp.Diagnostics, resp.State.Raw}, populated
	case "Delete":
		resp := &resource.DeleteResponse{State: state(populated)}
		r.Delete(ctx, resource.DeleteRequest{State: state(populated)}, resp)
		return tombstoneOpResult{resp.Diagnostics, resp.State.Raw}, populated
	case "Import":
		resp := &resource.ImportStateResponse{State: state(null)}
		r.(resource.ResourceWithImportState).ImportState(ctx, resource.ImportStateRequest{ID: "_user"}, resp)
		return tombstoneOpResult{resp.Diagnostics, resp.State.Raw}, null
	}
	t.Fatalf("unknown operation %q", op)
	return tombstoneOpResult{}, tftypes.Value{}
}

func requireSystemBlueprintOpError(t *testing.T, op string) {
	t.Helper()
	got, want := runSystemBlueprintOp(t, op)
	if len(got.diags) != 1 || firstError(got.diags) != systemBlueprintTombstoneSummary {
		t.Fatalf("%s: want one error %q, got %d diagnostics, first summary %q", op, systemBlueprintTombstoneSummary, len(got.diags), firstError(got.diags))
	}
	for _, w := range []string{"port_blueprint_extension", "guides/3.0-upgrade"} {
		if !strings.Contains(detailOf(got.diags), w) {
			t.Errorf("%s: detail does not name %q", op, w)
		}
	}
	if !got.state.Equal(want) {
		t.Errorf("%s: state changed (a tombstone never writes or removes state)", op)
	}
}

func TestSystemBlueprintTombstone_CreateErrors(t *testing.T) {
	t.Parallel()
	requireSystemBlueprintOpError(t, "Create")
}
func TestSystemBlueprintTombstone_ReadErrors(t *testing.T) {
	t.Parallel()
	requireSystemBlueprintOpError(t, "Read")
}
func TestSystemBlueprintTombstone_UpdateErrors(t *testing.T) {
	t.Parallel()
	requireSystemBlueprintOpError(t, "Update")
}
func TestSystemBlueprintTombstone_DeleteErrors(t *testing.T) {
	t.Parallel()
	requireSystemBlueprintOpError(t, "Delete")
}
func TestSystemBlueprintTombstone_ImportErrors(t *testing.T) {
	t.Parallel()
	requireSystemBlueprintOpError(t, "Import")
}

// The same single error through the protocol server, which is how Terraform calls it.
func TestSystemBlueprintTombstone_ProtocolErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server := newSystemBlueprintServer(t)
	full, none := systemBlueprintDynamic(t, systemBlueprintFullConfig()), systemBlueprintDynamic(t, nil)

	create, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: systemBlueprintTypeName, PriorState: none, PlannedState: full, Config: full,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireTombstoneError(t, "Create", create.Diagnostics)

	update, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: systemBlueprintTypeName, PriorState: full, PlannedState: full, Config: full,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireTombstoneError(t, "Update", update.Diagnostics)

	del, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: systemBlueprintTypeName, PriorState: full, PlannedState: none, Config: none,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireTombstoneError(t, "Delete", del.Diagnostics)

	read, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{TypeName: systemBlueprintTypeName, CurrentState: full})
	if err != nil {
		t.Fatal(err)
	}
	requireTombstoneError(t, "Read", read.Diagnostics)

	imp, err := server.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{TypeName: systemBlueprintTypeName, ID: "_user"})
	if err != nil {
		t.Fatal(err)
	}
	requireTombstoneError(t, "Import", imp.Diagnostics)
}

// A 2.x state object decodes without error, and the first operation on it returns the pointer, not a decode error.
func TestSystemBlueprintTombstone_V2StateDecodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server := newSystemBlueprintServer(t)

	state := systemBlueprintFullConfig()
	state["id"] = "_user"
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	up, err := server.UpgradeResourceState(ctx, &tfprotov6.UpgradeResourceStateRequest{
		TypeName: systemBlueprintTypeName, Version: 0, RawState: &tfprotov6.RawState{JSON: raw},
	})
	if err != nil {
		t.Fatal(err)
	}
	if errs := systemBlueprintErrors(up.Diagnostics); len(errs) > 0 || up.UpgradedState == nil {
		t.Fatalf("2.x state must decode, got %v", up.Diagnostics)
	}
	read, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{TypeName: systemBlueprintTypeName, CurrentState: up.UpgradedState})
	if err != nil {
		t.Fatal(err)
	}
	requireTombstoneError(t, "Read of 2.x state", read.Diagnostics)
}

// No operation reaches Port: not a request, not even authentication.
func TestSystemBlueprintTombstone_MakesNoRequests(t *testing.T) {
	ctx := context.Background()
	base, requests := countingPortServer(t)
	server := newSystemBlueprintServer(t)
	configureSystemBlueprintProvider(t, server, base)
	full, none := systemBlueprintDynamic(t, systemBlueprintFullConfig()), systemBlueprintDynamic(t, nil)

	_, _ = server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{TypeName: systemBlueprintTypeName, PriorState: none, PlannedState: full, Config: full})
	_, _ = server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{TypeName: systemBlueprintTypeName, PriorState: full, PlannedState: full, Config: full})
	_, _ = server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{TypeName: systemBlueprintTypeName, PriorState: full, PlannedState: none, Config: none})
	_, _ = server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{TypeName: systemBlueprintTypeName, CurrentState: full})
	_, _ = server.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{TypeName: systemBlueprintTypeName, ID: "_user"})
	if n := requests.Load(); n != 0 {
		t.Errorf("the tombstone sent %d request(s) to Port; it must send none", n)
	}
}

// The tombstone file holds no client code: nothing in it can reach the API.
func TestSystemBlueprintTombstone_NoClientCode(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("system_blueprint_tombstone_system_blueprint.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"net/http", "http.Method", "portclient", "internal/client", "providermeta", "ProviderData", ") Configure("} {
		if strings.Contains(string(src), banned) {
			t.Errorf("the tombstone file contains %q", banned)
		}
	}
}

func tombstoneElem(e attr.Type) string {
	n := strings.ToLower(strings.TrimPrefix(e.TerraformType(context.Background()).String(), "tftypes."))
	if n == "number" {
		return "float64"
	}
	return n
}

func firstError(diags diag.Diagnostics) string {
	if e := diags.Errors(); len(e) > 0 {
		return e[0].Summary()
	}
	return ""
}

func detailOf(diags diag.Diagnostics) string {
	if e := diags.Errors(); len(e) > 0 {
		return e[0].Detail()
	}
	return ""
}
