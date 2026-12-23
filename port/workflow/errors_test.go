package workflow

import (
	"errors"
	"strings"
	"testing"
)

func TestFormatWorkflowAPIErrorSecretNodesNonAdmin(t *testing.T) {
	apiErr := errors.New("Only admins can add or change nodes that reference secrets (node: call)")
	got := formatWorkflowAPIError("create", apiErr)
	if got == apiErr.Error() {
		t.Fatal("expected augmented error message")
	}
	if !strings.Contains(got, secretNodesNonAdminAPIPrefix) {
		t.Fatalf("expected original API error in message, got %q", got)
	}
	if !strings.Contains(got, "machine") {
		t.Fatalf("expected credential hint in message, got %q", got)
	}
}

func TestFormatWorkflowAPIErrorPassthrough(t *testing.T) {
	apiErr := errors.New("workflow not found")
	if formatWorkflowAPIError("update", apiErr) != apiErr.Error() {
		t.Fatal("expected unrelated errors to pass through unchanged")
	}
}