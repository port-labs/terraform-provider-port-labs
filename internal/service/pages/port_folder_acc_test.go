// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"regexp"
	"strings"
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

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	folderAccResource = "port_folder.test"
	folderAccSidebar  = "catalog"
)

func testAccPreCheckFolder(t *testing.T) {
	t.Helper()
	portacctest.PreCheck(t)
}

// testAccPortFolderSetup creates a folder the test config does not manage, with the folder client. The cleanup is
// registered right away, because CheckDestroy is skipped when a step fails before it stores state.
func testAccPortFolderSetup(t *testing.T, sidebar string, body map[string]any) {
	t.Helper()
	identifier, _ := body["identifier"].(string)
	if _, err := portacctest.NewPortClient().CreateFolder(context.Background(), sidebar, body); err != nil {
		t.Fatalf("creating setup folder %q in sidebar %q: %v", identifier, sidebar, err)
	}
	t.Cleanup(func() { _ = portacctest.NewPortClient().DeleteFolder(context.Background(), sidebar, identifier) })
}

func testAccDeletePortFolder(t *testing.T, sidebar, identifier string) {
	t.Helper()
	if err := portacctest.NewPortClient().DeleteFolder(context.Background(), sidebar, identifier); err != nil {
		t.Fatalf("deleting folder %q in sidebar %q out of band: %v", identifier, sidebar, err)
	}
}

// testAccCheckPortFolderDestroy expects every port_folder of the state to be gone, then removes the folders of
// the setup too.
func testAccCheckPortFolderDestroy(setup ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ctx := context.Background()
		c := portacctest.NewPortClient()
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "port_folder" {
				continue
			}
			identifier := rs.Primary.Attributes["identifier"]
			sidebar := rs.Primary.Attributes["sidebar"]
			if sidebar == "" {
				sidebar = folderAccSidebar
			}
			_, err := c.GetFolderFresh(ctx, sidebar, identifier)
			if err == nil {
				return fmt.Errorf("port_folder %q still exists in sidebar %q", identifier, sidebar)
			}
			if !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("checking port_folder %q: %w", identifier, err)
			}
		}
		for _, identifier := range setup {
			if err := c.DeleteFolder(ctx, folderAccSidebar, identifier); err != nil {
				return fmt.Errorf("removing setup folder %q: %w", identifier, err)
			}
		}
		return nil
	}
}

// testAccPortFolderCheck reads the folder of a resource through the client and runs check on it.
func testAccPortFolderCheck(name string, check func(*portclient.Folder) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not found in state", name)
		}
		folder, err := portacctest.NewPortClient().GetFolderFresh(context.Background(), rs.Primary.Attributes["sidebar"], rs.Primary.Attributes["identifier"])
		if err != nil {
			return fmt.Errorf("reading %s from Port: %w", name, err)
		}
		return check(folder)
	}
}

func testAccFolderString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// testAccPortFolderResource renders one port_folder block; extra holds raw HCL lines.
func testAccPortFolderResource(label, identifier, title string, extra ...string) string {
	lines := []string{fmt.Sprintf("  identifier = %q", identifier), fmt.Sprintf("  title      = %q", title)}
	lines = append(lines, extra...)
	return fmt.Sprintf("\nresource \"port_folder\" %q {\n%s\n}\n", label, strings.Join(lines, "\n"))
}

func testAccPortFolderConfig(blocks ...string) string {
	return "\nprovider \"port\" {}\n" + strings.Join(blocks, "")
}

func testAccPortFolderBasicConfig(identifier string) string {
	return testAccPortFolderConfig(testAccPortFolderResource("test", identifier, "Acceptance basic"))
}

func TestAccPortFolder_basic(t *testing.T) {
	identifier := acctest.RandomWithPrefix("tf-acc-folder")
	config := testAccPortFolderBasicConfig(identifier)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(folderAccResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(folderAccResource, tfjsonpath.New("title"), knownvalue.StringExact("Acceptance basic")),
					statecheck.ExpectKnownValue(folderAccResource, tfjsonpath.New("sidebar"), knownvalue.StringExact(folderAccSidebar)),
					statecheck.ExpectKnownValue(folderAccResource, tfjsonpath.New("after"), knownvalue.Null()),
					statecheck.ExpectIdentity(folderAccResource, map[string]knownvalue.Check{
						"sidebar":    knownvalue.StringExact(folderAccSidebar),
						"identifier": knownvalue.StringExact(identifier),
					}),
				},
			},
			{
				// Import by the folder identifier (default sidebar).
				ResourceName:                         folderAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				// Import by "<sidebar>,<identifier>".
				ResourceName:                         folderAccResource,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        folderAccSidebar + "," + identifier,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				ResourceName:    folderAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   folderAccSidebar + "," + identifier,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionNoop)},
				},
			},
			{
				ResourceName:    folderAccResource,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionNoop)},
				},
			},
		},
	})
}

