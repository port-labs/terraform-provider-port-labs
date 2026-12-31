// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"sync"
	"testing"

	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
)

var (
	defaultEntitySettleTimeout = entitySettleTimeout
	enableEntitySettleOnce     sync.Once
)

// The unit tests script every request Port receives, so they run without the wait for Port to settle. This holds
// when TF_ACC is set too, because `TF_ACC=1 go test ./...` runs the unit tests in the same binary as the
// acceptance tests.
func init() {
	entitySettleTimeout = 0
}

// entityAccPreCheck runs the acceptance pre-check and restores the wait for Port to settle, which the entity
// acceptance tests need against a real organization. It runs after the serial unit tests have finished, because
// parallel acceptance tests pause until then.
func entityAccPreCheck(t *testing.T) {
	t.Helper()
	portacctest.PreCheck(t)
	enableEntitySettleOnce.Do(func() { entitySettleTimeout = defaultEntitySettleTimeout })
}
