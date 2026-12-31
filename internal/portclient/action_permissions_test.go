// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// actionPermissionsTestServer answers each request with the next scripted response and records the requests.
type actionPermissionsTestServer struct {
	mu        sync.Mutex
	responses []actionPermissionsTestResponse
	requests  []string // "METHOD path body"
}

type actionPermissionsTestResponse struct {
	status int
	body   string
	header map[string]string
}

func (s *actionPermissionsTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	s.requests = append(s.requests, r.Method+" "+r.URL.EscapedPath()+" "+string(raw))
	resp := actionPermissionsTestResponse{status: http.StatusOK, body: "{}"}
	if len(s.responses) > 0 {
		resp = s.responses[0]
		if len(s.responses) > 1 {
			s.responses = s.responses[1:]
		}
	}
	for k, v := range resp.header {
		w.Header().Set(k, v)
	}
	w.WriteHeader(resp.status)
	_, _ = w.Write([]byte(resp.body))
}

func (s *actionPermissionsTestServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

// newActionPermissionsTestClient returns a client of a scripted server, with the waits shortened and recorded.
func newActionPermissionsTestClient(t *testing.T, responses ...actionPermissionsTestResponse) (*Client, *actionPermissionsTestServer, *[]time.Duration) {
	t.Helper()
	server := &actionPermissionsTestServer{responses: responses}
	srv := httptest.NewServer(server)
	t.Cleanup(srv.Close)
	var waits []time.Duration
	previous := actionPermissionsSleep
	actionPermissionsSleep = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		return ctx.Err()
	}
	t.Cleanup(func() { actionPermissionsSleep = previous })
	return NewClient(srv.URL, "", "", "test-token"), server, &waits
}

func actionPermissionsRepeat(r actionPermissionsTestResponse, n int) []actionPermissionsTestResponse {
	out := make([]actionPermissionsTestResponse, n)
	for i := range out {
		out[i] = r
	}
	return out
}

const actionPermissionsTestBody = `{"ok":true,"permissions":{"execute":{"roles":["Admin"]},"approve":{}}}`

func TestActionPermissionsClient_RetriesRateLimit(t *testing.T) {
	cases := map[string]map[string]string{
		"Retry-After":       {"Retry-After": "0"},
		"X-Ratelimit-Reset": {"X-Ratelimit-Reset": "0"},
		"no header":         nil,
	}
	for name, header := range cases {
		for _, method := range []string{http.MethodGet, http.MethodPatch} {
			t.Run(name+" "+method, func(t *testing.T) {
				client, server, _ := newActionPermissionsTestClient(t,
					actionPermissionsTestResponse{status: http.StatusTooManyRequests, body: `{"ok":false}`, header: header},
					actionPermissionsTestResponse{status: http.StatusOK, body: actionPermissionsTestBody})
				var err error
				if method == http.MethodGet {
					_, err = client.GetActionPermissions(context.Background(), "a")
				} else {
					err = client.PatchActionPermissions(context.Background(), "a", ActionPermissionsPatch{Execute: &ActionPermissionsSidePatch{Roles: ActionPermissionsList([]string{"Admin"})}})
				}
				if err != nil {
					t.Fatal(err)
				}
				if server.count() != 2 {
					t.Fatalf("requests: %d, want 2", server.count())
				}
			})
		}
	}
}

func TestActionPermissionsClient_RateLimitWaits(t *testing.T) {
	client, _, waits := newActionPermissionsTestClient(t,
		actionPermissionsTestResponse{status: http.StatusTooManyRequests, header: map[string]string{"Retry-After": "2"}},
		actionPermissionsTestResponse{status: http.StatusTooManyRequests, header: map[string]string{"Retry-After": "999"}},
		actionPermissionsTestResponse{status: http.StatusTooManyRequests},
		actionPermissionsTestResponse{status: http.StatusTooManyRequests},
		actionPermissionsTestResponse{status: http.StatusOK, body: actionPermissionsTestBody})
	if _, err := client.GetActionPermissions(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{2 * time.Second, actionPermissionsMaxWait, actionPermissionsBaseDelay * 4, actionPermissionsBaseDelay * 8}
	if len(*waits) != len(want) {
		t.Fatalf("waits %v, want %v", *waits, want)
	}
	for i := range want {
		if (*waits)[i] != want[i] {
			t.Fatalf("waits %v, want %v", *waits, want)
		}
	}
}

func TestActionPermissionsClient_GivesUpAfterSixRateLimits(t *testing.T) {
	client, server, _ := newActionPermissionsTestClient(t, actionPermissionsRepeat(actionPermissionsTestResponse{status: http.StatusTooManyRequests}, 10)...)
	_, err := client.GetActionPermissions(context.Background(), "a")
	var apiErr *ActionPermissionsError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("want a 429 error, got %v", err)
	}
	if server.count() != 6 {
		t.Fatalf("requests: %d, want 6", server.count())
	}
}

