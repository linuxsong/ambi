//go:build ambi_metrics && ((darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64))

package ui

func (w *contextSurface) imageGPUStats() imageGPUStats {
	s := w.ctx.Stats()
	return imageGPUStats{uploads: s.ImageUploads, bytes: s.ImageBytes, cacheBytes: s.ImageCacheBytes}
}
