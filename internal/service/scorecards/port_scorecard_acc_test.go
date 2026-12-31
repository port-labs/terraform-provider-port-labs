// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/compare"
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

const scorecardAccResource = "port_scorecard.test"

const scorecardAccProvider = `
provider "port" {}
`

// scorecardAccOwnerCondition is jsonencode()d by Terraform with sorted keys, so its string form is the state value too.
const (
	scorecardAccOwnerCondition = `jsonencode({ property = "$team", operator = "isNotEmpty" })`
	scorecardAccOwnerJSON      = `{"operator":"isNotEmpty","property":"$team"}`
)

// scorecardAccPreCheck fails, instead of skipping, when credentials are missing: plugin-testing already skips the
// whole test when TF_ACC is unset, so reaching this point means the test must run.
func scorecardAccPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("PORT_TOKEN") == "" && (os.Getenv("PORT_CLIENT_ID") == "" || os.Getenv("PORT_CLIENT_SECRET") == "") {
		t.Fatal("Port credentials missing: set PORT_CLIENT_ID and PORT_CLIENT_SECRET, or PORT_TOKEN")
	}
}

func scorecardAccContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// scorecardAccCall performs a raw Port API call with the ticket's own client and returns the decoded JSON object.
func scorecardAccCall(method, path string, body any) (map[string]any, error) {
	ctx, cancel := scorecardAccContext()
	defer cancel()
	raw, err := portacctest.NewPortClient().Do(ctx, method, path, body)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	out := map[string]any{}
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s %s: decoding response: %w", method, path, err)
	}
	return out, nil
}

// scorecardAccFixture creates the blueprint a test owns. The cleanup is registered before the first API call, deletes every
// scorecard left on the blueprint and then the blueprint, so a partly successful test cannot leave a permanent fixture.
// A rich blueprint has properties and a self relation that conditions can refer to.
func scorecardAccFixture(t *testing.T, blueprint string, rich bool) {
	t.Helper()
	scorecardAccPreCheck(t)
	t.Cleanup(func() {
		ctx, cancel := scorecardAccContext()
		defer cancel()
		c := portacctest.NewPortClient()
		cards, err := c.ListScorecards(ctx, blueprint)
		if err != nil && !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("listing scorecards of %s for cleanup: %v", blueprint, err)
		}
		for _, card := range cards {
			if err := c.DeleteScorecard(ctx, blueprint, card.Identifier); err != nil {
				t.Errorf("cleaning up scorecard %s/%s: %v", blueprint, card.Identifier, err)
			}
		}
		if err := c.DeleteBlueprint(ctx, blueprint); err != nil {
			t.Errorf("cleaning up blueprint %s: %v", blueprint, err)
		}
	})
	if !rich {
		ctx, cancel := scorecardAccContext()
		defer cancel()
		if err := portacctest.NewPortClient().CreateBlueprint(ctx, blueprint, "Terraform scorecard acceptance fixture"); err != nil {
			t.Fatalf("creating blueprint fixture %s: %v", blueprint, err)
		}
		return
	}
	body := map[string]any{
		"identifier": blueprint,
		"title":      "Terraform scorecard acceptance fixture",
		"schema": map[string]any{"properties": map[string]any{
			"count":   map[string]any{"type": "number", "title": "Count"},
			"kind":    map[string]any{"type": "string", "title": "Kind"},
			"active":  map[string]any{"type": "boolean", "title": "Active"},
			"tags":    map[string]any{"type": "array", "title": "Tags", "items": map[string]any{"type": "string"}},
			"started": map[string]any{"type": "string", "format": "date-time", "title": "Started"},
		}},
		"relations": map[string]any{"parent": map[string]any{"title": "Parent", "target": blueprint, "many": false, "required": false}},
	}
	if _, err := scorecardAccCall(http.MethodPost, "/v1/blueprints", body); err != nil {
		t.Fatalf("creating rich blueprint fixture %s: %v", blueprint, err)
	}
}

