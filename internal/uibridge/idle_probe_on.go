//go:build ambi_metrics

package uibridge

import (
	"context"
	"sync"
)

// IdleProbeController is implemented by ui in -tags ambi_metrics builds.
type IdleProbeController interface {
	SetActive(active bool)
	Snapshot() IdleProbeSnapshot
	QueryAppState(ctx context.Context, app any) (IdleProbeAppState, error)
	TriggerRedraw(ctx context.Context, app any) error
	OnFirstPresent(fn func())
}

var (
	idleProbeMu   sync.RWMutex
	idleProbeCtrl IdleProbeController
)

// RegisterIdleProbe installs the ui idle probe controller.
func RegisterIdleProbe(ctrl IdleProbeController) {
	idleProbeMu.Lock()
	idleProbeCtrl = ctrl
	idleProbeMu.Unlock()
}

func currentIdleProbe() IdleProbeController {
	idleProbeMu.RLock()
	ctrl := idleProbeCtrl
	idleProbeMu.RUnlock()
	return ctrl
}

// IdleProbeAvailable reports whether ui registered the idle probe.
func IdleProbeAvailable() bool {
	return currentIdleProbe() != nil
}

// IdleProbeSetActive starts recording (after zeroing the counters) or stops it.
func IdleProbeSetActive(active bool) error {
	ctrl := currentIdleProbe()
	if ctrl == nil {
		return ErrIdleProbeUnavailable
	}
	ctrl.SetActive(active)
	return nil
}

// IdleProbeSnapshotNow reads the counters and runtime.MemStats. It stops the
// world briefly and does not allocate.
func IdleProbeSnapshotNow() (IdleProbeSnapshot, error) {
	ctrl := currentIdleProbe()
	if ctrl == nil {
		return IdleProbeSnapshot{}, ErrIdleProbeUnavailable
	}
	return ctrl.Snapshot(), nil
}

// IdleProbeQueryAppState reads app's settle and visibility state on its UI
// thread. The query itself posts to the UI thread and allocates.
func IdleProbeQueryAppState(ctx context.Context, app any) (IdleProbeAppState, error) {
	ctrl := currentIdleProbe()
	if ctrl == nil {
		return IdleProbeAppState{}, ErrIdleProbeUnavailable
	}
	return ctrl.QueryAppState(ctx, app)
}

// IdleProbeTriggerRedraw invalidates every open window of app, for the
// redraw negative control.
func IdleProbeTriggerRedraw(ctx context.Context, app any) error {
	ctrl := currentIdleProbe()
	if ctrl == nil {
		return ErrIdleProbeUnavailable
	}
	return ctrl.TriggerRedraw(ctx, app)
}

// IdleProbeOnFirstPresent registers fn to run once, on the UI thread, when a
// window first presents its current frame.
func IdleProbeOnFirstPresent(fn func()) error {
	ctrl := currentIdleProbe()
	if ctrl == nil {
		return ErrIdleProbeUnavailable
	}
	ctrl.OnFirstPresent(fn)
	return nil
}
