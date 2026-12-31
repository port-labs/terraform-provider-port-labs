// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const entityAccAddress = "port_entity.test"

// entityAccFixture describes what a test needs in Port before its first step: a blueprint with the properties
// name (string), count (number), tags (array), meta (object) and flag (boolean) and the relations owner (single)
// and deps (many), both to the blueprint itself and not required; teams; and target entities.
type entityAccFixture struct {
	blueprint string
	teams     []string
	targets   []string
}

// entityAccTeamName returns a team name that is also the identifier of the team's entity in the _team blueprint.
// An entity names its teams by that identifier, which Port derives from the team name by replacing hyphens with
// underscores (the team tf-acc-team-1 is the entity tf_acc_team_1); Port rejects an entity whose team is not an
// existing _team identifier. A name of lowercase letters, digits and underscores is its own identifier.
func entityAccTeamName() string {
	return fmt.Sprintf("tf_acc_team_%d", acctest.RandInt())
}

// entityAccSetup creates the fixture and registers its removal with t.Cleanup. CheckDestroy removes it too, so an
// early failure never leaks it; both are idempotent. Called from the PreConfig of the first step, after
// plugin-testing's acceptance and version checks.
func entityAccSetup(t *testing.T, c *portclient.Client, f entityAccFixture) {
	t.Helper()
	ctx := context.Background()
	body := map[string]any{
		"identifier": f.blueprint,
		"title":      f.blueprint,
		// Port keeps the team of an entity only on a blueprint with direct ownership; without it the team is dropped.
		"ownership": map[string]any{"type": "Direct"},
		"schema": map[string]any{"properties": map[string]any{
			"name":  map[string]any{"type": "string", "title": "Name"},
			"count": map[string]any{"type": "number", "title": "Count"},
			"tags":  map[string]any{"type": "array", "title": "Tags", "items": map[string]any{"type": "string"}},
			"meta":  map[string]any{"type": "object", "title": "Meta"},
			"flag":  map[string]any{"type": "boolean", "title": "Flag"},
		}},
	}
	entityAccCall(t, c, "creating fixture blueprint "+f.blueprint, http.MethodPost, "/v1/blueprints", body)
	t.Cleanup(func() {
		if err := entityAccRemove(c, f.blueprint, f.teams...); err != nil {
			t.Errorf("removing fixture %q: %v", f.blueprint, err)
		}
	})
	blueprintPath := "/v1/blueprints/" + url.PathEscape(f.blueprint)
	entityAccWait(t, "blueprint "+f.blueprint, func() error {
		_, err := c.Do(ctx, http.MethodGet, blueprintPath, nil)
		return err
	})
	// The relations point at the blueprint itself, so they are added once the blueprint exists.
	body["relations"] = map[string]any{
		"owner": map[string]any{"title": "Owner", "target": f.blueprint, "required": false, "many": false},
		"deps":  map[string]any{"title": "Deps", "target": f.blueprint, "required": false, "many": true},
	}
	entityAccCall(t, c, "adding the relations to fixture blueprint "+f.blueprint, http.MethodPut, blueprintPath, body)
	entityAccWait(t, "relations of blueprint "+f.blueprint, func() error {
		raw, err := c.Do(ctx, http.MethodGet, blueprintPath, nil)
		if err != nil {
			return err
		}
		var read struct {
			Blueprint struct {
				Relations map[string]json.RawMessage `json:"relations"`
			} `json:"blueprint"`
		}
		if err := json.Unmarshal(raw, &read); err != nil {
			return err
		}
		if len(read.Blueprint.Relations) < 2 {
			return fmt.Errorf("the blueprint holds %d of 2 relations", len(read.Blueprint.Relations))
		}
		return nil
	})
	for _, team := range f.teams {
		entityAccCall(t, c, "creating fixture team "+team, http.MethodPost, "/v1/teams", map[string]any{"name": team})
		entityAccWait(t, "team "+team, func() error {
			_, err := c.Do(ctx, http.MethodGet, "/v1/teams/"+url.PathEscape(team), nil)
			return err
		})
		// A write that names the team is checked against the team's entity, which can appear after the team does.
		entityAccWait(t, "team entity "+team, func() error {
			_, err := c.GetEntity(ctx, "_team", team)
			return err
		})
	}
	for _, target := range f.targets {
		entityAccCreate(t, c, f.blueprint, target, map[string]any{"title": target})
	}
}

// entityAccCall sends one request that builds the fixture and repeats it for up to a minute while Port refuses it.
// Port serves a new blueprint or team from several services that catch up at different times, so a request that
// names an object created a moment ago can be refused once and accepted a second later. A repeat that finds the
// object already there (HTTP 409) means an earlier attempt took effect, so it counts as done. The test fails with
// the last answer of Port when the minute passes.
func entityAccCall(t *testing.T, c *portclient.Client, what, method, path string, body any) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for attempt := 1; ; attempt++ {
		_, err := c.Do(context.Background(), method, path, body)
		if err == nil || (attempt > 1 && errors.Is(err, portclient.ErrConflict)) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: Port refused it %d times in a minute: %v", what, attempt, err)
		}
		time.Sleep(time.Second)
	}
}

