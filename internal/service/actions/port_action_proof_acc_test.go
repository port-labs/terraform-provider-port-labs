// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// The proofs below close the gaps G1 to G4 of the plan against the live Port API through the action client. Each runs
// as one acceptance step whose Check does the raw calls, so plugin-testing's TF_ACC guard keeps them out of the unit run.
// They log what Port returned and assert what the provider relies on; they never log a secret value.

// testAccActionRawCall sends one request through the authenticated client and decodes the JSON envelope.
func testAccActionRawCall(method, path string, body any) (map[string]any, time.Duration, error) {
	start := time.Now()
	raw, err := portacctest.NewPortClient().Do(context.Background(), method, path, body)
	elapsed := time.Since(start)
	if err != nil {
		return nil, elapsed, err
	}
	if len(raw) == 0 {
		return nil, elapsed, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, elapsed, fmt.Errorf("the response of %s %s is not a JSON object: %w", method, path, err)
	}
	return doc, elapsed, nil
}

func testAccActionPath(identifier string) string {
	return "/v1/actions/" + url.PathEscape(identifier)
}

func testAccActionEnvelopeAction(envelope map[string]any) (map[string]any, error) {
	if ok, _ := envelope["ok"].(bool); !ok {
		return nil, fmt.Errorf("the envelope has no ok=true: keys %v", testAccActionKeys(envelope))
	}
	action, ok := envelope["action"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the envelope has no action object: keys %v", testAccActionKeys(envelope))
	}
	return action, nil
}

func testAccActionKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// testAccActionGetDocument reads an action and returns its document.
func testAccActionGetDocument(identifier string) (map[string]any, error) {
	envelope, _, err := testAccActionRawCall(http.MethodGet, testAccActionPath(identifier), nil)
	if err != nil {
		return nil, err
	}
	return testAccActionEnvelopeAction(envelope)
}

// testAccActionFlatten runs the production flatten over a raw action document.
func testAccActionFlatten(t testing.TB, action map[string]any) (map[string]any, error) {
	t.Helper()
	raw, err := json.Marshal(action)
	if err != nil {
		return nil, err
	}
	var decoded portclient.Action
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}
	values, err := flattenAction(&decoded, decoded.Identifier, nil)
	if err != nil {
		return nil, err
	}
	return actionValuesGo(t, values), nil
}

// testAccActionWithoutAudit drops the values that change on every write.
func testAccActionWithoutAudit(values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for k, v := range values {
		if k == "updated_at" || k == "updated_by" {
			continue
		}
		out[k] = v
	}
	return out
}

// testAccActionComparable prepares flattened values for the POST, PUT and GET comparisons. Port may leave the condition
// combinator it defaults to out of a write response and return it on a read (plan D27: it is Optional+Computed, so the
// state converges on refresh); when the request did not send it, it is not compared.
func testAccActionComparable(values map[string]any, sent map[string]any) map[string]any {
	trigger, _ := sent["trigger"].(map[string]any)
	if condition, _ := trigger["condition"].(map[string]any); condition != nil {
		if _, ok := condition["combinator"]; ok {
			return values
		}
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return values
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return values
	}
	node := any(out)
	for _, key := range []string{"trigger", "automation", "condition"} {
		m, _ := node.(map[string]any)
		node = m[key]
	}
	if condition, ok := node.(map[string]any); ok {
		delete(condition, "combinator")
	}
	return out
}

func testAccActionEmpty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