func scorecardAccCheckDestroy(s *terraform.State) error {
	ctx, cancel := scorecardAccContext()
	defer cancel()
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_scorecard" {
			continue
		}
		blueprint, identifier := rs.Primary.Attributes["blueprint"], rs.Primary.Attributes["identifier"]
		if blueprint == "" || identifier == "" {
			return errors.New("scorecard state is missing blueprint or identifier")
		}
		_, err := c.GetScorecard(ctx, blueprint, identifier)
		if err == nil {
			return fmt.Errorf("scorecard %s/%s still exists", blueprint, identifier)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking scorecard %s/%s: %w", blueprint, identifier, err)
		}
	}
	return nil
}

// scorecardAccGone is a check that the scorecard no longer exists in Port.
func scorecardAccGone(blueprint, identifier string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := scorecardAccContext()
		defer cancel()
		_, err := portacctest.NewPortClient().GetScorecard(ctx, blueprint, identifier)
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("scorecard %s/%s should not exist: %w", blueprint, identifier, err)
		}
		return nil
	}
}

type scorecardAccRuleSpec struct {
	ID          string
	Title       string
	Level       string
	Combinator  string
	Description string
	Extra       string
	Conditions  []string
}

func (r scorecardAccRuleSpec) hcl() string {
	level, combinator, conditions := r.Level, r.Combinator, r.Conditions
	if level == "" {
		level = "Gold"
	}
	if combinator == "" {
		combinator = "and"
	}
	if len(conditions) == 0 {
		conditions = []string{scorecardAccOwnerCondition}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "    {\n      identifier = %q\n      title      = %q\n      level      = %q\n", r.ID, r.Title, level)
	if r.Description != "" {
		fmt.Fprintf(&b, "      description = %q\n", r.Description)
	}
	if r.Extra != "" {
		b.WriteString(r.Extra + "\n")
	}
	fmt.Fprintf(&b, "      query = {\n        combinator = %q\n        conditions = [\n", combinator)
	for _, c := range conditions {
		b.WriteString("          " + c + ",\n")
	}
	b.WriteString("        ]\n      }\n    }")
	return b.String()
}

func scorecardAccRules(rules ...scorecardAccRuleSpec) string {
	parts := make([]string, 0, len(rules))
	for _, r := range rules {
		parts = append(parts, r.hcl())
	}
	return "  rules = [\n" + strings.Join(parts, ",\n") + "\n  ]"
}

// scorecardAccBlock renders one port_scorecard resource; body holds the optional attributes and the rules.
func scorecardAccBlock(name, blueprint, identifier, title, body string) string {
	return fmt.Sprintf(`
resource "port_scorecard" %q {
  blueprint  = %q
  identifier = %q
  title      = %q
%s
}
`, name, blueprint, identifier, title, body)
}

func scorecardAccConfig(blueprint, identifier, title, body string) string {
	return scorecardAccProvider + scorecardAccBlock("test", blueprint, identifier, title, body)
}

func scorecardAccDefaultRules() string {
	return scorecardAccRules(scorecardAccRuleSpec{ID: "has_owner", Title: "Has an owner"})
}

func scorecardAccNull(attribute string) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(scorecardAccResource, tfjsonpath.New(attribute), knownvalue.Null())
}

