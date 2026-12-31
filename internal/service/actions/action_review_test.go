// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// actionNormalizedState renders every attribute of a state as Go values with JSON strings normalized.
func actionNormalizedState(attrs map[string]tftypes.Value) map[string]any {
	out := make(map[string]any, len(attrs))
	for name, v := range attrs {
		out[name] = actionNormalizeJSONStrings(actionGo(v))
	}
	return out
}

func (h *actionHarness) readState(applied actionApplied) map[string]tftypes.Value {
	h.t.Helper()
	resp, attrs := h.read(applied.stateRaw, applied.private, applied.identity)
	actionNoErrors(h.t, "ReadResource", resp.Diagnostics)
	return attrs
}

// TestReviewAction_CreateReadParity runs the real Create, Read and ImportState through the provider server against the
// fake Port API: what Create stores is what Read and an import read return.
func TestReviewAction_CreateReadParity(t *testing.T) {
	for _, fx := range actionFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			h := newActionHarness(t, newActionFakePort())
			applied := h.create(fx.config)
			created := actionNormalizedState(applied.state)

			read := actionNormalizedState(h.readState(applied))
			actionExpectGo(t, "Read after Create", read, created)

			// A second read changes nothing either.
			again, _ := h.read(applied.stateRaw, applied.private, applied.identity)
			actionNoErrors(t, "second ReadResource", again.Diagnostics)

			if fx.keepsEmpty {
				return // an empty list the user configured reads back as null from an import
			}
			imported, diags := h.importID(fx.config["identifier"].(string))
			actionNoErrors(t, "ImportResourceState", diags)
			importedRead, attrs := h.read(planValueOf(h, imported.State), imported.Private, imported.Identity)
			actionNoErrors(t, "ReadResource after import", importedRead.Diagnostics)
			actionExpectGo(t, "Read after Import", actionNormalizedState(attrs), created)
		})
	}
}

