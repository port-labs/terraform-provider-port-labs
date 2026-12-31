// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The review probes drive the real provider server over the protocol against a fake Port. Expected request
// bodies come from C9, C19 and the plan, not from the implementation's output.

var testIntegrationMapping = map[string]any{
	"resources": []any{map[string]any{
		"kind":     "topic",
		"selector": map[string]any{"query": "true"},
		"port": map[string]any{"entity": map[string]any{"mappings": map[string]any{
			"identifier": ".name", "title": ".name", "blueprint": "\"service\"",
		}}},
	}},
}

func testIntegrationFullConfig(t *testing.T) map[string]any {
	return testIntegrationConfig(testIntegrationID, map[string]any{
		"installation_type":            "OnPrem",
		"create_port_resources_origin": "Empty",
		"title":                        "Example integration",
		"version":                      "1.33.7",
		"pinned_version":               "1.33.7",
		"spec":                         testIntegrationJSON(t, map[string]any{"appSpec": map[string]any{"scheduledResyncInterval": "1h"}}),
		"config":                       testIntegrationJSON(t, testIntegrationMapping),
		"changelog_destination":        map[string]any{"type": "WEBHOOK", "url": "https://example.com/hook", "agent": true},
	})
}

func TestReviewIntegration_CreateReadParity(t *testing.T) {
	fake := newTestIntegrationFake(t)
	fake.onCreate = func(obj map[string]any) {
		// Port adds empty containers of its own.
		obj["statusInfo"] = nil
		delete(obj, "statusInfo")
	}
	p := newTestIntegrationProbe(t, fake)
	config := p.resource(testIntegrationFullConfig(t))

	created := p.core()
	resp := created.applyConfig(config)
	testIntegrationNoErrors(t, "create", resp.Diagnostics)
	testIntegrationNoUnknown(t, p, created.state)

	// Port adds empty values of its own between create and read: reordered keys, {} and null.
	fake.mutate(testIntegrationID, func(obj map[string]any) {
		obj["extra"] = nil
		obj["spec"] = map[string]any{"integrationSpec": map[string]any{}, "appSpec": map[string]any{"scheduledResyncInterval": "1h"}}
	})
	read := p.core()
	read.state, read.private, read.identity = created.state, created.private, created.identity
	testIntegrationNoErrors(t, "read", read.refresh().Diagnostics)
	testIntegrationEqualValues(t, p, "state after Create equals state after Read", created.state, read.state)

	imported := p.core()
	imported.importIntegration(testIntegrationID, false)
	for _, name := range []string{"installation_id", "installation_app_type", "installation_type", "title", "version", "pinned_version", "changelog_destination", "status"} {
		a, b := p.attrs(created.state)[name], p.attrs(imported.state)[name]
		if !a.Equal(b) {
			t.Fatalf("%s: created %s, imported %s", name, a, b)
		}
	}
	// Port added no key, so spec and config are the same whole documents after Create, Read and import.
	for _, name := range []string{"spec", "config"} {
		a, b := p.attrs(created.state)[name], p.attrs(imported.state)[name]
		if !a.Equal(b) {
			t.Fatalf("%s: created %s, imported %s", name, a, b)
		}
	}
	// A key Port adds is part of the whole document the resource owns: Read shows it (drift), import holds it too.
	fake.mutate(testIntegrationID, func(obj map[string]any) {
		obj["spec"].(map[string]any)["appSpec"].(map[string]any)["liveEventsUuid"] = "uuid"
	})
	testIntegrationNoErrors(t, "read with a Port-side key", read.refresh().Diagnostics)
	if doc := p.doc(read.state, "spec"); doc["appSpec"].(map[string]any)["liveEventsUuid"] != "uuid" {
		t.Fatalf("an owned document is Port's whole document: %v", doc)
	}
	importedAgain := p.core()
	importedAgain.importIntegration(testIntegrationID, false)
	if doc := p.doc(importedAgain.state, "spec"); doc["appSpec"].(map[string]any)["liveEventsUuid"] != "uuid" {
		t.Fatalf("import mode keeps every key: %v", doc)
	}
	if _, ok := p.str(imported.state, "create_port_resources_origin"); ok {
		t.Fatal("create_port_resources_origin is null after import")
	}
	if origin, _ := p.str(created.state, "create_port_resources_origin"); origin != "Empty" {
		t.Fatalf("origin after create: %q", origin)
	}

	byIdentity := p.core()
	byIdentity.importIntegration(testIntegrationID, true)
	testIntegrationEqualValues(t, p, "import by identity equals import by ID", importedAgain.state, byIdentity.state)
}

func TestReviewIntegration_MinimalConfig(t *testing.T) {
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	ctx := t.Context()

	config := p.resource(testIntegrationConfig(testIntegrationID, nil))
	validated, err := p.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: testIntegrationType, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	testIntegrationNoErrors(t, "validate resource", validated.Diagnostics)

	core := p.core()
	plan := core.plan(config)
	testIntegrationNoErrors(t, "plan", plan.Diagnostics)
	planned := p.attrs(plan.PlannedState)
	if planned["installation_type"].IsKnown() {
		t.Fatalf("installation_type must plan as unknown (no provider default): %s", planned["installation_type"])
	}
	if !planned["create_port_resources_origin"].IsNull() {
		t.Fatal("create_port_resources_origin stays null")
	}
	apply := core.apply(plan, config)
	testIntegrationNoErrors(t, "apply", apply.Diagnostics)
	if got := fake.methodString(); got != "POST,GET" {
		t.Fatalf("requests: %s", got)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(fake.bodies("POST")[0]), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 2 || body["installationId"] != testIntegrationID || body["installationAppType"] != "kafka" {
		t.Fatalf("a minimal create sends only the two required fields: %v", body)
	}
	if kind, _ := p.str(core.state, "installation_type"); kind != "OnPrem" {
		t.Fatalf("installation_type from Port: %q", kind)
	}
	testIntegrationNoUnknown(t, p, core.state)
	if id, _ := p.str(core.state, "installation_id"); id != testIntegrationID {
		t.Fatalf("installation_id: %q", id)
	}
	again := core.plan(config)
	testIntegrationNoErrors(t, "second plan", again.Diagnostics)
	if !core.noop(again) {
		t.Fatal("a second plan must be empty")
	}

	// The data source needs only installation_id.
	ds := p.dynamic(p.dsType, map[string]any{"installation_id": testIntegrationID})
	validatedDS, err := p.server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: testIntegrationType, Config: ds})
	if err != nil {
		t.Fatal(err)
	}
	testIntegrationNoErrors(t, "validate data source", validatedDS.Diagnostics)

	// Without installation_app_type the plan fails and sends no request.
	fake.reset()
	missing := p.resource(map[string]any{"installation_id": testIntegrationID})
	failed, err := p.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: testIntegrationType, Config: missing})
	if err != nil {
		t.Fatal(err)
	}
	if !testIntegrationHasError(failed.Diagnostics) || len(fake.log()) != 0 {
		t.Fatalf("missing installation_app_type: %v, requests %v", testIntegrationSummaries(failed.Diagnostics), fake.methods())
	}
	if !strings.Contains(strings.Join(testIntegrationSummaries(failed.Diagnostics), " "), "installation_app_type") {
		t.Fatalf("the error must name the attribute: %v", testIntegrationSummaries(failed.Diagnostics))
	}
}

// testIntegrationBodyEquals compares a request body with the expected JSON, key order aside.
func testIntegrationBodyEquals(t *testing.T, label, got string, want map[string]any) {
	t.Helper()
	var gotDoc any
	if err := json.Unmarshal([]byte(got), &gotDoc); err != nil {
		t.Fatalf("%s: body %q: %v", label, got, err)
	}
	wantRaw, _ := json.Marshal(want)
	gotRaw, _ := json.Marshal(gotDoc)
	if string(wantRaw) != string(gotRaw) {
		t.Fatalf("%s:\n got  %s\n want %s", label, gotRaw, wantRaw)
	}
}

func TestReviewIntegration_EmptyServerValues(t *testing.T) {
	fake := newTestIntegrationFake(t)
	// Port answers empty containers for everything the configuration does not set.
	fake.getFilter = func(obj map[string]any) {
		obj["spec"] = map[string]any{}
		obj["config"] = nil
		obj["changelogDestination"] = map[string]any{}
		delete(obj, "title")
		delete(obj, "statusInfo")
	}
	p := newTestIntegrationProbe(t, fake)
	core := p.core()
	config := p.resource(testIntegrationConfig(testIntegrationID, nil))
	testIntegrationNoErrors(t, "create", core.applyConfig(config).Diagnostics)
	testIntegrationNoUnknown(t, p, core.state)
	for _, name := range []string{"spec", "config", "title", "version", "pinned_version", "changelog_destination", "status"} {
		v := p.attrs(core.state)[name]
		if !v.IsNull() {
			t.Fatalf("%s must be a known null, got %s", name, v)
		}
	}
	for _, name := range []string{"spec", "config"} {
		if _, ok := p.str(core.state, name); ok {
			t.Fatalf("%s holds a string", name)
		}
	}
	testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
	if plan := core.plan(config); !core.noop(plan) {
		t.Fatal("the second plan must be empty")
	}

	// Owned attributes are as configured, however Port answers.
	for name, answer := range map[string]any{"config null": nil, "config {}": map[string]any{}} {
		fake = newTestIntegrationFake(t)
		fake.getFilter = func(obj map[string]any) { obj["config"] = answer; obj["spec"] = nil }
		p = newTestIntegrationProbe(t, fake)
		core = p.core()
		owned := p.resource(testIntegrationConfig(testIntegrationID, map[string]any{"create_port_resources_origin": "Empty", "config": "{}"}))
		testIntegrationNoErrors(t, name, core.applyConfig(owned).Diagnostics)
		if text, ok := p.str(core.state, "config"); !ok || text != "{}" {
			t.Fatalf("%s: owned config is {} as configured, got %q", name, text)
		}
		if plan := core.plan(owned); !core.noop(plan) {
			t.Fatalf("%s: the second plan must be empty", name)
		}
	}
}

