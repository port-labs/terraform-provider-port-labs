// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestPageCreate_waitsForBlueprintRole(t *testing.T) {
	wait, interval := pageRolePropagationWait, pageRolePropagationInterval
	pageRolePropagationWait, pageRolePropagationInterval = 5*time.Second, time.Millisecond
	t.Cleanup(func() { pageRolePropagationWait, pageRolePropagationInterval = wait, interval })

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= 6 { // more than pageMaxAttempts
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_found","message":"Role with name \"bp-moderator\" was not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"page":{"identifier":"example","type":"dashboard"}}`))
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "", "", "test-token")
	if _, err := client.CreatePage(context.Background(), map[string]any{"identifier": "example", "type": "dashboard"}); err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if got := calls.Load(); got != 7 {
		t.Fatalf("calls = %d, want 7", got)
	}
}

func TestPageCreate_otherNotFoundIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false,"error":"not_found","message":"Blueprint \"x\" was not found"}`))
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "", "", "test-token")
	if _, err := client.CreatePage(context.Background(), map[string]any{"identifier": "example", "type": "dashboard"}); err == nil {
		t.Fatal("CreatePage: want an error")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}
