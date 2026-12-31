// SPDX-License-Identifier: MPL-2.0

package integrations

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

const (
	testAccIntegrationAddress    = "port_integration.test"
	testAccIntegrationDataSource = "data.port_integration.test"
	testAccIntegrationPrefix     = "tf-acc-integration"
)

// The acceptance tests create self-hosted integrations only (installation_type OnPrem, installation_app_type
// "custom"): a Port-hosted integration needs credentials and feature access the test organization is not known to
// have. "custom" is the app type an earlier port_integration ticket created against this organization. A
// self-hosted integration has no running agent, so its status is not waited for. Fixtures are set up through the
// ticket's own client, never through another resource of the provider, and each is removed with t.Cleanup.
const testAccIntegrationAppType = "custom"

// testAccIntegrationWaitBound caps the provider's waits for create, update and delete during acceptance runs, so a
// wait that never ends fails with the integration's last status in the error instead of the test binary timing out
// without a message.
const testAccIntegrationWaitBound = 2 * time.Minute

var testAccIntegrationWaitOnce sync.Once

// testAccIntegrationPreCheck runs the shared pre-check and bounds the provider's waits once per test binary. It runs
// only after the pre-check passed, that is only when the acceptance tests are enabled, never in a unit run.
func testAccIntegrationPreCheck(t *testing.T) {
	t.Helper()
	portacctest.PreCheck(t)
	testAccIntegrationWaitOnce.Do(func() {
		integrationCreateWaitTimeout = testAccIntegrationWaitBound
		integrationUpdateWaitTimeout = testAccIntegrationWaitBound
		integrationDeleteWaitTimeout = testAccIntegrationWaitBound
	})
}

// Mappings are kept as JSON text here, outside the test functions: the same document with its keys in two orders.
const (
	testAccIntegrationMappingTopic = `{"resources":[{"kind":"topic","port":{"entity":{"mappings":{"blueprint":"\"service\"","identifier":".name","title":".name"}}},"selector":{"query":"true"}}]}`
	testAccIntegrationMappingQueue = `{"resources":[{"kind":"queue","port":{"entity":{"mappings":{"blueprint":"\"service\"","identifier":".id","title":".name"}}},"selector":{"query":"true"}}]}`
	// The queue mapping again with every key in the opposite order: the same JSON value.
	testAccIntegrationMappingQueueReordered = `{"resources":[{"selector":{"query":"true"},"port":{"entity":{"mappings":{"title":".name","identifier":".id","blueprint":"\"service\""}}},"kind":"queue"}]}`
)

func testAccIntegrationID() string {
	return acctest.RandomWithPrefix(testAccIntegrationPrefix)
}