func TestReviewIntegration_VolatileValues(t *testing.T) {
	// P3 (V-P3): config is owned whole, spec is not configured. Port adds keys to both between reads.
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	core := p.core()
	config := p.resource(testIntegrationConfig(testIntegrationID, map[string]any{
		"create_port_resources_origin": "Empty",
		"config":                       testIntegrationJSON(t, testIntegrationMapping),
	}))
	testIntegrationNoErrors(t, "create", core.applyConfig(config).Diagnostics)

	// Port changes status and version on its own, and adds keys to spec and config.
	round := 0
	fake.getFilter = func(obj map[string]any) {
		round++
		obj["spec"] = map[string]any{"appSpec": map[string]any{"liveEventsUuid": "uuid"}}
		obj["version"] = "2.0." + string(rune('0'+round))
		obj["statusInfo"] = map[string]any{"integrationStatus": map[string]any{"status": []string{"Running", "Updating", "Running"}[round%3]}}
	}
	fake.mutate(testIntegrationID, func(obj map[string]any) { obj["config"].(map[string]any)["deleteDependentEntities"] = true })
	for i := 0; i < 3; i++ {
		testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
		if _, ok := p.doc(core.state, "config")["deleteDependentEntities"]; !ok {
			t.Fatal("the state config is Port's whole document, including a key the configuration lacks")
		}
		if v := p.attrs(core.state)["spec"]; !v.IsNull() || !v.IsFullyKnown() {
			t.Fatalf("an unconfigured spec stays a known null through every read: %s", v)
		}
		if version, _ := p.str(core.state, "version"); !strings.HasPrefix(version, "2.0.") {
			t.Fatalf("version follows Port: %q", version)
		}
		if status, _ := p.str(core.state, "status"); status == "" {
			t.Fatal("status follows Port")
		}
	}
	// The drift is a planned Update and its apply sends exactly one PATCH of the whole configured config.
	plan := core.plan(config)
	testIntegrationNoErrors(t, "plan", plan.Diagnostics)
	if core.noop(plan) {
		t.Fatal("a key Port added to a configured config is drift: the plan must be an Update")
	}
	fake.reset()
	testIntegrationNoErrors(t, "apply", core.apply(plan, config).Diagnostics)
	if bodies := fake.bodies("PATCH"); len(bodies) != 1 {
		t.Fatalf("one PATCH, got %v (%s)", bodies, fake.methodString())
	} else {
		testIntegrationBodyEquals(t, "PATCH", bodies[0], map[string]any{"config": testIntegrationMapping})
	}
	if _, ok := fake.item(testIntegrationID)["config"].(map[string]any)["deleteDependentEntities"]; ok {
		t.Fatal("the apply removed the foreign key from Port")
	}
	fake.getFilter = func(obj map[string]any) {
		obj["spec"] = map[string]any{"appSpec": map[string]any{"liveEventsUuid": "uuid"}}
	}
	testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
	if next := core.plan(config); !core.noop(next) {
		t.Fatal("the plan after the apply must be empty")
	}
	if v := p.attrs(core.state)["spec"]; !v.IsNull() {
		t.Fatalf("spec stays null: %s", v)
	}
}

func TestReviewIntegration_NotFound(t *testing.T) {
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	core := p.core()
	config := p.resource(testIntegrationConfig(testIntegrationID, nil))
	testIntegrationNoErrors(t, "create", core.applyConfig(config).Diagnostics)

	fake.remove(testIntegrationID)
	read := core.refresh()
	if testIntegrationHasError(read.Diagnostics) {
		t.Fatalf("a missing integration is a warning: %v", testIntegrationSummaries(read.Diagnostics))
	}
	warnings := testIntegrationDiags(read.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Integration not found")
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail, testIntegrationID) {
		t.Fatalf("warning: %v", testIntegrationSummaries(read.Diagnostics))
	}
	if !p.isNull(read.NewState) {
		t.Fatal("the state must be removed")
	}
	idValue, err := read.NewIdentity.IdentityData.Unmarshal(p.idType)
	if err != nil {
		t.Fatal(err)
	}
	if id := idValue.String(); !strings.Contains(id, testIntegrationID) {
		t.Fatalf("identity from prior state before removal: %s", id)
	}

	// Delete of a missing integration succeeds with one DELETE and no read.
	fake.add(testIntegrationID, map[string]any{"installationAppType": "kafka"})
	core2 := p.core()
	core2.importIntegration(testIntegrationID, false)
	fake.remove(testIntegrationID)
	fake.reset()
	resp := core2.destroy()
	testIntegrationNoErrors(t, "delete", resp.Diagnostics)
	if got := fake.methodString(); got != "DELETE" {
		t.Fatalf("requests: %s", got)
	}
}

func TestReviewIntegration_WriteBody(t *testing.T) {
	// P3 (V-P5): config and spec are owned whole; an Update that changes a document sends it complete.
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	core := p.core()
	mapping := func(kind string) map[string]any {
		return map[string]any{"resources": []any{map[string]any{
			"kind": kind, "selector": map[string]any{"query": "true"},
			"port": map[string]any{"entity": map[string]any{"mappings": map[string]any{"identifier": ".name", "blueprint": "\"service\""}}},
		}}, "deleteDependentEntities": true}
	}
	spec := func(interval string) map[string]any {
		return map[string]any{"appSpec": map[string]any{"scheduledResyncInterval": interval}, "integrationSpec": map[string]any{"queue": "orders"}}
	}
	configMap := testIntegrationConfig(testIntegrationID, map[string]any{
		"create_port_resources_origin": "Empty",
		"title":                        "Example",
		"spec":                         testIntegrationJSON(t, spec("1h")),
		"config":                       testIntegrationJSON(t, mapping("topic")),
	})
	testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(configMap)).Diagnostics)
	if got := fake.methodString(); got != "POST,GET" {
		t.Fatalf("create requests: %s", got)
	}
	testIntegrationBodyEquals(t, "create body", fake.bodies("POST")[0], map[string]any{
		"installationId": testIntegrationID, "installationAppType": "kafka", "title": "Example", "createPortResourcesOrigin": "Empty",
		"spec": spec("1h"), "config": mapping("topic"),
	})

	// Update title and resources: the body holds the whole configured config, both keys, and never spec. The apply
	// does not read first: its first request is the PATCH.
	configMap["title"] = "Renamed"
	configMap["config"] = testIntegrationJSON(t, mapping("queue"))
	fake.reset()
	testIntegrationNoErrors(t, "update", core.applyConfig(p.resource(configMap)).Diagnostics)
	if got := fake.methodString(); got != "PATCH,GET" {
		t.Fatalf("update requests (the first is the PATCH): %s", got)
	}
	testIntegrationBodyEquals(t, "update body", fake.bodies("PATCH")[0], map[string]any{"title": "Renamed", "config": mapping("queue")})

	// One appSpec key changes: the whole configured spec is sent, both sections, and config is not.
	configMap["spec"] = testIntegrationJSON(t, spec("2h"))
	fake.reset()
	testIntegrationNoErrors(t, "spec update", core.applyConfig(p.resource(configMap)).Diagnostics)
	testIntegrationBodyEquals(t, "spec body", fake.bodies("PATCH")[0], map[string]any{"spec": spec("2h")})

	// Only config changes: spec is never sent, because any spec starts an operator sync.
	configMap["config"] = testIntegrationJSON(t, mapping("stream"))
	fake.reset()
	testIntegrationNoErrors(t, "config update", core.applyConfig(p.resource(configMap)).Diagnostics)
	testIntegrationBodyEquals(t, "config body", fake.bodies("PATCH")[0], map[string]any{"config": mapping("stream")})

	// Nothing changes: no PATCH at all, only the readback.
	fake.reset()
	testIntegrationNoErrors(t, "no change", core.applyConfig(p.resource(configMap)).Diagnostics)
	if got := fake.methodString(); got != "GET" && got != "" {
		t.Fatalf("nothing to send is no PATCH: %s", got)
	}

	// Removing an owned title sends null.
	delete(configMap, "title")
	plan := core.plan(p.resource(configMap))
	testIntegrationNoErrors(t, "title removal plan", plan.Diagnostics)
	fake.reset()
	testIntegrationNoErrors(t, "title removal apply", core.apply(plan, p.resource(configMap)).Diagnostics)
	if got := fake.methodString(); got != "PATCH,GET" {
		t.Fatalf("removing an owned title sends null: %s", got)
	}
	testIntegrationBodyEquals(t, "title removal body", fake.bodies("PATCH")[0], map[string]any{"title": nil})

	for _, r := range fake.log() {
		if r.Method == "PUT" {
			t.Fatalf("a request uses PUT: %+v", r)
		}
	}

	// P2 C2: a configuration that changes only the text form (key order, whitespace) of an owned document plans an
	// in-place Update, because the planned value of a configured Optional+Computed attribute is the configuration
	// text. The apply sends no PATCH, only the readback, state takes the configured text and the next plan is empty.
	for _, tc := range []struct {
		name  string
		extra func(t *testing.T) map[string]any
		attr  string
		value func(t *testing.T) string
	}{
		{"owned config document", func(t *testing.T) map[string]any {
			return map[string]any{"config": testIntegrationJSON(t, testIntegrationMapping)}
		}, "config", func(t *testing.T) string {
			return testIntegrationReverseJSON(t, testIntegrationJSON(t, testIntegrationMapping))
		}},
		{"owned spec.appSpec document", func(t *testing.T) map[string]any {
			return map[string]any{"spec": testIntegrationJSON(t, testIntegrationAppSpec)}
		}, "spec", func(t *testing.T) string {
			return testIntegrationReverseJSON(t, testIntegrationJSON(t, testIntegrationAppSpec))
		}},
	} {
		t.Run("reordered text of an "+tc.name+" sends no PATCH", func(t *testing.T) {
			fake := newTestIntegrationFake(t)
			p := newTestIntegrationProbe(t, fake)
			core := p.core()
			cfg := testIntegrationConfig(testIntegrationID, map[string]any{"create_port_resources_origin": "Empty"})
			for k, v := range tc.extra(t) {
				cfg[k] = v
			}
			testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(cfg)).Diagnostics)
			reordered := tc.value(t)
			if reordered == cfg[tc.attr] {
				t.Fatal("the test text must differ from the created text")
			}
			cfg[tc.attr] = reordered
			plan := core.plan(p.resource(cfg))
			testIntegrationNoErrors(t, "plan", plan.Diagnostics)
			if core.noop(plan) {
				t.Fatal("core requires the planned value to be the configured text, so the plan is an Update")
			}
			fake.reset()
			testIntegrationNoErrors(t, "apply", core.apply(plan, p.resource(cfg)).Diagnostics)
			if got := fake.methodString(); got != "GET" {
				t.Fatalf("no PATCH, one readback GET: %s", got)
			}
			if got, _ := p.str(core.state, tc.attr); got != reordered {
				t.Fatalf("state takes the configured text of %s: %s", tc.attr, got)
			}
			if next := core.plan(p.resource(cfg)); !core.noop(next) {
				t.Fatal("the next plan is empty")
			}
		})
	}
}

