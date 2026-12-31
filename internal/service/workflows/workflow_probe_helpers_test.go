// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"math/big"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// workflowTFValue converts a plain tree (nil, workflowUnknown, string, int64, float64, bool, []any, map[string]any)
// to the tftypes value of the given type. Missing object keys are null.
func workflowTFValue(typ tftypes.Type, tree any) tftypes.Value {
	if tree == nil {
		return tftypes.NewValue(typ, nil)
	}
	if _, unknown := tree.(workflowUnknown); unknown {
		return tftypes.NewValue(typ, tftypes.UnknownValue)
	}
	switch tt := typ.(type) {
	case tftypes.Object:
		in, _ := tree.(map[string]any)
		out := map[string]tftypes.Value{}
		for name, at := range tt.AttributeTypes {
			out[name] = workflowTFValue(at, in[name])
		}
		return tftypes.NewValue(typ, out)
	case tftypes.List:
		in, _ := tree.([]any)
		out := make([]tftypes.Value, len(in))
		for i, e := range in {
			out[i] = workflowTFValue(tt.ElementType, e)
		}
		return tftypes.NewValue(typ, out)
	case tftypes.Map:
		in, _ := tree.(map[string]any)
		out := map[string]tftypes.Value{}
		for k, e := range in {
			out[k] = workflowTFValue(tt.ElementType, e)
		}
		return tftypes.NewValue(typ, out)
	}
	switch {
	case typ.Is(tftypes.String):
		return tftypes.NewValue(typ, tree.(string))
	case typ.Is(tftypes.Bool):
		return tftypes.NewValue(typ, tree.(bool))
	case typ.Is(tftypes.Number):
		switch n := tree.(type) {
		case int64:
			return tftypes.NewValue(typ, new(big.Float).SetInt64(n))
		case int:
			return tftypes.NewValue(typ, new(big.Float).SetInt64(int64(n)))
		case float64:
			return tftypes.NewValue(typ, new(big.Float).SetFloat64(n))
		}
	}
	panic(fmt.Sprintf("workflowTFValue: unsupported %s for %T", typ, tree))
}

func workflowTestServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func workflowConfigValue(t *testing.T, tree map[string]any) (tftypes.Type, tftypes.Value) {
	t.Helper()
	typ := workflowResourceSchema().Type().TerraformType(context.Background())
	return typ, workflowTFValue(typ, tree)
}

func workflowPathString(p *tftypes.AttributePath) string {
	if p == nil {
		return ""
	}
	var sb strings.Builder
	for _, step := range p.Steps() {
		switch s := step.(type) {
		case tftypes.AttributeName:
			if sb.Len() > 0 {
				sb.WriteString(".")
			}
			sb.WriteString(string(s))
		case tftypes.ElementKeyInt:
			fmt.Fprintf(&sb, "[%d]", int64(s))
		case tftypes.ElementKeyString:
			fmt.Fprintf(&sb, "[%q]", string(s))
		}
	}
	return sb.String()
}

type workflowTestDiag struct{ path, summary, detail string }

func (d workflowTestDiag) String() string {
	return fmt.Sprintf("%s: %s: %s", d.path, d.summary, d.detail)
}

// workflowValidateTree runs ValidateResourceConfig of the real provider server on the tree and returns the errors.
func workflowValidateTree(t *testing.T, tree map[string]any) []workflowTestDiag {
	t.Helper()
	typ, val := workflowConfigValue(t, tree)
	dv, err := tfprotov6.NewDynamicValue(typ, val)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := workflowTestServer(t).ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "port_workflow", Config: &dv})
	if err != nil {
		t.Fatal(err)
	}
	var out []workflowTestDiag
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, workflowTestDiag{workflowPathString(d.Attribute), d.Summary, d.Detail})
		}
	}
	return out
}

// ---- tree builders

func workflowTestNode(id, typeName string, block map[string]any) map[string]any {
	return map[string]any{"identifier": id, typeName: block}
}

func workflowTestKafka(id string) map[string]any {
	return workflowTestNode(id, "kafka", map[string]any{"payload": `{"k":"v"}`})
}

func workflowTestTrigger(id string) map[string]any {
	return workflowTestNode(id, "workflow_trigger", map[string]any{})
}

func workflowTestConn(from, to string) map[string]any {
	return map[string]any{"source_identifier": from, "target_identifier": to}
}

// workflowTestTree is a valid workflow: a trigger connected to a kafka node.
func workflowTestTree() map[string]any {
	return map[string]any{
		"identifier":  "wf-test",
		"node":        []any{workflowTestTrigger("t"), workflowTestKafka("k")},
		"connections": []any{workflowTestConn("t", "k")},
	}
}

// workflowTestTreeWith replaces the nodes of the valid workflow (and connections when given).
func workflowTestTreeWith(nodes []any, conns ...any) map[string]any {
	tree := workflowTestTree()
	tree["node"] = nodes
	tree["connections"] = conns
	if conns == nil {
		tree["connections"] = []any{}
	}
	return tree
}