// entityAccWait polls until check succeeds, so a test never reads a fixture before Port serves it.
func entityAccWait(t *testing.T, what string, check func() error) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is not readable after a minute: %v", what, err)
		}
		time.Sleep(time.Second)
	}
}

// entityAccCreate creates an entity out of band, without upsert, and waits until it is readable.
func entityAccCreate(t *testing.T, c *portclient.Client, bp, id string, body map[string]any) {
	t.Helper()
	body["identifier"] = id
	if _, err := c.CreateEntity(context.Background(), bp, body, portclient.EntityWriteOptions{}); err != nil {
		t.Fatalf("creating fixture entity %s/%s: %v", bp, id, err)
	}
	entityAccWait(t, "entity "+bp+"/"+id, func() error {
		_, err := c.GetEntity(context.Background(), bp, id)
		return err
	})
}

// entityAccRemove clears the relations of every entity of the blueprint, deletes the entities, the blueprint and
// the teams. A missing object counts as removed.
func entityAccRemove(c *portclient.Client, bp string, teams ...string) error {
	ctx := context.Background()
	var errs []error
	entities, err := c.ListEntities(ctx, bp)
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		errs = append(errs, fmt.Errorf("listing entities: %w", err))
	}
	for _, entity := range entities {
		if entity == nil || len(entity.Relations) == 0 {
			continue
		}
		cleared := map[string]any{}
		for key := range entity.Relations {
			cleared[key] = nil
		}
		if _, err := c.PatchEntity(ctx, bp, entity.Identifier, map[string]any{"relations": cleared}, portclient.EntityWriteOptions{}); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			errs = append(errs, fmt.Errorf("clearing relations of %s: %w", entity.Identifier, err))
		}
	}
	for _, entity := range entities {
		if entity == nil {
			continue
		}
		if err := c.DeleteEntity(ctx, bp, entity.Identifier, ""); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			errs = append(errs, fmt.Errorf("deleting entity %s: %w", entity.Identifier, err))
		}
	}
	// Port finishes deleting entities after it answers, and refuses to delete a blueprint or a team that is still in
	// use, so both deletions are repeated until Port accepts them.
	if err := entityAccRetry(func() error {
		_, err := c.Do(ctx, http.MethodDelete, "/v1/blueprints/"+url.PathEscape(bp), nil)
		return err
	}); err != nil {
		errs = append(errs, fmt.Errorf("deleting blueprint: %w", err))
	}
	for _, team := range teams {
		if err := entityAccRetry(func() error {
			_, err := c.Do(ctx, http.MethodDelete, "/v1/teams/"+url.PathEscape(team), nil)
			return err
		}); err != nil {
			errs = append(errs, fmt.Errorf("deleting team %s: %w", team, err))
		}
		// Port can keep the team's entity after the team is gone (a team that entities still named). Removing it is
		// best effort: it leaves nothing behind when it works, and a refusal is not a failure of the test.
		_ = c.DeleteEntity(ctx, "_team", team, "")
	}
	return errors.Join(errs...)
}

// entityAccRetry repeats a deletion for up to two minutes. A missing object counts as deleted.
func entityAccRetry(deletion func() error) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		err := deletion()
		if err == nil || errors.Is(err, portclient.ErrNotFound) {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(2 * time.Second)
	}
}

// entityAccManagedGone fails when a port_entity of the state still exists in Port.
func entityAccManagedGone(c *portclient.Client, s *terraform.State) error {
	for address, rs := range s.RootModule().Resources {
		if rs.Type != "port_entity" || rs.Primary == nil || strings.HasPrefix(address, "data.") {
			continue
		}
		bp, id := rs.Primary.Attributes["blueprint"], rs.Primary.Attributes["identifier"]
		// Port finishes deleting an entity shortly after it answers the delete, so the entity is read until it is gone.
		deadline := time.Now().Add(time.Minute)
		for {
			_, err := c.GetEntity(context.Background(), bp, id)
			if errors.Is(err, portclient.ErrNotFound) {
				break
			}
			if err != nil {
				return fmt.Errorf("checking port_entity %s/%s: %w", bp, id, err)
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("port_entity %s/%s still exists after destroy", bp, id)
			}
			time.Sleep(time.Second)
		}
	}
	return nil
}

// entityAccDestroy is the CheckDestroy of tests that own a fixture: managed entities are gone, then the fixture is removed.
func entityAccDestroy(c *portclient.Client, bp string, teams ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		return errors.Join(entityAccManagedGone(c, s), entityAccRemove(c, bp, teams...))
	}
}

func entityAccConfig(bp, body string) string {
	return fmt.Sprintf(`provider "port" {}

resource "port_entity" "test" {
  blueprint = %q
%s
}
`, bp, body)
}

func entityAccIdentity(bp, id string) map[string]knownvalue.Check {
	return map[string]knownvalue.Check{
		"blueprint":  knownvalue.StringExact(bp),
		"identifier": knownvalue.StringExact(id),
	}
}

