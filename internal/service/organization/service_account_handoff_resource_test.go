// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	saEntityPath  = "/v1/blueprints/_user/entities"
	saOneEntity   = saEntityPath + "/bot@serviceaccounts.getport.io"
	saSecretsPath = "/v1/organization/secrets"
)

func saLines(h *serviceAccountHarness, want ...string) func(t *testing.T) {
	return func(t *testing.T) {
		t.Helper()
		if got := h.rec.lines(); !reflect.DeepEqual(got, want) {
			t.Errorf("requests:\n got  %v\n want %v", got, want)
		}
	}
}

func saHandoffConfig() map[string]string {
	return map[string]string{"identifier": serviceAccountTestIdentifier, "credentials_secret_name": "bot_ci"}
}

func saRollbackAll() []string {
	return []string{
		"DELETE " + saSecretsPath + "/" + serviceAccountTestIDSecret,
		"DELETE " + saSecretsPath + "/" + serviceAccountTestKeySecret,
		"PATCH " + saOneEntity,
		"DELETE " + saOneEntity,
	}
}

func saHandoffHead() []string {
	return []string{
		"GET " + saSecretsPath + "/" + serviceAccountTestIDSecret,
		"GET " + saSecretsPath + "/" + serviceAccountTestKeySecret,
		"POST " + saEntityPath,
	}
}

