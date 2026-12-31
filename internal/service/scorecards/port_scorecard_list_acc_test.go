// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

func scorecardAccListQuery(blueprint string, include bool) string {
	return fmt.Sprintf(`
list "port_scorecard" "test" {
  provider         = port
  include_resource = %t

  config {
    blueprint = %q
  }
}
`, include, blueprint)
}

func scorecardAccListTest(t *testing.T, include bool) {
	t.Helper()
	blueprint := acctest.RandomWithPrefix("tf-acc-scorecard-bp")
	const address = "port_scorecard.test"
	titles := map[string]string{}
	config := scorecardAccProvider
	creates := []plancheck.PlanCheck{}
	for _, name := range []string{"first", "second", "third"} {
		identifier := acctest.RandomWithPrefix("tf-acc-scorecard")
		titles[identifier] = "Listed scorecard " + name
		config += scorecardAccBlock(name, blueprint, identifier, titles[identifier], scorecardAccDefaultRules())
		creates = append(creates, plancheck.ExpectResourceAction("port_scorecard."+name, plancheck.ResourceActionCreate))
	}
	checks := []querycheck.QueryResultCheck{querycheck.ExpectLength(address, 3)}
	for identifier, title := range titles {
		identity := map[string]knownvalue.Check{
			"blueprint":  knownvalue.StringExact(blueprint),
			"identifier": knownvalue.StringExact(identifier),
		}
		checks = append(checks,
			querycheck.ExpectIdentity(address, identity),
			querycheck.ExpectResourceDisplayName(address, queryfilter.ByResourceIdentity(identity), knownvalue.StringExact(title)),
		)
		if include {
			checks = append(checks, querycheck.ExpectResourceKnownValues(address, queryfilter.ByResourceIdentity(identity), []querycheck.KnownValueCheck{
				{Path: tfjsonpath.New("blueprint"), KnownValue: knownvalue.StringExact(blueprint)},
				{Path: tfjsonpath.New("identifier"), KnownValue: knownvalue.StringExact(identifier)},
				{Path: tfjsonpath.New("title"), KnownValue: knownvalue.StringExact(title)},
				{Path: tfjsonpath.New("rules"), KnownValue: knownvalue.ListSizeExact(1)},
				{Path: tfjsonpath.New("rules").AtSliceIndex(0).AtMapKey("identifier"), KnownValue: knownvalue.StringExact("has_owner")},
				{Path: tfjsonpath.New("levels"), KnownValue: knownvalue.ListSizeExact(4)},
			}))
		}
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccFixture(t, blueprint, false) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		CheckDestroy:             scorecardAccCheckDestroy,
		Steps: []resource.TestStep{
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: creates},
			},
			{Query: true, Config: scorecardAccListQuery(blueprint, include), QueryResultChecks: checks},
		},
	})
}

func TestAccPortScorecard_List_basic(t *testing.T) {
	scorecardAccListTest(t, false)
}

func TestAccPortScorecard_List_includeResource(t *testing.T) {
	scorecardAccListTest(t, true)
}