// entityAccJSON renders one JSON value of an entity the way the checks compare: compact, keys sorted, null when absent.
func entityAccJSON(values map[string]json.RawMessage, key string) string {
	raw, ok := values[key]
	if !ok {
		return "null"
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	out, _ := json.Marshal(v)
	return string(out)
}

// entityAccRelationSet renders the targets of one relation as a sorted JSON list; Port does not promise their order, and
// reports an unset relation as null or as an empty list, both rendered null.
func entityAccRelationSet(values map[string]json.RawMessage, key string) string {
	raw, ok := values[key]
	if !ok {
		return "null"
	}
	var targets []string
	if err := json.Unmarshal(raw, &targets); err != nil {
		return entityAccJSON(values, key)
	}
	if len(targets) == 0 {
		return "null"
	}
	sort.Strings(targets)
	out, _ := json.Marshal(targets)
	return string(out)
}

// entityAccCheckPort reads the entity from Port and runs check on it.
func entityAccCheckPort(c *portclient.Client, bp, id string, check func(e *portclient.Entity) error) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		entity, err := c.GetEntity(context.Background(), bp, id)
		if err != nil {
			return fmt.Errorf("reading %s/%s from Port: %w", bp, id, err)
		}
		return check(entity)
	}
}

func entityAccWant(what, got, want string) error {
	if got != want {
		return fmt.Errorf("%s in Port = %s, want %s", what, got, want)
	}
	return nil
}

func entityAccTitle(e *portclient.Entity) string {
	if e.Title == nil {
		return "<none>"
	}
	return *e.Title
}

// entityAccStateKeys returns the keys of the JSON object held by a state attribute.
func entityAccStateKeys(address, attribute string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[address]
		if !ok {
			return fmt.Errorf("%s not in state", address)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rs.Primary.Attributes[attribute]), &object); err != nil {
			return fmt.Errorf("%s.%s is not a JSON object: %w", address, attribute, err)
		}
		for key := range object {
			if key == "name" {
				return fmt.Errorf("%s.%s holds %q, a key Terraform never configured: %s", address, attribute, key, rs.Primary.Attributes[attribute])
			}
		}
		return nil
	}
}

// entityAccExpectImporting requires the planned change of the entity to be an import; with identity set it also
// requires the import to name the given blueprint and identifier.
type entityAccExpectImporting struct {
	blueprint, identifier string
}

func (e entityAccExpectImporting) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	for _, change := range req.Plan.ResourceChanges {
		if change.Address != entityAccAddress {
			continue
		}
		if change.Change == nil || change.Change.Importing == nil {
			resp.Error = fmt.Errorf("%s is not planned as an import", entityAccAddress)
			return
		}
		if e.blueprint == "" {
			return
		}
		identity, ok := change.Change.AfterIdentity.(map[string]any)
		if !ok || identity["blueprint"] != e.blueprint || identity["identifier"] != e.identifier {
			resp.Error = fmt.Errorf("planned identity = %v, want %s/%s", change.Change.AfterIdentity, e.blueprint, e.identifier)
		}
		return
	}
	resp.Error = fmt.Errorf("%s is missing from the import plan", entityAccAddress)
}

const entityAccBasicBody = `
  identifier = %q
  title      = "ACC basic"
  icon       = "Microservice"
  teams      = [%q]
  properties = jsonencode({
    name  = "basic"
    count = 3
    tags  = ["a", "b"]
    meta  = { owner = "acc" }
    flag  = true
  })
  relations = jsonencode({
    owner = %q
    deps  = [%q, %q]
  })`

func TestAccPortEntity_basic(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("basic")
	team := entityAccTeamName()
	fixture := entityAccFixture{blueprint: bp, teams: []string{team}, targets: []string{"t1", "t2"}}
	config := entityAccConfig(bp, fmt.Sprintf(entityAccBasicBody, id, team, "t1", "t1", "t2"))
	importID := bp + "," + id

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp, team),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(entityAccAddress, entityAccIdentity(bp, id)),
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("blueprint"), knownvalue.StringExact(bp)),
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("identifier"), knownvalue.StringExact(id)),
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("title"), knownvalue.StringExact("ACC basic")),
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("icon"), knownvalue.StringExact("Microservice")),
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("teams"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(team)})),
				},
				Check: entityAccCheckPort(c, bp, id, func(e *portclient.Entity) error {
					return errors.Join(
						entityAccWant("title", entityAccTitle(e), "ACC basic"),
						entityAccWant("properties.name", entityAccJSON(e.Properties, "name"), `"basic"`),
						entityAccWant("properties.count", entityAccJSON(e.Properties, "count"), "3"),
						entityAccWant("properties.tags", entityAccJSON(e.Properties, "tags"), `["a","b"]`),
						entityAccWant("properties.flag", entityAccJSON(e.Properties, "flag"), "true"),
						entityAccWant("relations.owner", entityAccJSON(e.Relations, "owner"), `"t1"`),
						entityAccWant("team", strings.Join(e.Team, ","), team),
					)
				}),
			},
			{
				ResourceName:                         entityAccAddress,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        importID,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				// Port never returns the write options, so an import cannot restore them.
				ImportStateVerifyIgnore: []string{"run_id", "create_missing_related_entities"},
			},
			{
				ResourceName:    entityAccAddress,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   importID,
				Config:          config,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionNoop),
					entityAccExpectImporting{blueprint: bp, identifier: id},
				}},
			},
			{
				ResourceName:    entityAccAddress,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				Config:          config,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionNoop),
					entityAccExpectImporting{blueprint: bp, identifier: id},
				}},
			},
		},
	})
}

