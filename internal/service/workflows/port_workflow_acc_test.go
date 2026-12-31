// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	testAccPortWorkflowResource = "port_workflow.test"
	testAccPortWorkflowChild    = "port_workflow.child"
)

func testAccWorkflowName(prefix string) string {
	return strings.ToLower(prefix + "-" + acctest.RandString(8))
}

// testAccWorkflowCreateFixture creates a workflow out of band with the ticket's own client and removes it with the test.
func testAccWorkflowCreateFixture(t *testing.T, body map[string]any) {
	t.Helper()
	identifier, _ := body["identifier"].(string)
	c := portacctest.NewPortClient()
	if _, err := c.CreateWorkflow(context.Background(), body); err != nil {
		t.Fatalf("creating workflow fixture %q: %v", identifier, err)
	}
	t.Cleanup(func() {
		if err := c.DeleteWorkflow(context.Background(), identifier); err != nil {
			t.Errorf("deleting workflow fixture %q: %v", identifier, err)
		}
	})
	// Port can answer a GET with 404 for a moment after the POST: a configuration that reads the fixture needs it readable.
	if _, err := c.WaitWorkflowReadable(context.Background(), identifier); err != nil {
		t.Fatalf("waiting for workflow fixture %q to be readable: %v", identifier, err)
	}
}

// testAccWorkflowCreateBlueprint creates the blueprint a workflow refers to with the ticket's own client, never through
// port_blueprint, and removes it with the test.
func testAccWorkflowCreateBlueprint(t *testing.T, identifier string) {
	t.Helper()
	c := portacctest.NewPortClient()
	if err := c.CreateBlueprint(context.Background(), identifier, identifier); err != nil {
		t.Fatalf("creating blueprint fixture %q: %v", identifier, err)
	}
	t.Cleanup(func() {
		if err := c.DeleteBlueprint(context.Background(), identifier); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("deleting blueprint fixture %q: %v", identifier, err)
		}
	})
}

// testAccCheckPortWorkflowDestroy proves every port_workflow in the state is gone from Port.
func testAccCheckPortWorkflowDestroy(s *terraform.State) error {
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_workflow" {
			continue
		}
		_, err := c.GetWorkflow(context.Background(), rs.Primary.Attributes["identifier"])
		if err == nil {
			return fmt.Errorf("port_workflow %q still exists", rs.Primary.Attributes["identifier"])
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking port_workflow %q: %w", rs.Primary.Attributes["identifier"], err)
		}
	}
	return nil
}

