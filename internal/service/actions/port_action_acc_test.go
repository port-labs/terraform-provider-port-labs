// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// Every apply step names the action it expects in PreApply and proves an empty plan after the apply; PlanOnly steps
// assert through PostApplyPostRefresh. The fixture blueprint and the out-of-band fixtures are created in PreCheck, which
// plugin-testing reaches only when TF_ACC is set, so a short unit run never calls Port.

func testAccActionAttr(path ...string) tfjsonpath.Path {
	p := tfjsonpath.New(path[0])
	for _, step := range path[1:] {
		p = p.AtMapKey(step)
	}
	return p
}

func testAccActionBasicSteps(blueprint, identifier string) []resource.TestStep {
	config := testAccActionBasicConfig(blueprint, identifier)
	return []resource.TestStep{
		{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("created_at"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("trigger", "self_service", "operation"), knownvalue.StringExact("CREATE")),
				statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("trigger", "self_service", "blueprint_identifier"), knownvalue.StringExact(blueprint)),
				statecheck.ExpectIdentity(testAccActionResource, map[string]knownvalue.Check{
					"identifier": knownvalue.StringExact(identifier),
				}),
			},
		},
		{
			ResourceName:                         testAccActionResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateId:                        identifier,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
		},
		// Plannable import runs plan and apply; the framework rejects ImportStateVerify for it.
		{
			ResourceName:    testAccActionResource,
			ImportState:     true,
			ImportStateKind: resource.ImportBlockWithID,
			ImportStateId:   identifier,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionNoop)},
			},
		},
		{
			ResourceName:    testAccActionResource,
			ImportState:     true,
			ImportStateKind: resource.ImportBlockWithResourceIdentity,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionNoop)},
			},
		},
	}
}

func TestAccPortAction_basic(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionBasicSteps(blueprint, identifier),
	})
}

// testAccActionHolds checks, through the production finder, which optional keys Port holds for the action.
func testAccActionHolds(identifier string, absent []string, present []string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		action, err := portacctest.NewPortClient().GetAction(context.Background(), identifier)
		if err != nil {
			return err
		}
		held := map[string]bool{
			"title":                action.Title != nil,
			"icon":                 action.Icon != nil,
			"description":          action.Description != nil,
			"requiredApproval":     len(action.RequiredApproval) > 0 && string(action.RequiredApproval) != "null",
			"approvalNotification": len(action.ApprovalNotification) > 0 && string(action.ApprovalNotification) != "null",
		}
		for _, key := range absent {
			if held[key] {
				return fmt.Errorf("port still holds %s of action %q after the update removed it", key, identifier)
			}
		}
		for _, key := range present {
			if !held[key] {
				return fmt.Errorf("port has no %s for action %q after the update set it", key, identifier)
			}
		}
		return nil
	}
}

func TestAccPortAction_update(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	renamed := identifier + "-renamed"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccActionFullConfig(blueprint, identifier, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("title"), knownvalue.StringExact("Example action")),
					statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("required_approval", "user_s", "type"), knownvalue.StringExact("ANY")),
					statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("approval_notification", "webhook", "format"), knownvalue.StringExact("json")),
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("publish"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("allow_anyone_to_view_runs"), knownvalue.Bool(true)),
				},
			},
			{
				Config: testAccActionFullConfig(blueprint, identifier, 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("title"), knownvalue.StringExact("Updated action")),
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("icon"), knownvalue.StringExact("Cloud")),
					statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("required_approval", "user_s", "type"), knownvalue.StringExact("ALL")),
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("publish"), knownvalue.Bool(true)),
				},
			},
			{
				Config: testAccActionFullConfig(blueprint, identifier, 3),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("title"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("icon"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("description"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("required_approval"), knownvalue.Null()),
					statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("approval_notification", "none"), knownvalue.NotNull()),
				},
				Check: testAccActionHolds(identifier, []string{"title", "icon", "description", "requiredApproval"}, []string{"approvalNotification"}),
			},
			{
				Config: testAccActionFullConfig(blueprint, renamed, 3),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("identifier"), knownvalue.StringExact(renamed)),
				},
			},
		},
	})
}