func TestAccPortEntity_update(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("update")
	renamed := acctest.RandomWithPrefix("renamed")
	team1, team2 := entityAccTeamName(), entityAccTeamName()
	fixture := entityAccFixture{blueprint: bp, teams: []string{team1, team2}, targets: []string{"t1", "t2"}}

	step1 := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  title      = "before"
  icon       = "Microservice"
  teams      = [%q]
  properties = jsonencode({ name = "before", count = 1, tags = ["a"], flag = false })
  relations  = jsonencode({ owner = "t1" })`, id, team1))
	// Step 2 changes a title, an icon, the teams, three property values, one relation and adds a property and a
	// relation key; the key flag is removed.
	step2 := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  title      = "after"
  icon       = "Package"
  teams      = [%q]
  properties = jsonencode({ name = "after", count = 2, tags = ["a", "b"], meta = { k = "v" } })
  relations  = jsonencode({ owner = "t2", deps = ["t1", "t2"] })`, id, team2))
	// Step 3 removes title, icon and teams and sets an empty list.
	step3 := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  properties = jsonencode({ name = "after", count = 2, tags = [] })
  relations  = jsonencode({ owner = "t2" })`, id))
	step4 := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  properties = jsonencode({ name = "after", count = 2, tags = [] })
  relations  = jsonencode({ owner = "t2" })`, renamed))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp, team1, team2),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    step1,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: entityAccCheckPort(c, bp, id, func(e *portclient.Entity) error {
					return errors.Join(
						entityAccWant("title", entityAccTitle(e), "before"),
						entityAccWant("properties.flag", entityAccJSON(e.Properties, "flag"), "false"),
					)
				}),
			},
			{
				Config: step2,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(entityAccAddress, "title", "after"),
					resource.TestCheckResourceAttr(entityAccAddress, "icon", "Package"),
					entityAccCheckPort(c, bp, id, func(e *portclient.Entity) error {
						return errors.Join(
							entityAccWant("title", entityAccTitle(e), "after"),
							entityAccWant("icon", func() string {
								if e.Icon == nil {
									return "<none>"
								}
								return *e.Icon
							}(), "Package"),
							entityAccWant("team", strings.Join(e.Team, ","), team2),
							entityAccWant("properties.name", entityAccJSON(e.Properties, "name"), `"after"`),
							entityAccWant("properties.count", entityAccJSON(e.Properties, "count"), "2"),
							entityAccWant("properties.tags", entityAccJSON(e.Properties, "tags"), `["a","b"]`),
							entityAccWant("properties.meta", entityAccJSON(e.Properties, "meta"), `{"k":"v"}`),
							entityAccWant("properties.flag (removed key)", entityAccJSON(e.Properties, "flag"), "null"),
							entityAccWant("relations.owner", entityAccJSON(e.Relations, "owner"), `"t2"`),
							entityAccWant("relations.deps", entityAccRelationSet(e.Relations, "deps"), `["t1","t2"]`),
						)
					}),
				),
			},
			{
				Config: step3,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("title"), knownvalue.Null()),
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("icon"), knownvalue.Null()),
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("teams"), knownvalue.Null()),
				},
				Check: entityAccCheckPort(c, bp, id, func(e *portclient.Entity) error {
					title := entityAccTitle(e)
					if title != "<none>" && title != "" {
						return fmt.Errorf("G5: title in Port = %q, want it cleared", title)
					}
					if e.Icon != nil && *e.Icon != "" {
						return fmt.Errorf("G5: icon in Port = %q, want it cleared", *e.Icon)
					}
					if len(e.Team) != 0 {
						return fmt.Errorf("G5: teams in Port = %v, want none", e.Team)
					}
					return errors.Join(
						entityAccWant("G7 properties.tags", entityAccJSON(e.Properties, "tags"), "[]"),
						entityAccWant("deps (removed key)", entityAccRelationSet(e.Relations, "deps"), "null"),
					)
				}),
			},
			{
				Config: step4,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionReplace)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(entityAccAddress, entityAccIdentity(bp, renamed)),
				},
				Check: func(*terraform.State) error {
					// G2: the replacement deleted the old identifier.
					_, err := c.GetEntity(context.Background(), bp, id)
					if err == nil {
						return fmt.Errorf("old identifier %s is still readable after the replacement", id)
					}
					if !errors.Is(err, portclient.ErrNotFound) {
						return fmt.Errorf("reading old identifier %s after the replacement: %w", id, err)
					}
					return nil
				},
			},
		},
	})
}