func TestAccPortScorecard_basic(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard") + ":ci/main"
	importID := blueprint + "," + identifier
	config := scorecardAccConfig(blueprint, identifier, "Basic scorecard", scorecardAccDefaultRules())
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(scorecardAccResource, "blueprint", blueprint),
					resource.TestCheckResourceAttr(scorecardAccResource, "identifier", identifier),
					resource.TestCheckResourceAttr(scorecardAccResource, "title", "Basic scorecard"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.#", "1"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.identifier", "has_owner"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.title", "Has an owner"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.level", "Gold"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.query.combinator", "and"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.query.conditions.0", scorecardAccOwnerJSON),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.#", "4"),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(scorecardAccResource, map[string]knownvalue.Check{
						"blueprint":  knownvalue.StringExact(blueprint),
						"identifier": knownvalue.StringExact(identifier),
					}),
					scorecardAccNull("filter"),
					scorecardAccNull("properties"),
					scorecardAccNull("relations"),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         scorecardAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        importID,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				ResourceName:    scorecardAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   importID,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    scorecardAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortScorecard_update(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	step2Body := `
  filter = {
    combinator = "and"
    conditions = [` + scorecardAccOwnerCondition + `]
  }
  levels = [
    { title = "Low", color = "red" },
    { title = "Mid", color = "orange" },
    { title = "High", color = "green" },
  ]
` + scorecardAccRules(
		scorecardAccRuleSpec{ID: "has_owner", Title: "Has an owner (updated)", Level: "Mid", Combinator: "or", Conditions: []string{
			scorecardAccOwnerCondition, `jsonencode({ property = "$title", operator = "contains", value = "svc" })`}},
		scorecardAccRuleSpec{ID: "has_title", Title: "Has a title", Level: "High", Description: "Second rule",
			Conditions: []string{`jsonencode({ property = "$title", operator = "isNotEmpty" })`}},
	)
	step3Body := scorecardAccRules(scorecardAccRuleSpec{ID: "has_owner", Title: "Has an owner (updated)", Level: "Mid", Combinator: "or", Conditions: []string{
		scorecardAccOwnerCondition, `jsonencode({ property = "$title", operator = "contains", value = "svc" })`}})
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: scorecardAccConfig(blueprint, identifier, "Before", scorecardAccDefaultRules()),
				Check:  resource.TestCheckResourceAttr(scorecardAccResource, "title", "Before"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: scorecardAccConfig(blueprint, identifier, "After", step2Body),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(scorecardAccResource, "title", "After"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.#", "2"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.title", "Has an owner (updated)"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.level", "Mid"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.query.combinator", "or"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.query.conditions.#", "2"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.1.identifier", "has_title"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.1.description", "Second rule"),
					resource.TestCheckResourceAttr(scorecardAccResource, "filter.combinator", "and"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.#", "3"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.0.title", "Low"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.2.color", "green"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Removing filter, a rule and levels from the configuration: the filter is cleared, the rule is gone and the
				// level ladder that is not configured stays as it was.
				Config: scorecardAccConfig(blueprint, identifier, "After", step3Body),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.#", "1"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.#", "3"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.0.title", "Low"),
				),
				ConfigStateChecks: []statecheck.StateCheck{scorecardAccNull("filter")},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortScorecard_replace(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	otherBlueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	first := acctest.RandomWithPrefix("tf-acc-scorecard")
	second := acctest.RandomWithPrefix("tf-acc-scorecard")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			scorecardAccFixture(t, blueprint, false)
			scorecardAccFixture(t, otherBlueprint, false)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: scorecardAccConfig(blueprint, first, "Replace me", scorecardAccDefaultRules()),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: scorecardAccConfig(blueprint, second, "Replace me", scorecardAccDefaultRules()),
				Check:  scorecardAccGone(blueprint, first),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: scorecardAccConfig(otherBlueprint, second, "Replace me", scorecardAccDefaultRules()),
				Check:  scorecardAccGone(blueprint, second),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortScorecard_disappears(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	config := scorecardAccConfig(blueprint, identifier, "Disappearing scorecard", scorecardAccDefaultRules())
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{Config: config, ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			}},
			{
				PreConfig: func() {
					ctx, cancel := scorecardAccContext()
					defer cancel()
					if err := portacctest.NewPortClient().DeleteScorecard(ctx, blueprint, identifier); err != nil {
						t.Fatalf("deleting the scorecard out of band: %v", err)
					}
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccPortScorecard_conflict(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	const outOfBandTitle = "Created out of band"
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					ctx, cancel := scorecardAccContext()
					defer cancel()
					rules := json.RawMessage(`[{"identifier":"has_owner","title":"Has an owner","level":"Gold","query":{"combinator":"and","conditions":[{"property":"$team","operator":"isNotEmpty"}]}}]`)
					if _, err := portacctest.NewPortClient().CreateScorecard(ctx, blueprint, portclient.ScorecardWrite{Identifier: identifier, Title: outOfBandTitle, Rules: rules}); err != nil {
						t.Fatalf("creating the scorecard out of band: %v", err)
					}
				},
				Config:      scorecardAccConfig(blueprint, identifier, "Created by Terraform", scorecardAccDefaultRules()),
				ExpectError: regexp.MustCompile(`(?s)Scorecard already exists.*import`),
			},
			{
				// No silent adoption: the scorecard keeps its title and Terraform tracks nothing.
				PreConfig: func() {
					ctx, cancel := scorecardAccContext()
					defer cancel()
					card, err := portacctest.NewPortClient().GetScorecard(ctx, blueprint, identifier)
					if err != nil {
						t.Fatalf("reading the out-of-band scorecard: %v", err)
					}
					if card.Title != outOfBandTitle {
						t.Fatalf("the out-of-band scorecard was overwritten: title is %q", card.Title)
					}
					if err := portacctest.NewPortClient().DeleteScorecard(ctx, blueprint, identifier); err != nil {
						t.Fatalf("deleting the out-of-band scorecard: %v", err)
					}
				},
				Config:   scorecardAccProvider,
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortScorecard_importInvalid(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	steps := []resource.TestStep{{
		Config: scorecardAccConfig(blueprint, identifier, "Import me", scorecardAccDefaultRules()),
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
			PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
		},
	}}
	for _, id := range []string{blueprint + ":" + identifier, blueprint + "," + identifier + ",x", "," + identifier, blueprint + ","} {
		steps = append(steps, resource.TestStep{
			ResourceName:    scorecardAccResource,
			ImportState:     true,
			ImportStateKind: resource.ImportCommandWithID,
			ImportStateId:   id,
			ExpectError:     regexp.MustCompile(`<blueprint>,<identifier>`),
		})
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps:                    steps,
	})
}

func TestAccPortScorecardDataSource_basic(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	config := scorecardAccConfig(blueprint, identifier, "Data source scorecard", scorecardAccDefaultRules()) + `
data "port_scorecard" "test" {
  blueprint  = port_scorecard.test.blueprint
  identifier = port_scorecard.test.identifier
}
`
	const dataSource = "data.port_scorecard.test"
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{{
			Config: config,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("title"), knownvalue.StringExact("Data source scorecard")),
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("rules"), knownvalue.ListSizeExact(1)),
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("levels"), knownvalue.ListSizeExact(4)),
				statecheck.CompareValuePairs(scorecardAccResource, tfjsonpath.New("title"), dataSource, tfjsonpath.New("title"), compare.ValuesSame()),
				statecheck.CompareValuePairs(scorecardAccResource, tfjsonpath.New("rules"), dataSource, tfjsonpath.New("rules"), compare.ValuesSame()),
				statecheck.CompareValuePairs(scorecardAccResource, tfjsonpath.New("levels"), dataSource, tfjsonpath.New("levels"), compare.ValuesSame()),
			},
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		}},
	})
}

func TestAccPortScorecardDataSource_notFound(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	missing := acctest.RandomWithPrefix("tf-acc-scorecard-missing")
	config := scorecardAccProvider + fmt.Sprintf(`
data "port_scorecard" "missing" {
  blueprint  = %q
  identifier = %q
}
`, blueprint, missing)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile("(?s)" + regexp.QuoteMeta(missing) + ".*" + regexp.QuoteMeta(blueprint)),
		}},
	})
}

// scorecardAccServerObject reads the scorecard object straight from the single-scorecard GET.
func scorecardAccServerObject(blueprint, identifier string) (map[string]any, error) {
	out, err := scorecardAccCall(http.MethodGet, "/v1/blueprints/"+url.PathEscape(blueprint)+"/scorecards/"+url.PathEscape(identifier), nil)
	if err != nil {
		return nil, err
	}
	if ok, _ := out["ok"].(bool); !ok {
		return nil, fmt.Errorf("the GET answer has no ok=true: %v", out)
	}
	card, isObject := out["scorecard"].(map[string]any)
	if !isObject {
		return nil, fmt.Errorf("the GET answer has no scorecard object: %v", out)
	}
	return card, nil
}