func TestAccPortAction_disappears(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	config := testAccActionBasicConfig(blueprint, identifier)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config:             config,
				PreConfig:          func() { portacctest.DeletePortAction(t, identifier) },
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// testAccActionVariantSteps applies a configuration, proves the empty plan, and imports it back by identifier.
func testAccActionVariantSteps(config, identifier string) []resource.TestStep {
	return []resource.TestStep{
		{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(testAccActionResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
			},
		},
		{
			ResourceName:                         testAccActionResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateId:                        identifier,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
		},
	}
}

func TestAccPortAction_webhook(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	config := testAccActionSelfServiceConfig(blueprint, identifier, "    webhook = {\n"+
		"      url          = \"https://example.com/hook\"\n"+
		"      method       = \"POST\"\n"+
		"      agent        = \"false\"\n"+
		"      synchronized = \"true\"\n"+
		"      headers      = { \"X-Example\" = \"yes\" }\n"+
		"      body         = jsonencode({ env = \"{{ .inputs.env }}\" })\n"+
		"    }")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(config, identifier),
	})
}

func TestAccPortAction_github(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	config := testAccActionSelfServiceConfig(blueprint, identifier, "    github = {\n"+
		"      org                    = \"example-org\"\n"+
		"      repo                   = \"example-repo\"\n"+
		"      workflow               = \"deploy.yml\"\n"+
		"      workflow_inputs        = jsonencode({ env = \"{{ .inputs.env }}\" })\n"+
		"      report_workflow_status = \"true\"\n"+
		"    }")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(config, identifier),
	})
}

func TestAccPortAction_gitlab(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	config := testAccActionSelfServiceConfig(blueprint, identifier, "    gitlab = {\n"+
		"      project_name       = \"example-project\"\n"+
		"      group_name         = \"example-group\"\n"+
		"      default_ref        = \"main\"\n"+
		"      pipeline_variables = jsonencode({ ENV = \"prod\" })\n"+
		"    }")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(config, identifier),
	})
}

func TestAccPortAction_azureDevops(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	config := testAccActionSelfServiceConfig(blueprint, identifier, "    azure_devops = {\n"+
		"      webhook = \"example-hook\"\n"+
		"      org     = \"example-org\"\n"+
		"      payload = jsonencode({ env = \"{{ .inputs.env }}\" })\n"+
		"    }")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(config, identifier),
	})
}

func TestAccPortAction_upsertEntity(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	config := testAccActionSelfServiceConfig(blueprint, identifier, "    upsert_entity = {\n"+
		"      blueprint_identifier = \""+blueprint+"\"\n"+
		"      mapping = jsonencode({\n"+
		"        identifier = \"{{ .inputs.name }}\"\n"+
		"        title      = \"{{ .inputs.name }}\"\n"+
		"        properties = { name = \"{{ .inputs.name }}\" }\n"+
		"      })\n"+
		"    }")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(config, identifier),
	})
}

func testAccActionCustomStepsConfig(blueprint, identifier string) string {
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
        steps = [
          { title = "Basics", order = ["name"] },
          { title = "Target", order = ["env"], visible = jsonencode({ jqQuery = ".inputs.name != null" }) },
        ]
        titles = {
          env = { title = "Environment", visible = "true" }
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

func TestAccPortAction_customSteps(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(testAccActionCustomStepsConfig(blueprint, identifier), identifier),
	})
}