func planValueOf(h *actionHarness, dv *tfprotov6.DynamicValue) tftypes.Value {
	v, err := dv.Unmarshal(h.resource)
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

// TestReviewAction_EmptyServerValues: the fillers Port adds ({}, [], null) never reach state for an attribute that is
// not configured, and an empty value that is configured is kept as written.
func TestReviewAction_EmptyServerValues(t *testing.T) {
	unconfigured := func() map[string]any {
		cfg := actionWithInvocation("webhook", map[string]any{"url": "https://example.com/hook"})
		cfg["identifier"] = "example-empty-values"
		return cfg
	}
	fill := func(view map[string]any) {
		ui := view["trigger"].(map[string]any)["userInputs"].(map[string]any)
		ui["required"], ui["titles"], ui["order"], ui["steps"] = []any{}, map[string]any{}, []any{}, []any{}
		hook := view["invocationMethod"].(map[string]any)
		hook["headers"], hook["body"], hook["method"] = map[string]any{}, nil, ""
		view["title"], view["icon"], view["description"] = "", nil, ""
		view["requiredApproval"] = nil
	}

	t.Run("not configured stays null", func(t *testing.T) {
		fake := newActionFakePort()
		fake.decorate = fill
		h := newActionHarness(t, fake)
		applied := h.create(unconfigured())
		for _, name := range []string{"title", "icon", "description", "required_approval"} {
			if !applied.state[name].IsNull() {
				t.Errorf("%s = %v, want null for an empty or null server value", name, applied.state[name])
			}
		}
		ui := actionGo(applied.state["trigger"]).(map[string]any)["self_service"].(map[string]any)["user_inputs"].(map[string]any)
		for _, key := range []string{"required", "titles", "order", "steps"} {
			if ui[key] != nil {
				t.Errorf("user_inputs.%s = %#v, want null", key, ui[key])
			}
		}
		hook := actionGo(applied.state["invocation_method"]).(map[string]any)["webhook"].(map[string]any)
		for _, key := range []string{"headers", "body", "method"} {
			if hook[key] != nil {
				t.Errorf("webhook.%s = %#v, want null (never the string {} or null)", key, hook[key])
			}
		}
		// And a refresh does not turn them into a diff.
		actionExpectGo(t, "refresh", actionNormalizedState(h.readState(applied)), actionNormalizedState(applied.state))
	})

	t.Run("configured empty values are kept", func(t *testing.T) {
		for name, decorate := range map[string]func(map[string]any){
			"Port echoes them": func(map[string]any) {},
			"Port leaves them out": func(view map[string]any) {
				ui := view["trigger"].(map[string]any)["userInputs"].(map[string]any)
				delete(ui, "required")
				delete(ui, "titles")
				delete(ui, "order")
				delete(view["invocationMethod"].(map[string]any), "headers")
			},
		} {
			t.Run(name, func(t *testing.T) {
				fake := newActionFakePort()
				fake.decorate = decorate
				h := newActionHarness(t, fake)
				cfg := unconfigured()
				actionUserInputs(cfg)["required"] = "[]"
				actionUserInputs(cfg)["titles"] = map[string]any{}
				actionUserInputs(cfg)["order"] = []any{}
				cfg["invocation_method"].(map[string]any)["webhook"].(map[string]any)["headers"] = map[string]any{}
				applied := h.create(cfg) // the harness fails on any planned/applied difference
				ui := actionGo(applied.state["trigger"]).(map[string]any)["self_service"].(map[string]any)["user_inputs"].(map[string]any)
				if ui["required"] != "[]" {
					t.Errorf("required = %#v, want the configured []", ui["required"])
				}
				if m, ok := ui["titles"].(map[string]any); !ok || len(m) != 0 {
					t.Errorf("titles = %#v, want an empty map", ui["titles"])
				}
				if l, ok := ui["order"].([]any); !ok || len(l) != 0 {
					t.Errorf("order = %#v, want an empty list", ui["order"])
				}
				hook := actionGo(applied.state["invocation_method"]).(map[string]any)["webhook"].(map[string]any)
				if m, ok := hook["headers"].(map[string]any); !ok || len(m) != 0 {
					t.Errorf("headers = %#v, want an empty map", hook["headers"])
				}
				actionExpectGo(t, "refresh", actionNormalizedState(h.readState(applied)), actionNormalizedState(applied.state))
			})
		}
	})
}

// TestReviewAction_VolatileValues: the values Port changes on its own are planned unknown on an update, the creation
// audit fields are kept, and a value Port computes and the user did not configure is not promised.
func TestReviewAction_VolatileValues(t *testing.T) {
	fake := newActionFakePort()
	h := newActionHarness(t, fake)
	applied := h.create(actionMinimalConfig("example-volatile"))
	for _, name := range []string{"created_at", "created_by", "updated_at", "updated_by", "publish", "allow_anyone_to_view_runs", "approval_notification"} {
		if applied.state[name].IsNull() || !applied.state[name].IsKnown() {
			t.Errorf("%s = %v after create, want a known value from Port", name, applied.state[name])
		}
	}

	cfg := actionMinimalConfig("example-volatile")
	cfg["title"] = "Changed"
	plan := h.plan(applied.stateRaw, h.config(cfg))
	actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	planned := h.attrs(h.resource, plan.PlannedState)
	for _, name := range []string{"updated_at", "updated_by", "publish", "allow_anyone_to_view_runs"} {
		if planned[name].IsKnown() {
			t.Errorf("planned %s = %v, want unknown: Port may change it and the user did not configure it", name, planned[name])
		}
	}
	for _, name := range []string{"created_at", "created_by"} {
		if !planned[name].Equal(applied.state[name]) {
			t.Errorf("planned %s = %v, want the creation value %v kept", name, planned[name], applied.state[name])
		}
	}

	// A plan with no change plans no update and promises nothing new.
	same := h.plan(applied.stateRaw, h.config(actionMinimalConfig("example-volatile")))
	actionNoErrors(t, "PlanResourceChange without change", same.Diagnostics)
	samePlanned := h.attrs(h.resource, same.PlannedState)
	if !reflect.DeepEqual(actionGo(tftypes.NewValue(h.resource, samePlanned)), actionGo(applied.stateRaw)) {
		t.Errorf("a configuration that did not change plans a difference:\nplanned %v\nstate   %v", actionGo(tftypes.NewValue(h.resource, samePlanned)), actionGo(applied.stateRaw))
	}
}

// TestReviewAction_NotFound: Read of a missing action warns and removes it from state, keeping the identity; Delete of
// a missing action is not an error.
func TestReviewAction_NotFound(t *testing.T) {
	fake := newActionFakePort()
	h := newActionHarness(t, fake)
	applied := h.create(actionMinimalConfig("example-gone"))
	fake.mu.Lock()
	delete(fake.actions, "example-gone")
	fake.mu.Unlock()

	resp, attrs := h.read(applied.stateRaw, applied.private, applied.identity)
	if attrs != nil {
		t.Errorf("state after a read of a missing action = %v, want it removed", attrs)
	}
	if len(actionErrorDiags(resp.Diagnostics)) != 0 {
		t.Fatalf("Read of a missing action returned errors: %s", actionDiagText(resp.Diagnostics))
	}
	warned := false
	for _, d := range resp.Diagnostics {
		warned = warned || d.Severity == tfprotov6.DiagnosticSeverityWarning
	}
	if !warned {
		t.Error("Read of a missing action returned no warning")
	}
	if resp.NewIdentity == nil {
		t.Fatal("Read of a missing action returned no identity")
	}
	identityTypes, err := h.server.GetResourceIdentitySchemas(context.Background(), &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := resp.NewIdentity.IdentityData.Unmarshal(identityTypes.IdentitySchemas["port_action"].ValueType())
	if err != nil {
		t.Fatal(err)
	}
	if got := actionGo(identity).(map[string]any)["identifier"]; got != "example-gone" {
		t.Errorf("identity = %v, want identifier example-gone", got)
	}

	// Delete of an action that is gone.
	deleted, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_action",
		PriorState:     h.dynamic(h.resource, applied.stateRaw),
		PlannedState:   h.dynamic(h.resource, tftypes.NewValue(h.resource, nil)),
		Config:         h.dynamic(h.resource, tftypes.NewValue(h.resource, nil)),
		PlannedPrivate: applied.private,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted.Diagnostics) != 0 {
		t.Fatalf("Delete of a missing action returned diagnostics: %s", actionDiagText(deleted.Diagnostics))
	}
	if fake.count(http.MethodDelete) != 1 {
		t.Errorf("DELETE requests = %d, want 1", fake.count(http.MethodDelete))
	}
}

// TestReviewAction_WriteBody: POST has no upsert; the PUT carries the whole definition and omits what was removed; no
// GET precedes it; permissions are never touched.
func TestReviewAction_WriteBody(t *testing.T) {
	fake := newActionFakePort()
	h := newActionHarness(t, fake)
	fx := actionFixtures()[1]
	applied := h.create(fx.config)

	reqs := fake.all()
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].Path != "/v1/actions" || reqs[0].Query != "" {
		t.Fatalf("create requests = %+v, want one POST /v1/actions with no query (no upsert)", reqs)
	}
	got, _ := actionMarshalJSON(reqs[0].Body)
	actionJSONEqual(t, "POST body", reqs[0].Body, fx.body)
	_ = got

	// Remove every optional the user can remove; change the rest.
	next := actionMinimalConfig("example-day2")
	next["trigger"] = fx.config["trigger"]
	next["invocation_method"] = fx.config["invocation_method"]
	next["publish"] = true
	h.planAndApply(applied.stateRaw, h.config(next))

	all := fake.all()
	if len(all) != 2 || all[1].Method != http.MethodPut || all[1].Path != "/v1/actions/example-day2" {
		t.Fatalf("requests = %+v, want POST then one PUT /v1/actions/example-day2 (no GET before the PUT)", all)
	}
	put := all[1].Body
	for _, removed := range []string{"title", "icon", "description", "requiredApproval", "approvalNotification", "allowAnyoneToViewRuns"} {
		if _, ok := put[removed]; ok {
			t.Errorf("PUT body still has %q although it was removed from configuration", removed)
		}
	}
	for _, kept := range []string{"identifier", "trigger", "invocationMethod", "publish"} {
		if _, ok := put[kept]; !ok {
			t.Errorf("PUT body lacks %q: the whole definition is sent", kept)
		}
	}
	if put["publish"] != true {
		t.Errorf("publish = %v, want the configured true", put["publish"])
	}
	for _, r := range all {
		if strings.Contains(r.Path, "permissions") {
			t.Errorf("request %s %s touches permissions", r.Method, r.Path)
		}
	}
	stored := fake.get("example-day2")
	if _, ok := stored["title"]; ok {
		t.Error("Port still holds a title after the PUT without one")
	}
}

