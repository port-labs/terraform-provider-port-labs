// SPDX-License-Identifier: MPL-2.0

package organization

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
	"sync"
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

const serviceAccountAccResource = "port_service_account.test"

// No acceptance test in this file reads, prints, logs, formats, writes to a file or puts in HCL or state a
// credential value. Only TestAccPortServiceAccount_destroyRevokesCredentials holds a credential pair, in memory.

// serviceAccountAccFixtures are objects created outside Terraform with the ticket's own client. Each is removed
// by t.Cleanup and again by CheckDestroy, because plugin-testing skips CheckDestroy when the state is empty.
type serviceAccountAccFixtures struct {
	mu       sync.Mutex
	cleanups []func()
}

func (f *serviceAccountAccFixtures) add(cleanup func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, cleanup)
}

func (f *serviceAccountAccFixtures) cleanup() {
	f.mu.Lock()
	pending := f.cleanups
	f.cleanups = nil
	f.mu.Unlock()
	for i := len(pending) - 1; i >= 0; i-- {
		pending[i]()
	}
}

func newServiceAccountAccFixtures(t *testing.T) *serviceAccountAccFixtures {
	t.Helper()
	f := &serviceAccountAccFixtures{}
	t.Cleanup(f.cleanup)
	return f
}

// testAccServiceAccountPreCheck skips without TF_ACC and fails, never skips, when TF_ACC is set and the Port
// credentials are missing. The shared portacctest.PreCheck skips, so it is not used.
func testAccServiceAccountPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	if os.Getenv("PORT_TOKEN") == "" && (os.Getenv("PORT_CLIENT_ID") == "" || os.Getenv("PORT_CLIENT_SECRET") == "") {
		t.Fatal("TF_ACC is set but the Port credentials are missing: set PORT_CLIENT_ID and PORT_CLIENT_SECRET or PORT_TOKEN")
	}
}

func testAccServiceAccountRandom() string {
	return strings.ToLower(acctest.RandString(8))
}

// testAccServiceAccountIdentifier is a fresh probe identifier (SoW K5).
func testAccServiceAccountIdentifier() string {
	return "tf-probe-sa-" + testAccServiceAccountRandom() + "@serviceaccounts.getport.io"
}

// testAccServiceAccountDelete deletes a service account out of band, disabled first like destroy; a missing one
// is not an error.
func testAccServiceAccountDelete(identifier string) {
	c := portacctest.NewPortClient()
	_ = c.DisableServiceAccount(context.Background(), identifier)
	_ = c.DeleteServiceAccount(context.Background(), identifier)
}

// testAccServiceAccountCreateEntity creates a service account outside Terraform. A Moderator needs the
// blueprints it moderates: Port refuses one without (ticket T1).
func testAccServiceAccountCreateEntity(t *testing.T, f *serviceAccountAccFixtures, identifier string, title, role string, blueprints ...string) {
	t.Helper()
	properties := map[string]any{"port_type": portclient.ServiceAccountPortType, "status": "Active"}
	if role != "" {
		properties["port_role"] = role
	}
	if len(blueprints) > 0 {
		properties["moderated_blueprints"] = blueprints
	}
	body := map[string]any{"identifier": identifier, "properties": properties}
	if title != "" {
		body["title"] = title
	}
	if _, err := portacctest.NewPortClient().CreateServiceAccount(context.Background(), body); err != nil {
		t.Fatalf("creating fixture service account %q: %v", identifier, err)
	}
	f.add(func() { testAccServiceAccountDelete(identifier) })
}

// testAccServiceAccountWait repeats check once a second for up to a minute until it succeeds. Port serves a new
// team, blueprint or credential from several services that catch up at different times, so a request that names
// an object created a moment ago can be refused once and accepted a second later. The test fails with the last
// answer of Port when the minute passes.
func testAccServiceAccountWait(t *testing.T, what string, check func() error) {
	t.Helper()
	testAccServiceAccountWaitFor(t, what, time.Minute, check)
}

// testAccServiceAccountWaitFor is testAccServiceAccountWait with the time to wait given.
func testAccServiceAccountWaitFor(t *testing.T, what string, limit time.Duration, check func() error) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: still refused after %s: %v", what, limit, err)
		}
		time.Sleep(time.Second)
	}
}

// testAccServiceAccountTeam returns the name of a team to write on a service account outside Terraform, and
// the team's entity in the _team blueprint is what Port checks that name against. Port fills that blueprint from
// the teams asynchronously, and in the acceptance runs of 2026-12-21 the entity of a team created a moment
// earlier was still absent after five minutes (the write that names it was refused for the whole wait, while a
// rerun with another new team passed in seconds). So the tests use a team that has existed for a while and has
// a _team entity, and create one only when the organization has none.
func testAccServiceAccountTeam(t *testing.T, f *serviceAccountAccFixtures) string {
	t.Helper()
	if name := testAccServiceAccountEstablishedTeam(); name != "" {
		return name
	}
	return testAccServiceAccountCreateTeam(t, f)
}

