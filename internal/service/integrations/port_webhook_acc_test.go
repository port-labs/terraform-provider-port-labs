// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const webhookAccResource = "port_webhook.test"

// webhookAccID returns an identifier of 21 characters: Port limits webhook identifiers and titles to 30.
func webhookAccID() string { return "tfacc-wh-" + acctest.RandString(12) }

// webhookAccPreCheck fails, instead of skipping, when credentials are missing: plugin-testing already skips the test
// when TF_ACC is unset, so reaching this point means the test must run.
func webhookAccPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("PORT_TOKEN") == "" && (os.Getenv("PORT_CLIENT_ID") == "" || os.Getenv("PORT_CLIENT_SECRET") == "") {
		t.Fatal("Port credentials missing: set PORT_CLIENT_ID and PORT_CLIENT_SECRET, or PORT_TOKEN")
	}
}

func webhookAccContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// webhookAccFixture creates the blueprint the mappings of a test point at, with the ticket's own client. The cleanup is
// registered before the first API call.
func webhookAccFixture(t *testing.T, blueprint string) {
	t.Helper()
	webhookAccPreCheck(t)
	t.Cleanup(func() {
		ctx, cancel := webhookAccContext()
		defer cancel()
		if err := portacctest.NewPortClient().DeleteBlueprint(ctx, blueprint); err != nil {
			t.Errorf("cleaning up blueprint %s: %v", blueprint, err)
		}
	})
	body := map[string]any{
		"identifier": blueprint,
		"title":      "Terraform webhook acceptance fixture",
		"schema": map[string]any{"properties": map[string]any{
			"name": map[string]any{"type": "string", "title": "Name"},
			"url":  map[string]any{"type": "string", "title": "URL"},
		}},
		"relations": map[string]any{"parent": map[string]any{"title": "Parent", "target": blueprint, "many": false, "required": false}},
	}
	ctx, cancel := webhookAccContext()
	defer cancel()
	if _, err := portacctest.NewPortClient().Do(ctx, http.MethodPost, "/v1/blueprints", body); err != nil {
		t.Fatalf("creating blueprint fixture %s: %v", blueprint, err)
	}
}

func testAccCheckPortWebhookDestroy(s *terraform.State) error {
	ctx, cancel := webhookAccContext()
	defer cancel()
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_webhook" {
			continue
		}
		identifier := rs.Primary.Attributes["identifier"]
		if identifier == "" {
			return errors.New("port_webhook state is missing the identifier")
		}
		_, err := c.GetWebhook(ctx, identifier)
		if err == nil {
			return fmt.Errorf("port_webhook %q still exists", identifier)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking port_webhook %q: %w", identifier, err)
		}
	}
	return nil
}

func testAccDeletePortWebhook(t *testing.T, identifier string) {
	t.Helper()
	ctx, cancel := webhookAccContext()
	defer cancel()
	if err := portacctest.NewPortClient().DeleteWebhook(ctx, identifier); err != nil {
		t.Fatalf("deleting webhook %q out of band: %v", identifier, err)
	}
}

// webhookAccGone checks that the webhook no longer exists in Port.
func webhookAccGone(identifier string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := webhookAccContext()
		defer cancel()
		if _, err := portacctest.NewPortClient().GetWebhook(ctx, identifier); !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("webhook %q must be gone, got %w", identifier, err)
		}
		return nil
	}
}

// webhookAccEnabledInPort checks, through the ticket's own client, what Port reports for enabled.
func webhookAccEnabledInPort(identifier string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := webhookAccContext()
		defer cancel()
		hook, err := portacctest.NewPortClient().GetWebhook(ctx, identifier)
		if err != nil {
			return err
		}
		if hook.Enabled == nil || *hook.Enabled != want {
			return fmt.Errorf("Port reports enabled = %v, want %v", hook.Enabled, want)
		}
		return nil
	}
}

// webhookAccSecurityHeaderInPort checks, through the ticket's own client, the signature header Port holds.
func webhookAccSecurityHeaderInPort(identifier, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := webhookAccContext()
		defer cancel()
		hook, err := portacctest.NewPortClient().GetWebhook(ctx, identifier)
		if err != nil {
			return err
		}
		var security struct {
			SignatureHeaderName string `json:"signatureHeaderName"`
		}
		if err := json.Unmarshal(hook.Security, &security); err != nil {
			return fmt.Errorf("decoding the security object Port returned: %w", err)
		}
		if security.SignatureHeaderName != want {
			return fmt.Errorf("Port reports signatureHeaderName = %q, want %q", security.SignatureHeaderName, want)
		}
		return nil
	}
}