func TestAccPortFolder_update(t *testing.T) {
	p1, p2 := acctest.RandomWithPrefix("tf-acc-folder-p1"), acctest.RandomWithPrefix("tf-acc-folder-p2")
	sibling, identifier := acctest.RandomWithPrefix("tf-acc-folder-s"), acctest.RandomWithPrefix("tf-acc-folder")
	renamed := identifier + "-renamed"
	const folder = "port_folder.folder"

	scaffold := testAccPortFolderResource("p1", p1, "Parent one") +
		testAccPortFolderResource("p2", p2, "Parent two") +
		testAccPortFolderResource("sibling", sibling, "Sibling", "  parent     = port_folder.p2.identifier")
	config := func(id string, extra ...string) string {
		return testAccPortFolderConfig(scaffold, testAccPortFolderResource("folder", id, extra[0], extra[1:]...))
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(),
		Steps: []resource.TestStep{
			{
				Config: config(identifier, "Update one", "  icon       = \"Folder\"", "  parent     = port_folder.p1.identifier"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folder, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config(identifier, "Update two", "  icon       = \"Microservice\"", "  parent     = port_folder.p2.identifier", "  after      = port_folder.sibling.identifier"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folder, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccPortFolderCheck(folder, func(f *portclient.Folder) error {
					if f.Title != "Update two" || testAccFolderString(f.Icon) != "Microservice" || testAccFolderString(f.Parent) != p2 || testAccFolderString(f.After) != sibling {
						return fmt.Errorf("Port holds %+v, want the second configuration", f)
					}
					return nil
				}),
			},
			{
				// Removing icon, after and parent sends null; Port clears them.
				Config: config(identifier, "Update two"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folder, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(folder, tfjsonpath.New("icon"), knownvalue.Null()),
					statecheck.ExpectKnownValue(folder, tfjsonpath.New("parent"), knownvalue.Null()),
					statecheck.ExpectKnownValue(folder, tfjsonpath.New("after"), knownvalue.Null()),
				},
				Check: testAccPortFolderCheck(folder, func(f *portclient.Folder) error {
					if f.Icon != nil || f.Parent != nil {
						return fmt.Errorf("Port still holds icon %q and parent %q after they were removed", testAccFolderString(f.Icon), testAccFolderString(f.Parent))
					}
					return nil
				}),
			},
			{
				// Changing the identifier replaces the folder.
				Config: config(renamed, "Update two"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folder, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortFolder_disappears(t *testing.T) {
	identifier := acctest.RandomWithPrefix("tf-acc-folder")
	config := testAccPortFolderBasicConfig(identifier)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() { testAccDeletePortFolder(t, folderAccSidebar, identifier) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

func TestAccPortFolder_destroy(t *testing.T) {
	identifier := acctest.RandomWithPrefix("tf-acc-folder")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(),
		Steps: []resource.TestStep{
			{
				Config: testAccPortFolderBasicConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortFolderDataSource_basic(t *testing.T) {
	parent, sibling, identifier := acctest.RandomWithPrefix("tf-acc-folder-p"), acctest.RandomWithPrefix("tf-acc-folder-s"), acctest.RandomWithPrefix("tf-acc-folder")
	const dataSource = "data.port_folder.test"
	config := testAccPortFolderConfig(
		testAccPortFolderResource("parent", parent, "Data source parent"),
		testAccPortFolderResource("sibling", sibling, "Data source sibling", "  parent     = port_folder.parent.identifier"),
		testAccPortFolderResource("test", identifier, "Data source folder", "  parent     = port_folder.parent.identifier", "  after      = port_folder.sibling.identifier", "  icon       = \"Folder\""),
		"\ndata \"port_folder\" \"test\" {\n  identifier = port_folder.test.identifier\n}\n",
	)

	pair := func(attribute string) statecheck.StateCheck {
		return statecheck.CompareValuePairs(folderAccResource, tfjsonpath.New(attribute), dataSource, tfjsonpath.New(attribute), compare.ValuesSame())
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
					statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("sidebar"), knownvalue.StringExact(folderAccSidebar)),
					pair("title"), pair("parent"), pair("icon"), pair("after"), pair("sidebar"),
				},
			},
		},
	})
}

func TestAccPortFolderDataSource_notFound(t *testing.T) {
	missing := acctest.RandomWithPrefix("tf-acc-folder-missing")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccPortFolderConfig(fmt.Sprintf("\ndata \"port_folder\" \"missing\" {\n  identifier = %q\n}\n", missing)),
				ExpectError: regexp.MustCompile(`(?s)not\s+found`),
			},
		},
	})
}

func TestAccPortFolder_validation(t *testing.T) {
	grammar := regexp.MustCompile(`(?s)must\s+be\s+non-empty\s+and\s+use\s+only`)
	nonEmpty := regexp.MustCompile(`(?s)string\s+length\s+must\s+be\s+at\s+least\s+1`)
	differ := regexp.MustCompile(`(?s)must\s+differ\s+from\s+identifier`)
	valid := "tf-acc-folder-validation"

	step := func(config string, expect *regexp.Regexp) resource.TestStep {
		return resource.TestStep{Config: config, PlanOnly: true, ExpectError: expect}
	}
	resourceConfig := func(lines ...string) string {
		return testAccPortFolderConfig(fmt.Sprintf("\nresource \"port_folder\" \"test\" {\n%s\n}\n", strings.Join(lines, "\n")))
	}
	idTitle := []string{fmt.Sprintf("  identifier = %q", valid), "  title      = \"Validation\""}
	withLine := func(line string) string { return resourceConfig(append(append([]string{}, idTitle...), line)...) }

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			step(resourceConfig("  identifier = \"not valid\"", "  title      = \"Validation\""), grammar),
			step(withLine("  parent     = \"not/valid\""), grammar),
			step(withLine("  after      = \"not valid\""), grammar),
			step(resourceConfig(fmt.Sprintf("  identifier = %q", valid), "  title      = \"\""), nonEmpty),
			step(withLine("  icon       = \"\""), nonEmpty),
			step(withLine("  sidebar    = \"\""), nonEmpty),
			step(withLine(fmt.Sprintf("  parent     = %q", valid)), differ),
			step(withLine(fmt.Sprintf("  after      = %q", valid)), differ),
			step(testAccPortFolderConfig("\ndata \"port_folder\" \"test\" {\n  identifier = \"not valid\"\n}\n"), grammar),
			step(testAccPortFolderConfig(fmt.Sprintf("\ndata \"port_folder\" \"test\" {\n  identifier = %q\n  sidebar    = \"\"\n}\n", valid)), nonEmpty),
		},
	})
}

