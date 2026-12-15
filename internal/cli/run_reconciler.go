package cli

import (
	"context"
	"errors"
	"time"

	"github.com/kunchenguid/no-mistakes/internal/axiapi"
)

// The run-state reconciliation policy lives in internal/axiapi so the MCP
// gateway watches a run exactly the way `no-mistakes axi` does - one owner of
// the subscribe-before-read, reconnect, coalesce, and heartbeat rules. These
// aliases keep the CLI's own spelling.
type (
	runStateSource    = axiapi.RunStateSource
	ipcRunStateSource = axiapi.IPCRunStateSource
	runReconciler     = axiapi.RunReconciler
)

var driveGetRunTimeoutNS = &axiapi.DriveGetRunTimeoutNS

// deadlinePassed reports whether ctx has reached its own deadline, including
// that same window, where the timer has not fired and ctx.Err() is still nil.
// Every caller that has to tell its own bound's expiry from an outer one asks
// this, so there is one answer to "has this deadline passed" rather than a
// per-caller ctx.Err() test that is wrong inside the window.
func deadlinePassed(ctx context.Context) bool {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return true
	}
	deadline, ok := ctx.Deadline()
	return ok && !time.Now().Before(deadline)
}

func newRunReconciler(source runStateSource, runID string) *runReconciler {
	return axiapi.NewRunReconciler(source, runID)
}
