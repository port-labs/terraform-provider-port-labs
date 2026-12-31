// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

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

const aiSkillAccResource = "port_ai_skill.test"

// aiSkillAccFixtures are objects created outside Terraform with the ticket's own client. Each is removed by
// t.Cleanup and again by CheckDestroy, because plugin-testing skips CheckDestroy when the state is empty.
type aiSkillAccFixtures struct {
	mu       sync.Mutex
	cleanups []func()
}

func (f *aiSkillAccFixtures) add(cleanup func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, cleanup)
}

func (f *aiSkillAccFixtures) cleanup() {
	f.mu.Lock()
	pending := f.cleanups
	f.cleanups = nil
	f.mu.Unlock()
	for _, fn := range pending {
		fn()
	}
}

func newAiSkillAccFixtures(t *testing.T) *aiSkillAccFixtures {
	t.Helper()
	f := &aiSkillAccFixtures{}
	t.Cleanup(f.cleanup)
	return f
}

// testAccAiSkillCreateTeam creates a team that the AI skill under test can name in teams and returns its
// identifier. The team name has no hyphens, so name and identifier are the same string.
func testAccAiSkillCreateTeam(t *testing.T, f *aiSkillAccFixtures) string {
	t.Helper()
	name := strings.ReplaceAll(acctest.RandomWithPrefix("tf-acc-ai-skill"), "-", "_")
	c := portacctest.NewPortClient()
	if _, err := c.Do(context.Background(), http.MethodPost, "/v1/teams", map[string]any{"name": name, "description": "Terraform acceptance test team"}); err != nil {
		t.Fatalf("creating fixture team %q: %v", name, err)
	}
	f.add(func() { _, _ = c.Do(context.Background(), http.MethodDelete, "/v1/teams/"+url.PathEscape(name), nil) })
	return name
}

// testAccAiSkillCreateEntity creates an AI skill outside Terraform.
func testAccAiSkillCreateEntity(t *testing.T, f *aiSkillAccFixtures, identifier string, properties map[string]any) {
	t.Helper()
	props := map[string]any{"name": identifier, "description": "created outside Terraform"}
	for k, v := range properties {
		props[k] = v
	}
	_, err := portacctest.NewPortClient().CreateAISkill(context.Background(), map[string]any{"identifier": identifier, "properties": props})
	if err != nil {
		t.Fatalf("creating fixture AI skill %q: %v", identifier, err)
	}
	f.add(func() { _ = testAccDeleteAiSkill(identifier) })
}

// testAccDeleteAiSkill deletes an AI skill out of band; a missing one is not an error.
func testAccDeleteAiSkill(identifier string) error {
	err := portacctest.NewPortClient().DeleteAISkill(context.Background(), identifier)
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		return err
	}
	return nil
}

func testAccAiSkillPreCheck(t *testing.T) {
	t.Helper()
	portacctest.PreCheck(t)
}

// testAccCheckAiSkillDestroy expects every port_ai_skill in state to be gone from Port.
func testAccCheckAiSkillDestroy(s *terraform.State) error {
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_ai_skill" {
			continue
		}
		identifier := rs.Primary.Attributes["identifier"]
		_, err := c.GetAISkill(context.Background(), identifier)
		if err == nil {
			return fmt.Errorf("port_ai_skill %q still exists in Port", identifier)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking port_ai_skill %q: %w", identifier, err)
		}
	}
	return nil
}

// checkDestroy runs the destroy check and any extra checks, then removes the fixtures.
func (f *aiSkillAccFixtures) checkDestroy(extra ...func() error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		defer f.cleanup()
		if err := testAccCheckAiSkillDestroy(s); err != nil {
			return err
		}
		for _, check := range extra {
			if err := check(); err != nil {
				return err
			}
		}
		return nil
	}
}

func testAccAiSkillImportID(resourceName string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", resourceName)
		}
		return rs.Primary.Attributes["identifier"], nil
	}
}

