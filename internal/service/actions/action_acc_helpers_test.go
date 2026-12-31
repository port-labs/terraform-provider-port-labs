// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	testAccActionResource   = "port_action.test"
	testAccActionDataSource = "data.port_action.test"
)

// testAccActionPreCheck fails, never skips, when the credentials are missing: an acceptance run that cannot reach Port
// must not report success. plugin-testing calls PreCheck only when TF_ACC is set.
func testAccActionPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("PORT_TOKEN") == "" && (os.Getenv("PORT_CLIENT_ID") == "" || os.Getenv("PORT_CLIENT_SECRET") == "") {
		t.Fatal("Port credentials are missing: set PORT_CLIENT_ID and PORT_CLIENT_SECRET, or PORT_TOKEN")
	}
}

func testAccActionName(prefix string) string {
	return strings.ToLower(acctest.RandomWithPrefix(prefix))
}

// testAccActionRetry runs call up to four times with a short pause; a conflict is final.
func testAccActionRetry(t *testing.T, what string, call func() error) {
	t.Helper()
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		if err = call(); err == nil || errors.Is(err, portclient.ErrConflict) {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func testAccActionWaitReadable(t *testing.T, get func() error, what string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := get()
		if err == nil {
			return
		}
		if !errors.Is(err, portclient.ErrNotFound) || time.Now().After(deadline) {
			t.Fatalf("waiting for %s to be readable: %v", what, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// testAccActionCreateBlueprint creates the fixture blueprint through the ticket's own client, never through
// port_blueprint, waits until Port can read it, and registers its removal at once. It has the
// properties the actions of these tests refer to: a string name and a timer ttl.
func testAccActionCreateBlueprint(t *testing.T, identifier string) {
	t.Helper()
	ctx := context.Background()
	c := portacctest.NewPortClient()
	body := map[string]any{
		"identifier": identifier,
		"title":      identifier,
		"schema": map[string]any{
			"properties": map[string]any{
				"name":   map[string]any{"type": "string", "title": "Name"},
				"ttl":    map[string]any{"type": "string", "format": "timer", "title": "TTL"},
				"status": map[string]any{"type": "string", "title": "Status"},
			},
			"required": []string{},
		},
	}
	testAccActionRetry(t, "creating blueprint "+identifier, func() error {
		_, err := c.Do(ctx, http.MethodPost, "/v1/blueprints", body)
		return err
	})
	t.Cleanup(func() {
		if _, err := c.Do(context.Background(), http.MethodDelete, "/v1/blueprints/"+url.PathEscape(identifier), nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("deleting blueprint %q: %v", identifier, err)
		}
	})
	testAccActionWaitReadable(t, func() error {
		_, err := c.Do(ctx, http.MethodGet, "/v1/blueprints/"+url.PathEscape(identifier), nil)
		return err
	}, "blueprint "+identifier)
}

// testAccActionBody is the request body of a self-service CREATE action with Kafka on the fixture blueprint.
func testAccActionBody(blueprint, identifier, title string) map[string]any {
	body := map[string]any{
		"identifier": identifier,
		"trigger": map[string]any{
			"type": "self-service", "operation": "CREATE", "blueprintIdentifier": blueprint,
			"userInputs": map[string]any{"properties": map[string]any{"name": map[string]any{"type": "string", "title": "Name"}}},
		},
		"invocationMethod": map[string]any{"type": "KAFKA"},
	}
	if title != "" {
		body["title"] = title
	}
	return body
}

// testAccActionCreateOutOfBand creates an action through the client for the list tests and the proofs, and removes it
// when the test ends.
func testAccActionCreateOutOfBand(t *testing.T, body map[string]any) {
	t.Helper()
	ctx := context.Background()
	c := portacctest.NewPortClient()
	identifier, _ := body["identifier"].(string)
	testAccActionRetry(t, "creating action "+identifier, func() error {
		_, err := c.CreateAction(ctx, body)
		return err
	})
	t.Cleanup(func() {
		if err := c.DeleteAction(context.Background(), identifier); err != nil {
			t.Errorf("deleting action %q: %v", identifier, err)
		}
	})
	testAccActionWaitReadable(t, func() error {
		_, err := c.GetAction(ctx, identifier)
		return err
	}, "action "+identifier)
}

// testAccActionCheckDestroy proves every port_action in state is gone, polling for the eventual 404. The
// fixtures have their own cleanup.
func testAccActionCheckDestroy(s *terraform.State) error {
	ctx := context.Background()
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_action" {
			continue
		}
		identifier := rs.Primary.Attributes["identifier"]
		deadline := time.Now().Add(30 * time.Second)
		for {
			_, err := c.GetAction(ctx, identifier)
			if errors.Is(err, portclient.ErrNotFound) {
				break
			}
			if err != nil {
				return fmt.Errorf("checking port_action %q: %w", identifier, err)
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("port_action %q still exists in Port after destroy", identifier)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	return nil
}

// ---- configurations

func testAccActionProviderOnly() string {
	return `provider "port" {}`
}

func testAccActionBasicConfig(blueprint, identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_action" "test" {
  identifier = %q

  trigger = {
    self_service = {
      operation            = "CREATE"
      blueprint_identifier = %q
      user_inputs = {
        properties = {
          name = jsonencode({
            type  = "string"
            title = "Name"
          })
        }
      }
    }
  }

  invocation_method = {
    kafka = {}
  }
}
`, identifier, blueprint)
}

// testAccActionFullConfig is the update test's configuration in three shapes: 1 sets everything, 2 changes every
// updatable value, 3 removes every optional that can be removed and turns notifications off.
func testAccActionFullConfig(blueprint, identifier string, shape int) string {
	switch shape {
	case 1:
		return fmt.Sprintf(`
provider "port" {}

resource "port_action" "test" {
  identifier  = %q
  title       = "Example action"
  icon        = "Terraform"
  description = "Created by an acceptance test."

  trigger = {
    self_service = {
      operation                  = "DAY-2"
      blueprint_identifier       = %q
      action_card_button_text    = "Open"
      execute_action_button_text = "Run now"
      user_inputs = {
        properties = {
          name = jsonencode({ type = "string", title = "Name" })
          env  = jsonencode({ type = "string", enum = ["dev", "prod"] })
        }
        required = jsonencode(["name"])
        order    = ["env", "name"]
        titles = {
          name = { title = "Display name", description = "The display name." }
        }
      }
    }
  }

  invocation_method = {
    kafka = {
      payload = jsonencode({ run = "{{ .run.id }}" })
    }
  }

  required_approval = {
    user_s = { type = "ANY" }
  }

  approval_notification = {
    webhook = {
      url    = "https://example.com/approvals"
      format = "json"
    }
  }

  publish                   = false
  allow_anyone_to_view_runs = true
}
`, identifier, blueprint)
	case 2:
		return fmt.Sprintf(`
provider "port" {}

resource "port_action" "test" {
  identifier  = %q
  title       = "Updated action"
  icon        = "Cloud"
  description = "Updated by an acceptance test."

  trigger = {
    self_service = {
      operation                  = "DAY-2"
      blueprint_identifier       = %q
      action_card_button_text    = "Start"
      execute_action_button_text = "Go"
      user_inputs = {
        properties = {
          name  = jsonencode({ type = "string", title = "Name" })
          env   = jsonencode({ type = "string", enum = ["dev", "prod"] })
          count = jsonencode({ type = "number", title = "Count" })
        }
        required = jsonencode(["env"])
        order    = ["count", "env", "name"]
        titles = {
          env = { title = "Environment", description = "Where it runs." }
        }
      }
    }
  }

  invocation_method = {
    kafka = {
      payload = jsonencode({ run = "{{ .run.id }}", changed = true })
    }
  }

  required_approval = {
    user_s = { type = "ALL" }
  }

  approval_notification = {
    webhook = {
      url    = "https://example.com/approvals-updated"
      format = "slack"
    }
  }

  publish                   = true
  allow_anyone_to_view_runs = false
}
`, identifier, blueprint)
	default:
		return fmt.Sprintf(`
provider "port" {}

resource "port_action" "test" {
  identifier = %q

  trigger = {
    self_service = {
      operation            = "DAY-2"
      blueprint_identifier = %q
      user_inputs = {
        properties = {
          name = jsonencode({ type = "string", title = "Name" })
          env  = jsonencode({ type = "string", enum = ["dev", "prod"] })
        }
        order = ["env", "name"]
      }
    }
  }

  invocation_method = {
    kafka = {}
  }

  approval_notification = {
    none = {}
  }

  publish                   = true
  allow_anyone_to_view_runs = false
}
`, identifier, blueprint)
	}
}

func testAccActionSelfServiceConfig(blueprint, identifier, invocation string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_action" "test" {
  identifier = %q

  trigger = {
    self_service = {
      operation            = "CREATE"
      blueprint_identifier = %q
      user_inputs = {
        properties = {
          name = jsonencode({ type = "string", title = "Name" })
          env  = jsonencode({ type = "string", enum = ["dev", "prod"] })
        }
      }
    }
  }

  invocation_method = {
%s
  }
}
`, identifier, blueprint, invocation)
}

// testAccActionAutomationConfig has a source action, so the RUN_* events have an action to refer to.
func testAccActionAutomationConfig(blueprint, identifier, source, event, condition string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_action" "source" {
  identifier = %q

  trigger = {
    self_service = {
      operation            = "CREATE"
      blueprint_identifier = %q
      user_inputs = {
        properties = {
          name = jsonencode({ type = "string" })
        }
      }
    }
  }

  invocation_method = {
    kafka = {}
  }
}

resource "port_action" "test" {
  identifier = %q

  trigger = {
    automation = {
      event = {
%s
      }
%s
    }
  }

  invocation_method = {
    kafka = {
      payload = jsonencode({ event = "{{ .event }}" })
    }
  }
}
`, source, blueprint, identifier, event, condition)
}

func testAccActionDataSourceConfig(blueprint, identifier string) string {
	return testAccActionFullConfig(blueprint, identifier, 1) + `
data "port_action" "test" {
  identifier = port_action.test.identifier
}
`
}

// testAccActionNoInputsConfig is a DELETE action whose Required user_inputs.properties is {}, with a data source for it.
func testAccActionNoInputsConfig(blueprint, identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_action" "test" {
  identifier = %q

  trigger = {
    self_service = {
      operation            = "DELETE"
      blueprint_identifier = %q
      user_inputs = {
        properties = {}
      }
    }
  }

  invocation_method = {
    kafka = {}
  }
}

data "port_action" "test" {
  identifier = port_action.test.identifier
}
`, identifier, blueprint)
}

func testAccActionListConfig(identifiers []string, includeResource bool) string {
	quoted := make([]string, 0, len(identifiers))
	for _, id := range identifiers {
		quoted = append(quoted, fmt.Sprintf("%q", id))
	}
	return fmt.Sprintf(`
provider "port" {}

list "port_action" "test" {
  provider         = port
  include_resource = %t

  config {
    action_identifiers = [%s]
  }
}
`, includeResource, strings.Join(quoted, ", "))
}

// ---- HCL for the validation cases

var testAccActionPlainKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func testAccActionHCLValue(v any, indent string) string {
	switch t := v.(type) {
	case string:
		return fmt.Sprintf("%q", t)
	case bool:
		return fmt.Sprintf("%t", t)
	case []any:
		items := make([]string, 0, len(t))
		for _, item := range t {
			items = append(items, testAccActionHCLValue(item, indent))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case map[string]any:
		if len(t) == 0 {
			return "{}"
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		b.WriteString("{\n")
		for _, k := range keys {
			name := k
			if !testAccActionPlainKey.MatchString(k) {
				name = fmt.Sprintf("%q", k)
			}
			fmt.Fprintf(&b, "%s  %s = %s\n", indent, name, testAccActionHCLValue(t[k], indent+"  "))
		}
		b.WriteString(indent + "}")
		return b.String()
	}
	panic(fmt.Sprintf("testAccActionHCLValue: unsupported %T", v))
}

// testAccActionHCL renders a configuration map (the keys of the resource schema) as a port_action resource.
func testAccActionHCL(cfg map[string]any) string {
	keys := make([]string, 0, len(cfg))
	for k := range cfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("provider \"port\" {}\n\nresource \"port_action\" \"test\" {\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "  %s = %s\n", k, testAccActionHCLValue(cfg[k], "  "))
	}
	b.WriteString("}\n")
	return b.String()
}

// testAccActionInvalidCase is a configuration the provider rejects at plan, with the text Terraform shows for it.
// Terraform wraps long lines, so a space in the pattern matches any run of white space.
type testAccActionInvalidCase struct {
	name    string
	config  map[string]any
	pattern string
}

func (c testAccActionInvalidCase) regexp() *regexp.Regexp {
	return regexp.MustCompile("(?s)" + strings.ReplaceAll(c.pattern, " ", `\s+`))
}

func testAccActionInvalidCases() []testAccActionInvalidCase {
	mutate := func(f func(cfg map[string]any)) map[string]any {
		cfg := actionBaseConfig()
		f(cfg)
		return cfg
	}
	return []testAccActionInvalidCase{
		{"identifier with a slash", mutate(func(c map[string]any) { c["identifier"] = "a/b" }), "Invalid action identifier"},
		{"empty title", mutate(func(c map[string]any) { c["title"] = "" }), "string length must be at least 1"},
		{"trigger with both variants", mutate(func(c map[string]any) {
			c["trigger"].(map[string]any)["automation"] = map[string]any{"event": map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "b"}}
		}), "one .and only one. of"},
		{"invocation method with two variants", mutate(func(c map[string]any) {
			c["invocation_method"] = map[string]any{"kafka": map[string]any{}, "webhook": map[string]any{"url": "https://example.com"}}
		}), "one .and only one. of"},
		{"notification with two variants", mutate(func(c map[string]any) {
			c["approval_notification"] = map[string]any{"email": map[string]any{}, "none": map[string]any{}}
		}), "one .and only one. of"},
		{"webhook without url", actionWithInvocation("webhook", map[string]any{"method": "POST"}), "Missing Configuration for Required Attribute|attribute .url. is required"},
		{"bad operation", mutate(func(c map[string]any) { actionSelfService(c)["operation"] = "RUN" }), "value must be one of"},
		{"button text of 16 characters", mutate(func(c map[string]any) { actionSelfService(c)["action_card_button_text"] = strings.Repeat("a", 16) }), "string length must be between 1 and 15"},
		{"approval type", mutate(func(c map[string]any) {
			c["required_approval"] = map[string]any{"user_s": map[string]any{"type": "SOME"}}
		}), "value must be one of"},
		{"notification url that is not a URI", mutate(func(c map[string]any) {
			c["approval_notification"] = map[string]any{"webhook": map[string]any{"url": "not a uri"}}
		}), "Invalid URI"},
		{"order and steps together", mutate(func(c map[string]any) {
			actionUserInputs(c)["order"] = []any{"name"}
			actionUserInputs(c)["steps"] = []any{map[string]any{"title": "One", "order": []any{"name"}}}
		}), "cannot be specified when"},
		{"condition with CREATE", mutate(func(c map[string]any) {
			actionSelfService(c)["blueprint_identifier"] = "b"
			actionSelfService(c)["condition"] = `{"type":"SEARCH","combinator":"and","rules":[]}`
		}), "Invalid condition"},
		{"condition without a blueprint", mutate(func(c map[string]any) {
			actionSelfService(c)["operation"] = "DAY-2"
			actionSelfService(c)["condition"] = `{"type":"SEARCH","combinator":"and","rules":[]}`
		}), "Missing blueprint_identifier"},
		{"event with an extra attribute", actionAutomationConfig(map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "b", "property_identifier": "ttl"}), "Unexpected event attribute"},
		{"event with a missing attribute", actionAutomationConfig(map[string]any{"type": "RUN_CREATED"}), "Missing event attribute"},
		{"input key with a space", mutate(func(c map[string]any) {
			actionUserInputs(c)["properties"] = map[string]any{"bad key": `{"type":"string"}`}
		}), "must match"},
		{"input definition without a type", mutate(func(c map[string]any) {
			actionUserInputs(c)["properties"] = map[string]any{"name": `{"title":"Name"}`}
		}), "missing required property"},
		{"required that is a number", mutate(func(c map[string]any) { actionUserInputs(c)["required"] = `5` }), "must be of type"},
		{"payload that is not JSON", actionWithInvocation("kafka", map[string]any{"payload": "{not json"}), "Invalid JSON String Value"},
		{"integration action type", actionWithInvocation("integration_action", map[string]any{"installation_id": "i", "integration_action_type": "launch_rocket", "integration_action_execution_properties": `{}`}), "value must be one of"},
		{"title entry of 141 characters", mutate(func(c map[string]any) {
			actionUserInputs(c)["titles"] = map[string]any{"name": map[string]any{"title": strings.Repeat("t", 141)}}
		}), "string length must be between 1 and 140"},
		{"timeout that is not a duration", mutate(func(c map[string]any) { c["timeouts"] = map[string]any{"create": "soon"} }), "Invalid Attribute Value Time Duration"},
	}
}
