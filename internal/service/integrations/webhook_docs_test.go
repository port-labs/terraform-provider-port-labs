// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"os"
	"strings"
	"testing"
)

// TestWebhookDocsContent checks the generated pages (tfplugindocs output) for the content the PRD requires.
func TestWebhookDocsContent(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(b)
	}

	resourcePage := read("../../../docs/resources/webhook.md")
	for _, want := range []string{"## Import", "secret_wo_version", "moderator", "`true`", "1.12", "# Resource: port_webhook"} {
		if !strings.Contains(resourcePage, want) {
			t.Errorf("resource page lacks %q", want)
		}
	}
	if strings.Contains(resourcePage, "also re-sent") || strings.Contains(resourcePage, "sends it again") {
		t.Errorf("resource page keeps the rev 1 wording that re-sends the secret")
	}
	paragraphOK := false
	for _, paragraph := range strings.Split(resourcePage, "\n\n") {
		if strings.Contains(paragraph, "requires a new") && strings.Contains(paragraph, "secret_wo_version") {
			paragraphOK = true
		}
	}
	if !paragraphOK {
		t.Errorf("resource page lacks a paragraph with \"requires a new\" and secret_wo_version")
	}
	if !strings.Contains(resourcePage, "\nManages a Port webhook") {
		t.Errorf("resource page does not open with \"Manages\"")
	}

	dataPage := read("../../../docs/data-sources/webhook.md")
	if !strings.Contains(dataPage, "\nProvides details about a Port webhook") {
		t.Errorf("data source page does not open with \"Provides details about\"")
	}
	if strings.Contains(dataPage, "secret_wo") {
		t.Errorf("data source page documents a secret attribute")
	}
}

// TestWebhookQueryObjectLiteralsAreJq guards the TestAccPortWebhook_update failure: Port compiles every string inside a
// relation query object as jq, so a bare `and` or `$identifier` is rejected with HTTP 422. The documented example, the
// generated page and the acceptance fixture must all quote their literals.
func TestWebhookQueryObjectLiteralsAreJq(t *testing.T) {
	for _, path := range []string{
		"../../../examples/resources/port_webhook/resource-with-delete-mapping.tf",
		"../../../docs/resources/webhook.md",
		"port_webhook_acc_test.go",
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		page := string(b)
		if !strings.Contains(page, `combinator = "\"and\""`) {
			t.Errorf("%s lacks a query object with a jq-quoted combinator", path)
		}
		for _, bare := range []string{`combinator = "and"`, `property = "$identifier"`, `operator = "="`} {
			if strings.Contains(page, bare) {
				t.Errorf("%s has the bare jq-invalid literal %s", path, bare)
			}
		}
	}
	for _, text := range []string{webhookEntityRelationsDescription, webhookEntityTeamDescription, webhookEntityIdentifierDescription} {
		if !strings.Contains(text, "jq expression, so write a literal in quotes") {
			t.Errorf("description does not say that query object strings are jq: %s", text)
		}
	}
}