// testAccActionAdded collects the paths of non-empty values Port returned that the request did not hold.
func testAccActionAdded(sent, got any, path string, out *[]string) {
	switch g := got.(type) {
	case map[string]any:
		s, _ := sent.(map[string]any)
		for k, v := range g {
			sv, in := s[k]
			if !in {
				if !testAccActionEmpty(v) {
					*out = append(*out, path+"."+k)
				}
				continue
			}
			testAccActionAdded(sv, v, path+"."+k, out)
		}
	case []any:
		s, _ := sent.([]any)
		for i, v := range g {
			switch {
			case i < len(s):
				testAccActionAdded(s[i], v, fmt.Sprintf("%s[%d]", path, i), out)
			case !testAccActionEmpty(v):
				*out = append(*out, fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
}

func testAccActionJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func testAccActionWaitGone(identifier string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, _, err := testAccActionRawCall(http.MethodGet, testAccActionPath(identifier), nil)
		if errors.Is(err, portclient.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading deleted action %q: %w", identifier, err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("action %q is still readable 30s after DELETE", identifier)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func testAccActionRemoveAtEnd(t *testing.T, identifier string) {
	t.Helper()
	t.Cleanup(func() {
		if err := portacctest.NewPortClient().DeleteAction(context.Background(), identifier); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			t.Errorf("deleting action %q: %v", identifier, err)
		}
	})
}

// testAccActionProofBody rewrites a fixture's expected request body to the live blueprint and the generated identifiers.
func testAccActionProofBody(body, blueprint string, ids map[string]string) (map[string]any, error) {
	body = strings.ReplaceAll(body, "\"example-blueprint\"", fmt.Sprintf("%q", blueprint))
	for from, to := range ids {
		body = strings.ReplaceAll(body, fmt.Sprintf("%q", from), fmt.Sprintf("%q", to))
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// testAccActionAllowedAdditions are the values Port is known to set on its own at the top level of an action.
var testAccActionAllowedAdditions = []string{".id", ".createdAt", ".createdBy", ".updatedAt", ".updatedBy", ".publish", ".allowAnyoneToViewRuns", ".approvalNotification", ".audit",
	// Port sets the combinator of an automation condition to "and" when it is not sent (plan D27: Optional+Computed).
	".trigger.condition.combinator"}

func testAccActionAllowedAddition(path string) bool {
	for _, allowed := range testAccActionAllowedAdditions {
		if path == allowed || strings.HasPrefix(path, allowed+".") {
			return true
		}
	}
	return false
}

// testAccActionReferenced reports whether another fixture refers to the action of fx, as an automation that fires on
// its runs does.
func testAccActionReferenced(fx actionFixture, fixtures []actionFixture) bool {
	quoted := fmt.Sprintf("%q", fx.config["identifier"].(string))
	for _, other := range fixtures {
		if other.name != fx.name && strings.Contains(other.body, quoted) {
			return true
		}
	}
	return false
}

// testAccActionReferencedFirst orders the fixtures so that an action another fixture refers to is created before the
// fixtures that refer to it: Port answers 404 to an automation whose source action does not exist. The lifecycle keeps
// such an action until every fixture has run (testAccActionProofLifecycle deletes it then).
func testAccActionReferencedFirst(fixtures []actionFixture) []actionFixture {
	var first, rest []actionFixture
	for _, fx := range fixtures {
		if testAccActionReferenced(fx, fixtures) {
			first = append(first, fx)
		} else {
			rest = append(rest, fx)
		}
	}
	return append(first, rest...)
}

// testAccActionProofLifecycle is the G1 check: for every definition group, raw POST, GET, PUT and DELETE.
func testAccActionProofLifecycle(t *testing.T, blueprint string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		all := actionFixtures()
		fixtures := testAccActionReferencedFirst(all)
		ids := make(map[string]string, len(fixtures))
		for _, fx := range fixtures {
			ids[fx.config["identifier"].(string)] = testAccActionName("tf-acc-proof")
		}
		// Every fixture runs, so one log shows every difference Port makes, not only the first.
		var failures []error
		var kept []string
		for _, fx := range fixtures {
			keep := testAccActionReferenced(fx, all)
			if err := testAccActionProofOne(t, fx, blueprint, ids, keep); err != nil {
				failures = append(failures, err)
			}
			if keep {
				kept = append(kept, ids[fx.config["identifier"].(string)])
			}
		}
		// The actions the automations refer to are deleted once the automations are gone.
		for _, identifier := range kept {
			if err := testAccActionProofDelete(t, "referenced action", identifier); err != nil {
				failures = append(failures, err)
			}
		}
		return errors.Join(failures...)
	}
}

// testAccActionProofOne is the G1 check of one definition group.
// With keep, the action stays after the checks because another fixture refers to it; the caller deletes it.
func testAccActionProofOne(t *testing.T, fx actionFixture, blueprint string, ids map[string]string, keep bool) error {
	if strings.Contains(fx.name, "integration") {
		return nil // needs a real installation; covered by TestAccActionIntegration_optional
	}
	body, err := testAccActionProofBody(fx.body, blueprint, ids)
	if err != nil {
		return fmt.Errorf("%s: %w", fx.name, err)
	}
	identifier := body["identifier"].(string)
	testAccActionRemoveAtEnd(t, identifier)

	posted, postTook, err := testAccActionRawCall(http.MethodPost, "/v1/actions", body)
	if err != nil {
		return fmt.Errorf("%s: POST: %w", fx.name, err)
	}
	postedAction, err := testAccActionEnvelopeAction(posted)
	if err != nil {
		return fmt.Errorf("%s: POST: %w", fx.name, err)
	}
	got, getTook, err := testAccActionRawCall(http.MethodGet, testAccActionPath(identifier), nil)
	if err != nil {
		return fmt.Errorf("%s: GET right after POST: %w", fx.name, err)
	}
	gotAction, err := testAccActionEnvelopeAction(got)
	if err != nil {
		return fmt.Errorf("%s: GET: %w", fx.name, err)
	}
	var added []string
	testAccActionAdded(body, gotAction, "", &added)
	var unexpected []string
	for _, path := range added {
		if !testAccActionAllowedAddition(path) {
			unexpected = append(unexpected, path)
		}
	}
	sort.Strings(added)
	t.Logf("G1 %s: POST %v, GET %v; envelope keys %v; action keys %v; values Port added %v", fx.name, postTook, getTook,
		testAccActionKeys(posted), testAccActionKeys(postedAction), added)
	if len(unexpected) > 0 {
		return fmt.Errorf("%s: Port returned non-empty values that were not sent (an Optional-only attribute would show a diff): %v", fx.name, unexpected)
	}

	fromPost, err := testAccActionFlatten(t, postedAction)
	if err != nil {
		return fmt.Errorf("%s: flattening the POST response: %w", fx.name, err)
	}
	fromGet, err := testAccActionFlatten(t, gotAction)
	if err != nil {
		return fmt.Errorf("%s: flattening the GET response: %w", fx.name, err)
	}
	if !reflect.DeepEqual(testAccActionComparable(fromPost, body), testAccActionComparable(fromGet, body)) {
		return fmt.Errorf("%s: flatten(POST) differs from flatten(GET):\n%s\n%s", fx.name, testAccActionJSON(fromPost), testAccActionJSON(fromGet))
	}

	put, putTook, err := testAccActionRawCall(http.MethodPut, testAccActionPath(identifier), body)
	if err != nil {
		return fmt.Errorf("%s: PUT of the same definition: %w", fx.name, err)
	}
	putAction, err := testAccActionEnvelopeAction(put)
	if err != nil {
		return fmt.Errorf("%s: PUT: %w", fx.name, err)
	}
	afterPut, err := testAccActionFlatten(t, putAction)
	if err != nil {
		return fmt.Errorf("%s: flattening the PUT response: %w", fx.name, err)
	}
	if !reflect.DeepEqual(testAccActionComparable(testAccActionWithoutAudit(afterPut), body), testAccActionComparable(testAccActionWithoutAudit(fromGet), body)) {
		return fmt.Errorf("%s: PUT of an unchanged definition changed it:\n%s\n%s", fx.name, testAccActionJSON(afterPut), testAccActionJSON(fromGet))
	}

	if keep {
		t.Logf("G1 %s: PUT %v; kept until the actions that refer to it are deleted", fx.name, putTook)
		return nil
	}
	if err := testAccActionProofDelete(t, fx.name, identifier); err != nil {
		return err
	}
	t.Logf("G1 %s: PUT %v, deleted, then 404", fx.name, putTook)
	return nil
}

// testAccActionProofDelete deletes an action and waits until Port answers 404 for it.
func testAccActionProofDelete(t *testing.T, name, identifier string) error {
	_, delTook, err := testAccActionRawCall(http.MethodDelete, testAccActionPath(identifier), nil)
	if err != nil {
		return fmt.Errorf("%s: DELETE: %w", name, err)
	}
	if err := testAccActionWaitGone(identifier); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	t.Logf("G1 %s: DELETE %v, then 404", name, delTook)
	return nil
}

func TestAccPortAction_responseLifecycle(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccActionProviderOnly(),
				Check:  testAccActionProofLifecycle(t, blueprint),
			},
		},
	})
}

// testAccActionProofReplace is the G2 check: a PUT without the optional values removes exactly those values, and leaves
// the permissions alone.
func testAccActionProofReplace(t *testing.T, blueprint string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		ctx := context.Background()
		c := portacctest.NewPortClient()
		identifier := testAccActionName("tf-acc-proof")
		testAccActionRemoveAtEnd(t, identifier)
		full := map[string]any{
			"identifier":  identifier,
			"title":       "Proof action",
			"icon":        "Terraform",
			"description": "Created by the replace proof.",
			"trigger": map[string]any{
				"type": "self-service", "operation": "DAY-2", "blueprintIdentifier": blueprint,
				"userInputs": map[string]any{
					"properties": map[string]any{
						"name": map[string]any{"type": "string", "title": "Name"},
						"env":  map[string]any{"type": "string", "enum": []any{"dev", "prod"}},
					},
					"required": []any{"name"},
					"order":    []any{"env", "name"},
					"titles":   map[string]any{"name": map[string]any{"title": "Display name", "description": "The display name."}},
				},
			},
			"invocationMethod":     map[string]any{"type": "KAFKA", "payload": map[string]any{"run": "{{ .run.id }}"}},
			"requiredApproval":     map[string]any{"type": "ANY"},
			"approvalNotification": map[string]any{"type": "webhook", "url": "https://example.com/approvals", "format": "json"},
		}
		if _, _, err := testAccActionRawCall(http.MethodPost, "/v1/actions", full); err != nil {
			return fmt.Errorf("creating the action: %w", err)
		}
		if err := func() error {
			deadline := time.Now().Add(30 * time.Second)
			for {
				_, err := c.GetAction(ctx, identifier)
				if err == nil {
					return nil
				}
				if !errors.Is(err, portclient.ErrNotFound) || time.Now().After(deadline) {
					return err
				}
				time.Sleep(500 * time.Millisecond)
			}
		}(); err != nil {
			return fmt.Errorf("waiting for the action: %w", err)
		}

		members := []string{"Member", "Admin"}
		approvers := []string{"Admin"}
		if err := c.PatchActionPermissions(ctx, identifier, portclient.ActionPermissionsPatch{
			Execute: &portclient.ActionPermissionsSidePatch{Roles: &members},
			Approve: &portclient.ActionPermissionsSidePatch{Roles: &approvers},
		}); err != nil {
			return fmt.Errorf("setting permissions: %w", err)
		}
		permissionsBefore, err := c.GetActionPermissions(ctx, identifier)
		if err != nil {
			return fmt.Errorf("reading permissions: %w", err)
		}
		before, err := testAccActionGetDocument(identifier)
		if err != nil {
			return err
		}

		reduced := map[string]any{}
		for k, v := range full {
			switch k {
			case "title", "requiredApproval", "approvalNotification":
			default:
				reduced[k] = v
			}
		}
		trigger := map[string]any{}
		for k, v := range full["trigger"].(map[string]any) {
			trigger[k] = v
		}
		inputs := map[string]any{}
		for k, v := range full["trigger"].(map[string]any)["userInputs"].(map[string]any) {
			if k != "titles" {
				inputs[k] = v
			}
		}
		trigger["userInputs"] = inputs
		reduced["trigger"] = trigger
		if _, _, err := testAccActionRawCall(http.MethodPut, testAccActionPath(identifier), reduced); err != nil {
			return fmt.Errorf("PUT without title, approval and titles: %w", err)
		}
		after, err := testAccActionGetDocument(identifier)
		if err != nil {
			return err
		}
		t.Logf("G2: keys before %v, after %v", testAccActionKeys(before), testAccActionKeys(after))
		for _, key := range []string{"title", "requiredApproval", "approvalNotification"} {
			if v, present := after[key]; present && !testAccActionEmpty(v) {
				return fmt.Errorf("%s is still %s after a PUT without it", key, testAccActionJSON(v))
			}
		}
		if v, ok := after["trigger"].(map[string]any)["userInputs"].(map[string]any)["titles"]; ok && !testAccActionEmpty(v) {
			return fmt.Errorf("userInputs.titles is still %s after a PUT without it", testAccActionJSON(v))
		}

		expected := map[string]any{}
		for k, v := range before {
			switch k {
			case "title", "requiredApproval", "approvalNotification", "updatedAt", "updatedBy":
			default:
				expected[k] = v
			}
		}
		beforeInputs := expected["trigger"].(map[string]any)["userInputs"].(map[string]any)
		trimmed := map[string]any{}
		for k, v := range beforeInputs {
			if k != "titles" {
				trimmed[k] = v
			}
		}
		expectedTrigger := map[string]any{}
		for k, v := range expected["trigger"].(map[string]any) {
			expectedTrigger[k] = v
		}
		expectedTrigger["userInputs"] = trimmed
		expected["trigger"] = expectedTrigger

		actual := map[string]any{}
		for k, v := range after {
			switch k {
			case "title", "requiredApproval", "approvalNotification", "updatedAt", "updatedBy":
			default:
				actual[k] = v
			}
		}
		if actualInputs, ok := actual["trigger"].(map[string]any)["userInputs"].(map[string]any); ok {
			delete(actualInputs, "titles")
		}
		if !reflect.DeepEqual(expected, actual) {
			return fmt.Errorf("a PUT changed values it did not mean to:\nwant %s\ngot  %s", testAccActionJSON(expected), testAccActionJSON(actual))
		}

		permissionsAfter, err := c.GetActionPermissions(ctx, identifier)
		if err != nil {
			return fmt.Errorf("reading permissions after the PUT: %w", err)
		}
		if testAccActionJSON(permissionsBefore) != testAccActionJSON(permissionsAfter) {
			return fmt.Errorf("a PUT changed the permissions:\nbefore %s\nafter  %s", testAccActionJSON(permissionsBefore), testAccActionJSON(permissionsAfter))
		}

		missing := testAccActionName("tf-acc-proof-missing")
		reduced["identifier"] = missing
		_, _, err = testAccActionRawCall(http.MethodPut, testAccActionPath(missing), reduced)
		if !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("a PUT to a missing action should answer 404, got: %w", err)
		}
		t.Logf("G2: PUT to a missing action answers: %v", err)
		return nil
	}
}