func webhookAccConfig(attrs string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_webhook" "test" {
%s}
`, attrs)
}

func webhookAccMinimalMapping(blueprint string) string {
	return fmt.Sprintf(`  mappings = [{
    blueprint = %q
    entity = {
      identifier = ".body.id"
    }
  }]
`, blueprint)
}

func webhookAccFullMappings(blueprint string, swap bool) string {
	create := fmt.Sprintf(`{
      blueprint      = %q
      filter         = ".body.kind == \"item\""
      items_to_parse = ".body.items"
      operation = {
        type = "create"
      }
      entity = {
        identifier = ".item.id"
        title      = ".item.name"
        team       = ".item.team"
        properties = {
          name = ".item.name"
          url  = ".item.url"
        }
        relations = {
          parent = jsonencode({
            combinator = "\"and\""
            rules = [{
              property = "\"$identifier\""
              operator = "\"=\""
              value    = "\"root\""
            }]
          })
        }
      }
    }`, blueprint)
	remove := fmt.Sprintf(`{
      blueprint = %q
      operation = {
        type              = "delete"
        delete_dependents = true
      }
      entity = {
        identifier = ".body.id"
      }
    }`, blueprint)
	if swap {
		return fmt.Sprintf("  mappings = [%s, %s]\n", remove, create)
	}
	return fmt.Sprintf("  mappings = [%s, %s]\n", create, remove)
}

func TestAccPortWebhook_minimal(t *testing.T) {
	title := "tfacc-wh-min-" + acctest.RandString(8)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{{
			Config:           webhookAccConfig(fmt.Sprintf("  title = %q\n", title)),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("identifier"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("webhook_key"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("url"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("title"), knownvalue.StringExact(title)),
				statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("enabled"), knownvalue.Bool(true)),
			},
			Check: func(s *terraform.State) error {
				rs := s.RootModule().Resources[webhookAccResource]
				key, url := rs.Primary.Attributes["webhook_key"], rs.Primary.Attributes["url"]
				if key == "" || !strings.HasSuffix(url, "/"+key) {
					return fmt.Errorf("url %q must end with /%s", url, key)
				}
				return nil
			},
		}},
	})
}

func TestAccPortWebhook_basic(t *testing.T) {
	identifier, blueprint := webhookAccID(), "tfacc-wh-bp-"+acctest.RandString(8)
	config := webhookAccConfig(fmt.Sprintf(`  identifier  = %q
  title       = "Acceptance basic"
  description = "Webhook of the basic acceptance test"
  icon        = "Github"
%s`, identifier, webhookAccMinimalMapping(blueprint)))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccFixture(t, blueprint) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("title"), knownvalue.StringExact("Acceptance basic")),
					statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("mappings").AtSliceIndex(0).AtMapKey("blueprint"), knownvalue.StringExact(blueprint)),
					statecheck.ExpectIdentity(webhookAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
				},
			},
			{
				ResourceName:                         webhookAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				ResourceName:    webhookAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   identifier,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    webhookAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortWebhook_update(t *testing.T) {
	identifier, replaced, blueprint := webhookAccID(), webhookAccID(), "tfacc-wh-bp-"+acctest.RandString(8)
	title30 := "abcdefghijklmnopqrstuvwxyz0123" // the longest title Port accepts
	description200 := strings.Repeat("d", 200)  // the longest description Port accepts
	first := webhookAccConfig(fmt.Sprintf(`  identifier  = %q
  title       = "Update step one"
  description = "First description"
  icon        = "Github"
  enabled     = true
%s`, identifier, webhookAccFullMappings(blueprint, false)))
	second := webhookAccConfig(fmt.Sprintf(`  identifier  = %q
  title       = %q
  description = %q
  icon        = "Webhook"
  enabled     = false
%s`, identifier, title30, description200, webhookAccFullMappings(blueprint, true)))
	third := webhookAccConfig(fmt.Sprintf(`  identifier = %q
  title      = "Update step three"
  enabled    = false
`, identifier))
	fourth := webhookAccConfig(fmt.Sprintf(`  identifier = %q
  title      = "Update step three"
  enabled    = false
