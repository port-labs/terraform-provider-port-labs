// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"testing"
	"time"
)

// SetFolderRetryForTest replaces the folder client's sleep and retry base for the test. Tests that use it must
// not run in parallel.
func SetFolderRetryForTest(t *testing.T, base time.Duration, sleep func(context.Context, time.Duration) error) {
	t.Helper()
	oldBase, oldSleep := folderRetryBase, folderSleep
	folderRetryBase = base
	if sleep != nil {
		folderSleep = sleep
	}
	t.Cleanup(func() { folderRetryBase, folderSleep = oldBase, oldSleep })
}

// FolderMaxRateAttemptsForTest is the number of attempts the folder client makes while Port answers 429.
const FolderMaxRateAttemptsForTest = folderMaxRateAttempts

// FolderMaxServerAttemptsForTest is the number of attempts for an idempotent request while Port answers 5xx.
const FolderMaxServerAttemptsForTest = folderMaxServerAttempts