// testAccServiceAccountEstablishedTeam returns the identifier of a _team entity that is more than an hour old
// and not a fixture of an acceptance test (those are named tf_ or tf-), or "" when there is none or Port
// cannot list them.
func testAccServiceAccountEstablishedTeam() string {
	raw, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, "/v1/blueprints/_team/entities", nil)
	if err != nil {
		return ""
	}
	var body struct {
		Entities []struct {
			Identifier string `json:"identifier"`
			CreatedAt  string `json:"createdAt"`
		} `json:"entities"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	best, bestAt := "", time.Time{}
	for _, e := range body.Entities {
		created, err := time.Parse(time.RFC3339, e.CreatedAt)
		if err != nil || e.Identifier == "" || strings.HasPrefix(e.Identifier, "tf_") || strings.HasPrefix(e.Identifier, "tf-") {
			continue
		}
		if time.Since(created) < time.Hour {
			continue
		}
		if best == "" || created.Before(bestAt) || (created.Equal(bestAt) && e.Identifier < best) {
			best, bestAt = e.Identifier, created
		}
	}
	return best
}

// testAccServiceAccountCreateTeam creates a fixture team with the ticket's own client and returns its name once
// the teams API serves it. It is the fallback of testAccServiceAccountTeam for an organization without an
// established team; the write that names the team (testAccServiceAccountWriteTeam) waits for Port to accept it.
func testAccServiceAccountCreateTeam(t *testing.T, f *serviceAccountAccFixtures) string {
	t.Helper()
	name := "tf_probe_sa_team_" + testAccServiceAccountRandom()
	c := portacctest.NewPortClient()
	if _, err := c.Do(context.Background(), http.MethodPost, "/v1/teams", map[string]any{"name": name, "description": "Terraform acceptance test team"}); err != nil {
		t.Fatalf("creating fixture team %q: %v", name, err)
	}
	f.add(func() { _, _ = c.Do(context.Background(), http.MethodDelete, "/v1/teams/"+url.PathEscape(name), nil) })
	testAccServiceAccountWait(t, "reading fixture team "+name, func() error {
		_, err := c.Do(context.Background(), http.MethodGet, "/v1/teams/"+url.PathEscape(name), nil)
		return err
	})
	return name
}

// testAccServiceAccountWriteTeam writes team on the service account outside Terraform, the way another tool
// would, and repeats the write for up to two minutes while Port still refuses the team: the services that
// check a team name catch up at different times, and the failure message is Port's last answer. A wait longer
// than that only delays the verdict of the acceptance run.
func testAccServiceAccountWriteTeam(t *testing.T, identifier, team string) {
	t.Helper()
	testAccServiceAccountWaitFor(t, fmt.Sprintf("writing the fixture team on %q", identifier), 2*time.Minute, func() error {
		_, err := portacctest.NewPortClient().Do(context.Background(), http.MethodPatch, "/v1/blueprints/_user/entities/"+url.PathEscape(identifier), map[string]any{"team": []string{team}})
		return err
	})
}

// testAccServiceAccountEntityRaw reads the entity as a map, including keys the resource does not own.
func testAccServiceAccountEntityRaw(identifier string) (map[string]any, error) {
	raw, err := portacctest.NewPortClient().Do(context.Background(), http.MethodGet, "/v1/blueprints/_user/entities/"+url.PathEscape(identifier), nil)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Entity map[string]any `json:"entity"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Entity, nil
}

// testAccServiceAccountCreateBlueprint creates a fixture blueprint with the ticket's own client and removes it
// again in the cleanup.
func testAccServiceAccountCreateBlueprint(t *testing.T, f *serviceAccountAccFixtures, identifier string) {
	t.Helper()
	c := portacctest.NewPortClient()
	body := map[string]any{"identifier": identifier, "title": "Terraform acceptance test blueprint", "schema": map[string]any{"properties": map[string]any{}}}
	if _, err := c.Do(context.Background(), http.MethodPost, "/v1/blueprints", body); err != nil {
		t.Fatalf("creating fixture blueprint %q: %v", identifier, err)
	}
	f.add(func() {
		_, _ = c.Do(context.Background(), http.MethodDelete, "/v1/blueprints/"+url.PathEscape(identifier), nil)
	})
	testAccServiceAccountWait(t, "reading fixture blueprint "+identifier, func() error {
		_, err := c.Do(context.Background(), http.MethodGet, "/v1/blueprints/"+url.PathEscape(identifier), nil)
		return err
	})
}

// testAccServiceAccountEntityHas reads the entity as Port stores it and asserts its port_role and that its
// moderated_blueprints hold every wanted blueprint.
func testAccServiceAccountEntityHas(identifier, role string, blueprints ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		e, err := testAccServiceAccountEntityRaw(identifier)
		if err != nil {
			return err
		}
		props, _ := e["properties"].(map[string]any)
		if props["port_role"] != role {
			return fmt.Errorf("port_role in Port = %v, want %q", props["port_role"], role)
		}
		got, _ := props["moderated_blueprints"].([]any)
		for _, want := range blueprints {
			found := false
			for _, g := range got {
				found = found || g == want
			}
			if !found {
				return fmt.Errorf("moderated_blueprints in Port = %v, want it to contain %q", got, want)
			}
		}
		return nil
	}
}

// testAccServiceAccountMessagePattern matches Port's message after `HTTP 422` as Terraform prints it: a long
// message is wrapped, so every whitespace run (and the box-drawing prefix of a wrapped line) may separate two
// words.
func testAccServiceAccountMessagePattern(message string) *regexp.Regexp {
	words := strings.Fields(message)
	quoted := make([]string, 0, len(words))
	for _, w := range words {
		quoted = append(quoted, regexp.QuoteMeta(w))
	}
	return regexp.MustCompile(`(?s)HTTP[\s│]+422.*` + strings.Join(quoted, `[\s│]+`))
}

// testAccCheckServiceAccountDestroy expects every port_service_account in state to be gone from Port.
func testAccCheckServiceAccountDestroy(s *terraform.State) error {
	c := portacctest.NewPortClient()
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "port_service_account" {
			continue
		}
		identifier := rs.Primary.Attributes["identifier"]
		_, err := c.GetServiceAccount(context.Background(), identifier)
		if err == nil {
			return fmt.Errorf("port_service_account %q still exists in Port", identifier)
		}
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("checking port_service_account %q: %w", identifier, err)
		}
	}
	return nil
}

