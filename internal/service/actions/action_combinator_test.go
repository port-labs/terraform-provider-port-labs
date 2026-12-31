// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// actionCombinatorCfg is an automation whose condition leaves the combinator to Port, or sets it.
func actionCombinatorCfg(combinator string) map[string]any {
	condition := map[string]any{"expressions": []any{".diff.after.status == \"ready\""}}
	if combinator != "" {
		condition["combinator"] = combinator
	}
	cfg := actionAutomationConfig(map[string]any{"type": "ENTITY_CREATED", "blueprint_identifier": "example-blueprint"})
	cfg["identifier"] = "example-combinator"
	cfg["trigger"].(map[string]any)["automation"].(map[string]any)["condition"] = condition
	return cfg
}

func actionCombinatorOf(v tftypes.Value) any {
	trigger, _ := actionGo(v).(map[string]any)
	automation, _ := trigger["automation"].(map[string]any)
	condition, _ := automation["condition"].(map[string]any)
	return condition["combinator"]
}

func actionSentCombinator(r actionRecord) (any, bool) {
	trigger, _ := r.Body["trigger"].(map[string]any)
	condition, _ := trigger["condition"].(map[string]any)
	v, ok := condition["combinator"]
	return v, ok
}

// actionWithoutCombinatorOnWrite makes the fake answer a POST or PUT without the combinator Port defaulted, while the
// stored action (what a GET returns) has it.
func actionWithoutCombinatorOnWrite(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		return false
	}
	// ServeHTTP has read the request body and recorded it.
	recorded := f.all()
	body := recorded[len(recorded)-1].Body
	if body == nil {
		return false
	}
	view := f.put(body)
	copied := map[string]any{}
	encoded, _ := json.Marshal(view)
	_ = json.Unmarshal(encoded, &copied)
	if trigger, ok := copied["trigger"].(map[string]any); ok {
		if condition, ok := trigger["condition"].(map[string]any); ok {
			if _, sent := actionSentCombinatorBody(body); !sent {
				delete(condition, "combinator")
			}
		}
	}
	actionWriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": copied})
	return true
}

func actionSentCombinatorBody(body map[string]any) (any, bool) {
	return actionSentCombinator(actionRecord{Body: body})
}