// testAccPortWorkflowBasicConfig is the smallest workflow Port accepts: Port answers HTTP 422 "Workflow must have a
// trigger node" to a workflow without nodes, so it has one self-serve trigger and nothing else.
func testAccPortWorkflowBasicConfig(identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_workflow" "test" {
  identifier = %q

  node {
    identifier = "trigger"

    self_serve_trigger {}
  }
}
`, identifier)
}

// testAccWorkflowTriggerNodes is the wire form of the one node a fixture workflow needs.
func testAccWorkflowTriggerNodes() []any {
	return []any{map[string]any{"identifier": "trigger", "config": map[string]any{"type": "SELF_SERVE_TRIGGER"}}}
}

func TestAccPortWorkflow_basic(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccWorkflowName("tf-wf-basic")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortWorkflowDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccPortWorkflowBasicConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortWorkflowResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(testAccPortWorkflowResource, tfjsonpath.New("workflow_version_identifier"), knownvalue.StringRegexp(regexp.MustCompile("^wfv_"))),
					statecheck.ExpectKnownValue(testAccPortWorkflowResource, tfjsonpath.New("created_at"), knownvalue.NotNull()),
					statecheck.ExpectIdentity(testAccPortWorkflowResource, map[string]knownvalue.Check{
						"identifier": knownvalue.StringExact(identifier),
					}),
				},
			},
			{
				ResourceName:                         testAccPortWorkflowResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			// Plannable import blocks run plan and apply; the framework rejects ImportStateVerify for them.
			{
				ResourceName:    testAccPortWorkflowResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   identifier,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    testAccPortWorkflowResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

// testAccPortWorkflowGraphConfig is the live graph of plan section 6.1: a child workflow and a parent with eleven node
// types. Variant 1 is the first graph, 3 renames it, 4 swaps the trigger for an event trigger and drops the
// description and the links, 5 swaps the trigger for a schedule trigger.
func testAccPortWorkflowGraphConfig(prefix, blueprint, title string, variant int) string {
	description := `  description = "Created by the acceptance test"`
	links := `    links      = ["https://example.com/runs/{{ .run.id }}"]`
	trigger := `    self_serve_trigger {
      action_card_button_text    = "Request"
      execute_action_button_text = "Run it"

      contexts {
        on      = "SELF_SERVICE_HUB"
        visible = true
      }

      permissions {
        roles = ["Admin"]
      }

      user_inputs {
        order_properties = ["service", "count", "dry_run", "tags"]

        user_properties = {
          string_props = {
            service = {
              title     = "Service"
              format    = "entity"
              blueprint = "__BLUEPRINT__"
              required  = true
              dataset = {
                combinator = "and"
                rules = [{
                  combinator = "or"
                  rules = [
                    { property = "$title", operator = "contains", value_json = jsonencode("a") },
                    { property = "$identifier", operator = "contains", value_json = jsonencode("b") },
                  ]
                }]
              }
            }
          }
          number_props = {
            count = { title = "Count", minimum = 1, maximum = 10 }
          }
          boolean_props = {
            dry_run = { title = "Dry run" }
          }
          array_props = {
            tags = { title = "Tags", string_items = { default = ["alpha"] } }
          }
        }

        validations = [{ constraint = ".form.count > 0", message = "Count must be positive" }]
      }
    }`
	switch variant {
	case 4:
		description = ""
		links = ""
		trigger = `    event_trigger {
      type                 = "ENTITY_CREATED"
      blueprint_identifier = "__BLUEPRINT__"

      condition {
        expressions = [".diff.after.title != null"]
        combinator  = "and"
      }
    }`
	case 5:
		description = ""
		links = ""
		trigger = `    schedule_trigger {
      cron = "0 6 * * 1"
    }`
	}
	config := `
provider "port" {}

resource "port_workflow" "child" {
  identifier = "__PREFIX__-child"

  node {
    identifier = "done"
    summary {
      summary = "child finished"
    }
  }

  node {
    identifier = "start"
    workflow_trigger {
      output       = { result = ".outputs.done.summary" }
      input_schema = jsonencode({ type = "object", properties = { message = { type = "string" } } })
    }
  }

  connections {
    source_identifier = "start"
    target_identifier = "done"
  }
}