// checkDestroy runs the destroy check and any extra checks, then removes the fixtures.
func (f *serviceAccountAccFixtures) checkDestroy(extra ...func() error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		defer f.cleanup()
		if err := testAccCheckServiceAccountDestroy(s); err != nil {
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

func testAccServiceAccountImportID(resourceName string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", resourceName)
		}
		return rs.Primary.Attributes["identifier"], nil
	}
}

func testAccServiceAccountConfig(identifier string, extra ...string) string {
	lines := []string{
		"provider \"port\" {}",
		"",
		"resource \"port_service_account\" \"test\" {",
		fmt.Sprintf("  identifier = %q", identifier),
	}
	lines = append(lines, extra...)
	lines = append(lines, "}")
	return strings.Join(lines, "\n") + "\n"
}

// testAccServiceAccountPortType asserts that the entity in Port is a service account.
func testAccServiceAccountPortType(identifier string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		e, err := portacctest.NewPortClient().GetServiceAccount(context.Background(), identifier)
		if err != nil {
			return fmt.Errorf("reading %q: %w", identifier, err)
		}
		if e.Properties.PortType != portclient.ServiceAccountPortType {
			return fmt.Errorf("%q has port_type %q", identifier, e.Properties.PortType)
		}
		return nil
	}
}

// testAccServiceAccountSecretMissing returns an error when the organization secret exists.
func testAccServiceAccountSecretMissing(name string) error {
	_, err := portacctest.NewPortClient().GetServiceAccountHandoffSecret(context.Background(), name)
	if err == nil {
		return fmt.Errorf("organization secret %q still exists", name)
	}
	if !errors.Is(err, portclient.ErrNotFound) {
		return fmt.Errorf("checking organization secret %q: %w", name, err)
	}
	return nil
}

func testAccServiceAccountCommonCase(f *serviceAccountAccFixtures, steps []resource.TestStep, extra ...func() error) resource.TestCase {
	return resource.TestCase{
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		CheckDestroy:             f.checkDestroy(extra...),
		Steps:                    steps,
	}
}

func TestAccPortServiceAccount_basic(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()

	// The client ID comes from the create response and never changes after creation.
	clientIDKept := statecheck.CompareValue(compare.ValuesSame())

	steps := []resource.TestStep{
		{
			// Minimal configuration: only the identifier. Port's defaults fill port_role and status.
			Config: testAccServiceAccountConfig(identifier),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("port_role"), knownvalue.StringExact("Member")),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("status"), knownvalue.StringExact("Active")),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("credentials_secret_name"), knownvalue.Null()),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("moderated_blueprints"), knownvalue.Null()),
				statecheck.ExpectIdentity(serviceAccountAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
				// A null client ID here is evidence that Port returned no credentials: requirement R4 cannot be met.
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("client_id"), knownvalue.StringRegexp(regexp.MustCompile(`^.+$`))),
				clientIDKept.AddStateValue(serviceAccountAccResource, tfjsonpath.New("client_id")),
			},
			Check: testAccServiceAccountPortType(identifier),
		},
		{
			// A Moderator moderates at least one blueprint: Port refuses one without.
			Config: testAccServiceAccountConfig(identifier, "  title     = \"Probe bot\"", "  port_role = \"Moderator\"", "  moderated_blueprints = [\"_scorecard\"]"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("title"), knownvalue.StringExact("Probe bot")),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("port_role"), knownvalue.StringExact("Moderator")),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("moderated_blueprints"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("_scorecard")})),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("status"), knownvalue.StringExact("Active")),
				clientIDKept.AddStateValue(serviceAccountAccResource, tfjsonpath.New("client_id")),
			},
		},
		{
			ResourceName:                         serviceAccountAccResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateIdFunc:                    testAccServiceAccountImportID(serviceAccountAccResource),
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
			// timeouts is configuration only: Port never returns it. Port never returns the client ID after
			// creation either, so an import cannot know it.
			ImportStateVerifyIgnore: []string{"timeouts", "client_id"},
		},
		{
			ResourceName:      serviceAccountAccResource,
			ImportState:       true,
			ImportStateKind:   resource.ImportBlockWithID,
			ImportStateIdFunc: testAccServiceAccountImportID(serviceAccountAccResource),
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
			},
		},
		{
			ResourceName:      serviceAccountAccResource,
			ImportState:       true,
			ImportStateKind:   resource.ImportBlockWithResourceIdentity,
			ImportStateIdFunc: testAccServiceAccountImportID(serviceAccountAccResource),
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
			},
		},
	}

	tc := testAccServiceAccountCommonCase(f, steps)
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