func TestActionPermissionsClient_PatchIsNotRetried(t *testing.T) {
	for _, status := range []int{400, 403, 409, 413, 422, 500, 503, 404} {
		client, server, _ := newActionPermissionsTestClient(t, actionPermissionsRepeat(actionPermissionsTestResponse{status: status, body: `{"ok":false,"message":"no"}`}, 5)...)
		err := client.PatchActionPermissions(context.Background(), "a", ActionPermissionsPatch{Execute: &ActionPermissionsSidePatch{Roles: ActionPermissionsList(nil)}})
		var apiErr *ActionPermissionsError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != status {
			t.Fatalf("status %d: want a typed error, got %v", status, err)
		}
		if server.count() != 1 {
			t.Fatalf("status %d: requests: %d, want 1", status, server.count())
		}
	}
}

func TestActionPermissionsClient_CreatePathRetriesNotFound(t *testing.T) {
	notFound := actionPermissionsTestResponse{status: http.StatusNotFound, body: `{"ok":false}`}
	client, server, waits := newActionPermissionsTestClient(t, notFound, notFound, actionPermissionsTestResponse{status: http.StatusOK, body: `{"ok":true}`})
	patch := ActionPermissionsPatch{Execute: &ActionPermissionsSidePatch{Roles: ActionPermissionsList([]string{"Admin"})}}
	if err := client.PatchActionPermissionsOnCreate(context.Background(), "a", patch); err != nil {
		t.Fatal(err)
	}
	if server.count() != 3 {
		t.Fatalf("requests: %d, want 3", server.count())
	}
	if len(*waits) != 2 || (*waits)[0] != actionPermissionsNotFoundStep || (*waits)[1] != 2*actionPermissionsNotFoundStep {
		t.Fatalf("waits %v", *waits)
	}

	client, server, _ = newActionPermissionsTestClient(t, notFound, actionPermissionsTestResponse{status: http.StatusOK, body: actionPermissionsTestBody})
	if _, err := client.GetActionPermissionsOnCreate(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if server.count() != 2 {
		t.Fatalf("requests: %d, want 2", server.count())
	}

	// The retry is bounded.
	client, server, _ = newActionPermissionsTestClient(t, actionPermissionsRepeat(notFound, 20)...)
	if _, err := client.GetActionPermissionsOnCreate(context.Background(), "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if server.count() != actionPermissionsMaxNotFoundAttempts {
		t.Fatalf("requests: %d, want %d", server.count(), actionPermissionsMaxNotFoundAttempts)
	}
}

func TestActionPermissionsClient_ReadAndUpdateNeverRetryNotFound(t *testing.T) {
	notFound := actionPermissionsTestResponse{status: http.StatusNotFound, body: `{"ok":false}`}
	client, server, _ := newActionPermissionsTestClient(t, actionPermissionsRepeat(notFound, 5)...)
	if _, err := client.GetActionPermissions(context.Background(), "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if server.count() != 1 {
		t.Fatalf("Read GET requests: %d, want 1", server.count())
	}
	client, server, _ = newActionPermissionsTestClient(t, actionPermissionsRepeat(notFound, 5)...)
	err := client.PatchActionPermissions(context.Background(), "a", ActionPermissionsPatch{Approve: &ActionPermissionsSidePatch{Roles: ActionPermissionsList(nil)}})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if server.count() != 1 {
		t.Fatalf("Update PATCH requests: %d, want 1", server.count())
	}
}

func TestActionPermissionsClient_GetRetriesTransientFailures(t *testing.T) {
	client, server, _ := newActionPermissionsTestClient(t,
		actionPermissionsTestResponse{status: http.StatusBadGateway},
		actionPermissionsTestResponse{status: http.StatusServiceUnavailable},
		actionPermissionsTestResponse{status: http.StatusOK, body: actionPermissionsTestBody})
	if _, err := client.GetActionPermissions(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if server.count() != 3 {
		t.Fatalf("requests: %d, want 3", server.count())
	}
	client, server, _ = newActionPermissionsTestClient(t, actionPermissionsRepeat(actionPermissionsTestResponse{status: http.StatusServiceUnavailable}, 10)...)
	if _, err := client.GetActionPermissions(context.Background(), "a"); err == nil {
		t.Fatal("want an error")
	}
	if server.count() != actionPermissionsMaxTransientRetries {
		t.Fatalf("requests: %d, want %d", server.count(), actionPermissionsMaxTransientRetries)
	}
	// A 500 on GET is not transient.
	client, server, _ = newActionPermissionsTestClient(t, actionPermissionsRepeat(actionPermissionsTestResponse{status: http.StatusInternalServerError}, 10)...)
	if _, err := client.GetActionPermissions(context.Background(), "a"); err == nil || server.count() != 1 {
		t.Fatalf("a 500 must not be retried: %v, %d requests", err, server.count())
	}
}

func TestActionPermissionsClient_DecodesResponses(t *testing.T) {
	ok := []string{
		`{"ok":true,"permissions":{"execute":{"roles":["Admin"],"ownedByTeam":true,"extra":1},"approve":{}},"more":"ignored"}`,
		`{"execute":{"roles":["Admin"],"ownedByTeam":true},"approve":{}}`,
		`{"permissions":{"execute":{"roles":["Admin"],"ownedByTeam":true}}}`,
	}
	for _, body := range ok {
		client, _, _ := newActionPermissionsTestClient(t, actionPermissionsTestResponse{status: http.StatusOK, body: body})
		permissions, err := client.GetActionPermissions(context.Background(), "a")
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if len(permissions.Execute.Roles) != 1 || permissions.Execute.Roles[0] != "Admin" || !permissions.Execute.OwnedByTeam {
			t.Fatalf("%s: decoded %+v", body, permissions)
		}
	}
	bad := map[string]string{
		"ok false":  `{"ok":false,"error":"x"}`,
		"empty":     ``,
		"not json":  `<html>`,
		"no object": `{"ok":true}`,
	}
	for name, body := range bad {
		client, _, _ := newActionPermissionsTestClient(t, actionPermissionsTestResponse{status: http.StatusOK, body: body})
		if _, err := client.GetActionPermissions(context.Background(), "a"); !errors.Is(err, ErrActionPermissionsResponse) {
			t.Fatalf("%s: want ErrActionPermissionsResponse, got %v", name, err)
		}
	}
	// A 2xx PATCH with an empty body, or any body, succeeds; an explicit ok:false does not.
	patch := ActionPermissionsPatch{Execute: &ActionPermissionsSidePatch{Roles: ActionPermissionsList([]string{"Admin"})}}
	for _, body := range []string{``, `{"ok":true}`, `{"anything":1}`, `not json`} {
		client, _, _ := newActionPermissionsTestClient(t, actionPermissionsTestResponse{status: http.StatusOK, body: body})
		if err := client.PatchActionPermissions(context.Background(), "a", patch); err != nil {
			t.Fatalf("PATCH body %q: %v", body, err)
		}
	}
	client, _, _ := newActionPermissionsTestClient(t, actionPermissionsTestResponse{status: http.StatusOK, body: `{"ok":false}`})
	if err := client.PatchActionPermissions(context.Background(), "a", patch); !errors.Is(err, ErrActionPermissionsResponse) {
		t.Fatalf("want ErrActionPermissionsResponse, got %v", err)
	}
}

func TestActionPermissionsClient_PatchBodyAndPath(t *testing.T) {
	client, server, _ := newActionPermissionsTestClient(t, actionPermissionsTestResponse{status: http.StatusOK, body: `{"ok":true}`})
	yes := true
	patch := ActionPermissionsPatch{
		Execute: &ActionPermissionsSidePatch{Users: ActionPermissionsList(nil), Roles: ActionPermissionsList([]string{"Admin"}), OwnedByTeam: &yes, Policy: ActionPermissionsPolicy(nil)},
		Approve: &ActionPermissionsSidePatch{Teams: ActionPermissionsList([]string{"t"}), Policy: ActionPermissionsPolicy([]byte(`{ "conditions": ["true"] }`))},
	}
	if err := client.PatchActionPermissions(context.Background(), "my/action id", patch); err != nil {
		t.Fatal(err)
	}
	want := `PATCH /v1/actions/my%2Faction%20id/permissions {"execute":{"users":[],"roles":["Admin"],"ownedByTeam":true,"policy":null},"approve":{"teams":["t"],"policy":{"conditions":["true"]}}}`
	if got := server.requests[0]; got != want {
		t.Fatalf("request %q, want %q", got, want)
	}
	if (ActionPermissionsPatch{}).Empty() == false || (ActionPermissionsPatch{Execute: &ActionPermissionsSidePatch{}}).Empty() == false {
		t.Fatal("a patch without keys must be empty")
	}
	if patch.Empty() {
		t.Fatal("a patch with keys must not be empty")
	}
}

func TestActionPermissionsClient_RefreshesTokenOnce(t *testing.T) {
	var mu sync.Mutex
	tokens, gets := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/v1/auth/access_token" {
			tokens++
			_, _ = w.Write([]byte(`{"ok":true,"accessToken":"t","expiresIn":3600}`))
			return
		}
		gets++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	client := NewClient(srv.URL, "id", "secret", "")
	_, err := client.GetActionPermissions(context.Background(), "a")
	var apiErr *ActionPermissionsError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("want a 401 error, got %v", err)
	}
	if gets != 2 || tokens != 2 {
		t.Fatalf("GETs %d and token requests %d, want 2 and 2 (one refresh)", gets, tokens)
	}
}