func TestAccPortFolder_ordering(t *testing.T) {
	parent, first, second, third := acctest.RandomWithPrefix("tf-acc-folder-p"), acctest.RandomWithPrefix("tf-acc-folder-a"), acctest.RandomWithPrefix("tf-acc-folder-b"), acctest.RandomWithPrefix("tf-acc-folder-c")
	scaffold := testAccPortFolderResource("parent", parent, "Ordering parent") +
		testAccPortFolderResource("first", first, "First", "  parent     = port_folder.parent.identifier")
	inParent := "  parent     = port_folder.parent.identifier"
	withAfter := testAccPortFolderConfig(scaffold, testAccPortFolderResource("second", second, "Second", inParent, "  after      = port_folder.first.identifier"))
	withoutAfter := testAccPortFolderConfig(scaffold, testAccPortFolderResource("second", second, "Second", inParent))
	withThird := testAccPortFolderConfig(scaffold, testAccPortFolderResource("second", second, "Second", inParent),
		testAccPortFolderResource("third", third, "Third", inParent))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(),
		Steps: []resource.TestStep{
			{
				Config: withAfter,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("port_folder.second", plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccPortFolderCheck("port_folder.second", func(f *portclient.Folder) error {
					if testAccFolderString(f.After) != first {
						return fmt.Errorf("Port places %q after %q, want %q", f.Identifier, testAccFolderString(f.After), first)
					}
					return nil
				}),
			},
			{
				Config: withoutAfter,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("port_folder.second", plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("port_folder.second", tfjsonpath.New("after"), knownvalue.Null()),
				},
			},
			{
				// A folder without after in the same parent: its after stays null and nothing else changes.
				Config: withThird,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("port_folder.third", plancheck.ResourceActionCreate),
						plancheck.ExpectResourceAction("port_folder.second", plancheck.ResourceActionNoop),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("port_folder.second", tfjsonpath.New("after"), knownvalue.Null()),
					statecheck.ExpectKnownValue("port_folder.third", tfjsonpath.New("after"), knownvalue.Null()),
				},
			},
		},
	})
}

