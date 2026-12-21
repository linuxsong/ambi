//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import "time"

func (w *contextSurface) SetNextFrame(frame uint64) {
	w.s.SetNextFrame(frame)
}

func (w *contextSurface) SetAcquireStallThreshold(threshold time.Duration) {
	w.s.SetAcquireStallThreshold(threshold)
}

func (w *contextSurface) AcquireStalled() bool {
	return w.s.AcquireStalled()
}
