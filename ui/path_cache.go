package ui

import (
	"math"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/uibridge"
)

type sealedPath struct {
	id   uint64
	path paint.Path
}

type sealedPathSink struct {
	p *paint.Path
}

func (s *sealedPathSink) MoveTo(x, y float32) {
	if s.p != nil {
		s.p.MoveTo(x, y)
	}
}

func (s *sealedPathSink) LineTo(x, y float32) {
	if s.p != nil {
		s.p.LineTo(x, y)
	}
}

func (s *sealedPathSink) QuadTo(cx, cy, x, y float32) {
	if s.p != nil {
		s.p.QuadTo(cx, cy, x, y)
	}
}

func (s *sealedPathSink) CubicTo(c1x, c1y, c2x, c2y, x, y float32) {
	if s.p != nil {
		s.p.CubicTo(c1x, c1y, c2x, c2y, x, y)
	}
}

func (s *sealedPathSink) Close() {
	if s.p != nil {
		s.p.Close()
	}
}

var sealedPathNextID atomic.Uint64

func allocSealedPathID() uint64 {
	for {
		cur := sealedPathNextID.Load()
		if cur == math.MaxUint64 {
			return 0
		}
		if sealedPathNextID.CompareAndSwap(cur, cur+1) {
			return cur + 1
		}
	}
}

func newSealedPath(verbsCap, argsCap int, build func(uibridge.PathSink)) uibridge.SealedPath {
	sp := &sealedPath{}
	tmp := paint.NewPathCap(verbsCap, argsCap)
	if build != nil {
		sink := sealedPathSink{p: &tmp}
		build(&sink)
		sink.p = nil
	}
	if tmp.CommandCount() > 0 {
		sp.id = allocSealedPathID()
		sp.path = tmp.Clone()
	}
	tmp = paint.Path{}
	return sp
}