`, replaced))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccFixture(t, blueprint) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{
			{
				Config:           first,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.ComposeAggregateTestCheckFunc(webhookAccEnabledInPort(identifier, true), resource.TestCheckResourceAttr(webhookAccResource, "mappings.#", "2")),
			},
			{
				Config:           second,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					webhookAccEnabledInPort(identifier, false),
					resource.TestCheckResourceAttr(webhookAccResource, "title", title30),
					resource.TestCheckResourceAttr(webhookAccResource, "description", description200),
					resource.TestCheckResourceAttr(webhookAccResource, "enabled", "false"),
					resource.TestCheckResourceAttr(webhookAccResource, "mappings.0.operation.type", "delete"),
				),
			},
			{
				Config:           third,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(webhookAccResource, "description"),
					resource.TestCheckNoResourceAttr(webhookAccResource, "icon"),
					resource.TestCheckNoResourceAttr(webhookAccResource, "mappings.#"),
				),
			},
			{
				Config:           fourth,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionReplace)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            webhookAccGone(identifier),
			},
		},
	})
}

func TestAccPortWebhook_securitySecret(t *testing.T) {
	identifier := webhookAccID()
	security := func(header string, version int, secret string) string {
		return fmt.Sprintf(`  identifier = %q
  title      = "Security secret"
  security = {
    signature_header_name   = %q
    signature_algorithm     = "sha256"
    signature_prefix        = "sha256="
    request_identifier_path = ".body.id"
    secret_wo               = %q
    secret_wo_version       = %d
  }
`, identifier, header, secret, version)
	}
	plainSecurity := func(header string) string {
		return fmt.Sprintf(`  identifier = %q
  title      = "Security secret"
  security = {
    signature_header_name = %q
    signature_algorithm   = "sha256"
  }
`, identifier, header)
	}
	noSecret := webhookAccConfig(fmt.Sprintf("  identifier = %q\n  title      = \"Security secret\"\n", identifier))
	secretAbsent := resource.TestCheckNoResourceAttr(webhookAccResource, "security.secret_wo")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{
			{
				Config:           webhookAccConfig(security("x-tfacc-signature", 1, "first-secret")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            secretAbsent,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("security").AtMapKey("signature_algorithm"), knownvalue.StringExact("sha256")),
					statecheck.ExpectKnownValue(webhookAccResource, tfjsonpath.New("security").AtMapKey("secret_wo_version"), knownvalue.Int64Exact(1)),
				},
			},
			{
				Config:           webhookAccConfig(security("x-tfacc-signature", 2, "second-secret")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            secretAbsent,
			},
			{
				// A non-secret security change at an unchanged counter fails at plan time and applies nothing.
				Config:      webhookAccConfig(security("x-tfacc-other", 2, "second-secret")),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)requires a new.*secret_wo_version`),
			},
			{
				// The same change with a new counter applies in place and Port holds the new header.
				Config:           webhookAccConfig(security("x-tfacc-other", 3, "second-secret")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.ComposeAggregateTestCheckFunc(secretAbsent, webhookAccSecurityHeaderInPort(identifier, "x-tfacc-other")),
			},
			{
				ResourceName:                         webhookAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				ImportStateVerifyIgnore:              []string{"security.secret_wo_version"}, // provider-only counter, Port never returns it
			},
			{
				// Security without a secret and counter: the counter goes from 3 to null.
				Config:           webhookAccConfig(plainSecurity("x-tfacc-plain")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.ComposeAggregateTestCheckFunc(secretAbsent, webhookAccSecurityHeaderInPort(identifier, "x-tfacc-plain")),
			},
			{
				// With no secret configured a security change applies in place, with no plan error.
				Config:           webhookAccConfig(plainSecurity("x-tfacc-plain-2")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.ComposeAggregateTestCheckFunc(secretAbsent, webhookAccSecurityHeaderInPort(identifier, "x-tfacc-plain-2")),
			},
			{
				Config:           noSecret,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckNoResourceAttr(webhookAccResource, "security.signature_header_name"),
			},
		},
	})
}

