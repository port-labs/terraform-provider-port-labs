// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// testIntegrationScript answers GETs of one integration from a script: "404", "" (found, no status) or a status. The
// last entry repeats.
func testIntegrationScript(t *testing.T, script ...string) (*portclient.Client, func() int) {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		step := script[min(calls, len(script)-1)]
		calls++
		mu.Unlock()
		switch step {
		case "404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_found","message":"integration not found"}`))
		case "":
			_, _ = w.Write([]byte(`{"ok":true,"integration":{"installationId":"example-integration"}}`))
		default:
			status, message, _ := strings.Cut(step, "|")
			_, _ = fmt.Fprintf(w, `{"ok":true,"integration":{"installationId":"example-integration","statusInfo":{"integrationStatus":{"status":%q,"message":%q}}}}`, status, message)
		}
	}))
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "", "", "test-token"), func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

func TestIntegrationWait(t *testing.T) {
	var slept []time.Duration
	oldSleep, oldInterval, oldMax := integrationWaitSleep, integrationWaitInterval, integrationWaitMaxInterval
	integrationWaitSleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		return ctx.Err()
	}
	integrationWaitInterval, integrationWaitMaxInterval = time.Millisecond, 4*time.Millisecond
	t.Cleanup(func() {
		integrationWaitSleep, integrationWaitInterval, integrationWaitMaxInterval = oldSleep, oldInterval, oldMax
	})

	const id = "example-integration"
	run := func(t *testing.T, target integrationWaitTarget, timeout time.Duration, script ...string) (*portclient.Integration, int, error) {
		t.Helper()
		slept = nil
		client, calls := testIntegrationScript(t, script...)
		found, err := waitIntegration(t.Context(), client, id, target, timeout)
		return found, calls(), err
	}
	t.Run("appear: the first answer that finds it, whatever its status", func(t *testing.T) {
		found, calls, err := run(t, integrationWaitAppear, time.Minute, "404", "404", "Creating")
		if err != nil || found == nil || calls != 3 {
			t.Fatalf("%v %v %d", found, err, calls)
		}
		if len(slept) != 2 || slept[0] != time.Millisecond || slept[1] != 2*time.Millisecond {
			t.Fatalf("the interval doubles: %v", slept)
		}
		if _, _, err := run(t, integrationWaitAppear, time.Minute, "Error|x"); err != nil {
			t.Fatalf("an integration that exists has appeared: %v", err)
		}
	})
	t.Run("settled: waits through Creating and Updating until Running", func(t *testing.T) {
		found, calls, err := run(t, integrationWaitSettled, time.Minute, "404", "Creating", "Updating", "Running")
		if err != nil || found == nil || calls != 4 {
			t.Fatalf("%v %v %d", found, err, calls)
		}
		if len(slept) != 3 || slept[2] != 4*time.Millisecond {
			t.Fatalf("the interval is capped: %v", slept)
		}
	})
	t.Run("settled: no status at all is ready", func(t *testing.T) {
		if found, calls, err := run(t, integrationWaitSettled, time.Minute, ""); err != nil || found == nil || calls != 1 {
			t.Fatalf("%v %v %d", found, err, calls)
		}
	})
	t.Run("Error and UnHealthy end the wait at once with Port's message", func(t *testing.T) {
		for _, status := range []string{"Error", "UnHealthy"} {
			found, calls, err := run(t, integrationWaitSettled, time.Minute, "Creating", status+"|the sync failed", "Running")
			var waitErr *integrationWaitError
			if !errors.As(err, &waitErr) || waitErr.Timeout || waitErr.Status != status || waitErr.Message != "the sync failed" || found == nil || calls != 2 {
				t.Fatalf("%s: %v %v %d", status, found, err, calls)
			}
			if !strings.Contains(err.Error(), "the sync failed") || !strings.Contains(err.Error(), status) {
				t.Fatalf("%s: %v", status, err)
			}
		}
	})
	t.Run("an unknown status is an error", func(t *testing.T) {
		_, calls, err := run(t, integrationWaitSettled, time.Minute, "Frozen")
		if err == nil || !strings.Contains(err.Error(), "Frozen") || calls != 1 {
			t.Fatalf("%v %d", err, calls)
		}
	})
	t.Run("gone: found, Deleting, then 404", func(t *testing.T) {
		found, calls, err := run(t, integrationWaitGone, time.Minute, "Running", "Deleting", "404")
		if err != nil || found != nil || calls != 3 {
			t.Fatalf("%v %v %d", found, err, calls)
		}
	})
	t.Run("gone: an integration that is already gone needs one read", func(t *testing.T) {
		if _, calls, err := run(t, integrationWaitGone, time.Minute, "404"); err != nil || calls != 1 {
			t.Fatalf("%v %d", err, calls)
		}
	})
	t.Run("timeout is an error that says so and carries the last status", func(t *testing.T) {
		found, _, err := run(t, integrationWaitSettled, 20*time.Millisecond, "Creating")
		var waitErr *integrationWaitError
		if !errors.As(err, &waitErr) || !waitErr.Timeout || waitErr.Status != "Creating" || found == nil {
			t.Fatalf("%v %v", found, err)
		}
		if _, _, err := run(t, integrationWaitAppear, 20*time.Millisecond, "404"); !errors.As(err, &waitErr) || !waitErr.Timeout {
			t.Fatalf("%v", err)
		}
		if _, _, err := run(t, integrationWaitGone, 20*time.Millisecond, "Deleting"); !errors.As(err, &waitErr) || !waitErr.Timeout {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a cancelled context ends the wait", func(t *testing.T) {
		client, _ := testIntegrationScript(t, "Creating")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := waitIntegration(ctx, client, id, integrationWaitSettled, time.Minute)
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("%v", err)
		}
	})
}