func testAccAiSkillConfig(identifier, name, description string, extra ...string) string {
	lines := []string{
		"provider \"port\" {}",
		"",
		"resource \"port_ai_skill\" \"test\" {",
		fmt.Sprintf("  identifier  = %q", identifier),
		fmt.Sprintf("  name        = %q", name),
		fmt.Sprintf("  description = %q", description),
	}
	lines = append(lines, extra...)
	lines = append(lines, "}")
	return strings.Join(lines, "\n") + "\n"
}

// testAccAiSkillGet reads a skill out of band and fails the test when it cannot.
func testAccAiSkillGet(t *testing.T, identifier string) *portclient.AISkillEntity {
	t.Helper()
	e, err := portacctest.NewPortClient().GetAISkill(context.Background(), identifier)
	if err != nil {
		t.Errorf("reading %q out of band: %v", identifier, err)
		return &portclient.AISkillEntity{}
	}
	return e
}

func TestAccAiSkill_basic(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	team := testAccAiSkillCreateTeam(t, f)
	identifier := acctest.RandomWithPrefix("tf-acc-ai-skill")

	steps := []resource.TestStep{
		{
			// Minimal configuration, without title or icon: Port must not fill values that were not configured.
			Config: testAccAiSkillConfig(identifier, identifier, "Created by the acceptance test"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("name"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("description"), knownvalue.StringExact("Created by the acceptance test")),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("title"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("icon"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("teams"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("instructions"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("license"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("compatibility"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("allowed_tools"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("metadata"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("files"), knownvalue.Null()),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_ai"), knownvalue.Bool(true)),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_mcp"), knownvalue.Bool(true)),
				statecheck.ExpectIdentity(aiSkillAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
			},
		},
		{
			Config: testAccAiSkillConfig(identifier, identifier, "Created by the acceptance test",
				"  title         = \"Acceptance skill\"",
				"  icon          = \"Book\"",
				fmt.Sprintf("  teams         = [%q]", team),
				"  instructions  = \"Use this skill to greet people.\"",
				"  license       = \"Apache-2.0\"",
				"  compatibility = \"Needs no tools\"",
				"  allowed_tools = \"Read Grep\"",
				"  metadata      = jsonencode({ version = \"1.0\" })",
				"  files = [",
				"    { path = \"references/REFERENCE.md\", content = \"Reference text\" },",
				"  ]",
				"  expose_through_port_ai  = false",
				"  expose_through_port_mcp = true",
			),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("title"), knownvalue.StringExact("Acceptance skill")),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("teams"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(team)})),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("instructions"), knownvalue.StringExact("Use this skill to greet people.")),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("metadata"), knownvalue.StringExact(`{"version":"1.0"}`)),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("files"), knownvalue.ListSizeExact(1)),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_ai"), knownvalue.Bool(false)),
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_mcp"), knownvalue.Bool(true)),
				statecheck.ExpectIdentity(aiSkillAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
			},
		},
		{
			ResourceName:                         aiSkillAccResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateIdFunc:                    testAccAiSkillImportID(aiSkillAccResource),
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
			// timeouts is configuration only: Port never returns it.
			ImportStateVerifyIgnore: []string{"timeouts"},
		},
		{
			ResourceName:      aiSkillAccResource,
			ImportState:       true,
			ImportStateKind:   resource.ImportBlockWithID,
			ImportStateIdFunc: testAccAiSkillImportID(aiSkillAccResource),
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionNoop)},
			},
		},
		{
			ResourceName:      aiSkillAccResource,
			ImportState:       true,
			ImportStateKind:   resource.ImportBlockWithResourceIdentity,
			ImportStateIdFunc: testAccAiSkillImportID(aiSkillAccResource),
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionNoop)},
			},
		},
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps:                    steps,
	})
}