func TestAccPortWebhook_disappears(t *testing.T) {
	identifier := webhookAccID()
	config := webhookAccConfig(fmt.Sprintf("  identifier = %q\n  title      = \"Disappearing\"\n", identifier))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{
			{Config: config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
			{
				PreConfig:          func() { testAccDeletePortWebhook(t, identifier) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccPortWebhook_duplicateIdentifier(t *testing.T) {
	identifier := webhookAccID()
	config := webhookAccConfig(fmt.Sprintf("  identifier = %q\n  title      = \"Duplicate attempt\"\n", identifier))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			webhookAccPreCheck(t)
			t.Cleanup(func() {
				ctx, cancel := webhookAccContext()
				defer cancel()
				if err := portacctest.NewPortClient().DeleteWebhook(ctx, identifier); err != nil {
					t.Errorf("cleaning up webhook %s: %v", identifier, err)
				}
			})
			ctx, cancel := webhookAccContext()
			defer cancel()
			if _, err := portacctest.NewPortClient().CreateWebhook(ctx, map[string]any{"identifier": identifier, "title": "Existing", "enabled": true}); err != nil {
				t.Fatalf("creating the existing webhook: %v", err)
			}
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)}},
				ExpectError:      regexp.MustCompile(`(?s)already\s+exists.*terraform\s+import`),
			},
			{
				PreConfig: func() {
					ctx, cancel := webhookAccContext()
					defer cancel()
					hook, err := portacctest.NewPortClient().GetWebhook(ctx, identifier)
					if err != nil || hook.Title != "Existing" {
						t.Fatalf("the existing webhook must be unchanged: %+v %v", hook, err)
					}
				},
				Config:   "provider \"port\" {}\n",
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortWebhook_validation(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	mapping := func(operation, entity string) string {
		return fmt.Sprintf("  mappings = [{\n    blueprint = \"service\"\n%s    entity = {\n%s    }\n  }]\n", operation, entity)
	}
	cases := []struct {
		name   string
		attrs  string
		expect string
	}{
		{"identifier too long", fmt.Sprintf("  identifier = %q\n  title = \"T\"\n", long(31)), "Invalid Attribute Value Length"},
		{"title too long", fmt.Sprintf("  title = %q\n", long(31)), "Invalid Attribute Value Length"},
		{"description too long", fmt.Sprintf("  title = \"T\"\n  description = %q\n", long(201)), "Invalid Attribute Value Length"},
		{"integration_type", "  title = \"T\"\n  integration_type = \"x\"\n", "Invalid Attribute Value Match"},
		{"signature_algorithm", "  title = \"T\"\n  security = { signature_algorithm = \"md5\" }\n", "Invalid Attribute Value Match"},
		{"operation type", "  title = \"T\"\n" + mapping("    operation = { type = \"upsert\" }\n", "      identifier = \"x\"\n"), "Invalid Attribute Value Match"},
		{"mapping without blueprint", "  title = \"T\"\n  mappings = [{\n    entity = { identifier = \"x\" }\n  }]\n", "Incorrect attribute value type"},
		{"delete_dependents with create", "  title = \"T\"\n" + mapping("    operation = { type = \"create\", delete_dependents = true }\n", "      identifier = \"x\"\n"), "Invalid delete_dependents"},
		{"delete mapping with a title", "  title = \"T\"\n" + mapping("    operation = { type = \"delete\" }\n", "      identifier = \"x\"\n      title = \".t\"\n"), "Invalid delete mapping"},
		{"query object without rules", "  title = \"T\"\n" + mapping("", "      identifier = \"x\"\n      relations = { parent = jsonencode({ combinator = \"and\" }) }\n"), "Invalid query object"},
		{"secret without version", "  title = \"T\"\n  security = { secret_wo = \"s\" }\n", "Invalid Attribute Combination"},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, c := range cases {
		steps = append(steps, resource.TestStep{
			Config:      webhookAccConfig(c.attrs),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(regexp.QuoteMeta(c.expect)),
		})
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    steps,
	})
}

func TestAccPortWebhookDataSource_basic(t *testing.T) {
	identifier, blueprint := webhookAccID(), "tfacc-wh-bp-"+acctest.RandString(8)
	config := webhookAccConfig(fmt.Sprintf(`  identifier  = %q
  title       = "Data source"
  description = "Read by the data source"
  icon        = "Github"
  enabled     = false
  security = {
    signature_header_name = "x-tfacc-signature"
    signature_algorithm   = "sha256"
  }
%s`, identifier, webhookAccMinimalMapping(blueprint))) + `
data "port_webhook" "test" {
  identifier = port_webhook.test.identifier
}
`
	const data = "data.port_webhook.test"
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccFixture(t, blueprint) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{{
			Config:           config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAccResource, plancheck.ResourceActionCreate)}},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(data, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("title"), knownvalue.StringExact("Data source")),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("description"), knownvalue.StringExact("Read by the data source")),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("icon"), knownvalue.StringExact("Github")),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("enabled"), knownvalue.Bool(false)),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("integration_type"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("mappings").AtSliceIndex(0).AtMapKey("blueprint"), knownvalue.StringExact(blueprint)),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("security").AtMapKey("signature_header_name"), knownvalue.StringExact("x-tfacc-signature")),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("webhook_key"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(data, tfjsonpath.New("url"), knownvalue.NotNull()),
			},
		}},
	})
}

func TestAccPortWebhookDataSource_notFound(t *testing.T) {
	missing := "tfacc-wh-nf-" + acctest.RandString(10)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { webhookAccPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortWebhookDestroy,
		Steps: []resource.TestStep{{
			Config:      fmt.Sprintf("provider \"port\" {}\n\ndata \"port_webhook\" \"test\" {\n  identifier = %q\n}\n", missing),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)No\s+port_webhook\s+with\s+identifier\s+"` + missing),
		}},
	})
}