func TestAccPortServiceAccount_update(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	team := testAccServiceAccountTeam(t, f)
	identifier := testAccServiceAccountIdentifier()

	untouched := func(title, role string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			e, err := testAccServiceAccountEntityRaw(identifier)
			if err != nil {
				return err
			}
			props, _ := e["properties"].(map[string]any)
			if e["title"] != title || props["port_role"] != role {
				return fmt.Errorf("title and port_role in Port = %v and %v, want %q and %q", e["title"], props["port_role"], title, role)
			}
			if props["port_type"] != portclient.ServiceAccountPortType || props["status"] != "Active" {
				return fmt.Errorf("port_type and status changed: %v", props)
			}
			return nil
		}
	}
	teamKept := func(*terraform.State) error {
		e, err := testAccServiceAccountEntityRaw(identifier)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(e["team"])
		if !strings.Contains(string(raw), team) {
			return fmt.Errorf("the team written outside Terraform was lost: %s", raw)
		}
		return nil
	}

	steps := []resource.TestStep{
		{
			Config: testAccServiceAccountConfig(identifier, "  title     = \"A\"", "  port_role = \"Member\""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		{
			// A team is written outside Terraform: an update must keep it.
			PreConfig: func() { testAccServiceAccountWriteTeam(t, identifier, team) },
			// The role and its blueprints go in one PATCH (Port refuses a Moderator without a blueprint).
			Config: testAccServiceAccountConfig(identifier, "  title     = \"B\"", "  port_role = \"Moderator\"", "  moderated_blueprints = [\"_scorecard\"]"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeTestCheckFunc(untouched("B", "Moderator"), teamKept),
		},
		{
			// title, port_role and moderated_blueprints are removed from the configuration: nothing is sent and
			// Port keeps the values.
			Config: testAccServiceAccountConfig(identifier),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeTestCheckFunc(untouched("B", "Moderator"), teamKept),
		},
	}
	tc := testAccServiceAccountCommonCase(f, steps)
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

func TestAccPortServiceAccount_disappears(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()
	config := testAccServiceAccountConfig(identifier, "  title = \"Disappears\"")
	deleteOutOfBand := func() {
		testAccServiceAccountDelete(identifier)
	}

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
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
					plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate),
				},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		{
			// Deleted again before the final destroy: destroying a missing service account must succeed.
			PreConfig:          deleteOutOfBand,
			Config:             config,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
			},
		},
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

func TestAccPortServiceAccount_identifierReplace(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	first := testAccServiceAccountIdentifier()
	second := testAccServiceAccountIdentifier()
	f.add(func() { testAccServiceAccountDelete(first) })
	f.add(func() { testAccServiceAccountDelete(second) })

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config: testAccServiceAccountConfig(first),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		{
			Config: testAccServiceAccountConfig(second),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionReplace)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: func(*terraform.State) error {
				c := portacctest.NewPortClient()
				if _, err := c.GetServiceAccount(context.Background(), first); !errors.Is(err, portclient.ErrNotFound) {
					return fmt.Errorf("the old service account %q must be gone, got %w", first, err)
				}
				if _, err := c.GetServiceAccount(context.Background(), second); err != nil {
					return fmt.Errorf("the new service account %q must exist: %w", second, err)
				}
				return nil
			},
		},
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

func TestAccPortServiceAccount_existing(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	existing := testAccServiceAccountIdentifier()
	other := testAccServiceAccountIdentifier()
	f.add(func() { testAccServiceAccountDelete(other) })
	testAccServiceAccountCreateEntity(t, f, existing, "pre", "")

	// G1: record the status Port answers a duplicate create with (no body).
	_, dupErr := portacctest.NewPortClient().CreateServiceAccount(context.Background(), map[string]any{
		"identifier": existing,
		"properties": map[string]any{"port_type": portclient.ServiceAccountPortType, "status": "Active"},
	})
	var apiErr *portclient.ServiceAccountError
	if errors.As(dupErr, &apiErr) {
		t.Logf("a duplicate create is answered with HTTP %d", apiErr.Status)
	} else {
		t.Logf("a duplicate create was not answered with an API error (err is nil: %v)", dupErr == nil)
	}

	unchanged := func() error {
		e, err := portacctest.NewPortClient().GetServiceAccount(context.Background(), existing)
		if err != nil {
			return fmt.Errorf("reading the pre-existing service account %q: %w", existing, err)
		}
		if e.Title != "pre" {
			return fmt.Errorf("the pre-existing service account %q was changed: title %q", existing, e.Title)
		}
		return nil
	}

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config:      testAccServiceAccountConfig(existing, "  title = \"other\""),
			ExpectError: regexp.MustCompile(`(?s)already\s+exists.*import`),
		},
		{
			// A second apply keeps the state non-empty, so CheckDestroy runs and proves the entity is unchanged.
			Config: testAccServiceAccountConfig(other),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: func(*terraform.State) error { return unchanged() },
		},
	}, unchanged)
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

func TestAccPortServiceAccount_validation(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)

	invalidID := func(identifier, pattern string) resource.TestStep {
		return resource.TestStep{
			Config:      testAccServiceAccountConfig(identifier),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(pattern),
		}
	}
	valid := "tf-probe-sa-validation@serviceaccounts.getport.io"
	invalid := func(pattern string, extra ...string) resource.TestStep {
		return resource.TestStep{
			Config:      testAccServiceAccountConfig(valid, extra...),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(pattern),
		}
	}
	long := strings.Repeat("a", 1001-len("@serviceaccounts.getport.io")) + "@serviceaccounts.getport.io"

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		invalidID("bot@example.com", `(?s)must\s+be\s+a\s+name\s+followed\s+by`),
		invalidID("@serviceaccounts.getport.io", `(?s)must\s+be\s+a\s+name\s+followed\s+by`),
		invalidID("a@b@serviceaccounts.getport.io", `(?s)exactly\s+one`),
		invalidID("CI-Bot@serviceaccounts.getport.io", `(?s)upper-case`),
		invalidID("a,b@serviceaccounts.getport.io", `(?s)may\s+only\s+contain`),
		invalidID("..", `(?s)must\s+not\s+be`),
		invalidID(long, `(?s)at\s+most\s+1000`),
		invalid(`(?s)must\s+be\s+one\s+of`, "  port_role = \"Owner\""),
		invalid(`(?s)string\s+length\s+must\s+be\s+at\s+least\s+1`, "  title = \"\""),
		// An empty set cannot round-trip (Port returns null for none), and an element must not be empty.
		invalid(`(?s)must\s+contain\s+at\s+least\s+1`, "  moderated_blueprints = []"),
		invalid(`(?s)string\s+length\s+must\s+be\s+at\s+least\s+1`, "  moderated_blueprints = [\"\"]"),
		invalid(`(?s)Invalid\s+credentials\s+secret\s+name`, "  credentials_secret_name = \"a.b\""),
		invalid(`(?s)at\s+most\s+86`, fmt.Sprintf("  credentials_secret_name = %q", strings.Repeat("a", 87))),
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

