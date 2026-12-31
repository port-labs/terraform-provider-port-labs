// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"time"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// Port applies some changes to an entity a moment after it answers the write: a team or a relation can be missing
// from a read right after a create or an update, and a deleted entity can still be served for a few seconds. The
// resource therefore reads the entity again after a write, for at most entitySettleTimeout, until it shows what was
// written. Running out of time is not an error: the state keeps the planned values, so the next plan shows any
// difference Port really has. A zero timeout turns the wait off.
var (
	entitySettleTimeout  = 30 * time.Second
	entitySettleInterval = time.Second
)

// entityAwaitSettled reads the entity until settled accepts it, the timeout passes, the context ends, or a read
// fails with anything but a not-found answer (the entity may not be visible yet).
func entityAwaitSettled(ctx context.Context, c *portclient.Client, blueprint, identifier string, settled func(*portclient.Entity) bool) {
	if entitySettleTimeout <= 0 {
		return
	}
	deadline := time.Now().Add(entitySettleTimeout)
	for {
		got, err := c.GetEntity(ctx, blueprint, identifier)
		if err == nil && settled(got) {
			return
		}
		if err != nil && !errors.Is(err, portclient.ErrNotFound) {
			return
		}
		if !entityPause(ctx, deadline) {
			return
		}
	}
}

// entityAwaitGone reads the entity until Port answers not found, with the same limits as entityAwaitSettled.
func entityAwaitGone(ctx context.Context, c *portclient.Client, blueprint, identifier string) {
	if entitySettleTimeout <= 0 {
		return
	}
	deadline := time.Now().Add(entitySettleTimeout)
	for {
		if _, err := c.GetEntity(ctx, blueprint, identifier); err != nil {
			return
		}
		if !entityPause(ctx, deadline) {
			return
		}
	}
}

// entityPause waits one interval and reports whether another read is still allowed.
func entityPause(ctx context.Context, deadline time.Time) bool {
	if !time.Now().Add(entitySettleInterval).Before(deadline) {
		return false
	}
	timer := time.NewTimer(entitySettleInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// entitySettledAs accepts an entity whose owned values equal the planned ones.
func entitySettledAs(ctx context.Context, plan entityModel, owned entityOwned) func(*portclient.Entity) bool {
	return func(e *portclient.Entity) bool {
		got, diags := entityOwnedModel(ctx, flattenEntity(e), plan, owned)
		if diags.HasError() {
			return true
		}
		return got.Title.Equal(plan.Title) && got.Icon.Equal(plan.Icon) && got.Teams.Equal(plan.Teams) &&
			got.Properties.Equal(plan.Properties) && got.Relations.Equal(plan.Relations)
	}
}