// TestReviewAction_MinimalConfig: the smallest valid configuration of every trigger and invocation variant validates,
// plans and applies, and the data source needs only its identifier.
func TestReviewAction_MinimalConfig(t *testing.T) {
	selfService := func(op string) map[string]any {
		return map[string]any{"self_service": map[string]any{"operation": op, "user_inputs": map[string]any{"properties": map[string]any{}}}}
	}
	automation := func(event map[string]any) map[string]any {
		return map[string]any{"automation": map[string]any{"event": event}}
	}
	kafka := map[string]any{"kafka": map[string]any{}}
	cases := map[string]map[string]any{
		"self-service CREATE":    {"trigger": selfService("CREATE"), "invocation_method": kafka},
		"self-service DAY-2":     {"trigger": selfService("DAY-2"), "invocation_method": kafka},
		"self-service DELETE":    {"trigger": selfService("DELETE"), "invocation_method": kafka},
		"ENTITY_CREATED":         {"trigger": automation(map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "b"}), "invocation_method": kafka},
		"ENTITY_UPDATED":         {"trigger": automation(map[string]any{"type": "ENTITY_UPDATED", "blueprint_identifier": "b"}), "invocation_method": kafka},
		"ENTITY_DELETED":         {"trigger": automation(map[string]any{"type": "ENTITY_DELETED", "blueprint_identifier": "b"}), "invocation_method": kafka},
		"ANY_ENTITY_CHANGE":      {"trigger": automation(map[string]any{"type": "ANY_ENTITY_CHANGE", "blueprint_identifier": "b"}), "invocation_method": kafka},
		"TIMER_PROPERTY_EXPIRED": {"trigger": automation(map[string]any{"type": "TIMER_PROPERTY_EXPIRED", "blueprint_identifier": "b", "property_identifier": "ttl"}), "invocation_method": kafka},
		"RUN_CREATED":            {"trigger": automation(map[string]any{"type": "RUN_CREATED", "action_identifier": "example-a"}), "invocation_method": kafka},
		"RUN_UPDATED":            {"trigger": automation(map[string]any{"type": "RUN_UPDATED", "action_identifier": "example-a"}), "invocation_method": kafka},
		"ANY_RUN_CHANGE":         {"trigger": automation(map[string]any{"type": "ANY_RUN_CHANGE", "action_identifier": "example-a"}), "invocation_method": kafka},
		"kafka":                  {"trigger": selfService("CREATE"), "invocation_method": kafka},
		"webhook":                {"trigger": selfService("CREATE"), "invocation_method": map[string]any{"webhook": map[string]any{"url": "https://example.com"}}},
		"github":                 {"trigger": selfService("CREATE"), "invocation_method": map[string]any{"github": map[string]any{"org": "o", "repo": "r", "workflow": "w"}}},
		"gitlab":                 {"trigger": selfService("CREATE"), "invocation_method": map[string]any{"gitlab": map[string]any{"project_name": "p", "group_name": "g"}}},
		"azure_devops":           {"trigger": selfService("CREATE"), "invocation_method": map[string]any{"azure_devops": map[string]any{"webhook": "w", "org": "o"}}},
		"upsert_entity":          {"trigger": selfService("CREATE"), "invocation_method": map[string]any{"upsert_entity": map[string]any{"blueprint_identifier": "b", "mapping": "{}"}}},
		"integration_action": {"trigger": selfService("CREATE"), "invocation_method": map[string]any{"integration_action": map[string]any{
			"installation_id": "i", "integration_action_type": "dispatch_workflow", "integration_action_execution_properties": "{}"}}},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			full := map[string]any{"identifier": "example-minimal"}
			for k, v := range cfg {
				full[k] = v
			}
			h := newActionHarness(t, newActionFakePort())
			config := h.config(full)
			actionNoErrors(t, "ValidateResourceConfig", h.validate(config))
			h.planAndApply(tftypes.NewValue(h.resource, nil), config) // plan, then Create decodes the plan
		})
	}

	t.Run("data source", func(t *testing.T) {
		fake := newActionFakePort()
		h := newActionHarness(t, fake)
		cfg := actionTF(h.dataSource, map[string]any{"identifier": "example-missing"})
		validate, err := h.server.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_action", Config: h.dynamic(h.dataSource, cfg)})
		if err != nil {
			t.Fatal(err)
		}
		actionNoErrors(t, "ValidateDataResourceConfig", validate.Diagnostics)
		read, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: "port_action", Config: h.dynamic(h.dataSource, cfg)})
		if err != nil {
			t.Fatal(err)
		}
		if len(actionErrorDiags(read.Diagnostics)) == 0 {
			t.Error("data source read of a missing action returned no error (C1: zero matches must error)")
		}
	})
}