// testAccIntegrationConfig is the configuration of one port_integration resource named test. extra holds more
// attribute lines.
func testAccIntegrationConfig(id, appType string, extra ...string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_integration" "test" {
  installation_id       = %q
  installation_app_type = %q
%s}
`, id, appType, testAccIntegrationLines(extra...))
}

func testAccIntegrationLines(lines ...string) string {
	var out strings.Builder
	for _, line := range lines {
		out.WriteString("  " + line + "\n")
	}
	return out.String()
}

func testAccIntegrationString(attribute, value string) string {
	return fmt.Sprintf("%s = %q", attribute, value)
}

func testAccIntegrationChangelog(kind, endpoint string, agent bool) string {
	switch kind {
	case "WEBHOOK":
		return fmt.Sprintf("changelog_destination = { type = \"WEBHOOK\", url = %q, agent = %t }", endpoint, agent)
	default:
		return "changelog_destination = { type = \"KAFKA\" }"
	}
}

func testAccIntegrationNewClient() *portclient.Client { return portacctest.NewPortClient() }

// testAccIntegrationFixture creates an integration out of band, waits until Port returns it and removes it with t.Cleanup.
func testAccIntegrationFixture(t *testing.T, id string, extra map[string]any) {
	t.Helper()
	client := testAccIntegrationNewClient()
	ctx := context.Background()
	body := map[string]any{"installationId": id, "installationAppType": testAccIntegrationAppType}
	for k, v := range extra {
		body[k] = v
	}
	if _, err := client.CreateIntegration(ctx, body); err != nil {
		t.Fatalf("creating integration fixture %q: %v", id, err)
	}
	t.Cleanup(func() { testAccIntegrationDelete(t, id) })
	testAccIntegrationWaitFound(t, id)
}

func testAccIntegrationWaitFound(t *testing.T, id string) {
	t.Helper()
	client := testAccIntegrationNewClient()
	for attempt := 0; attempt < 60; attempt++ {
		_, err := client.GetIntegration(context.Background(), id)
		if err == nil {
			return
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			t.Fatalf("reading integration %q: %v", id, err)
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("integration %q was not readable after 60 s", id)
}

// testAccIntegrationDelete deletes an integration and waits until Port answers 404. A missing integration is fine.
func testAccIntegrationDelete(t *testing.T, id string) {
	t.Helper()
	client := testAccIntegrationNewClient()
	ctx := context.Background()
	if _, err := client.DeleteIntegration(ctx, id); err != nil {
		if !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("deleting integration %q: %v", id, err)
		}
		return
	}
	for attempt := 0; attempt < 60; attempt++ {
		if _, err := client.GetIntegration(ctx, id); errors.Is(err, portclient.ErrNotFound) {
			return
		}
		time.Sleep(time.Second)
	}
	t.Errorf("integration %q still exists 60 s after its deletion", id)
}

// testAccIntegrationSetConfigKeys writes config keys out of band, as another writer of a whole document would: PATCH
// replaces the top-level config, so it reads Port's whole config, sets the given keys and sends the whole object.
// It never sends spec.
func testAccIntegrationSetConfigKeys(t *testing.T, id string, keys map[string]any) {
	t.Helper()
	client := testAccIntegrationNewClient()
	current, err := client.GetIntegration(context.Background(), id)
	if err != nil {
		t.Fatalf("reading integration %q before an out-of-band write: %v", id, err)
	}
	config := map[string]any{}
	for k, v := range current.Config {
		config[k] = v
	}
	for k, v := range keys {
		config[k] = v
	}
	if _, err := client.PatchIntegration(context.Background(), id, map[string]any{"config": config}); err != nil {
		t.Fatalf("writing integration %q out of band: %v", id, err)
	}
}

// testAccIntegrationRaw returns the raw body of GET /v1/integration/{id}.
func testAccIntegrationRaw(id string) (string, error) {
	raw, err := testAccIntegrationNewClient().Do(context.Background(), http.MethodGet, "/v1/integration/"+url.PathEscape(id), nil)
	return string(raw), err
}

func testAccIntegrationLogRaw(t *testing.T, label, id string) {
	t.Helper()
	raw, err := testAccIntegrationRaw(id)
	if err != nil {
		t.Logf("%s: GET %q failed: %v", label, id, err)
		return
	}
	for len(raw) > 600 {
		t.Logf("%s: %s", label, raw[:600])
		raw = raw[600:]
	}
	t.Logf("%s: %s", label, raw)
}

// testAccIntegrationCheck polls Port for up to 30 s until check passes on the integration as Port holds it. Port
// answers a read slightly behind the write that precedes it.
func testAccIntegrationCheck(id string, check func(*portclient.Integration) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var last error
		for attempt := 0; attempt < 30; attempt++ {
			integration, err := testAccIntegrationNewClient().GetIntegration(context.Background(), id)
			if err == nil {
				if last = check(integration); last == nil {
					return nil
				}
			} else {
				last = fmt.Errorf("reading integration %q: %w", id, err)
			}
			time.Sleep(time.Second)
		}
		return last
	}
}

func testAccIntegrationHasTitle(want string) func(*portclient.Integration) error {
	return func(i *portclient.Integration) error {
		if i.Title == nil || *i.Title != want {
			return fmt.Errorf("title in Port is %v, want %q", i.Title, want)
		}
		return nil
	}
}

// testAccIntegrationMappingResources returns the resources array of a mapping document kept as JSON text.
func testAccIntegrationMappingResources(document string) any {
	var doc map[string]any
	if err := json.Unmarshal([]byte(document), &doc); err != nil {
		panic(err)
	}
	return doc["resources"]
}

func testAccIntegrationConfigKey(key string, want any) func(*portclient.Integration) error {
	return func(i *portclient.Integration) error {
		got, held := i.Config[key]
		if !held {
			return fmt.Errorf("config.%s is not in Port", key)
		}
		if !integrationEqual(got, want) {
			return fmt.Errorf("config.%s in Port is %v, want %v", key, got, want)
		}
		return nil
	}
}

// testAccIntegrationConfigEquals checks that Port's whole config equals a document kept as JSON text: no key more and
// no key less (null, {} and [] count as absent).
func testAccIntegrationConfigEquals(document string) func(*portclient.Integration) error {
	want := parseTestAccJSON([]byte(document))
	return func(i *portclient.Integration) error {
		if !integrationEqual(i.Config, want) {
			raw, _ := json.Marshal(i.Config)
			return fmt.Errorf("config in Port is %s, want exactly %s", raw, document)
		}
		return nil
	}
}

// testAccIntegrationConfigStateEquals checks that the config attribute in state equals a document semantically.
func testAccIntegrationConfigStateEquals(address, document string) resource.TestCheckFunc {
	want := parseTestAccJSON([]byte(document))
	return resource.TestCheckResourceAttrWith(address, "config", func(value string) error {
		if !integrationEqual(parseTestAccJSON([]byte(value)), want) {
			return fmt.Errorf("config in state is %s, want %s", value, document)
		}
		return nil
	})
}

// testAccCheckIntegrationDestroy expects every port_integration of the state to be gone from Port (and removes
// nothing itself: a fixture is removed by its own t.Cleanup).
func testAccCheckIntegrationDestroy(s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_integration" {
			continue
		}
		id := rs.Primary.Attributes["installation_id"]
		if id == "" {
			return errors.New("installation_id missing from state")
		}
		var err error
		for attempt := 0; attempt < 60; attempt++ {
			if _, err = testAccIntegrationNewClient().GetIntegration(context.Background(), id); errors.Is(err, portclient.ErrNotFound) {
				break
			}
			time.Sleep(time.Second)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("integration %q still exists after destroy: %w", id, err)
		}
	}
	return nil
}

// testAccCheckIntegrationGone expects an integration to be absent from Port.
func testAccCheckIntegrationGone(id string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var err error
		for attempt := 0; attempt < 60; attempt++ {
			if _, err = testAccIntegrationNewClient().GetIntegration(context.Background(), id); errors.Is(err, portclient.ErrNotFound) {
				return nil
			}
			time.Sleep(time.Second)
		}
		return fmt.Errorf("integration %q still exists: %w", id, err)
	}
}

func testAccIntegrationIdentity(id string) statecheck.StateCheck {
	return statecheck.ExpectIdentity(testAccIntegrationAddress, map[string]knownvalue.Check{
		"installation_id": knownvalue.StringExact(id),
	})
}

func testAccIntegrationKnown(attribute string, check knownvalue.Check) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(testAccIntegrationAddress, tfjsonpath.New(attribute), check)
}

// testAccIntegrationConfigKeys returns the top-level keys of the config attribute in state.
func testAccIntegrationConfigKeys(value string) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(value), &doc); err != nil {
		return nil, fmt.Errorf("config in state is not a JSON object: %w", err)
	}
	return doc, nil
}

func TestAccPortIntegration_basic(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	minimal := testAccIntegrationConfig(id, testAccIntegrationAppType)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				// installation_app_type is required. This step comes first: a configuration that fails validation cannot be
				// the last one, because the post-test destroy runs with the last configuration and would fail on it.
				Config:      testAccIntegrationConfigWithoutAppType(id),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`installation_app_type`),
			},
			{
				Config:           minimal,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccIntegrationIdentity(id),
					testAccIntegrationKnown("installation_id", knownvalue.StringExact(id)),
					testAccIntegrationKnown("installation_app_type", knownvalue.StringExact(testAccIntegrationAppType)),
					testAccIntegrationKnown("installation_type", knownvalue.StringExact("OnPrem")),
					testAccIntegrationKnown("create_port_resources_origin", knownvalue.Null()),
				},
			},
			{
				// import stores every Port key until the first apply (C19 Import, D7); owned-key parity is proven by
				// V-P1, V-P10 and V-A7. Step 1 configures neither spec nor config, so a document Port filled in by
				// default must not fail the verify.
				ResourceName: testAccIntegrationAddress, ImportState: true, ImportStateKind: resource.ImportCommandWithID,
				ImportStateId: id, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "installation_id",
				ImportStateVerifyIgnore: []string{"spec", "config"},
			},
			{
				ResourceName: testAccIntegrationAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:    id,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionNoop)}},
			},
			{
				ResourceName: testAccIntegrationAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportStateId:    id,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionNoop)}},
			},
		},
	})
}

func TestAccPortIntegration_update(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	created := testAccIntegrationConfig(id, testAccIntegrationAppType,
		testAccIntegrationString("title", "Acceptance integration"),
		testAccIntegrationString("version", "1.33.7"),
		testAccIntegrationString("pinned_version", "1.33.7"),
		testAccIntegrationString("create_port_resources_origin", "Empty"),
		testAccIntegrationString("config", testAccIntegrationMappingTopic),
		testAccIntegrationChangelog("WEBHOOK", "https://example.com/hook", true),
	)
	changed := testAccIntegrationConfig(id, testAccIntegrationAppType,
		testAccIntegrationString("title", "Acceptance integration, changed"),
		testAccIntegrationString("version", "1.33.8"),
		testAccIntegrationString("pinned_version", "1.33.8"),
		testAccIntegrationString("create_port_resources_origin", "Empty"),
		testAccIntegrationString("config", testAccIntegrationMappingQueue),
		testAccIntegrationChangelog("KAFKA", "", false),
	)
	unpinned := testAccIntegrationConfig(id, testAccIntegrationAppType,
		testAccIntegrationString("title", "Acceptance integration, changed"),
		testAccIntegrationString("version", "1.33.8"),
		testAccIntegrationString("create_port_resources_origin", "Empty"),
		testAccIntegrationString("config", testAccIntegrationMappingQueue),
		testAccIntegrationChangelog("KAFKA", "", false),
	)
	reordered := testAccIntegrationConfig(id, testAccIntegrationAppType,
		testAccIntegrationString("title", "Acceptance integration, changed"),
		testAccIntegrationString("version", "1.33.8"),
		testAccIntegrationString("create_port_resources_origin", "Empty"),
		testAccIntegrationString("config", testAccIntegrationMappingQueueReordered),
		testAccIntegrationChangelog("KAFKA", "", false),
	)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           created,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccIntegrationIdentity(id),
					testAccIntegrationKnown("title", knownvalue.StringExact("Acceptance integration")),
					testAccIntegrationKnown("create_port_resources_origin", knownvalue.StringExact("Empty")),
				},
				Check: testAccIntegrationCheck(id, func(i *portclient.Integration) error {
					if err := testAccIntegrationHasTitle("Acceptance integration")(i); err != nil {
						return err
					}
					if i.ChangelogDestination == nil || i.ChangelogDestination.Type == nil || *i.ChangelogDestination.Type != "WEBHOOK" {
						return fmt.Errorf("changelog destination in Port: %+v", i.ChangelogDestination)
					}
					return nil
				}),
			},
			{
				Config:           changed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccIntegrationCheck(id, func(i *portclient.Integration) error {
						if err := testAccIntegrationHasTitle("Acceptance integration, changed")(i); err != nil {
							return err
						}
						if i.PinnedVersion == nil || *i.PinnedVersion != "1.33.8" {
							return fmt.Errorf("pinned version in Port is %v", i.PinnedVersion)
						}
						if i.ChangelogDestination == nil || i.ChangelogDestination.Type == nil || *i.ChangelogDestination.Type != "KAFKA" {
							return fmt.Errorf("changelog destination in Port: %+v", i.ChangelogDestination)
						}
						return nil
					}),
					resource.TestCheckResourceAttr(testAccIntegrationAddress, "title", "Acceptance integration, changed"),
					resource.TestCheckResourceAttr(testAccIntegrationAddress, "changelog_destination.type", "KAFKA"),
				),
			},
			{
				// Removing the pin removes it in Port.
				Config:           unpinned,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccIntegrationKnown("pinned_version", knownvalue.Null()),
				},
				Check: testAccIntegrationCheck(id, func(i *portclient.Integration) error {
					if i.PinnedVersion != nil {
						return fmt.Errorf("Port still has the pin %q", *i.PinnedVersion)
					}
					return nil
				}),
			},
			{
				// The mapping with every key in the opposite order is the same JSON value. Terraform core compares the
				// configured text with the state text, so it plans an in-place update; the provider sends nothing for it
				// (no owned key changed), keeps the queue mapping in Port and the plan is empty afterwards.
				Config: reordered,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testAccIntegrationCheck(id, testAccIntegrationConfigKey("resources", testAccIntegrationMappingResources(testAccIntegrationMappingQueue))),
			},
		},
	})
}

func TestAccPortIntegration_disappears(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	config := testAccIntegrationConfig(id, testAccIntegrationAppType, testAccIntegrationString("title", "Disappearing integration"))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				// Deleted out of band: the read warns and removes the state, so the plan creates it again.
				PreConfig: func() { testAccIntegrationDelete(t, id) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectNonEmptyPlan(),
						plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccPortIntegration_replace(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	other := testAccIntegrationID()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           testAccIntegrationConfig(id, testAccIntegrationAppType, testAccIntegrationString("title", "Replace me")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config:           testAccIntegrationConfig(id, "jira", testAccIntegrationString("title", "Replace me")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionReplace)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccIntegrationKnown("installation_app_type", knownvalue.StringExact("jira")),
				},
			},
			{
				Config:           testAccIntegrationConfig(other, "jira", testAccIntegrationString("title", "Replace me")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionReplace)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            testAccCheckIntegrationGone(id),
			},
			{
				// With installation_type unset, a title change is an update: the type keeps its state value.
				Config:           testAccIntegrationConfig(other, "jira", testAccIntegrationString("title", "Renamed")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            testAccIntegrationCheck(other, testAccIntegrationHasTitle("Renamed")),
			},
		},
	})
}

func testAccIntegrationTwo(id, managedConfig, unmanagedTitle string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_integration" "managed" {
  installation_id              = %q
  installation_app_type        = %q
  create_port_resources_origin = "Empty"
  config                       = %q
}

resource "port_integration" "unmanaged" {
  installation_id              = "%s-u"
  installation_app_type        = %q
  create_port_resources_origin = "Empty"
  title                        = %q
}
`, id, testAccIntegrationAppType, managedConfig, id, testAccIntegrationAppType, unmanagedTitle)
}