func TestAccAiSkill_update(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	teamA := testAccAiSkillCreateTeam(t, f)
	teamB := testAccAiSkillCreateTeam(t, f)
	identifier := acctest.RandomWithPrefix("tf-acc-ai-skill")
	// G1: the name differs from the identifier.
	name := "named-" + identifier

	instructionsBefore := "First line\r\nSecond line\nThird line\n"
	instructionsAfter := "Changed first line\nSecond line\n"
	metadataBefore := `{"count":3,"nested":{"enabled":true,"tags":["a","b"]},"version":"1.0"}`
	metadataAfter := `{"nested":{"enabled":true,"tags":["a","b"]},"version":"2.0"}`

	fullConfig := func(description, instructions, metadata, files, teams string, flag bool, extra ...string) string {
		lines := []string{
			"  title         = \"Acceptance skill\"",
			"  icon          = \"Book\"",
			"  teams         = " + teams,
			fmt.Sprintf("  instructions  = %q", instructions),
			"  license       = \"Apache-2.0\"",
			"  compatibility = \"Needs a shell\"",
			"  allowed_tools = \"Read Grep\"",
			fmt.Sprintf("  metadata      = jsonencode(%s)", metadata),
			"  files         = " + files,
			fmt.Sprintf("  expose_through_port_ai  = %t", flag),
			fmt.Sprintf("  expose_through_port_mcp = %t", flag),
		}
		return testAccAiSkillConfig(identifier, name, description, append(lines, extra...)...)
	}
	filesBefore := "[{ path = \"z/last.md\", content = \"Last file\\n\" }, { path = \"a/first.md\", content = \"\" }]"
	filesAfter := "[{ path = \"z/last.md\", content = \"Changed last file\\n\" }, { path = \"a/first.md\", content = \"\" }]"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config: fullConfig("Before", instructionsBefore,
					`{ version = "1.0", count = 3, nested = { enabled = true, tags = ["a", "b"] } }`,
					filesBefore, fmt.Sprintf("[%q, %q]", teamA, teamB), false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("name"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("instructions"), knownvalue.StringExact(instructionsBefore)),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("metadata"), knownvalue.StringExact(metadataBefore)),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_ai"), knownvalue.Bool(false)),
				},
			},
			{
				Config: fullConfig("After", instructionsAfter,
					`{ version = "2.0", nested = { enabled = true, tags = ["a", "b"] } }`,
					filesAfter, fmt.Sprintf("[%q]", teamB), true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("description"), knownvalue.StringExact("After")),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("instructions"), knownvalue.StringExact(instructionsAfter)),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("metadata"), knownvalue.StringExact(metadataAfter)),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("teams"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(teamB)})),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_ai"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_mcp"), knownvalue.Bool(true)),
				},
				// G2: a metadata key dropped from the configuration is gone in Port.
				PostApplyFunc: func() {
					e := testAccAiSkillGet(t, identifier)
					var metadata map[string]any
					if err := json.Unmarshal(e.Properties.Metadata, &metadata); err != nil {
						t.Errorf("metadata in Port is not an object: %s", e.Properties.Metadata)
					}
					if _, ok := metadata["count"]; ok {
						t.Errorf("metadata key count survived the update: %v", metadata)
					}
					if len(e.Properties.Files) != 2 || e.Properties.Files[0].Content != "Changed last file\n" {
						t.Errorf("files after the update = %+v", e.Properties.Files)
					}
				},
			},
			{
				// Every Optional attribute is removed from the configuration. The two exposure flags keep their last
				// value.
				Config: testAccAiSkillConfig(identifier, name, "After"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("title"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("icon"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("teams"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("instructions"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("license"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("compatibility"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("allowed_tools"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("metadata"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("files"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_ai"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("expose_through_port_mcp"), knownvalue.Bool(true)),
				},
				PostApplyFunc: func() {
					e := testAccAiSkillGet(t, identifier)
					p := e.Properties
					metadataEmpty := len(p.Metadata) == 0 || string(p.Metadata) == "null" || string(p.Metadata) == "{}"
					if p.Instructions != "" || p.License != "" || p.Compatibility != "" || p.AllowedTools != "" || !metadataEmpty || len(p.Files) != 0 {
						t.Errorf("optional properties were not cleared: %+v", p)
					}
					if e.Title != "" || e.Icon != "" || len(e.Team) != 0 {
						t.Errorf("title, icon or team were not cleared: %+v", e)
					}
					if p.ExposeThroughPortAI == nil || !*p.ExposeThroughPortAI || p.ExposeThroughPortMCP == nil || !*p.ExposeThroughPortMCP {
						t.Errorf("the exposure flags must keep their last value: %v %v", p.ExposeThroughPortAI, p.ExposeThroughPortMCP)
					}
				},
			},
		},
	})
}

func TestAccAiSkill_disappears(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	identifier := acctest.RandomWithPrefix("tf-acc-ai-skill")
	sibling := acctest.RandomWithPrefix("tf-acc-ai-skill-sibling")
	testAccAiSkillCreateEntity(t, f, sibling, nil)
	config := testAccAiSkillConfig(identifier, identifier, "Disappears", "  title = \"Disappears\"")

	deleteOutOfBand := func() {
		if err := testAccDeleteAiSkill(identifier); err != nil {
			t.Fatalf("deleting %q out of band: %v", identifier, err)
		}
	}
	siblingStillThere := func() error {
		if _, err := portacctest.NewPortClient().GetAISkill(context.Background(), sibling); err != nil {
			return fmt.Errorf("destroy removed the sibling AI skill %q: %w", sibling, err)
		}
		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(siblingStillThere),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Deleted outside Terraform: Read drops it from state and the plan recreates it.
				PreConfig: deleteOutOfBand,
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Deleted again before the final destroy: destroying a missing AI skill must succeed.
				PreConfig:          deleteOutOfBand,
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccAiSkill_identifierReplace(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	first := acctest.RandomWithPrefix("tf-acc-ai-skill")
	second := acctest.RandomWithPrefix("tf-acc-ai-skill")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config: testAccAiSkillConfig(first, first, "Replace me"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testAccAiSkillConfig(second, first, "Replace me"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error {
					c := portacctest.NewPortClient()
					if _, err := c.GetAISkill(context.Background(), first); !errors.Is(err, portclient.ErrNotFound) {
						return fmt.Errorf("the old AI skill %q must be gone, got %w", first, err)
					}
					if _, err := c.GetAISkill(context.Background(), second); err != nil {
						return fmt.Errorf("the new AI skill %q must exist: %w", second, err)
					}
					return nil
				},
			},
		},
	})
}

func TestAccAiSkill_identifierWithSeparators(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	base := acctest.RandomWithPrefix("tf-acc-ai-skill")
	identifier := base + ":team/x"
	missing := base + "-missing:none/x"

	steps := []resource.TestStep{
		{
			Config: testAccAiSkillConfig(identifier, base, "Identifier with separators"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectIdentity(aiSkillAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
			},
		},
		{
			ResourceName:                         aiSkillAccResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateIdFunc:                    testAccAiSkillImportID(aiSkillAccResource),
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
			// timeouts is configuration only: Port never returns it.
			ImportStateVerifyIgnore: []string{"timeouts"},
		},
		{
			ResourceName:      aiSkillAccResource,
			ImportState:       true,
			ImportStateKind:   resource.ImportBlockWithID,
			ImportStateIdFunc: testAccAiSkillImportID(aiSkillAccResource),
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionNoop)},
			},
		},
		{
			ResourceName:      aiSkillAccResource,
			ImportState:       true,
			ImportStateKind:   resource.ImportBlockWithResourceIdentity,
			ImportStateIdFunc: testAccAiSkillImportID(aiSkillAccResource),
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionNoop)},
			},
		},
		{
			ResourceName:  aiSkillAccResource,
			ImportState:   true,
			ImportStateId: missing,
			ExpectError:   regexp.MustCompile(regexp.QuoteMeta(missing)),
		},
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps:                    steps,
	})
}

