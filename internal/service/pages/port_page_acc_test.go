// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/hashicorp/terraform-plugin-framework/types"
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

const pageAccResourceName = "port_page.test"

// Port requires `title` and `widgets` when a dashboard page is created: its page validation
// rejects a dashboard without a title or without a root dashboard widget ("is required for
// page type dashboard").
// Pages that these tests create through Terraform or the client therefore carry this
// minimal root widget; imported pages are configured without widgets (testAccPageImportedConfig)
// so that Terraform does not own their widgets.
const testAccDashboardWidgetsHCL = `widgets = [jsonencode({
    id     = "dashboardWidget"
    type   = "dashboard-widget"
    layout = [{ height = 400, columns = [{ id = "welcome", size = 12 }] }]
    widgets = [{
      id       = "welcome"
      type     = "markdown"
      title    = "Welcome"
      source   = "custom"
      markdown = "Hello"
    }]
  })]`

// testAccDashboardWidget is the same minimal root widget for fixtures written through the client.
func testAccDashboardWidget(childTitle, markdown string) map[string]any {
	return map[string]any{
		"id": "dashboardWidget", "type": "dashboard-widget",
		"layout": []any{map[string]any{"height": 400, "columns": []any{map[string]any{"id": "welcome", "size": 12}}}},
		"widgets": []any{map[string]any{
			"id": "welcome", "type": "markdown", "title": childTitle, "source": "custom", "markdown": markdown,
		}},
	}
}

// testAccWidgetsContainMarkdown reports whether a markdown widget with this title and content exists at any depth.
func testAccWidgetsContainMarkdown(value any, title, markdown string) bool {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if testAccWidgetsContainMarkdown(item, title, markdown) {
				return true
			}
		}
	case map[string]any:
		if v["type"] == "markdown" && v["title"] == title && v["markdown"] == markdown {
			return true
		}
		for _, item := range v {
			if testAccWidgetsContainMarkdown(item, title, markdown) {
				return true
			}
		}
	}
	return false
}

func testAccPageConfig(identifier, title string) string {
	return fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type       = "dashboard"
  title      = %q
  %s
}
`, identifier, title, testAccDashboardWidgetsHCL)
}

// testAccPageImportedConfig configures a page that already exists, without owning its widgets.
func testAccPageImportedConfig(identifier, title string) string {
	return fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type       = "dashboard"
  title      = %q
}
`, identifier, title)
}

func testAccPageDataSourceConfig(identifier, title string) string {
	return testAccPageConfig(identifier, title) + `
data "port_page" "test" {
  identifier = port_page.test.identifier
}
`
}

func testAccDeletePage(t *testing.T, identifier string) {
	t.Helper()
	if err := portacctest.NewPortClient().DeletePage(context.Background(), identifier); err != nil {
		t.Errorf("deleting page %q: %v", identifier, err)
	}
}

func testAccCheckPageDestroy(s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_page" {
			continue
		}
		id := rs.Primary.Attributes["identifier"]
		if id == "" {
			return errors.New("page identifier missing from state")
		}
		_, err := portacctest.NewPortClient().GetPage(context.Background(), id)
		if err == nil {
			return fmt.Errorf("page %q still exists", id)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking page %q: %w", id, err)
		}
	}
	return nil
}

// The testing package has a state identity check but no plan identity check.
// Apply that same check to the import plan's planned values.
type pageImportIdentityCheck struct{ identifier string }

func (c pageImportIdentityCheck) CheckPlan(ctx context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	if req.Plan == nil {
		resp.Error = errors.New("import plan is nil")
		return
	}
	check := statecheck.ExpectIdentity(pageAccResourceName, map[string]knownvalue.Check{
		"identifier": knownvalue.StringExact(c.identifier),
	})
	stateResp := &statecheck.CheckStateResponse{}
	check.CheckState(ctx, statecheck.CheckStateRequest{State: &tfjson.State{Values: req.Plan.PlannedValues}}, stateResp)
	resp.Error = stateResp.Error
}