func TestAccPortServiceAccountDataSource_basic(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()
	missing := "tf-probe-sa-" + testAccServiceAccountRandom() + "-missing@serviceaccounts.getport.io"
	dataSource := "data.port_service_account.test"

	withData := testAccServiceAccountConfig(identifier, "  title     = \"Data source bot\"", "  port_role = \"Moderator\"", "  moderated_blueprints = [\"_scorecard\"]") +
		"\ndata \"port_service_account\" \"test\" {\n  identifier = port_service_account.test.identifier\n}\n"
	dataOnly := func(id string) string {
		return "provider \"port\" {}\n\ndata \"port_service_account\" \"test\" {\n  identifier = " + fmt.Sprintf("%q", id) + "\n}\n"
	}

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config:      dataOnly(missing),
			ExpectError: regexp.MustCompile(regexp.QuoteMeta(missing)),
		},
		{
			// A human user's identifier can never be read: validation stops it before any request.
			Config:      dataOnly("bot@example.com"),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)must\s+be\s+a\s+name\s+followed\s+by`),
		},
		{
			Config: withData,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("identifier"), knownvalue.StringExact(identifier)),
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("title"), knownvalue.StringExact("Data source bot")),
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("port_role"), knownvalue.StringExact("Moderator")),
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("status"), knownvalue.StringExact("Active")),
			},
		},
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

// testAccServiceAccountNoCredentialKeys asserts that no state attribute key holds a credential: nothing with
// `secret` or `credential` in its name other than credentials_secret_name, and nothing with `client` other
// than client_id.
func testAccServiceAccountNoCredentialKeys(resourceName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("resource %s not found in state", resourceName)
		}
		for key := range rs.Primary.Attributes {
			if key == "credentials_secret_name" || key == "client_id" {
				continue
			}
			if strings.Contains(key, "secret") || strings.Contains(key, "credential") || strings.Contains(key, "client") {
				return fmt.Errorf("the state has the credential-like attribute %q", key)
			}
		}
		return nil
	}
}

// TestAccPortServiceAccount_credentialsNotStored (V-A8): the state holds no credential attribute and the TRACE
// log names none of the credential keys. The real secret is unknown to the test by design, so the key names are
// the evidence here; the offline tests prove the values.
func TestAccPortServiceAccount_credentialsNotStored(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()
	logPath := t.TempDir() + "/terraform.log"
	t.Setenv("TF_LOG", "TRACE")
	t.Setenv("TF_ACC_LOG_PATH", logPath)

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config: testAccServiceAccountConfig(identifier),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
			},
			Check: resource.ComposeTestCheckFunc(
				// Ticket K2: the client ID is not a secret and is kept; the client secret never is.
				resource.TestCheckResourceAttrSet(serviceAccountAccResource, "client_id"),
				resource.TestCheckNoResourceAttr(serviceAccountAccResource, "client_secret"),
				resource.TestCheckNoResourceAttr(serviceAccountAccResource, "credentials"),
				testAccServiceAccountNoCredentialKeys(serviceAccountAccResource),
			),
		},
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.Test(t, tc)

	log, err := os.ReadFile(logPath)
	if err != nil || len(log) == 0 {
		t.Fatalf("the TRACE log %s must exist and not be empty: %v", logPath, err)
	}
	for _, key := range []string{"clientSecret", "clientId", "additionalData"} {
		if strings.Contains(string(log), key) {
			t.Errorf("the TRACE log names the credential key %q", key)
		}
	}
}

// TestAccPortServiceAccount_importUnconfigured (V-A9): an import with a configuration that sets neither title nor
// port_role plans no change and sends nothing.
func TestAccPortServiceAccount_importUnconfigured(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()
	testAccServiceAccountCreateEntity(t, f, identifier, "Bot", "Moderator", "_scorecard")
	config := testAccServiceAccountConfig(identifier)
	unchanged := func(*terraform.State) error {
		e, err := portacctest.NewPortClient().GetServiceAccount(context.Background(), identifier)
		if err != nil {
			return err
		}
		if e.Title != "Bot" || e.Properties.PortRole != "Moderator" {
			return fmt.Errorf("the imported service account changed: title %q, port_role %q", e.Title, e.Properties.PortRole)
		}
		return nil
	}

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config:          config,
			ResourceName:    serviceAccountAccResource,
			ImportState:     true,
			ImportStateKind: resource.ImportBlockWithID,
			ImportStateId:   identifier,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
			},
		},
		{
			Config:             config,
			ResourceName:       serviceAccountAccResource,
			ImportState:        true,
			ImportStateKind:    resource.ImportCommandWithID,
			ImportStateId:      identifier,
			ImportStatePersist: true,
		},
		{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("title"), knownvalue.StringExact("Bot")),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("port_role"), knownvalue.StringExact("Moderator")),
			},
			Check: unchanged,
		},
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

// TestAccPortServiceAccount_destroyRevokesCredentials (V-A10, SoW G3, K7): destroy disables and deletes the
// account, and its credentials then fail. The pair is held in memory only.
func TestAccPortServiceAccount_destroyRevokesCredentials(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()
	c := portacctest.NewPortClient()

	// The account is created out of band because no test can obtain a resource-created pair (it is discarded, or
	// written to write-only secrets). The credentials stay in these two local variables.
	raw, err := c.Do(context.Background(), http.MethodPost, "/v1/blueprints/_user/entities?upsert=false", map[string]any{
		"identifier": identifier,
		"properties": map[string]any{"port_type": portclient.ServiceAccountPortType, "status": "Active"},
	})
	if err != nil {
		t.Fatalf("creating the probe service account: %v", err)
	}
	f.add(func() { testAccServiceAccountDelete(identifier) })
	var created struct {
		AdditionalData struct {
			Credentials struct {
				ClientID     string `json:"clientId"`
				ClientSecret string `json:"clientSecret"`
			} `json:"credentials"`
		} `json:"additionalData"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.AdditionalData.Credentials.ClientID == "" || created.AdditionalData.Credentials.ClientSecret == "" {
		t.Fatal("the create response held no credentials")
	}
	clientID, clientSecret := created.AdditionalData.Credentials.ClientID, created.AdditionalData.Credentials.ClientSecret
	created.AdditionalData.Credentials.ClientID, created.AdditionalData.Credentials.ClientSecret = "", ""
	baseURL := os.Getenv("PORT_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.port.io"
	}

	// Positive control, before Terraform touches the account: its credentials work. A failure here fails the test.
	// Port accepts a new pair for token requests a moment after it returns it, so the control waits for that
	// first success; the negative check after destroy is meaningful only because the pair did work once.
	account := portclient.NewClient(baseURL, clientID, clientSecret, "")
	testAccServiceAccountWait(t, "positive control: the new credentials read their own account", func() error {
		_, err := account.GetServiceAccount(context.Background(), identifier)
		return err
	})

	config := testAccServiceAccountConfig(identifier)
	afterDestroy := func() error {
		if _, err := portacctest.NewPortClient().GetServiceAccount(context.Background(), identifier); !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("the service account %q must be gone after destroy, got %w", identifier, err)
		}
		// G3 evidence, not gating: does a token obtained before destroy still work?
		_, oldTokenErr := account.GetServiceAccount(context.Background(), identifier)
		t.Logf("a token obtained before destroy still works after destroy: %v", oldTokenErr == nil)
		// A fresh token request with the account's credentials must be refused.
		fresh := portclient.NewClient(baseURL, clientID, clientSecret, "")
		if _, err := fresh.GetServiceAccount(context.Background(), identifier); err == nil {
			return fmt.Errorf("the credentials of the destroyed service account %q still obtain a working token", identifier)
		}
		return nil
	}

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config:          config,
			ResourceName:    serviceAccountAccResource,
			ImportState:     true,
			ImportStateKind: resource.ImportBlockWithID,
			ImportStateId:   identifier,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
			},
		},
		{
			Config:             config,
			ResourceName:       serviceAccountAccResource,
			ImportState:        true,
			ImportStateKind:    resource.ImportCommandWithID,
			ImportStateId:      identifier,
			ImportStatePersist: true,
		},
		{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
	}, afterDestroy)
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.Test(t, tc)
}