resource "port_workflow" "test" {
  identifier = "__PREFIX__"
  title      = "__TITLE__"
  category   = "tf-acceptance"
__DESCRIPTION__

  node {
    identifier = "approval"
    input {
      description = "Approve the request"

      user_inputs {
        buttons = [
          { identifier = "approve", label = "Approve", variant = "PRIMARY" },
          { identifier = "reject", label = "Reject", variant = "DANGER" },
        ]
      }

      outlets {
        identifier        = "approve"
        num_of_responders = 1
      }
      outlets {
        identifier        = "reject"
        num_of_responders = 1
      }

      responders {
        roles = ["Admin"]
      }

      notifications {
        target = "email"
        fields {
          label = "Request"
          value = ".outputs.trigger.service"
        }
      }
    }
  }

  node {
    identifier = "call"
    webhook {
      url     = "https://example.com/hook"
      method  = "PUT"
      headers = { "X-Source" = "terraform" }
      body    = jsonencode({ source = "port" })
    }
  }

  node {
    identifier = "check"
    condition {
      outlets {
        identifier = "big"
        expression = ".outputs.trigger.count > 5"
        title      = "Big"
        status_label {
          text    = "Big"
          variant = "alert"
        }
      }
      outlets {
        identifier = "small"
        expression = ".outputs.trigger.count <= 5"
      }
    }
  }

  node {
    identifier = "delegate"
    execute_workflow {
      workflow_identifier = port_workflow.child.identifier
      trigger_identifier  = "start"
      input               = jsonencode({ message = "rejected" })
    }
  }

  node {
    identifier = "notify"
    kafka {
      payload = jsonencode({ message = "big request" })
    }
  }

  node {
    identifier = "record"
    upsert_entity {
      blueprint_identifier = "__BLUEPRINT__"
      mapping {
        identifier = "tf-acc-record"
        title      = "Recorded by the workflow"
      }
    }
  }

  node {
    identifier = "trigger"
    title      = "Trigger"
__LINKS__
    variables  = { environment = "test" }
__TRIGGER__
  }

  node {
    identifier = "wrap_up"
    summary {
      summary = "no matching outlet"
    }
  }

  connections {
    source_identifier        = "approval"
    target_identifier        = "delegate"
    source_outlet_identifier = "reject"
  }
  connections {
    source_identifier        = "approval"
    target_identifier        = "record"
    source_outlet_identifier = "approve"
  }
  connections {
    source_identifier        = "check"
    target_identifier        = "call"
    source_outlet_identifier = "small"
  }
  connections {
    source_identifier        = "check"
    target_identifier        = "notify"
    source_outlet_identifier = "big"
  }
  connections {
    source_identifier = "check"
    target_identifier = "wrap_up"
    fallback          = true
  }
  connections {
    source_identifier = "notify"
    target_identifier = "approval"
  }
  connections {
    source_identifier = "trigger"
    target_identifier = "check"
  }
}
`
	// strings.Replacer does one pass and never rescans a replacement, so the trigger text gets its blueprint first.
	trigger = strings.ReplaceAll(trigger, "__BLUEPRINT__", blueprint)
	return strings.NewReplacer("__TRIGGER__", trigger, "__DESCRIPTION__", description, "__LINKS__", links,
		"__BLUEPRINT__", blueprint, "__PREFIX__", prefix, "__TITLE__", title).Replace(config)
}

func TestAccPortWorkflow_update(t *testing.T) {
	portacctest.PreCheck(t)
	prefix := testAccWorkflowName("tf-wf-upd")
	blueprint := testAccWorkflowName("tf-wf-bp")
	testAccWorkflowCreateBlueprint(t, blueprint)

	version := tfjsonpath.New("workflow_version_identifier")
	sameFirstTwo := statecheck.CompareValue(compare.ValuesSame())
	changedAfterRename := statecheck.CompareValue(compare.ValuesDiffer())
	reorderKeepsVersion := statecheck.CompareValue(compare.ValuesSame())

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortWorkflowDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccPortWorkflowGraphConfig(prefix, blueprint, "Graph", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccPortWorkflowChild, plancheck.ResourceActionCreate),
						plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameFirstTwo.AddStateValue(testAccPortWorkflowResource, version),
					statecheck.ExpectKnownValue(testAccPortWorkflowResource, tfjsonpath.New("title"), knownvalue.StringExact("Graph")),
				},
			},
			{
				// The same configuration: no PUT, so no new workflow version (ledger G4).
				Config: testAccPortWorkflowGraphConfig(prefix, blueprint, "Graph", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionNoop)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameFirstTwo.AddStateValue(testAccPortWorkflowResource, version),
					changedAfterRename.AddStateValue(testAccPortWorkflowResource, version),
				},
			},
			{
				Config: testAccPortWorkflowGraphConfig(prefix, blueprint, "Renamed graph", 3),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					changedAfterRename.AddStateValue(testAccPortWorkflowResource, version),
					statecheck.ExpectKnownValue(testAccPortWorkflowResource, tfjsonpath.New("title"), knownvalue.StringExact("Renamed graph")),
				},
			},
			{
				Config: testAccPortWorkflowGraphConfig(prefix, blueprint, "Renamed graph", 4),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccPortWorkflowResource, tfjsonpath.New("description"), knownvalue.Null()),
				},
			},
			{
				Config: testAccPortWorkflowGraphConfig(prefix, blueprint, "Renamed graph", 5),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// The same configuration again: no PUT, and the version is the one the reorder step below must keep.
				Config: testAccPortWorkflowGraphConfig(prefix, blueprint, "Renamed graph", 5),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionNoop)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					reorderKeepsVersion.AddStateValue(testAccPortWorkflowResource, version),
				},
			},
			{
				// The configuration lists nodes in identifier order and connections in canonical order, the
				// order an import returns, so the import equals the state attribute by attribute (A9, V-A4b').
				ResourceName:                         testAccPortWorkflowResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        prefix,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			// Plannable import blocks run plan only; the framework rejects ImportStateVerify for them. A Noop plan
			// proves that importing by ID and by identity reach the state the configuration describes.
			{
				ResourceName:    testAccPortWorkflowResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   prefix,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    testAccPortWorkflowResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				// Port does not keep the order of nodes and connections, so a configuration that lists them in another
				// order than an import returns is an update that sends no request and creates no workflow version (V-A3d).
				Config: testAccWorkflowSwapBlocks(testAccPortWorkflowGraphConfig(prefix, blueprint, "Renamed graph", 5)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					reorderKeepsVersion.AddStateValue(testAccPortWorkflowResource, version),
				},
			},
		},
	})
}

var testAccWorkflowTopLevelBlock = regexp.MustCompile(`\n  (?:node|connections) \{\n[\s\S]*?\n  \}`)

// testAccWorkflowSwapBlocks swaps two nodes and two connections of the port_workflow.test resource of a graph
// configuration: the first connection with the last one, and the node before the last with the third from last.
func testAccWorkflowSwapBlocks(config string) string {
	start := strings.Index(config, `resource "port_workflow" "test"`)
	head, body := config[:start], config[start:]
	swap := func(kind string, i, j int) {
		var blocks [][]int
		for _, loc := range testAccWorkflowTopLevelBlock.FindAllStringIndex(body, -1) {
			if strings.HasPrefix(body[loc[0]:], "\n  "+kind+" {") {
				blocks = append(blocks, loc)
			}
		}
		if i < 0 {
			i += len(blocks)
		}
		if j < 0 {
			j += len(blocks)
		}
		a, b := blocks[min(i, j)], blocks[max(i, j)]
		body = body[:a[0]] + body[b[0]:b[1]] + body[a[1]:b[0]] + body[a[0]:a[1]] + body[b[1]:]
	}
	swap("node", -3, -2)
	swap("connections", 0, -1)
	return head + body
}

func TestAccPortWorkflow_disappears(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccWorkflowName("tf-wf-gone")
	config := testAccPortWorkflowBasicConfig(identifier)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortWorkflowDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionCreate)},
				},
			},
			{
				Config: config,
				PreConfig: func() {
					if err := portacctest.NewPortClient().DeleteWorkflow(context.Background(), identifier); err != nil {
						t.Fatalf("deleting workflow out of band: %v", err)
					}
				},
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

// TestAccPortWorkflow_conflict: create never adopts a workflow that exists.
func TestAccPortWorkflow_conflict(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccWorkflowName("tf-wf-exists")
	testAccWorkflowCreateFixture(t, map[string]any{"identifier": identifier, "title": "Existing", "nodes": testAccWorkflowTriggerNodes(), "connections": []any{}})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config:      testAccPortWorkflowBasicConfig(identifier),
				ExpectError: workflowAccPattern("already exists", "terraform import port_workflow."),
			},
		},
	})
}

// workflowAccPattern matches the words in order across the line wrapping Terraform applies to an error.
func workflowAccPattern(words ...string) *regexp.Regexp {
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = strings.Join(strings.Fields(regexp.QuoteMeta(w)), `\s+`)
	}
	return regexp.MustCompile("(?s)" + strings.Join(parts, ".*"))
}

type workflowValidationCase struct {
	rule, name, hcl string
	pattern         *regexp.Regexp
}

func workflowValidationConfig(identifier, body string) string {
	return "provider \"port\" {}\n\nresource \"port_workflow\" \"test\" {\n  identifier = \"" + identifier + "\"\n" + body + "\n}\n"
}

func workflowNodeHCL(identifier, block string) string {
	return fmt.Sprintf("  node {\n    identifier = %q\n%s\n  }\n", identifier, block)
}

// workflowValidationCases has at least one invalid configuration per plan-time rule V1 to V23 (plan section 3.4; V23 is
// the trigger node rule that the live 422 of TestAccPortWorkflow_basic added).
func workflowValidationCases() []workflowValidationCase {
	kafka := func(id string) string { return workflowNodeHCL(id, "    kafka {}") }
	connection := func(from, to, extra string) string {
		return "  connections {\n    source_identifier = \"" + from + "\"\n    target_identifier = \"" + to + "\"\n" + extra + "  }\n"
	}
	cases := []workflowValidationCase{
		{"V2", "title length", "  title = join(\"\", [for i in range(101) : \"a\"])\n", workflowAccPattern("string length must be at most 100")},
		{"V3", "links size", workflowNodeHCL("k", "    links = [\"a\", \"b\", \"c\", \"d\"]\n    kafka {}"), workflowAccPattern("list must contain at most 3 elements")},
		{"V4", "two type blocks", workflowNodeHCL("k", "    kafka {}\n    summary {\n      summary = \"s\"\n    }"), workflowAccPattern("Invalid node", "exactly one type block")},
		{"V5", "duplicate node identifier", kafka("k") + kafka("k"), workflowAccPattern("Duplicate node identifier")},
		{"V6", "unknown source node", kafka("k") + connection("nope", "k", ""), workflowAccPattern("Unknown source node")},
		{"V7", "condition connection without outlet", workflowNodeHCL("c", "    condition {\n      outlets {\n        identifier = \"o\"\n        expression = \".a\"\n      }\n    }") + kafka("k") + connection("c", "k", ""), workflowAccPattern("Invalid connection from a condition node")},
		{"V8", "fallback false", kafka("a") + kafka("b") + connection("a", "b", "    fallback          = false\n"), workflowAccPattern("Invalid fallback")},
		{"V9", "webhook without url", workflowNodeHCL("w", "    webhook {}"), workflowAccPattern("Missing required argument", "\"url\" is required")},
		{"V10", "empty cron", workflowNodeHCL("s", "    schedule_trigger {\n      cron = \"\"\n    }"), workflowAccPattern("string length must be at least 1")},
		{"V11", "bad on_failure", workflowNodeHCL("k", "    kafka {\n      on_failure = \"boom\"\n    }"), workflowAccPattern("value must be one of")},
		{"V12", "provider without model", workflowNodeHCL("a", "    ai {\n      user_prompt = \"p\"\n      provider    = \"x\"\n    }"), workflowAccPattern("\"model\" must be set together with \"provider\"")},
		{"V13", "timeout too small", workflowNodeHCL("k", "    kafka {\n      timeout_minutes = 59\n    }"), workflowAccPattern("value must be between 60 and 43200")},
		{"V14", "invalid JSON", workflowNodeHCL("k", "    kafka {\n      payload = \"{\"\n    }"), workflowAccPattern("Invalid JSON String Value")},
		{"V14", "schema type", workflowNodeHCL("a", "    ai {\n      user_prompt   = \"p\"\n      output_schema = jsonencode({ type = \"string\" })\n    }"), workflowAccPattern("must be a JSON object whose \"type\" is \"object\"")},
		{"V15", "reserved output key", workflowNodeHCL("w", "    workflow_trigger {\n      output = { status = \".x\" }\n    }"), workflowAccPattern("Reserved key")},
		{"V16", "on_failure with wait false", workflowNodeHCL("x", "    execute_workflow {\n      workflow_identifier = \"w\"\n      trigger_identifier  = \"t\"\n      wait                = false\n      on_failure          = \"continue\"\n    }"), workflowAccPattern("\"on_failure\" can only be set when \"wait\" is true")},
		{"V17", "installation_id with defer", workflowNodeHCL("i", "    integration_action {\n      integration_provider           = \"p\"\n      integration_invocation_type    = \"t\"\n      execution_properties           = jsonencode({ a = 1 })\n      installation_id                = \"x\"\n      defer_integration_installation = true\n    }"), workflowAccPattern("\"installation_id\" cannot be set when \"defer_integration_installation\" is true")},
		{"V18", "slack notification with url", workflowNodeHCL("i", "    input {\n      notifications {\n        target = \"slack\"\n        url    = \"https://example.com\"\n      }\n    }"), workflowAccPattern("\"url\" is not valid for this notification target")},
		{"V19", "outlet without button", workflowNodeHCL("i", "    input {\n      user_inputs {\n        buttons = [{ identifier = \"reject\", label = \"Reject\", variant = \"DANGER\" }]\n      }\n      outlets {\n        identifier        = \"approve\"\n        num_of_responders = 1\n      }\n    }"), workflowAccPattern("Outlet without a button")},
		{"V20", "CREATE_ENTITY without blueprint", workflowNodeHCL("s", "    self_serve_trigger {\n      contexts {\n        on = \"CREATE_ENTITY\"\n      }\n    }"), workflowAccPattern("\"blueprint_identifier\" is required when \"on\" is \"CREATE_ENTITY\"")},
		{"V21", "button text with leading space", workflowNodeHCL("s", "    self_serve_trigger {\n      execute_action_button_text = \" go\"\n    }"), workflowAccPattern("without leading or trailing whitespace")},
		{"V22", "order_properties with steps", workflowNodeHCL("s", "    self_serve_trigger {\n      user_inputs {\n        order_properties = [\"a\"]\n        steps            = [{ title = \"S\", order = [\"a\"] }]\n      }\n    }"), workflowAccPattern("\"order_properties\" cannot be combined with \"steps\"")},
		{"V22", "property and property_json", workflowNodeHCL("s", "    self_serve_trigger {\n      user_inputs {\n        user_properties = {\n          string_props = {\n            p = {\n              format    = \"entity\"\n              blueprint = \"bp\"\n              dataset = {\n                combinator = \"and\"\n                rules      = [{ property = \"a\", property_json = jsonencode({ context = \"user\" }) }]\n              }\n            }\n          }\n        }\n      }\n    }"), workflowAccPattern("\"property_json\" cannot be set together with \"property\"")},
	}
	for i := range cases {
		cases[i].hcl = workflowValidationConfig("tf-wf-invalid", cases[i].hcl)
	}
	cases = append(cases, workflowValidationCase{"V23", "no trigger node", workflowValidationConfig("tf-wf-invalid", kafka("k")), workflowAccPattern("Missing trigger node")})
	// V1 has to break the workflow identifier itself.
	v1 := workflowValidationCase{"V1", "identifier pattern", workflowValidationConfig("bad identifier", ""), workflowAccPattern("Invalid Attribute Value Match")}
	return append([]workflowValidationCase{v1}, cases...)
}

func TestAccPortWorkflow_validation(t *testing.T) {
	portacctest.PreCheck(t)
	cases := workflowValidationCases()
	steps := make([]resource.TestStep, 0, len(cases))
	for _, c := range cases {
		steps = append(steps, resource.TestStep{Config: c.hcl, PlanOnly: true, ExpectError: c.pattern})
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

func TestAccPortWorkflowDataSource_basic(t *testing.T) {
	portacctest.PreCheck(t)
	prefix := testAccWorkflowName("tf-wf-ds")
	config := `