func TestAccAiSkill_existing(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	existing := acctest.RandomWithPrefix("tf-acc-ai-skill")
	other := acctest.RandomWithPrefix("tf-acc-ai-skill")
	testAccAiSkillCreateEntity(t, f, existing, map[string]any{"license": "MIT"})

	unchanged := func() error {
		e, err := portacctest.NewPortClient().GetAISkill(context.Background(), existing)
		if err != nil {
			return fmt.Errorf("reading the pre-existing AI skill %q: %w", existing, err)
		}
		if e.Properties.Description != "created outside Terraform" || e.Properties.License != "MIT" {
			return fmt.Errorf("the pre-existing AI skill %q was changed: %+v", existing, e.Properties)
		}
		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(unchanged),
		Steps: []resource.TestStep{
			{
				Config:      testAccAiSkillConfig(existing, existing, "must not overwrite"),
				ExpectError: regexp.MustCompile(`(?s)already\s+exists.*import`),
			},
			{
				// A second apply keeps the state non-empty, so CheckDestroy runs and proves the entity is unchanged.
				Config: testAccAiSkillConfig(other, other, "Another skill"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error { return unchanged() },
			},
		},
	})
}

func TestAccAiSkill_validation(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	valid := "tf-acc-ai-skill-validation"

	invalidID := func(identifier string) resource.TestStep {
		return resource.TestStep{
			Config:      testAccAiSkillConfig(identifier, valid, "Valid description"),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile("Invalid AI skill identifier"),
		}
	}
	invalid := func(name, description, pattern string, extra ...string) resource.TestStep {
		return resource.TestStep{
			Config:      testAccAiSkillConfig(valid, name, description, extra...),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(pattern),
		}
	}
	atLeastOneElement := `(?s)at\s+least\s+1\s+elements`
	nonEmptyString := `(?s)string\s+length\s+must\s+be\s+at\s+least\s+1`
	between := func(lo, hi int) string {
		return fmt.Sprintf(`(?s)string\s+length\s+must\s+be\s+between\s+%d\s+and\s+%d`, lo, hi)
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			invalidID(".."),
			invalidID("tf-acc,comma"),
			invalidID(strings.Repeat("a", 1001)),
			invalid("Bad_Name", "Valid description", `(?s)lowercase\s+letters\s+and\s+digits`),
			invalid(strings.Repeat("a", 65), "Valid description", between(1, 64)),
			invalid(valid, "", between(1, 1024)),
			invalid(valid, strings.Repeat("d", 1025), between(1, 1024)),
			invalid(valid, "Valid description", between(1, 500), fmt.Sprintf("  compatibility = %q", strings.Repeat("c", 501))),
			invalid(valid, "Valid description", atLeastOneElement, "  teams = []"),
			invalid(valid, "Valid description", atLeastOneElement, "  files = []"),
			invalid(valid, "Valid description", nonEmptyString, "  files = [{ path = \"\", content = \"x\" }]"),
			invalid(valid, "Valid description", `(?s)attribute\s+"content"\s+is\s+required`, "  files = [{ path = \"a.md\" }]"),
			invalid(valid, "Valid description", "Invalid AI skill metadata", "  metadata = \"[]\""),
			invalid(valid, "Valid description", "Invalid AI skill metadata", "  metadata = \"{}\""),
			invalid(valid, "Valid description", "Invalid JSON String Value", "  metadata = \"not json\""),
			invalid(valid, "Valid description", nonEmptyString, "  title = \"\""),
			invalid(valid, "Valid description", nonEmptyString, "  license = \"\""),
			invalid(valid, "Valid description", nonEmptyString, "  instructions = \"\""),
			invalid(valid, "Valid description", nonEmptyString, "  allowed_tools = \"\""),
		},
	})
}