// TestAccPortServiceAccount_credentialsHandoff (V-A11): the full H1 lifecycle. Apply succeeds only when the
// provider's own token check passed with the pair it handed off, so the test needs no credential value.
func TestAccPortServiceAccount_credentialsHandoff(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()
	first := "tf_probe_sa_" + testAccServiceAccountRandom()
	second := "tf_probe_sa_" + testAccServiceAccountRandom()
	names := func(base string) []string {
		id, secret := portclient.ServiceAccountHandoffSecretNames(base)
		return []string{id, secret}
	}
	var all []string
	all = append(all, names(first)...)
	all = append(all, names(second)...)
	f.add(func() { testAccServiceAccountDelete(identifier) })
	f.add(func() {
		for _, n := range all {
			_ = portacctest.NewPortClient().DeleteServiceAccountHandoffSecret(context.Background(), n)
		}
	})
	logPath := t.TempDir() + "/terraform.log"
	t.Setenv("TF_LOG", "TRACE")
	t.Setenv("TF_ACC_LOG_PATH", logPath)

	secretsExist := func(base string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			for _, n := range names(base) {
				s, err := portacctest.NewPortClient().GetServiceAccountHandoffSecret(context.Background(), n)
				if err != nil {
					return fmt.Errorf("organization secret %q must exist: %w", n, err)
				}
				if s.SecretName != n {
					return fmt.Errorf("organization secret %q has the name %q", n, s.SecretName)
				}
				if s.ValueReturned {
					return fmt.Errorf("Port returned a value for organization secret %q: values must be write-only", n)
				}
			}
			return nil
		}
	}
	secretsGone := func(base string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			for _, n := range names(base) {
				if err := testAccServiceAccountSecretMissing(n); err != nil {
					return err
				}
			}
			return nil
		}
	}

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config: testAccServiceAccountConfig(identifier, fmt.Sprintf("  credentials_secret_name = %q", first)),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("credentials_secret_name"), knownvalue.StringExact(first)),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("status"), knownvalue.StringExact("Active")),
				statecheck.ExpectIdentity(serviceAccountAccResource, map[string]knownvalue.Check{"identifier": knownvalue.StringExact(identifier)}),
			},
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrSet(serviceAccountAccResource, "client_id"),
				resource.TestCheckNoResourceAttr(serviceAccountAccResource, "client_secret"),
				resource.TestCheckNoResourceAttr(serviceAccountAccResource, "credentials"),
				secretsExist(first),
			),
		},
		{
			// A new name replaces the account: the old secrets are deleted by destroy, the new ones are written.
			Config: testAccServiceAccountConfig(identifier, fmt.Sprintf("  credentials_secret_name = %q", second)),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionDestroyBeforeCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeTestCheckFunc(secretsGone(first), secretsExist(second)),
		},
		{
			ResourceName:                         serviceAccountAccResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateIdFunc:                    testAccServiceAccountImportID(serviceAccountAccResource),
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
			// timeouts is configuration only; an import cannot know the secret name, and Port never returns
			// the client ID after creation.
			ImportStateVerifyIgnore: []string{"timeouts", "credentials_secret_name", "client_id"},
		},
	}, func() error {
		for _, base := range []string{first, second} {
			for _, n := range names(base) {
				if err := testAccServiceAccountSecretMissing(n); err != nil {
					return err
				}
			}
		}
		return nil
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.Test(t, tc)

	log, err := os.ReadFile(logPath)
	if err != nil || len(log) == 0 {
		t.Fatalf("the TRACE log %s must exist and not be empty: %v", logPath, err)
	}
	for _, key := range []string{"clientSecret", "secretValue", "accessToken", "additionalData"} {
		if strings.Contains(string(log), key) {
			t.Errorf("the TRACE log names the credential key %q", key)
		}
	}
}

