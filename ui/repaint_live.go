package ui

import "image"

type imageLiveSnapshot struct {
	rgba         *image.RGBA
	key, version uint64
}

type paintLiveMeta struct {
	key, version  uint64
	width, height int
}

// paintLiveSource freezes live image metadata that can change without Notify
// because ImageData.Update mutates the object retained by the node.
type paintLiveSource struct {
	n                       *node
	imageKey, imageVersion  uint64
	imageWidth, imageHeight int
}

func (b *builder) syncPaintLiveSources() {
	sources := b.f.paintLiveSources
	for i := range sources {
		s := &sources[i]
		if !b.w.verifying() {
			if snap, ok := b.liveImageSnaps[s.n]; ok {
				s.imageKey, s.imageVersion = snap.key, snap.version
				if snap.rgba != nil {
					s.imageWidth, s.imageHeight = snap.rgba.Rect.Dx(), snap.rgba.Rect.Dy()
				} else {
					s.imageWidth, s.imageHeight = 0, 0
				}
			} else if s.n.slot != nil && s.n.slot.sig.kind == kindImage &&
				(s.imageWidth != s.n.slot.sig.imageW || s.imageHeight != s.n.slot.sig.imageH) {
				s.imageWidth, s.imageHeight = s.n.slot.sig.imageW, s.n.slot.sig.imageH
			}
		}
		if b.w.verify != nil {
			meta := verifyPureValue(b.w, "imageLive", func() paintLiveMeta {
				return paintLiveMeta{s.imageKey, s.imageVersion, s.imageWidth, s.imageHeight}
			})
			if b.w.verify.replaying {
				s.imageKey, s.imageVersion, s.imageWidth, s.imageHeight = meta.key, meta.version, meta.width, meta.height
			}
		}
	}
}

func (f *frame) recordPaintLiveSource(n *node) {
	if n.kind != kindImage || n.img == nil {
		return
	}
	rgba, key, ver := n.img.snapshot()
	var w, h int
	if rgba != nil {
		w, h = rgba.Rect.Dx(), rgba.Rect.Dy()
	}
	source := paintLiveSource{
		n:            n,
		imageKey:     key,
		imageVersion: ver,
		imageWidth:   w,
		imageHeight:  h,
	}
	f.paintLiveSources = append(f.paintLiveSources, source)
}

// paintLiveChange checks only registered live images, never the tree.
// Any image update takes the full path, including replacement at the same size.
func (f *frame) paintLiveChange() repaintFallback {
	for _, source := range f.paintLiveSources {
		n := source.n
		if n.kind == kindImage {
			rgba, key, ver := n.img.snapshot()
			var width, height int
			if rgba != nil {
				width, height = rgba.Rect.Dx(), rgba.Rect.Dy()
			}
			if key != source.imageKey || ver != source.imageVersion || width != source.imageWidth || height != source.imageHeight {
				return fallbackImage
			}
		}
	}
	return fallbackNone
}

// This gate runs only while producing a frame, so animation scheduling does
// not count a rejection again. The D200 caller checks it before D202 can skip.
func (w *windowRuntime) paintLiveSourcesUnchanged(f *frame) bool {
	if reason := f.paintLiveChange(); reason != fallbackNone {
		if frameMetricsEnabled {
			w.metricFallback(reason)
		}
		return false
	}
	return true
}