// TestAccAiSkill_importUnconfigured imports a skill that carries values the configuration does not set. The plan
// shows their removal and the apply clears them, so the plan says what the apply does.
func TestAccAiSkill_importUnconfigured(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	identifier := acctest.RandomWithPrefix("tf-acc-ai-skill")
	testAccAiSkillCreateEntity(t, f, identifier, map[string]any{"license": "MIT", "instructions": "Written outside Terraform."})
	config := testAccAiSkillConfig(identifier, identifier, "created outside Terraform")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       aiSkillAccResource,
				ImportState:        true,
				ImportStateKind:    resource.ImportCommandWithID,
				ImportStateId:      identifier,
				ImportStatePersist: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("license"), knownvalue.Null()),
					statecheck.ExpectKnownValue(aiSkillAccResource, tfjsonpath.New("instructions"), knownvalue.Null()),
				},
				PostApplyFunc: func() {
					p := testAccAiSkillGet(t, identifier).Properties
					if p.License != "" || p.Instructions != "" {
						t.Errorf("license and instructions must be cleared by the apply: %+v", p)
					}
				},
			},
		},
	})
}

// TestAccAiSkill_blueprintSchema reads the _ai_skill blueprint (test code only, read-only) and fails loudly when
// the Open Beta data model drifts from the property set the resource manages.
func TestAccAiSkill_blueprintSchema(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	identifier := acctest.RandomWithPrefix("tf-acc-ai-skill")

	managedTypes := map[string]string{
		"name": "string", "description": "string", "instructions": "string", "license": "string",
		"compatibility": "string", "allowed_tools": "string", "metadata": "object", "files": "array",
		"expose_through_port_ai": "boolean", "expose_through_port_mcp": "boolean",
	}
	checkBlueprint := func(*terraform.State) error {
		raw, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, "/v1/blueprints/_ai_skill", nil)
		if err != nil {
			return fmt.Errorf("reading the _ai_skill blueprint: %w", err)
		}
		var doc struct {
			Blueprint struct {
				Schema struct {
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
					Required []string `json:"required"`
				} `json:"schema"`
			} `json:"blueprint"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("decoding the _ai_skill blueprint: %w", err)
		}
		for _, key := range doc.Blueprint.Schema.Required {
			if key != "name" && key != "description" {
				return fmt.Errorf("the _ai_skill blueprint now requires %q, which the provider does not set: the data model changed", key)
			}
		}
		for key, want := range managedTypes {
			got, ok := doc.Blueprint.Schema.Properties[key]
			if !ok {
				return fmt.Errorf("the _ai_skill blueprint no longer has the managed property %q: the data model changed", key)
			}
			if got.Type != want {
				return fmt.Errorf("the managed property %q is now of type %q, the provider expects %q: the data model changed", key, got.Type, want)
			}
		}
		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config: testAccAiSkillConfig(identifier, identifier, "Blueprint schema check"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: checkBlueprint,
			},
		},
	})
}

func TestAccAiSkillDataSource_basic(t *testing.T) {
	testAccAiSkillPreCheck(t)
	f := newAiSkillAccFixtures(t)
	team := testAccAiSkillCreateTeam(t, f)
	identifier := acctest.RandomWithPrefix("tf-acc-ai-skill")
	missing := acctest.RandomWithPrefix("tf-acc-ai-skill-missing")
	dataSource := "data.port_ai_skill.test"

	withData := testAccAiSkillConfig(identifier, identifier, "Read by the data source",
		"  title         = \"Data source skill\"",
		fmt.Sprintf("  teams         = [%q]", team),
		"  instructions  = \"Instructions read by the data source.\"",
		"  license       = \"Apache-2.0\"",
		"  metadata      = jsonencode({ version = \"1.0\" })",
		"  files = [",
		"    { path = \"a.md\", content = \"First\" },",
		"    { path = \"b.md\", content = \"Second\" },",
		"  ]",
		"  expose_through_port_ai = false",
	) + "\ndata \"port_ai_skill\" \"test\" {\n  identifier = port_ai_skill.test.identifier\n}\n"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccAiSkillPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config:      "provider \"port\" {}\n\ndata \"port_ai_skill\" \"test\" {\n  identifier = " + fmt.Sprintf("%q", missing) + "\n}\n",
				ExpectError: regexp.MustCompile(regexp.QuoteMeta(missing)),
			},
			{
				Config: withData,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(aiSkillAccResource, plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("name"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("description"), knownvalue.StringExact("Read by the data source")),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("title"), knownvalue.StringExact("Data source skill")),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("teams"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(team)})),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("instructions"), knownvalue.StringExact("Instructions read by the data source.")),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("license"), knownvalue.StringExact("Apache-2.0")),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("metadata"), knownvalue.StringExact(`{"version":"1.0"}`)),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("files"), knownvalue.ListExact([]knownvalue.Check{
						knownvalue.ObjectExact(map[string]knownvalue.Check{"path": knownvalue.StringExact("a.md"), "content": knownvalue.StringExact("First")}),
						knownvalue.ObjectExact(map[string]knownvalue.Check{"path": knownvalue.StringExact("b.md"), "content": knownvalue.StringExact("Second")}),
					})),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("expose_through_port_ai"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("expose_through_port_mcp"), knownvalue.Bool(true)),
				},
			},
		},
	})
}
