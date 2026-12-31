// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// TestReviewSystemBlueprint_MinimalConfig probes the tombstone with the smallest 2.x configuration (identifier only),
// through the protocol server. It must validate, and the first operation must return the migration error, not a
// decode or null-handling error from an attribute the configuration left out.
func TestReviewSystemBlueprint_MinimalConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server := newSystemBlueprintServer(t)
	cfg := systemBlueprintDynamic(t, map[string]any{"identifier": "_user"})

	val, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: systemBlueprintTypeName, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if errs := systemBlueprintErrors(val.Diagnostics); len(errs) > 0 {
		t.Fatalf("a minimal 2.x config must validate, got %s: %s", errs[0].Summary, errs[0].Detail)
	}

	plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: systemBlueprintTypeName, ProposedNewState: cfg, Config: cfg, PriorState: systemBlueprintDynamic(t, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	if errs := systemBlueprintErrors(plan.Diagnostics); len(errs) > 0 {
		t.Fatalf("plan must succeed so the error appears at apply, got %s", errs[0].Summary)
	}

	apply, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: systemBlueprintTypeName, PriorState: systemBlueprintDynamic(t, nil), PlannedState: plan.PlannedState, Config: cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireTombstoneError(t, "Create from a minimal config", apply.Diagnostics)
}