// pageManagedFieldsCheck asserts the claim a plan shows: managed_fields goes from
// before to after. With onlyManaged, nothing else may change and nothing may be
// unknown, which is what the first plan after an import must look like when the
// configured values equal Port's.
type pageManagedFieldsCheck struct {
	before, after []string
	onlyManaged   bool
	// nestedDiffer names nested JSON list attributes that must differ between
	// before and after, and only by Port's server metadata: a top-level
	// widget configured without the id that Port generated.
	nestedDiffer []string
}

// pageNestedListEqual reports whether two planned list values are equal under D10.
func pageNestedListEqual(before, after any) bool {
	left, okLeft := before.([]any)
	right, okRight := after.([]any)
	if !okLeft || !okRight || len(left) != len(right) {
		return false
	}
	for i := range left {
		a, okA := left[i].(string)
		b, okB := right[i].(string)
		if !okA || !okB || !pageJSONStringsEqual(types.StringValue(b), types.StringValue(a)) {
			return false
		}
	}
	return true
}

func pageStringList(value any) ([]string, error) {
	if value == nil {
		return []string{}, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("managed_fields is %T, want a list", value)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("managed_fields element is %T, want a string", item)
		}
		out = append(out, s)
	}
	return out, nil
}

func (c pageManagedFieldsCheck) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	if req.Plan == nil {
		resp.Error = errors.New("plan is nil")
		return
	}
	for _, change := range req.Plan.ResourceChanges {
		if change.Address != pageAccResourceName || change.Change == nil {
			continue
		}
		before, okBefore := change.Change.Before.(map[string]any)
		after, okAfter := change.Change.After.(map[string]any)
		if !okBefore || !okAfter {
			resp.Error = fmt.Errorf("plan for %s has no before and after values", change.Address)
			return
		}
		gotBefore, err := pageStringList(before["managed_fields"])
		if err != nil {
			resp.Error = err
			return
		}
		gotAfter, err := pageStringList(after["managed_fields"])
		if err != nil {
			resp.Error = err
			return
		}
		if !reflect.DeepEqual(gotBefore, c.before) || !reflect.DeepEqual(gotAfter, c.after) {
			resp.Error = fmt.Errorf("managed_fields planned %v -> %v, want %v -> %v", gotBefore, gotAfter, c.before, c.after)
			return
		}
		if !c.onlyManaged {
			return
		}
		nested := map[string]bool{}
		for _, name := range c.nestedDiffer {
			nested[name] = false
		}
		for name, value := range before {
			if name == "managed_fields" || reflect.DeepEqual(value, after[name]) {
				continue
			}
			if _, allowed := nested[name]; allowed && pageNestedListEqual(value, after[name]) {
				nested[name] = true
				continue
			}
			resp.Error = fmt.Errorf("the claim plan also changes %s: %#v -> %#v", name, value, after[name])
			return
		}
		for name, differs := range nested {
			if !differs {
				resp.Error = fmt.Errorf("%s must differ between before and after, by server metadata only", name)
				return
			}
		}
		if unknown, ok := change.Change.AfterUnknown.(map[string]any); ok {
			for name, value := range unknown {
				if value == true {
					resp.Error = fmt.Errorf("the claim plan leaves %s unknown", name)
					return
				}
			}
		}
		return
	}
	resp.Error = fmt.Errorf("plan has no change for %s", pageAccResourceName)
}

// Compare all audit fields with a fresh API read, including absent/null fields.
type pageAuditStateCheck struct{ identifier string }

func (c pageAuditStateCheck) CheckState(ctx context.Context, req statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	page, err := portacctest.NewPortClient().GetPage(ctx, c.identifier)
	if err != nil {
		resp.Error = err
		return
	}
	if req.State == nil || req.State.Values == nil || req.State.Values.RootModule == nil {
		resp.Error = errors.New("page state is missing")
		return
	}
	for _, r := range req.State.Values.RootModule.Resources {
		if r.Address != pageAccResourceName {
			continue
		}
		for attr, wire := range map[string]string{
			"owner": "owner", "created_at": "createdAt", "created_by": "createdBy",
			"updated_at": "updatedAt", "updated_by": "updatedBy",
		} {
			value, present := r.AttributeValues[attr]
			if !present || !reflect.DeepEqual(value, page[wire]) {
				resp.Error = fmt.Errorf("audit field %s: state %#v (present %t), API %#v", attr, value, present, page[wire])
				return
			}
		}
		return
	}
	resp.Error = errors.New("page resource missing from state")
}

