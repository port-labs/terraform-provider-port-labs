// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func testIntegrationDoc(t *testing.T, text string) map[string]any {
	t.Helper()
	value, ok := integrationParseJSON(text)
	if !ok {
		t.Fatalf("not JSON: %s", text)
	}
	doc, _ := value.(map[string]any)
	return doc
}

func testIntegrationStr(s string) *string { return &s }

func TestIntegrationFlatten_CreateReadParity(t *testing.T) {
	// The object of a create response and the object of a GET for the same integration: keys in another order,
	// null, {} and [] values Port adds, and statusInfo present in one only.
	created := &portclient.Integration{
		InstallationID: "example-integration", InstallationAppType: testIntegrationStr("kafka"), InstallationType: testIntegrationStr("OnPrem"),
		Title: testIntegrationStr("Example"), Version: testIntegrationStr("1.0.0"),
		Spec:   testIntegrationDoc(t, `{"appSpec":{"b":2,"a":"1"}}`),
		Config: testIntegrationDoc(t, `{"resources":[{"kind":"k","extra":null}],"deleteDependentEntities":true}`),
	}
	read := &portclient.Integration{
		InstallationID: "example-integration", InstallationAppType: testIntegrationStr("kafka"), InstallationType: testIntegrationStr("OnPrem"),
		Title: testIntegrationStr("Example"), Version: testIntegrationStr("1.0.0"),
		Spec:   testIntegrationDoc(t, `{"integrationSpec":{},"appSpec":{"a":"1","b":2}}`),
		Config: testIntegrationDoc(t, `{"deleteDependentEntities":true,"resources":[{"kind":"k"}],"empty":{},"none":null,"list":[]}`),
	}
	// The prior value is the plan: the configuration the user wrote.
	prior := integrationResourceModel{
		Spec:   jsontypes.NewNormalizedValue(`{"appSpec":{"a":"1","b":2}}`),
		Config: jsontypes.NewNormalizedValue(`{"resources":[{"kind":"k"}],"deleteDependentEntities":true}`),
	}
	record := &integrationOwnership{V: 1, Attrs: []string{"title", "version"}}
	specKeys := map[string][]string{"appSpec": {"a", "b"}}
	configKeys := []string{"deleteDependentEntities", "resources"}
	record.Spec, record.Config = &specKeys, &configKeys
	for _, full := range []bool{false, true} {
		a := flattenIntegration(created, prior, record, full)
		b := flattenIntegration(read, prior, record, full)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("full=%v: create and read differ:\n%+v\n%+v", full, a, b)
		}
		for name, value := range map[string]types.String{"title": a.Title, "version": a.Version, "pinned_version": a.PinnedVersion, "status": a.Status} {
			if value.ValueString() == "null" {
				t.Fatalf("%s holds the string null", name)
			}
		}
		if !a.PinnedVersion.IsNull() || !a.Status.IsNull() || !a.CreatePortResourcesOrigin.IsNull() {
			t.Fatalf("an absent value is null: %+v", a)
		}
		if !a.ChangelogDestination.IsNull() {
			t.Fatalf("no changelog destination is null: %v", a.ChangelogDestination)
		}
	}
	t.Run("the encoding is the encoding of jsonencode", func(t *testing.T) {
		doc := map[string]any{"z": "<a&b>", "a": []any{json.Number("1.0"), json.Number("12345678901234567890")}}
		got := integrationDocValue(doc).ValueString()
		want := `{"a":[1.0,12345678901234567890],"z":"\u003ca\u0026b\u003e"}`
		if got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	})
	t.Run("an empty or absent document", func(t *testing.T) {
		for _, doc := range []map[string]any{nil, {}, {"x": nil, "y": map[string]any{}}} {
			flat := flattenIntegration(&portclient.Integration{InstallationID: "a", Spec: doc, Config: doc}, prior, nil, true)
			if flat.Spec.ValueString() != "{}" && !flat.Spec.IsNull() {
				t.Fatalf("spec for %v: %v", doc, flat.Spec)
			}
			if flat.Spec.ValueString() != flat.Config.ValueString() || flat.Spec.IsNull() != flat.Config.IsNull() {
				t.Fatalf("spec and config differ for %v", doc)
			}
		}
	})
	t.Run("an omitted installation_type keeps the prior value and is never unknown", func(t *testing.T) {
		flat := flattenIntegration(&portclient.Integration{InstallationID: "a"}, integrationResourceModel{
			InstallationAppType: types.StringValue("kafka"), InstallationType: types.StringUnknown(), CreatePortResourcesOrigin: types.StringUnknown(),
		}, nil, false)
		if flat.InstallationAppType.ValueString() != "kafka" || !flat.InstallationType.IsNull() || !flat.CreatePortResourcesOrigin.IsNull() {
			t.Fatalf("%+v", flat)
		}
	})
	t.Run("the data source keeps every key", func(t *testing.T) {
		ds := flattenIntegrationDataSource(read)
		if !reflect.DeepEqual(testIntegrationDoc(t, ds.Config.ValueString()), map[string]any{
			"deleteDependentEntities": true, "resources": []any{map[string]any{"kind": "k"}},
		}) {
			t.Fatalf("config: %s", ds.Config.ValueString())
		}
	})
}