func TestAccPortEntity_disappears(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("disappears")
	fixture := entityAccFixture{blueprint: bp}
	config := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  title      = "ACC disappears"`, id))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
			},
			{
				PreConfig: func() {
					if err := c.DeleteEntity(context.Background(), bp, id, ""); err != nil {
						t.Fatalf("deleting entity %s/%s out of band: %v", bp, id, err)
					}
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
				Check: entityAccCheckPort(c, bp, id, func(e *portclient.Entity) error {
					return entityAccWant("title", entityAccTitle(e), "ACC disappears")
				}),
			},
		},
	})
}

func TestAccPortEntity_minimal(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	fixture := entityAccFixture{blueprint: bp}
	config := entityAccConfig(bp, "")
	var generated string
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(entityAccAddress, "identifier"),
					resource.TestCheckNoResourceAttr(entityAccAddress, "title"),
					resource.TestCheckNoResourceAttr(entityAccAddress, "teams.#"),
					func(s *terraform.State) error {
						generated = s.RootModule().Resources[entityAccAddress].Primary.Attributes["identifier"]
						return nil
					},
				),
			},
			{
				ResourceName:    entityAccAddress,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				Config:          config,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					entityAccExpectImporting{},
				}},
			},
			{
				ResourceName:                         entityAccAddress,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateIdFunc:                    func(_ *terraform.State) (string, error) { return bp + "," + generated, nil },
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
		},
	})
}

func TestAccPortEntity_foreignKeysPreserved(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("foreign")
	fixture := entityAccFixture{blueprint: bp}
	before := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  properties = jsonencode({ count = 1, tags = ["a"] })`, id))
	after := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  properties = jsonencode({ count = 2, tags = ["a"] })`, id))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    before,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
			},
			{
				// Another writer sets a property and the title that this configuration never mentions.
				PreConfig: func() {
					body := map[string]any{"title": "foreign title", "properties": map[string]any{"name": "foreign"}}
					if _, err := c.PatchEntity(context.Background(), bp, id, body, portclient.EntityWriteOptions{}); err != nil {
						t.Fatalf("writing foreign keys out of band: %v", err)
					}
				},
				Config: after,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionUpdate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					entityAccStateKeys(entityAccAddress, "properties"),
					resource.TestCheckNoResourceAttr(entityAccAddress, "title"),
					entityAccCheckPort(c, bp, id, func(e *portclient.Entity) error {
						return errors.Join(
							entityAccWant("G3 foreign properties.name", entityAccJSON(e.Properties, "name"), `"foreign"`),
							entityAccWant("G6 foreign title", entityAccTitle(e), "foreign title"),
							entityAccWant("owned properties.count", entityAccJSON(e.Properties, "count"), "2"),
						)
					}),
				),
			},
		},
	})
}

func TestAccPortEntity_conflict(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("conflict")
	fixture := entityAccFixture{blueprint: bp}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					entityAccSetup(t, c, fixture)
					entityAccCreate(t, c, bp, id, map[string]any{"title": "created elsewhere"})
				},
				Config: entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  title      = "ACC conflict"`, id)),
				ExpectError: regexp.MustCompile(`(?s)already\s+exists.*terraform\s+import`),
			},
			{
				Config:           `provider "port" {}`,
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: entityAccCheckPort(c, bp, id, func(e *portclient.Entity) error {
					return entityAccWant("title of the entity created elsewhere", entityAccTitle(e), "created elsewhere")
				}),
			},
		},
	})
}

func TestAccPortEntity_destroy(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("managed")
	dependent := acctest.RandomWithPrefix("dependent")
	fixture := entityAccFixture{blueprint: bp}
	config := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  title      = "ACC destroy"`, id))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			// delete_dependents=false: the managed entity is gone and the entity relating to it is not.
			gone := entityAccManagedGone(c, s)
			_, err := c.GetEntity(context.Background(), bp, dependent)
			if err != nil {
				gone = errors.Join(gone, fmt.Errorf("dependent entity %s/%s was deleted with the managed one: %w", bp, dependent, err))
			}
			return errors.Join(gone, entityAccRemove(c, bp))
		},
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
			},
			{
				PreConfig: func() {
					entityAccCreate(t, c, bp, dependent, map[string]any{"title": "dependent", "relations": map[string]any{"owner": id}})
				},
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func TestAccPortEntity_importSpecialCharacters(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity") + ":special"
	id := "acc:" + acctest.RandomWithPrefix("a") + "/b"
	fixture := entityAccFixture{blueprint: bp}
	config := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  title      = "ACC special characters"`, id))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(entityAccAddress, entityAccIdentity(bp, id)),
				},
			},
			{
				ResourceName:                         entityAccAddress,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        bp + "," + id,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
			},
			{
				ResourceName:    entityAccAddress,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				Config:          config,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionNoop),
					entityAccExpectImporting{blueprint: bp, identifier: id},
				}},
			},
		},
	})
}