func TestAccPortPage_basic(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	config := testAccPageConfig(id, "Acceptance basic")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPageDestroy,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("identifier"), knownvalue.StringExact(id)),
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("id"), knownvalue.StringExact(id)),
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("title"), knownvalue.StringExact("Acceptance basic")),
					statecheck.ExpectIdentity(pageAccResourceName, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(id)}),
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("managed_fields"), knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("title"), knownvalue.StringExact("widgets")})),
					pageAuditStateCheck{identifier: id},
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName: pageAccResourceName, ImportState: true, ImportStateKind: resource.ImportCommandWithID,
				ImportStateId: id, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "identifier",
				// managed_fields differs by design: a created page lists its configured
				// fields, an imported page lists none until the first apply claims them.
				ImportStateVerifyIgnore: []string{"managed_fields"},
			},
			{
				// The imported page is configured with title and widgets, so the first plan is
				// an update that shows only the managed_fields claim.
				ResourceName: pageAccResourceName, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
				ImportStateId: id, ExpectNonEmptyPlan: true,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate), pageImportIdentityCheck{identifier: id},
					pageManagedFieldsCheck{before: []string{}, after: []string{"title", "widgets"}, onlyManaged: true},
				}},
			},
			{
				ResourceName: pageAccResourceName, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportStateId: id, ExpectNonEmptyPlan: true,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate), pageImportIdentityCheck{identifier: id},
					pageManagedFieldsCheck{before: []string{}, after: []string{"title", "widgets"}, onlyManaged: true},
				}},
			},
		},
	})
}

func testAccPageUpdateConfig(id, title, description, icon string, locked bool, extra string) string {
	titleLine := ""
	if title != "" {
		titleLine = fmt.Sprintf("title       = %q", title)
	}
	widgetsLine := ""
	if !strings.Contains(extra, "widgets") {
		widgetsLine = testAccDashboardWidgetsHCL
	}
	return fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier  = %q
  type        = "dashboard"
  %s
  description = %q
  icon        = %q
  locked      = %t
  %s
  %s
}
`, id, titleLine, description, icon, locked, widgetsLine, extra)
}

func TestAccPortPage_update(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	updated := testAccPageUpdateConfig(id, "After", "After description", "Star", true, "")
	refused := func(config string) resource.TestStep {
		return resource.TestStep{Config: config, PlanOnly: true, ExpectError: regexp.MustCompile("Unsafe page change")}
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPageDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccPageUpdateConfig(id, "Before", "Before description", "Apps", false, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("title"), knownvalue.StringExact("After")),
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("description"), knownvalue.StringExact("After description")),
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("icon"), knownvalue.StringExact("Star")),
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("locked"), knownvalue.Bool(true)),
				},
			},
			// Changes that cannot be made safely in place are refused at plan, with no write.
			refused(testAccPageUpdateConfig(id, "After", "After description", "Star", true, `sidebar = "catalog"`)),
			refused(testAccPageUpdateConfig(id, "After", "After description", "Star", true, `required_query_params = ["tenant"]`)),
			refused(testAccPageUpdateConfig(id, "After", "After description", "Star", true, `widgets = [jsonencode({
    type    = "dashboard-widget"
    layout  = [{ height = 400, columns = [{ id = "welcome", size = 12 }] }]
    widgets = [{ id = "welcome", type = "markdown", title = "Welcome", source = "custom", markdown = "Changed" }]
  })]`)),
			refused(testAccPageUpdateConfig(id, "", "After description", "Star", true, "")),
			refused(strings.Replace(updated, `type        = "dashboard"`, `type        = "team"`, 1)),
		},
	})
}

func TestAccPortPage_disappears(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	config := testAccPageConfig(id, "Disappears")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPageDestroy,
		Steps: []resource.TestStep{
			{Config: config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate)}}},
			{
				PreConfig: func() { testAccDeletePage(t, id) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortPageDataSource_basic(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	const ds = "data.port_page.test"
	pair := func(attribute string) statecheck.StateCheck {
		return statecheck.CompareValuePairs(ds, tfjsonpath.New(attribute), pageAccResourceName, tfjsonpath.New(attribute), compare.ValuesSame())
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPageDestroy,
		Steps: []resource.TestStep{{
			Config:                    testAccPageDataSourceConfig(id, "Data source"),
			PreventPostDestroyRefresh: true,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(ds, tfjsonpath.New("identifier"), knownvalue.StringExact(id)),
				statecheck.ExpectKnownValue(ds, tfjsonpath.New("type"), knownvalue.StringExact("dashboard")),
				statecheck.ExpectKnownValue(ds, tfjsonpath.New("title"), knownvalue.StringExact("Data source")),
				pair("type"), pair("title"), pair("visibility"), pair("section"), pair("show_in_sidebar"),
				pair("owner"), pair("created_at"),
			},
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		}},
	})
}

func TestAccPortPageDataSource_notFound(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
provider "port" {}
data "port_page" "missing" {
  identifier = %q
}
`, acctest.RandomWithPrefix("tf-acc-page-missing")),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile("No page found"),
		}},
	})
}