var testIntegrationAppSpec = map[string]any{"appSpec": map[string]any{
	"scheduledResyncInterval": "1h",
	"extra":                   map[string]any{"alpha": 1, "beta": map[string]any{"gamma": []any{1, 2}, "delta": "x"}},
}}

// testIntegrationReverseJSON returns the same JSON document with every object's keys in descending order and
// spaces around separators: semantically equal, textually different.
func testIntegrationReverseJSON(t *testing.T, text string) string {
	t.Helper()
	var walk func(raw json.RawMessage) string
	walk = func(raw json.RawMessage) string {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err == nil {
			keys := make([]string, 0, len(object))
			for k := range object {
				keys = append(keys, k)
			}
			sort.Sort(sort.Reverse(sort.StringSlice(keys)))
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				name, _ := json.Marshal(k)
				parts = append(parts, string(name)+" : "+walk(object[k]))
			}
			return "{ " + strings.Join(parts, " , ") + " }"
		}
		var array []json.RawMessage
		if err := json.Unmarshal(raw, &array); err == nil {
			parts := make([]string, 0, len(array))
			for _, item := range array {
				parts = append(parts, walk(item))
			}
			return "[ " + strings.Join(parts, " , ") + " ]"
		}
		return string(raw)
	}
	return walk(json.RawMessage(text))
}

func TestReviewIntegration_WriteBodyAmbiguousCreate(t *testing.T) {
	fake := newTestIntegrationFake(t)
	fake.override = func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
		if r.Method == "POST" {
			return 500, `{"ok":false,"message":"boom"}`, nil, true
		}
		return 0, "", nil, false
	}
	fake.add(testIntegrationID, map[string]any{"installationAppType": "kafka"}) // exists by now, whoever wrote it
	p := newTestIntegrationProbe(t, fake)
	core := p.core()
	config := p.resource(testIntegrationConfig(testIntegrationID, nil))
	apply := core.applyConfig(config)
	if got := fake.methodString(); got != "POST,GET" {
		t.Fatalf("after a 5xx: one POST and one GET by key, got %s", got)
	}
	if len(testIntegrationDiags(apply.Diagnostics, tfprotov6.DiagnosticSeverityError, "Integration may have been created")) != 1 {
		t.Fatalf("diagnostics: %v", testIntegrationSummaries(apply.Diagnostics))
	}
	if !p.isNull(core.state) {
		t.Fatal("no state: a GET proves existence, not ownership")
	}
}

func TestReviewIntegration_CreateAccepted(t *testing.T) {
	t.Run("202 waits until the integration is up", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.createStatus = 202
		fake.hidden[testIntegrationID] = 1
		fake.statuses[testIntegrationID] = []string{"Creating", "Running"}
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, nil))).Diagnostics)
		if status, _ := p.str(core.state, "status"); status != "Running" {
			t.Fatalf("state comes from the last GET: status %q", status)
		}
	})
	t.Run("an error status ends the wait with Port's message and tracks the object", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.createStatus = 202
		fake.statuses[testIntegrationID] = []string{"Error"}
		fake.message = "cannot reach the tool"
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		apply := core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, nil)))
		if !testIntegrationHasError(apply.Diagnostics) || !strings.Contains(strings.Join(testIntegrationSummaries(apply.Diagnostics), " "), "cannot reach the tool") {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(apply.Diagnostics))
		}
		if p.isNull(core.state) {
			t.Fatal("the integration exists, so Terraform tracks it (tainted)")
		}
	})
	t.Run("never found within the bound records the accepted integration as tainted", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.createStatus = 202
		fake.hidden[testIntegrationID] = 1000
		p := newTestIntegrationProbe(t, fake)
		integrationCreateWaitTimeout = 30 * time.Millisecond
		core := p.core()
		apply := core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, nil)))
		if !testIntegrationHasError(apply.Diagnostics) || !strings.Contains(strings.Join(testIntegrationSummaries(apply.Diagnostics), " "), testIntegrationID) {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(apply.Diagnostics))
		}
		if p.isNull(core.state) {
			t.Fatal("Port accepted the POST, so the integration exists and is recorded")
		}
	})
	t.Run("201 never waits on status", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.statuses[testIntegrationID] = []string{"Creating"}
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, nil))).Diagnostics)
		if status, _ := p.str(core.state, "status"); status != "Creating" {
			t.Fatalf("status: %q", status)
		}
	})
}

func testIntegrationOwnedConfig(t *testing.T) map[string]any {
	return testIntegrationConfig(testIntegrationID, map[string]any{
		"create_port_resources_origin": "Empty",
		"title":                        "Example",
		"version":                      "1.33.7",
		"pinned_version":               "1.33.7",
		"spec":                         testIntegrationJSON(t, map[string]any{"appSpec": map[string]any{"scheduledResyncInterval": "1h"}}),
		"config":                       testIntegrationJSON(t, testIntegrationMapping),
		"changelog_destination":        map[string]any{"type": "WEBHOOK", "url": "https://example.com/hook", "agent": true},
	})
}

func TestReviewIntegration_UpdateAccepted(t *testing.T) {
	update := func(t *testing.T, patchStatus int, statuses []string) (*testIntegrationProbe, *testIntegrationCore, map[string]any, *testIntegrationFake) {
		fake := newTestIntegrationFake(t)
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		cfg := testIntegrationOwnedConfig(t)
		testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(cfg)).Diagnostics)
		fake.patchStatus = patchStatus
		fake.statuses[testIntegrationID] = statuses
		cfg["spec"] = testIntegrationJSON(t, map[string]any{"appSpec": map[string]any{"scheduledResyncInterval": "2h"}})
		fake.reset()
		return p, core, cfg, fake
	}
	t.Run("202 waits until Running", func(t *testing.T) {
		p, core, cfg, fake := update(t, 202, []string{"Updating", "Running"})
		testIntegrationNoErrors(t, "update", core.applyConfig(p.resource(cfg)).Diagnostics)
		testIntegrationBodyEquals(t, "body", fake.bodies("PATCH")[0], map[string]any{"spec": map[string]any{"appSpec": map[string]any{"scheduledResyncInterval": "2h"}}})
		if status, _ := p.str(core.state, "status"); status != "Running" {
			t.Fatalf("status: %q", status)
		}
	})
	t.Run("200 never waits", func(t *testing.T) {
		p, core, cfg, fake := update(t, 200, []string{"Updating"})
		testIntegrationNoErrors(t, "update", core.applyConfig(p.resource(cfg)).Diagnostics)
		if got := fake.methodString(); got != "PATCH,GET" {
			t.Fatalf("requests: %s", got)
		}
	})
	t.Run("an error status is an error and the state follows the latest read", func(t *testing.T) {
		p, core, cfg, fake := update(t, 202, []string{"Error"})
		fake.message = "sync failed"
		apply := core.applyConfig(p.resource(cfg))
		if !testIntegrationHasError(apply.Diagnostics) || !strings.Contains(strings.Join(testIntegrationSummaries(apply.Diagnostics), " "), "sync failed") {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(apply.Diagnostics))
		}
		if got := p.doc(core.state, "spec")["appSpec"].(map[string]any)["scheduledResyncInterval"]; got != "2h" {
			t.Fatalf("the PATCH was applied, so the state holds the latest read: %v", got)
		}
		// The record is the new one: the same configuration plans nothing.
		fake.statuses[testIntegrationID] = nil
		if plan := core.plan(p.resource(cfg)); !core.noop(plan) {
			t.Fatal("the new record and state must plan no change")
		}
	})

	// P2 C4: the PATCH was accepted but no readback is available. State = planned values (unknowns null), the new
	// ownership record, an error naming the integration. After a PATCH that sent nothing the prior state stays.
	failReadback := func(fake *testIntegrationFake, status int, afterPatch bool) {
		patched := false
		fake.override = func(r testIntegrationRequest, _ int) (int, string, map[string]string, bool) {
			if r.Method == "PATCH" {
				patched = true
			}
			if r.Method == "GET" && (patched || !afterPatch) {
				return status, `{"ok":false,"error":"failed","message":"readback failed"}`, nil, true
			}
			return 0, "", nil, false
		}
	}
	for _, tc := range []struct {
		name        string
		patchStatus int
		getStatus   int
	}{
		{"PATCH 200 then the readback GET 503 three times", 200, 503},
		{"PATCH 202 then GET 403 during the wait", 202, 403},
	} {
		t.Run(tc.name+" keeps the planned values and the new record", func(t *testing.T) {
			p, core, cfg, fake := update(t, tc.patchStatus, nil)
			// A newly managed config key and a changed title: both are sent, so both are owned afterwards.
			cfg["title"] = "Renamed"
			cfg["config"] = testIntegrationJSON(t, map[string]any{"resources": testIntegrationMapping["resources"], "deleteDependentEntities": true})
			failReadback(fake, tc.getStatus, true)
			apply := core.applyConfig(p.resource(cfg))
			if !testIntegrationHasError(apply.Diagnostics) || !strings.Contains(strings.Join(testIntegrationSummaries(apply.Diagnostics), " "), testIntegrationID) {
				t.Fatalf("an error naming the integration: %v", testIntegrationSummaries(apply.Diagnostics))
			}
			if fake.count("PATCH") != 1 {
				t.Fatalf("one PATCH: %s", fake.methodString())
			}
			if apply.NewState == nil || p.isNull(core.state) {
				t.Fatal("the PATCH was accepted, so the state is kept")
			}
			if title, _ := p.str(core.state, "title"); title != "Renamed" {
				t.Fatalf("state holds the planned title, never the prior one: %q", title)
			}
			if got := p.doc(core.state, "spec")["appSpec"].(map[string]any)["scheduledResyncInterval"]; got != "2h" {
				t.Fatalf("state holds the planned owned spec key: %v", got)
			}
			if got := p.doc(core.state, "config")["deleteDependentEntities"]; got != true {
				t.Fatalf("state holds the planned new config key: %v", got)
			}
			testIntegrationNoUnknown(t, p, core.state)
			if len(apply.Private) == 0 {
				t.Fatal("the ownership record is written")
			}
			// The record is the new one: a refresh against a working Port keeps the newly managed key in state.
			fake.override = nil
			testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
			if got := p.doc(core.state, "config")["deleteDependentEntities"]; got != true {
				t.Fatalf("the refresh keeps the newly managed key: %v", got)
			}
			if title, _ := p.str(core.state, "title"); title != "Renamed" {
				t.Fatalf("the refresh reads Port's title: %q", title)
			}
		})
	}
	t.Run("a readback failure after nothing was sent keeps the prior state and record", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		cfg := testIntegrationOwnedConfig(t)
		testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(cfg)).Diagnostics)
		priorState, priorPrivate := core.state, core.private
		cfg["config"] = testIntegrationReverseJSON(t, testIntegrationJSON(t, testIntegrationMapping))
		plan := core.plan(p.resource(cfg))
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		fake.reset()
		failReadback(fake, 503, false)
		apply := core.apply(plan, p.resource(cfg))
		if !testIntegrationHasError(apply.Diagnostics) {
			t.Fatalf("the readback failed: %v", testIntegrationSummaries(apply.Diagnostics))
		}
		if fake.count("PATCH") != 0 {
			t.Fatalf("nothing to send: %s", fake.methodString())
		}
		testIntegrationEqualValues(t, p, "prior state", priorState, core.state)
		if string(core.private) != string(priorPrivate) {
			t.Fatal("the prior record stays")
		}
	})
}