// TestAccPortIntegration_foreignKeysPreserved records G6 and proves the whole-config rule: PATCH replaces config
// as a whole, so a configured config is owned whole (a foreign key in it is drift and the next apply removes it) and an
// unconfigured config is never sent.
func TestAccPortIntegration_foreignKeysPreserved(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	unmanagedID := id + "-u"
	const (
		managed   = "port_integration.managed"
		unmanaged = "port_integration.unmanaged"
	)
	foreign := map[string]any{"deleteDependentEntities": true, "createMissingRelatedEntities": true}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           testAccIntegrationTwo(id, testAccIntegrationMappingTopic, "T1"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(managed, plancheck.ResourceActionCreate), plancheck.ExpectResourceAction(unmanaged, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				// Another writer sets two keys on both integrations (whole-document writes).
				PreConfig: func() {
					testAccIntegrationSetConfigKeys(t, id, foreign)
					testAccIntegrationSetConfigKeys(t, unmanagedID, foreign)
					testAccIntegrationLogRaw(t, "managed before the update", id)
					testAccIntegrationLogRaw(t, "unmanaged before the update", unmanagedID)
				},
				Config: testAccIntegrationTwo(id, testAccIntegrationMappingTopic, "T2"),
				// managed: the foreign keys are drift of a configured config; unmanaged: the title changes.
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(managed, plancheck.ResourceActionUpdate), plancheck.ExpectResourceAction(unmanaged, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					// managed: the apply sent the configured config whole, so both foreign keys are gone from Port and from state.
					testAccIntegrationCheck(id, testAccIntegrationConfigEquals(testAccIntegrationMappingTopic)),
					testAccIntegrationConfigStateEquals(managed, testAccIntegrationMappingTopic),
					// unmanaged: no PATCH carried config, so Port still holds both keys set out of band and state has none.
					testAccIntegrationCheck(unmanagedID, func(i *portclient.Integration) error {
						for key, want := range foreign {
							if err := testAccIntegrationConfigKey(key, want)(i); err != nil {
								return err
							}
						}
						return nil
					}),
					resource.TestCheckNoResourceAttr(unmanaged, "config"),
					func(*terraform.State) error {
						testAccIntegrationLogRaw(t, "managed after the update", id)
						testAccIntegrationLogRaw(t, "unmanaged after the update", unmanagedID)
						return nil
					},
				),
			},
			{
				PreConfig: func() {
					testAccIntegrationSetConfigKeys(t, id, map[string]any{"deleteDependentEntities": true})
					testAccIntegrationLogRaw(t, "managed before the third step", id)
				},
				Config:           testAccIntegrationTwo(id, testAccIntegrationMappingQueue, "T2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(managed, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccIntegrationCheck(id, testAccIntegrationConfigEquals(testAccIntegrationMappingQueue)),
					testAccIntegrationConfigStateEquals(managed, testAccIntegrationMappingQueue),
					func(*terraform.State) error {
						testAccIntegrationLogRaw(t, "managed after the third step", id)
						return nil
					},
				),
			},
		},
	})
}

