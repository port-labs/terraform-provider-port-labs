// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
)

// TestBlueprintRepro_RequiredRemovalIsUnsupported replays TestAccPortBlueprint_conflict step 3 and
// TestAccPortBlueprint_update step 3: the PATCH carried `"required": []`, Port answered 200 and kept
// `"required": ["name"]`, so the apply failed with `Provider produced inconsistent result after apply … .schema`.
// A required entry dropped from a property that stays configured cannot be removed by PATCH and fails at plan.
func TestBlueprintRepro_RequiredRemovalIsUnsupported(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{"name":{"type":"string"},"version":{"type":"string"}},"required":["name"]}`, nil)
	plan := blueprintTestModel(`{"properties":{"name":{"type":"string"}}}`, nil)
	owned := blueprintOwnership{SchemaProperties: map[string]bool{"name": true, "version": true}}

	steps, _ := expandBlueprintPatch(plan, state, owned, blueprintPatchContext{})
	if len(steps.Unsupported) != 1 || steps.Unsupported[0] != "schema.required.name" {
		t.Fatalf("unsupported = %v, want [schema.required.name]", steps.Unsupported)
	}
	if detail := blueprintUnsupportedDetail(steps.Unsupported[0]); !strings.Contains(detail, "required") || !strings.Contains(detail, "name") {
		t.Fatalf("detail = %q, want it to name the required entry", detail)
	}
}

// A required entry that goes away with its property is not a removal Port has to make on its own.
func TestBlueprintRepro_RequiredDroppedWithPropertyIsSupported(t *testing.T) {
	t.Parallel()
	state := blueprintTestModel(`{"properties":{"name":{"type":"string"},"version":{"type":"string"}},"required":["version"]}`, nil)
	plan := blueprintTestModel(`{"properties":{"name":{"type":"string"}}}`, nil)
	owned := blueprintOwnership{SchemaProperties: map[string]bool{"name": true, "version": true}}

	steps, _ := expandBlueprintPatch(plan, state, owned, blueprintPatchContext{})
	if len(steps.Unsupported) != 0 {
		t.Fatalf("unsupported = %v, want none: the property is removed with its required entry", steps.Unsupported)
	}
}

// TestBlueprintUnsupportedDetailNamesUnionLimits: an ownership that goes from Inherited to Direct, or a changelog
// destination that goes from WEBHOOK to KAFKA, cannot be made by Port's PATCH (nested null rejected, G1); the plan
// error must name the workable path (`-replace`) and not advise removing the whole key, which is impossible for a
// top-level document.
func TestBlueprintUnsupportedDetailNamesUnionLimits(t *testing.T) {
	t.Parallel()
	patch := func(field string, state, plan jsontypes.Normalized) []string {
		prev := blueprintTestModel(`{"properties":{}}`, nil)
		next := blueprintTestModel(`{"properties":{}}`, nil)
		if field == "ownership" {
			prev.Ownership, next.Ownership = state, plan
		} else {
			prev.ChangelogDestination, next.ChangelogDestination = state, plan
		}
		steps, _ := expandBlueprintPatch(next, prev, blueprintOwnership{}, blueprintPatchContext{})
		sort.Strings(steps.Unsupported)
		return steps.Unsupported
	}
	null := jsontypes.NewNormalizedNull()
	cases := []struct {
		name  string
		got   []string
		want  []string
		parts []string
	}{
		{"ownership removed from Inherited", patch("ownership", jsontypes.NewNormalizedValue(`{"type":"Inherited","path":"team"}`), null),
			[]string{"ownership.path"}, []string{"Inherited", "Direct", "-replace=port_blueprint"}},
		{"ownership Inherited to Direct", patch("ownership", jsontypes.NewNormalizedValue(`{"type":"Inherited","path":"team"}`), jsontypes.NewNormalizedValue(`{"type":"Direct"}`)),
			[]string{"ownership.path"}, []string{"Inherited", "Direct", "-replace=port_blueprint"}},
		{"changelog WEBHOOK to KAFKA", patch("changelog", jsontypes.NewNormalizedValue(`{"type":"WEBHOOK","url":"https://example.com/x","agent":true}`), jsontypes.NewNormalizedValue(`{"type":"KAFKA"}`)),
			[]string{"changelogDestination.agent", "changelogDestination.url"}, []string{"WEBHOOK", "KAFKA", "-replace=port_blueprint"}},
	}
	for _, tc := range cases {
		if strings.Join(tc.got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%s: unsupported = %v, want %v", tc.name, tc.got, tc.want)
		}
		for _, change := range tc.got {
			detail := blueprintUnsupportedDetail(change)
			for _, part := range tc.parts {
				if !strings.Contains(detail, part) {
					t.Errorf("%s: detail for %s = %q, want it to contain %q", tc.name, change, detail, part)
				}
			}
			if strings.Contains(detail, "remove the whole key") {
				t.Errorf("%s: detail for %s advises removing the whole key, which is impossible here: %q", tc.name, change, detail)
			}
		}
	}
	if detail := blueprintUnsupportedDetail("changelog_destination: Port cannot remove a changelog destination once it is set"); !strings.Contains(detail, "-replace=port_blueprint") {
		t.Errorf("changelog removal detail = %q, want the -replace path", detail)
	}
}
