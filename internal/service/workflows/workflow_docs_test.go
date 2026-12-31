// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func workflowReadDoc(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// TestWorkflowDocsContent checks the generated pages carry the facts a user needs before applying (DOC-15, V-A14).
func TestWorkflowDocsContent(t *testing.T) {
	resourcePage := workflowReadDoc(t, "docs/resources/workflow.md")
	for _, want := range []string{
		"# Resource: port_workflow",
		"Manages a Port workflow",
		"## Import",
		"creates a workflow version",
		"Terraform owns the whole workflow",
		"overwritten on the next apply",
		"`CURSOR_AGENT`, `DECISION` or `RESOLVED_EVENT_TRIGGER`",
		"{{ .secrets.<name> }}",
		"1.12",
		"1.14",
		"nodes are ordered by `identifier`",
		"applying it sends no request and creates no workflow version",
		"When the current version of the workflow was created",
		"User or machine that created the current version",
	} {
		if !strings.Contains(resourcePage, want) {
			t.Errorf("docs/resources/workflow.md does not contain %q", want)
		}
	}

	dataPage := workflowReadDoc(t, "docs/data-sources/workflow.md")
	for _, want := range []string{"# Data Source: port_workflow", "Provides details about a Port workflow", "`CURSOR_AGENT`", "Nodes are ordered by `identifier`", "When the current version of the workflow was created"} {
		if !strings.Contains(dataPage, want) {
			t.Errorf("docs/data-sources/workflow.md does not contain %q", want)
		}
	}

	listPage := workflowReadDoc(t, "docs/list-resources/workflow.md")
	for _, want := range []string{"# List Resource: port_workflow", "Lists Port workflows", "Terraform v1.14.0 or later"} {
		if !strings.Contains(listPage, want) {
			t.Errorf("docs/list-resources/workflow.md does not contain %q", want)
		}
	}
}