func saJoin(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func saMustBeNullState(t *testing.T, h *serviceAccountHarness, state tftypes.Value) {
	t.Helper()
	if !state.IsNull() {
		t.Errorf("the state must be null, got %s", h.attr(state, "identifier"))
	}
}

// TestServiceAccountNoCredentialsInState (V-U12): through the protocol, without and with the hand-off, no state,
// plan, private bytes or diagnostic holds a credential, the token, or a key name of the credentials.
func TestServiceAccountNoCredentialsInState(t *testing.T) {
	forbidden := []string{"clientSecret", "clientId", "additionalData", "secretValue", "accessToken"}
	for name, values := range map[string]map[string]string{
		"without hand-off": {"identifier": serviceAccountTestIdentifier},
		"with hand-off":    saHandoffConfig(),
	} {
		t.Run(name, func(t *testing.T) {
			f := &serviceAccountFake{}
			h := newServiceAccountHarness(t, f.handler)
			cfg := h.config(values)
			planned, plannedPrivate, presp := h.plan(h.null(), cfg, nil)
			state, private, errs := h.apply(h.null(), planned, cfg, plannedPrivate)
			if len(errs) > 0 {
				t.Fatalf("errors: %v", errs)
			}
			// The client secret, the token and the response key names are nowhere.
			everything := fmt.Sprintf("%v|%v|%s|%s|%v", planned, state, plannedPrivate, private, presp.Diagnostics)
			serviceAccountNoSecrets(t, "state, plan, private state and diagnostics", everything, forbidden...)
			// Ticket K2: the client ID is in state, as the value of client_id only; never in plan, private
			// state or diagnostics.
			if got := h.attr(state, "client_id"); got != serviceAccountSentinelClientID {
				t.Errorf("client_id = %q, want the create response's client ID", got)
			}
			if n := strings.Count(fmt.Sprintf("%v", state), serviceAccountSentinelClientID); n != 1 {
				t.Errorf("the client ID appears %d times in the state, want exactly once (as client_id)", n)
			}
			if got := h.attr(planned, "client_id"); got != "<unknown>" {
				t.Errorf("planned client_id = %q, want unknown before apply", got)
			}
			serviceAccountNoSentinels(t, "plan, private state and diagnostics", fmt.Sprintf("%v|%s|%s|%v", planned, plannedPrivate, private, presp.Diagnostics))
			if name == "without hand-off" && len(serviceAccountPrivateNamesOf(t, private)) != 0 {
				t.Errorf("no private state without the hand-off")
			}
		})
	}

	// The schema names no credential attribute, and nothing is sensitive or write-only.
	for _, ds := range []map[string]any{} {
		_ = ds
	}
	s := serviceAccountResourceSchema(context.Background())
	for name, a := range s.Attributes {
		lower := strings.ToLower(name)
		if (strings.Contains(lower, "client") || strings.Contains(lower, "secret") || strings.Contains(lower, "credential")) && name != "credentials_secret_name" && name != "client_id" {
			t.Errorf("attribute %q looks like a credential", name)
		}
		if a.IsSensitive() || a.IsWriteOnly() {
			t.Errorf("attribute %q is sensitive or write-only", name)
		}
	}
}

// TestServiceAccountHandoff_Lifecycle (V-U15): create, hand off, token, discard; state and private state hold
// names only.
func TestServiceAccountHandoff_Lifecycle(t *testing.T) {
	f := &serviceAccountFake{}
	h := newServiceAccountHarness(t, f.handler)
	state, private, errs, _ := h.create(saHandoffConfig())
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	saLines(h, saJoin(saHandoffHead(), []string{"POST " + saSecretsPath, "POST " + saSecretsPath, "POST /v1/auth/access_token"})...)(t)
	seen := h.rec.all()
	wantID := `{"secretName":"` + serviceAccountTestIDSecret + `","secretValue":"` + serviceAccountSentinelClientID + `","description":"` + serviceAccountHandoffText + `"}`
	wantKey := `{"secretName":"` + serviceAccountTestKeySecret + `","secretValue":"` + serviceAccountSentinelSecret + `","description":"` + serviceAccountHandoffText + `"}`
	if seen[3].Body != wantID || seen[4].Body != wantKey {
		t.Errorf("secret bodies:\n%s\n%s", seen[3].Body, seen[4].Body)
	}
	if seen[5].Auth != "" || seen[5].Body != `{"clientId":"`+serviceAccountSentinelClientID+`","clientSecret":"`+serviceAccountSentinelSecret+`"}` {
		t.Errorf("token request: auth=%q body=%s", seen[5].Auth, seen[5].Body)
	}
	if got := h.attr(state, "credentials_secret_name"); got != "bot_ci" {
		t.Errorf("credentials_secret_name = %q", got)
	}
	if got := h.attr(state, "status"); got != "Active" {
		t.Errorf("status = %q", got)
	}
	if names := serviceAccountPrivateNamesOf(t, private); !reflect.DeepEqual(names, []string{serviceAccountTestIDSecret, serviceAccountTestKeySecret}) {
		t.Errorf("private names = %v", names)
	}
	serviceAccountNoSecrets(t, "state and private state", fmt.Sprintf("%v %s", state, private))
	serviceAccountNoSentinels(t, "private state", string(private))
}

func TestServiceAccountHandoff_TokenSequences(t *testing.T) {
	for name, seq := range map[string][]int{"401 then 200": {401, 200}, "429 then 200": {429, 200}} {
		t.Run(name, func(t *testing.T) {
			f := &serviceAccountFake{tokenSeq: seq}
			h := newServiceAccountHarness(t, f.handler)
			_, _, errs, _ := h.create(saHandoffConfig())
			if len(errs) > 0 {
				t.Fatalf("errors: %v", errs)
			}
			n := 0
			for _, l := range h.rec.lines() {
				if l == "POST /v1/auth/access_token" {
					n++
				}
			}
			if n != 2 {
				t.Errorf("want 2 token requests, got %d", n)
			}
		})
	}
}

func TestServiceAccountHandoff_WithoutNameSendsOnlyTheCreate(t *testing.T) {
	f := &serviceAccountFake{}
	h := newServiceAccountHarness(t, f.handler)
	_, private, errs, _ := h.create(map[string]string{"identifier": serviceAccountTestIdentifier})
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	saLines(h, "POST "+saEntityPath)(t)
	if len(private) != 0 && len(serviceAccountPrivateNamesOf(t, private)) != 0 {
		t.Errorf("private = %s", private)
	}
}

// TestServiceAccountHandoff_Rollback (V-U16): every failure after the account exists rolls back, leaves a null
// state and an error without a credential or Port's message.
func TestServiceAccountHandoff_Rollback(t *testing.T) {
	cases := []struct {
		name     string
		fake     *serviceAccountFake
		want     []string
		contains []string
		timeout  string
	}{
		{
			name:     "a first secret POST 422",
			fake:     &serviceAccountFake{secretPost: map[string]int{serviceAccountTestIDSecret: 422}, secretPostMessage: serviceAccountSentinelSecret, secretDel: map[string]int{serviceAccountTestIDSecret: 404}},
			want:     saJoin(saHandoffHead(), []string{"POST " + saSecretsPath, "DELETE " + saSecretsPath + "/" + serviceAccountTestIDSecret, "PATCH " + saOneEntity, "DELETE " + saOneEntity}),
			contains: []string{serviceAccountTestIdentifier, "writing the organization secret", serviceAccountTestIDSecret, "HTTP 422", "trace-secret", "disabled and deleted", "nothing was saved"},
		},
		{
			name:     "b second secret POST 500 is not retried",
			fake:     &serviceAccountFake{secretPost: map[string]int{serviceAccountTestKeySecret: 500}},
			want:     saJoin(saHandoffHead(), []string{"POST " + saSecretsPath, "POST " + saSecretsPath}, saRollbackAll()),
			contains: []string{serviceAccountTestKeySecret, "HTTP 500", "nothing was saved"},
		},
		{
			name:     "c token 401 on every attempt",
			fake:     &serviceAccountFake{tokenSeq: []int{401}},
			want:     saJoin(saHandoffHead(), []string{"POST " + saSecretsPath, "POST " + saSecretsPath}, []string{"POST /v1/auth/access_token", "POST /v1/auth/access_token", "POST /v1/auth/access_token", "POST /v1/auth/access_token", "POST /v1/auth/access_token"}, saRollbackAll()),
			contains: []string{"could not obtain an access token", "HTTP 401", "trace-token"},
		},
		{
			name:     "d create response without credentials",
			fake:     &serviceAccountFake{createBody: serviceAccountEntityBody(serviceAccountFullEntityJSON)},
			want:     saJoin(saHandoffHead(), []string{"PATCH " + saOneEntity, "DELETE " + saOneEntity}),
			contains: []string{"held no credentials", "nothing was saved"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newServiceAccountHarness(t, tc.fake.handler)
			state, private, errs, _ := h.create(saHandoffConfig())
			saMustBeNullState(t, h, state)
			if len(errs) != 1 {
				t.Fatalf("want exactly one error, got %v", errs)
			}
			saLines(h, tc.want...)(t)
			for _, s := range tc.contains {
				if !strings.Contains(errs[0], s) {
					t.Errorf("the error lacks %q: %s", s, errs[0])
				}
			}
			serviceAccountNoSentinels(t, "error", errs[0]+string(private), "bad pair")
		})
	}

	t.Run("e create timeout expires during the token waits", func(t *testing.T) {
		f := &serviceAccountFake{tokenSeq: []int{401}, tokenNoRetryAfter: true}
		h := newServiceAccountHarness(t, f.handler)
		cfg := h.withTimeout(h.config(saHandoffConfig()), "1200ms")
		planned, plannedPrivate, _ := h.plan(h.null(), cfg, nil)
		state, _, errs := h.apply(h.null(), planned, cfg, plannedPrivate)
		saMustBeNullState(t, h, state)
		if len(errs) != 1 {
			t.Fatalf("errors: %v", errs)
		}
		lines := h.rec.lines()
		if got := lines[len(lines)-4:]; !reflect.DeepEqual(got, saRollbackAll()) {
			t.Errorf("the rollback must still be sent after the timeout:\n%v", got)
		}
	})
}

// TestServiceAccountHandoff_RollbackFails (V-U17): when the rollback fails the account is saved, so Terraform
// taints it.
func TestServiceAccountHandoff_RollbackFails(t *testing.T) {
	t.Run("a disable fails", func(t *testing.T) {
		f := &serviceAccountFake{secretPost: map[string]int{serviceAccountTestIDSecret: 422}, patchStatus: 500}
		h := newServiceAccountHarness(t, f.handler)
		state, private, errs, _ := h.create(saHandoffConfig())
		for _, l := range h.rec.lines() {
			if l == "DELETE "+saOneEntity {
				t.Errorf("no entity DELETE after a failed disable")
			}
		}
		if state.IsNull() {
			t.Fatal("the state must not be null while the account may exist")
		}
		if h.attr(state, "identifier") != serviceAccountTestIdentifier || h.attr(state, "credentials_secret_name") != "bot_ci" {
			t.Errorf("state = %v", state)
		}
		if names := serviceAccountPrivateNamesOf(t, private); len(names) != 0 {
			t.Errorf("private names = %v", names)
		}
		if len(errs) != 1 {
			t.Fatalf("errors: %v", errs)
		}
		for _, s := range []string{serviceAccountTestIdentifier, "tainted", "terraform apply", "terraform destroy", "clean up by hand", "may still be active"} {
			if !strings.Contains(errs[0], s) {
				t.Errorf("the error lacks %q: %s", s, errs[0])
			}
		}
		serviceAccountNoSentinels(t, "error", errs[0]+string(private), "patch failed")
	})
	t.Run("b disable ok, entity delete fails", func(t *testing.T) {
		f := &serviceAccountFake{secretPost: map[string]int{serviceAccountTestIDSecret: 422}, delStatus: 500}
		h := newServiceAccountHarness(t, f.handler)
		state, _, errs, _ := h.create(saHandoffConfig())
		if state.IsNull() || len(errs) != 1 || !strings.Contains(errs[0], "It is disabled") {
			t.Fatalf("state null=%v errors=%v", state.IsNull(), errs)
		}
	})
	t.Run("c secret delete fails, account gone", func(t *testing.T) {
		f := &serviceAccountFake{secretPost: map[string]int{serviceAccountTestIDSecret: 422}, secretDel: map[string]int{serviceAccountTestIDSecret: 500}}
		h := newServiceAccountHarness(t, f.handler)
		state, _, errs, _ := h.create(saHandoffConfig())
		saMustBeNullState(t, h, state)
		if len(errs) != 1 || !strings.Contains(errs[0], serviceAccountTestIDSecret) || !strings.Contains(errs[0], "could not be deleted") || !strings.Contains(errs[0], "Delete them in Port") {
			t.Fatalf("errors: %v", errs)
		}
		serviceAccountNoSentinels(t, "error", errs[0])
	})
	t.Run("d secret delete and entity delete fail", func(t *testing.T) {
		f := &serviceAccountFake{secretPost: map[string]int{serviceAccountTestKeySecret: 422}, secretDel: map[string]int{serviceAccountTestIDSecret: 500}, delStatus: 500}
		h := newServiceAccountHarness(t, f.handler)
		state, private, errs, _ := h.create(saHandoffConfig())
		if state.IsNull() || len(errs) != 1 {
			t.Fatalf("state null=%v errors=%v", state.IsNull(), errs)
		}
		if names := serviceAccountPrivateNamesOf(t, private); !reflect.DeepEqual(names, []string{serviceAccountTestIDSecret}) {
			t.Errorf("private names = %v, want only the secret whose deletion is not confirmed", names)
		}
		serviceAccountNoSentinels(t, "error", errs[0]+string(private))
	})
}

// TestServiceAccountHandoff_PreCheck (V-U18): an existing secret stops everything before the account exists.
func TestServiceAccountHandoff_PreCheck(t *testing.T) {
	t.Run("first secret exists", func(t *testing.T) {
		f := &serviceAccountFake{secretGet: map[string]int{serviceAccountTestIDSecret: 200}}
		h := newServiceAccountHarness(t, f.handler)
		state, _, errs, _ := h.create(saHandoffConfig())
		saMustBeNullState(t, h, state)
		if len(errs) != 1 || !strings.Contains(errs[0], serviceAccountTestIDSecret) || !strings.Contains(errs[0], "already exists") {
			t.Fatalf("errors: %v", errs)
		}
		saLines(h, "GET "+saSecretsPath+"/"+serviceAccountTestIDSecret)(t)
	})
	t.Run("second secret exists", func(t *testing.T) {
		f := &serviceAccountFake{secretGet: map[string]int{serviceAccountTestKeySecret: 200}}
		h := newServiceAccountHarness(t, f.handler)
		_, _, errs, _ := h.create(saHandoffConfig())
		if len(errs) != 1 || !strings.Contains(errs[0], serviceAccountTestKeySecret) || !strings.Contains(errs[0], "already exists") {
			t.Fatalf("errors: %v", errs)
		}
		for _, l := range h.rec.lines() {
			if l == "POST "+saEntityPath {
				t.Errorf("no account may be created")
			}
		}
	})
	t.Run("lookup forbidden", func(t *testing.T) {
		f := &serviceAccountFake{secretGetAll: 403}
		h := newServiceAccountHarness(t, f.handler)
		_, _, errs, _ := h.create(saHandoffConfig())
		if len(errs) != 1 || !strings.Contains(errs[0], "permission to read, create and delete organization secrets") {
			t.Fatalf("errors: %v", errs)
		}
		for _, l := range h.rec.lines() {
			if l == "POST "+saEntityPath {
				t.Errorf("no account may be created")
			}
		}
	})
}

// TestServiceAccountHandoff_DeleteReadUpdate (V-U19): destroy deletes exactly the secrets in private state; read
// and update never call a secrets or token path and keep the private state; import writes none.
func TestServiceAccountHandoff_DeleteReadUpdate(t *testing.T) {
	setup := func(t *testing.T, f *serviceAccountFake, names []string) (*serviceAccountHarness, tftypes.Value, []byte) {
		h := newServiceAccountHarness(t, f.handler)
		state, _, errs, _ := h.create(saHandoffConfig())
		if len(errs) > 0 {
			t.Fatalf("errors: %v", errs)
		}
		h.rec.reset()
		return h, state, serviceAccountPrivateJSON(names)
	}
	names := []string{"a_client_id", "a_client_secret"}

	t.Run("destroy order", func(t *testing.T) {
		h, state, private := setup(t, &serviceAccountFake{}, names)
		if errs := h.destroy(state, private); len(errs) > 0 {
			t.Fatal(errs)
		}
		saLines(h, "PATCH "+saOneEntity, "DELETE "+saSecretsPath+"/a_client_id", "DELETE "+saSecretsPath+"/a_client_secret", "DELETE "+saOneEntity)(t)
	})
	t.Run("secret 404 continues", func(t *testing.T) {
		h, state, private := setup(t, &serviceAccountFake{secretDel: map[string]int{"a_client_id": 404}}, names)
		if errs := h.destroy(state, private); len(errs) > 0 {
			t.Fatal(errs)
		}
		if n := len(h.rec.lines()); n != 4 {
			t.Errorf("want 4 requests, got %v", h.rec.lines())
		}
	})
	t.Run("secret 500 stops", func(t *testing.T) {
		h, state, private := setup(t, &serviceAccountFake{secretDel: map[string]int{"a_client_id": 500}}, names)
		errs := h.destroy(state, private)
		if len(errs) != 1 || !strings.Contains(errs[0], "a_client_id") || !strings.Contains(errs[0], "disabled but still exists") {
			t.Fatalf("errors: %v", errs)
		}
		for _, l := range h.rec.lines() {
			if strings.HasPrefix(l, "DELETE "+saEntityPath) {
				t.Errorf("no entity DELETE after a failed secret delete")
			}
		}
		serviceAccountNoSentinels(t, "error", errs[0])
	})
	t.Run("PATCH 404 still deletes the secrets", func(t *testing.T) {
		h, state, private := setup(t, &serviceAccountFake{patchStatus: 404}, names)
		if errs := h.destroy(state, private); len(errs) > 0 {
			t.Fatal(errs)
		}
		saLines(h, "PATCH "+saOneEntity, "DELETE "+saSecretsPath+"/a_client_id", "DELETE "+saSecretsPath+"/a_client_secret")(t)
	})
	t.Run("empty private state sends no secrets call", func(t *testing.T) {
		h, state, _ := setup(t, &serviceAccountFake{}, nil)
		if errs := h.destroy(state, nil); len(errs) > 0 {
			t.Fatal(errs)
		}
		saLines(h, "PATCH "+saOneEntity, "DELETE "+saOneEntity)(t)
	})

	t.Run("read and update keep the private state", func(t *testing.T) {
		h, state, private := setup(t, &serviceAccountFake{}, names)
		newState, newPrivate, errs := h.read(state, private)
		if len(errs) > 0 || !reflect.DeepEqual(serviceAccountPrivateNamesOf(t, newPrivate), names) {
			t.Fatalf("read: errors=%v private=%s", errs, newPrivate)
		}
		cfg := h.config(map[string]string{"identifier": serviceAccountTestIdentifier, "credentials_secret_name": "bot_ci", "title": "Renamed"})
		planned, plannedPrivate, _ := h.plan(newState, cfg, newPrivate)
		updated, updatedPrivate, errs := h.apply(newState, planned, cfg, plannedPrivate)
		if len(errs) > 0 || h.attr(updated, "title") != "Renamed" || !reflect.DeepEqual(serviceAccountPrivateNamesOf(t, updatedPrivate), names) {
			t.Fatalf("update: errors=%v title=%s private=%s", errs, h.attr(updated, "title"), updatedPrivate)
		}
		for _, l := range h.rec.lines() {
			if strings.Contains(l, "/organization/secrets") || strings.Contains(l, "/auth/") {
				t.Errorf("read and update must not call %s", l)
			}
		}
		if h.attr(updated, "credentials_secret_name") != "bot_ci" {
			t.Errorf("credentials_secret_name = %q", h.attr(updated, "credentials_secret_name"))
		}
	})

	t.Run("import sets no secret name and no private state", func(t *testing.T) {
		h, _, _ := setup(t, &serviceAccountFake{}, names)
		state, private, errs := h.importID(serviceAccountTestIdentifier)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		if h.attr(state, "credentials_secret_name") != "" || len(serviceAccountPrivateNamesOf(t, private)) != 0 {
			t.Errorf("state=%v private=%s", state, private)
		}
	})
}

// TestServiceAccountHandoffSecretName (V-U20): the credentials_secret_name validator and the derived names.
func TestServiceAccountHandoffSecretName(t *testing.T) {
	long := strings.Repeat("a", 86)
	for _, ok := range []string{"a", "bot_ci-1", long} {
		if err := validateServiceAccountSecretName(ok); err != nil {
			t.Errorf("%q must be accepted: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "a.b", "a@b", "a b", "a:b", "a/b", long + "a"} {
		err := validateServiceAccountSecretName(bad)
		if err == nil {
			t.Errorf("%q must be rejected", bad)
			continue
		}
		if bad != "" && len(bad) < 80 && !strings.Contains(err.Error(), fmt.Sprintf("%q", bad)) {
			t.Errorf("the message for %q must state the received value: %v", bad, err)
		}
		if !strings.Contains(err.Error(), "must") && !strings.Contains(err.Error(), "may only") {
			t.Errorf("the message must state the rule: %v", err)
		}
	}
	id, secret := portclient.ServiceAccountHandoffSecretNames("bot_ci")
	if id != "bot_ci_client_id" || secret != "bot_ci_client_secret" {
		t.Errorf("names = %q %q", id, secret)
	}
	id, secret = portclient.ServiceAccountHandoffSecretNames(long)
	if len(id) > 100 || len(secret) > 100 {
		t.Errorf("derived names too long: %d %d", len(id), len(secret))
	}

	// Unknown and null values are not validated.
	for _, v := range []types.String{types.StringNull(), types.StringUnknown()} {
		resp := &validator.StringResponse{}
		serviceAccountSecretNameValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: v}, resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("%v must not be validated", v)
		}
	}
}