func TestAccPortEntity_propertyTypeMismatch(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("mismatch")
	fixture := entityAccFixture{blueprint: bp}
	config := entityAccConfig(bp, fmt.Sprintf(`
  identifier = %q
  properties = jsonencode({ count = "abc" })`, id))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps: []resource.TestStep{
			{
				// The plan succeeds: the blueprint schema is not fetched at plan time.
				PreConfig:          func() { entityAccSetup(t, c, fixture) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
			},
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)properties`),
			},
		},
	})
}

// entityAccInvalid is a configuration that plan-time validation must refuse with a message matching want.
func entityAccInvalid(blueprint, body, want string) resource.TestStep {
	return resource.TestStep{
		Config:      entityAccConfig(blueprint, body),
		PlanOnly:    true,
		ExpectError: regexp.MustCompile(want),
	}
}

func entityAccValidationSteps() []resource.TestStep {
	const bp = "tf-acc-entity-validation"
	const id = "  identifier = \"valid\"\n"
	return []resource.TestStep{
		entityAccInvalid("bad blueprint!", id, `(?s)Invalid\s+blueprint\s+identifier`),
		entityAccInvalid(strings.Repeat("a", 101), id, `(?s)at\s+most\s+100\s+characters`),
		entityAccInvalid("..", id, `(?s)must\s+not\s+be`),
		entityAccInvalid("_team", id, `(?s)managed\s+by\s+the\s+port_team`),
		entityAccInvalid("_scorecard", id, `(?s)managed\s+by\s+the\s+port_scorecard`),
		entityAccInvalid("_custom", id, `(?s)system\s+blueprint`),
		entityAccInvalid(bp, "  identifier = \"bad id\"\n", `(?s)Invalid\s+entity\s+identifier`),
		entityAccInvalid(bp, "  identifier = \""+strings.Repeat("a", 1001)+"\"\n", `(?s)at\s+most\s+1000\s+characters`),
		entityAccInvalid(bp, id+"  properties = \"{\"\n", `(?s)Invalid\s+JSON\s+String\s+Value`),
		entityAccInvalid(bp, id+"  properties = jsonencode([\"a\"])\n", `(?s)must\s+be\s+a\s+JSON\s+object`),
		entityAccInvalid(bp, id+"  properties = jsonencode({ a = null })\n", `(?s)is\s+null`),
		entityAccInvalid(bp, id+"  properties = jsonencode({ \"bad key\" = 1 })\n", `(?s)not\s+a\s+valid\s+property\s+identifier`),
		entityAccInvalid(bp, id+"  relations = jsonencode({ owner = null })\n", `(?s)is\s+null`),
		entityAccInvalid(bp, id+"  relations = jsonencode({ owner = { combinator = \"and\" } })\n", `(?s)query\s+objects`),
		entityAccInvalid(bp, id+"  relations = jsonencode({ owner = \"bad id\" })\n", `(?s)may\s+contain\s+only`),
		entityAccInvalid(bp, id+"  title = \"\"\n", `(?s)at\s+least\s+1`),
		entityAccInvalid(bp, id+"  icon = \"\"\n", `(?s)at\s+least\s+1`),
		entityAccInvalid(bp, id+"  teams = [\"\"]\n", `(?s)at\s+least\s+1`),
		entityAccInvalid(bp, id+"  run_id = \"\"\n", `(?s)at\s+least\s+1`),
	}
}

func TestAccPortEntity_validation(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps:                    entityAccValidationSteps(),
	})
}

// entityAccRunInProgress is the only run status for which Port accepts a write that carries the identifier of the
// run ("Tying entities to an action run is only possible when the run is IN_PROGRESS"). A run that finished is
// refused with "run_exhausted" (HTTP 400), and a run that waits for an approval is refused as well.
const entityAccRunInProgress = "IN_PROGRESS"

// entityAccInvocations are the invocation methods of the fixture action, in the order they are tried. Each one
// leaves the run open until somebody reports it: Port publishes a KAFKA run to the organisation's topic, and a
// WEBHOOK run with agent=true to the topic an agent reads; nothing reads either during the test, and nothing
// answers with an error (a webhook sent straight to a URL finishes the run as soon as the URL answers).
var entityAccInvocations = []struct {
	name   string
	method map[string]any
}{
	{"kafka", map[string]any{"type": "KAFKA"}},
	{"webhook-agent", map[string]any{
		"type":         "WEBHOOK",
		"url":          "https://example.com/tf-acc-webhook",
		"agent":        true,
		"synchronized": false,
		"method":       "POST",
	}},
}

// entityAccActionBody is a minimal self-service action of the blueprint with the given invocation method.
func entityAccActionBody(action, bp string, invocation map[string]any) map[string]any {
	return map[string]any{
		"identifier": action,
		"title":      action,
		"icon":       "Default",
		"trigger": map[string]any{
			"type":                "self-service",
			"operation":           "CREATE",
			"blueprintIdentifier": bp,
			"userInputs":          map[string]any{"properties": map[string]any{}, "required": []string{}, "order": []string{}},
		},
		"invocationMethod": invocation,
		"requiredApproval": false,
	}
}

// entityAccRunStatus reads the status of an action run.
func entityAccRunStatus(c *portclient.Client, run string) (string, error) {
	raw, err := c.Do(context.Background(), http.MethodGet, "/v1/actions/runs/"+url.PathEscape(run), nil)
	if err != nil {
		return "", fmt.Errorf("reading run %s: %w", run, err)
	}
	var response struct {
		Run struct {
			Status string `json:"status"`
		} `json:"run"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", fmt.Errorf("run %s is not readable: %w: %s", run, err, raw)
	}
	return response.Run.Status, nil
}