func TestReviewIntegration_DeleteAccepted(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		linger int
	}{"202 then Deleting then gone": {202, 2}, "200 then gone": {200, 0}} {
		fake := newTestIntegrationFake(t)
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		testIntegrationNoErrors(t, name, core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, nil))).Diagnostics)
		fake.deleteStatus, fake.deleteLinger = tc.status, tc.linger
		fake.reset()
		testIntegrationNoErrors(t, name, core.destroy().Diagnostics)
		if fake.item(testIntegrationID) != nil {
			t.Fatalf("%s: the integration still exists", name)
		}
		if fake.count("DELETE") != 1 {
			t.Fatalf("%s: requests %s", name, fake.methodString())
		}
	}
}

func TestReviewIntegration_ImportOwnership(t *testing.T) {
	// P3 (V-P10): an imported document is Port's whole document; once configured it is owned whole.
	seed := func(fake *testIntegrationFake) {
		fake.add(testIntegrationID, map[string]any{
			"installationAppType": "kafka", "installationType": "OnPrem",
			"config": map[string]any{"resources": testIntegrationMapping["resources"], "deleteDependentEntities": true},
			"spec":   map[string]any{"appSpec": map[string]any{"x": float64(1)}},
		})
	}
	setup := func(t *testing.T) (*testIntegrationProbe, *testIntegrationCore, *testIntegrationFake) {
		fake := newTestIntegrationFake(t)
		seed(fake)
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		core.importIntegration(testIntegrationID, false)
		return p, core, fake
	}
	resourcesOnly := func(t *testing.T, resources any) map[string]any {
		return testIntegrationConfig(testIntegrationID, map[string]any{"config": testIntegrationJSON(t, map[string]any{"resources": resources})})
	}

	t.Run("import stores both whole documents", func(t *testing.T) {
		p, core, _ := setup(t)
		if doc := p.doc(core.state, "config"); doc["deleteDependentEntities"] != true || doc["resources"] == nil {
			t.Fatalf("import stores Port's whole config: %v", doc)
		}
		if doc := p.doc(core.state, "spec"); doc["appSpec"].(map[string]any)["x"] != float64(1) {
			t.Fatalf("import stores Port's whole spec: %v", doc)
		}
	})

	t.Run("a configured config is sent whole, an unconfigured spec is never sent", func(t *testing.T) {
		p, core, fake := setup(t)
		config := p.resource(resourcesOnly(t, testIntegrationMapping["resources"]))
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		if core.noop(plan) {
			t.Fatal("the state holds a key the configuration lacks, so the plan is an update")
		}
		if len(core.replaces(plan)) != 0 {
			t.Fatalf("replace: %v", core.replaces(plan))
		}
		fake.reset()
		testIntegrationNoErrors(t, "apply", core.apply(plan, config).Diagnostics)
		if bodies := fake.bodies("PATCH"); len(bodies) != 1 {
			t.Fatalf("one PATCH of the whole configured config: %v", bodies)
		} else {
			testIntegrationBodyEquals(t, "patch", bodies[0], map[string]any{"config": map[string]any{"resources": testIntegrationMapping["resources"]}})
		}
		stored := fake.item(testIntegrationID)
		if _, ok := stored["config"].(map[string]any)["deleteDependentEntities"]; ok {
			t.Fatalf("the key the configuration lacks left Port: %v", stored["config"])
		}
		if spec, _ := json.Marshal(stored["spec"]); string(spec) != `{"appSpec":{"x":1}}` {
			t.Fatalf("spec was never sent: %s", spec)
		}
		for _, r := range fake.log() {
			if strings.Contains(r.Body, "appSpec") {
				t.Fatalf("a request names spec: %+v", r)
			}
		}
		doc := p.doc(core.state, "config")
		if _, ok := doc["deleteDependentEntities"]; ok || len(doc) != 1 {
			t.Fatalf("state config is the configured document: %v", doc)
		}
		if v := p.attrs(core.state)["spec"]; !v.IsNull() || !v.IsFullyKnown() {
			t.Fatalf("an unconfigured spec is a known null after the first apply: %s", v)
		}
		if plan := core.plan(config); !core.noop(plan) {
			t.Fatal("the next plan is empty")
		}
		// Port adds a spec key out of band: spec is not tracked, so Read keeps it null and the plan stays empty.
		fake.mutate(testIntegrationID, func(obj map[string]any) { obj["spec"].(map[string]any)["appSpec"].(map[string]any)["y"] = "later" })
		testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
		if v := p.attrs(core.state)["spec"]; !v.IsNull() {
			t.Fatalf("spec stays null: %s", v)
		}
		if plan := core.plan(config); !core.noop(plan) {
			t.Fatal("the plan stays empty")
		}
	})

	t.Run("a configuration equal to the whole imported config plans nothing", func(t *testing.T) {
		p, core, fake := setup(t)
		equal := testIntegrationConfig(testIntegrationID, map[string]any{
			"config": testIntegrationJSON(t, map[string]any{"resources": testIntegrationMapping["resources"], "deleteDependentEntities": true}),
		})
		config := p.resource(equal)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		if !core.noop(plan) {
			t.Fatal("the plan must be empty")
		}
		testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
		if plan := core.plan(config); !core.noop(plan) {
			t.Fatal("the next refresh and plan stay empty")
		}
		if fake.count("PATCH") != 0 {
			t.Fatalf("no PATCH: %s", fake.methodString())
		}
	})

	t.Run("create_port_resources_origin configured on import is an in-place change", func(t *testing.T) {
		p, core, fake := setup(t)
		cfg := testIntegrationConfig(testIntegrationID, map[string]any{
			"create_port_resources_origin": "Empty",
			"config":                       testIntegrationJSON(t, map[string]any{"resources": testIntegrationMapping["resources"], "deleteDependentEntities": true}),
		})
		config := p.resource(cfg)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		if len(core.replaces(plan)) != 0 {
			t.Fatalf("replace: %v", core.replaces(plan))
		}
		fake.reset()
		testIntegrationNoErrors(t, "apply", core.apply(plan, config).Diagnostics)
		if fake.count("PATCH") != 0 || fake.count("POST") != 0 {
			t.Fatalf("requests: %s", fake.methodString())
		}
		if origin, _ := p.str(core.state, "create_port_resources_origin"); origin != "Empty" {
			t.Fatalf("origin: %q", origin)
		}
	})
}

// ---- V-P11 .. V-P19

func testIntegrationAttrDiags(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, attribute, summary string) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == severity && strings.Contains(d.Summary, summary) && d.Attribute != nil && strings.Contains(d.Attribute.String(), attribute) {
			out = append(out, d)
		}
	}
	return out
}

func testIntegrationOwnedKeys(t *testing.T) map[string]any {
	return testIntegrationConfig(testIntegrationID, map[string]any{
		"create_port_resources_origin": "Empty",
		"title":                        "Example",
		"version":                      "1.33.7",
		"pinned_version":               "1.33.7",
		"spec":                         testIntegrationJSON(t, map[string]any{"appSpec": map[string]any{"a": "1", "b": "2"}}),
		"config":                       testIntegrationJSON(t, map[string]any{"resources": testIntegrationMapping["resources"], "enableMergeEntity": true}),
		"changelog_destination":        map[string]any{"type": "WEBHOOK", "url": "https://example.com/hook", "agent": true},
	})
}