func TestAccPortFolder_conflict(t *testing.T) {
	identifier := acctest.RandomWithPrefix("tf-acc-folder")
	const outOfBandTitle = "Created out of band"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheckFolder(t)
			testAccPortFolderSetup(t, folderAccSidebar, map[string]any{"identifier": identifier, "title": outOfBandTitle})
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy: func(s *terraform.State) error {
			folder, err := portacctest.NewPortClient().GetFolderFresh(context.Background(), folderAccSidebar, identifier)
			if err != nil {
				return fmt.Errorf("the out-of-band folder must still exist: %w", err)
			}
			if folder.Title != outOfBandTitle {
				return fmt.Errorf("Terraform changed the out-of-band folder: title %q", folder.Title)
			}
			return testAccCheckPortFolderDestroy(identifier)(s)
		},
		Steps: []resource.TestStep{
			{
				Config:           testAccPortFolderBasicConfig(identifier),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)}},
				ExpectError:      regexp.MustCompile(`(?s)already\s+exists.*terraform\s+import`),
			},
		},
	})
}

func TestAccPortFolder_invalidReference(t *testing.T) {
	identifier, missing := acctest.RandomWithPrefix("tf-acc-folder"), acctest.RandomWithPrefix("tf-acc-folder-missing")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(identifier),
		Steps: []resource.TestStep{
			{
				Config:           testAccPortFolderConfig(testAccPortFolderResource("test", identifier, "Invalid reference", fmt.Sprintf("  parent     = %q", missing))),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)}},
				// The rendered snippet of an attribute diagnostic shows the configuration line of parent; a general error
				// shows the resource header line instead, so only an attribute-level error on parent matches.
				ExpectError: regexp.MustCompile(`(?s)Creating\s+port_folder.*(?m:^\s*\d+:\s+parent\s+=\s+")`),
			},
		},
	})
}

func TestAccPortFolder_unknownSidebar(t *testing.T) {
	identifier, missing := acctest.RandomWithPrefix("tf-acc-folder"), acctest.RandomWithPrefix("tf-acc-sidebar-missing")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             testAccCheckPortFolderDestroy(),
		Steps: []resource.TestStep{
			{
				Config:           testAccPortFolderConfig(testAccPortFolderResource("test", identifier, "Unknown sidebar", fmt.Sprintf("  sidebar    = %q", missing))),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)}},
				// Observed: Port answers 422 and names the path parameter, it does not answer 404 (G5, plan widened regex).
				ExpectError: regexp.MustCompile(`(?is)sidebar_identifier.*must\s+be\s+equal\s+to\s+one\s+of\s+the\s+allowed\s+values`),
			},
		},
	})
}

// TestAccPortFolder_deleteWithChild proves the destroy Note of the resource: destroying a folder deletes
// the pages and sub-folders inside it (Port's "Delete a folder" API reference says so). A child folder that
// survives the destroy fails the test, so the Note and Port's behaviour cannot drift apart unnoticed.
func TestAccPortFolder_deleteWithChild(t *testing.T) {
	identifier, child := acctest.RandomWithPrefix("tf-acc-folder"), acctest.RandomWithPrefix("tf-acc-folder-child")
	config := testAccPortFolderBasicConfig(identifier)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheckFolder(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy: func(s *terraform.State) error {
			if err := testAccCheckPortFolderDestroy()(s); err != nil {
				return err
			}
			folder, err := portacctest.NewPortClient().GetFolderFresh(context.Background(), folderAccSidebar, child)
			switch {
			case errors.Is(err, portclient.ErrNotFound):
				// Cascade, as the destroy Note states.
			case err != nil:
				return fmt.Errorf("reading the child folder: %w", err)
			default:
				_ = portacctest.NewPortClient().DeleteFolder(context.Background(), folderAccSidebar, child)
				return fmt.Errorf("G4: the child folder %q survived the destroy of its parent (now parent %q), but the destroy Note says the contents are deleted: align the Note with Port's behaviour", child, testAccFolderString(folder.Parent))
			}
			return testAccCheckPortFolderDestroy(child)(s)
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() {
					testAccPortFolderSetup(t, folderAccSidebar, map[string]any{"identifier": child, "title": "Child", "parent": identifier})
				},
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionNoop)}},
			},
			{
				Config:           testAccPortFolderConfig(),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(folderAccResource, plancheck.ResourceActionDestroy)}},
			},
		},
	})
}