func TestActionPermissionsClient_ContextStopsRetries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := NewClient(srv.URL, "", "", "token")
	if _, err := client.GetActionPermissions(ctx, "a"); err == nil {
		t.Fatal("a cancelled context must stop the request")
	}
}

// A just-created action can answer 404 for many seconds: the Create path keeps waiting, with a capped step.
func TestActionPermissionsClient_CreatePathWaitsLongForNewAction(t *testing.T) {
	notFound := actionPermissionsTestResponse{status: http.StatusNotFound, body: `{"ok":false}`}
	responses := append(actionPermissionsRepeat(notFound, 12), actionPermissionsTestResponse{status: http.StatusOK, body: actionPermissionsTestBody})
	client, server, waits := newActionPermissionsTestClient(t, responses...)
	if _, err := client.GetActionPermissionsOnCreate(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if server.count() != 13 {
		t.Fatalf("requests: %d, want 13", server.count())
	}
	var total time.Duration
	for _, wait := range *waits {
		if wait > actionPermissionsMaxNotFoundWait {
			t.Fatalf("wait %v is over the cap %v", wait, actionPermissionsMaxNotFoundWait)
		}
		total += wait
	}
	if total < 10*actionPermissionsNotFoundStep {
		t.Fatalf("total wait %v is too short", total)
	}
}

// V02 as amended (TF-46 Review F2, deviation DV1): the Create path gives up with the 404 after 16 requests in all, and
// no wait is longer than the cap.
func TestActionPermissionsClient_CreatePathGivesUpAfterSixteenNotFounds(t *testing.T) {
	notFound := actionPermissionsTestResponse{status: http.StatusNotFound, body: `{"ok":false}`}
	client, server, waits := newActionPermissionsTestClient(t, actionPermissionsRepeat(notFound, 40)...)
	_, err := client.GetActionPermissionsOnCreate(context.Background(), "a")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if server.count() != actionPermissionsMaxNotFoundAttempts || actionPermissionsMaxNotFoundAttempts != 16 {
		t.Fatalf("requests: %d, want %d (16)", server.count(), actionPermissionsMaxNotFoundAttempts)
	}
	if len(*waits) != 15 {
		t.Fatalf("waits: %d, want 15", len(*waits))
	}
	for _, wait := range *waits {
		if wait > actionPermissionsMaxNotFoundWait {
			t.Fatalf("wait %v is over the cap %v", wait, actionPermissionsMaxNotFoundWait)
		}
	}
}

// The Create path also repeats a 2xx answer whose envelope says ok:false; Read and Update do not.
func TestActionPermissionsClient_CreatePathRetriesNotOK(t *testing.T) {
	notOK := actionPermissionsTestResponse{status: http.StatusOK, body: `{"ok":false}`}
	ok := actionPermissionsTestResponse{status: http.StatusOK, body: actionPermissionsTestBody}
	patch := ActionPermissionsPatch{Execute: &ActionPermissionsSidePatch{Roles: ActionPermissionsList([]string{"Admin"})}}

	client, server, _ := newActionPermissionsTestClient(t, notOK, notOK, ok)
	if err := client.PatchActionPermissionsOnCreate(context.Background(), "a", patch); err != nil {
		t.Fatal(err)
	}
	if server.count() != 3 {
		t.Fatalf("patch requests: %d, want 3", server.count())
	}

	client, server, _ = newActionPermissionsTestClient(t, notOK, ok)
	if _, err := client.GetActionPermissionsOnCreate(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if server.count() != 2 {
		t.Fatalf("get requests: %d, want 2", server.count())
	}

	client, server, _ = newActionPermissionsTestClient(t, actionPermissionsRepeat(notOK, 40)...)
	if _, err := client.GetActionPermissionsOnCreate(context.Background(), "a"); !errors.Is(err, ErrActionPermissionsResponse) {
		t.Fatalf("want ErrActionPermissionsResponse, got %v", err)
	}
	if server.count() != actionPermissionsMaxNotFoundAttempts {
		t.Fatalf("requests: %d, want %d", server.count(), actionPermissionsMaxNotFoundAttempts)
	}

	client, server, _ = newActionPermissionsTestClient(t, notOK, ok)
	if _, err := client.GetActionPermissions(context.Background(), "a"); !errors.Is(err, ErrActionPermissionsResponse) {
		t.Fatalf("want ErrActionPermissionsResponse, got %v", err)
	}
	if server.count() != 1 {
		t.Fatalf("read requests: %d, want 1", server.count())
	}
	if err := client.PatchActionPermissions(context.Background(), "a", patch); err != nil {
		t.Fatal(err)
	}
}