// TestAccPortServiceAccount_handoffSecretExists (V-A12): an existing secret stops the apply before any account
// exists, and the secret is never overwritten.
func TestAccPortServiceAccount_handoffSecretExists(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()
	base := "tf_probe_sa_" + testAccServiceAccountRandom()
	idName, secretName := portclient.ServiceAccountHandoffSecretNames(base)
	c := portacctest.NewPortClient()

	// A placeholder, not a credential.
	if err := c.CreateServiceAccountHandoffSecret(context.Background(), secretName, "tf-probe-placeholder", "Terraform acceptance test placeholder"); err != nil {
		t.Fatalf("creating the placeholder secret %q: %v", secretName, err)
	}
	f.add(func() { _ = c.DeleteServiceAccountHandoffSecret(context.Background(), secretName) })
	f.add(func() { testAccServiceAccountDelete(identifier) })
	before, err := c.GetServiceAccountHandoffSecret(context.Background(), secretName)
	if err != nil {
		t.Fatalf("reading the placeholder secret %q: %v", secretName, err)
	}

	verify := func() error {
		if _, err := c.GetServiceAccount(context.Background(), identifier); !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("no service account may be created, got %w", err)
		}
		if err := testAccServiceAccountSecretMissing(idName); err != nil {
			return err
		}
		after, err := c.GetServiceAccountHandoffSecret(context.Background(), secretName)
		if err != nil {
			return fmt.Errorf("the placeholder secret %q must still exist: %w", secretName, err)
		}
		if after.UpdatedAt != before.UpdatedAt {
			return fmt.Errorf("the placeholder secret %q was overwritten", secretName)
		}
		return nil
	}
	// plugin-testing skips CheckDestroy when the state is empty, so the check also runs before the cleanups.
	t.Cleanup(func() {
		if err := verify(); err != nil {
			t.Error(err)
		}
	})

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config:      testAccServiceAccountConfig(identifier, fmt.Sprintf("  credentials_secret_name = %q", base)),
			ExpectError: regexp.MustCompile(`(?s)` + regexp.QuoteMeta(secretName) + `.*already\s+exists`),
		},
	}, verify)
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.Test(t, tc)
}

// TestAccPortServiceAccount_moderatorWithoutBlueprint (V-A13, ticket T1, SoW A18): Port refuses a Moderator
// without a moderated blueprint with a 422, the provider shows Port's message unchanged, and a refused create
// or update leaves nothing behind. The test passes by asserting that failure.
func TestAccPortServiceAccount_moderatorWithoutBlueprint(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	c := portacctest.NewPortClient()
	idA, idB, idC := testAccServiceAccountIdentifier(), testAccServiceAccountIdentifier(), testAccServiceAccountIdentifier()
	for _, id := range []string{idA, idB, idC} {
		f.add(func() { testAccServiceAccountDelete(id) })
	}

	// Capture Port's own answers before any Terraform step, from direct client calls.
	moderatorBody := map[string]any{
		"identifier": idA,
		"properties": map[string]any{"port_type": portclient.ServiceAccountPortType, "status": "Active", "port_role": "Moderator"},
	}
	_, err := c.CreateServiceAccount(context.Background(), moderatorBody)
	if err == nil {
		testAccServiceAccountDelete(idA)
		t.Fatal("Port accepted a Moderator without a moderated blueprint: ticket T1 premise false, return to Plan")
	}
	var createErr *portclient.ServiceAccountError
	if !errors.As(err, &createErr) {
		t.Fatalf("creating a Moderator without a blueprint failed without an API error: %v", err)
	}
	if createErr.Status != http.StatusUnprocessableEntity {
		t.Fatalf("Port answered a Moderator without a blueprint with HTTP %d, want 422 (ticket T1): return to Plan", createErr.Status)
	}
	mc := createErr.Message

	testAccServiceAccountCreateEntity(t, f, idB, "", "Member")
	_, err = c.PatchServiceAccount(context.Background(), idB, map[string]any{"properties": map[string]any{"port_role": "Moderator"}})
	var patchErr *portclient.ServiceAccountError
	if !errors.As(err, &patchErr) || patchErr.Status != http.StatusUnprocessableEntity {
		t.Fatalf("updating a Member to Moderator without a blueprint must be answered with HTTP 422, got %v", err)
	}
	mu := patchErr.Message
	// Port's text, no credential: recorded for ledger T1.
	t.Logf("Port's 422 for a create: %q", mc)
	t.Logf("Port's 422 for an update: %q", mu)

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config:      testAccServiceAccountConfig(idC, "  port_role = \"Moderator\""),
			ExpectError: testAccServiceAccountMessagePattern(mc),
		},
		{
			// The refused create left nothing behind.
			PreConfig: func() {
				if _, err := c.GetServiceAccount(context.Background(), idC); !errors.Is(err, portclient.ErrNotFound) {
					t.Fatalf("the refused create must leave no service account %q, got %v", idC, err)
				}
			},
			Config: testAccServiceAccountConfig(idC, "  port_role = \"Member\""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
			},
		},
		{
			Config:      testAccServiceAccountConfig(idC, "  port_role = \"Moderator\""),
			ExpectError: testAccServiceAccountMessagePattern(mu),
		},
		{
			// The refused update changed nothing.
			Config: testAccServiceAccountConfig(idC, "  port_role = \"Member\""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: testAccServiceAccountEntityHas(idC, "Member"),
		},
	}, func() error {
		for _, id := range []string{idA, idB, idC} {
			testAccServiceAccountDelete(id)
			if _, err := c.GetServiceAccount(context.Background(), id); !errors.Is(err, portclient.ErrNotFound) {
				return fmt.Errorf("service account %q must be gone, got %w", id, err)
			}
		}
		return nil
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.Test(t, tc)
}