func TestIntegrationProjection(t *testing.T) {
	// P3 (V-U11): a document the record owns is Port's whole document, including keys the configuration lacks.
	api := testIntegrationDoc(t, `{"appSpec":{"a":"1","b":"2","empty":{}},"integrationSpec":{"c":3}}`)
	owned := func() *integrationOwnership {
		sections, keys := map[string][]string{}, []string{}
		return &integrationOwnership{V: 1, Spec: &sections, Config: &keys}
	}
	null := jsontypes.NewNormalizedNull()
	t.Run("an owned spec is Port's whole document, with a key the configuration lacks", func(t *testing.T) {
		comparison := jsontypes.NewNormalizedValue(`{"appSpec":{"a":"1"}}`)
		got := integrationProjectSpec(api, comparison, owned(), false).ValueString()
		// A configured-keys projection would drop b and integrationSpec.
		if got != `{"appSpec":{"a":"1","b":"2"},"integrationSpec":{"c":3}}` {
			t.Fatal(got)
		}
	})
	t.Run("a document equal to the comparison keeps the comparison text byte for byte", func(t *testing.T) {
		for name, tc := range map[string]struct{ port, comparison string }{
			"reordered keys":    {`{"appSpec":{"a":"1","b":"2"}}`, `{ "appSpec": { "b": "2", "a": "1" } }`},
			"an explicit empty": {`{"appSpec":{"a":"1"}}`, `{"appSpec":{"a":"1","flag":[]}}`},
			"number spelling":   {`{"appSpec":{"n":1}}`, `{"appSpec":{"n":1.0}}`},
		} {
			comparison := jsontypes.NewNormalizedValue(tc.comparison)
			if got := integrationProjectSpec(testIntegrationDoc(t, tc.port), comparison, owned(), false); got.ValueString() != tc.comparison {
				t.Fatalf("%s: %s", name, got.ValueString())
			}
			if got := integrationProjectConfig(testIntegrationDoc(t, tc.port), comparison, owned(), false); got.ValueString() != tc.comparison {
				t.Fatalf("config %s: %s", name, got.ValueString())
			}
		}
	})
	t.Run("a document that differs from the comparison is Port's pruned document", func(t *testing.T) {
		comparison := jsontypes.NewNormalizedValue(`{"appSpec":{"a":"other"}}`)
		if got := integrationProjectSpec(api, comparison, owned(), false).ValueString(); got != `{"appSpec":{"a":"1","b":"2"},"integrationSpec":{"c":3}}` {
			t.Fatal(got)
		}
		if got := integrationProjectSpec(api, null, owned(), false).ValueString(); got != `{"appSpec":{"a":"1","b":"2"},"integrationSpec":{"c":3}}` {
			t.Fatal(got)
		}
		if got := integrationProjectSpec(api, jsontypes.NewNormalizedUnknown(), owned(), false).ValueString(); got != `{"appSpec":{"a":"1","b":"2"},"integrationSpec":{"c":3}}` {
			t.Fatal(got)
		}
	})
	t.Run("an owned document Port holds empty", func(t *testing.T) {
		empty := jsontypes.NewNormalizedValue("{}")
		if got := integrationProjectConfig(nil, empty, owned(), false); got.ValueString() != "{}" {
			t.Fatalf("a configured {} stays: %v", got)
		}
		if got := integrationProjectConfig(testIntegrationDoc(t, `{"x":null}`), null, owned(), false); !got.IsNull() {
			t.Fatalf("an empty document without a comparison is null: %v", got)
		}
	})
	t.Run("a record without the document gives a known null whatever Port holds", func(t *testing.T) {
		record := &integrationOwnership{V: 1}
		comparison := jsontypes.NewNormalizedValue(`{"appSpec":{"a":"1"}}`)
		if got := integrationProjectSpec(api, comparison, record, false); !got.IsNull() || got.IsUnknown() {
			t.Fatalf("%v", got)
		}
		if got := integrationProjectConfig(api, comparison, record, false); !got.IsNull() || got.IsUnknown() {
			t.Fatalf("%v", got)
		}
	})
	t.Run("full mode and no record give Port's whole pruned document", func(t *testing.T) {
		want := `{"appSpec":{"a":"1","b":"2"},"integrationSpec":{"c":3}}`
		if got := integrationProjectSpec(api, null, &integrationOwnership{V: 1}, true).ValueString(); got != want {
			t.Fatal(got)
		}
		if got := integrationProjectSpec(api, null, nil, false).ValueString(); got != want {
			t.Fatal(got)
		}
	})
	t.Run("config", func(t *testing.T) {
		config := testIntegrationDoc(t, `{"resources":[1],"deleteDependentEntities":true,"none":null}`)
		comparison := jsontypes.NewNormalizedValue(`{"resources":[1]}`)
		if got := integrationProjectConfig(config, comparison, owned(), false).ValueString(); got != `{"deleteDependentEntities":true,"resources":[1]}` {
			t.Fatal(got)
		}
		if got := integrationProjectConfig(config, comparison, nil, false).ValueString(); got != `{"deleteDependentEntities":true,"resources":[1]}` {
			t.Fatal(got)
		}
		if got := integrationProjectConfig(config, comparison, &integrationOwnership{V: 1}, false); !got.IsNull() {
			t.Fatalf("%v", got)
		}
	})
	t.Run("a spec with only appSpec configured holds both sections of Port's spec", func(t *testing.T) {
		comparison := jsontypes.NewNormalizedValue(`{"appSpec":{"a":"1","b":"2"}}`)
		if got := integrationProjectSpec(api, comparison, owned(), false).ValueString(); got != `{"appSpec":{"a":"1","b":"2"},"integrationSpec":{"c":3}}` {
			t.Fatal(got)
		}
	})
}

