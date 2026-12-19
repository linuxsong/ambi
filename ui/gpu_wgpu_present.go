//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import "time"

func (w *wgpuSurface) SetNextFrame(frame uint64) {
	w.s.SetNextFrame(frame)
}

func (w *wgpuSurface) SetAcquireStallThreshold(threshold time.Duration) {
	w.s.SetAcquireStallThreshold(threshold)
}

func (w *wgpuSurface) AcquireStalled() bool {
	return w.s.AcquireStalled()
}