provider "port" {}

resource "port_workflow" "test" {
  identifier = "` + prefix + `"
  title      = "Data source"
  category   = "tf-acceptance"

  # Nodes and connections are listed in the order a data source returns them: by identifier, and by
  # source, target and outlet.
  node {
    identifier = "check"
    condition {
      outlets {
        identifier = "yes"
        expression = ".outputs.trigger.ok == true"
      }
    }
  }
  node {
    identifier = "publish"
    kafka {
      payload = jsonencode({ ok = true })
    }
  }
  node {
    identifier = "trigger"
    workflow_trigger {}
  }

  connections {
    source_identifier        = "check"
    target_identifier        = "publish"
    source_outlet_identifier = "yes"
  }
  connections {
    source_identifier = "trigger"
    target_identifier = "check"
  }
}

data "port_workflow" "test" {
  identifier = port_workflow.test.identifier
}
`
	ds := "data.port_workflow.test"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPortWorkflowDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccPortWorkflowResource, plancheck.ResourceActionCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(ds, "title", testAccPortWorkflowResource, "title"),
					resource.TestCheckResourceAttrPair(ds, "category", testAccPortWorkflowResource, "category"),
					resource.TestCheckResourceAttrPair(ds, "allow_anyone_to_view_runs", testAccPortWorkflowResource, "allow_anyone_to_view_runs"),
					resource.TestCheckResourceAttrPair(ds, "workflow_version_identifier", testAccPortWorkflowResource, "workflow_version_identifier"),
					resource.TestCheckResourceAttrPair(ds, "node.#", testAccPortWorkflowResource, "node.#"),
					resource.TestCheckResourceAttrPair(ds, "node.0.identifier", testAccPortWorkflowResource, "node.0.identifier"),
					resource.TestCheckResourceAttrPair(ds, "node.1.identifier", testAccPortWorkflowResource, "node.1.identifier"),
					resource.TestCheckResourceAttrPair(ds, "node.2.identifier", testAccPortWorkflowResource, "node.2.identifier"),
					resource.TestCheckResourceAttrPair(ds, "node.1.kafka.payload", testAccPortWorkflowResource, "node.1.kafka.payload"),
					resource.TestCheckResourceAttrPair(ds, "node.0.condition.outlets.#", testAccPortWorkflowResource, "node.0.condition.outlets.#"),
					resource.TestCheckResourceAttrPair(ds, "connections.#", testAccPortWorkflowResource, "connections.#"),
					resource.TestCheckResourceAttrPair(ds, "connections.0.source_outlet_identifier", testAccPortWorkflowResource, "connections.0.source_outlet_identifier"),
				),
			},
		},
	})
}

func testAccPortWorkflowListConfig(includeResource bool) string {
	return fmt.Sprintf(`
