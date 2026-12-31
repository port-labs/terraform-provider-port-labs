// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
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

const mcpServerAccResource = "port_mcp_server.test"

// mcpServerAccFixtures are objects created outside Terraform with the ticket's own client. Each is removed by
// t.Cleanup and again by CheckDestroy, because plugin-testing skips CheckDestroy when the state is empty.
type mcpServerAccFixtures struct {
	mu       sync.Mutex
	cleanups []func()
}

func (f *mcpServerAccFixtures) add(cleanup func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, cleanup)
}

func (f *mcpServerAccFixtures) cleanup() {
	f.mu.Lock()
	pending := f.cleanups
	f.cleanups = nil
	f.mu.Unlock()
	for _, fn := range pending {
		fn()
	}
}

func newMcpServerAccFixtures(t *testing.T) *mcpServerAccFixtures {
	t.Helper()
	f := &mcpServerAccFixtures{}
	t.Cleanup(f.cleanup)
	return f
}

// testAccMcpServerCreateTeam creates a team that the MCP server under test can name in teams and returns its
// identifier. Port matches teams on the identifier of the _team entity, which it derives from the team name by
// turning hyphens into underscores, so the name has no hyphens and name and identifier are the same string.
func testAccMcpServerCreateTeam(t *testing.T, f *mcpServerAccFixtures) string {
	t.Helper()
	name := strings.ReplaceAll(acctest.RandomWithPrefix("tf-acc-mcp-server"), "-", "_")
	c := portacctest.NewPortClient()
	if _, err := c.Do(context.Background(), http.MethodPost, "/v1/teams", map[string]any{"name": name, "description": "Terraform acceptance test team"}); err != nil {
		t.Fatalf("creating fixture team %q: %v", name, err)
	}
	f.add(func() { _, _ = c.Do(context.Background(), http.MethodDelete, "/v1/teams/"+url.PathEscape(name), nil) })
	return name
}

// testAccMcpServerCreateSecret creates an organization secret that headers and OAuth fields can reference.
func testAccMcpServerCreateSecret(t *testing.T, f *mcpServerAccFixtures) string {
	t.Helper()
	name := strings.ToUpper(strings.ReplaceAll(acctest.RandomWithPrefix("tf-acc-mcp-server"), "-", "_"))
	c := portacctest.NewPortClient()
	if _, err := c.Do(context.Background(), http.MethodPost, "/v1/organization/secrets", map[string]any{
		"secretName": name, "secretValue": "tf-acc-not-a-secret", "description": "Terraform acceptance test secret",
	}); err != nil {
		t.Fatalf("creating fixture secret %q: %v", name, err)
	}
	f.add(func() {
		_, _ = c.Do(context.Background(), http.MethodDelete, "/v1/organization/secrets/"+url.PathEscape(name), nil)
	})
	return name
}

// testAccMcpServerCreateEntity creates an MCP server outside Terraform.
func testAccMcpServerCreateEntity(t *testing.T, f *mcpServerAccFixtures, identifier, serverURL, description string) {
	t.Helper()
	c := portacctest.NewPortClient()
	_, err := c.CreateMCPServer(context.Background(), map[string]any{
		"identifier": identifier,
		"properties": map[string]any{"url": serverURL, "description": description},
	})
	if err != nil {
		t.Fatalf("creating fixture MCP server %q: %v", identifier, err)
	}
	f.add(func() { _ = testAccDeleteMcpServer(identifier) })
}

// testAccDeleteMcpServer deletes an MCP server out of band; a missing one is not an error.
func testAccDeleteMcpServer(identifier string) error {
	err := portacctest.NewPortClient().DeleteMCPServer(context.Background(), identifier)
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		return err
	}
	return nil
}

func testAccMcpServerPreCheck(t *testing.T) {
	t.Helper()
	portacctest.PreCheck(t)
}