func testIntegrationCreated(t *testing.T, cfg map[string]any) (*testIntegrationProbe, *testIntegrationCore, *testIntegrationFake) {
	t.Helper()
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	core := p.core()
	testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(cfg)).Diagnostics)
	fake.reset()
	return p, core, fake
}

func testIntegrationCopy(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		out[k] = v
	}
	return out
}

func TestReviewIntegration_OwnedKeyRemoval(t *testing.T) {
	t.Run("a key removed inside a configured document is sent whole, a removed document is refused", func(t *testing.T) {
		// P3 (V-P11): the P2 per-key refusal is withdrawn; the whole document cannot be removed.
		base := testIntegrationOwnedKeys(t)
		p, core, fake := testIntegrationCreated(t, base)
		specWithout := map[string]any{"appSpec": map[string]any{"a": "1"}}
		configWithout := map[string]any{"resources": testIntegrationMapping["resources"]}

		cfg := testIntegrationCopy(base)
		cfg["config"] = testIntegrationJSON(t, configWithout)
		config := p.resource(cfg)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan without an owned config key", plan.Diagnostics)
		testIntegrationNoErrors(t, "apply without an owned config key", core.apply(plan, config).Diagnostics)
		testIntegrationBodyEquals(t, "patch", fake.bodies("PATCH")[0], map[string]any{"config": configWithout})
		if _, ok := fake.item(testIntegrationID)["config"].(map[string]any)["enableMergeEntity"]; ok {
			t.Fatal("the key left Port")
		}

		fake.reset()
		cfg["spec"] = testIntegrationJSON(t, specWithout)
		config = p.resource(cfg)
		plan = core.plan(config)
		testIntegrationNoErrors(t, "plan without an owned spec key", plan.Diagnostics)
		testIntegrationNoErrors(t, "apply without an owned spec key", core.apply(plan, config).Diagnostics)
		testIntegrationBodyEquals(t, "spec patch", fake.bodies("PATCH")[0], map[string]any{"spec": specWithout})

		fake.reset()
		for name, tc := range map[string]struct {
			change    func(cfg map[string]any)
			attribute string
			summary   string
		}{
			"whole spec":   {func(cfg map[string]any) { delete(cfg, "spec") }, "spec", "Removing a managed document is not supported"},
			"whole config": {func(cfg map[string]any) { delete(cfg, "config") }, "config", "Removing a managed document is not supported"},
			"changelog":    {func(cfg map[string]any) { delete(cfg, "changelog_destination") }, "changelog_destination", "Removing a managed key is not supported"},
		} {
			next := testIntegrationCopy(cfg)
			tc.change(next)
			plan := core.plan(p.resource(next))
			found := testIntegrationAttrDiags(plan.Diagnostics, tfprotov6.DiagnosticSeverityError, tc.attribute, tc.summary)
			if len(found) != 1 || !strings.Contains(found[0].Detail, tc.attribute) {
				t.Fatalf("%s: diagnostics %v", name, testIntegrationSummaries(plan.Diagnostics))
			}
		}
		if len(fake.log()) != 0 {
			t.Fatalf("a refused plan sends nothing: %v", fake.log())
		}
	})

	t.Run("an owned config that is {} cannot be removed either", func(t *testing.T) {
		base := testIntegrationConfig(testIntegrationID, map[string]any{
			"create_port_resources_origin": "Empty",
			"config":                       "{}",
			"spec":                         "{}",
		})
		p, core, fake := testIntegrationCreated(t, base)
		for _, attribute := range []string{"config", "spec"} {
			cfg := testIntegrationCopy(base)
			delete(cfg, attribute)
			plan := core.plan(p.resource(cfg))
			if len(testIntegrationAttrDiags(plan.Diagnostics, tfprotov6.DiagnosticSeverityError, attribute, "Removing a managed document is not supported")) != 1 {
				t.Fatalf("%s: %v", attribute, testIntegrationSummaries(plan.Diagnostics))
			}
		}
		if len(fake.log()) != 0 {
			t.Fatalf("a refused plan sends nothing: %v", fake.log())
		}
	})

	t.Run("an owned title and pinned_version removed send null, version sends nothing", func(t *testing.T) {
		base := testIntegrationOwnedKeys(t)
		p, core, fake := testIntegrationCreated(t, base)
		cfg := testIntegrationCopy(base)
		delete(cfg, "title")
		delete(cfg, "pinned_version")
		delete(cfg, "version")
		config := p.resource(cfg)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		planned := p.attrs(plan.PlannedState)
		for _, name := range []string{"title", "pinned_version", "version"} {
			if planned[name].IsKnown() {
				t.Fatalf("%s must plan as unknown after its removal: %s", name, planned[name])
			}
		}
		testIntegrationNoErrors(t, "apply", core.apply(plan, config).Diagnostics)
		if got := fake.methodString(); got != "PATCH,GET" {
			t.Fatalf("requests: %s", got)
		}
		testIntegrationBodyEquals(t, "body", fake.bodies("PATCH")[0], map[string]any{"title": nil, "pinnedVersion": nil})
	})

	t.Run("version removed alone sends nothing", func(t *testing.T) {
		base := testIntegrationOwnedKeys(t)
		p, core, fake := testIntegrationCreated(t, base)
		cfg := testIntegrationCopy(base)
		delete(cfg, "version")
		config := p.resource(cfg)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		testIntegrationNoErrors(t, "apply", core.apply(plan, config).Diagnostics)
		if got := fake.methodString(); got != "GET" {
			t.Fatalf("requests: %s", got)
		}
	})

	t.Run("destroy and replace plans are never refused", func(t *testing.T) {
		base := testIntegrationOwnedKeys(t)
		p, core, _ := testIntegrationCreated(t, base)
		resp, err := p.server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
			TypeName: testIntegrationType, PriorState: core.state, ProposedNewState: p.resource(nil), Config: p.resource(nil),
			PriorPrivate: core.private, PriorIdentity: core.identity,
		})
		if err != nil {
			t.Fatal(err)
		}
		testIntegrationNoErrors(t, "destroy plan", resp.Diagnostics)

		cfg := testIntegrationCopy(base)
		cfg["installation_app_type"] = "gitlab-v2"
		delete(cfg, "config")
		delete(cfg, "spec")
		plan := core.plan(p.resource(cfg))
		testIntegrationNoErrors(t, "replace plan", plan.Diagnostics)
		if len(core.replaces(plan)) == 0 {
			t.Fatal("a changed installation_app_type replaces")
		}
	})
}

func TestReviewIntegration_Conflict(t *testing.T) {
	// P3 (V-P12): the name is kept, and the test asserts that no conflict rule exists. A difference in an owned
	// document is drift, never an error, and no GET precedes the PATCH.
	resources := testIntegrationMapping["resources"]
	base := testIntegrationConfig(testIntegrationID, map[string]any{
		"create_port_resources_origin": "Empty",
		"config":                       testIntegrationJSON(t, map[string]any{"resources": resources}),
	})
	withConfig := func(config map[string]any) map[string]any {
		out := testIntegrationCopy(base)
		out["config"] = testIntegrationJSON(t, config)
		return out
	}
	t.Run("another writer's value is overwritten without a conflict", func(t *testing.T) {
		p, core, fake := testIntegrationCreated(t, base)
		fake.mutate(testIntegrationID, func(obj map[string]any) { obj["config"].(map[string]any)["deleteDependentEntities"] = false })
		cfg := withConfig(map[string]any{"resources": resources, "deleteDependentEntities": true})
		config := p.resource(cfg)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		if core.noop(plan) {
			t.Fatal("the configuration adds a key: the plan is an Update")
		}
		fake.reset()
		apply := core.apply(plan, config)
		testIntegrationNoErrors(t, "apply", apply.Diagnostics)
		if len(testIntegrationDiags(apply.Diagnostics, tfprotov6.DiagnosticSeverityError, "Key already set in Port")) != 0 {
			t.Fatal("no conflict rule exists")
		}
		if methods := fake.methods(); len(methods) == 0 || methods[0] != "PATCH" {
			t.Fatalf("the first request of the apply is the PATCH (no GET before it): %s", fake.methodString())
		}
		testIntegrationBodyEquals(t, "patch", fake.bodies("PATCH")[0], map[string]any{"config": map[string]any{"resources": resources, "deleteDependentEntities": true}})
		if got := fake.item(testIntegrationID)["config"].(map[string]any)["deleteDependentEntities"]; got != true {
			t.Fatalf("Port holds the configured value: %v", got)
		}
		doc := p.doc(core.state, "config")
		if doc["deleteDependentEntities"] != true {
			t.Fatalf("state is the configured document: %v", doc)
		}
		if next := core.plan(config); !core.noop(next) {
			t.Fatal("the next plan is empty")
		}
	})
	t.Run("a configuration equal to what Port holds plans nothing and sends nothing", func(t *testing.T) {
		p, core, fake := testIntegrationCreated(t, base)
		fake.mutate(testIntegrationID, func(obj map[string]any) { obj["config"].(map[string]any)["deleteDependentEntities"] = false })
		testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
		cfg := withConfig(map[string]any{"resources": resources, "deleteDependentEntities": false})
		config := p.resource(cfg)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		fake.reset()
		testIntegrationNoErrors(t, "apply", core.apply(plan, config).Diagnostics)
		if fake.count("PATCH") != 0 {
			t.Fatalf("an equal document sends nothing: %v", fake.bodies("PATCH"))
		}
		if next := core.plan(config); !core.noop(next) {
			t.Fatal("the next plan is empty")
		}
	})
}