// entityAccRequireRunOpen fails the test as a fixture problem (not a provider error) when the run is no longer
// IN_PROGRESS, and names the status Port reports.
func entityAccRequireRunOpen(t *testing.T, c *portclient.Client, run string) {
	t.Helper()
	status, err := entityAccRunStatus(c, run)
	if err != nil {
		t.Fatalf("fixture run: %v", err)
	}
	if !strings.EqualFold(status, entityAccRunInProgress) {
		t.Fatalf("fixture problem, not a provider error: run %s is %s, Port accepts run_id only for an %s run", run, status, entityAccRunInProgress)
	}
}

// entityAccRunFixture creates a self-service action and one run of it, and returns the identifier of a run whose
// status is IN_PROGRESS and stays so while it is watched for a few seconds. It tries each invocation method in
// turn; when none leaves such a run the test fails naming the status each one produced.
func entityAccRunFixture(t *testing.T, c *portclient.Client, bp string) string {
	t.Helper()
	ctx := context.Background()
	var seen []string
	for _, invocation := range entityAccInvocations {
		action := acctest.RandomWithPrefix("tf-acc-entity-action")
		if _, err := c.Do(ctx, http.MethodPost, "/v1/actions", entityAccActionBody(action, bp, invocation.method)); err != nil {
			seen = append(seen, fmt.Sprintf("%s: the action was refused: %v", invocation.name, err))
			continue
		}
		t.Cleanup(func() {
			if _, err := c.Do(context.Background(), http.MethodDelete, "/v1/actions/"+url.PathEscape(action), nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
				t.Errorf("deleting fixture action %s: %v", action, err)
			}
		})
		var run string
		entityAccWait(t, "run of action "+action, func() error {
			raw, err := c.Do(ctx, http.MethodPost, "/v1/actions/"+url.PathEscape(action)+"/runs", map[string]any{"properties": map[string]any{}})
			if err != nil {
				return err
			}
			var response struct {
				Run struct {
					ID string `json:"id"`
				} `json:"run"`
			}
			if err := json.Unmarshal(raw, &response); err != nil || response.Run.ID == "" {
				return fmt.Errorf("run response has no run id: %s", raw)
			}
			run = response.Run.ID
			return nil
		})
		status := ""
		for i := 0; i < 6; i++ {
			var err error
			if status, err = entityAccRunStatus(c, run); err != nil {
				t.Fatalf("fixture run: %v", err)
			}
			if !strings.EqualFold(status, entityAccRunInProgress) {
				break
			}
			time.Sleep(time.Second)
		}
		if strings.EqualFold(status, entityAccRunInProgress) {
			return run
		}
		seen = append(seen, fmt.Sprintf("%s: run %s is %s", invocation.name, run, status))
	}
	t.Fatalf("no fixture run stayed %s (%s)", entityAccRunInProgress, strings.Join(seen, "; "))
	return ""
}

func TestAccPortEntity_providerOptions(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("options")
	missing := acctest.RandomWithPrefix("missing")
	fixture := entityAccFixture{blueprint: bp}
	// The run exists only after the fixture is created, so the variable is filled in by the first PreConfig.
	variables := config.Variables{}
	run := ""

	withMissing := entityAccConfig(bp, fmt.Sprintf(`
  identifier                      = %q
  create_missing_related_entities = true
  relations                       = jsonencode({ owner = %q })`, id, missing))
	withRun := entityAccConfig(bp, fmt.Sprintf(`
  identifier                      = %q
  title                           = "ACC run"
  create_missing_related_entities = true
  run_id                          = var.run_id
  relations                       = jsonencode({ owner = %q })`, id, missing)) + "\nvariable \"run_id\" {\n  type = string\n}\n"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					entityAccSetup(t, c, fixture)
					run = entityAccRunFixture(t, c, bp)
					variables["run_id"] = config.StringVariable(run)
				},
				Config: withMissing,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
				},
				// Port created the missing target (readable); CheckDestroy removes it with the fixture.
				Check: entityAccCheckPort(c, bp, missing, func(*portclient.Entity) error { return nil }),
			},
			{
				// G9: a write and the destroy that follows carry the run identifier.
				PreConfig:       func() { entityAccRequireRunOpen(t, c, run) },
				Config:          withRun,
				ConfigVariables: variables,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(entityAccAddress, tfjsonpath.New("create_missing_related_entities"), knownvalue.Bool(true)),
				},
			},
			{
				ResourceName:                         entityAccAddress,
				ImportState:                          true,
				ImportStateKind:                      resource.ImportCommandWithID,
				ImportStateId:                        bp + "," + id,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "identifier",
				ImportStateVerifyIgnore:              []string{"run_id", "create_missing_related_entities"},
				ConfigVariables:                      variables,
			},
		},
	})
}