// testAccCheckMcpServerDestroy expects every port_mcp_server in state to be gone from Port.
func testAccCheckMcpServerDestroy(s *terraform.State) error {
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_mcp_server" {
			continue
		}
		identifier := rs.Primary.Attributes["identifier"]
		_, err := c.GetMCPServer(context.Background(), identifier)
		if err == nil {
			return fmt.Errorf("port_mcp_server %q still exists in Port", identifier)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking port_mcp_server %q: %w", identifier, err)
		}
	}
	return nil
}

// checkDestroy runs the destroy check and any extra checks, then removes the fixtures.
func (f *mcpServerAccFixtures) checkDestroy(extra ...func() error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		defer f.cleanup()
		if err := testAccCheckMcpServerDestroy(s); err != nil {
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

func testAccMcpServerImportID(resourceName string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", resourceName)
		}
		return rs.Primary.Attributes["identifier"], nil
	}
}

func testAccMcpServerURL(suffix string) string {
	return fmt.Sprintf("https://%s.example.com/mcp", suffix)
}

// testAccMcpServerSecretRef is an HCL string holding a reference to an organization secret.
func testAccMcpServerSecretRef(secretName string) string {
	return "\"{{ .secrets[\\\"" + secretName + "\\\"] }}\""
}

// testAccMcpServerSecretRefValue is the value Port stores for testAccMcpServerSecretRef.
func testAccMcpServerSecretRefValue(secretName string) string {
	return "{{ .secrets[\"" + secretName + "\"] }}"
}

func testAccMcpServerConfig(identifier, serverURL string, extra ...string) string {
	lines := []string{
		"provider \"port\" {}",
		"",
		"resource \"port_mcp_server\" \"test\" {",
		fmt.Sprintf("  identifier = %q", identifier),
		fmt.Sprintf("  url        = %q", serverURL),
	}
	lines = append(lines, extra...)
	lines = append(lines, "}")
	return strings.Join(lines, "\n") + "\n"
}

