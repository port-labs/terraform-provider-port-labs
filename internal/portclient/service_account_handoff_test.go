// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// saFake is a scripted Port for the hand-off. Zero values mean the happy answer.
type saFake struct {
	mu sync.Mutex
	// secretGet is the GET status per secret name (default 404); secretGetAll overrides it for every name.
	secretGet    map[string]int
	secretGetAll int
	createStatus int
	createBody   string
	// secretPost is the POST status per secret name (default 201); secretPostMessage is echoed in the envelope.
	secretPost        map[string]int
	secretPostMessage string
	// tokenSeq is the sequence of token statuses; the last one repeats. Default: 200.
	tokenSeq    []int
	tokenCalls  int
	secretDel   map[string]int
	patchStatus int
	delStatus   int
}

func (f *saFake) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.EscapedPath()
	switch {
	case strings.HasPrefix(path, "/v1/organization/secrets/") && r.Method == http.MethodGet:
		name := strings.TrimPrefix(path, "/v1/organization/secrets/")
		status := f.secretGet[name]
		if f.secretGetAll != 0 {
			status = f.secretGetAll
		}
		if status == 0 {
			status = http.StatusNotFound
		}
		if status == http.StatusOK {
			saWriteJSON(w, 200, `{"ok":true,"secret":{"secretName":"`+name+`","description":"d","createdAt":"c","updatedAt":"u"}}`)
			return
		}
		saWriteJSON(w, status, `{"ok":false,"error":"x","message":"secret lookup"}`)
	case path == "/v1/organization/secrets" && r.Method == http.MethodPost:
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			SecretName string `json:"secretName"`
		}
		_ = json.Unmarshal(raw, &body)
		status := f.secretPost[body.SecretName]
		if status == 0 {
			status = http.StatusCreated
		}
		if status >= 300 {
			w.Header().Set("X-Trace-Id", "trace-secret")
			saWriteJSON(w, status, `{"ok":false,"error":"invalid_request","message":"`+f.secretPostMessage+`"}`)
			return
		}
		saWriteJSON(w, status, `{"ok":true}`)
	case strings.HasPrefix(path, "/v1/organization/secrets/") && r.Method == http.MethodDelete:
		name := strings.TrimPrefix(path, "/v1/organization/secrets/")
		status := f.secretDel[name]
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 300 {
			saWriteJSON(w, status, `{"ok":false,"error":"x","message":"secret delete"}`)
			return
		}
		saWriteJSON(w, status, `{"ok":true}`)
	case path == "/v1/auth/access_token" && r.Method == http.MethodPost:
		status := http.StatusOK
		if len(f.tokenSeq) > 0 {
			i := f.tokenCalls
			if i >= len(f.tokenSeq) {
				i = len(f.tokenSeq) - 1
			}
			status = f.tokenSeq[i]
		}
		f.tokenCalls++
		if status == http.StatusOK {
			saWriteJSON(w, 200, saTokenBody())
			return
		}
		w.Header().Set("Retry-After", "0")
		w.Header().Set("X-Trace-Id", "trace-token")
		saWriteJSON(w, status, `{"ok":false,"error":"invalid_credentials","message":"bad pair `+saSentinelClientSecret+`"}`)
	case path == "/v1/blueprints/_user/entities" && r.Method == http.MethodPost:
		status := f.createStatus
		if status == 0 {
			status = http.StatusCreated
		}
		body := f.createBody
		if body == "" {
			body = saCreateBody(saTestIdentifier)
		}
		saWriteJSON(w, status, body)
	case strings.HasPrefix(path, "/v1/blueprints/_user/entities/") && r.Method == http.MethodPatch:
		status := f.patchStatus
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 300 {
			w.Header().Set("X-Trace-Id", "trace-patch")
			saWriteJSON(w, status, `{"ok":false,"error":"x","message":"patch failed"}`)
			return
		}
		saWriteJSON(w, status, `{"ok":true,"entity":`+saEntityJSON(saTestIdentifier)+`}`)
	case strings.HasPrefix(path, "/v1/blueprints/_user/entities/") && r.Method == http.MethodDelete:
		status := f.delStatus
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 300 {
			w.Header().Set("X-Trace-Id", "trace-delete")
			saWriteJSON(w, status, `{"ok":false,"error":"x","message":"delete failed"}`)
			return
		}
		saWriteJSON(w, status, `{"ok":true}`)
	default:
		saWriteJSON(w, http.StatusTeapot, `{"ok":false}`)
	}
}