func unpackSealedColor(c uibridge.SealedColor) Color {
	return Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

func (p *Painter) fillSealedColor(path uibridge.SealedPath, c uibridge.SealedColor) {
	sp, ok := path.(*sealedPath)
	if !ok || sp == nil {
		return
	}
	p.fillRawColor(&sp.path, sp.id, unpackSealedColor(c), paint.FillNonZero, 0, 0)
}

func (p *Painter) fillSealedLinearGradient(path uibridge.SealedPath, x0, y0, x1, y1 float32, c0, c1 uibridge.SealedColor) {
	sp, ok := path.(*sealedPath)
	if !ok || sp == nil {
		return
	}
	stops := [2]GradientStop{
		{Offset: 0, Color: unpackSealedColor(c0)},
		{Offset: 1, Color: unpackSealedColor(c1)},
	}
	g := Gradient{x0: x0, y0: y0, x1: x1, y1: y1, stops: stops[:]}
	p.fillRawGradient(&sp.path, sp.id, g, paint.FillNonZero, 0, 0)
}

func (p *Painter) strokeSealedColor(path uibridge.SealedPath, width float32, lineCap, lineJoin uint8, c uibridge.SealedColor) {
	sp, ok := path.(*sealedPath)
	if !ok || sp == nil {
		return
	}
	st := Stroke{
		Width: width,
		Cap:   LineCap(lineCap),
		Join:  LineJoin(lineJoin),
	}
	p.strokeRawColor(&sp.path, sp.id, st, unpackSealedColor(c), 0, 0)
}

// resetPathDerivedCache clears transient path derived cache metadata on frame
// failure and window teardown without disturbing committed w.paths pixels.
// Full build failures invoke it via resetBuildCaches(); repaint failures and
// window teardown paths call it directly so valid build caches remain intact.
func (w *windowRuntime) resetPathDerivedCache() {
	if w == nil || w.pathDerived == nil {
		return
	}
	if !w.closed && w.pathDerived.Disabled() {
		w.pathDerived.Reset()
		return
	}
	w.pathDerived = nil
}

func (w *windowRuntime) discardPaths() {
	if w != nil && w.paths != nil {
		w.paths.discardAll()
		w.paths = nil
	}
}

func withBridgeWindow(h any, fn func(w *windowRuntime)) {
	switch target := h.(type) {
	case *Headless:
		if target != nil {
			target.do(func() {
				if target.w != nil {
					fn(target.w)
				}
			})
		}
	case *Window:
		if target != nil && target.rt != nil {
			fn(target.rt)
		}
	}
}

func init() {
	uibridge.RegisterSealedPath(uibridge.SealedPathOps{
		NewSealedPath: newSealedPath,
		FillSealedColor: func(painter any, path uibridge.SealedPath, color uibridge.SealedColor) {
			if p, ok := painter.(*Painter); ok && p != nil {
				p.fillSealedColor(path, color)
			}
		},
		FillSealedLinearGradient: func(painter any, path uibridge.SealedPath, x0, y0, x1, y1 float32, c0, c1 uibridge.SealedColor) {
			if p, ok := painter.(*Painter); ok && p != nil {
				p.fillSealedLinearGradient(path, x0, y0, x1, y1, c0, c1)
			}
		},
		StrokeSealedColor: func(painter any, path uibridge.SealedPath, width float32, lineCap, lineJoin uint8, color uibridge.SealedColor) {
			if p, ok := painter.(*Painter); ok && p != nil {
				p.strokeSealedColor(path, width, lineCap, lineJoin, color)
			}
		},
		SetWindowDerivedCacheEnabled: func(h any, enabled bool) {
			withBridgeWindow(h, func(w *windowRuntime) {
				if w.closed {
					return
				}
				if !enabled {
					if w.pathDerived == nil {
						w.pathDerived = paint.NewPathDerivedCache()
					}
					w.pathDerived.SetDisabled(true)
					w.pathDerived.Reset()
					return
				}
				if w.pathDerived != nil {
					w.pathDerived.SetDisabled(false)
				}
			})
		},
		DerivedMinCommands: paint.DefaultDerivedMinVerbs(),
		WindowDerivedCacheStats: func(h any) uibridge.PathDerivedStats {
			out := uibridge.PathDerivedStats{
				IDExhausted: sealedPathNextID.Load() == math.MaxUint64,
			}
			withBridgeWindow(h, func(w *windowRuntime) {
				if w.paths != nil {
					out.PathOutlines = w.paths.outlines
					out.PathRasters = w.paths.rasters
				}
				if w.pathDerived == nil {
					return
				}
				st := w.pathDerived.Stats()
				out.BoundsHits = st.BoundsHits
				out.BoundsMisses = st.BoundsMisses
				out.BoundsFallbacks = st.BoundsFallbacks
				out.KeyHits = st.KeyHits
				out.KeyMisses = st.KeyMisses
				out.KeyFallbacks = st.KeyFallbacks
				out.CommandScans = st.CommandScans
				out.Disqualified = st.Disqualified
				out.Evictions = st.Evictions
				out.ActiveSlots = st.ActiveSlots
				out.CapacitySlots = st.CapacitySlots
				out.Bytes = st.Bytes
			})
			return out
		},
		WindowPathCacheStats: func(h any) uibridge.PathCacheStats {
			var out uibridge.PathCacheStats
			withBridgeWindow(h, func(w *windowRuntime) {
				if c := w.paths; c != nil {
					out = uibridge.PathCacheStats{
						Outlines:        c.outlines,
						PathRasters:     c.rasters,
						GradientRasters: c.gradientRasters,
						TileRasters:     c.tileRasters,
						PixelBytes:      c.pixelBytes,
						GridBytes:       c.gridBytes,
						Entries:         len(c.entries),
						Evictions:       c.evictions,
						GridReleases:    c.gridReleases,
						GridRebuilds:    c.gridRebuilds,
					}
				}
			})
			return out
		},
		WindowResetDerivedCache: func(h any) {
			withBridgeWindow(h, func(w *windowRuntime) {
				w.resetPathDerivedCache()
			})
		},
	})
}