func TestAccPortMcpServer_basic(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	team := testAccMcpServerCreateTeam(t, f)
	secret := testAccMcpServerCreateSecret(t, f)
	identifier := acctest.RandomWithPrefix("tf-acc-mcp-server")
	serverURL := testAccMcpServerURL(identifier)
	ref := testAccMcpServerSecretRef(secret)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				// Minimal configuration, without title or icon: Port must not fill values that were not configured.
				Config: testAccMcpServerConfig(identifier, serverURL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("url"), knownvalue.StringExact(serverURL)),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("title"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("icon"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("description"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("headers"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("oauth_config"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("allowed_tools"), knownvalue.SetSizeExact(0)),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("exposed"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("created_at"), knownvalue.NotNull()),
					statecheck.ExpectIdentity(mcpServerAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
				},
			},
			{
				Config: testAccMcpServerConfig(identifier, serverURL,
					"  title       = \"Acceptance MCP server\"",
					"  icon        = \"Server\"",
					"  description = \"Created by the acceptance test\"",
					fmt.Sprintf("  teams       = [%q]", team),
					fmt.Sprintf("  headers     = { Authorization = %s }", ref),
					"  allowed_tools = [\"^read_.*\"]",
					"  exposed       = false",
					"  oauth_config = {",
					"    scope      = \"read\"",
					"    grant_type = \"client_credentials\"",
					"  }",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("title"), knownvalue.StringExact("Acceptance MCP server")),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("teams"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(team)})),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("headers"),
						knownvalue.MapExact(map[string]knownvalue.Check{"Authorization": knownvalue.StringExact(testAccMcpServerSecretRefValue(secret))})),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("oauth_config").AtMapKey("grant_type"), knownvalue.StringExact("client_credentials")),
					statecheck.ExpectIdentity(mcpServerAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
				},
			},
			{
				ResourceName:                         mcpServerAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateIdFunc:                    testAccMcpServerImportID(mcpServerAccResource),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				// timeouts is configuration only: Port never returns it.
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			{
				ResourceName:      mcpServerAccResource,
				ImportState:       true,
				ImportStateKind:   resource.ImportBlockWithID,
				ImportStateIdFunc: testAccMcpServerImportID(mcpServerAccResource),
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:      mcpServerAccResource,
				ImportState:       true,
				ImportStateKind:   resource.ImportBlockWithResourceIdentity,
				ImportStateIdFunc: testAccMcpServerImportID(mcpServerAccResource),
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortMcpServer_update(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	teamA := testAccMcpServerCreateTeam(t, f)
	teamB := testAccMcpServerCreateTeam(t, f)
	secret := testAccMcpServerCreateSecret(t, f)
	identifier := acctest.RandomWithPrefix("tf-acc-mcp-server")
	serverURL := testAccMcpServerURL(identifier)
	otherURL := testAccMcpServerURL(identifier + "-v2")
	ref := testAccMcpServerSecretRef(secret)

	get := func() *portclient.MCPServerEntity {
		e, err := portacctest.NewPortClient().GetMCPServer(context.Background(), identifier)
		if err != nil {
			t.Errorf("reading %q out of band: %v", identifier, err)
			return &portclient.MCPServerEntity{}
		}
		return e
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config: testAccMcpServerConfig(identifier, serverURL,
					"  title       = \"Acceptance MCP server\"",
					"  description = \"Before\"",
					fmt.Sprintf("  teams       = [%q]", teamA),
					fmt.Sprintf("  headers     = { Authorization = %s, X-Remove = %s }", ref, ref),
					"  allowed_tools = [\"^read_.*\", \"^list_.*\"]",
					"  exposed       = false",
					"  oauth_config = {",
					fmt.Sprintf("    client_id     = %s", ref),
					fmt.Sprintf("    client_secret = %s", ref),
					"    scope         = \"read\"",
					"    grant_type    = \"client_credentials\"",
					"  }",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testAccMcpServerConfig(identifier, otherURL,
					"  title       = \"Acceptance MCP server\"",
					"  description = \"After\"",
					fmt.Sprintf("  teams       = [%q]", teamB),
					fmt.Sprintf("  headers     = { Authorization = %s }", ref),
					"  allowed_tools = [\"^read_.*\"]",
					"  exposed       = true",
					"  oauth_config = {",
					fmt.Sprintf("    client_id     = %s", ref),
					fmt.Sprintf("    client_secret = %s", ref),
					"    grant_type    = \"client_credentials\"",
					"  }",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("url"), knownvalue.StringExact(otherURL)),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("exposed"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("teams"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(teamB)})),
				},
				// G3: a removed header key and a removed OAuth scope must be gone in Port.
				PostApplyFunc: func() {
					e := get()
					if _, ok := e.Properties.Headers["X-Remove"]; ok {
						t.Errorf("header X-Remove survived the update: %v", e.Properties.Headers)
					}
					if e.Properties.OAuthConfig != nil && e.Properties.OAuthConfig.Scope != nil && *e.Properties.OAuthConfig.Scope != "" {
						t.Errorf("oauth_config.scope survived the update: %q", *e.Properties.OAuthConfig.Scope)
					}
				},
			},
			{
				// F-1: grant_type is removed from the configuration while scope changes in the same apply. Port
				// replaces the whole oauth_config object, so the provider must send the stored grant_type again.
				Config: testAccMcpServerConfig(identifier, otherURL,
					"  title       = \"Acceptance MCP server\"",
					"  description = \"After\"",
					fmt.Sprintf("  teams       = [%q]", teamB),
					fmt.Sprintf("  headers     = { Authorization = %s }", ref),
					"  allowed_tools = [\"^read_.*\"]",
					"  exposed       = true",
					"  oauth_config = {",
					fmt.Sprintf("    client_id     = %s", ref),
					fmt.Sprintf("    client_secret = %s", ref),
					"    scope         = \"write\"",
					"  }",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("oauth_config").AtMapKey("grant_type"), knownvalue.StringExact("client_credentials")),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("oauth_config").AtMapKey("scope"), knownvalue.StringExact("write")),
				},
				PostApplyFunc: func() {
					e := get()
					if e.Properties.OAuthConfig == nil || e.Properties.OAuthConfig.GrantType == nil || *e.Properties.OAuthConfig.GrantType != "client_credentials" {
						t.Errorf("oauth_config.grant_type was lost when scope changed: %+v", e.Properties.OAuthConfig)
					}
					if e.Properties.OAuthConfig == nil || e.Properties.OAuthConfig.Scope == nil || *e.Properties.OAuthConfig.Scope != "write" {
						t.Errorf("oauth_config.scope was not updated: %+v", e.Properties.OAuthConfig)
					}
				},
			},
			{
				Config: testAccMcpServerConfig(identifier, otherURL,
					"  allowed_tools = []",
					"  exposed       = false",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("title"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("description"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("teams"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("headers"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("oauth_config"), knownvalue.Null()),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("allowed_tools"), knownvalue.SetSizeExact(0)),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("exposed"), knownvalue.Bool(false)),
				},
				// G3: removed Optional values are cleared in Port.
				PostApplyFunc: func() {
					e := get()
					if e.Properties.Description != nil && *e.Properties.Description != "" {
						t.Errorf("description was not cleared: %q", *e.Properties.Description)
					}
					if len(e.Properties.Headers) != 0 || e.Properties.OAuthConfig != nil || len(e.Team) != 0 || len(e.Properties.AllowedTools) != 0 {
						t.Errorf("headers, oauth_config, team or allowed_tools were not cleared: %+v", e)
					}
				},
			},
		},
	})
}

