// SPDX-License-Identifier: MPL-2.0

package actions

import "testing"

// Port answers 404 to an automation whose source action does not exist (TF-45 acceptance, G1), so the action another
// fixture refers to has to be created before the fixtures that refer to it.
func TestActionProofReferencedFirst(t *testing.T) {
	all := actionFixtures()
	ordered := testAccActionReferencedFirst(all)
	if len(ordered) != len(all) {
		t.Fatalf("ordering changed the number of fixtures: %d -> %d", len(all), len(ordered))
	}
	position := map[string]int{}
	for i, fx := range ordered {
		position[fx.config["identifier"].(string)] = i
	}
	referencedAny := false
	for _, fx := range all {
		if !testAccActionReferenced(fx, all) {
			continue
		}
		referencedAny = true
		id := fx.config["identifier"].(string)
		for _, other := range all {
			if other.name == fx.name || !testAccActionReferencesBody(other.body, id) {
				continue
			}
			if position[id] >= position[other.config["identifier"].(string)] {
				t.Errorf("fixture %q is created after %q, which refers to it", fx.name, other.name)
			}
		}
	}
	if !referencedAny {
		t.Fatal("no fixture is referred to by another: the ordering proof needs the day-2 fixture the automations use")
	}
}

func testAccActionReferencesBody(body, identifier string) bool {
	quoted := "\"" + identifier + "\""
	for i := 0; i+len(quoted) <= len(body); i++ {
		if body[i:i+len(quoted)] == quoted {
			return true
		}
	}
	return false
}