func TestAccPortPage_foreignKeysPreserved(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	var foreignDescription any
	var foreignWidgets any
	var fixtureWidgets, fixtureUpdatedAt any
	config := testAccPageImportedConfig(id, "Before")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			_, err := portacctest.NewPortClient().CreatePage(context.Background(), map[string]any{
				"identifier": id, "type": "dashboard", "title": "Before",
				"widgets": []any{testAccDashboardWidget("Fixture widget", "Fixture content")},
			})
			if err != nil {
				t.Fatalf("creating import fixture: %v", err)
			}
			t.Cleanup(func() { testAccDeletePage(t, id) })
			page, err := portacctest.NewPortClient().GetPage(context.Background(), id)
			if err != nil {
				t.Fatalf("reading import fixture: %v", err)
			}
			fixtureWidgets, fixtureUpdatedAt = page["widgets"], page["updatedAt"]
		},
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			// Import is partial ownership: Terraform must leave the page intact.
			if _, err := portacctest.NewPortClient().GetPage(context.Background(), id); err != nil {
				return fmt.Errorf("imported page should have been retained: %w", err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config + fmt.Sprintf(`
import {
  to = port_page.test
  id = %q
}
`, id),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(pageAccResourceName, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(id)}),
					statecheck.ExpectKnownValue(pageAccResourceName, tfjsonpath.New("managed_fields"), knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("title")})),
				},
				// The first plan after import is an update that shows only the claim; the apply
				// records it without writing, so Port's page is untouched.
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate),
						pageManagedFieldsCheck{before: []string{}, after: []string{"title"}, onlyManaged: true},
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error {
					page, err := portacctest.NewPortClient().GetPage(context.Background(), id)
					if err != nil {
						return err
					}
					if page["title"] != "Before" || !reflect.DeepEqual(page["widgets"], fixtureWidgets) {
						return fmt.Errorf("the claim must not change the page: %#v", page)
					}
					if fixtureUpdatedAt != nil && !reflect.DeepEqual(page["updatedAt"], fixtureUpdatedAt) {
						return fmt.Errorf("the claim wrote to Port: updatedAt %#v -> %#v", fixtureUpdatedAt, page["updatedAt"])
					}
					return nil
				},
			},
			{
				PreConfig: func() {
					client := portacctest.NewPortClient()
					ctx := context.Background()
					if _, err := client.PatchPage(ctx, id, map[string]any{"description": "Foreign description"}); err != nil {
						t.Fatalf("adding foreign page key: %v", err)
					}
					widget := testAccDashboardWidget("Foreign widget", "Foreign content")
					if _, err := client.PatchPage(ctx, id, map[string]any{"widgets": []any{widget}}); err != nil {
						t.Fatalf("adding foreign widget: %v", err)
					}
					page, err := client.GetPage(ctx, id)
					if err != nil {
						t.Fatalf("reading foreign fixture: %v", err)
					}
					foreignDescription = page["description"]
					foreignWidgets = page["widgets"]
					found := testAccWidgetsContainMarkdown(foreignWidgets, "Foreign widget", "Foreign content")
					if foreignDescription != "Foreign description" || !found {
						t.Fatalf("foreign fixture not present: description=%#v widgets=%#v", foreignDescription, foreignWidgets)
					}
				},
				Config: testAccPageImportedConfig(id, "After"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error {
					page, err := portacctest.NewPortClient().GetPage(context.Background(), id)
					if err != nil {
						return err
					}
					if page["title"] != "After" || !reflect.DeepEqual(page["description"], foreignDescription) || !reflect.DeepEqual(page["widgets"], foreignWidgets) {
						return fmt.Errorf("update did not preserve foreign content: %#v", page)
					}
					return nil
				},
			},
			{
				Config: fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type = "dashboard"
  title = "After"
  widgets = [jsonencode({type = "markdown", title = "Changed"})]
}
`, id),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("Unsafe page change"),
			},
			{
				Config: fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type = "dashboard"
  title = "After"
  sidebar = "other"
}
`, id),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("Unsafe page change"),
			},
			{
				Config: fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type = "dashboard"
}
`, id),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("Unsafe page change"),
			},
		},
	})
}

// testAccPageWidgetsConfig is examples/resources/port_page/resource-widgets.tf: one top-level
// dashboard widget, with the id given to Port or, when rootID is empty, left for Port to generate.
func testAccPageWidgetsConfig(identifier, rootID string) string {
	idLine := ""
	if rootID != "" {
		idLine = fmt.Sprintf("id   = %q", rootID)
	}
	return fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type       = "dashboard"
  title      = "Team dashboard"

  widgets = [
    jsonencode({
      %s
      type = "dashboard-widget"
      layout = [{
        height  = 400
        columns = [{ id = "welcome", size = 12 }]
      }]
      widgets = [{
        id       = "welcome"
        type     = "markdown"
        title    = "Welcome"
        source   = "custom"
        markdown = "Welcome to the team dashboard."
      }]
    })
  ]
}
`, identifier, idLine)
}