func TestIntegrationPatchBody(t *testing.T) {
	// P3 (V-U12): config and spec are owned whole. A changed document is sent complete.
	ctx := t.Context()
	str := types.StringValue
	null := types.StringNull()
	prior := integrationResourceModel{Title: str("old"), Version: str("1.0.0"), PinnedVersion: str("1.0.0")}
	// The record of an apply that configured both documents owns them; the comparison with the prior state applies
	// to an owned document (D5 (c2)/(d2)).
	record := &integrationOwnership{V: 1, Attrs: []string{"pinned_version", "title", "version"}, Spec: &map[string][]string{}, Config: &[]string{}}
	priorSpec := testIntegrationDoc(t, `{"appSpec":{"k":"v","same":1},"integrationSpec":{"s":"x"}}`)
	priorConfig := testIntegrationDoc(t, `{"resources":[1],"deleteDependentEntities":true}`)
	same := integrationResourceModel{Title: str("old"), Version: str("1.0.0"), PinnedVersion: str("1.0.0")}
	build := func(cfg integrationResourceModel, spec, config map[string]any) map[string]any {
		body, diags := integrationPatchBody(ctx, integrationPatchInput{
			Config: cfg, Prior: prior, CfgSpec: spec, CfgConfig: config, PriorSpec: priorSpec, PriorConfig: priorConfig, Record: record,
		})
		if diags.HasError() {
			t.Fatal(diags)
		}
		return body
	}
	check := func(name string, got map[string]any, want string) {
		t.Helper()
		raw, _ := json.Marshal(got)
		if string(raw) != want {
			t.Fatalf("%s: got %s, want %s", name, raw, want)
		}
	}
	check("nothing changed", build(same, testIntegrationDoc(t, `{"appSpec":{"k":"v","same":1},"integrationSpec":{"s":"x"}}`), testIntegrationDoc(t, `{"resources":[1],"deleteDependentEntities":true}`)), "{}")
	check("reordered, with whitespace, is not a change",
		build(same, testIntegrationDoc(t, `{"integrationSpec":{"s":"x"},"appSpec":{"same":1.0,"k":"v"}}`), testIntegrationDoc(t, `{"deleteDependentEntities":true,"resources":[1]}`)), "{}")
	// A subset of the keys (the P2 sparse body) would be {"config":{"resources":[2]}}.
	check("one changed config key sends both keys", build(same, nil, testIntegrationDoc(t, `{"resources":[2],"deleteDependentEntities":true}`)),
		`{"config":{"deleteDependentEntities":true,"resources":[2]}}`)
	check("a configured key the prior state lacks sends the whole object", build(same, nil, testIntegrationDoc(t, `{"resources":[1],"deleteDependentEntities":true,"added":1}`)),
		`{"config":{"added":1,"deleteDependentEntities":true,"resources":[1]}}`)
	t.Run("drift: the prior state holds a key the configuration lacks", func(t *testing.T) {
		drifted := testIntegrationDoc(t, `{"resources":[1],"deleteDependentEntities":true,"createMissingRelatedEntities":true}`)
		body, _ := integrationPatchBody(ctx, integrationPatchInput{
			Config: same, Prior: prior, CfgConfig: testIntegrationDoc(t, `{"resources":[1],"deleteDependentEntities":true}`), PriorConfig: drifted, Record: record,
		})
		check("drift", body, `{"config":{"deleteDependentEntities":true,"resources":[1]}}`)
	})
	check("one changed appSpec key sends the whole spec", build(same, testIntegrationDoc(t, `{"appSpec":{"k":"w","same":1},"integrationSpec":{"s":"x"}}`), nil),
		`{"spec":{"appSpec":{"k":"w","same":1},"integrationSpec":{"s":"x"}}}`)
	check("a new section sends the whole spec", build(same, testIntegrationDoc(t, `{"appSpec":{"k":"v","same":1},"integrationSpec":{"s":"x","n":1}}`), nil),
		`{"spec":{"appSpec":{"k":"v","same":1},"integrationSpec":{"n":1,"s":"x"}}}`)
	check("a key removed inside the document sends the document without it", build(same, testIntegrationDoc(t, `{"appSpec":{"k":"v"},"integrationSpec":{"s":"x"}}`), nil),
		`{"spec":{"appSpec":{"k":"v"},"integrationSpec":{"s":"x"}}}`)
	check("title changed", build(integrationResourceModel{Title: str("t"), Version: str("1.0.0"), PinnedVersion: str("1.0.0")}, nil, nil), `{"title":"t"}`)
	check("version and pin changed", build(integrationResourceModel{Title: str("old"), Version: str("2"), PinnedVersion: str("2")}, nil, nil), `{"pinnedVersion":"2","version":"2"}`)
	check("owned pinned_version removed", build(integrationResourceModel{Title: str("old"), Version: str("1.0.0"), PinnedVersion: null}, nil, nil), `{"pinnedVersion":null}`)
	check("owned title removed", build(integrationResourceModel{Title: null, Version: str("1.0.0"), PinnedVersion: str("1.0.0")}, nil, nil), `{"title":null}`)
	check("owned version removed sends nothing", build(integrationResourceModel{Title: str("old"), Version: null, PinnedVersion: str("1.0.0")}, nil, nil), "{}")
	t.Run("an unconfigured document is never in the body, not even as null", func(t *testing.T) {
		body, _ := integrationPatchBody(ctx, integrationPatchInput{
			Config: integrationResourceModel{Title: str("t"), Version: str("1.0.0"), PinnedVersion: str("1.0.0")}, Prior: prior,
			PriorSpec: priorSpec, PriorConfig: priorConfig, Record: nil,
		})
		check("import with a full prior document", body, `{"title":"t"}`)
	})
	t.Run("an unowned attribute that is not configured is never nulled", func(t *testing.T) {
		body, _ := integrationPatchBody(ctx, integrationPatchInput{
			Config: integrationResourceModel{Title: null, Version: null, PinnedVersion: null}, Prior: prior, Record: &integrationOwnership{V: 1}, PriorSpec: priorSpec, PriorConfig: priorConfig,
		})
		if len(body) != 0 {
			t.Fatalf("%v", body)
		}
	})
	t.Run("P4: an untracked document is always sent whole, an owned or imported one is compared", func(t *testing.T) {
		model := integrationResourceModel{Title: str("old"), Version: str("1.0.0"), PinnedVersion: str("1.0.0")}
		attrsOnly := &integrationOwnership{V: 1, Attrs: []string{"pinned_version", "title", "version"}}
		owns := &integrationOwnership{V: 1, Attrs: []string{"pinned_version", "title", "version"}, Spec: &map[string][]string{}, Config: &[]string{}}
		type docs struct{ spec, config, priorSpec, priorConfig map[string]any }
		run := func(rec *integrationOwnership, d docs) map[string]any {
			body, diags := integrationPatchBody(ctx, integrationPatchInput{
				Config: model, Prior: prior, CfgSpec: d.spec, CfgConfig: d.config, PriorSpec: d.priorSpec, PriorConfig: d.priorConfig, Record: rec,
			})
			if diags.HasError() {
				t.Fatal(diags)
			}
			return body
		}
		// Record without config or spec: the prior value null means "not tracked", never "Port holds nothing".
		check("untracked config {} is sent", run(attrsOnly, docs{config: testIntegrationDoc(t, `{}`)}), `{"config":{}}`)
		check("untracked config {resources} is sent", run(attrsOnly, docs{config: testIntegrationDoc(t, `{"resources":[1]}`)}), `{"config":{"resources":[1]}}`)
		check("untracked config equal to what Port holds is still sent", run(attrsOnly, docs{config: testIntegrationDoc(t, `{"resources":[1]}`), priorConfig: testIntegrationDoc(t, `{"resources":[1]}`)}), `{"config":{"resources":[1]}}`)
		check("untracked spec {} is sent", run(attrsOnly, docs{spec: testIntegrationDoc(t, `{}`)}), `{"spec":{}}`)
		check("untracked spec {appSpec:{}} is sent", run(attrsOnly, docs{spec: testIntegrationDoc(t, `{"appSpec":{}}`)}), `{"spec":{"appSpec":{}}}`)
		check("untracked spec and config are each sent whole", run(attrsOnly, docs{spec: testIntegrationDoc(t, `{"appSpec":{"k":1}}`), config: testIntegrationDoc(t, `{}`)}), `{"config":{},"spec":{"appSpec":{"k":1}}}`)
		check("an untracked document that is not configured is never sent", run(attrsOnly, docs{}), "{}")
		// The record owns the document: the comparison stays.
		check("owned config {} with no prior config is not sent", run(owns, docs{config: testIntegrationDoc(t, `{}`)}), "{}")
		check("owned spec {} with no prior spec is not sent", run(owns, docs{spec: testIntegrationDoc(t, `{}`)}), "{}")
		check("owned config that changed is sent whole", run(owns, docs{config: testIntegrationDoc(t, `{"resources":[2]}`), priorConfig: testIntegrationDoc(t, `{"resources":[1]}`)}), `{"config":{"resources":[2]}}`)
		// No record (import mode): the prior state is Port's whole document, the comparison stays.
		check("import mode config {} with no prior config is not sent", run(nil, docs{config: testIntegrationDoc(t, `{}`)}), "{}")
		check("import mode spec {} with no prior spec is not sent", run(nil, docs{spec: testIntegrationDoc(t, `{}`)}), "{}")
		check("import mode config that differs is sent whole", run(nil, docs{config: testIntegrationDoc(t, `{"resources":[2]}`), priorConfig: testIntegrationDoc(t, `{"resources":[1],"x":1}`)}), `{"config":{"resources":[2]}}`)
		// The predicate is the record, per document: owning one does not make the other compared.
		onlyConfig := &integrationOwnership{V: 1, Attrs: []string{}, Config: &[]string{}}
		check("owning config does not own spec", run(onlyConfig, docs{spec: testIntegrationDoc(t, `{}`), config: testIntegrationDoc(t, `{}`)}), `{"spec":{}}`)
	})
	t.Run("a body never names an identity field or a key the configuration lacks", func(t *testing.T) {
		body := build(integrationResourceModel{
			InstallationID: str("other"), InstallationAppType: str("other"), InstallationType: str("Saas"), CreatePortResourcesOrigin: str("Port"),
			Title: str("t"), Version: str("2"), PinnedVersion: str("2"),
		}, testIntegrationDoc(t, `{"appSpec":{"k":"w"}}`), testIntegrationDoc(t, `{"resources":[2]}`))
		for _, name := range []string{"installationId", "installationType", "installationAppType", "createPortResourcesOrigin"} {
			if _, ok := body[name]; ok {
				t.Fatalf("%s is in the body: %v", name, body)
			}
		}
		check("documents", map[string]any{"spec": body["spec"], "config": body["config"]}, `{"config":{"resources":[2]},"spec":{"appSpec":{"k":"w"}}}`)
	})
}

