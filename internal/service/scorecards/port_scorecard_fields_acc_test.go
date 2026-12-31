// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// scorecardAccExtendBlueprints adds one custom property and one custom relation to the _scorecard and _rule blueprints for the
// run of a test and removes both again in a cleanup that runs after Terraform destroyed the scorecard.
func scorecardAccExtendBlueprints(t *testing.T, property, relation, relationTarget string) {
	t.Helper()
	targets := []string{"_scorecard", "_rule"}
	t.Cleanup(func() {
		for _, target := range targets {
			body := map[string]any{
				"schema":    map[string]any{"properties": map[string]any{property: nil}},
				"relations": map[string]any{relation: nil},
			}
			if _, err := scorecardAccCall(http.MethodPatch, "/v1/blueprints/"+target, body); err != nil {
				t.Errorf("removing the test property and relation from %s: %v", target, err)
			}
		}
	})
	for _, target := range targets {
		body := map[string]any{
			"schema":    map[string]any{"properties": map[string]any{property: map[string]any{"type": "string", "title": "Terraform acceptance"}}},
			"relations": map[string]any{relation: map[string]any{"title": "Terraform acceptance", "target": relationTarget, "many": false, "required": false}},
		}
		if _, err := scorecardAccCall(http.MethodPatch, "/v1/blueprints/"+target, body); err != nil {
			t.Fatalf("extending %s with the test property and relation: %v", target, err)
		}
	}
}

type scorecardAccCustomWant struct{ CardProp, CardRel, RuleProp, RuleRel string }

func scorecardAccRelationHas(value any, want string) bool {
	switch v := value.(type) {
	case string:
		return v == want
	case []any:
		return len(v) == 1 && v[0] == want
	}
	return false
}

func scorecardAccCheckCustomObject(level string, object map[string]any, property, relation, wantProp, wantRel string) error {
	props, _ := object["properties"].(map[string]any)
	rels, _ := object["relations"].(map[string]any)
	if wantProp == "" {
		if v, present := props[property]; present && v != nil {
			return fmt.Errorf("%s property %s should be cleared, got %v", level, property, v)
		}
	} else if props[property] != wantProp {
		return fmt.Errorf("%s property %s = %v, want %q", level, property, props[property], wantProp)
	}
	if wantRel == "" {
		switch v := rels[relation].(type) {
		case nil:
		case []any:
			if len(v) != 0 {
				return fmt.Errorf("%s relation %s should be cleared, got %v", level, relation, v)
			}
		default:
			return fmt.Errorf("%s relation %s should be cleared, got %v", level, relation, v)
		}
	} else if !scorecardAccRelationHas(rels[relation], wantRel) {
		return fmt.Errorf("%s relation %s = %v, want %q", level, relation, rels[relation], wantRel)
	}
	return nil
}

// scorecardAccCheckCustomFields reads the scorecard from Port and compares the custom fields of the scorecard and of its first rule.
func scorecardAccCheckCustomFields(blueprint, identifier, property, relation string, want scorecardAccCustomWant) resource.TestCheckFunc {
	return func(*terraform.State) error {
		card, err := scorecardAccServerObject(blueprint, identifier)
		if err != nil {
			return err
		}
		rules, _ := card["rules"].([]any)
		if len(rules) == 0 {
			return errors.New("Port returned no rules")
		}
		rule, _ := rules[0].(map[string]any)
		if err := scorecardAccCheckCustomObject("scorecard", card, property, relation, want.CardProp, want.CardRel); err != nil {
			return err
		}
		return scorecardAccCheckCustomObject("rule", rule, property, relation, want.RuleProp, want.RuleRel)
	}
}