// V30: a dashboard whose top-level widget has an id round-trips through create and
// import without any difference beyond managed_fields.
func TestAccPortPage_widgets(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	config := testAccPageWidgetsConfig(id, "dashboardWidget")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPageDestroy,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName: pageAccResourceName, ImportState: true, ImportStateKind: resource.ImportCommandWithID,
				ImportStateId: id, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "identifier",
				// managed_fields differs by design: a created page lists its configured fields,
				// an imported page lists none until the first apply claims them.
				ImportStateVerifyIgnore: []string{"managed_fields"},
			},
			{
				ResourceName: pageAccResourceName, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
				ImportStateId: id, ExpectNonEmptyPlan: true,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate), pageImportIdentityCheck{identifier: id},
					pageManagedFieldsCheck{before: []string{}, after: []string{"title", "widgets"}, onlyManaged: true},
				}},
			},
		},
	})
}

// V41 (A3 item 3, R-j): a top-level widget configured without an id gets one from Port. The
// page round-trips through create, and after an import the first plan shows the widgets text
// change beside the claim, with no unknown value; the claim apply writes nothing.
func TestAccPortPage_widgetsGeneratedRootID(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	config := testAccPageWidgetsConfig(id, "")
	var updatedAt any
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			t.Cleanup(func() {
				if err := portacctest.NewPortClient().DeletePage(context.Background(), id); err != nil && !errors.Is(err, portclient.ErrNotFound) {
					t.Errorf("deleting page %q: %v", id, err)
				}
			})
		},
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		// The page is imported at the end, so it is retained on destroy by design.
		CheckDestroy: func(*terraform.State) error {
			err := portacctest.NewPortClient().DeletePage(context.Background(), id)
			if err != nil && !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("deleting retained page %q: %w", id, err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Forget the page without deleting it, so the next step imports it.
				Config: `
provider "port" {}
removed {
  from = port_page.test
  lifecycle {
    destroy = false
  }
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: func(*terraform.State) error {
					page, err := portacctest.NewPortClient().GetPage(context.Background(), id)
					if err != nil {
						return fmt.Errorf("reading the forgotten page: %w", err)
					}
					widgets, _ := page["widgets"].([]any)
					root, _ := widgets[0].(map[string]any)
					if generated, _ := root["id"].(string); generated == "" {
						return fmt.Errorf("Port generated no id for the top-level widget: %#v", page["widgets"])
					}
					updatedAt = page["updatedAt"]
					return nil
				},
			},
			{
				Config: config + fmt.Sprintf(`
import {
  to = port_page.test
  id = %q
}
`, id),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionUpdate), pageImportIdentityCheck{identifier: id},
						pageManagedFieldsCheck{before: []string{}, after: []string{"title", "widgets"}, onlyManaged: true, nestedDiffer: []string{"widgets"}},
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error {
					page, err := portacctest.NewPortClient().GetPage(context.Background(), id)
					if err != nil {
						return err
					}
					if !reflect.DeepEqual(page["updatedAt"], updatedAt) {
						return fmt.Errorf("the claim wrote to Port: updatedAt %#v -> %#v", updatedAt, page["updatedAt"])
					}
					return nil
				},
			},
		},
	})
}

// V42 (A1, R-k): the published minimum example applies as it is, with only the identifier replaced.
func TestAccPortPage_minimumExample(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	published, err := os.ReadFile("../../../examples/resources/port_page/resource.tf")
	if err != nil {
		t.Fatalf("reading the published minimum example: %v", err)
	}
	identifier := regexp.MustCompile(`identifier\s*=\s*"[^"]*"`)
	if n := len(identifier.FindAll(published, -1)); n != 1 {
		t.Fatalf("the published minimum example has %d identifier lines, want exactly 1", n)
	}
	if !regexp.MustCompile(`resource\s+"port_page"\s+"example"\s*\{`).Match(published) {
		t.Fatalf("the published minimum example does not declare resource port_page.example")
	}
	const address = "port_page.example"
	config := "provider \"port\" {}\n" + identifier.ReplaceAllLiteralString(string(published), fmt.Sprintf("identifier = %q", id))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { portacctest.PreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPageDestroy,
		Steps: []resource.TestStep{{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(address, tfjsonpath.New("identifier"), knownvalue.StringExact(id)),
				statecheck.ExpectKnownValue(address, tfjsonpath.New("title"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(address, tfjsonpath.New("widgets"), knownvalue.ListSizeExact(1)),
			},
		}},
	})
}

