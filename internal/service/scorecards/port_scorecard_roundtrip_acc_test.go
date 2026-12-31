// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// The condition variants of the contract, written against the rich fixture blueprint.
const (
	scorecardAccCondNumber    = `jsonencode({ property = "count", operator = ">", value = 3 })`
	scorecardAccCondString    = `jsonencode({ property = "kind", operator = "=", value = "service" })`
	scorecardAccCondBool      = `jsonencode({ property = "active", operator = "=", value = true })`
	scorecardAccCondArray     = `jsonencode({ property = "tags", operator = "=", value = ["a", "b"] })`
	scorecardAccCondRelation  = `jsonencode({ relation = "parent", operator = "=", value = "root" })`
	scorecardAccCondAny       = `jsonencode({ property = "tags", operator = "containsAny", value = ["a", "b"] })`
	scorecardAccCondIn        = `jsonencode({ property = "kind", operator = "in", value = ["service", "library"] })`
	scorecardAccCondEmptyNot  = `jsonencode({ property = "kind", operator = "isEmpty", not = true })`
	scorecardAccCondRelEmpty  = `jsonencode({ relation = "parent", operator = "isNotEmpty" })`
	scorecardAccCondBetween   = `jsonencode({ property = "started", operator = "between", value = { from = "2024-01-01T00:00:00.000Z", to = "2024-12-31T23:59:59.000Z" } })`
	scorecardAccCondPreset    = `jsonencode({ property = "started", operator = "=", value = { preset = "lastWeek" } })`
	scorecardAccCondTitleLike = `jsonencode({ property = "$title", operator = "contains", value = "svc" })`
)

func TestAccPortScorecard_rulesRoundTrip(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	zeta := func(description string) scorecardAccRuleSpec {
		return scorecardAccRuleSpec{ID: "zeta", Title: "Zeta rule", Level: "Gold", Description: description,
			Conditions: []string{scorecardAccCondNumber, scorecardAccCondString, scorecardAccCondBool}}
	}
	alpha := scorecardAccRuleSpec{ID: "alpha", Title: "Alpha rule", Level: "Silver", Combinator: "or", Description: "Alpha description",
		Conditions: []string{scorecardAccCondArray, scorecardAccCondRelation, scorecardAccCondAny}}
	mid := scorecardAccRuleSpec{ID: "mid", Title: "Mid rule", Level: "Bronze", Description: "Mid description",
		Conditions: []string{scorecardAccCondIn, scorecardAccCondEmptyNot, scorecardAccCondRelEmpty, scorecardAccCondBetween, scorecardAccCondPreset}}
	config := func(rules ...scorecardAccRuleSpec) string {
		return scorecardAccConfig(blueprint, identifier, "Rules round trip", scorecardAccRules(rules...))
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, true) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: config(zeta("Zeta description"), alpha, mid),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.#", "3"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.identifier", "zeta"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.1.identifier", "alpha"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.2.identifier", "mid"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.query.conditions.#", "3"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.1.query.combinator", "or"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.2.query.conditions.#", "5"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.description", "Zeta description"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config(mid, zeta("Zeta description"), alpha),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.identifier", "mid"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.1.identifier", "zeta"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.2.identifier", "alpha"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config(mid, zeta(""), alpha),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr(scorecardAccResource, "rules.1.description"),
					resource.TestCheckResourceAttr(scorecardAccResource, "rules.0.description", "Mid description"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortScorecard_filterRoundTrip(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	withFilter := scorecardAccConfig(blueprint, identifier, "Filter round trip", `
  filter = {
    combinator = "or"
    conditions = [`+scorecardAccOwnerCondition+`, `+scorecardAccCondTitleLike+`]
  }
`+scorecardAccDefaultRules())
	withoutFilter := scorecardAccConfig(blueprint, identifier, "Filter round trip", scorecardAccDefaultRules())
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: withFilter,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(scorecardAccResource, "filter.combinator", "or"),
					resource.TestCheckResourceAttr(scorecardAccResource, "filter.conditions.#", "2"),
					resource.TestCheckResourceAttr(scorecardAccResource, "filter.conditions.0", scorecardAccOwnerJSON),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: withoutFilter,
				Check: func(*terraform.State) error {
					card, err := scorecardAccServerObject(blueprint, identifier)
					if err != nil {
						return err
					}
					if filter, present := card["filter"]; present && filter != nil {
						return fmt.Errorf("Port still returns the removed filter: %v", filter)
					}
					return nil
				},
				ConfigStateChecks: []statecheck.StateCheck{scorecardAccNull("filter")},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortScorecard_levelsRoundTrip(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	custom := `
  levels = [
    { title = "Poor", color = "red" },
    { title = "Fair", color = "yellow" },
    { title = "Excellent", color = "green" },
  ]
` + scorecardAccRules(scorecardAccRuleSpec{ID: "has_owner", Title: "Has an owner", Level: "Excellent"})
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: scorecardAccConfig(blueprint, identifier, "Levels round trip", scorecardAccDefaultRules()),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(scorecardAccResource, tfjsonpath.New("levels"), knownvalue.ListSizeExact(4)),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: scorecardAccConfig(blueprint, identifier, "Levels round trip", custom),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.#", "3"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.0.title", "Poor"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.0.color", "red"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.1.title", "Fair"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.2.title", "Excellent"),
					resource.TestCheckResourceAttr(scorecardAccResource, "levels.2.color", "green"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortScorecard_responseShape(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	createdAt := statecheck.CompareValue(compare.ValuesSame())
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: scorecardAccConfig(blueprint, identifier, "Response shape", scorecardAccDefaultRules()),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(scorecardAccResource, "created_at"),
					resource.TestCheckResourceAttrSet(scorecardAccResource, "created_by"),
					resource.TestCheckResourceAttrSet(scorecardAccResource, "updated_at"),
					resource.TestCheckResourceAttrSet(scorecardAccResource, "updated_by"),
					func(*terraform.State) error {
						_, err := scorecardAccServerObject(blueprint, identifier)
						return err
					},
				),
				ConfigStateChecks: []statecheck.StateCheck{
					createdAt.AddStateValue(scorecardAccResource, tfjsonpath.New("created_at")),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: scorecardAccConfig(blueprint, identifier, "Response shape updated", scorecardAccDefaultRules()),
				Check:  resource.TestCheckResourceAttrSet(scorecardAccResource, "updated_at"),
				ConfigStateChecks: []statecheck.StateCheck{
					createdAt.AddStateValue(scorecardAccResource, tfjsonpath.New("created_at")),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
