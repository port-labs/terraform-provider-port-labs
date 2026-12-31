// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// Bounds of the waits of create, update and delete. They are not configurable: the provider waits for a terminal
// state and the docs state the bounds. Variables so that tests can shorten them.
var (
	integrationCreateWaitTimeout = 10 * time.Minute
	integrationUpdateWaitTimeout = 10 * time.Minute
	integrationDeleteWaitTimeout = 10 * time.Minute

	integrationWaitInterval    = 2 * time.Second
	integrationWaitMaxInterval = 15 * time.Second
	integrationWaitSleep       = func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
)

type integrationState int

const (
	integrationAbsent integrationState = iota
	integrationPending
	integrationReady
	integrationFailed
	integrationUnexpected
)

type integrationWaitTarget int

const (
	// integrationWaitAppear is done at the first GET that finds the integration.
	integrationWaitAppear integrationWaitTarget = iota
	// integrationWaitSettled is done when the integration is found and its status is ready.
	integrationWaitSettled
	// integrationWaitGone is done when the integration is absent.
	integrationWaitGone
)

// integrationWaitError ends a wait. Last is the last integration found, nil when it was never found.
type integrationWaitError struct {
	ID      string
	Status  string
	Message string
	Timeout bool
	Last    *portclient.Integration
	Err     error
}

func (e *integrationWaitError) Error() string {
	switch {
	case e.Timeout:
		if e.Status != "" {
			return fmt.Sprintf("integration %q did not reach the expected state in time, its last status is %q", e.ID, e.Status)
		}
		return fmt.Sprintf("integration %q did not reach the expected state in time", e.ID)
	case e.Err != nil:
		return fmt.Sprintf("waiting for integration %q: %v", e.ID, e.Err)
	}
	out := fmt.Sprintf("integration %q has the status %q", e.ID, e.Status)
	if e.Message != "" {
		out += ": " + e.Message
	}
	return out
}

func (e *integrationWaitError) Unwrap() error { return e.Err }

// integrationStatus is the one status function of create, update and delete: it reads the integration once and
// classifies it. Absent is a 404; Creating, Updating and Deleting are pending; Running and no status are ready;
// Error and UnHealthy are failed; any other status is unexpected.
func integrationStatus(ctx context.Context, client *portclient.Client, id string) (*portclient.Integration, integrationState, error) {
	integration, err := client.GetIntegration(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		return nil, integrationAbsent, nil
	}
	if err != nil {
		return nil, integrationAbsent, err
	}
	status := ""
	if integration.Status != nil {
		status = *integration.Status
	}
	switch status {
	case "", "Running":
		return integration, integrationReady, nil
	case "Creating", "Updating", "Deleting":
		return integration, integrationPending, nil
	case "Error", "UnHealthy":
		return integration, integrationFailed, nil
	}
	return integration, integrationUnexpected, nil
}

// waitIntegration polls until the target is reached, the timeout passes or ctx ends. It returns the last integration
// found. A failed or unexpected status ends the wait at once with the status and Port's own message.
func waitIntegration(ctx context.Context, client *portclient.Client, id string, target integrationWaitTarget, timeout time.Duration) (*portclient.Integration, error) {
	deadline := time.Now().Add(timeout)
	interval := integrationWaitInterval
	var last *portclient.Integration
	lastStatus := ""
	for {
		integration, state, err := integrationStatus(ctx, client, id)
		if err != nil {
			return last, &integrationWaitError{ID: id, Err: err, Last: last}
		}
		if integration != nil {
			last = integration
			lastStatus = ""
			if integration.Status != nil {
				lastStatus = *integration.Status
			}
		}
		switch {
		case target == integrationWaitGone && state == integrationAbsent:
			return nil, nil
		case target == integrationWaitAppear && state != integrationAbsent:
			// A self-hosted integration does not run until the user deploys it, so its status never matters here.
			return integration, nil
		case state == integrationFailed || state == integrationUnexpected:
			message := ""
			if integration.StatusMessage != nil {
				message = *integration.StatusMessage
			}
			return last, &integrationWaitError{ID: id, Status: lastStatus, Message: message, Last: last}
		case target == integrationWaitSettled && state == integrationReady:
			return integration, nil
		}
		if !time.Now().Add(interval).Before(deadline) {
			return last, &integrationWaitError{ID: id, Status: lastStatus, Timeout: true, Last: last}
		}
		if err := integrationWaitSleep(ctx, interval); err != nil {
			return last, &integrationWaitError{ID: id, Err: err, Last: last}
		}
		if interval *= 2; interval > integrationWaitMaxInterval {
			interval = integrationWaitMaxInterval
		}
	}
}