func TestIntegrationDocDifferences(t *testing.T) {
	cfg := testIntegrationDoc(t, `{"resources":[1],"deleteDependentEntities":true}`)
	got := testIntegrationDoc(t, `{"resources":[2],"createMissingRelatedEntities":true}`)
	want := []string{"config.createMissingRelatedEntities", "config.deleteDependentEntities", "config.resources"}
	if diff := integrationDocDifferences("config", cfg, got, false); !reflect.DeepEqual(diff, want) {
		t.Fatalf("%v", diff)
	}
	spec := testIntegrationDoc(t, `{"appSpec":{"a":1,"b":2}}`)
	portSpec := testIntegrationDoc(t, `{"appSpec":{"a":1,"b":3},"integrationSpec":{"c":4}}`)
	if diff := integrationDocDifferences("spec", spec, portSpec, true); !reflect.DeepEqual(diff, []string{"spec.appSpec.b", "spec.integrationSpec.c"}) {
		t.Fatalf("%v", diff)
	}
}

func TestIntegrationEqualAndPrune(t *testing.T) {
	for name, tc := range map[string]struct {
		a, b  string
		equal bool
	}{
		"numbers by value":         {`{"n":1.0}`, `{"n":1}`, true},
		"large integers are exact": {`{"n":12345678901234567890}`, `{"n":12345678901234567891}`, false},
		"empty equals absent":      {`{"a":{},"b":null,"c":[]}`, `{}`, true},
		"order of keys":            {`{"a":1,"b":2}`, `{"b":2,"a":1}`, true},
		"order of an array":        {`{"a":[1,2]}`, `{"a":[2,1]}`, false},
		"a different string":       {`{"a":"x"}`, `{"a":"y"}`, false},
		"a nested difference":      {`{"a":{"b":{"c":1}}}`, `{"a":{"b":{"c":2}}}`, false},
	} {
		if got := integrationEqual(testIntegrationDoc(t, tc.a), testIntegrationDoc(t, tc.b)); got != tc.equal {
			t.Fatalf("%s: got %v", name, got)
		}
	}
	pruned := integrationPrune(testIntegrationDoc(t, `{"a":{"b":{}},"c":[{"d":null,"e":1}],"f":[]}`))
	raw, _ := json.Marshal(pruned)
	if string(raw) != `{"c":[{"e":1}]}` {
		t.Fatalf("%s", raw)
	}
}