func TestAccPortAction_replacePreservesDefinitionAndPermissions(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccActionProviderOnly(),
				Check:  testAccActionProofReplace(t, blueprint),
			},
		},
	})
}

// testAccActionProofList is the G3 check: the list returns what was created, each equal to its own read, with no
// continuation, for every filter and both versions.
func testAccActionProofList(t *testing.T, blueprint string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		ctx := context.Background()
		c := portacctest.NewPortClient()
		prefix := testAccActionName("tf-acc-proof")
		create := testAccActionBody(blueprint, prefix+"-create", "Create")
		day2 := testAccActionBody(blueprint, prefix+"-day2", "Day two")
		day2["trigger"].(map[string]any)["operation"] = "DAY-2"
		del := testAccActionBody(blueprint, prefix+"-delete", "")
		del["trigger"].(map[string]any)["operation"] = "DELETE"
		onEntity := map[string]any{
			"identifier": prefix + "-on-entity",
			"trigger": map[string]any{
				"type": "automation", "event": map[string]any{"type": "ENTITY_CREATED", "blueprintIdentifier": blueprint},
			},
			"invocationMethod": map[string]any{"type": "KAFKA"},
		}
		onRun := map[string]any{
			"identifier": prefix + "-on-run",
			"trigger": map[string]any{
				"type": "automation", "event": map[string]any{"type": "RUN_CREATED", "actionIdentifier": prefix + "-create"},
			},
			"invocationMethod": map[string]any{"type": "KAFKA"},
		}
		all := []map[string]any{create, day2, del, onEntity, onRun}
		ids := make([]string, 0, len(all))
		for _, body := range all {
			testAccActionCreateOutOfBand(t, body)
			ids = append(ids, body["identifier"].(string))
		}

		direct := make(map[string]map[string]any, len(ids))
		for _, id := range ids {
			doc, err := testAccActionGetDocument(id)
			if err != nil {
				return err
			}
			values, err := testAccActionFlatten(t, doc)
			if err != nil {
				return err
			}
			direct[id] = values
		}

		yes := true
		cases := []struct {
			name   string
			filter portclient.ActionListFilter
			want   []string
		}{
			{"no filter", portclient.ActionListFilter{}, ids},
			{"action identifiers", portclient.ActionListFilter{ActionIdentifiers: ids}, ids},
			{"blueprint identifiers", portclient.ActionListFilter{BlueprintIdentifiers: []string{blueprint}}, ids[:3]},
			{"operations", portclient.ActionListFilter{Operations: []string{"CREATE"}}, ids[:1]},
			{"published", portclient.ActionListFilter{Published: &yes, ActionIdentifiers: ids}, nil},
			{"trigger type self-service", portclient.ActionListFilter{TriggerType: "self-service", ActionIdentifiers: ids}, ids[:3]},
			{"trigger type automation", portclient.ActionListFilter{TriggerType: "automation", ActionIdentifiers: ids}, ids[3:]},
			{"trigger events", portclient.ActionListFilter{TriggerEvents: []string{"ENTITY_CREATED"}, ActionIdentifiers: ids}, ids[3:4]},
			{"trigger event action identifiers", portclient.ActionListFilter{TriggerEventActionIdentifiers: []string{ids[0]}}, ids[4:]},
		}
		for _, version := range []string{"", "v2"} {
			cases = append(cases, struct {
				name   string
				filter portclient.ActionListFilter
				want   []string
			}{"version " + version, portclient.ActionListFilter{Version: version, ActionIdentifiers: ids}, ids})
		}

		for _, tc := range cases {
			listed, err := c.ListActions(ctx, tc.filter)
			if err != nil {
				return fmt.Errorf("list with %s: %w", tc.name, err)
			}
			found := map[string]map[string]any{}
			for i := range listed {
				raw, _ := json.Marshal(listed[i])
				var doc map[string]any
				_ = json.Unmarshal(raw, &doc)
				values, err := testAccActionFlatten(t, doc)
				if err != nil {
					return fmt.Errorf("list with %s: flattening %q: %w", tc.name, listed[i].Identifier, err)
				}
				found[listed[i].Identifier] = values
			}
			t.Logf("G3: list with %s returned %d actions", tc.name, len(listed))
			for _, id := range tc.want {
				values, ok := found[id]
				if !ok {
					return fmt.Errorf("list with %s did not return the action %q it should match", tc.name, id)
				}
				if !reflect.DeepEqual(values, direct[id]) {
					return fmt.Errorf("list with %s returned %q differently from its own read:\n%s\n%s", tc.name, id, testAccActionJSON(values), testAccActionJSON(direct[id]))
				}
			}
		}
		return nil
	}
}