provider "port" {}

list "port_workflow" "test" {
  provider         = port
  include_resource = %t
}
`, includeResource)
}

func testAccWorkflowListIdentity(identifier string) map[string]knownvalue.Check {
	return map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}
}

func TestAccPortWorkflow_List_basic(t *testing.T) {
	portacctest.PreCheck(t)
	first := testAccWorkflowName("tf-wf-list-a")
	second := testAccWorkflowName("tf-wf-list-b")
	testAccWorkflowCreateFixture(t, map[string]any{"identifier": first, "title": "Alpha", "nodes": testAccWorkflowTriggerNodes(), "connections": []any{}})
	testAccWorkflowCreateFixture(t, map[string]any{"identifier": second, "nodes": testAccWorkflowTriggerNodes(), "connections": []any{}})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		Steps: []resource.TestStep{
			{
				Query:  true,
				Config: testAccPortWorkflowListConfig(false),
				QueryResultChecks: []querycheck.QueryResultCheck{
					// The organization holds other workflows: both fixtures are found in one unpaginated list.
					querycheck.ExpectLengthAtLeast("port_workflow.test", 2),
					querycheck.ExpectIdentity("port_workflow.test", testAccWorkflowListIdentity(first)),
					querycheck.ExpectIdentity("port_workflow.test", testAccWorkflowListIdentity(second)),
					querycheck.ExpectResourceDisplayName("port_workflow.test",
						queryfilter.ByResourceIdentity(testAccWorkflowListIdentity(first)), knownvalue.StringExact("Alpha")),
					querycheck.ExpectResourceDisplayName("port_workflow.test",
						queryfilter.ByResourceIdentity(testAccWorkflowListIdentity(second)), knownvalue.StringExact(second)),
				},
			},
		},
	})
}

func TestAccPortWorkflow_List_includeResource(t *testing.T) {
	portacctest.PreCheck(t)
	identifier := testAccWorkflowName("tf-wf-list-r")
	testAccWorkflowCreateFixture(t, map[string]any{
		"identifier": identifier,
		"title":      "Listed",
		"nodes": []any{map[string]any{
			"identifier": "publish",
			"config":     map[string]any{"type": "KAFKA", "payload": map[string]any{"ok": true}},
		}, map[string]any{"identifier": "start", "config": map[string]any{"type": "SELF_SERVE_TRIGGER"}}},
		"connections": []any{},
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		Steps: []resource.TestStep{
			{
				Query:  true,
				Config: testAccPortWorkflowListConfig(true),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues("port_workflow.test",
						queryfilter.ByResourceIdentity(testAccWorkflowListIdentity(identifier)),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("identifier"), KnownValue: knownvalue.StringExact(identifier)},
							{Path: tfjsonpath.New("title"), KnownValue: knownvalue.StringExact("Listed")},
							{Path: tfjsonpath.New("node").AtSliceIndex(0).AtMapKey("identifier"), KnownValue: knownvalue.StringExact("publish")},
						}),
				},
			},
		},
	})
}