func TestAccPortMcpServer_disappears(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	identifier := acctest.RandomWithPrefix("tf-acc-mcp-server")
	sibling := acctest.RandomWithPrefix("tf-acc-mcp-server-sibling")
	serverURL := testAccMcpServerURL(identifier)
	testAccMcpServerCreateEntity(t, f, sibling, testAccMcpServerURL(sibling), "sibling that destroy must not touch")
	config := testAccMcpServerConfig(identifier, serverURL, "  title = \"Disappears\"")

	deleteOutOfBand := func() {
		if err := testAccDeleteMcpServer(identifier); err != nil {
			t.Fatalf("deleting %q out of band: %v", identifier, err)
		}
	}
	siblingStillThere := func() error {
		if _, err := portacctest.NewPortClient().GetMCPServer(context.Background(), sibling); err != nil {
			return fmt.Errorf("destroy removed the sibling MCP server %q: %w", sibling, err)
		}
		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(siblingStillThere),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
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
						plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Deleted again before the final destroy: destroying a missing MCP server must succeed.
				PreConfig:          deleteOutOfBand,
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccPortMcpServer_identifierReplace(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	first := acctest.RandomWithPrefix("tf-acc-mcp-server")
	second := acctest.RandomWithPrefix("tf-acc-mcp-server")
	serverURL := testAccMcpServerURL(first)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config: testAccMcpServerConfig(first, serverURL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testAccMcpServerConfig(second, serverURL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error {
					c := portacctest.NewPortClient()
					if _, err := c.GetMCPServer(context.Background(), first); !errors.Is(err, portclient.ErrNotFound) {
						return fmt.Errorf("the old MCP server %q must be gone, got %w", first, err)
					}
					if _, err := c.GetMCPServer(context.Background(), second); err != nil {
						return fmt.Errorf("the new MCP server %q must exist: %w", second, err)
					}
					return nil
				},
			},
		},
	})
}