func TestReviewIntegration_ReplaceOrUpdate(t *testing.T) {
	base := testIntegrationConfig(testIntegrationID, map[string]any{"title": "Example"})
	typed := testIntegrationCopy(base)
	typed["installation_type"] = "OnPrem"
	withOrigin := testIntegrationCopy(base)
	withOrigin["create_port_resources_origin"] = "Empty"
	for name, tc := range map[string]struct {
		created map[string]any
		change  func(cfg map[string]any)
		replace string // the attribute named in the replace, or "" for an update
	}{
		"title change with installation_type unset is an update": {base, func(c map[string]any) { c["title"] = "Other" }, ""},
		"installation_app_type change replaces":                  {base, func(c map[string]any) { c["installation_app_type"] = "gitlab-v2" }, "installation_app_type"},
		"installation_id change replaces":                        {base, func(c map[string]any) { c["installation_id"] = "other-integration" }, "installation_id"},
		"installation_type change replaces":                      {typed, func(c map[string]any) { c["installation_type"] = "Saas" }, "installation_type"},
		"origin Empty to Port replaces":                          {withOrigin, func(c map[string]any) { c["create_port_resources_origin"] = "Port" }, "create_port_resources_origin"},
		"origin added after a create without it replaces":        {base, func(c map[string]any) { c["create_port_resources_origin"] = "Empty" }, "create_port_resources_origin"},
		"origin removed is an update":                            {withOrigin, func(c map[string]any) { delete(c, "create_port_resources_origin") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p, core, fake := testIntegrationCreated(t, tc.created)
			cfg := testIntegrationCopy(tc.created)
			tc.change(cfg)
			config := p.resource(cfg)
			plan := core.plan(config)
			testIntegrationNoErrors(t, "plan", plan.Diagnostics)
			replaces := strings.Join(core.replaces(plan), " ")
			if tc.replace == "" && replaces != "" || tc.replace != "" && !strings.Contains(replaces, tc.replace) {
				t.Fatalf("replace paths %q, want %q", replaces, tc.replace)
			}
			if len(fake.log()) != 0 {
				t.Fatalf("a plan sends nothing: %v", fake.log())
			}
			if tc.replace == "" && name == "origin removed is an update" {
				fake.reset()
				testIntegrationNoErrors(t, "apply", core.apply(plan, config).Diagnostics)
				if fake.count("PATCH") != 0 || fake.count("POST") != 0 || fake.count("DELETE") != 0 {
					t.Fatalf("removing the origin sends no write: %s", fake.methodString())
				}
				if _, ok := p.str(core.state, "create_port_resources_origin"); ok {
					t.Fatal("origin is null in state")
				}
			}
		})
	}
	t.Run("a replacement deletes and creates with the new values", func(t *testing.T) {
		p, core, fake := testIntegrationCreated(t, base)
		cfg := testIntegrationCopy(base)
		cfg["installation_app_type"] = "gitlab-v2"
		config := p.resource(cfg)
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		if destroy := core.destroy(); testIntegrationHasError(destroy.Diagnostics) {
			t.Fatal(testIntegrationSummaries(destroy.Diagnostics))
		}
		core.state, core.private, core.identity = p.resource(nil), nil, nil
		testIntegrationNoErrors(t, "create", core.applyConfig(config).Diagnostics)
		if got := fake.methodString(); !strings.Contains(got, "DELETE") || !strings.Contains(got, "POST") {
			t.Fatalf("requests: %s", got)
		}
		if kind, _ := p.str(core.state, "installation_app_type"); kind != "gitlab-v2" {
			t.Fatalf("installation_app_type: %q", kind)
		}
	})
}

func TestReviewIntegration_CreatePortResourcesOrigin(t *testing.T) {
	for _, origin := range []string{"Empty", "Port"} {
		fake := newTestIntegrationFake(t)
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		testIntegrationNoErrors(t, origin, core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, map[string]any{"create_port_resources_origin": origin}))).Diagnostics)
		testIntegrationBodyEquals(t, origin, fake.bodies("POST")[0], map[string]any{
			"installationId": testIntegrationID, "installationAppType": "kafka", "createPortResourcesOrigin": origin,
		})
		if got, _ := p.str(core.state, "create_port_resources_origin"); got != origin {
			t.Fatalf("state origin %q", got)
		}
		// A refresh and a later update keep the value although Port never returns it.
		testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
		if got, _ := p.str(core.state, "create_port_resources_origin"); got != origin {
			t.Fatalf("origin after refresh %q", got)
		}
	}
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	validated, err := p.server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: testIntegrationType, Config: p.resource(testIntegrationConfig(testIntegrationID, map[string]any{"create_port_resources_origin": "Everything"})),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !testIntegrationHasError(validated.Diagnostics) {
		t.Fatal("an unknown origin value must be rejected at validate")
	}
}

func TestReviewIntegration_ConfigOnCreate(t *testing.T) {
	cfgJSON := testIntegrationJSON(t, testIntegrationMapping)
	for name, tc := range map[string]struct {
		extra map[string]any
		fails bool
	}{
		"config without origin":    {map[string]any{"config": cfgJSON}, true},
		"config with origin Port":  {map[string]any{"config": cfgJSON, "create_port_resources_origin": "Port"}, true},
		"config with origin Empty": {map[string]any{"config": cfgJSON, "create_port_resources_origin": "Empty"}, false},
		"no config without origin": {map[string]any{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newTestIntegrationFake(t)
			p := newTestIntegrationProbe(t, fake)
			plan := p.core().plan(p.resource(testIntegrationConfig(testIntegrationID, tc.extra)))
			found := testIntegrationAttrDiags(plan.Diagnostics, tfprotov6.DiagnosticSeverityError, "config", "create_port_resources_origin")
			if tc.fails != (len(found) == 1) || tc.fails && !strings.Contains(found[0].Detail, "create_port_resources_origin") {
				t.Fatalf("diagnostics: %v", testIntegrationSummaries(plan.Diagnostics))
			}
		})
	}
	t.Run("config added in a second apply needs no origin", func(t *testing.T) {
		p, core, fake := testIntegrationCreated(t, testIntegrationConfig(testIntegrationID, nil))
		testIntegrationNoErrors(t, "update", core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, map[string]any{"config": cfgJSON}))).Diagnostics)
		testIntegrationBodyEquals(t, "body", fake.bodies("PATCH")[0], map[string]any{"config": testIntegrationMapping})
	})
}

func TestReviewIntegration_SpecValidate(t *testing.T) {
	saasSpec := map[string]any{"integrationSpec": map[string]any{"url": "https://example.com"}}
	validations := func(fake *testIntegrationFake) []testIntegrationRequest {
		var out []testIntegrationRequest
		for _, r := range fake.log() {
			if strings.HasSuffix(r.Path, "/spec/validate") {
				out = append(out, r)
			}
		}
		return out
	}
	plan := func(t *testing.T, fake *testIntegrationFake, cfg map[string]any) *tfprotov6.PlanResourceChangeResponse {
		p := newTestIntegrationProbe(t, fake)
		return p.core().plan(p.resource(cfg))
	}
	saas := testIntegrationConfig(testIntegrationID, map[string]any{"installation_type": "Saas", "spec": testIntegrationJSON(t, saasSpec)})
	t.Run("Saas sends the full validation body", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		resp := plan(t, fake, saas)
		testIntegrationNoErrors(t, "plan", resp.Diagnostics)
		got := validations(fake)
		if len(got) != 1 || got[0].Method != "POST" || got[0].Path != "/v1/integration/kafka/spec/validate" {
			t.Fatalf("requests: %v", got)
		}
		testIntegrationBodyEquals(t, "body", got[0].Body, map[string]any{
			"installationId": testIntegrationID, "installationType": "Saas", "validationMode": "full", "spec": saasSpec,
			"options": map[string]any{"skipSecretExistenceCheck": true},
		})
	})
	t.Run("SaasOAuth2 validates the appSpec", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		appSpec := map[string]any{"appSpec": map[string]any{"scheduledResyncInterval": "1h"}}
		resp := plan(t, fake, testIntegrationConfig(testIntegrationID, map[string]any{"installation_type": "SaasOAuth2", "spec": testIntegrationJSON(t, appSpec)}))
		testIntegrationNoErrors(t, "plan", resp.Diagnostics)
		got := validations(fake)
		if len(got) != 1 {
			t.Fatalf("requests: %v", got)
		}
		testIntegrationBodyEquals(t, "body", got[0].Body, map[string]any{
			"installationId": testIntegrationID, "installationType": "SaasOAuth2", "validationMode": "appSpec", "spec": appSpec,
		})
	})
	reject := func(status int, body string) func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
		return func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
			if strings.HasSuffix(r.Path, "/spec/validate") {
				return status, body, nil, true
			}
			return 0, "", nil, false
		}
	}
	for name, tc := range map[string]struct {
		status int
		body   string
		error  bool
		text   string
	}{
		"ok false is a plan error": {200, `{"ok":false,"message":"spec.integrationSpec.url is invalid"}`, true, "spec.integrationSpec.url is invalid"},
		"400 is a plan error":      {400, `{"ok":false,"message":"bad spec"}`, true, "bad spec"},
		"404 is a warning":         {404, `{"ok":false,"message":"no such app"}`, false, "no such app"},
		"500 is a warning":         {500, `{"ok":false,"message":"boom"}`, false, "boom"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newTestIntegrationFake(t)
			fake.override = reject(tc.status, tc.body)
			resp := plan(t, fake, saas)
			if testIntegrationHasError(resp.Diagnostics) != tc.error {
				t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
			}
			joined := strings.Join(testIntegrationSummaries(resp.Diagnostics), " ")
			if !strings.Contains(joined, tc.text) {
				t.Fatalf("diagnostics lack Port's message: %s", joined)
			}
			if !tc.error && len(testIntegrationDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "Could not validate")) != 1 {
				t.Fatalf("diagnostics: %s", joined)
			}
			if len(validations(fake)) != 1 {
				t.Fatalf("the validation is sent once: %v", validations(fake))
			}
		})
	}
	t.Run("no validation for OnPrem, without spec, without integrationSpec or on update", func(t *testing.T) {
		for name, cfg := range map[string]map[string]any{
			"OnPrem":  testIntegrationConfig(testIntegrationID, map[string]any{"installation_type": "OnPrem", "spec": testIntegrationJSON(t, saasSpec)}),
			"no spec": testIntegrationConfig(testIntegrationID, map[string]any{"installation_type": "Saas"}),
			"no integrationSpec": testIntegrationConfig(testIntegrationID, map[string]any{"installation_type": "Saas",
				"spec": testIntegrationJSON(t, map[string]any{"appSpec": map[string]any{"a": "b"}})}),
			"type unset": testIntegrationConfig(testIntegrationID, map[string]any{"spec": testIntegrationJSON(t, saasSpec)}),
		} {
			fake := newTestIntegrationFake(t)
			testIntegrationNoErrors(t, name, plan(t, fake, cfg).Diagnostics)
			if got := validations(fake); len(got) != 0 {
				t.Fatalf("%s: %v", name, got)
			}
		}
		fake := newTestIntegrationFake(t)
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(saas)).Diagnostics)
		changed := testIntegrationCopy(saas)
		changed["spec"] = testIntegrationJSON(t, map[string]any{"integrationSpec": map[string]any{"url": "https://example.org"}})
		fake.reset()
		testIntegrationNoErrors(t, "update plan", core.plan(p.resource(changed)).Diagnostics)
		if got := validations(fake); len(got) != 0 {
			t.Fatalf("an update plan never validates: %v", got)
		}
	})
}