// G7 evidence only: record whether Port accepts and round-trips a filter query.
// The outcome never gates the ticket; only transport errors, 5xx responses and
// cleanup failures fail the test. It uses the page client, not a Terraform step.
func TestAccPortPage_filterQueryRoundTrip(t *testing.T) {
	portacctest.PreCheck(t)
	ctx := context.Background()
	client := portacctest.NewPortClient()
	id := acctest.RandomWithPrefix("tf-acc-page-filter")
	query := map[string]any{"combinator": "and", "rules": []any{}, "blueprint": "_user"}
	filters := []any{map[string]any{"identifier": "filter", "title": "Filter", "query": query}}
	presets := []any{map[string]any{"identifier": "preset", "title": "Preset", "filters": []any{
		map[string]any{"identifier": "filter", "title": "Filter", "query": query},
	}}}
	body := map[string]any{
		"identifier": id, "type": "dashboard", "title": "Filter query round trip",
		"widgets": []any{testAccDashboardWidget("Filter widget", "Filter content")}, "pageFilters": filters, "pageFilterPresets": presets,
	}
	if _, err := client.CreatePage(ctx, body); err != nil {
		var apiErr *portclient.PageError
		if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
			t.Logf("G7 evidence: rejected, status %d, message %q", apiErr.StatusCode, apiErr.Message)
			return
		}
		t.Fatalf("creating the filter page failed with a transport or server error: %v", err)
	}
	t.Cleanup(func() {
		if err := client.DeletePage(ctx, id); err != nil {
			t.Errorf("deleting page %q: %v", id, err)
		}
	})
	page, err := client.GetPage(ctx, id)
	if err != nil {
		t.Fatalf("reading the filter page: %v", err)
	}
	var diffs []string
	for wire, sent := range map[string]any{"pageFilters": filters, "pageFilterPresets": presets} {
		if !pageSemanticEqual(sent, page[wire]) {
			sentJSON, _ := json.Marshal(sent)
			gotJSON, _ := json.Marshal(page[wire])
			diffs = append(diffs, fmt.Sprintf("%s sent %s, read %s", wire, sentJSON, gotJSON))
		}
	}
	if len(diffs) != 0 {
		t.Logf("G7 evidence: accepted, readback differs: %s", strings.Join(diffs, "; "))
		return
	}
	t.Log("G7 evidence: accepted and round-tripped")
}