// TestAccPortIntegration_conflict: there is no conflict rule. A difference in a configured config is drift and the
// apply overwrites it; the whole config cannot be removed from the configuration.
func TestAccPortIntegration_conflict(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	withKeys := func(extra string) string {
		return testAccIntegrationConfig(id, testAccIntegrationAppType,
			testAccIntegrationString("create_port_resources_origin", "Empty"),
			testAccIntegrationString("config", extra))
	}
	withKey := func(value string) string {
		return withKeys(strings.TrimSuffix(testAccIntegrationMappingTopic, "}") + ",\"deleteDependentEntities\":" + value + "}")
	}
	onlyKey := withKeys(`{"deleteDependentEntities":false}`)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           withKeys(testAccIntegrationMappingTopic),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				// Another writer holds the key with another value: no error, the configured document wins.
				PreConfig: func() {
					testAccIntegrationSetConfigKeys(t, id, map[string]any{"deleteDependentEntities": false})
				},
				Config:           withKey("true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: testAccIntegrationCheck(id, testAccIntegrationConfigEquals(
					strings.TrimSuffix(testAccIntegrationMappingTopic, "}")+",\"deleteDependentEntities\":true}")),
			},
			{
				// A key removed inside the document: the document is sent without it, and Port drops the key.
				Config:           onlyKey,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            testAccIntegrationCheck(id, testAccIntegrationConfigEquals(`{"deleteDependentEntities":false}`)),
			},
			{
				// The whole config cannot be removed from the configuration.
				Config:      testAccIntegrationConfig(id, testAccIntegrationAppType, testAccIntegrationString("create_port_resources_origin", "Empty")),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Removing a managed document is not supported`),
			},
			{
				// A valid last configuration for the destroy.
				Config:   onlyKey,
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccPortIntegration_importOwnership: an imported integration holds Port's whole config; once config is
// configured it is owned whole, so the first apply sends the configured document and the keys it lacks leave Port.
func TestAccPortIntegration_importOwnership(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	// A fixture with a key the configuration will not hold.
	testAccIntegrationFixture(t, id, map[string]any{
		"createPortResourcesOrigin": "Empty",
		"config":                    map[string]any{"resources": json.RawMessage(testAccIntegrationResources(testAccIntegrationMappingTopic)), "deleteDependentEntities": true},
	})
	config := fmt.Sprintf(`
import {
  to = port_integration.test
  identity = {
    installation_id = %q
  }
}
%s`, id, testAccIntegrationConfig(id, testAccIntegrationAppType, testAccIntegrationString("config", testAccIntegrationMappingTopic)))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					// deleteDependentEntities left Port: an imported document is owned whole once it is configured.
					testAccIntegrationCheck(id, testAccIntegrationConfigEquals(testAccIntegrationMappingTopic)),
					testAccIntegrationConfigStateEquals(testAccIntegrationAddress, testAccIntegrationMappingTopic),
				),
			},
		},
	})
}

// testAccIntegrationResources returns the resources array of a mapping document, as raw JSON.
func testAccIntegrationResources(mapping string) string {
	var doc struct {
		Resources json.RawMessage `json:"resources"`
	}
	if err := json.Unmarshal([]byte(mapping), &doc); err != nil {
		panic(err)
	}
	return string(doc.Resources)
}

func TestAccPortIntegration_configOnCreate(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	steps := []resource.TestStep{}
	for _, extra := range [][]string{
		{testAccIntegrationString("create_port_resources_origin", "Port"), testAccIntegrationString("config", testAccIntegrationMappingTopic)},
		{testAccIntegrationString("config", testAccIntegrationMappingTopic)},
	} {
		steps = append(steps, resource.TestStep{
			Config:      testAccIntegrationConfig(id, testAccIntegrationAppType, extra...),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`create_port_resources_origin`),
		})
	}
	steps = append(steps, resource.TestStep{
		Config: testAccIntegrationConfig(id, testAccIntegrationAppType,
			testAccIntegrationString("create_port_resources_origin", "Empty"),
			testAccIntegrationString("config", testAccIntegrationMappingTopic)),
		ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		Check:            testAccIntegrationCheck(id, testAccIntegrationHasResources(testAccIntegrationMappingTopic)),
	})
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps:                    steps,
	})
}

func testAccIntegrationHasResources(mapping string) func(*portclient.Integration) error {
	var want any
	if err := json.Unmarshal([]byte(testAccIntegrationResources(mapping)), &want); err != nil {
		panic(err)
	}
	return func(i *portclient.Integration) error {
		got, held := i.Config["resources"]
		if !held {
			return errors.New("config.resources is not in Port")
		}
		raw, _ := json.Marshal(got)
		wantRaw, _ := json.Marshal(want)
		if !integrationEqual(parseTestAccJSON(raw), parseTestAccJSON(wantRaw)) {
			return fmt.Errorf("config.resources in Port is %s, want %s", raw, wantRaw)
		}
		return nil
	}
}

func parseTestAccJSON(raw []byte) any {
	value, _ := integrationParseJSON(string(raw))
	return value
}

func TestAccPortIntegration_createPortResourcesOrigin(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	created := testAccIntegrationConfig(id, testAccIntegrationAppType, testAccIntegrationString("create_port_resources_origin", "Empty"), testAccIntegrationString("title", "Origin"))
	renamed := testAccIntegrationConfig(id, testAccIntegrationAppType, testAccIntegrationString("create_port_resources_origin", "Empty"), testAccIntegrationString("title", "Origin, renamed"))
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           created,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccIntegrationKnown("create_port_resources_origin", knownvalue.StringExact("Empty")),
				},
				Check: func(*terraform.State) error {
					// G3 record: does Port ever return createPortResourcesOrigin?
					raw, err := testAccIntegrationRaw(id)
					if err != nil {
						return err
					}
					t.Logf("GET returns createPortResourcesOrigin: %t", strings.Contains(raw, "createPortResourcesOrigin"))
					return nil
				},
			},
			{
				Config:           renamed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					testAccIntegrationKnown("create_port_resources_origin", knownvalue.StringExact("Empty")),
				},
			},
			{
				// Port never returns create_port_resources_origin, and import stores every key of spec and config
				// until the first apply, so none of the three can equal the configured state.
				ResourceName: testAccIntegrationAddress, ImportState: true, ImportStateKind: resource.ImportCommandWithID,
				ImportStateId: id, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "installation_id",
				ImportStateVerifyIgnore: []string{"create_port_resources_origin", "spec", "config"},
			},
			{
				// Configured on import, the origin is an in-place change that stores the value and sends nothing.
				ResourceName: testAccIntegrationAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
				ImportStateId: id,
				// The planned update is the point of the step, so a non-empty plan after the import is expected.
				ExpectNonEmptyPlan: true,
				ImportPlanChecks:   resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}},
			},
		},
	})
}

func TestAccPortIntegration_validation(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	type invalid struct {
		id, appType string
		extra       []string
		message     string
	}
	cases := []invalid{
		{"", testAccIntegrationAppType, nil, `string length|at least 1`},
		{"Bad_ID", testAccIntegrationAppType, nil, `lowercase`},
		{strings.Repeat("a", 54), testAccIntegrationAppType, nil, `string length|at most 53|between 1 and 53`},
		{"a_b", testAccIntegrationAppType, []string{testAccIntegrationString("installation_type", "Saas")}, `Port-hosted`},
		{strings.Repeat("a", 21), testAccIntegrationAppType, []string{testAccIntegrationString("installation_type", "SaasOAuth2")}, `Port-hosted`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("installation_type", "Elsewhere")}, `installation_type`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("create_port_resources_origin", "Everything")}, `create_port_resources_origin`},
		{id, "", nil, `installation_app_type`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("title", "")}, `title`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("version", "")}, `version`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("pinned_version", "")}, `pinned_version`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("spec", `{"other":{}}`)}, `Invalid integration spec`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("spec", `{"appSpec":1}`)}, `Invalid integration spec`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("config", `[]`)}, `Invalid integration config`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("config", `{"resources":[{"selector":{},"port":{"entity":{"mappings":[]}}}]}`)}, `Invalid integration config`},
		{id, testAccIntegrationAppType, []string{testAccIntegrationString("config", `not json`)}, `Invalid JSON String Value`},
		{id, testAccIntegrationAppType, []string{"changelog_destination = { type = \"KAFKA\", url = \"https://example.com\" }"}, `Invalid changelog destination`},
		{id, testAccIntegrationAppType, []string{"changelog_destination = { type = \"WEBHOOK\" }"}, `Invalid changelog destination`},
		{id, testAccIntegrationAppType, []string{"changelog_destination = { type = \"WEBHOOK\", url = \"not a uri\" }"}, `Invalid changelog destination`},
	}
	steps := []resource.TestStep{}
	for _, c := range cases {
		steps = append(steps, resource.TestStep{
			Config:      testAccIntegrationConfig(c.id, c.appType, c.extra...),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(c.message),
		})
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

func TestAccPortIntegration_specValidate(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := "tf-acc-validate"
	client := testAccIntegrationNewClient()
	// G5 record: what the validation endpoint answers for a valid-shaped and an invalid spec.
	probe := func(label string, appSpec map[string]any) (rejected bool) {
		outcome, err := client.ValidateIntegrationSpec(context.Background(), "linear", map[string]any{
			"installationId": id, "installationType": "SaasOAuth2", "validationMode": "appSpec", "spec": map[string]any{"appSpec": appSpec},
		})
		if err != nil {
			t.Logf("spec validation of %s: Port could not be asked: %v", label, err)
			return false
		}
		t.Logf("spec validation of %s: valid=%t message=%q trace_id=%s", label, outcome.Valid, outcome.Message, outcome.TraceID)
		return !outcome.Valid
	}
	probe("a valid-shaped spec", map[string]any{"scheduledResyncInterval": "1h"})
	rejected := probe("an invalid spec", map[string]any{"scheduledResyncInterval": "5m"})

	invalid := testAccIntegrationConfig(id, "linear",
		testAccIntegrationString("installation_type", "SaasOAuth2"),
		testAccIntegrationString("spec", `{"appSpec":{"scheduledResyncInterval":"5m"}}`))
	steps := []resource.TestStep{}
	if rejected {
		steps = append(steps, resource.TestStep{
			Config:      invalid,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Port rejected the integration spec`),
		})
	} else {
		// Port cannot say: the plan succeeds with a warning and still creates the integration.
		steps = append(steps, resource.TestStep{
			Config:             invalid,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)},
			},
		})
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