func TestReviewIntegration_WriteErrorAttribution(t *testing.T) {
	failing := func(method string, status int, body string) func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
		return func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
			if r.Method == method {
				return status, body, nil, true
			}
			return 0, "", nil, false
		}
	}
	create := func(t *testing.T, fake *testIntegrationFake, extra map[string]any) *tfprotov6.ApplyResourceChangeResponse {
		p := newTestIntegrationProbe(t, fake)
		return p.core().applyConfig(p.resource(testIntegrationConfig(testIntegrationID, extra)))
	}
	t.Run("a 422 names the attribute its details.path points at", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.override = failing("POST", 422, `{"ok":false,"error":"invalid_request","message":"body/config must be object","details":{"path":"/config"}}`)
		resp := create(t, fake, map[string]any{"create_port_resources_origin": "Empty", "title": "T", "config": testIntegrationJSON(t, testIntegrationMapping)})
		if len(testIntegrationAttrDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "config", "Port rejected the integration")) != 1 {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
		}
		if strings.Contains(strings.Join(testIntegrationSummaries(resp.Diagnostics), " "), "resources") {
			t.Fatal("a diagnostic never repeats the configuration")
		}
	})
	t.Run("a 422 that cannot be attributed lists the attributes sent", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.override = failing("POST", 422, `{"ok":false,"error":"invalid_request","message":"nope"}`)
		resp := create(t, fake, map[string]any{"title": "T", "version": "1.0.0"})
		joined := strings.Join(testIntegrationSummaries(resp.Diagnostics), " ")
		if !strings.Contains(joined, "Attributes sent") || !strings.Contains(joined, "installation_id") || !strings.Contains(joined, "title") {
			t.Fatalf("diagnostics: %s", joined)
		}
	})
	t.Run("a 409 says the integration already exists and how to import it", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.add(testIntegrationID, map[string]any{"installationAppType": "kafka"})
		resp := create(t, fake, nil)
		found := testIntegrationAttrDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "installation_id", "Integration already exists")
		if len(found) != 1 || !strings.Contains(found[0].Detail, "terraform import") {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
		}
		if fake.count("PATCH") != 0 || fake.count("DELETE") != 0 {
			t.Fatalf("requests: %s", fake.methodString())
		}
	})
	t.Run("a 403 mentions the admin role", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.override = failing("POST", 403, `{"ok":false,"error":"forbidden","message":"forbidden"}`)
		resp := create(t, fake, nil)
		if !strings.Contains(strings.Join(testIntegrationSummaries(resp.Diagnostics), " "), "admin") {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
		}
	})
	t.Run("a failed update keeps the prior state and the prior record", func(t *testing.T) {
		base := testIntegrationOwnedKeys(t)
		p, core, fake := testIntegrationCreated(t, base)
		before, beforePrivate := core.state, core.private
		fake.override = failing("PATCH", 422, `{"ok":false,"error":"invalid_request","message":"bad title","details":{"path":"/title"}}`)
		cfg := testIntegrationCopy(base)
		cfg["title"] = "Changed"
		apply := core.applyConfig(p.resource(cfg))
		if len(testIntegrationAttrDiags(apply.Diagnostics, tfprotov6.DiagnosticSeverityError, "title", "Port rejected")) != 1 {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(apply.Diagnostics))
		}
		testIntegrationEqualValues(t, p, "prior state", before, core.state)
		if string(beforePrivate) != string(core.private) {
			t.Fatalf("prior record: %s, now %s", beforePrivate, core.private)
		}
	})
	t.Run("a value Port stored differently is an attribute error and state keeps Port's value", func(t *testing.T) {
		fake := newTestIntegrationFake(t)
		fake.onCreate = func(obj map[string]any) { obj["title"] = "Normalised" }
		resp := create(t, fake, map[string]any{"title": "As configured"})
		if len(testIntegrationAttrDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "title", "Port stored a different value")) != 1 {
			t.Fatalf("diagnostics: %v", testIntegrationSummaries(resp.Diagnostics))
		}
		if resp.NewState == nil {
			t.Fatal("the integration exists, so the state is saved")
		}
	})
	t.Run("a config Port stored differently names each differing key and state keeps Port's document", func(t *testing.T) {
		// P3: the configured document and Port's are compared whole.
		fake := newTestIntegrationFake(t)
		fake.onCreate = func(obj map[string]any) {
			obj["config"] = map[string]any{"resources": testIntegrationMapping["resources"], "deleteDependentEntities": true}
		}
		p := newTestIntegrationProbe(t, fake)
		core := p.core()
		cfg := testIntegrationConfig(testIntegrationID, map[string]any{
			"create_port_resources_origin": "Empty", "config": testIntegrationJSON(t, map[string]any{"resources": testIntegrationMapping["resources"], "flag": true}),
		})
		resp := core.applyConfig(p.resource(cfg))
		var details []string
		for _, d := range testIntegrationAttrDiags(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "config", "Port stored a different value") {
			details = append(details, d.Detail)
		}
		joined := strings.Join(details, " ")
		if len(details) != 2 || !strings.Contains(joined, "config.deleteDependentEntities") || !strings.Contains(joined, "config.flag") {
			t.Fatalf("one error per differing key: %v", testIntegrationSummaries(resp.Diagnostics))
		}
		if doc := p.doc(core.state, "config"); doc["deleteDependentEntities"] != true || doc["flag"] != nil {
			t.Fatalf("state holds Port's document: %v", doc)
		}
	})
}