func TestAccPortAction_listCompleteness(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccActionProviderOnly(),
				Check:  testAccActionProofList(t, blueprint),
			},
		},
	})
}

// testAccActionProofWebhook is the G4 check: a webhook header and body come back as sent and survive an unchanged PUT.
// The sentinel is a random value; only its hash is logged.
func testAccActionProofWebhook(t *testing.T, blueprint string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		identifier := testAccActionName("tf-acc-proof")
		testAccActionRemoveAtEnd(t, identifier)
		sentinel := testAccActionName("sentinel")
		sum := sha256.Sum256([]byte(sentinel))
		body := testAccActionBody(blueprint, identifier, "")
		body["invocationMethod"] = map[string]any{
			"type": "WEBHOOK", "url": "https://example.com/hook", "method": "POST",
			"headers": map[string]any{"X-Tf-Acc": sentinel},
			"body":    map[string]any{"sentinel": sentinel},
		}
		wantMethod := body["invocationMethod"]
		if _, _, err := testAccActionRawCall(http.MethodPost, "/v1/actions", body); err != nil {
			return fmt.Errorf("creating the webhook action: %w", err)
		}
		held := func(step string) error {
			doc, err := testAccActionGetDocument(identifier)
			if err != nil {
				return fmt.Errorf("%s: %w", step, err)
			}
			got, _ := doc["invocationMethod"].(map[string]any)
			headers, _ := got["headers"].(map[string]any)
			hook, _ := got["body"].(map[string]any)
			if headers["X-Tf-Acc"] != sentinel || hook["sentinel"] != sentinel {
				return fmt.Errorf("%s: Port did not return the header and body it was sent (header returned: %t, body returned: %t); invocationMethod keys %v",
					step, headers["X-Tf-Acc"] == sentinel, hook["sentinel"] == sentinel, testAccActionKeys(got))
			}
			if !reflect.DeepEqual(wantMethod, any(got)) {
				var added []string
				testAccActionAdded(wantMethod, got, "", &added)
				t.Logf("G4 %s: values Port added to invocationMethod: %v", step, added)
			}
			return nil
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			err := held("after create")
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				return err
			}
			time.Sleep(500 * time.Millisecond)
		}
		if _, _, err := testAccActionRawCall(http.MethodPut, testAccActionPath(identifier), body); err != nil {
			return fmt.Errorf("PUT of the unchanged definition: %w", err)
		}
		if err := held("after an unchanged PUT"); err != nil {
			return err
		}
		t.Logf("G4: the header and body round-trip; sentinel sha256 %s", hex.EncodeToString(sum[:]))
		return nil
	}
}

func TestAccPortAction_webhookRoundTrip(t *testing.T) {
	blueprint := testAccActionName("tf-acc-action-bp")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccActionPreCheck(t)
			testAccActionCreateBlueprint(t, blueprint)
		},
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccActionProviderOnly(),
				Check:  testAccActionProofWebhook(t, blueprint),
			},
		},
	})
}
