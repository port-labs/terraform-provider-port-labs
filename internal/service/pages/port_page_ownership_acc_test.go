// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"reflect"
	"regexp"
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

func testAccPageImportConfig(id, title string) string {
	return testAccPageImportedConfig(id, title) + fmt.Sprintf(`
import {
  to = port_page.test
  id = %q
}
`, id)
}

func testAccPageDescriptionConfig(id, title, description string, force bool) string {
	return fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier  = %q
  type        = "dashboard"
  title       = %q
  description = %q
  force       = %t
}
`, id, title, description, force)
}

func testAccCreateOwnershipPage(t *testing.T, id, title string) {
	t.Helper()
	_, err := portacctest.NewPortClient().CreatePage(context.Background(), map[string]any{
		"identifier": id, "type": "dashboard", "title": title,
		"widgets": []any{testAccDashboardWidget("Fixture widget", "Fixture content")},
	})
	if err != nil {
		t.Fatalf("creating page fixture: %v", err)
	}
	t.Cleanup(func() { testAccDeletePage(t, id) })
}

func testAccCheckOwnershipPage(id, title string, foreign map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		page, err := portacctest.NewPortClient().GetPage(context.Background(), id)
		if err != nil {
			return fmt.Errorf("reading retained page %q: %w", id, err)
		}
		if page["identifier"] != id || page["type"] != "dashboard" || page["title"] != title {
			return fmt.Errorf("retained page identity or title changed: %#v", page)
		}
		for key, want := range foreign {
			if got, ok := page[key]; !ok || !reflect.DeepEqual(got, want) {
				return fmt.Errorf("retained page %s = %#v (present %t), want %#v", key, got, ok, want)
			}
		}
		return nil
	}
}

func testAccCheckRetainedPageDestroy(id string, check resource.TestCheckFunc) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if err := check(s); err != nil {
			return err
		}
		client := portacctest.NewPortClient()
		if err := client.DeletePage(context.Background(), id); err != nil {
			return fmt.Errorf("cleaning up retained page %q: %w", id, err)
		}
		if _, err := client.GetPage(context.Background(), id); err == nil {
			return fmt.Errorf("retained page %q still exists after fixture cleanup", id)
		} else if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking retained page %q after fixture cleanup: %w", id, err)
		}
		return nil
	}
}

func TestAccPortPage_conflict(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page-conflict")
	const title = "Ownership conflict"
	const original = "Foreign description"
	const claimed = "Claimed description"
	const updated = "Owned description"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			testAccCreateOwnershipPage(t, id, title)
		},
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckRetainedPageDestroy(id, testAccCheckOwnershipPage(id, title, map[string]any{"description": updated})),
		Steps: []resource.TestStep{
			{
				// The configured title equals Port's: the first plan is the claim of title.
				Config: testAccPageImportConfig(id, title),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate),
					pageImportIdentityCheck{identifier: id},
					pageManagedFieldsCheck{before: []string{}, after: []string{"title"}, onlyManaged: true},
				}},
			},
			{
				PreConfig: func() {
					if _, err := portacctest.NewPortClient().PatchPage(context.Background(), id, map[string]any{"description": original}); err != nil {
						t.Fatalf("adding foreign description: %v", err)
					}
					if err := testAccCheckOwnershipPage(id, title, map[string]any{"description": original})(nil); err != nil {
						t.Fatal(err)
					}
				},
				Config:      testAccPageDescriptionConfig(id, title, claimed, false),
				ExpectError: regexp.MustCompile("Page field owned by another writer"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate),
				}},
			},
			{
				PreConfig: func() {
					if err := testAccCheckOwnershipPage(id, title, map[string]any{"description": original})(nil); err != nil {
						t.Fatalf("failed conflict changed the page: %v", err)
					}
				},
				Config: testAccPageDescriptionConfig(id, title, claimed, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate),
					// The refused apply of the previous step persisted no claim.
					pageManagedFieldsCheck{before: []string{"title"}, after: []string{"description", "title"}},
				}},
				Check: testAccCheckOwnershipPage(id, title, map[string]any{"description": claimed}),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("description"), knownvalue.StringExact(claimed)),
				},
			},
			{
				// Turning force back off must still allow subsequent edits to the claimed field.
				Config: testAccPageDescriptionConfig(id, title, updated, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate),
				}},
				Check: testAccCheckOwnershipPage(id, title, map[string]any{"description": updated}),
			},
		},
	})
}

func TestAccPortPage_destroy(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page-destroy")
	const title = "Retained imported page"
	var foreign map[string]any
	checkRetained := func(s *terraform.State) error {
		if foreign == nil {
			return fmt.Errorf("foreign fixture was not recorded")
		}
		return testAccCheckOwnershipPage(id, title, foreign)(s)
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			testAccCreateOwnershipPage(t, id, title)
		},
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckRetainedPageDestroy(id, checkRetained),
		Steps: []resource.TestStep{
			{
				Config: testAccPageImportConfig(id, title),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate),
					pageImportIdentityCheck{identifier: id},
					pageManagedFieldsCheck{before: []string{}, after: []string{"title"}, onlyManaged: true},
				}},
			},
			{
				PreConfig: func() {
					client := portacctest.NewPortClient()
					ctx := context.Background()
					widget := testAccDashboardWidget("Foreign widget", "Foreign content")
					if _, err := client.PatchPage(ctx, id, map[string]any{
						"description": "Foreign description", "widgets": []any{widget},
					}); err != nil {
						t.Fatalf("adding foreign page content: %v", err)
					}
					page, err := client.GetPage(ctx, id)
					if err != nil {
						t.Fatalf("reading foreign page content: %v", err)
					}
					found := testAccWidgetsContainMarkdown(page["widgets"], "Foreign widget", "Foreign content")
					if page["description"] != "Foreign description" || !found {
						t.Fatalf("foreign fixture not present: description=%#v widgets=%#v", page["description"], page["widgets"])
					}
					foreign = map[string]any{"description": page["description"], "widgets": page["widgets"]}
				},
				Config:  testAccPageImportedConfig(id, title),
				Destroy: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionDestroy),
				}},
				Check: checkRetained,
			},
		},
	})
}