func testAccActionDayTwoConditionConfig(blueprint, identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_action" "test" {
  identifier = %q

  trigger = {
    self_service = {
      operation            = "DAY-2"
      blueprint_identifier = %q
      condition = jsonencode({
        type       = "SEARCH"
        combinator = "and"
        rules = [
          { property = "status", operator = "=", value = "active" },
        ]
      })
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
`, identifier, blueprint)
}

func TestAccPortAction_dayTwoCondition(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(testAccActionDayTwoConditionConfig(blueprint, identifier), identifier),
	})
}

// TestAccPortAction_noInputs: an action with no inputs keeps properties = {} after apply, after an import by ID
// and by identity, and in the data source; every plan is empty.
func TestAccPortAction_noInputs(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	data := testAccActionDataSource
	properties := testAccActionAttr("trigger", "self_service", "user_inputs", "properties")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccActionNoInputsConfig(blueprint, identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(testAccActionResource, properties, knownvalue.MapSizeExact(0)),
					statecheck.ExpectKnownValue(data, properties, knownvalue.MapSizeExact(0)),
					statecheck.CompareValuePairs(testAccActionResource, tfjsonpath.New("trigger"), data, tfjsonpath.New("trigger"), compare.ValuesSame()),
				},
			},
			{
				ResourceName:                         testAccActionResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				ResourceName:    testAccActionResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   identifier,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    testAccActionResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

// testAccActionEvent returns the event arguments of an automation for an event type.
func testAccActionEvent(eventType, blueprint, source string) string {
	switch eventType {
	case "TIMER_PROPERTY_EXPIRED":
		return fmt.Sprintf("        type                 = %q\n        blueprint_identifier = %q\n        property_identifier  = \"ttl\"", eventType, blueprint)
	case "RUN_CREATED", "RUN_UPDATED", "ANY_RUN_CHANGE":
		return fmt.Sprintf("        type              = %q\n        action_identifier = %q", eventType, source)
	}
	return fmt.Sprintf("        type                 = %q\n        blueprint_identifier = %q", eventType, blueprint)
}

func TestAccPortAction_automation(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	source := identifier + "-src"
	events := []string{
		"ENTITY_CREATED", "ENTITY_UPDATED", "ENTITY_DELETED", "TIMER_PROPERTY_EXPIRED",
		"ANY_ENTITY_CHANGE", "RUN_CREATED", "RUN_UPDATED", "ANY_RUN_CHANGE",
	}
	condition := "      condition = {\n        expressions = [\".diff.after.properties.name != null\", \".diff.before == null\"]\n        combinator  = \"or\"\n      }"
	var steps []resource.TestStep
	for i, event := range events {
		action := plancheck.ResourceActionUpdate
		if i == 0 {
			action = plancheck.ResourceActionCreate
		}
		step := resource.TestStep{
			Config: testAccActionAutomationConfig(blueprint, identifier, source, testAccActionEvent(event, blueprint, source), ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, action)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("trigger", "automation", "event", "type"), knownvalue.StringExact(event)),
			},
		}
		if event == "ANY_RUN_CHANGE" {
			step.Config = testAccActionAutomationConfig(blueprint, identifier, source, testAccActionEvent(event, blueprint, source), condition)
			step.ConfigStateChecks = append(step.ConfigStateChecks,
				statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("trigger", "automation", "condition", "combinator"), knownvalue.StringExact("or")))
		}
		steps = append(steps, step)
	}
	steps = append(steps,
		resource.TestStep{
			Config: testAccActionAutomationConfig(blueprint, identifier, source, testAccActionEvent("ANY_ENTITY_CHANGE", blueprint, source),
				"      condition = {\n        expressions = []\n      }"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		resource.TestStep{
			Config: testAccActionAutomationConfig(blueprint, identifier, source, testAccActionEvent("ANY_ENTITY_CHANGE", blueprint, source), ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccActionResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(testAccActionResource, testAccActionAttr("trigger", "automation", "condition"), knownvalue.Null()),
			},
		},
		resource.TestStep{
			ResourceName:                         testAccActionResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateId:                        identifier,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
		},
	)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    steps,
	})
}

func TestAccPortActionDataSource_basic(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	data := testAccActionDataSource

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccActionDataSourceConfig(blueprint, identifier),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(data, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(data, tfjsonpath.New("title"), knownvalue.StringExact("Example action")),
					statecheck.ExpectKnownValue(data, testAccActionAttr("trigger", "self_service", "operation"), knownvalue.StringExact("DAY-2")),
					statecheck.CompareValuePairs(testAccActionResource, tfjsonpath.New("title"), data, tfjsonpath.New("title"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccActionResource, tfjsonpath.New("trigger"), data, tfjsonpath.New("trigger"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccActionResource, tfjsonpath.New("invocation_method"), data, tfjsonpath.New("invocation_method"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccActionResource, tfjsonpath.New("publish"), data, tfjsonpath.New("publish"), compare.ValuesSame()),
					statecheck.CompareValuePairs(testAccActionResource, tfjsonpath.New("created_at"), data, tfjsonpath.New("created_at"), compare.ValuesSame()),
				},
			},
		},
	})
}

func TestAccPortActionDataSource_notFound(t *testing.T) {
	absent := testAccActionName("tf-acc-action-absent")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccActionPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config:      fmt.Sprintf("provider \"port\" {}\n\ndata \"port_action\" \"test\" {\n  identifier = %q\n}\n", absent),
				ExpectError: regexp.MustCompile(`No\s+action\s+with\s+identifier`),
			},
		},
	})
}

// testAccActionListFixtures creates the out-of-band actions of a list test: two with a title and one without.
func testAccActionListFixtures(t *testing.T, blueprint string, ids []string) {
	t.Helper()
	testAccActionCreateBlueprint(t, blueprint)
	titles := []string{"Alpha", "Beta", ""}
	for i, id := range ids {
		testAccActionCreateOutOfBand(t, testAccActionBody(blueprint, id, titles[i]))
	}
}

func testAccActionListIdentity(identifier string) map[string]knownvalue.Check {
	return map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}
}

func TestAccPortAction_List_basic(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	prefix := testAccActionName("tf-acc-action-list")
	ids := []string{prefix + "-a", prefix + "-b", prefix + "-c"}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionListFixtures(t, blueprint, ids)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		Steps: []resource.TestStep{
			{
				Query:  true,
				Config: testAccActionListConfig(ids, false),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength("port_action.test", 3),
					querycheck.ExpectIdentity("port_action.test", testAccActionListIdentity(ids[0])),
					querycheck.ExpectIdentity("port_action.test", testAccActionListIdentity(ids[1])),
					querycheck.ExpectIdentity("port_action.test", testAccActionListIdentity(ids[2])),
					querycheck.ExpectResourceDisplayName("port_action.test",
						queryfilter.ByResourceIdentity(testAccActionListIdentity(ids[0])), knownvalue.StringExact("Alpha")),
					querycheck.ExpectResourceDisplayName("port_action.test",
						queryfilter.ByResourceIdentity(testAccActionListIdentity(ids[1])), knownvalue.StringExact("Beta")),
					querycheck.ExpectResourceDisplayName("port_action.test",
						queryfilter.ByResourceIdentity(testAccActionListIdentity(ids[2])), knownvalue.StringExact(ids[2])),
				},
			},
		},
	})
}

func TestAccPortAction_List_includeResource(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")
	prefix := testAccActionName("tf-acc-action-list")
	ids := []string{prefix + "-a", prefix + "-b", prefix + "-c"}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionListFixtures(t, blueprint, ids)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		Steps: []resource.TestStep{
			{
				Query:  true,
				Config: testAccActionListConfig(ids, true),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength("port_action.test", 3),
					querycheck.ExpectResourceKnownValues("port_action.test",
						queryfilter.ByResourceIdentity(testAccActionListIdentity(ids[0])),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("identifier"), KnownValue: knownvalue.StringExact(ids[0])},
							{Path: tfjsonpath.New("title"), KnownValue: knownvalue.StringExact("Alpha")},
							{Path: testAccActionAttr("trigger", "self_service", "operation"), KnownValue: knownvalue.StringExact("CREATE")},
							{Path: testAccActionAttr("trigger", "self_service", "blueprint_identifier"), KnownValue: knownvalue.StringExact(blueprint)},
							{Path: testAccActionAttr("invocation_method", "kafka", "payload"), KnownValue: knownvalue.Null()},
						}),
					querycheck.ExpectResourceKnownValues("port_action.test",
						queryfilter.ByResourceIdentity(testAccActionListIdentity(ids[2])),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("identifier"), KnownValue: knownvalue.StringExact(ids[2])},
							{Path: tfjsonpath.New("title"), KnownValue: knownvalue.Null()},
						}),
				},
			},
		},
	})
}

func TestAccPortAction_validation(t *testing.T) {
	var steps []resource.TestStep
	for _, c := range testAccActionInvalidCases() {
		steps = append(steps, resource.TestStep{
			Config:      testAccActionHCL(c.config),
			PlanOnly:    true,
			ExpectError: c.regexp(),
		})
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccActionPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    steps,
	})
}

// TestAccActionIntegration_optional needs a GitHub Ocean installation, so it runs only when PORT_ACTION_TEST_INSTALLATION_ID
// is set. Its name is outside the gating set on purpose: a missing installation is not a failure of the provider.
func TestAccActionIntegration_optional(t *testing.T) {
	installation := os.Getenv("PORT_ACTION_TEST_INSTALLATION_ID")
	if installation == "" {
		t.Skip("PORT_ACTION_TEST_INSTALLATION_ID is not set; this optional test needs a real integration installation")
	}
	blueprint := testAccActionName("tf-acc-action-bp")
	identifier := testAccActionName("tf-acc-action")
	config := testAccActionSelfServiceConfig(blueprint, identifier, fmt.Sprintf("    integration_action = {\n"+
		"      installation_id                         = %q\n"+
		"      integration_action_type                 = \"dispatch_workflow\"\n"+
		"      integration_action_execution_properties = jsonencode({ org = \"tf-acc\", repo = \"tf-acc\", workflow = \"tf-acc.yml\" })\n"+
		"    }", installation))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccActionCheckDestroy,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    testAccActionVariantSteps(config, identifier),
	})
}