// TestAccPortServiceAccount_moderatorWithBlueprint (V-A14, ticket T1, SoW A19 and A20, G9): a Moderator that
// moderates a blueprint must be created, updated, left alone and destroyed. This test must succeed; a failure of
// the combined create is evidence for the G9 fallback selection, not a Remediate item.
func TestAccPortServiceAccount_moderatorWithBlueprint(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	team := testAccServiceAccountTeam(t, f)
	identifier := testAccServiceAccountIdentifier()
	blueprint := "tf_probe_sa_bp_" + testAccServiceAccountRandom()
	scorecard := knownvalue.StringExact("_scorecard")

	teamKept := func(*terraform.State) error {
		e, err := testAccServiceAccountEntityRaw(identifier)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(e["team"])
		if !strings.Contains(string(raw), team) {
			return fmt.Errorf("the team written outside Terraform was lost: %s", raw)
		}
		return nil
	}
	moderator := func(extra ...string) string {
		return testAccServiceAccountConfig(identifier, append([]string{"  port_role = \"Moderator\""}, extra...)...)
	}

	steps := []resource.TestStep{
		{
			Config: moderator("  moderated_blueprints = [\"_scorecard\"]"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("port_role"), knownvalue.StringExact("Moderator")),
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("moderated_blueprints"), knownvalue.SetExact([]knownvalue.Check{scorecard})),
			},
			Check: testAccServiceAccountEntityHas(identifier, "Moderator", "_scorecard"),
		},
		{
			// The blueprint set grows in the UI-neutral way: one PATCH, and a team written outside Terraform stays.
			PreConfig: func() {
				testAccServiceAccountCreateBlueprint(t, f, blueprint)
				testAccServiceAccountWriteTeam(t, identifier, team)
			},
			Config: moderator(fmt.Sprintf("  moderated_blueprints = [\"_scorecard\", %q]", blueprint)),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(serviceAccountAccResource, tfjsonpath.New("moderated_blueprints"), knownvalue.SetExact([]knownvalue.Check{scorecard, knownvalue.StringExact(blueprint)})),
			},
			Check: resource.ComposeTestCheckFunc(testAccServiceAccountEntityHas(identifier, "Moderator", "_scorecard", blueprint), teamKept),
		},
		{
			// moderated_blueprints is removed from the configuration: nothing is sent and Port keeps both.
			Config: moderator(),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionNoop)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeTestCheckFunc(testAccServiceAccountEntityHas(identifier, "Moderator", "_scorecard", blueprint), teamKept),
		},
		{
			ResourceName:                         serviceAccountAccResource,
			ImportState:                          true,
			ImportStateKind:                      resource.ImportCommandWithID,
			ImportStateIdFunc:                    testAccServiceAccountImportID(serviceAccountAccResource),
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "identifier",
			// timeouts is configuration only; Port never returns the client ID after creation.
			ImportStateVerifyIgnore: []string{"timeouts", "client_id"},
		},
	}
	// CheckDestroy proves that a Moderator is disabled and deleted like any account.
	tc := testAccServiceAccountCommonCase(f, steps)
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}

// TestAccPortServiceAccount_moderatorUpdate (V-A15, SoW A19, G9): a Member becomes a Moderator in one PATCH that
// carries the role and its blueprints.
func TestAccPortServiceAccount_moderatorUpdate(t *testing.T) {
	testAccServiceAccountPreCheck(t)
	f := newServiceAccountAccFixtures(t)
	identifier := testAccServiceAccountIdentifier()

	tc := testAccServiceAccountCommonCase(f, []resource.TestStep{
		{
			Config: testAccServiceAccountConfig(identifier, "  port_role = \"Member\""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionCreate)},
			},
		},
		{
			Config: testAccServiceAccountConfig(identifier, "  port_role = \"Moderator\"", "  moderated_blueprints = [\"_scorecard\"]"),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(serviceAccountAccResource, plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: testAccServiceAccountEntityHas(identifier, "Moderator", "_scorecard"),
		},
	})
	tc.PreCheck = func() { testAccServiceAccountPreCheck(t) }
	resource.ParallelTest(t, tc)
}