// TestAccPortIntegration_specPatchProbe is the G7 proof: what PATCH {spec:{appSpec:{c}}} does to a spec that
// holds appSpec.a and integrationSpec.b. It is a client-level test with no Terraform step. Result (i) (the PATCH
// replaces the whole spec) or "unprovable live" passes: whole-spec ownership is built. Results (ii) and (iii) fail: the
// provider must not change here, Test routes the item to Plan.
func TestAccPortIntegration_specPatchProbe(t *testing.T) {
	testAccIntegrationPreCheck(t)
	t.Parallel()
	id := testAccIntegrationID()
	client := testAccIntegrationNewClient()
	ctx := context.Background()
	both := map[string]any{"appSpec": map[string]any{"a": "1"}, "integrationSpec": map[string]any{"b": "2"}}
	t.Cleanup(func() { testAccIntegrationDelete(t, id) })

	// (1) A self-hosted integration with both sections. If the create is rejected, create without spec and PATCH it in.
	body := map[string]any{"installationId": id, "installationAppType": testAccIntegrationAppType, "installationType": "OnPrem", "createPortResourcesOrigin": "Empty", "spec": both}
	if _, err := client.CreateIntegration(ctx, body); err != nil {
		t.Logf("G7: create with spec was rejected: %v", err)
		delete(body, "spec")
		if _, err := client.CreateIntegration(ctx, body); err != nil {
			t.Fatalf("creating the probe integration %q: %v", id, err)
		}
		testAccIntegrationWaitFound(t, id)
		if status, err := client.PatchIntegration(ctx, id, map[string]any{"spec": both}); err != nil {
			t.Logf("G7 unprovable live: PATCH of both spec sections was rejected: %v (status %d); result (i) applies", err, status)
			return
		}
	}
	testAccIntegrationWaitFound(t, id)
	testAccIntegrationLogRaw(t, "G7 before the probe PATCH", id)
	seeded, err := client.GetIntegration(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !integrationEqual(integrationAsMap(seeded.Spec["appSpec"]), map[string]any{"a": "1"}) || !integrationEqual(integrationAsMap(seeded.Spec["integrationSpec"]), map[string]any{"b": "2"}) {
		raw, _ := testAccIntegrationRaw(id)
		t.Logf("G7 unprovable live: the probe integration does not hold appSpec.a and integrationSpec.b: %s; result (i) applies", raw)
		return
	}

	// (2) The probe: PATCH one key of one section.
	status, err := client.PatchIntegration(ctx, id, map[string]any{"spec": map[string]any{"appSpec": map[string]any{"c": "3"}}})
	if err != nil {
		t.Fatalf("G7 probe PATCH: %v", err)
	}
	if status == http.StatusAccepted {
		if _, err := waitIntegration(ctx, client, id, integrationWaitSettled, testAccIntegrationWaitBound); err != nil {
			t.Logf("G7: the wait after the probe PATCH ended with: %v", err)
		}
	}
	var after *portclient.Integration
	for attempt := 0; attempt < 30; attempt++ {
		if after, err = client.GetIntegration(ctx, id); err == nil && integrationEqual(integrationAsMap(after.Spec["appSpec"]), map[string]any{"c": "3"}) ||
			err == nil && integrationEqual(integrationAsMap(after.Spec["appSpec"]), map[string]any{"a": "1", "c": "3"}) {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		t.Fatalf("G7: reading the integration after the probe PATCH: %v", err)
	}
	testAccIntegrationLogRaw(t, "G7 after the probe PATCH", id)

	// (3) Classify.
	raw, _ := json.Marshal(after.Spec)
	appSpec, integrationSpec := integrationAsMap(after.Spec["appSpec"]), integrationAsMap(after.Spec["integrationSpec"])
	switch {
	case integrationEqual(after.Spec, map[string]any{"appSpec": map[string]any{"c": "3"}}):
		t.Logf("G7 result (i): PATCH replaced the whole spec: %s", raw)
	case integrationEqual(appSpec, map[string]any{"c": "3"}) && integrationEqual(integrationSpec, map[string]any{"b": "2"}):
		t.Fatalf("G7 result (ii): PATCH replaced the appSpec section and kept integrationSpec.b: %s. Route to Plan; do not change the provider", raw)
	case integrationEqual(appSpec, map[string]any{"a": "1", "c": "3"}) && integrationEqual(integrationSpec, map[string]any{"b": "2"}):
		t.Fatalf("G7 result (iii): PATCH merged the keys and kept appSpec.a and integrationSpec.b: %s. Route to Plan; do not change the provider", raw)
	default:
		t.Fatalf("G7 result unexpected: %s. Route to Plan; do not change the provider", raw)
	}
}

func TestAccPortIntegration_responseShape(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	full := testAccIntegrationConfig(id, testAccIntegrationAppType,
		testAccIntegrationString("title", "Shape"),
		testAccIntegrationString("version", "1.33.7"),
		testAccIntegrationString("pinned_version", "1.33.7"),
		testAccIntegrationString("create_port_resources_origin", "Empty"),
		testAccIntegrationString("config", testAccIntegrationMappingTopic),
		testAccIntegrationChangelog("WEBHOOK", "https://example.com/hook", true))
	updated := testAccIntegrationConfig(id, testAccIntegrationAppType,
		testAccIntegrationString("title", "Shape, renamed"),
		testAccIntegrationString("version", "1.33.7"),
		testAccIntegrationString("pinned_version", "1.33.7"),
		testAccIntegrationString("create_port_resources_origin", "Empty"),
		testAccIntegrationString("config", testAccIntegrationMappingTopic),
		testAccIntegrationChangelog("WEBHOOK", "https://example.com/hook", true))
	check := func(label string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			testAccIntegrationLogRaw(t, label, id)
			return testAccIntegrationStateEqualsPort(id)(s)
		}
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           full,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            check("after create"),
			},
			{
				Config:           updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            check("after update"),
			},
			{
				ResourceName: testAccIntegrationAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
				ImportStateId: id,
				// The planned update is the point of the step, so a non-empty plan after the import is expected.
				ExpectNonEmptyPlan: true,
				ImportPlanChecks:   resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionUpdate)}},
				ImportStateCheck: func([]*terraform.InstanceState) error {
					testAccIntegrationLogRaw(t, "after import", id)
					return nil
				},
			},
		},
	})
}