func TestAccPortMcpServer_identifierWithSeparators(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	base := acctest.RandomWithPrefix("tf-acc-mcp-server")
	identifier := base + ":team/x"
	missing := base + "-missing:none/x"
	serverURL := testAccMcpServerURL(base)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config: testAccMcpServerConfig(identifier, serverURL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectIdentity(mcpServerAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
				},
			},
			{
				ResourceName:                         mcpServerAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateIdFunc:                    testAccMcpServerImportID(mcpServerAccResource),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				// timeouts is configuration only: Port never returns it.
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			{
				ResourceName:      mcpServerAccResource,
				ImportState:       true,
				ImportStateKind:   resource.ImportBlockWithID,
				ImportStateIdFunc: testAccMcpServerImportID(mcpServerAccResource),
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:      mcpServerAccResource,
				ImportState:       true,
				ImportStateKind:   resource.ImportBlockWithResourceIdentity,
				ImportStateIdFunc: testAccMcpServerImportID(mcpServerAccResource),
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:  mcpServerAccResource,
				ImportState:   true,
				ImportStateId: missing,
				ExpectError:   regexp.MustCompile(regexp.QuoteMeta(missing)),
			},
		},
	})
}

func TestAccPortMcpServer_existing(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	existing := acctest.RandomWithPrefix("tf-acc-mcp-server")
	other := acctest.RandomWithPrefix("tf-acc-mcp-server")
	existingURL := testAccMcpServerURL(existing)
	testAccMcpServerCreateEntity(t, f, existing, existingURL, "created outside Terraform")

	unchanged := func() error {
		e, err := portacctest.NewPortClient().GetMCPServer(context.Background(), existing)
		if err != nil {
			return fmt.Errorf("reading the pre-existing MCP server %q: %w", existing, err)
		}
		if e.Properties.URL != existingURL || e.Properties.Description == nil || *e.Properties.Description != "created outside Terraform" {
			return fmt.Errorf("the pre-existing MCP server %q was changed: %+v", existing, e.Properties)
		}
		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(unchanged),
		Steps: []resource.TestStep{
			{
				Config:      testAccMcpServerConfig(existing, testAccMcpServerURL(existing+"-other"), "  description = \"must not overwrite\""),
				ExpectError: regexp.MustCompile(`(?s)already\s+exists.*import`),
			},
			{
				// A second apply keeps the state non-empty, so CheckDestroy runs and proves the entity is unchanged.
				Config: testAccMcpServerConfig(other, testAccMcpServerURL(other)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error { return unchanged() },
			},
		},
	})
}

func TestAccPortMcpServer_validation(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	valid := "tf-acc-mcp-server-validation"
	serverURL := testAccMcpServerURL(valid)

	invalid := func(identifier, pattern string, extra ...string) resource.TestStep {
		return resource.TestStep{
			Config:      testAccMcpServerConfig(identifier, serverURL, extra...),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(pattern),
		}
	}
	atLeastOneElement := `(?s)at\s+least\s+1\s+elements`
	nonEmptyString := `(?s)string\s+length\s+must\s+be\s+at\s+least\s+1`

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			invalid("..", "Invalid MCP server identifier"),
			invalid("tf-acc,comma", "Invalid MCP server identifier"),
			invalid(strings.Repeat("a", 1001), "Invalid MCP server identifier"),
			{
				Config:      testAccMcpServerConfig(valid, "not-a-url"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("Invalid MCP server URL"),
			},
			invalid(valid, `(?s)must\s+be\s+one\s+of`, "  oauth_config = { grant_type = \"password\" }"),
			invalid(valid, atLeastOneElement, "  teams = []"),
			invalid(valid, atLeastOneElement, "  headers = {}"),
			invalid(valid, nonEmptyString, "  headers = { X-Empty = \"\" }"),
			invalid(valid, nonEmptyString, "  allowed_tools = [\"\"]"),
			invalid(valid, "Empty oauth_config", "  oauth_config = {}"),
			invalid(valid, nonEmptyString, "  title = \"\""),
		},
	})
}