func saHandoff(t *testing.T, f *saFake, base string, ctx context.Context) (*Client, *saRecorder, *ServiceAccountEntity, *ServiceAccountHandoffOutcome, error) {
	t.Helper()
	c, rec := newSATestClient(t, f.handler)
	body := map[string]any{
		"identifier": saTestIdentifier,
		"properties": map[string]any{"port_type": ServiceAccountPortType, "status": "Active"},
	}
	entity, outcome, err := c.CreateServiceAccountWithHandoff(ctx, body, base)
	return c, rec, entity, outcome, err
}

const (
	saIDName     = "bot_ci_client_id"
	saSecretName = "bot_ci_client_secret"
)

func saEqualLines(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("requests:\n got  %v\n want %v", got, want)
	}
}

// TestServiceAccountHandoff_Lifecycle: pre-check, create, two secrets, token check, nothing else; the pair that
// is handed off is the pair that is proven.
func TestServiceAccountHandoff_Lifecycle(t *testing.T) {
	f := &saFake{}
	_, rec, entity, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
	if err != nil {
		t.Fatal(err)
	}
	saEqualLines(t, rec.lines(), []string{
		"GET /v1/organization/secrets/" + saIDName,
		"GET /v1/organization/secrets/" + saSecretName,
		"POST /v1/blueprints/_user/entities",
		"POST /v1/organization/secrets",
		"POST /v1/organization/secrets",
		"POST /v1/auth/access_token",
	})
	seen := rec.all()
	if seen[2].Query != "upsert=false" {
		t.Errorf("create query = %q", seen[2].Query)
	}
	wantID := `{"secretName":"` + saIDName + `","secretValue":"` + saSentinelClientID + `","description":"` + serviceAccountHandoffDescribes + `"}`
	wantSecret := `{"secretName":"` + saSecretName + `","secretValue":"` + saSentinelClientSecret + `","description":"` + serviceAccountHandoffDescribes + `"}`
	if seen[3].Body != wantID || seen[4].Body != wantSecret {
		t.Errorf("secret bodies:\n%s\n%s", seen[3].Body, seen[4].Body)
	}
	if seen[5].Auth != "" {
		t.Errorf("the token request must carry no Authorization header, got %q", seen[5].Auth)
	}
	wantToken := `{"clientId":"` + saSentinelClientID + `","clientSecret":"` + saSentinelClientSecret + `"}`
	if seen[5].Body != wantToken {
		t.Errorf("token body = %s", seen[5].Body)
	}
	var secretValues, tokenValues struct{ ID, Secret string }
	var sv, tv map[string]string
	_ = json.Unmarshal([]byte(seen[3].Body), &sv)
	secretValues.ID = sv["secretValue"]
	_ = json.Unmarshal([]byte(seen[4].Body), &sv)
	secretValues.Secret = sv["secretValue"]
	_ = json.Unmarshal([]byte(seen[5].Body), &tv)
	tokenValues.ID, tokenValues.Secret = tv["clientId"], tv["clientSecret"]
	if secretValues != tokenValues {
		t.Errorf("the handed-off pair differs from the proven pair")
	}
	if !reflect.DeepEqual(outcome.Written, []string{saIDName, saSecretName}) || outcome.Step != "" {
		t.Errorf("outcome = %+v", outcome)
	}
	if outcome.ClientID != saSentinelClientID {
		t.Errorf("outcome client ID = %q, want the create response's client ID", outcome.ClientID)
	}
	encoded, _ := json.Marshal(outcome)
	saNoSecrets(t, "outcome json", string(encoded))
	saNoSecrets(t, "outcome %#v", fmt.Sprintf("%#v", outcome))
	encoded, _ = json.Marshal(entity)
	saNoSecrets(t, "entity json", string(encoded))
	saNoSecrets(t, "entity %#v", fmt.Sprintf("%#v", entity))
}