func testAccPageWidgetConfig(id, widget string) string {
	return fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type = "dashboard"
  widgets = [%q]
}
`, id, widget)
}

func TestAccPortPage_validation(t *testing.T) {
	// Each case is plan-only: invalid layouts must fail before any page is created.
	cases := []struct{ name, widget, want string }{
		{"height", `{"type":"dashboard-widget","layout":[{"height":399,"columns":[{"id":"a","size":12}]}],"widgets":[{"type":"markdown","id":"a","title":"A"}]}`, "height must be at least 400"},
		{"columns", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":3},{"id":"b","size":3},{"id":"c","size":3},{"id":"d","size":3},{"id":"e","size":3}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"b","title":"B"},{"type":"markdown","id":"c","title":"C"},{"type":"markdown","id":"d","title":"D"},{"type":"markdown","id":"e","title":"E"}]}`, "at most four columns"},
		{"fractional_width", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":5.5},{"id":"b","size":6.5}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"b","title":"B"}]}`, "whole numbers between 3 and 12"},
		{"width_range", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":2},{"id":"b","size":10}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"b","title":"B"}]}`, "whole numbers between 3 and 12"},
		{"width_sum", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":5},{"id":"b","size":6}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"b","title":"B"}]}`, "must sum to 12"},
		{"duplicate_children", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":6},{"id":"b","size":6}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"a","title":"B"}]}`, "unique IDs"},
		{"unknown_reference", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"missing","size":12}]}],"widgets":[{"type":"markdown","id":"a","title":"A"}]}`, "reference distinct child widget IDs"},
		{"duplicate_reference", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":6},{"id":"a","size":6}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"b","title":"B"}]}`, "reference distinct child widget IDs"},
		{"unreferenced_child", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":12}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"b","title":"B"}]}`, "reference each child widget exactly once"},
		{"nested_height", `{"type":"grouper","displayMode":"tabs","groups":[{"title":"Group","widgets":[{"type":"dashboard-widget","layout":[{"height":399,"columns":[{"id":"a","size":12}]}],"widgets":[{"type":"markdown","id":"a","title":"A"}]}]}]}`, "height must be at least 400"},
		{"valid", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":6},{"id":"b","size":6}]}],"widgets":[{"type":"markdown","id":"a","title":"A"},{"type":"markdown","id":"b","title":"B"}]}`, ""},
		{"valid_nested", `{"type":"grouper","displayMode":"tabs","groups":[{"title":"Group","widgets":[{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":12}]}],"widgets":[{"type":"markdown","id":"a","title":"A"}]}]}]}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := testAccPageWidgetConfig(acctest.RandomWithPrefix("tf-acc-page"), tc.widget)
			if tc.want == "" {
				resource.ParallelTest(t, resource.TestCase{
					PreCheck:                 func() { portacctest.PreCheck(t) },
					TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
					ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
					CheckDestroy:             testAccCheckPageDestroy,
					Steps: []resource.TestStep{{
						// A valid layout plans a create, which a plan-only step reports as a non-empty plan.
						Config: config, PlanOnly: true, ExpectNonEmptyPlan: true,
						ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate),
						}},
					}},
				})
				return
			}
			resource.ParallelTest(t, resource.TestCase{
				PreCheck:                 func() { portacctest.PreCheck(t) },
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
				ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
				CheckDestroy:             testAccCheckPageDestroy,
				Steps: []resource.TestStep{{
					Config: config, PlanOnly: true, ExpectError: regexp.MustCompile(regexp.QuoteMeta(tc.want)),
				}},
			})
		})
	}
}

func TestAccPortPage_invalidConfig(t *testing.T) {
	cases := []struct{ name, attributes, want string }{
		{"identifier", `identifier = ".."
  type = "dashboard"`, "Invalid page identifier"},
		{"type", `identifier = "PAGE_ID"
  type = "not-a-page-type"`, "value must be one of"},
		{"visibility", `identifier = "PAGE_ID"
  type = "dashboard"
  visibility = "public"`, "value must be one of"},
		{"null_widget", `identifier = "PAGE_ID"
  type = "dashboard"
  widgets = [null]`, "null"},
		{"invalid_date", `identifier = "PAGE_ID"
  type = "dashboard"
  page_date_filter = jsonencode({range = {type = "last", amount = 0, unit = "day"}})`, "Invalid page JSON"},
		{"filter_query", `identifier = "PAGE_ID"
  type = "dashboard"
  page_filters = [jsonencode({identifier = "f", title = "F", query = {combinator = "and", rules = []}})]`, "Page filters are not supported"},
		{"preset_nested_query", `identifier = "PAGE_ID"
  type = "dashboard"
  page_filter_presets = [jsonencode({identifier = "p", title = "P", filters = [{identifier = "f", title = "F", query = {combinator = "and", rules = []}}]})]`, "Page filters are not supported"},
		{"invalid_json", `identifier = "PAGE_ID"
  type = "dashboard"
  widgets = ["not-json"]`, "Invalid page JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			attributes := strings.ReplaceAll(tc.attributes, "PAGE_ID", acctest.RandomWithPrefix("tf-acc-page"))
			config := fmt.Sprintf("provider \"port\" {}\nresource \"port_page\" \"test\" {\n%s\n}\n", attributes)
			resource.ParallelTest(t, resource.TestCase{
				PreCheck:                 func() { portacctest.PreCheck(t) },
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
				ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
				CheckDestroy:             testAccCheckPageDestroy,
				Steps: []resource.TestStep{{
					Config: config, PlanOnly: true, ExpectError: regexp.MustCompile(regexp.QuoteMeta(tc.want)),
				}},
			})
		})
	}
}

// A16 / G10: Port requires title and widgets for a dashboard. The provider sends exactly the
// configured keys, so a dashboard without widgets fails at apply with Port's own error
// and leaves no page behind. If Port accepts the POST, the page is deleted and the test
// fails with the fallback instruction (SoW A1/A16, Plan D19).
func TestAccPortPage_dashboardRequiresWidgets(t *testing.T) {
	id := acctest.RandomWithPrefix("tf-acc-page")
	config := fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type       = "dashboard"
  title      = "No widgets"
}
`, id)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			portacctest.PreCheck(t)
			t.Cleanup(func() {
				if err := portacctest.NewPortClient().DeletePage(context.Background(), id); err != nil && !errors.Is(err, portclient.ErrNotFound) {
					t.Errorf("deleting page %q: %v", id, err)
				}
			})
		},
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			_, err := portacctest.NewPortClient().GetPage(context.Background(), id)
			if errors.Is(err, portclient.ErrNotFound) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("checking page %q: %w", id, err)
			}
			if delErr := portacctest.NewPortClient().DeletePage(context.Background(), id); delErr != nil {
				return fmt.Errorf("Port accepted a dashboard without widgets and deleting it failed: %w", delErr)
			}
			return fmt.Errorf("Port accepted a dashboard without widgets: apply the A1 fallback")
		},
		Steps: []resource.TestStep{{
			Config: config,
			// The provider adds no plan-time check: Port's own error is the proof.
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(pageAccResourceName, plancheck.ResourceActionCreate),
			}},
			// The title is configured, so Port's refusal must be about the missing widgets and
			// not about the title (live E-a: "title" is required for page type dashboard).
			ExpectError: regexp.MustCompile(`(?s)Creating page.*Port page API HTTP 4\d\d.*widgets`),
		}},
	})
}
