//go:build ((darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)) && ambi_metrics

package ui

func (w *wgpuSurface) SetNextFrame(frame uint64) {
	w.s.SetNextFrame(frame)
}
