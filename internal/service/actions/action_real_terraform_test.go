// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"encoding/json"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// These tests run the provider under a real Terraform binary against the stateful fake of /v1/actions, so core's own
// plans decide the result: the non-refresh plan plugin-testing runs straight after every apply step must be empty. A
// harness that calls the provider server directly cannot show that, because it plays core's part itself (F-4 of TF-45).
// The binary is TF_ACC_TERRAFORM_PATH, else the terraform on PATH; with neither the tests are skipped, as no Terraform
// release is downloaded.

func actionRealTerraformPrecheck(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC_TERRAFORM_PATH") != "" {
		return
	}
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("no Terraform binary: set TF_ACC_TERRAFORM_PATH or put terraform on PATH")
	}
}

// actionOmitOnWrite makes the fake answer a POST or PUT without the named top-level keys (and, with the combinator, the
// condition combinator Port defaulted) while the stored action, which a GET returns, keeps them. It models a write
// response that carries less than the read.
func actionOmitOnWrite(keys []string, combinator bool) func(http.ResponseWriter, *http.Request, *actionFakePort) bool {
	return func(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool {
		if r.Method != http.MethodPost && r.Method != http.MethodPut {
			return false
		}
		recorded := f.all()
		body := recorded[len(recorded)-1].Body
		if body == nil {
			return false
		}
		view := f.put(body)
		copied := map[string]any{}
		encoded, _ := json.Marshal(view)
		_ = json.Unmarshal(encoded, &copied)
		for _, key := range keys {
			delete(copied, key)
		}
		if trigger, ok := copied["trigger"].(map[string]any); ok && combinator {
			if condition, ok := trigger["condition"].(map[string]any); ok {
				if _, sent := actionSentCombinatorBody(body); !sent {
					delete(condition, "combinator")
				}
			}
		}
		status := http.StatusOK
		if r.Method == http.MethodPost {
			status = http.StatusCreated
		}
		actionWriteJSON(w, status, map[string]any{"ok": true, "action": copied})
		return true
	}
}

func actionRealTerraformProvider(url string) string {
	return fmt.Sprintf("provider \"port\" {\n  base_url = %q\n  token    = \"test-token\"\n}\n", url)
}

func actionRealTerraformAutomation(url, identifier, expression string) string {
	return actionRealTerraformProvider(url) + fmt.Sprintf(`
resource "port_action" "test" {
  identifier = %q

  trigger = {
    automation = {
      event = {
        type                 = "ENTITY_CREATED"
        blueprint_identifier = "example-blueprint"
      }
      condition = {
        expressions = [%q]
      }
    }
  }

  invocation_method = {
    kafka = {}
  }
}
`, identifier, expression)
}

func actionRealTerraformSelfService(url, identifier, description string) string {
	return actionRealTerraformProvider(url) + fmt.Sprintf(`
resource "port_action" "test" {
  identifier  = %q
  description = %q

  trigger = {
    self_service = {
      operation            = "CREATE"
      blueprint_identifier = "example-blueprint"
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
`, identifier, description)
}

func actionRealTerraformSteps(config func(string) string, next func(string) string, identifier string, updateChecks []statecheck.StateCheck) []resource.TestStep {
	emptyAfter := resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	return []resource.TestStep{
		{Config: config(""), ConfigPlanChecks: emptyAfter},
		{
			Config: next(""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("port_action.test", plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: updateChecks,
		},
		{
			ResourceName:                         "port_action.test",
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateId:                        identifier,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
		},
	}
}

// TestActionRealTerraformWriteResponseOmitsDefaults is the regression of F-4 of TF-45: Port's POST or PUT answer may leave
// out a value Port filled in (the condition combinator, the approval notification, publish, the audit fields) while the GET
// returns it. A state taken from that answer holds null, and Terraform's next non-refresh plan then proposes an update.
// Create, update and import each run under real Terraform and must leave an empty plan.
func TestActionRealTerraformWriteResponseOmitsDefaults(t *testing.T) {
	actionRealTerraformPrecheck(t)
	for _, tc := range []struct {
		name       string
		omit       []string
		combinator bool
	}{
		{"complete write response", nil, false},
		{"write response omits the combinator", nil, true},
		{"write response omits every value Port fills in", []string{"approvalNotification", "publish", "allowAnyoneToViewRuns", "createdAt", "createdBy", "updatedAt", "updatedBy"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []string{"automation", "self_service"} {
				t.Run(kind, func(t *testing.T) {
					fake := newActionFakePort()
					fake.before = actionOmitOnWrite(tc.omit, tc.combinator)
					api := httptest.NewServer(fake)
					t.Cleanup(api.Close)
					for _, name := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET", "PORT_TOKEN", "PORT_BASE_URL"} {
						t.Setenv(name, "")
					}
					identifier := "example-real-" + strings.ReplaceAll(kind, "_", "-")
					var steps []resource.TestStep
					if kind == "automation" {
						steps = actionRealTerraformSteps(
							func(string) string {
								return actionRealTerraformAutomation(api.URL, identifier, ".diff.after.status == \"ready\"")
							},
							func(string) string {
								return actionRealTerraformAutomation(api.URL, identifier, ".diff.after.status == \"done\"")
							},
							identifier, []statecheck.StateCheck{
								statecheck.ExpectKnownValue("port_action.test", testAccActionAttr("trigger", "automation", "condition", "combinator"), knownvalue.StringExact("and")),
							})
					} else {
						steps = actionRealTerraformSteps(
							func(string) string { return actionRealTerraformSelfService(api.URL, identifier, "first") },
							func(string) string { return actionRealTerraformSelfService(api.URL, identifier, "second") },
							identifier, []statecheck.StateCheck{
								statecheck.ExpectKnownValue("port_action.test", testAccActionAttr("publish"), knownvalue.Bool(true)),
							})
					}
					resource.UnitTest(t, resource.TestCase{
						ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
						TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
						Steps:                    steps,
					})
				})
			}
		})
	}
}