func TestAccPortScorecard_customFields(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	entity := acctest.RandomWithPrefix("tf-acc-entity")
	suffix := strings.ToLower(acctest.RandString(8))
	property, relation := "tf_acc_sc_"+suffix, "tf_acc_sc_rel_"+suffix
	config := func(cardProps, cardRels, ruleProps, ruleRels string) string {
		var card, rule []string
		if cardProps != "" {
			card = append(card, fmt.Sprintf("  properties = jsonencode({ %q = %q })", property, cardProps))
		}
		if cardRels != "" {
			card = append(card, fmt.Sprintf("  relations  = jsonencode({ %q = %q })", relation, cardRels))
		}
		if ruleProps != "" {
			rule = append(rule, fmt.Sprintf("      properties = jsonencode({ %q = %q })", property, ruleProps))
		}
		if ruleRels != "" {
			rule = append(rule, fmt.Sprintf("      relations  = jsonencode({ %q = %q })", relation, ruleRels))
		}
		body := strings.Join(card, "\n") + "\n" + scorecardAccRules(scorecardAccRuleSpec{ID: "has_owner", Title: "Has an owner", Extra: strings.Join(rule, "\n")})
		return scorecardAccConfig(blueprint, identifier, "Custom fields", body)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			scorecardAccFixture(t, blueprint, false)
			entityPath := "/v1/blueprints/" + url.PathEscape(blueprint) + "/entities"
			if _, err := scorecardAccCall(http.MethodPost, entityPath, map[string]any{"identifier": entity, "title": "Relation target"}); err != nil {
				t.Fatalf("creating the relation target entity: %v", err)
			}
			t.Cleanup(func() {
				if _, err := scorecardAccCall(http.MethodDelete, entityPath+"/"+url.PathEscape(entity), nil); err != nil {
					t.Errorf("deleting the relation target entity: %v", err)
				}
			})
			scorecardAccExtendBlueprints(t, property, relation, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: config("one", entity, "rule-one", entity),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(scorecardAccResource, "properties"),
					resource.TestCheckResourceAttrSet(scorecardAccResource, "relations"),
					resource.TestCheckResourceAttrSet(scorecardAccResource, "rules.0.properties"),
					resource.TestCheckResourceAttrSet(scorecardAccResource, "rules.0.relations"),
					scorecardAccCheckCustomFields(blueprint, identifier, property, relation, scorecardAccCustomWant{"one", entity, "rule-one", entity}),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:                         scorecardAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        blueprint + "," + identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				// The relation keys are removed and one property changes: the whole-object PUT clears what is not configured.
				Config: config("two", "", "rule-two", ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr(scorecardAccResource, "relations"),
					resource.TestCheckNoResourceAttr(scorecardAccResource, "rules.0.relations"),
					scorecardAccCheckCustomFields(blueprint, identifier, property, relation, scorecardAccCustomWant{"two", "", "rule-two", ""}),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config("", "", "", ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr(scorecardAccResource, "properties"),
					resource.TestCheckNoResourceAttr(scorecardAccResource, "relations"),
					resource.TestCheckNoResourceAttr(scorecardAccResource, "rules.0.properties"),
					resource.TestCheckNoResourceAttr(scorecardAccResource, "rules.0.relations"),
					scorecardAccCheckCustomFields(blueprint, identifier, property, relation, scorecardAccCustomWant{}),
				),
				ConfigStateChecks: []statecheck.StateCheck{scorecardAccNull("properties"), scorecardAccNull("relations")},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func scorecardAccRelationValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		if len(v) == 1 {
			s, _ := v[0].(string)
			return s
		}
	}
	return ""
}

func TestAccPortScorecard_groupPreserved(t *testing.T) {
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	other := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
	group := acctest.RandomWithPrefix("tf-acc-scorecard-group")
	groupsEnabled, grouped := false, false
	groupPath := "/v1/scorecard-groups/" + url.PathEscape(group)
	memberPath := groupPath + "/scorecards/" + url.PathEscape(identifier)
	// ungroup removes the membership and the group; it is safe to call more than once.
	ungroup := func() error {
		if !grouped {
			return nil
		}
		grouped = false
		// Not found means the membership or the group is already gone, which is what the cleanup wants.
		if _, err := scorecardAccCall(http.MethodDelete, memberPath, nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			return err
		}
		if _, err := scorecardAccCall(http.MethodDelete, groupPath, nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			return err
		}
		return nil
	}
	config := func(title string) string {
		return scorecardAccConfig(blueprint, identifier, title, scorecardAccDefaultRules())
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			scorecardAccFixture(t, blueprint, false)
			scorecardAccFixture(t, other, false)
			t.Cleanup(func() {
				if err := ungroup(); err != nil {
					t.Errorf("removing the scorecard group fixture: %v", err)
				}
			})
			// The provider never enables the groups feature: the test reads whether the organization has it.
			out, err := scorecardAccCall(http.MethodGet, "/v1/blueprints/_scorecard", nil)
			if err != nil {
				t.Fatalf("reading the _scorecard blueprint: %v", err)
			}
			definition, _ := out["blueprint"].(map[string]any)
			relations, _ := definition["relations"].(map[string]any)
			_, groupsEnabled = relations["group"]
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config: config("Before"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() {
					if !groupsEnabled {
						return
					}
					card, err := scorecardAccServerObject(blueprint, identifier)
					if err != nil {
						t.Fatalf("reading the scorecard before grouping it: %v", err)
					}
					levels, _ := card["levels"].([]any)
					if len(levels) == 0 {
						t.Fatalf("the scorecard has no levels to share with the group: %v", card)
					}
					lastLevel, _ := levels[len(levels)-1].(map[string]any)
					groupBody := map[string]any{
						"identifier": group,
						"title":      "Terraform acceptance group",
						"levels":     levels,
						"scorecards": map[string]any{other: map[string]any{"rules": []any{map[string]any{
							"identifier": "has_owner", "title": "Has an owner", "level": lastLevel["title"],
							"query": map[string]any{"combinator": "and", "conditions": []any{map[string]any{"property": "$team", "operator": "isNotEmpty"}}},
						}}}},
					}
					if _, err := scorecardAccCall(http.MethodPost, "/v1/scorecard-groups", groupBody); err != nil {
						t.Fatalf("creating the scorecard group: %v", err)
					}
					grouped = true
					if _, err := scorecardAccCall(http.MethodPost, memberPath, nil); err != nil {
						t.Fatalf("adding the scorecard to the group: %v", err)
					}
				},
				// Port refuses to update a scorecard that belongs to a group through the scorecard endpoint. The provider
				// reports that and leaves the membership alone; it does not clear the group to get the update through.
				Config:      config("After"),
				ExpectError: regexp.MustCompile(`(?s)belongs\s+to\s+scorecard\s+group`),
			},
			{
				// The refused update must not have changed the membership.
				PreConfig: func() {
					if !groupsEnabled {
						t.Log("G2 UNTESTABLE: scorecard groups not enabled in the test org")
						return
					}
					out, err := scorecardAccCall(http.MethodGet, "/v1/blueprints/_scorecard/entities/"+url.PathEscape(identifier), nil)
					if err != nil {
						t.Fatalf("reading the scorecard entity: %v", err)
					}
					entity, _ := out["entity"].(map[string]any)
					relations, _ := entity["relations"].(map[string]any)
					if got := scorecardAccRelationValue(relations["group"]); got != group {
						t.Fatalf("the group membership was cleared by the refused update: relations.group = %v, want %q", relations["group"], group)
					}
					// Terraform destroys the scorecard after the last step, so it must not be a group member any more.
					if err := ungroup(); err != nil {
						t.Fatalf("removing the scorecard group fixture: %v", err)
					}
				},
				Config:   config("Before"),
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
