package paint

import (
	"bytes"
	"image"
	"math"
	"runtime"
	"slices"
	"testing"
)

func makeMonotoneTileWaveShape(pts int, width, height float64, stroke bool) *Shape {
	p := new(Path)
	for i := range pts {
		x := float32(10 + (width-20)*float64(i)/float64(max(1, pts-1)))
		y := float32(20 + (height-40)*(0.5+0.42*math.Sin(float64(i)*0.45)))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	op := Operation{
		Path:      p,
		Transform: Transform{Scale: 1},
		Tolerance: 0.25,
	}
	if stroke {
		op.Stroke = &StrokeStyle{Width: 3.0, Cap: CapRound, Join: JoinRound}
	} else {
		p.LineTo(float32(width-10), float32(height-10))
		p.LineTo(10, float32(height-10))
		p.Close()
		op.FillRule = FillNonZero
	}
	s, ok := op.Shape()
	if !ok {
		panic("failed to build wave shape")
	}
	return s
}

func TestTilesReleaseAndRebuildGeometry(t *testing.T) {
	clips := [][]Pt{{{X: 8, Y: 8}, {X: 312, Y: 8}, {X: 312, Y: 248}, {X: 8, Y: 248}}}

	cases := []struct {
		name         string
		shape        *Shape
		region       image.Rectangle
		clips        [][]Pt
		wantGrid     bool
		wantMonotone bool
	}{
		{
			name:     "union_grid_stroke",
			shape:    makeMonotoneTileWaveShape(320, 320, 256, true),
			region:   image.Rect(0, 0, 320, 256),
			wantGrid: true,
		},
		{
			name:     "union_grid_clipped",
			shape:    makeMonotoneTileWaveShape(320, 320, 256, true),
			region:   image.Rect(0, 0, 320, 256),
			clips:    clips,
			wantGrid: true,
		},
		{
			name:         "monotone_direct",
			shape:        makeMonotoneTileWaveShape(1200, 320, 256, false),
			region:       image.Rect(0, 0, 320, 256),
			wantGrid:     false,
			wantMonotone: true,
		},
		{
			name:         "monotone_direct_clipped",
			shape:        makeMonotoneTileWaveShape(1200, 320, 256, false),
			region:       image.Rect(0, 0, 320, 256),
			clips:        clips,
			wantGrid:     false,
			wantMonotone: true,
		},
		{
			name:     "shape_boxes_small",
			shape:    makeMonotoneTileWaveShape(18, 256, 192, false),
			region:   image.Rect(0, 0, 256, 192),
			wantGrid: false,
		},
		{
			name:     "shape_boxes_evenodd",
			shape:    func() *Shape { s := makeMonotoneTileWaveShape(80, 256, 192, false); s.FillRule = FillEvenOdd; return s }(),
			region:   image.Rect(0, 0, 256, 192),
			wantGrid: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prev := runtime.GOMAXPROCS(4)
			defer runtime.GOMAXPROCS(prev)

			ref := NewTilesClipped(tc.shape, tc.region, tc.clips)
			tl := NewTilesClipped(tc.shape, tc.region, tc.clips)
			defer ref.Discard()
			defer tl.Discard()

			if !tl.HasGeometry() || (tl.grid != nil) != tc.wantGrid || (tl.monotone != nil) != tc.wantMonotone {
				t.Fatalf("initial HasGeometry=%v grid=%v(want %v) monotone=%v(want %v)",
					tl.HasGeometry(), tl.grid != nil, tc.wantGrid, tl.monotone != nil, tc.wantMonotone)
			}
			if tl.PixelBytes()+tl.GeometryBytes() != tl.Bytes() || tl.GeometryBytes() <= 0 {
				t.Fatalf("byte split mismatch: pixel=%d geom=%d total=%d", tl.PixelBytes(), tl.GeometryBytes(), tl.Bytes())
			}

			// Draw only the top half first so bottom tiles remain cold (todo > 0).
			topRect := image.Rect(tc.region.Min.X, tc.region.Min.Y, tc.region.Max.X, tc.region.Min.Y+TileSize*2)
			botRect := image.Rect(tc.region.Min.X, tc.region.Min.Y+TileSize*2, tc.region.Max.X, tc.region.Max.Y)

			var refTop, tlTop []tileTraceEvent
			nRefTop := ref.Draw(topRect, func(i int, at image.Point, m *image.Alpha) {
				refTop = append(refTop, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
			})
			nTlTop, rebuiltTop := tl.DrawOrRebuild(topRect, func() (*Shape, [][]Pt, bool) {
				t.Fatal("unexpected rebuild before geometry was released")
				return nil, nil, false
			}, func(i int, at image.Point, m *image.Alpha) {
				tlTop = append(tlTop, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
			})
			if rebuiltTop || nTlTop != nRefTop || len(tlTop) != len(refTop) || tl.todo == 0 {
				t.Fatalf("top half mismatch: rebuilt=%v n=%d/%d cb=%d/%d todo=%d", rebuiltTop, nTlTop, nRefTop, len(tlTop), len(refTop), tl.todo)
			}

			// Release geometry while keeping finished top tiles intact.
			pxBefore := tl.PixelBytes()
			if !tl.ReleaseGeometry() {
				t.Fatal("expected ReleaseGeometry to return true while todo > 0")
			}
			if tl.ReleaseGeometry() {
				t.Fatal("expected second ReleaseGeometry to be idempotent false")
			}
			if tl.HasGeometry() || tl.GeometryBytes() != 0 || tl.PixelBytes() != pxBefore || tl.Bytes() != pxBefore {
				t.Fatalf("post-release mismatch: hasGeom=%v geom=%d pixel=%d(want %d) bytes=%d",
					tl.HasGeometry(), tl.GeometryBytes(), tl.PixelBytes(), pxBefore, tl.Bytes())
			}

			// Hot path on topRect must emit identical masks with 0 allocs and 0 rebuilds.
			var tlHot []tileTraceEvent
			allocs := testing.AllocsPerRun(5, func() {
				tlHot = tlHot[:0]
				nHot, rebuiltHot := tl.DrawOrRebuild(topRect, func() (*Shape, [][]Pt, bool) {
					t.Fatal("hot path must not invoke rebuild")
					return nil, nil, false
				}, func(i int, at image.Point, m *image.Alpha) {
					tlHot = append(tlHot, tileTraceEvent{i: i, at: at, pix: m.Pix})
				})
				if nHot != 0 || rebuiltHot {
					t.Fatalf("hot path expected (0, false), got (%d, %v)", nHot, rebuiltHot)
				}
			})
			if allocs != 0 {
				t.Fatalf("hot path with released geometry allocated %v times, want 0", allocs)
			}
			if len(tlHot) != len(refTop) {
				t.Fatalf("hot callback count %d != %d", len(tlHot), len(refTop))
			}
			for k := range refTop {
				if tlHot[k].i != refTop[k].i || tlHot[k].at != refTop[k].at || !bytes.Equal(tlHot[k].pix, refTop[k].pix) {
					t.Fatalf("hot tile %d diverged after ReleaseGeometry", k)
				}
			}

			// Cold path without rebuild callback must not corrupt cold tiles or lose done masks.
			nNoRebuild := tl.Draw(botRect, func(int, image.Point, *image.Alpha) {})
			if nNoRebuild != 0 || tl.HasGeometry() || tl.todo == 0 {
				t.Fatalf("Draw(nil rebuild) mutated cold state: n=%d hasGeom=%v todo=%d", nNoRebuild, tl.HasGeometry(), tl.todo)
			}

			// Cold path with failing rebuild callback also keeps state intact.
			nFailRebuild, didFailRebuild := tl.DrawOrRebuild(botRect, func() (*Shape, [][]Pt, bool) {
				return nil, nil, false
			}, func(int, image.Point, *image.Alpha) {})
			if nFailRebuild != 0 || didFailRebuild || tl.HasGeometry() {
				t.Fatalf("failed rebuild unexpected state: n=%d rebuilt=%v hasGeom=%v", nFailRebuild, didFailRebuild, tl.HasGeometry())
			}
			// Guard invariant: empty shape cannot restore geometry, and HasGeometry <=> GeometryBytes() > 0.
			if tl.rebuildGeometry(&Shape{}, tc.clips) || tl.HasGeometry() || tl.GeometryBytes() != 0 {
				t.Fatalf("empty shape rebuild should fail cleanly: hasGeom=%v geomBytes=%d", tl.HasGeometry(), tl.GeometryBytes())
			}
			// Guard invariant: calling rebuildGeometry while already holding geometry replaces cleanly without leak,
			// and failing on empty shape before releasing preserves live geometry.
			if ref.HasGeometry() {
				prevGeom := ref.GeometryBytes()
				if ref.rebuildGeometry(&Shape{}, tc.clips) || !ref.HasGeometry() || ref.GeometryBytes() != prevGeom {
					t.Fatalf("empty shape rebuild should preserve existing geometry: hasGeom=%v geomBytes=%d want=%d",
						ref.HasGeometry(), ref.GeometryBytes(), prevGeom)
				}
				if !ref.rebuildGeometry(tc.shape, tc.clips) || !ref.HasGeometry() || ref.GeometryBytes() <= 0 ||
					(ref.grid != nil) != tc.wantGrid || (ref.monotone != nil) != tc.wantMonotone {
					t.Fatalf("replace-in-place rebuildGeometry broken: hasGeom=%v geomBytes=%d grid=%v(want %v) monotone=%v(want %v)",
						ref.HasGeometry(), ref.GeometryBytes(), ref.grid != nil, tc.wantGrid, ref.monotone != nil, tc.wantMonotone)
				}
			}

			// Exposing full region with rebuild must rebuild once and rasterize ONLY cold tiles.
			var refFull, tlFull []tileTraceEvent
			nRefFull := ref.Draw(tc.region, func(i int, at image.Point, m *image.Alpha) {
				refFull = append(refFull, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
			})
			rebuildCalls := 0
			nTlFull, rebuiltFull := tl.DrawOrRebuild(tc.region, func() (*Shape, [][]Pt, bool) {
				rebuildCalls++
				return tc.shape, tc.clips, true
			}, func(i int, at image.Point, m *image.Alpha) {
				tlFull = append(tlFull, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
			})
			if rebuildCalls != 1 || !rebuiltFull || nTlFull != nRefFull {
				t.Fatalf("full rebuild mismatch: calls=%d rebuilt=%v n=%d/%d", rebuildCalls, rebuiltFull, nTlFull, nRefFull)
			}
			if tl.todo != 0 || tl.HasGeometry() || tl.GeometryBytes() != 0 {
				t.Fatalf("expected auto-release once todo==0: todo=%d hasGeom=%v geomBytes=%d", tl.todo, tl.HasGeometry(), tl.GeometryBytes())
			}
			if len(tlFull) != len(refFull) {
				t.Fatalf("full callback count %d != %d", len(tlFull), len(refFull))
			}
			for k := range refFull {
				if tlFull[k].i != refFull[k].i || tlFull[k].at != refFull[k].at || !bytes.Equal(tlFull[k].pix, refFull[k].pix) {
					t.Fatalf("rebuilt tile %d mismatch vs reference", k)
				}
			}
		})
	}
}

func FuzzTilesReleaseAndRebuildOrder(f *testing.F) {
	f.Add(uint8(0), uint32(0x12345678))
	f.Add(uint8(1), uint32(0x9abcdef0))
	f.Add(uint8(2), uint32(0x0f0e0d0c))

	f.Fuzz(func(t *testing.T, mode uint8, seed uint32) {
		region := image.Rect(-12, -8, 244, 184)
		var shape *Shape
		var clips [][]Pt
		switch mode % 3 {
		case 0:
			shape = makeMonotoneTileWaveShape(240, 240, 176, true)
		case 1:
			shape = makeMonotoneTileWaveShape(24, 240, 176, false)
		case 2:
			shape = makeMonotoneTileWaveShape(200, 240, 176, true)
			clips = [][]Pt{{{X: 0, Y: 0}, {X: 220, Y: 0}, {X: 220, Y: 160}, {X: 0, Y: 160}}}
		}

		ref := NewTilesClipped(shape, region, clips)
		tl := NewTilesClipped(shape, region, clips)
		defer ref.Discard()
		defer tl.Discard()

		x := seed
		next := func() uint32 {
			x ^= x << 13
			x ^= x >> 17
			x ^= x << 5
			return x
		}

		for step := range 10 {
			if next()%2 == 0 && tl.HasGeometry() {
				tl.ReleaseGeometry()
			}
			w := int(next()%uint32(region.Dx())) + 1
			h := int(next()%uint32(region.Dy())) + 1
			rx := region.Min.X + int(next()%uint32(max(1, region.Dx()-w+1)))
			ry := region.Min.Y + int(next()%uint32(max(1, region.Dy()-h+1)))
			sub := image.Rect(rx, ry, rx+w, ry+h)

			var refEv, tlEv []tileTraceEvent
			nRef := ref.Draw(sub, func(i int, at image.Point, m *image.Alpha) {
				refEv = append(refEv, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
			})
			nTl, _ := tl.DrawOrRebuild(sub, func() (*Shape, [][]Pt, bool) {
				return shape, clips, true
			}, func(i int, at image.Point, m *image.Alpha) {
				tlEv = append(tlEv, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
			})
			if nTl != nRef || len(tlEv) != len(refEv) {
				t.Fatalf("step %d rect=%v mismatch: n=%d/%d len=%d/%d", step, sub, nTl, nRef, len(tlEv), len(refEv))
			}
			for k := range refEv {
				if tlEv[k].i != refEv[k].i || tlEv[k].at != refEv[k].at || !bytes.Equal(tlEv[k].pix, refEv[k].pix) {
					t.Fatalf("step %d cb %d mismatch", step, k)
				}
			}
		}

		var refFull, tlFull []tileTraceEvent
		ref.Draw(region, func(i int, at image.Point, m *image.Alpha) {
			refFull = append(refFull, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
		})
		tl.DrawOrRebuild(region, func() (*Shape, [][]Pt, bool) {
			return shape, clips, true
		}, func(i int, at image.Point, m *image.Alpha) {
			tlFull = append(tlFull, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix)})
		})
		if len(tlFull) != len(refFull) {
			t.Fatalf("final full len mismatch: %d != %d", len(tlFull), len(refFull))
		}
		for k := range refFull {
			if tlFull[k].i != refFull[k].i || tlFull[k].at != refFull[k].at || !bytes.Equal(tlFull[k].pix, refFull[k].pix) {
				t.Fatalf("final full cb %d mismatch", k)
			}
		}
	})
}