// TestActionCombinatorPlan is the regression of the TestAccPortAction_automation failure of TF-45: Port sets
// the combinator of an automation condition to "and" when it is not sent, and the write response may leave it out while
// the read returns it. Optional-only, that planned an update straight after apply.
func TestActionCombinatorPlan(t *testing.T) {
	t.Run("not configured: planned unknown, not sent, state takes Port's answer, nothing to change afterwards", func(t *testing.T) {
		fake := newActionFakePort()
		h := newActionHarness(t, fake)
		none := tftypes.NewValue(h.resource, nil)
		cfg := h.config(actionCombinatorCfg(""))
		plan := h.plan(none, cfg)
		actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
		actionExpectGo(t, "planned combinator", actionCombinatorOf(h.attrs(h.resource, plan.PlannedState)["trigger"]), actionUnknownValue{})

		created := h.planAndApply(none, cfg)
		for _, r := range fake.all() {
			if r.Method == http.MethodPost {
				if v, sent := actionSentCombinator(r); sent {
					t.Errorf("the POST sends the combinator %v, want it omitted", v)
				}
			}
		}
		actionExpectGo(t, "state combinator", actionCombinatorOf(created.state["trigger"]), "and")
		again := h.plan(created.stateRaw, cfg)
		actionNoErrors(t, "PlanResourceChange", again.Diagnostics)
		if planned := planValue(h, again.PlannedState); !planned.Equal(created.stateRaw) {
			t.Fatalf("planned state differs from the prior state although nothing changed:\nplanned %s\nprior   %s", planned, created.stateRaw)
		}
	})

	t.Run("the write response leaves it out and the read returns it: the action is read back, state holds Port's answer, plan stays empty", func(t *testing.T) {
		fake := newActionFakePort()
		fake.before = actionWithoutCombinatorOnWrite
		h := newActionHarness(t, fake)
		cfg := h.config(actionCombinatorCfg(""))
		created := h.planAndApply(tftypes.NewValue(h.resource, nil), cfg)
		if gets := fake.count(http.MethodGet); gets != 1 {
			t.Errorf("GET requests after the create = %d, want 1 (the read back)", gets)
		}
		actionExpectGo(t, "state combinator after the write", actionCombinatorOf(created.state["trigger"]), "and")

		read, attrs := h.read(created.stateRaw, created.private, created.identity)
		actionNoErrors(t, "ReadResource", read.Diagnostics)
		actionExpectGo(t, "refreshed combinator", actionCombinatorOf(attrs["trigger"]), "and")
		refreshed, err := read.NewState.Unmarshal(h.resource)
		if err != nil {
			t.Fatal(err)
		}
		plan := h.plan(refreshed, cfg)
		actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
		if planned := planValue(h, plan.PlannedState); !planned.Equal(refreshed) {
			t.Fatalf("planned state differs from the refreshed state:\nplanned %s\nrefreshed %s", planned, refreshed)
		}
	})

	t.Run("the write response leaves it out and the read back fails: the write answer is kept with a warning", func(t *testing.T) {
		fake := newActionFakePort()
		fake.before = func(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool {
			if r.Method == http.MethodGet {
				actionWriteError(w, http.StatusBadRequest, "bad_request", "read refused")
				return true
			}
			return actionWithoutCombinatorOnWrite(w, r, f)
		}
		h := newActionHarness(t, fake)
		none := tftypes.NewValue(h.resource, nil)
		cfg := h.config(actionCombinatorCfg(""))
		plan := h.plan(none, cfg)
		actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
		resp := h.apply(none, cfg, plan)
		actionNoErrors(t, "ApplyResourceChange", resp.Diagnostics)
		warned := false
		for _, d := range resp.Diagnostics {
			warned = warned || (d.Severity == tfprotov6.DiagnosticSeverityWarning && strings.Contains(d.Detail, "reading the action back failed"))
		}
		if !warned {
			t.Errorf("no warning that the read back failed: %s", actionDiagText(resp.Diagnostics))
		}
		state := h.attrs(h.resource, resp.NewState)
		actionExpectGo(t, "state combinator", actionCombinatorOf(state["trigger"]), nil)
	})

	t.Run("configured: planned and sent as written", func(t *testing.T) {
		fake := newActionFakePort()
		h := newActionHarness(t, fake)
		created := h.planAndApply(tftypes.NewValue(h.resource, nil), h.config(actionCombinatorCfg("or")))
		actionExpectGo(t, "state combinator", actionCombinatorOf(created.state["trigger"]), "or")
		for _, r := range fake.all() {
			if r.Method == http.MethodPost {
				if v, _ := actionSentCombinator(r); v != "or" {
					t.Errorf("the POST sends the combinator %v, want or", v)
				}
			}
		}
	})

	t.Run("removed while Port holds or: planned unknown, the update omits it and state returns to Port's default", func(t *testing.T) {
		fake := newActionFakePort()
		h := newActionHarness(t, fake)
		prior := h.create(actionCombinatorCfg("or"))
		next := h.config(actionCombinatorCfg(""))
		plan := h.plan(prior.stateRaw, next)
		actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
		actionExpectGo(t, "planned combinator", actionCombinatorOf(h.attrs(h.resource, plan.PlannedState)["trigger"]), actionUnknownValue{})

		applied := h.planAndApply(prior.stateRaw, next)
		puts := 0
		for _, r := range fake.all() {
			if r.Method == http.MethodPut {
				puts++
				if v, sent := actionSentCombinator(r); sent {
					t.Errorf("the PUT sends the combinator %v, want it omitted", v)
				}
			}
		}
		if puts != 1 {
			t.Fatalf("PUT requests = %d, want 1", puts)
		}
		actionExpectGo(t, "state combinator", actionCombinatorOf(applied.state["trigger"]), "and")
	})

	t.Run("removed while Port holds its default: nothing to change", func(t *testing.T) {
		h := newActionHarness(t, newActionFakePort())
		prior := h.create(actionCombinatorCfg("and"))
		plan := h.plan(prior.stateRaw, h.config(actionCombinatorCfg("")))
		actionNoErrors(t, "PlanResourceChange", plan.Diagnostics)
		if planned := planValue(h, plan.PlannedState); !planned.Equal(prior.stateRaw) {
			t.Fatalf("planned state differs from the prior state:\nplanned %s\nprior   %s", planned, prior.stateRaw)
		}
	})
}

// TestActionExpandSkipsUnknownComputed: a value the plan leaves for Port to fill in (an Optional+Computed attribute) is not
// sent and does not make the definition incomplete; an unknown value of a Required or Optional attribute still does.
func TestActionExpandSkipsUnknownComputed(t *testing.T) {
	t.Parallel()
	cfg := actionCombinatorCfg("")
	condition := cfg["trigger"].(map[string]any)["automation"].(map[string]any)["condition"].(map[string]any)
	condition["combinator"] = actionUnknownValue{}
	body, incomplete := expandAction(actionConfigValues(t, cfg))
	if incomplete {
		t.Fatal("an unknown combinator marked the body incomplete")
	}
	if _, sent := actionSentCombinatorBody(map[string]any{"trigger": body["trigger"]}); sent {
		t.Fatalf("an unknown combinator was sent: %v", body["trigger"])
	}

	condition["combinator"] = nil
	condition["expressions"] = actionUnknownValue{}
	if _, incomplete := expandAction(actionConfigValues(t, cfg)); !incomplete {
		t.Fatal("unknown expressions did not mark the body incomplete")
	}
}

// TestActionCombinatorSchema: the combinator is the one Optional+Computed attribute below the trigger, and
// the one automation condition attribute that is not Required.
func TestActionCombinatorSchema(t *testing.T) {
	t.Parallel()
	trigger := actionResourceSchema(context.Background()).Attributes["trigger"].(rschema.SingleNestedAttribute)
	automation := trigger.Attributes["automation"].(rschema.SingleNestedAttribute)
	condition := automation.Attributes["condition"].(rschema.SingleNestedAttribute)
	combinator := condition.Attributes["combinator"].(rschema.StringAttribute)
	if !combinator.Optional || !combinator.Computed || combinator.Required {
		t.Errorf("combinator Optional=%v Computed=%v Required=%v, want Optional and Computed", combinator.Optional, combinator.Computed, combinator.Required)
	}
	if len(combinator.PlanModifiers) != 0 || combinator.Default != nil {
		t.Errorf("combinator has plan modifiers or a default; plan D27 allows neither")
	}
	if expressions := condition.Attributes["expressions"].(rschema.ListAttribute); !expressions.Required || expressions.Computed {
		t.Errorf("expressions Required=%v Computed=%v, want Required only", expressions.Required, expressions.Computed)
	}
}