func TestAccPortEntityDataSource_basic(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	id := acctest.RandomWithPrefix("datasource")
	team := entityAccTeamName()
	fixture := entityAccFixture{blueprint: bp, teams: []string{team}, targets: []string{"t1"}}
	resourceBlock := fmt.Sprintf(`provider "port" {}

resource "port_entity" "test" {
  blueprint  = %q
  identifier = %q
  title      = "ACC data source"
  icon       = "Microservice"
  teams      = [%q]
  properties = jsonencode({ name = "ds", count = 7, tags = ["x", "y"], meta = { k = "v" }, flag = true })
  relations  = jsonencode({ owner = "t1" })
}
`, bp, id, team)
	config := resourceBlock + `
data "port_entity" "test" {
  blueprint  = port_entity.test.blueprint
  identifier = port_entity.test.identifier
}

output "properties_equal" {
  value = jsondecode(data.port_entity.test.properties) == jsondecode(port_entity.test.properties)
}

# Port also reports the relations the entity does not use, as empty lists, so only the configured keys are compared.
output "relations_equal" {
  value = { for k, v in jsondecode(port_entity.test.relations) : k => jsondecode(data.port_entity.test.relations)[k] } == jsondecode(port_entity.test.relations)
}
`
	missing := resourceBlock + fmt.Sprintf(`
data "port_entity" "missing" {
  blueprint  = port_entity.test.blueprint
  identifier = %q
}
`, id+"-missing")
	const dataAddress = "data.port_entity.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp, team),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { entityAccSetup(t, c, fixture) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(entityAccAddress, plancheck.ResourceActionCreate)},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(dataAddress, tfjsonpath.New("title"), knownvalue.StringExact("ACC data source")),
					statecheck.ExpectKnownValue(dataAddress, tfjsonpath.New("icon"), knownvalue.StringExact("Microservice")),
					statecheck.ExpectKnownValue(dataAddress, tfjsonpath.New("teams"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(team)})),
					statecheck.ExpectKnownOutputValue("properties_equal", knownvalue.Bool(true)),
					statecheck.ExpectKnownOutputValue("relations_equal", knownvalue.Bool(true)),
				},
			},
			{
				Config:      missing,
				ExpectError: regexp.MustCompile(`(?is)not\s+found`),
			},
		},
	})
}

// entityAccQueryCheck requires a list result to hold exactly the given entities with their display names; with
// include it also requires the resource object of each.
type entityAccQueryCheck struct {
	blueprint string
	names     map[string]string // identifier -> display name
	titles    map[string]any    // identifier -> expected title in the resource object, nil when it has none
	include   bool
}

func (q entityAccQueryCheck) CheckQuery(_ context.Context, req querycheck.CheckQueryRequest, resp *querycheck.CheckQueryResponse) {
	if len(req.Query) != len(q.names) {
		resp.Error = fmt.Errorf("list returned %d results, want %d", len(req.Query), len(q.names))
		return
	}
	for _, item := range req.Query {
		id, _ := item.Identity["identifier"].(string)
		want, ok := q.names[id]
		if !ok {
			resp.Error = fmt.Errorf("unexpected list result %v", item.Identity)
			return
		}
		if item.Identity["blueprint"] != q.blueprint {
			resp.Error = fmt.Errorf("identity of %s = %v, want blueprint %s", id, item.Identity, q.blueprint)
			return
		}
		if item.DisplayName != want {
			resp.Error = fmt.Errorf("display name of %s = %q, want %q", id, item.DisplayName, want)
			return
		}
		if !q.include {
			if item.ResourceObject != nil {
				resp.Error = fmt.Errorf("resource object of %s present without include_resource: %v", id, item.ResourceObject)
			}
			continue
		}
		object := item.ResourceObject
		if object == nil || object["blueprint"] != q.blueprint || object["identifier"] != id || object["title"] != q.titles[id] {
			resp.Error = fmt.Errorf("resource object of %s = %v, want blueprint %s, identifier %s, title %v", id, object, q.blueprint, id, q.titles[id])
			return
		}
	}
}

func entityAccListSteps(t *testing.T, c *portclient.Client, bp string, include bool) []resource.TestStep {
	t.Helper()
	first, second, untitled := acctest.RandomWithPrefix("first"), acctest.RandomWithPrefix("second"), acctest.RandomWithPrefix("untitled")
	fixture := entityAccFixture{blueprint: bp}
	return []resource.TestStep{
		{
			PreConfig: func() {
				entityAccSetup(t, c, fixture)
				entityAccCreate(t, c, bp, first, map[string]any{"title": "First"})
				entityAccCreate(t, c, bp, second, map[string]any{"title": "Second"})
				entityAccCreate(t, c, bp, untitled, map[string]any{})
			},
			Config: `provider "port" {}`,
		},
		{
			Query: true,
			Config: fmt.Sprintf(`list "port_entity" "test" {
  provider         = port
  include_resource = %t

  config {
    blueprint = %q
  }
}
`, include, bp),
			QueryResultChecks: []querycheck.QueryResultCheck{entityAccQueryCheck{
				blueprint: bp,
				names:     map[string]string{first: "First", second: "Second", untitled: untitled},
				titles:    map[string]any{first: "First", second: "Second", untitled: nil},
				include:   include,
			}},
		},
	}
}

func TestAccPortEntity_List_basic(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps:                    entityAccListSteps(t, c, bp, false),
	})
}

func TestAccPortEntity_List_includeResource(t *testing.T) {
	c := portacctest.NewPortClient()
	bp := acctest.RandomWithPrefix("tf-acc-entity")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { entityAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		CheckDestroy:             entityAccDestroy(c, bp),
		Steps:                    entityAccListSteps(t, c, bp, true),
	})
}
