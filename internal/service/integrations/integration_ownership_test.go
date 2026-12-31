// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// testIntegrationPrivate is an in-memory private state.
type testIntegrationPrivate map[string][]byte

func (p testIntegrationPrivate) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return p[key], nil
}

func (p testIntegrationPrivate) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	p[key] = value
	return nil
}

func testIntegrationNormalized(text string) jsontypes.Normalized {
	if text == "" {
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(text)
}

func TestIntegrationOwnershipRecord(t *testing.T) {
	ctx := t.Context()
	record := func(cfg integrationResourceModel, spec, config string) *integrationOwnership {
		cfg.Spec, cfg.Config = testIntegrationNormalized(spec), testIntegrationNormalized(config)
		return integrationRecordFromConfig(cfg)
	}
	t.Run("round trip", func(t *testing.T) {
		cfg := integrationResourceModel{Title: types.StringValue("t"), PinnedVersion: types.StringValue("1"), Version: types.StringNull(), ChangelogDestination: types.ObjectUnknown(integrationChangelogDestinationAttrTypes)}
		want := record(cfg, `{"appSpec":{"b":1,"a":2},"integrationSpec":{"c":3}}`, `{"resources":[],"z":1}`)
		private := testIntegrationPrivate{}
		if diags := integrationWriteRecord(ctx, private, want); diags.HasError() {
			t.Fatal(diags)
		}
		got, diags := integrationReadRecord(ctx, private)
		if diags.HasError() {
			t.Fatal(diags)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		if !reflect.DeepEqual(want.Attrs, []string{"pinned_version", "title"}) {
			t.Fatalf("a null or unknown attribute is not owned: %v", want.Attrs)
		}
		if got.Spec == nil || got.Config == nil {
			t.Fatalf("a configured spec and config are owned: %+v", got)
		}
	})
	t.Run("a configured document is owned, also as {}", func(t *testing.T) {
		cfg := integrationResourceModel{}
		if got := record(cfg, `{"appSpec":{}}`, `{}`); got.Spec == nil || got.Config == nil {
			t.Fatalf("an empty document is owned: %+v", got)
		}
		raw, _ := json.Marshal(record(cfg, `{"appSpec":{}}`, `{}`))
		var again integrationOwnership
		if err := json.Unmarshal(raw, &again); err != nil || again.Spec == nil || again.Config == nil {
			t.Fatalf("presence survives the round trip: %s %v", raw, err)
		}
		raw, _ = json.Marshal(record(cfg, "", ""))
		if string(raw) != `{"v":1,"attrs":[]}` {
			t.Fatalf("an unconfigured spec and config are absent: %s", raw)
		}
		if got := record(integrationResourceModel{}, "", ""); got.Spec != nil || got.Config != nil {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("a record with key lists, written by an earlier build, reads as owned", func(t *testing.T) {
		got, diags := integrationReadRecord(ctx, testIntegrationPrivate{integrationOwnedKey: []byte(`{"v":1,"attrs":["title"],"spec":{"appSpec":["a"]},"config":[]}`)})
		if diags.HasError() || got == nil || got.Spec == nil || got.Config == nil || !got.ownsAttr("title") {
			t.Fatalf("%+v %v", got, diags)
		}
		got, diags = integrationReadRecord(ctx, testIntegrationPrivate{integrationOwnedKey: []byte(`{"v":1,"attrs":[]}`)})
		if diags.HasError() || got == nil || got.Spec != nil || got.Config != nil {
			t.Fatalf("%+v %v", got, diags)
		}
	})
	t.Run("corrupt and unknown versions are errors", func(t *testing.T) {
		for _, text := range []string{"{not json", `{"v":2,"attrs":[]}`, `{"attrs":[]}`} {
			_, diags := integrationReadRecord(ctx, testIntegrationPrivate{integrationOwnedKey: []byte(text)})
			if !diags.HasError() || !strings.Contains(diags[0].Detail(), "terraform state rm") {
				t.Fatalf("%s: %v", text, diags)
			}
		}
	})
	t.Run("an absent record is import mode", func(t *testing.T) {
		got, diags := integrationReadRecord(ctx, testIntegrationPrivate{})
		if diags.HasError() || got != nil {
			t.Fatalf("%v %v", got, diags)
		}
		if got.ownsAttr("title") {
			t.Fatal("a nil record owns nothing")
		}
	})
}

func TestIntegrationOwnershipRules(t *testing.T) {
	// P3 (V-U14): spec and config are owned whole; removing a whole document is refused, also an owned {}.
	str := types.StringValue
	owned := &integrationOwnership{V: 1, Attrs: []string{"changelog_destination", "pinned_version", "title", "version"}}
	sections, keys := map[string][]string{}, []string{}
	owned.Spec, owned.Config = &sections, &keys
	configured := integrationResourceModel{
		Spec: testIntegrationNormalized(`{"appSpec":{"a":1,"b":2},"integrationSpec":{"c":3}}`), Config: testIntegrationNormalized(`{"resources":[],"flag":true}`),
		Title: str("t"), Version: str("v"), PinnedVersion: str("p"),
		ChangelogDestination: integrationChangelogObject(integrationChangelogDestinationModel{Type: str("KAFKA"), URL: types.StringNull(), Agent: types.BoolNull()}),
	}
	t.Run("nothing removed", func(t *testing.T) {
		if got := integrationRemovals(owned, configured); len(got) != 0 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("a key removed inside a configured document is not a removal", func(t *testing.T) {
		cfg := configured
		cfg.Spec, cfg.Config = testIntegrationNormalized(`{"appSpec":{"a":1}}`), testIntegrationNormalized(`{"resources":[]}`)
		if got := integrationRemovals(owned, cfg); len(got) != 0 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("an owned config or spec removed is refused, also when it was {}", func(t *testing.T) {
		cfg := configured
		cfg.Spec, cfg.Config = testIntegrationNormalized(""), testIntegrationNormalized("")
		if got := integrationRemovals(owned, cfg); !reflect.DeepEqual(got, []string{"spec", "config"}) {
			t.Fatalf("%v", got)
		}
		// The P2 key-list check found no key to report for an owned {} and let the removal through.
		emptyOwned := &integrationOwnership{V: 1, Spec: &map[string][]string{}, Config: &[]string{}}
		if got := integrationRemovals(emptyOwned, integrationResourceModel{Spec: testIntegrationNormalized(""), Config: testIntegrationNormalized("")}); !reflect.DeepEqual(got, []string{"spec", "config"}) {
			t.Fatalf("%v", got)
		}
		cfg.Spec = testIntegrationNormalized(`{"appSpec":{}}`)
		if got := integrationRemovals(owned, cfg); !reflect.DeepEqual(got, []string{"config"}) {
			t.Fatalf("%v", got)
		}
	})
	t.Run("an owned changelog destination removed is refused", func(t *testing.T) {
		cfg := configured
		cfg.ChangelogDestination = types.ObjectNull(integrationChangelogDestinationAttrTypes)
		if got := integrationRemovals(owned, cfg); !reflect.DeepEqual(got, []string{"changelog_destination"}) {
			t.Fatalf("%v", got)
		}
	})
	t.Run("an unknown value is never judged", func(t *testing.T) {
		cfg := configured
		cfg.Spec, cfg.Config = jsontypes.NewNormalizedUnknown(), jsontypes.NewNormalizedUnknown()
		if got := integrationRemovals(owned, cfg); len(got) != 0 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("no record: nothing is refused", func(t *testing.T) {
		cfg := configured
		cfg.Spec, cfg.Config = testIntegrationNormalized(""), testIntegrationNormalized("")
		if got := integrationRemovals(nil, cfg); len(got) != 0 {
			t.Fatalf("%v", got)
		}
		if got := integrationRemovals(&integrationOwnership{V: 1}, cfg); len(got) != 0 {
			t.Fatalf("a record that owns no document refuses nothing: %v", got)
		}
		if got := integrationRemovedAttrs(nil, integrationResourceModel{}); len(got) != 0 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("owned title, pinned_version and version removed plan as unknown", func(t *testing.T) {
		got := integrationRemovedAttrs(owned, integrationResourceModel{Title: types.StringNull(), PinnedVersion: types.StringNull(), Version: types.StringNull()})
		if !reflect.DeepEqual(got, []string{"title", "pinned_version", "version"}) {
			t.Fatalf("%v", got)
		}
		if got := integrationRemovedAttrs(owned, configured); len(got) != 0 {
			t.Fatalf("%v", got)
		}
		if got := integrationRemovedAttrs(&integrationOwnership{V: 1}, integrationResourceModel{Title: types.StringNull(), PinnedVersion: types.StringNull(), Version: types.StringNull()}); len(got) != 0 {
			t.Fatalf("unowned attributes are never removed: %v", got)
		}
	})
}