func TestIntegrationChangelogDestination(t *testing.T) {
	type model = integrationChangelogDestinationModel
	hook := model{Type: types.StringValue("WEBHOOK"), URL: types.StringValue("https://example.com/h"), Agent: types.BoolValue(true)}
	hookNoAgent := model{Type: types.StringValue("WEBHOOK"), URL: types.StringValue("https://example.com/h"), Agent: types.BoolNull()}
	if integrationChangelogDiffers(hookNoAgent, hook, false) {
		t.Fatal("an agent Port filled in is not a difference")
	}
	if !integrationChangelogDiffers(hook, hookNoAgent, false) {
		t.Fatal("a configured agent that differs is a difference")
	}
	if !integrationChangelogDiffers(hook, hook, true) {
		t.Fatal("a null prior value always differs")
	}
	other := hook
	other.URL = types.StringValue("https://example.com/other")
	if !integrationChangelogDiffers(other, hook, false) {
		t.Fatal("another url is a difference")
	}
	if got := integrationChangelogBody(hook); !reflect.DeepEqual(got, map[string]any{"type": "WEBHOOK", "url": "https://example.com/h", "agent": true}) {
		t.Fatalf("%v", got)
	}
	empty := model{Type: types.StringNull(), URL: types.StringNull(), Agent: types.BoolNull()}
	if got := integrationChangelogBody(empty); len(got) != 0 {
		t.Fatalf("an empty destination sends {}: %v", got)
	}
	// Port answers {} for no destination: null in state, unless the prior value is the explicit {}.
	if got := integrationFlattenChangelog(&portclient.IntegrationChangelogDestination{}, types.ObjectNull(integrationChangelogDestinationAttrTypes)); !got.IsNull() {
		t.Fatalf("%v", got)
	}
	if got := integrationFlattenChangelog(&portclient.IntegrationChangelogDestination{}, integrationChangelogObject(empty)); got.IsNull() {
		t.Fatal("an explicit {} stays {}")
	}
}