func TestReviewIntegration_DataSource(t *testing.T) {
	fake := newTestIntegrationFake(t)
	fake.add(testIntegrationID, map[string]any{
		"installationAppType": "kafka", "installationType": "OnPrem", "title": "Example",
		"config": map[string]any{"resources": testIntegrationMapping["resources"], "deleteDependentEntities": true},
		"spec":   map[string]any{"appSpec": map[string]any{"scheduledResyncInterval": "1h"}},
	})
	p := newTestIntegrationProbe(t, fake)
	read := func(id string) *tfprotov6.ReadDataSourceResponse {
		resp, err := p.server.ReadDataSource(t.Context(), &tfprotov6.ReadDataSourceRequest{
			TypeName: testIntegrationType, Config: p.dynamic(p.dsType, map[string]any{"installation_id": id}),
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := read(testIntegrationID)
	testIntegrationNoErrors(t, "read", resp.Diagnostics)
	state, err := resp.State.Unmarshal(p.dsType)
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := state.As(&attrs); err != nil {
		t.Fatal(err)
	}
	var kind, title, config string
	_ = attrs["installation_app_type"].As(&kind)
	_ = attrs["title"].As(&title)
	_ = attrs["config"].As(&config)
	if kind != "kafka" || title != "Example" || !strings.Contains(config, "deleteDependentEntities") {
		t.Fatalf("a data source returns every key Port holds: %v", attrs)
	}
	for _, r := range fake.log() {
		if r.Method != "GET" {
			t.Fatalf("a data source only reads: %+v", r)
		}
	}
	if missing := read("does-not-exist"); len(testIntegrationAttrDiags(missing.Diagnostics, tfprotov6.DiagnosticSeverityError, "installation_id", "Integration not found")) != 1 {
		t.Fatalf("diagnostics: %v", testIntegrationSummaries(missing.Diagnostics))
	}
	fake.override = func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
		return 200, `{"ok":true,"integration":{"installationId":"someone-else","installationAppType":"kafka"}}`, nil, true
	}
	if mismatched := read(testIntegrationID); !testIntegrationHasError(mismatched.Diagnostics) {
		t.Fatal("an answer for another installation id is an error")
	}
}

func TestReviewIntegration_NoNotificationRoutes(t *testing.T) {
	fake := newTestIntegrationFake(t)
	p := newTestIntegrationProbe(t, fake)
	schemas, err := p.server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, schema := range []*tfprotov6.Schema{schemas.ResourceSchemas[testIntegrationType], schemas.DataSourceSchemas[testIntegrationType]} {
		for _, attribute := range schema.Block.Attributes {
			if strings.Contains(attribute.Name, "notification") {
				t.Fatalf("attribute %s", attribute.Name)
			}
		}
	}
	core := p.core()
	testIntegrationNoErrors(t, "create", core.applyConfig(p.resource(testIntegrationFullConfig(t))).Diagnostics)
	testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
	testIntegrationNoErrors(t, "destroy", core.destroy().Diagnostics)
	for _, r := range fake.log() {
		if strings.Contains(strings.ToLower(r.Path+r.Body), "notification") {
			t.Fatalf("a request touches notifications: %+v", r)
		}
	}
}

// TestReviewIntegration_CreateReadbackFails: the POST succeeded, so the integration exists in Port. Whatever the
// readback does (an error, an exhausted retry, a wait that times out), Create keeps the installation_id and the
// planned values in state, the identity and the ownership record, and returns the error: Terraform tracks the
// resource as tainted and the next apply does not POST into an unmanaged integration (§23.1, D12).
func TestReviewIntegration_CreateReadbackFails(t *testing.T) {
	failGet := func(status int) func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
		return func(r testIntegrationRequest, n int) (int, string, map[string]string, bool) {
			if r.Method == "GET" {
				return status, `{"ok":false,"error":"failed","message":"readback failed"}`, nil, true
			}
			return 0, "", nil, false
		}
	}
	cases := []struct {
		name       string
		createCode int
		getCode    int // 0: GET answers 404 until the wait times out
		wantGets   int
	}{
		{"POST 201 and GET 403", 201, 403, 1},
		{"POST 201 and GET 503 three times", 201, 503, 3},
		{"POST 202 and the appear timeout", 202, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newTestIntegrationFake(t)
			fake.createStatus = tc.createCode
			if tc.getCode != 0 {
				fake.override = failGet(tc.getCode)
			} else {
				fake.hidden[testIntegrationID] = 1000
			}
			p := newTestIntegrationProbe(t, fake)
			if tc.getCode == 0 {
				integrationCreateWaitTimeout = 30 * time.Millisecond
			}
			core := p.core()
			apply := core.applyConfig(p.resource(testIntegrationConfig(testIntegrationID, map[string]any{"title": "Example"})))
			if !testIntegrationHasError(apply.Diagnostics) {
				t.Fatalf("the readback failed, so Create returns an error: %v", testIntegrationSummaries(apply.Diagnostics))
			}
			if !strings.Contains(strings.Join(testIntegrationSummaries(apply.Diagnostics), " "), testIntegrationID) {
				t.Fatalf("the error names the installation_id: %v", testIntegrationSummaries(apply.Diagnostics))
			}
			if apply.NewState == nil || p.isNull(apply.NewState) {
				t.Fatal("the integration exists in Port: state keeps it, so Terraform tracks it as tainted")
			}
			if id, ok := p.str(apply.NewState, "installation_id"); !ok || id != testIntegrationID {
				t.Fatalf("installation_id in state: %q", id)
			}
			if title, ok := p.str(apply.NewState, "title"); !ok || title != "Example" {
				t.Fatalf("a planned value stays in state: %q", title)
			}
			testIntegrationNoUnknown(t, p, apply.NewState)
			if apply.NewIdentity == nil || apply.NewIdentity.IdentityData == nil {
				t.Fatal("the identity is set")
			}
			if len(apply.Private) == 0 {
				t.Fatal("the ownership record is written")
			}
			if tc.getCode != 0 && fake.count("GET") != tc.wantGets {
				t.Fatalf("GET requests: %d, want %d (%s)", fake.count("GET"), tc.wantGets, fake.methodString())
			}
			if fake.count("POST") != 1 || fake.item(testIntegrationID) == nil {
				t.Fatalf("one POST, integration present in Port: %s", fake.methodString())
			}
			// Once Port answers again, the next refresh reads the real object into the tracked resource.
			fake.override = nil
			fake.mu.Lock()
			fake.hidden[testIntegrationID] = 0
			fake.mu.Unlock()
			read := core.refresh()
			testIntegrationNoErrors(t, "refresh", read.Diagnostics)
			if p.isNull(core.state) {
				t.Fatal("the refresh keeps the integration")
			}
			if _, ok := p.str(core.state, "installation_type"); !ok {
				t.Fatal("the refresh fills the values Port holds")
			}
		})
	}
}

func TestReviewIntegration_UntrackedDocument(t *testing.T) {
	// P4 (V-P20, Review F4): a document Port provisioned and the resource does not track is sent whole as soon as it
	// is configured, with no comparison against the untracked null (D5 (c1)/(d1), D7).
	resources := testIntegrationMapping["resources"]
	create := func(t *testing.T) (*testIntegrationProbe, *testIntegrationCore, *testIntegrationFake, map[string]any) {
		base := testIntegrationConfig(testIntegrationID, map[string]any{"create_port_resources_origin": "Empty"})
		p, core, fake := testIntegrationCreated(t, base)
		// Port provisions both documents.
		fake.mutate(testIntegrationID, func(obj map[string]any) {
			obj["config"] = map[string]any{"resources": resources}
			obj["spec"] = map[string]any{"appSpec": map[string]any{"x": float64(1)}}
		})
		testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
		for _, name := range []string{"config", "spec"} {
			if v := p.attrs(core.state)[name]; !v.IsNull() {
				t.Fatalf("an untracked %s is null in state: %s", name, v)
			}
		}
		if plan := core.plan(p.resource(base)); !core.noop(plan) {
			t.Fatal("the plan without the documents is empty")
		}
		return p, core, fake, base
	}
	with := func(base map[string]any, name, text string) map[string]any {
		out := testIntegrationCopy(base)
		out[name] = text
		return out
	}
	applyOnce := func(t *testing.T, core *testIntegrationCore, fake *testIntegrationFake, config *tfprotov6.DynamicValue) *tfprotov6.ApplyResourceChangeResponse {
		t.Helper()
		plan := core.plan(config)
		testIntegrationNoErrors(t, "plan", plan.Diagnostics)
		if core.noop(plan) {
			t.Fatal("configuring an untracked document plans an Update")
		}
		fake.reset()
		return core.apply(plan, config)
	}
	t.Run("(a) config {} is sent on the first apply", func(t *testing.T) {
		p, core, fake, base := create(t)
		config := p.resource(with(base, "config", "{}"))
		apply := applyOnce(t, core, fake, config)
		testIntegrationNoErrors(t, "apply", apply.Diagnostics)
		if bodies := fake.bodies("PATCH"); len(bodies) != 1 {
			t.Fatalf("exactly one PATCH: %v", bodies)
		} else {
			testIntegrationBodyEquals(t, "patch", bodies[0], map[string]any{"config": map[string]any{}})
		}
		if methods := fake.methods(); len(methods) == 0 || methods[0] != "PATCH" {
			t.Fatalf("no GET before the PATCH: %s", fake.methodString())
		}
		if got, _ := json.Marshal(fake.item(testIntegrationID)["config"]); string(got) != "{}" {
			t.Fatalf("Port holds config {}: %s", got)
		}
		if text, ok := p.str(core.state, "config"); !ok || text != "{}" {
			t.Fatalf("state is the configured text: %q", text)
		}
		if next := core.plan(config); !core.noop(next) {
			t.Fatal("the next plan is empty")
		}
		// (d) Contrast: the record owns config now, so the comparison is back. Port holds none: state keeps {}.
		fake.mutate(testIntegrationID, func(obj map[string]any) { delete(obj, "config") })
		testIntegrationNoErrors(t, "refresh", core.refresh().Diagnostics)
		if text, ok := p.str(core.state, "config"); !ok || text != "{}" {
			t.Fatalf("(d) state keeps the semantically equal text: %q", text)
		}
		fake.reset()
		if plan := core.plan(config); !core.noop(plan) {
			t.Fatal("(d) the plan is empty")
		}
		if len(fake.log()) != 0 {
			t.Fatalf("(d) no request: %s", fake.methodString())
		}
	})
	t.Run("(b) spec {} is sent on the first apply", func(t *testing.T) {
		p, core, fake, base := create(t)
		config := p.resource(with(base, "spec", "{}"))
		apply := applyOnce(t, core, fake, config)
		testIntegrationNoErrors(t, "apply", apply.Diagnostics)
		if bodies := fake.bodies("PATCH"); len(bodies) != 1 {
			t.Fatalf("exactly one PATCH: %v", bodies)
		} else {
			testIntegrationBodyEquals(t, "patch", bodies[0], map[string]any{"spec": map[string]any{}})
		}
		if text, ok := p.str(core.state, "spec"); !ok || text != "{}" {
			t.Fatalf("state is the configured text: %q", text)
		}
		if next := core.plan(config); !core.noop(next) {
			t.Fatal("the next plan is empty")
		}
	})
	t.Run("(c) a config equal to what Port holds is still sent", func(t *testing.T) {
		p, core, fake, base := create(t)
		config := p.resource(with(base, "config", testIntegrationJSON(t, map[string]any{"resources": resources})))
		apply := applyOnce(t, core, fake, config)
		testIntegrationNoErrors(t, "apply", apply.Diagnostics)
		if bodies := fake.bodies("PATCH"); len(bodies) != 1 {
			t.Fatalf("exactly one PATCH: %v", bodies)
		} else {
			testIntegrationBodyEquals(t, "patch", bodies[0], map[string]any{"config": map[string]any{"resources": resources}})
		}
		if next := core.plan(config); !core.noop(next) {
			t.Fatal("the next plan is empty")
		}
	})
	t.Run("(e) a Port that ignores config {} fails the readback", func(t *testing.T) {
		p, core, fake, base := create(t)
		fake.mu.Lock()
		fake.ignoreEmptyConfig = true
		fake.mu.Unlock()
		config := p.resource(with(base, "config", "{}"))
		apply := applyOnce(t, core, fake, config)
		if fake.count("PATCH") != 1 {
			t.Fatalf("one PATCH: %s", fake.methodString())
		}
		diags := testIntegrationAttrDiags(apply.Diagnostics, tfprotov6.DiagnosticSeverityError, "config", "Port stored a different value")
		if len(diags) != 1 || !strings.Contains(diags[0].Detail, "config.resources") {
			t.Fatalf("the attribute error names config.resources: %v", testIntegrationSummaries(apply.Diagnostics))
		}
		doc := p.doc(core.state, "config")
		if doc == nil || doc["resources"] == nil {
			t.Fatalf("state takes Port's document: %v", doc)
		}
	})
}
