//go:build !ambi_metrics

package uibridge

import "context"

// IdleProbeAvailable reports false when built without -tags ambi_metrics.
func IdleProbeAvailable() bool { return false }

// IdleProbeSetActive returns ErrIdleProbeUnavailable without -tags ambi_metrics.
func IdleProbeSetActive(bool) error { return ErrIdleProbeUnavailable }

// IdleProbeSnapshotNow returns ErrIdleProbeUnavailable without -tags ambi_metrics.
func IdleProbeSnapshotNow() (IdleProbeSnapshot, error) {
	return IdleProbeSnapshot{}, ErrIdleProbeUnavailable
}

// IdleProbeQueryAppState returns ErrIdleProbeUnavailable without -tags ambi_metrics.
func IdleProbeQueryAppState(context.Context, any) (IdleProbeAppState, error) {
	return IdleProbeAppState{}, ErrIdleProbeUnavailable
}

// IdleProbeTriggerRedraw returns ErrIdleProbeUnavailable without -tags ambi_metrics.
func IdleProbeTriggerRedraw(context.Context, any) error { return ErrIdleProbeUnavailable }

// IdleProbeOnFirstPresent returns ErrIdleProbeUnavailable without -tags ambi_metrics.
func IdleProbeOnFirstPresent(func()) error { return ErrIdleProbeUnavailable }