// testAccIntegrationStateEqualsPort compares the scalar attributes of the state with the integration Port holds,
// nulls included: an attribute Port does not return is absent from the state.
func testAccIntegrationStateEqualsPort(id string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources["port_integration.test"]
		if !ok {
			return errors.New("port_integration.test is not in state")
		}
		integration, err := testAccIntegrationNewClient().GetIntegration(context.Background(), id)
		if err != nil {
			return err
		}
		attrs := rs.Primary.Attributes
		for name, want := range map[string]*string{
			"installation_app_type": integration.InstallationAppType, "installation_type": integration.InstallationType,
			"title": integration.Title, "version": integration.Version, "pinned_version": integration.PinnedVersion, "status": integration.Status,
		} {
			got, held := attrs[name]
			switch {
			case want == nil && held && got != "":
				return fmt.Errorf("%s is %q in state, Port returns none", name, got)
			case want != nil && (!held || got != *want):
				return fmt.Errorf("%s is %q in state, Port returns %q", name, got, *want)
			}
		}
		return nil
	}
}

func TestAccPortIntegrationDataSource_basic(t *testing.T) {
	testAccIntegrationPreCheck(t)
	id := testAccIntegrationID()
	config := testAccIntegrationConfig(id, testAccIntegrationAppType,
		testAccIntegrationString("create_port_resources_origin", "Empty"),
		testAccIntegrationString("title", "Data source"),
		testAccIntegrationString("config", testAccIntegrationMappingTopic)) + `
data "port_integration" "test" {
  installation_id = port_integration.test.installation_id
}
`
	attributes := []string{"installation_id", "installation_app_type", "installation_type", "title", "version", "pinned_version", "status"}
	checks := []resource.TestCheckFunc{}
	for _, attribute := range attributes {
		if attribute == "status" || attribute == "version" || attribute == "pinned_version" {
			continue // not set by every Port answer
		}
		checks = append(checks, resource.TestCheckResourceAttrPair(testAccIntegrationDataSource, attribute, testAccIntegrationAddress, attribute))
	}
	// config and spec are compared as whole documents, semantically: the resource owns config whole and keeps
	// the configured text when it equals Port's document, so the text may differ in key order and whitespace. spec is
	// not configured here, so the resource holds null and the data source Port's whole spec.
	checks = append(checks, func(s *terraform.State) error {
		resourceState, ok := s.RootModule().Resources["port_integration.test"]
		dataSource, found := s.RootModule().Resources["data.port_integration.test"]
		if !ok || !found {
			return errors.New("the resource or the data source is not in state")
		}
		for _, attribute := range []string{"config", "spec"} {
			fromResource, resourceHolds := resourceState.Primary.Attributes[attribute]
			fromDataSource := dataSource.Primary.Attributes[attribute]
			if attribute == "spec" && !resourceHolds {
				continue
			}
			if !integrationEqual(parseTestAccJSON([]byte(fromResource)), parseTestAccJSON([]byte(fromDataSource))) {
				return fmt.Errorf("%s differs: resource %s, data source %s", attribute, fromResource, fromDataSource)
			}
		}
		doc, err := testAccIntegrationConfigKeys(dataSource.Primary.Attributes["config"])
		if err != nil {
			return err
		}
		if _, held := doc["resources"]; !held {
			return errors.New("config.resources is missing from the data source")
		}
		return nil
	})
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccIntegrationPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroy,
		Steps: []resource.TestStep{
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntegrationAddress, plancheck.ResourceActionCreate)}, PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.ComposeAggregateTestCheckFunc(checks...),
			},
		},
	})
}

// testAccIntegrationConfigWithoutAppType is a configuration that lacks the required installation_app_type.
func testAccIntegrationConfigWithoutAppType(id string) string {
	return fmt.Sprintf("provider \"port\" {}\n\nresource \"port_integration\" \"test\" {\n  installation_id = %q\n}\n", id)
}