func TestAccPortMcpServer_secretValues(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	secret := testAccMcpServerCreateSecret(t, f)
	identifier := acctest.RandomWithPrefix("tf-acc-mcp-server")
	serverURL := testAccMcpServerURL(identifier)
	plain := "tf-acc-not-a-secret-" + acctest.RandString(8)
	ref := testAccMcpServerSecretRef(secret)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				// G2: Port returns plaintext values as written, so the empty plan after refresh proves there is no masking.
				Config: testAccMcpServerConfig(identifier, serverURL,
					fmt.Sprintf("  headers = { Authorization = %q }", plain),
					"  oauth_config = {",
					fmt.Sprintf("    client_id     = %q", plain+"-id"),
					fmt.Sprintf("    client_secret = %q", plain+"-secret"),
					"  }",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("headers"),
						knownvalue.MapExact(map[string]knownvalue.Check{"Authorization": knownvalue.StringExact(plain)})),
				},
			},
			{
				Config: testAccMcpServerConfig(identifier, serverURL,
					fmt.Sprintf("  headers = { Authorization = %s }", ref),
					"  oauth_config = {",
					fmt.Sprintf("    client_id     = %s", ref),
					fmt.Sprintf("    client_secret = %s", ref),
					"  }",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("headers"),
						knownvalue.MapExact(map[string]knownvalue.Check{"Authorization": knownvalue.StringExact(testAccMcpServerSecretRefValue(secret))})),
					statecheck.ExpectKnownValue(mcpServerAccResource, tfjsonpath.New("oauth_config").AtMapKey("client_id"), knownvalue.StringExact(testAccMcpServerSecretRefValue(secret))),
				},
			},
		},
	})
}

func TestAccPortMcpServerDataSource_basic(t *testing.T) {
	testAccMcpServerPreCheck(t)
	f := newMcpServerAccFixtures(t)
	secret := testAccMcpServerCreateSecret(t, f)
	identifier := acctest.RandomWithPrefix("tf-acc-mcp-server")
	serverURL := testAccMcpServerURL(identifier)
	missing := acctest.RandomWithPrefix("tf-acc-mcp-server-missing")
	dataSource := "data.port_mcp_server.test"

	withData := testAccMcpServerConfig(identifier, serverURL,
		"  title         = \"Data source MCP server\"",
		"  description   = \"Read by the data source\"",
		"  allowed_tools = [\"^read_.*\"]",
		"  exposed       = false",
		fmt.Sprintf("  headers       = { Authorization = %s }", testAccMcpServerSecretRef(secret)),
		"  oauth_config = {",
		fmt.Sprintf("    client_id  = %s", testAccMcpServerSecretRef(secret)),
		"    scope      = \"read\"",
		"    grant_type = \"client_credentials\"",
		"  }",
	) + "\ndata \"port_mcp_server\" \"test\" {\n  identifier = port_mcp_server.test.identifier\n}\n"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccMcpServerPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(),
		Steps: []resource.TestStep{
			{
				Config:      "provider \"port\" {}\n\ndata \"port_mcp_server\" \"test\" {\n  identifier = " + fmt.Sprintf("%q", missing) + "\n}\n",
				ExpectError: regexp.MustCompile(regexp.QuoteMeta(missing)),
			},
			{
				Config: withData,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(mcpServerAccResource, plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("url"), knownvalue.StringExact(serverURL)),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("title"), knownvalue.StringExact("Data source MCP server")),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("description"), knownvalue.StringExact("Read by the data source")),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("allowed_tools"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("^read_.*")})),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("exposed"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("oauth_config").AtMapKey("grant_type"), knownvalue.StringExact("client_credentials")),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("oauth_config").AtMapKey("scope"), knownvalue.StringExact("read")),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(dataSource, "headers"),
					resource.TestCheckNoResourceAttr(dataSource, "oauth_config.client_id"),
					resource.TestCheckNoResourceAttr(dataSource, "oauth_config.client_secret"),
				),
			},
		},
	})
}