func TestServiceAccountHandoff_TokenSequences(t *testing.T) {
	for name, seq := range map[string][]int{"401 then 200": {401, 200}, "404 then 200": {404, 200}, "429 then 200": {429, 200}} {
		t.Run(name, func(t *testing.T) {
			f := &saFake{tokenSeq: seq}
			_, rec, _, _, err := saHandoff(t, f, "bot_ci", context.Background())
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, l := range rec.lines() {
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

func TestServiceAccountHandoff_Rollback(t *testing.T) {
	rollbackAll := []string{
		"DELETE /v1/organization/secrets/" + saIDName,
		"DELETE /v1/organization/secrets/" + saSecretName,
		"PATCH /v1/blueprints/_user/entities/bot@serviceaccounts.getport.io",
		"DELETE /v1/blueprints/_user/entities/bot@serviceaccounts.getport.io",
	}
	head := []string{
		"GET /v1/organization/secrets/" + saIDName,
		"GET /v1/organization/secrets/" + saSecretName,
		"POST /v1/blueprints/_user/entities",
	}
	tokenReq := "POST /v1/auth/access_token"
	secretPost := "POST /v1/organization/secrets"

	t.Run("a first secret POST 422", func(t *testing.T) {
		f := &saFake{secretPost: map[string]int{saIDName: 422}, secretPostMessage: saSentinelClientSecret, secretDel: map[string]int{saIDName: 404}}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if !errors.Is(err, ErrServiceAccountHandoff) {
			t.Fatalf("err = %v", err)
		}
		want := append(append([]string{}, head...), secretPost, rollbackAll[0], rollbackAll[2], rollbackAll[3])
		saEqualLines(t, rec.lines(), want)
		if outcome.Step != ServiceAccountHandoffStepSecretWrite || outcome.Status != 422 || outcome.TraceID != "trace-secret" || outcome.FailedSecret != saIDName {
			t.Errorf("outcome = %+v", outcome)
		}
		if !outcome.Rollback.AccountGone || len(outcome.Rollback.LeftoverSecrets) != 0 {
			t.Errorf("rollback = %+v", outcome.Rollback)
		}
		encoded, _ := json.Marshal(outcome)
		saNoSecrets(t, "outcome", string(encoded))
		saNoSentinels(t, "error", err.Error())
	})

	t.Run("b second secret POST 500 is not retried", func(t *testing.T) {
		f := &saFake{secretPost: map[string]int{saSecretName: 500}}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if !errors.Is(err, ErrServiceAccountHandoff) {
			t.Fatalf("err = %v", err)
		}
		want := append(append([]string{}, head...), secretPost, secretPost)
		want = append(want, rollbackAll...)
		saEqualLines(t, rec.lines(), want)
		if outcome.FailedSecret != saSecretName || !outcome.Rollback.AccountGone {
			t.Errorf("outcome = %+v", outcome)
		}
	})

	t.Run("c token 401 on every attempt", func(t *testing.T) {
		f := &saFake{tokenSeq: []int{401}}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if !errors.Is(err, ErrServiceAccountHandoff) {
			t.Fatalf("err = %v", err)
		}
		want := append(append([]string{}, head...), secretPost, secretPost)
		for i := 0; i < serviceAccountMaxAttempts; i++ {
			want = append(want, tokenReq)
		}
		want = append(want, rollbackAll...)
		saEqualLines(t, rec.lines(), want)
		if outcome.Step != ServiceAccountHandoffStepTokenCheck || outcome.Status != 401 {
			t.Errorf("outcome = %+v", outcome)
		}
		saNoSentinels(t, "error", err.Error())
		encoded, _ := json.Marshal(outcome)
		saNoSecrets(t, "outcome", string(encoded))
	})

	t.Run("d create response without credentials", func(t *testing.T) {
		f := &saFake{createBody: `{"ok":true,"entity":` + saEntityJSON(saTestIdentifier) + `}`}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if !errors.Is(err, ErrServiceAccountHandoff) {
			t.Fatalf("err = %v", err)
		}
		want := append(append([]string{}, head...), rollbackAll[2], rollbackAll[3])
		saEqualLines(t, rec.lines(), want)
		if outcome.Step != ServiceAccountHandoffStepMissingCredentials || !outcome.Rollback.AccountGone {
			t.Errorf("outcome = %+v", outcome)
		}
	})

	t.Run("e create timeout expires during the token waits", func(t *testing.T) {
		// 401 without Retry-After, and a long retry base, so the context interrupts the wait.
		f := &saFake{}
		c, rec := newSATestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/auth/access_token" {
				saWriteJSON(w, 401, "{\"ok\":false}")
				return
			}
			f.handler(w, r)
		})
		serviceAccountRetryBase = 10 * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, outcome, err := c.CreateServiceAccountWithHandoff(ctx, map[string]any{"identifier": saTestIdentifier}, "bot_ci")
		if !errors.Is(err, ErrServiceAccountHandoff) {
			t.Fatalf("err = %v", err)
		}
		got := rec.lines()
		saEqualLines(t, got[len(got)-4:], rollbackAll)
		if !outcome.Rollback.AccountGone {
			t.Errorf("the rollback must still run after the context expired: %+v", outcome.Rollback)
		}
	})
}

func TestServiceAccountHandoff_RollbackFails(t *testing.T) {
	t.Run("a disable fails", func(t *testing.T) {
		f := &saFake{secretPost: map[string]int{saIDName: 422}, patchStatus: 500}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if !errors.Is(err, ErrServiceAccountHandoff) {
			t.Fatal(err)
		}
		for _, l := range rec.lines() {
			if l == "DELETE /v1/blueprints/_user/entities/bot@serviceaccounts.getport.io" {
				t.Errorf("no entity DELETE after a failed disable")
			}
		}
		rb := outcome.Rollback
		if rb.AccountGone || rb.AccountDisabled || len(rb.Failures) != 1 || rb.Failures[0].Status != 500 || rb.Failures[0].TraceID != "trace-patch" {
			t.Errorf("rollback = %+v", rb)
		}
		if len(outcome.Written) != 0 {
			t.Errorf("written = %v", outcome.Written)
		}
	})
	t.Run("b disable ok, entity delete fails", func(t *testing.T) {
		f := &saFake{secretPost: map[string]int{saIDName: 422}, delStatus: 500}
		_, _, _, outcome, _ := saHandoff(t, f, "bot_ci", context.Background())
		rb := outcome.Rollback
		if rb.AccountGone || !rb.AccountDisabled {
			t.Errorf("rollback = %+v", rb)
		}
	})
	t.Run("c secret delete fails, account gone", func(t *testing.T) {
		f := &saFake{secretPost: map[string]int{saSecretName: 422}, secretDel: map[string]int{saIDName: 500}}
		_, _, _, outcome, _ := saHandoff(t, f, "bot_ci", context.Background())
		rb := outcome.Rollback
		if !rb.AccountGone || !reflect.DeepEqual(rb.LeftoverSecrets, []string{saIDName}) {
			t.Errorf("rollback = %+v", rb)
		}
	})
	t.Run("d secret delete and entity delete fail", func(t *testing.T) {
		f := &saFake{secretPost: map[string]int{saSecretName: 422}, secretDel: map[string]int{saIDName: 500}, delStatus: 500}
		_, _, _, outcome, _ := saHandoff(t, f, "bot_ci", context.Background())
		if outcome.Rollback.AccountGone || !reflect.DeepEqual(outcome.Written, []string{saIDName}) {
			t.Errorf("outcome = %+v", outcome)
		}
		encoded, _ := json.Marshal(outcome)
		saNoSecrets(t, "outcome", string(encoded))
	})
}

func TestServiceAccountHandoff_PreCheck(t *testing.T) {
	t.Run("first secret exists", func(t *testing.T) {
		f := &saFake{secretGet: map[string]int{saIDName: 200}}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if !errors.Is(err, ErrServiceAccountHandoffSecretExists) || !outcome.SecretExists || outcome.FailedSecret != saIDName {
			t.Fatalf("err = %v outcome = %+v", err, outcome)
		}
		saEqualLines(t, rec.lines(), []string{"GET /v1/organization/secrets/" + saIDName})
	})
	t.Run("second secret exists", func(t *testing.T) {
		f := &saFake{secretGet: map[string]int{saSecretName: 200}}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if !errors.Is(err, ErrServiceAccountHandoffSecretExists) || outcome.FailedSecret != saSecretName {
			t.Fatalf("err = %v outcome = %+v", err, outcome)
		}
		saEqualLines(t, rec.lines(), []string{"GET /v1/organization/secrets/" + saIDName, "GET /v1/organization/secrets/" + saSecretName})
	})
	t.Run("lookup forbidden", func(t *testing.T) {
		f := &saFake{secretGetAll: 403}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		var apiErr *ServiceAccountError
		if !errors.As(err, &apiErr) || apiErr.Status != 403 || outcome.Step != ServiceAccountHandoffStepPrecheck {
			t.Fatalf("err = %v outcome = %+v", err, outcome)
		}
		for _, l := range rec.lines() {
			if strings.HasPrefix(l, "POST") {
				t.Errorf("nothing may be created, saw %s", l)
			}
		}
	})
	t.Run("create fails", func(t *testing.T) {
		f := &saFake{createStatus: 422}
		_, rec, _, outcome, err := saHandoff(t, f, "bot_ci", context.Background())
		if err == nil || outcome.Step != ServiceAccountHandoffStepCreate {
			t.Fatalf("err = %v outcome = %+v", err, outcome)
		}
		for _, l := range rec.lines() {
			if strings.HasPrefix(l, "DELETE") || strings.HasPrefix(l, "PATCH") {
				t.Errorf("no rollback when nothing was created, saw %s", l)
			}
		}
	})
}

func TestServiceAccountHandoffSecretName(t *testing.T) {
	pattern := regexp.MustCompile(`^[A-Za-z0-9-_]*$`)
	id, secret := ServiceAccountHandoffSecretNames("bot_ci")
	if id != "bot_ci_client_id" || secret != "bot_ci_client_secret" {
		t.Errorf("names = %q %q", id, secret)
	}
	long := strings.Repeat("a", ServiceAccountHandoffMaxBaseLength)
	id, secret = ServiceAccountHandoffSecretNames(long)
	for _, n := range []string{id, secret} {
		if len(n) > 100 || !pattern.MatchString(n) {
			t.Errorf("name %q is not a valid secret name", n)
		}
	}
}

func TestServiceAccountHandoffSecretMetadata(t *testing.T) {
	c, _ := newSATestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "with_value") {
			saWriteJSON(w, 200, `{"ok":true,"secret":{"secretName":"with_value","secretValue":"x"}}`)
			return
		}
		saWriteJSON(w, 200, `{"ok":true,"secret":{"secretName":"n","description":"d","createdAt":"c","updatedAt":"u"}}`)
	})
	s, err := c.GetServiceAccountHandoffSecret(context.Background(), "n")
	if err != nil || s.SecretName != "n" || s.UpdatedAt != "u" || s.ValueReturned {
		t.Errorf("secret = %+v err = %v", s, err)
	}
	s, err = c.GetServiceAccountHandoffSecret(context.Background(), "with_value")
	if err != nil || !s.ValueReturned {
		t.Errorf("secret = %+v err = %v", s, err)
	}
}
