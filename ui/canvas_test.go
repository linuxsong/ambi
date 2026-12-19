package ui

import (
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// sceneOf returns the presented scene.
func sceneOf(h *Headless) *scene.Scene {
	var sc *scene.Scene
	h.do(func() { sc = h.w.presented.scene })
	return sc
}

func rasters(h *Headless) int { return h.PathRasterizations() }

func outlines(h *Headless) int {
	var n int
	h.do(func() {
		if h.w.paths != nil {
			n = h.w.paths.outlines
		}
	})
	return n
}

// maskCover returns the bounds of the pixels masks cover within clip.
func maskCover(masks []scene.Mask, clip image.Rectangle) image.Rectangle {
	var r image.Rectangle
	for _, m := range masks {
		src := m.Src
		for y := src.Rect.Min.Y; y < src.Rect.Max.Y; y++ {
			for x := src.Rect.Min.X; x < src.Rect.Max.X; x++ {
				p := image.Pt(int(m.X)+x-src.Rect.Min.X, int(m.Y)+y-src.Rect.Min.Y)
				if src.AlphaAt(x, y).A > 0 && p.In(clip) {
					r = r.Union(image.Rectangle{p, p.Add(image.Pt(1, 1))})
				}
			}
		}
	}
	return r
}

// checkPathBytes checks that the path cache counts the bytes its entries
// hold.
func checkPathBytes(t *testing.T, h *Headless) {
	t.Helper()
	h.do(func() {
		c, n := h.w.paths, 0
		for _, e := range c.entries {
			n += e.bytes()
		}
		if c.totalBytes() != n || n == 0 {
			t.Errorf("path cache counts %d bytes (pixel=%d grid=%d), entries hold %d", c.totalBytes(), c.pixelBytes, c.gridBytes, n)
		}
	})
}

func TestCanvasDraws(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	var size [2]float32
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(
			Canvas(func(p *Painter) {
				size[0], size[1] = p.Size()
				p.FillRect(5, 6, 20, 10, red)
				p.FillCircle(50, 20, 4, blue)
				p.StrokeLine(0, 30, 100, 30, Stroke{}, blue) // horizontal: a quad
				p.StrokePath(NewPath().MoveTo(10, 40).LineTo(40, 50).LineTo(60, 40), Stroke{Width: 2, Join: JoinRound}, red)
				p.FillPath(NewPath().MoveTo(70, 40).Arc(70, 40, 10, 0, math.Pi/2).Close(), blue)
				p.DrawText(10, 58, "Hi", TextStyle{Size: 12})
			}).ID("cv").Width(120).Height(60).Background(White).
				Child(Div().Size(4).Background(RGB(0x00ff00))))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, Scale: 2})
	defer h.Close()
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	if size != [2]float32{120, 60} {
		t.Errorf("Size = %v", size)
	}
	sc := sceneOf(h)
	// Element at logical (10, 10), scale 2.
	want := map[scene.Rect]bool{
		{X: 30, Y: 32, W: 40, H: 20}:  false, // Rect
		{X: 112, Y: 52, W: 16, H: 16}: false, // Circle
		{X: 20, Y: 79, W: 200, H: 2}:  false, // Line, 1 px wide
	}
	for _, q := range sc.Quads {
		if _, ok := want[q.Bounds]; ok {
			want[q.Bounds] = true
		}
	}
	for r, ok := range want {
		if !ok {
			t.Errorf("no quad at %v; quads %v", r, sc.Quads)
		}
	}
	// The stroke and the fill are drawn as coverage tiles in their colors.
	if len(sc.Images) != 0 || len(sc.Masks) < 2 {
		t.Fatalf("%d images and %d masks, want only masks", len(sc.Images), len(sc.Masks))
	}
	var stroke, fill []scene.Mask
	keys := map[uint64]bool{}
	for _, m := range sc.Masks {
		if m.X != float32(int(m.X)) || m.Y != float32(int(m.Y)) || m.Src.Rect.Dx() > scene.MaskSize || m.Src.Rect.Dy() > scene.MaskSize {
			t.Errorf("mask at (%v, %v) of %v not a pixel-aligned tile", m.X, m.Y, m.Src.Rect)
		}
		if keys[m.Key] {
			t.Errorf("key %#x used twice", m.Key)
		}
		keys[m.Key] = true
		switch m.Color {
		case toSceneColor(red, 1):
			stroke = append(stroke, m)
		case toSceneColor(blue, 1):
			fill = append(fill, m)
		default:
			t.Errorf("mask color %v", m.Color)
		}
	}
	// The stroke spans (10..60, 40..50) + width: physical x 40..140.
	all := image.Rect(0, 0, 400, 200)
	if b := maskCover(stroke, all); b.Min.X < 37 || b.Min.X > 40 || b.Max.X < 140 || b.Max.X > 143 || b.Min.Y < 98 || b.Max.Y > 122 {
		t.Errorf("stroke covers %v", b)
	}
	// The quarter disc: physical (160, 100)-(180, 120).
	if b := maskCover(fill, all); b.Min.X < 159 || b.Min.Y < 99 || b.Max.X > 181 || b.Max.Y > 121 || b.Dx() < 19 || b.Dy() < 19 {
		t.Errorf("fill covers %v", b)
	}
	if len(sc.Glyphs) == 0 {
		t.Error("text not drawn")
	}
	// Order: background, canvas drawing, then the child.
	var bgAt, childAt, canvasAt = -1, -1, -1
	for i, c := range sc.Cmds {
		for j := c.Start; j < c.End; j++ {
			switch {
			case c.Kind == scene.CmdQuads && sc.Quads[j].Fill == toSceneColor(White, 1) && bgAt < 0:
				bgAt = i
			case c.Kind == scene.CmdQuads && sc.Quads[j].Fill == toSceneColor(RGB(0x00ff00), 1):
				childAt = i
			case c.Kind == scene.CmdMasks && canvasAt < 0:
				canvasAt = i
			}
		}
	}
	if !(bgAt >= 0 && bgAt < canvasAt && canvasAt < childAt) {
		t.Errorf("paint order: background %d, canvas %d, child %d", bgAt, canvasAt, childAt)
	}
}

func TestCanvasClip(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Canvas(func(p *Painter) {
			// A wide line: clipped to the element (100×50) ...
			p.StrokePath(NewPath().MoveTo(-1000, 25).LineTo(1000, 25), Stroke{Width: 4}, Black)
			// ... and inside ClipRect to 20×10 at (5, 5).
			p.ClipRect(5, 5, 20, 10, func() {
				p.FillPath(NewPath().MoveTo(0, 0).LineTo(100, 0).LineTo(100, 50).LineTo(0, 50).Close(), Black)
				p.FillRect(0, 0, 100, 50, Black)
			})
			p.FillRect(200, 0, 10, 10, Black) // outside: culled
		}).ID("cv").Width(100).Height(50))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 100})
	defer h.Close()
	sc := sceneOf(h)
	// Masks are whole tiles; the clips cut them.
	var stroke, fill []scene.Mask
	for _, m := range sc.Masks {
		if m.Y == 10 { // the fill's grid starts at the canvas
			fill = append(fill, m)
		} else {
			stroke = append(stroke, m)
		}
	}
	if len(stroke) != 3 || len(fill) != 1 {
		t.Fatalf("%d stroke and %d fill masks, want the 3 and 1 tiles meeting the clips", len(stroke), len(fill))
	}
	if b := maskCover(stroke, image.Rect(10, 10, 110, 60)); b != image.Rect(10, 33, 110, 37) {
		t.Errorf("clipped stroke covers %v", b)
	}
	if b := maskCover(fill, image.Rect(15, 15, 35, 25)); b != image.Rect(15, 15, 35, 25) {
		t.Errorf("Clip fill covers %v", b)
	}
	for _, q := range sc.Quads {
		if q.Bounds.X >= 200 {
			t.Errorf("quad outside the canvas kept: %v", q.Bounds)
		}
	}
	clipped := false
	for _, c := range sc.Clips {
		if c.Rect == (scene.Rect{X: 15, Y: 15, W: 20, H: 10}) {
			clipped = true
		}
	}
	if !clipped {
		t.Errorf("no Clip rect in %v", sc.Clips)
	}
}

// A hover that only moves a crosshair redraws the series from the cache:
// no rasterization after the first frame, and the scene still carries the
// pixels so a renderer that lost its texture can upload them again.
func TestCanvasHoverDoesNotRasterize(t *testing.T) {
	var cross float32 = -1
	var path *Path
	path = NewPath()
	for i := 0; i <= 100; i++ {
		x := float32(i) * 3
		y := 50 + 40*float32(math.Sin(float64(i)/8))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			_, h := p.Size()
			p.StrokePath(path, Stroke{Width: 2, Join: JoinRound}, RGB(0x2060c0))
			p.FillPath(NewPath().MoveTo(0, 100).LineTo(300, 0).LineTo(300, 100).Close(),
				LinearGradient(0, 0, 0, h, Stop(0, RGB(0x2060c0).WithAlpha(0.4)), Stop(1, RGB(0x2060c0).WithAlpha(0))))
			if cross >= 0 {
				p.StrokeLine(cross, 0, cross, h, Stroke{}, Black)
			}
		}).ID("chart").Width(300).Height(100).
			OnPointerMove(func(cx *Cx, e PointerEvent) { cross = e.LocalX }).
			OnPointerLeave(func(cx *Cx) { cross = -1 })
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, Scale: 2})
	defer h.Close()
	first := rasters(h) // the gradient image and the stroke's tiles
	if first < 2 {
		t.Fatalf("first frame rasterized %d images and tiles", first)
	}
	for i := range 20 {
		h.HoverAt(float32(10+i*13), 50)
	}
	if cross != 257 {
		t.Fatalf("cross = %v", cross)
	}
	if n := rasters(h); n != first {
		t.Errorf("hover frames rasterized %d images and tiles in total, want still %d", n, first)
	}
	sc := sceneOf(h)
	if len(sc.Images) != 0 || len(sc.GradMasks) == 0 || len(sc.Masks)+len(sc.GradMasks) != first {
		t.Fatalf("%d images, %d masks, %d gradMasks (want total %d)", len(sc.Images), len(sc.Masks), len(sc.GradMasks), first)
	}
	found := false
	for _, q := range sc.Quads {
		if q.Bounds.X == 2*257-1 && q.Bounds.W == 2 {
			found = true
		}
	}
	if !found {
		t.Error("crosshair quad missing")
	}
	h.LeaveWindow()
	if cross != -1 {
		t.Errorf("leave did not clear the crosshair: %v", cross)
	}
	// Moving the canvas by whole pixels reuses the pixels too; a new scale
	// rasterizes again.
	h.Resize(400, 200, 1)
	if n := rasters(h); n <= first+1 {
		t.Errorf("after a scale change rasters = %d, want more than %d", n, first+1)
	}
}

// Paths outside the clip and cache hits compute no outline (D156): panning
// a large canvas inside a clipping viewport outlines only what it rasterizes.
func TestCanvasOutlinesOnlyOnMiss(t *testing.T) {
	var x, y float32
	v := newView(func(cx *Cx) Element {
		edges := Canvas(func(p *Painter) {
			for i := range 20 {
				for j := range 20 {
					// Distinct shapes: equal ones would share a cache entry.
					x0, y0 := float32(i*100+30), float32(j*100+30)
					x1, y1 := x0+30+float32(i), y0+30+float32(j)
					p.StrokePath(NewPath().MoveTo(x0, y0).CubicTo(x1, y0, x0, y1, x1, y1),
						Stroke{Width: 2, Join: JoinRound}, Black)
				}
			}
		}).Absolute().Left(x).Top(y).Width(2000).Height(2000)
		return Div().OverflowHidden().Width(300).Height(300).Child(edges)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, Scale: 2})
	defer h.Close()
	outlines := func() (n int) {
		h.do(func() { n = h.w.paths.outlines })
		return n
	}
	first := rasters(h)
	if n := outlines(); n != 9 || first < 9 {
		t.Fatalf("first frame outlined %d of 400 paths and rasterized %d tiles, want 9 visible", n, first)
	}
	// Whole-pixel pans keep the visible paths in the cache.
	for i := range 5 {
		update(h, v, func() { x, y = float32(-i), float32(-2*i) })
	}
	if n, r := outlines(), rasters(h); n != 9 || r != first {
		t.Errorf("pans outlined %d paths and rasterized %d tiles in total, want still 9 and %d", n, r, first)
	}
	// Panning to an empty corner draws nothing.
	update(h, v, func() { x, y = -1985, -1985 })
	if n := outlines(); n != 9 {
		t.Errorf("empty corner outlined %d paths in total, want still 9", n)
	}
	if n := len(sceneOf(h).Masks); n != 0 {
		t.Errorf("empty corner drew %d masks", n)
	}
}

// A long edge rasterizes only the tiles that come into view: panning
// along it rasterizes the newly visible tiles, panning back none, and
// recoloring or fading it none (D158).
func TestCanvasTilesPanAndRecolor(t *testing.T) {
	var x float32
	col, opacity := Black, float32(1)
	v := newView(func(cx *Cx) Element {
		edge := Canvas(func(p *Painter) {
			p.StrokePath(NewPath().MoveTo(10, 50).CubicTo(1000, 0, 2000, 100, 3990, 50), Stroke{Width: 3}, col)
		}).Absolute().Left(x).Top(0).Width(4000).Height(100).Opacity(opacity)
		return Div().OverflowHidden().Width(200).Height(100).Child(edge)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()
	touched := 0
	h.do(func() {
		for _, e := range h.w.paths.entries {
			touched = e.tiles.Touched()
		}
	})
	first := rasters(h)
	if first < 3 || first > 6 || touched < 60 {
		t.Fatalf("first frame rasterized %d of %d tiles, want those within 200 px", first, touched)
	}
	keys := func() (k []uint64) {
		for _, m := range sceneOf(h).Masks {
			k = append(k, m.Key)
		}
		return k
	}
	before := keys()
	// One tile column further.
	update(h, v, func() { x = -64 })
	second := rasters(h)
	if second <= first || second > first+3 {
		t.Errorf("pan by a tile rasterized %d tiles, want the newly visible ones", second-first)
	}
	update(h, v, func() { x = 0 })
	if n := rasters(h); n != second {
		t.Errorf("pan back rasterized %d tiles", n-second)
	}
	if k := keys(); !slices.Equal(k, before) {
		t.Errorf("pan back drew keys %x, want %x", k, before)
	}
	update(h, v, func() { col, opacity = RGB(0xff0000), 0.5 })
	if n := rasters(h); n != second {
		t.Errorf("recolor rasterized %d tiles", n-second)
	}
	if k := keys(); !slices.Equal(k, before) {
		t.Errorf("recolor drew keys %x, want %x", k, before)
	}
	for _, m := range sceneOf(h).Masks {
		if m.Color != toSceneColor(RGB(0xff0000), 0.5) {
			t.Errorf("mask color %v", m.Color)
		}
	}
	h.do(func() {
		if n := h.w.paths.outlines; n != 1 {
			t.Errorf("outlined %d times, want once", n)
		}
	})
	checkPathBytes(t, h)
}

func TestPathCacheBudget(t *testing.T) {
	c := newPathCache()
	img := func() *image.RGBA { return image.NewRGBA(image.Rect(0, 0, 1024, 1024)) } // 4 MB
	for i := range 20 {
		c.put(&pathEntry{key: uint64(i), img: img()})
		c.endFrame()
	}
	if c.pixelBytes > pathCacheBudget || c.gridBytes != 0 {
		t.Errorf("bytes (%d pixel, %d grid) over budget", c.pixelBytes, c.gridBytes)
	}
	if c.get(19) == nil || c.get(0) != nil {
		t.Error("least recently used entries should go first")
	}
	// Entries drawn in the current frame stay even over budget.
	for i := 100; i < 120; i++ {
		c.put(&pathEntry{key: uint64(i), img: img()})
	}
	c.endFrame()
	if len(c.entries) < 20 {
		t.Errorf("entries of the current frame evicted: %d left", len(c.entries))
	}
	// Idle entries expire.
	for range pathCacheMaxIdle + 2 {
		c.endFrame()
	}
	if len(c.entries) != 0 || c.pixelBytes != 0 || c.gridBytes != 0 {
		t.Errorf("idle entries kept: %d (%d pixel, %d grid bytes)", len(c.entries), c.pixelBytes, c.gridBytes)
	}
}

func TestPointerMoveAndLeave(t *testing.T) {
	var log []string
	var last PointerEvent
	disabled := false
	v := newView(func(cx *Cx) Element {
		return Div().Column().Child(
			Div().ID("outer").Padding(20).Width(200).Height(100).
				OnPointerMove(func(cx *Cx, e PointerEvent) { log = append(log, "outer") }).
				OnPointerLeave(func(cx *Cx) { log = append(log, "outer-leave") }).
				Child(Div().ID("inner").Size(50).Disabled(disabled).
					OnPointerMove(func(cx *Cx, e PointerEvent) { log = append(log, "inner"); last = e }).
					OnPointerLeave(func(cx *Cx) { log = append(log, "inner-leave") }).
					OnDrag(func(cx *Cx, e DragEvent) {})),
			Slider("s", 50, 0, 100).Width(200))
	})
	h := headless(t, v)
	h.HoverAt(30, 35)
	if strings.Join(log, ",") != "inner,outer" {
		t.Fatalf("log %v", log)
	}
	if last.X != 30 || last.Y != 35 || last.LocalX != 10 || last.LocalY != 15 || last.Width != 50 || last.Height != 50 {
		t.Errorf("event %+v", last)
	}
	log = nil
	h.HoverAt(150, 50) // off inner, still on outer
	if strings.Join(log, ",") != "inner-leave,outer" {
		t.Fatalf("log %v", log)
	}
	log = nil
	h.HoverAt(300, 50)
	if strings.Join(log, ",") != "outer-leave" {
		t.Fatalf("log %v", log)
	}
	// Dragging on inner keeps delivering moves to it (and to outer).
	log = nil
	h.Drag(30, 35, 40, 45)
	if !strings.Contains(strings.Join(log, ","), "inner,outer,inner,outer") {
		t.Errorf("drag on the element: %v", log)
	}
	// A drag that started on the slider does not reach the elements it
	// passes over; their leave still runs when the pointer moves off.
	sb, err := h.bounds("s")
	if err != nil {
		t.Fatal(err)
	}
	h.HoverAt(300, 50)
	log = nil
	h.Drag(sb.X+sb.Width/2, sb.Y+sb.Height/2, 30, 35)
	if len(log) != 0 {
		t.Errorf("moves delivered during another element's drag: %v", log)
	}
	// Disabled elements get no moves.
	disabled = true
	h.HoverAt(300, 50)
	h.Run(func(*App) { h.w.invalidate(h.w.root) })
	log = nil
	h.HoverAt(30, 35)
	if strings.Join(log, ",") != "outer" {
		t.Errorf("disabled: %v", log)
	}
	// Leaving the window ends the hover.
	log = nil
	h.LeaveWindow()
	if strings.Join(log, ",") != "inner-leave,outer-leave" && strings.Join(log, ",") != "outer-leave,inner-leave" {
		t.Errorf("window leave: %v", log)
	}
}

func TestPointerMoveNeedsID(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Child(Div().Size(10).OnPointerMove(func(cx *Cx, e PointerEvent) {}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100})
	defer h.Close()
	errs := h.Errors()
	if len(errs) == 0 || !strings.Contains(errs[0].Error(), "needs an ID") {
		t.Errorf("errors %v", errs)
	}
}

// A PassThrough layer over a canvas shows without taking its hover.
func TestPassThroughKeepsHover(t *testing.T) {
	var moves, leaves int
	tip := false
	v := newView(func(cx *Cx) Element {
		c := Canvas(func(p *Painter) {}).ID("cv").Width(200).Height(100).
			OnPointerMove(func(cx *Cx, e PointerEvent) { moves++; tip = true }).
			OnPointerLeave(func(cx *Cx) { leaves++ })
		if tip {
			c.Child(Anchored(Div().ID("tip").Size(80).Background(Black)).Position(40, 40).PassThrough())
		}
		return Div().Child(c)
	})
	h := headless(t, v)
	h.HoverAt(20, 20)
	if !tip || h.Find("cv/tip") == nil {
		t.Fatal("tooltip not shown")
	}
	h.HoverAt(60, 60) // over the tooltip
	h.HoverAt(70, 70)
	if moves != 3 || leaves != 0 {
		t.Errorf("moves %d leaves %d, want 3 and 0", moves, leaves)
	}
	// Clicks reach the canvas through the layer too.
	if err := h.Click("cv"); err != nil {
		t.Fatal(err)
	}
}

func TestCanvasInvalidInput(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	v := newView(func(cx *Cx) Element {
		return Div().Child(Canvas(func(p *Painter) {
			p.StrokePath(NewPath().MoveTo(0, 0).LineTo(nan, 10), Stroke{}, Black)
			p.FillPath(NewPath().MoveTo(0, 0).LineTo(inf, 10).LineTo(5, 5), Black)
			p.StrokePath(NewPath().MoveTo(0, 0).LineTo(3e38, 3e38).LineTo(-3e38, 10), Stroke{Width: 1e30, Join: JoinRound}, Black)
			p.StrokePath(NewPath().MoveTo(0, 0).LineTo(10, 10), Stroke{Width: nan}, Black)
			p.StrokePath(NewPath().MoveTo(0, 0).LineTo(10, 10), Stroke{Width: -1}, Black)
			p.FillRect(nan, 0, 10, 10, Black)
			p.FillCircle(5, 5, inf, Black)
			p.DrawText(nan, 5, "x", TextStyle{})
			p.ClipRect(0, 0, nan, 5, func() { t.Error("ClipRect ran with NaN") })
			// Non-positive or non-finite RadialGradient radius draws nothing.
			tri := NewPath().MoveTo(0, 0).LineTo(10, 0).LineTo(10, 10).Close()
			p.FillPath(tri, RadialGradient(5, 5, 0, Stop(0, Black), Stop(1, White)))
			p.FillPath(tri, RadialGradient(5, 5, -5, Stop(0, Black), Stop(1, White)))
			p.FillPath(tri, RadialGradient(5, 5, nan, Stop(0, Black), Stop(1, White)))
			// Non-finite transform marks the current state invalid until Restore.
			p.Save()
			p.Translate(nan, 0)
			p.Scale(2, 2)
			p.Rotate(0.5)
			p.FillRect(0, 0, 10, 10, Black)
			p.ClipRect(0, 0, 10, 10, func() { t.Error("ClipRect ran with invalid CTM") })
			p.Restore()
			p.Save()
			p.Scale(inf, 1)
			p.FillPath(tri, Black)
			p.Restore()
			p.Save()
			p.Rotate(nan)
			p.FillPath(tri, Black)
			p.Restore()
			// >4 stops is no longer an error and draws cleanly.
			var s []GradientStop
			for i := range 5 {
				s = append(s, Stop(float32(i)/4, Black))
			}
			p.FillPath(tri, LinearGradient(0, 0, 10, 0, s...))
		}).ID("cv").Width(100).Height(50))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	sc := sceneOf(h)
	// Only the huge-but-finite stroke, tiled within the canvas since it is
	// too large to tile whole, and the 5-stop gradient are drawn.
	if len(sc.Images) != 1 || len(sc.Masks) == 0 || len(sc.Quads) != 0 {
		t.Errorf("%d images, %d masks, %d quads", len(sc.Images), len(sc.Masks), len(sc.Quads))
	}
	for _, img := range sc.Images {
		if img.Bounds.W > 100 || img.Bounds.H > 50 {
			t.Errorf("image %v larger than the canvas", img.Bounds)
		}
	}
	for _, m := range sc.Masks {
		if m.X < 0 || m.Y < 0 || int(m.X)+m.Src.Rect.Dx() > 100 || int(m.Y)+m.Src.Rect.Dy() > 50 {
			t.Errorf("mask at (%v, %v) of %v outside the canvas", m.X, m.Y, m.Src.Rect)
		}
	}
	if len(sc.Glyphs) != 0 {
		t.Error("NaN text drawn")
	}
}

// A Painter kept after its paint call does nothing.
func TestPainterAfterPaint(t *testing.T) {
	var kept *Painter
	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) { kept = p }).Width(10).Height(10)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 50, Height: 50})
	defer h.Close()
	h.Run(func(*App) {
		kept.Save()
		kept.Translate(10, 10)
		kept.Scale(2, 2)
		kept.Rotate(1)
		kept.FillRect(0, 0, 5, 5, Black)
		kept.FillPath(NewPath().MoveTo(0, 0).LineTo(5, 0).LineTo(5, 5), Black)
		kept.FillPathEvenOdd(NewPath().MoveTo(0, 0).LineTo(5, 0).LineTo(5, 5), Black)
		kept.FillPathEvenOdd(NewPath().MoveTo(0, 0).LineTo(5, 0).LineTo(5, 5), RadialGradient(2, 2, 3, Stop(0, Black), Stop(1, White)))
		kept.Restore()
		if w, _ := kept.Size(); w != 0 {
			t.Error("Size after paint")
		}
	})
}

func TestCanvasTextPlacement(t *testing.T) {
	var mw, mh float32
	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			mw, mh = p.MeasureText("Hello", TextStyle{Size: 20})
			p.DrawText(100, 50, "Hello", TextStyle{Size: 20, Align: End, Baseline: BaselineAlphabetic})
			p.DrawText(100, 50, "Hello", TextStyle{Size: 20, Align: Center, Baseline: BaselineTop})
		}).Width(200).Height(100)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()
	if !(mw > 20 && mw < 80 && mh > 18 && mh < 32) {
		t.Fatalf("MeasureText = %v × %v", mw, mh)
	}
	sc := sceneOf(h)
	if len(sc.Glyphs) != 10 {
		t.Fatalf("glyphs %d", len(sc.Glyphs))
	}
	end, center := sc.Glyphs[0], sc.Glyphs[5]
	if end.Y != 50 {
		t.Errorf("alphabetic baseline at %v", end.Y)
	}
	if d := 100 - end.X; d < mw-2 || d > mw+2 {
		t.Errorf("End-aligned text starts at %v (width %v)", end.X, mw)
	}
	if d := 100 - center.X; d < mw/2-2 || d > mw/2+2 {
		t.Errorf("centered text starts at %v", center.X)
	}
	if center.Y <= 50 || center.Y > 50+mh {
		t.Errorf("top-aligned baseline at %v", center.Y)
	}
}

// The drawing coordinate remains physical while glyph order comes from the
// same HL1 paragraph that supplies the measured width.
func TestCanvasNeutralTextDirection(t *testing.T) {
	const value = "12 !"
	var width float32
	v := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			st := TextStyle{Size: 20}
			width, _ = p.MeasureText(value, st)
			p.DrawText(13, 20, value, st)
		}).Width(240).Height(100)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 100})
	defer h.Close()
	for _, d := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
		h.Run(func(*App) { h.Window().SetLayoutDirection(d) })
		h.Settle()
		p := h.app.fonts.Layout(value, text.Style{Size: 20, FallbackRightToLeft: d == LayoutDirectionRightToLeft}, text.LayoutOptions{})
		gs := sceneOf(h).Glyphs
		if width != p.Width || len(gs) != len(p.Lines[0].Glyphs) {
			t.Fatalf("direction %v: width %v, glyphs %d; want %v, %d", d, width, len(gs), p.Width, len(p.Lines[0].Glyphs))
		}
		for i, want := range p.Lines[0].Glyphs {
			if got := gs[i]; got.Key.Glyph != want.ID || got.X != 13+want.X {
				t.Fatalf("direction %v, glyph %d: got %+v, want ID %v at x %v", d, i, got, want.ID, 13+want.X)
			}
		}
	}
}

func TestCanvasTextScaleAndLang(t *testing.T) {
	const sample = "Hello 直"
	measure := func(scale float32, lang string, sys bool) (mw, mh float32, glyphs []scene.Glyph, direct *text.Paragraph) {
		v := newView(func(*Cx) Element {
			c := Canvas(func(p *Painter) {
				st := TextStyle{Size: 16}
				mw, mh = p.MeasureText(sample, st)
				p.DrawText(10, 20, sample, st)
			}).Width(200).Height(80)
			if lang != "" {
				return Div().Lang(lang).Child(c)
			}
			return c
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 80, Scale: scale, SystemFonts: sys})
		defer h.Close()
		glyphs = slices.Clone(sceneOf(h).Glyphs)
		h.Run(func(*App) {
			direct = h.app.fonts.Layout(sample, text.Style{Size: 16 * scale, Weight: text.WeightRegular, Scale: scale, Lang: lang}, text.LayoutOptions{})
		})
		return mw, mh, glyphs, direct
	}

	w1, h1, _, _ := measure(1, "", true)
	w2, h2, gs2, p2 := measure(2, "ja", true)
	if len(gs2) == 0 || len(gs2) != len(p2.Lines[0].Glyphs) {
		t.Fatalf("scale=2 lang=ja glyphs %d, want %d", len(gs2), len(p2.Lines[0].Glyphs))
	}
	for i, want := range p2.Lines[0].Glyphs {
		if got := gs2[i]; got.Key.Face != want.Face || got.Key.Glyph != want.ID || got.Key.Size != want.Size || got.X != 20+want.X {
			t.Fatalf("glyph %d: got %+v, want face=%d id=%d size=%v x=%v", i, got, want.Face, want.ID, want.Size, 20+want.X)
		}
	}
	if d := w2 - w1; d > 2 || d < -2 {
		t.Errorf("2x MeasureText width = %v, 1x = %v (diff %v > 2)", w2, w1, d)
	}
	if d := h2 - h1; d > 2 || d < -2 {
		t.Errorf("2x MeasureText height = %v, 1x = %v (diff %v > 2)", h2, h1, d)
	}

	_, _, gsZh, pZh := measure(2, "zh-Hans", true)
	if len(gsZh) != len(pZh.Lines[0].Glyphs) {
		t.Fatalf("scale=2 lang=zh-Hans glyphs %d, want %d", len(gsZh), len(pZh.Lines[0].Glyphs))
	}
	for i, want := range pZh.Lines[0].Glyphs {
		if got := gsZh[i]; got.Key.Face != want.Face || got.Key.Glyph != want.ID {
			t.Fatalf("zh-Hans glyph %d: got face=%d id=%d, want face=%d id=%d", i, got.Key.Face, got.Key.Glyph, want.Face, want.ID)
		}
	}
}

func maskAlphaAt(masks []scene.Mask, px, py int) uint8 {
	for _, m := range masks {
		lx, ly := px-int(m.X), py-int(m.Y)
		if lx >= 0 && ly >= 0 && lx < m.Src.Rect.Dx() && ly < m.Src.Rect.Dy() {
			if a := m.Src.AlphaAt(m.Src.Rect.Min.X+lx, m.Src.Rect.Min.Y+ly).A; a > 0 {
				return a
			}
		}
	}
	return 0
}

func imageColorAt(imgs []scene.Image, px, py int) (r, g, b, a uint8, ok bool) {
	for _, img := range imgs {
		lx, ly := px-int(img.Bounds.X), py-int(img.Bounds.Y)
		if lx >= 0 && ly >= 0 && lx < img.Src.Rect.Dx() && ly < img.Src.Rect.Dy() {
			c := img.Src.RGBAAt(img.Src.Rect.Min.X+lx, img.Src.Rect.Min.Y+ly)
			return c.R, c.G, c.B, c.A, true
		}
	}
	return 0, 0, 0, 0, false
}

func shadeGradMaskPixel(gm scene.GradMask, lx, ly int) (r, g, b, a uint8, ok bool) {
	if gm.Src == nil {
		return 0, 0, 0, 0, false
	}
	if lx < 0 || lx >= gm.Src.Rect.Dx() || ly < 0 || ly >= gm.Src.Rect.Dy() {
		return 0, 0, 0, 0, false
	}
	cov := float64(gm.Src.AlphaAt(gm.Src.Rect.Min.X+lx, gm.Src.Rect.Min.Y+ly).A) / 255.0
	t := float64(gm.T0) + (float64(lx)+0.5)*float64(gm.GX) + (float64(ly)+0.5)*float64(gm.GY)
	t = max(0, min(1, t))
	w := cov * float64(gm.Opacity)
	to8 := func(v float64) uint8 { return uint8(math.Round(max(0, min(1, v)) * 255)) }
	return to8((float64(gm.C0.R) + (float64(gm.C1.R)-float64(gm.C0.R))*t) * w),
		to8((float64(gm.C0.G) + (float64(gm.C1.G)-float64(gm.C0.G))*t) * w),
		to8((float64(gm.C0.B) + (float64(gm.C1.B)-float64(gm.C0.B))*t) * w),
		to8((float64(gm.C0.A) + (float64(gm.C1.A)-float64(gm.C0.A))*t) * w),
		true
}

func gradMaskColorAt(masks []scene.GradMask, px, py int) (r, g, b, a uint8, ok bool) {
	for _, gm := range slices.Backward(masks) {
		if gm.Src == nil {
			continue
		}
		x0 := int(math.Floor(float64(gm.X) + 0.5))
		y0 := int(math.Floor(float64(gm.Y) + 0.5))
		if r, g, b, a, hit := shadeGradMaskPixel(gm, px-x0, py-y0); hit {
			return r, g, b, a, true
		}
	}
	return 0, 0, 0, 0, false
}

func rasterColorAt(sc *scene.Scene, px, py int) (r, b, a uint8, ok bool) {
	if r, _, b, a, ok := gradMaskColorAt(sc.GradMasks, px, py); ok {
		return r, b, a, true
	}
	r, _, b, a, ok = imageColorAt(sc.Images, px, py)
	return r, b, a, ok
}

func TestCanvasRotatedSquareDot(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.Translate(16, 16)
			p.Rotate(math.Pi / 4)
			p.StrokePath(NewPath().MoveTo(0, 0).LineTo(0, 0), Stroke{Width: 16, Cap: CapSquare}, Black)
		}).Size(32)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 32, Height: 32, Scale: 1})
	defer h.Close()
	masks := sceneOf(h).Masks
	if maskAlphaAt(masks, 25, 16) == 0 || maskAlphaAt(masks, 23, 23) != 0 {
		t.Fatal("square dot lost its local axes under rotation")
	}
}

func TestCanvasFillEvenOdd(t *testing.T) {
	// Two concentric squares wound in the SAME clockwise direction:
	// FillPath (nonzero) fills the center; FillPathEvenOdd cuts a hole in the center.
	concentric := NewPath().
		MoveTo(0, 0).LineTo(40, 0).LineTo(40, 40).LineTo(0, 40).Close().
		MoveTo(10, 10).LineTo(30, 10).LineTo(30, 30).LineTo(10, 30).Close()
	grad := LinearGradient(0, 0, 40, 0, Stop(0, RGB(0xff0000)), Stop(1, RGB(0x0000ff)))

	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			p.FillPath(concentric, RGB(0xff0000))
			p.Translate(50, 0)
			p.FillPathEvenOdd(concentric, RGB(0x00ff00))
			p.Translate(50, 0)
			p.FillPath(concentric, grad)
			p.Translate(50, 0)
			p.FillPathEvenOdd(concentric, grad)
		}).Width(200).Height(50)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 50})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	sc := sceneOf(h)
	var nzMasks, eoMasks []scene.Mask
	for _, m := range sc.Masks {
		if m.Color == toSceneColor(RGB(0xff0000), 1) {
			nzMasks = append(nzMasks, m)
		} else {
			eoMasks = append(eoMasks, m)
		}
	}
	// Nonzero solid: ring and center both filled.
	if a := maskAlphaAt(nzMasks, 5, 5); a != 255 {
		t.Errorf("nonzero outer (5,5) = %d, want 255", a)
	}
	if a := maskAlphaAt(nzMasks, 20, 20); a != 255 {
		t.Errorf("nonzero center (20,20) = %d, want 255", a)
	}
	// EvenOdd solid: ring filled, center hollow.
	if a := maskAlphaAt(eoMasks, 55, 5); a != 255 {
		t.Errorf("evenodd outer (55,5) = %d, want 255", a)
	}
	if a := maskAlphaAt(eoMasks, 70, 20); a != 0 {
		t.Errorf("evenodd center (70,20) = %d, want 0", a)
	}
	// Gradient masks: NonZero vs EvenOdd must have distinct cache keys and distinct center pixels.
	var nzGrad, eoGrad []scene.GradMask
	for _, gm := range sc.GradMasks {
		if gm.X < 150 {
			nzGrad = append(nzGrad, gm)
		} else {
			eoGrad = append(eoGrad, gm)
		}
	}
	if len(sc.Images) != 0 || len(nzGrad) == 0 || len(eoGrad) == 0 {
		t.Fatalf("got %d images, %d nzGrad, %d eoGrad", len(sc.Images), len(nzGrad), len(eoGrad))
	}
	if nzGrad[0].Key == eoGrad[0].Key {
		t.Errorf("FillPath and FillPathEvenOdd collided on cache key %#x", nzGrad[0].Key)
	}
	if _, _, _, a, ok := gradMaskColorAt(nzGrad, 120, 20); !ok || a != 255 {
		t.Errorf("nonzero gradient center ok=%v a=%d, want 255", ok, a)
	}
	if _, _, _, a, ok := gradMaskColorAt(eoGrad, 170, 20); ok && a != 0 {
		t.Errorf("evenodd gradient center alpha = %d, want 0", a)
	}
}

func TestCanvasTransformStackAndPrimitives(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)

	// 1. Uniform positive scale + translation keeps FillRect/FillRoundedRect/FillCircle/axis-aligned StrokeLine on scene.Quad.
	vQuad := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			p.Restore() // safe no-op on empty stack
			p.Save()
			p.Translate(10, 20)
			p.Scale(2, 2)
			p.FillRect(1, 2, 10, 5, red)
			p.FillRoundedRect(20, 0, 10, 10, 2, blue)
			p.FillCircle(40, 5, 3, red)
			p.StrokeLine(0, 15, 20, 15, Stroke{Width: 2}, blue)
			p.Restore()
			p.Restore() // extra restore is safe
			// Also leave an unmatched Save to verify per-paint isolation.
			p.Save()
			p.Translate(5, 5)
		}).Width(200).Height(100)
	})
	hq := NewHeadless(vQuad, HeadlessOptions{Width: 200, Height: 100})
	defer hq.Close()
	scq := sceneOf(hq)
	if len(scq.Quads) != 4 || len(scq.Masks) != 0 || outlines(hq) != 0 || rasters(hq) != 0 {
		t.Fatalf("uniform scale+translate produced quads=%d masks=%d outlines=%d rasters=%d, want 4/0/0/0",
			len(scq.Quads), len(scq.Masks), outlines(hq), rasters(hq))
	}
	// FillRect(1,2,10,5) -> Scale(2,2) -> (2,4,20,10) -> Translate(10,20) -> (12,24,20,10).
	if got := scq.Quads[0].Bounds; got != (scene.Rect{X: 12, Y: 24, W: 20, H: 10}) {
		t.Errorf("transformed quad bounds = %v, want {12 24 20 10}", got)
	}

	// 2. Stack cap (8) and cap+1 (9, and 12) heap fallback isolation.
	var rectBounds []scene.Rect
	vStack := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			for i := range inlineTransformDepth + 4 {
				p.Save()
				p.Translate(float32(i+1), 0)
			}
			p.FillRect(0, 0, 2, 2, red) // x = sum(1..12) = 78
			for range inlineTransformDepth + 4 {
				p.Restore()
			}
			p.FillRect(0, 10, 2, 2, blue) // back to x = 0
		}).Width(200).Height(100)
	})
	hs := NewHeadless(vStack, HeadlessOptions{Width: 200, Height: 100})
	defer hs.Close()
	for _, q := range sceneOf(hs).Quads {
		rectBounds = append(rectBounds, q.Bounds)
	}
	if len(rectBounds) != 2 || rectBounds[0].X != 78 || rectBounds[1].X != 0 {
		t.Errorf("deep stack bounds = %v, want x=78 then x=0", rectBounds)
	}

	// 3. Rotation and non-uniform scaling fall back to affine path rasterization for all primitives.
	vRot := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			// Rotate 90 deg clockwise around (50, 50): local (10, 0) -> world (50, 60).
			p.Save()
			p.Translate(50, 50)
			p.Rotate(math.Pi / 2)
			p.FillRect(10, -5, 20, 10, red)                  // lands in x=[45,55], y=[60,80]
			p.FillRoundedRect(-30, -5, 20, 10, 3, blue)      // lands in x=[45,55], y=[20,40]
			p.StrokeLine(0, 0, 20, 0, Stroke{Width: 4}, red) // vertical from (50,50) to (50,70)
			p.Restore()

			// Non-uniform scale (2, 1) around (120, 50): FillCircle(0, 0, 10) becomes ellipse rx=20, ry=10.
			p.Save()
			p.Translate(120, 50)
			p.Scale(2, 1)
			p.FillCircle(0, 0, 10, blue)
			p.StrokePath(NewPath().MoveTo(-15, -20).LineTo(-15, 20), Stroke{Width: 2, Dash: []float32{8, 2}}, red)
			p.Restore()
		}).Width(200).Height(100)
	})
	hr := NewHeadless(vRot, HeadlessOptions{Width: 200, Height: 100})
	defer hr.Close()
	scr := sceneOf(hr)
	if len(scr.Quads) != 0 || len(scr.Masks) == 0 {
		t.Fatalf("rotated/scaled primitives produced %d quads and %d masks, want 0 quads and >0 masks", len(scr.Quads), len(scr.Masks))
	}
	if a := maskAlphaAt(scr.Masks, 50, 70); a != 255 {
		t.Errorf("rotated rect (50,70) alpha = %d, want 255", a)
	}
	if a := maskAlphaAt(scr.Masks, 70, 50); a != 0 {
		t.Errorf("unrotated position (70,50) alpha = %d, want 0", a)
	}
	if a := maskAlphaAt(scr.Masks, 50, 30); a != 255 {
		t.Errorf("rotated roundrect (50,30) alpha = %d, want 255", a)
	}
	if a := maskAlphaAt(scr.Masks, 136, 50); a != 255 {
		t.Errorf("stretched ellipse major axis (136,50) alpha = %d, want 255", a)
	}
	if a := maskAlphaAt(scr.Masks, 120, 65); a != 0 {
		t.Errorf("stretched ellipse outside minor axis (120,65) alpha = %d, want 0", a)
	}
}

func TestCanvasRotatedClipAndText(t *testing.T) {
	red := RGB(0xff0000)
	var mw1, mh1, mw2, mh2 float32
	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			// MeasureText/DrawText use element logical pixels (not scaled by any TextScale).
			mw1, mh1 = p.MeasureText("ABC", TextStyle{Size: 16})
			mw2, mh2 = p.MeasureText("ABC", TextStyle{Size: 32})

			// Rotate 45 deg around (60, 60), ClipRect a 40×40 square centered at origin,
			// and draw a huge red FillRect inside: only the rotated diamond should show.
			p.Save()
			p.Translate(60, 60)
			p.Rotate(math.Pi / 4)
			p.ClipRect(-20, -20, 40, 40, func() {
				p.FillRect(-50, -50, 100, 100, red)
			})
			p.Restore()

			// Axis-aligned non-uniform scale ClipRect still uses scene.PushClip directly.
			p.Save()
			p.Scale(2, 1)
			p.ClipRect(10, 10, 10, 10, func() {
				p.DrawText(12, 18, "Hi", TextStyle{Size: 10})
			})
			p.Restore()

			// Rotated text uses a rotated scene.Layer.
			p.Save()
			p.Translate(150, 50)
			p.Rotate(math.Pi / 2)
			p.DrawText(0, 0, "R", TextStyle{Size: 14, Align: Center, Baseline: BaselineMiddle})
			p.Restore()
		}).Width(200).Height(120)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if !(mw2 > mw1*1.8 && mh2 > mh1*1.8) {
		t.Errorf("MeasureText logical pixel scaling mismatch: 16->(%v,%v), 32->(%v,%v)", mw1, mh1, mw2, mh2)
	}
	sc := sceneOf(h)
	// Rotated diamond centered at (60,60): half-width is 20*sqrt(2) ~= 28.28 along axes;
	// at corner of unrotated bounding box (60+24, 60+24) = (84, 84) distance from center
	// along rotated axes is |24+24|/sqrt(2) = 33.9 > 20, so it MUST be clipped out!
	if a := maskAlphaAt(sc.Masks, 60, 60); a != 255 {
		t.Errorf("rotated clip center (60,60) = %d, want 255", a)
	}
	if a := maskAlphaAt(sc.Masks, 60+24, 60); a != 255 {
		t.Errorf("rotated clip diamond tip (84,60) = %d, want 255", a)
	}
	for _, corner := range [][2]int{{60 + 24, 60 + 24}, {60 - 24, 60 + 24}, {60 + 24, 60 - 24}, {60 - 24, 60 - 24}} {
		if a := maskAlphaAt(sc.Masks, corner[0], corner[1]); a != 0 {
			t.Errorf("rotated clip AABB corner (%d,%d) outside rotated poly = %d, want 0", corner[0], corner[1], a)
		}
	}
	// Verify rotated text pushed a scene.Layer with Rotation ~= pi/2.
	foundRotLayer := false
	for _, l := range sc.Layers {
		if math.Abs(float64(l.Rotation)-math.Pi/2) < 1e-4 {
			foundRotLayer = true
		}
	}
	if !foundRotLayer {
		t.Errorf("expected rotated scene.Layer for rotated Painter.DrawText; layers=%v", sc.Layers)
	}
}

func TestCanvasRadialGradientAndManyStops(t *testing.T) {
	makeStops := func(n int) []GradientStop {
		out := make([]GradientStop, n)
		for i := range n {
			f := float32(i) / float32(n-1)
			out[i] = Stop(f, RGB(uint32(255*f)<<16|uint32(255*(1-f))))
		}
		return out
	}

	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			box := NewPath().MoveTo(0, 0).LineTo(60, 0).LineTo(60, 60).LineTo(0, 60).Close()
			// RadialGradient with 2 stops.
			p.FillPath(box, RadialGradient(30, 30, 25, Stop(0, RGB(0xff0000)), Stop(1, RGB(0x0000ff))))

			// RadialGradient with rotation + non-uniform scale (ellipse) and 9 stops (slow path).
			p.Save()
			p.Translate(100, 30)
			p.Rotate(math.Pi / 2)
			p.Scale(2, 1)
			ell := NewPath().MoveTo(-25, -25).LineTo(25, -25).LineTo(25, 25).LineTo(-25, 25).Close()
			p.FillPath(ell, RadialGradient(0, 0, 20, makeStops(9)...))
			p.Restore()

			// LinearGradient with 16 stops.
			p.Save()
			p.Translate(0, 70)
			bar := NewPath().MoveTo(0, 0).LineTo(160, 0).LineTo(160, 20).LineTo(0, 20).Close()
			p.FillPath(bar, LinearGradient(0, 0, 160, 0, makeStops(16)...))
			p.Restore()
		}).Width(200).Height(120)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	sc := sceneOf(h)
	if len(sc.Images) != 3 {
		t.Fatalf("got %d images, want 3", len(sc.Images))
	}
	// First image: circular radial gradient centered at (30, 30).
	if r, _, b, a, ok := imageColorAt(sc.Images[0:1], 30, 30); !ok || a != 255 || r < 245 || b > 10 {
		t.Errorf("radial center = (%d,%d,%d,%d) ok=%v", r, 0, b, a, ok)
	}
	if r, _, b, a, ok := imageColorAt(sc.Images[0:1], 56, 30); !ok || a != 255 || b < 245 || r > 10 {
		t.Errorf("radial edge = (%d,%d,%d,%d) ok=%v", r, 0, b, a, ok)
	}
	// Second image: rotated by 90 deg + scale(2,1) -> major axis is now vertical (y)!
	// At (100, 30+38) y-offset is 38 (< 40), whereas x-offset (100+24, 30) is >= 20 -> already clamped to end stop (red).
	if r, _, b, _, ok := imageColorAt(sc.Images[1:2], 100, 30); !ok || b < 245 || r > 10 {
		t.Errorf("rotated elliptical center = (%d,%d) ok=%v, want blue", r, b, ok)
	}
	if r, _, b, _, ok := imageColorAt(sc.Images[1:2], 124, 30); !ok || r < 245 || b > 10 {
		t.Errorf("rotated elliptical minor axis edge = (%d,%d) ok=%v, want red", r, b, ok)
	}
	if r, _, b, _, ok := imageColorAt(sc.Images[1:2], 100, 50); !ok || r < 50 || b < 50 {
		t.Errorf("rotated elliptical major axis midpoint = (%d,%d) ok=%v, want intermediate blend", r, b, ok)
	}
	// Third image: 16-stop linear gradient fades from blue (x=1) to red (x=159).
	r0, _, b0, _, ok0 := imageColorAt(sc.Images[2:3], 1, 80)
	r1, _, b1, _, ok1 := imageColorAt(sc.Images[2:3], 159, 80)
	if !ok0 || !ok1 || !(b0 > r0 && r1 > b1) {
		t.Errorf("16-stop linear: start=(%d,%d) end=(%d,%d)", r0, b0, r1, b1)
	}
}

func TestCanvasSubpixelGradientCache(t *testing.T) {
	const d = 1.0 / 256
	stops := []GradientStop{Stop(0, Black), Stop(1, White)}
	for _, tc := range []struct {
		name string
		a, b Gradient
	}{
		{"horizontal", LinearGradient(32, 32, 32+d, 32, stops...), LinearGradient(32, 32, 32-d, 32, stops...)},
		{"vertical", LinearGradient(32, 32, 32, 32+d, stops...), LinearGradient(32, 32, 32, 32-d, stops...)},
		{"origin", LinearGradient(32.5, 32, 32.5+d, 32, stops...), LinearGradient(32.5-d, 32, 32.5, 32, stops...)},
		{"center", RadialGradient(32.5, 32.5, d, stops...), RadialGradient(32.5, 32.5+d, d, stops...)},
		{"radius", RadialGradient(32.5+d, 32.5, d, stops...), RadialGradient(32.5+d, 32.5, 2*d, stops...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draw := func(first, second Gradient) (scene.Image, scene.Image) {
				t.Helper()
				v := newView(func(cx *Cx) Element {
					return Canvas(func(p *Painter) {
						box := rectPath(0, 0, 64, 64)
						p.FillPath(box, first)
						p.FillPath(box, second)
						p.Translate(7, 5)
						p.FillPath(box, second)
					}).Width(80).Height(80)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80})
				defer h.Close()
				imgs := sceneOf(h).Images
				if len(imgs) != 3 || rasters(h) != 2 {
					t.Fatalf("got %d images, %d rasters, want 3 and 2", len(imgs), rasters(h))
				}
				if imgs[0].Key == imgs[1].Key || imgs[1].Key != imgs[2].Key || imgs[1].Src != imgs[2].Src {
					t.Fatalf("only the translated gradient should hit: keys %x %x %x", imgs[0].Key, imgs[1].Key, imgs[2].Key)
				}
				return imgs[0], imgs[1]
			}
			coldA, warmB := draw(tc.a, tc.b)
			coldB, warmA := draw(tc.b, tc.a)
			if slices.Equal(coldA.Src.Pix, coldB.Src.Pix) {
				t.Fatal("different gradients produced identical cold pixels")
			}
			if !slices.Equal(coldA.Src.Pix, warmA.Src.Pix) || !slices.Equal(coldB.Src.Pix, warmB.Src.Pix) {
				t.Fatal("gradient pixels depend on cache warm-up order")
			}
		})
	}
}

func TestCanvasLinearGradientAffine(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	grad := LinearGradient(0, 0, 10, 10, Stop(0, red), Stop(1, blue))

	var ranges [3][2]int
	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			// 1. Scale(4, 1): user (10, 0) -> phys (40, 0) has t = 0.5, not 0.941.
			ranges[0][0] = len(p.sc.GradMasks)
			p.Save()
			p.Scale(4, 1)
			p.FillPath(rectPath(0, 0, 20, 20), grad)
			p.Restore()
			ranges[0][1] = len(p.sc.GradMasks)

			// 2. Rotate(pi/4) + Scale(2, 1) around (120, 20).
			ranges[1][0] = len(p.sc.GradMasks)
			p.Save()
			p.Translate(120, 20)
			p.Rotate(math.Pi / 4)
			p.Scale(2, 1)
			p.FillPath(rectPath(0, 0, 20, 20), LinearGradient(0, 0, 20, 0, Stop(0, red), Stop(1, blue)))
			p.Restore()
			ranges[1][1] = len(p.sc.GradMasks)

			// 3. Shear via Rotate(pi/4) -> Scale(3, 1) -> Rotate(-pi/4) around (10, 40).
			ranges[2][0] = len(p.sc.GradMasks)
			p.Save()
			p.Translate(10, 40)
			p.Rotate(math.Pi / 4)
			p.Scale(3, 1)
			p.Rotate(-math.Pi / 4)
			p.FillPath(rectPath(-10, -10, 40, 40), LinearGradient(0, 0, 20, 0, Stop(0, red), Stop(1, blue)))
			p.Restore()
			ranges[2][1] = len(p.sc.GradMasks)
		}).Width(220).Height(120)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 120})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	sc := sceneOf(h)
	if len(sc.Images) != 0 || len(sc.GradMasks) < 3 {
		t.Fatalf("got %d images and %d gradMasks, want 0 and >=3", len(sc.Images), len(sc.GradMasks))
	}
	// Region 0: Scale(4,1) at phys (40, 0) -> user (10, 0) -> t=0.5 (50/50 red+blue).
	if r, _, b, a, ok := gradMaskColorAt(sc.GradMasks[ranges[0][0]:ranges[0][1]], 40, 1); !ok || a != 255 || r < 105 || r > 150 || b < 105 || b > 150 {
		t.Errorf("Scale(4,1) linear gradient at phys(40,1) = (%d,%d,%d) ok=%v, want ~50/50 blend", r, b, a, ok)
	}
	if r, _, b, a, ok := gradMaskColorAt(sc.GradMasks[ranges[0][0]:ranges[0][1]], 40, 10); !ok || a != 255 || b < 245 || r > 10 {
		t.Errorf("Scale(4,1) linear gradient at phys(40,10) = (%d,%d,%d) ok=%v, want blue (t=1)", r, b, a, ok)
	}

	// Region 1: Rotate(pi/4)+Scale(2,1) user (10, 10) -> phys(120 + 20*cos - 10*sin, 20 + 20*sin + 10*cos) -> t=0.5.
	sn, cs := math.Sincos(math.Pi / 4)
	px1 := int(math.Round(120 + 20*cs - 10*sn))
	py1 := int(math.Round(20 + 20*sn + 10*cs))
	if r, _, b, a, ok := gradMaskColorAt(sc.GradMasks[ranges[1][0]:ranges[1][1]], px1, py1); !ok || a != 255 || r < 110 || r > 145 || b < 110 || b > 145 {
		t.Errorf("Rotate+Scale linear gradient at (%d,%d) = (%d,%d,%d) ok=%v, want ~50/50 blend", px1, py1, r, b, a, ok)
	}

	// Region 2: Shear matrix M = R(pi/4)*diag(3,1)*R(-pi/4) = [[2, 1], [1, 2]].
	// User isoline u_x = 10 (t=0.5) inside rect [-10..30]x[-10..30]:
	// user(10, -5)->phys(25, 40), user(10, 0)->phys(30, 50), user(10, 5)->phys(35, 60).
	for _, pt := range []image.Point{{25, 40}, {30, 50}, {35, 60}} {
		if r, _, b, a, ok := gradMaskColorAt(sc.GradMasks[ranges[2][0]:ranges[2][1]], pt.X, pt.Y); !ok || a != 255 || r < 110 || r > 145 || b < 110 || b > 145 {
			t.Errorf("Sheared linear gradient at %v = (%d,%d,%d) ok=%v, want ~50/50 blend (t=0.5)", pt, r, b, a, ok)
		}
	}
}

func imageInkBounds(img scene.Image, minAlpha uint8) (minX, minY, maxX, maxY int, ok bool) {
	if img.Src == nil {
		return 0, 0, 0, 0, false
	}
	ox, oy := int(img.Bounds.X), int(img.Bounds.Y)
	w, h := img.Src.Rect.Dx(), img.Src.Rect.Dy()
	minX, minY = math.MaxInt, math.MaxInt
	maxX, maxY = math.MinInt, math.MinInt
	for y := range h {
		for x := range w {
			if img.Src.RGBAAt(img.Src.Rect.Min.X+x, img.Src.Rect.Min.Y+y).A > minAlpha {
				px, py := ox+x, oy+y
				minX, minY = min(minX, px), min(minY, py)
				maxX, maxY = max(maxX, px), max(maxY, py)
				ok = true
			}
		}
	}
	return minX, minY, maxX, maxY, ok
}

func imageRowSpanAndCenterX(img scene.Image, physY int, minAlpha uint8) (width int, centerX float64, ok bool) {
	if img.Src == nil {
		return 0, 0, false
	}
	ox, oy := int(img.Bounds.X), int(img.Bounds.Y)
	ly := physY - oy
	if ly < 0 || ly >= img.Src.Rect.Dy() {
		return 0, 0, false
	}
	minX, maxX := math.MaxInt, math.MinInt
	var sumW, sumX float64
	for x := range img.Src.Rect.Dx() {
		a := img.Src.RGBAAt(img.Src.Rect.Min.X+x, img.Src.Rect.Min.Y+ly).A
		if a > minAlpha {
			px := ox + x
			minX = min(minX, px)
			maxX = max(maxX, px)
			sumW += float64(a)
			sumX += float64(a) * (float64(px) + 0.5)
		}
	}
	if sumW == 0 {
		return 0, 0, false
	}
	return maxX - minX + 1, sumX / sumW, true
}

func TestCanvasTextAffineAndClipPolys(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)

	// 1. Horizontal reflection Scale(-1, 1) mirrors "L" into x <= 100 above baseline y=50
	// (no 180-degree rotation below baseline).
	vReflH := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Translate(100, 50)
			p.Scale(-1, 1)
			p.DrawText(0, 0, "L", TextStyle{Size: 32, Color: red})
			p.Restore()
		}).Width(200).Height(100)
	})
	hReflH := NewHeadless(vReflH, HeadlessOptions{Width: 200, Height: 100})
	defer hReflH.Close()
	scH := sceneOf(hReflH)
	if len(scH.Images) != 1 {
		t.Fatalf("horizontal reflection: got %d images, want 1", len(scH.Images))
	}
	x0, y0, x1, y1, ok := imageInkBounds(scH.Images[0], 32)
	if !ok {
		t.Fatal("horizontal reflection produced no visible pixels")
	}
	if x1 > 100 || x0 < 65 || y1 > 51 || y0 < 15 {
		t.Errorf("horizontal reflection bounds = [%d..%d]x[%d..%d], want x<=100 above baseline y=50", x0, x1, y0, y1)
	}
	topW, topCX, okTop := imageRowSpanAndCenterX(scH.Images[0], y0+3, 32)
	botW, botCX, okBot := imageRowSpanAndCenterX(scH.Images[0], y1-1, 32)
	if !okTop || !okBot || botW < topW*2 || topCX <= botCX {
		t.Errorf("horizontal mirrored L shape wrong: topW=%d topCX=%.1f, botW=%d botCX=%.1f", topW, topCX, botW, botCX)
	}

	// 2. Vertical reflection Scale(1, -1) mirrors "L" below baseline y=50 with horizontal bar at top.
	vReflV := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Translate(100, 50)
			p.Scale(1, -1)
			p.DrawText(0, 0, "L", TextStyle{Size: 32, Color: red})
			p.Restore()
		}).Width(200).Height(100)
	})
	hReflV := NewHeadless(vReflV, HeadlessOptions{Width: 200, Height: 100})
	defer hReflV.Close()
	scV := sceneOf(hReflV)
	if len(scV.Images) != 1 {
		t.Fatalf("vertical reflection: got %d images, want 1", len(scV.Images))
	}
	vx0, vy0, vx1, vy1, ok := imageInkBounds(scV.Images[0], 32)
	if !ok {
		t.Fatal("vertical reflection produced no visible pixels")
	}
	if vx0 < 99 || vx1 > 135 || vy0 < 49 || vy1 > 85 {
		t.Errorf("vertical reflection bounds = [%d..%d]x[%d..%d], want x>=100 below baseline y=50", vx0, vx1, vy0, vy1)
	}
	vTopW, _, vOkTop := imageRowSpanAndCenterX(scV.Images[0], vy0+1, 32)
	vBotW, _, vOkBot := imageRowSpanAndCenterX(scV.Images[0], vy1-3, 32)
	if !vOkTop || !vOkBot || vTopW < vBotW*2 {
		t.Errorf("vertical mirrored L shape wrong: topW=%d (ok=%v), botW=%d (ok=%v)", vTopW, vOkTop, vBotW, vOkBot)
	}

	// 3. Non-uniform scaling: Scale(2, 0.5) vs Scale(0.5, 2) on "H" must differ ~4x in width and height.
	vScale := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Translate(20, 40)
			p.Scale(2, 0.5)
			p.DrawText(0, 0, "H", TextStyle{Size: 28, Color: blue})
			p.Restore()

			p.Save()
			p.Translate(140, 80)
			p.Scale(0.5, 2)
			p.DrawText(0, 0, "H", TextStyle{Size: 28, Color: blue})
			p.Restore()
		}).Width(220).Height(100)
	})
	hScale := NewHeadless(vScale, HeadlessOptions{Width: 220, Height: 100})
	defer hScale.Close()
	scS := sceneOf(hScale)
	if len(scS.Images) != 2 {
		t.Fatalf("non-uniform scale: got %d images, want 2", len(scS.Images))
	}
	ax0, ay0, ax1, ay1, okA := imageInkBounds(scS.Images[0], 32)
	bx0, by0, bx1, by1, okB := imageInkBounds(scS.Images[1], 32)
	if !okA || !okB {
		t.Fatal("non-uniform scale produced empty text")
	}
	aw, ah := ax1-ax0+1, ay1-ay0+1
	bw, bh := bx1-bx0+1, by1-by0+1
	if !(aw > bw*3 && bh > ah*3) {
		t.Errorf("Scale(2,0.5)=(%dx%d) vs Scale(0.5,2)=(%dx%d), expected ~4x aspect flip", aw, ah, bw, bh)
	}

	// 4. Skew transformation: R(-pi/4) * Scale(2, 0.5) * R(pi/4) = [[1.25, -0.75], [-0.75, 1.25]]
	// slants vertical stems of "I" toward +x at the top (y < 0).
	vSkew := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Translate(80, 80)
			p.Rotate(-math.Pi / 4)
			p.Scale(2, 0.5)
			p.Rotate(math.Pi / 4)
			p.DrawText(0, 0, "I", TextStyle{Size: 36, Color: blue})
			p.Restore()
		}).Width(160).Height(120)
	})
	hSkew := NewHeadless(vSkew, HeadlessOptions{Width: 160, Height: 120})
	defer hSkew.Close()
	scK := sceneOf(hSkew)
	if len(scK.Images) != 1 {
		t.Fatalf("skewed text: got %d images, want 1", len(scK.Images))
	}
	_, ky0, _, ky1, okK := imageInkBounds(scK.Images[0], 32)
	if !okK {
		t.Fatal("skewed text empty")
	}
	_, topSkewCX, okSkewT := imageRowSpanAndCenterX(scK.Images[0], ky0+3, 32)
	_, botSkewCX, okSkewB := imageRowSpanAndCenterX(scK.Images[0], ky1-3, 32)
	if !okSkewT || !okSkewB || topSkewCX <= botSkewCX+5 {
		t.Errorf("skewed I did not slant top right: topCX=%.2f, botCX=%.2f", topSkewCX, botSkewCX)
	}

	// 5. Text inside rotated Clip must never leak outside the rotated polygon into AABB corners.
	// Also verify whole-pixel pan + opacity change reuse cached path pixels without re-rasterizing.
	var panX, panY float32
	opacity := float32(1)
	vClip := newView(func(cx *Cx) Element {
		return Div().OverflowHidden().Width(240).Height(240).Child(
			Canvas(func(p *Painter) {
				p.Save()
				p.Translate(100, 100)
				p.Rotate(math.Pi / 4)
				p.ClipRect(-20, -20, 40, 40, func() {
					p.Rotate(-math.Pi / 4)
					p.DrawText(-60, 0, "HHHHHHHHHH\nHHHHHHHHHH", TextStyle{Size: 26, Baseline: BaselineMiddle, Color: red})
				})
				p.Restore()
			}).Absolute().Left(panX).Top(panY).Width(200).Height(200).Opacity(opacity),
		)
	})
	hClip := NewHeadless(vClip, HeadlessOptions{Width: 240, Height: 240})
	defer hClip.Close()
	if errs := hClip.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	firstRasters := rasters(hClip)
	if firstRasters == 0 {
		t.Fatal("expected rotated clipped text rasterization")
	}
	scC := sceneOf(hClip)
	if len(scC.Images) != 1 {
		t.Fatalf("rotated clipped text: got %d images, want 1", len(scC.Images))
	}
	imgC := scC.Images[0]
	var maxCenterAlpha uint8
	oxC, oyC := int(imgC.Bounds.X), int(imgC.Bounds.Y)
	for ly := range imgC.Src.Rect.Dy() {
		for lx := range imgC.Src.Rect.Dx() {
			a := imgC.Src.RGBAAt(imgC.Src.Rect.Min.X+lx, imgC.Src.Rect.Min.Y+ly).A
			if a == 0 {
				continue
			}
			px := float64(oxC+lx) + 0.5
			py := float64(oyC+ly) + 0.5
			if math.Abs(px-100) <= 10 && math.Abs(py-100) <= 10 && a > maxCenterAlpha {
				maxCenterAlpha = a
			}
			// Rotated [-20,20]^2 diamond condition: (|x-100| + |y-100|) / sqrt(2) <= 20.
			dist := (math.Abs(px-100) + math.Abs(py-100)) / math.Sqrt2
			if dist > 21.0 {
				t.Errorf("text pixel at (%.1f, %.1f) leaked outside rotated clip (dist=%.2f > 20): alpha=%d", px, py, dist, a)
			}
		}
	}
	if maxCenterAlpha < 200 {
		t.Errorf("rotated clip center text alpha = %d, want > 200", maxCenterAlpha)
	}

	// Whole-pixel pan and opacity fade must reuse cached affine text pixels.
	update(hClip, vClip, func() { panX, panY, opacity = 12, 8, 0.5 })
	if n := rasters(hClip); n != firstRasters {
		t.Errorf("pan+opacity re-rasterized affine text: got %d rasters, want %d", n, firstRasters)
	}
	checkPathBytes(t, hClip)
}

func TestCanvasSaveDepthLimitAndQuadHugeRadius(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)

	// 1. Transform stack cap (8), cap+1 (9), maxTransformDepth (256), and overflow (>256)
	// maintain paired Restore semantics without growing stackOverflow past maxTransformDepth-8.
	var overflowCapAtPeak int
	var xAtCap, xAtOverflow, xAfterFullRestore float32
	vDepth := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			// Exercise exact cap = 8 and cap+1 = 9 first.
			for range inlineTransformDepth {
				p.Save()
				p.Translate(1, 0)
			}
			p.Save() // cap+1 = 9: triggers stackOverflow
			p.Translate(1, 0)
			p.FillRect(0, 0, 2, 2, red) // x = 9
			for range inlineTransformDepth + 1 {
				p.Restore()
			}
			// Now test up to maxTransformDepth + 50 (306 saves).
			for range maxTransformDepth + 50 {
				p.Save()
				p.Translate(1, 0)
			}
			overflowCapAtPeak = len(p.stackOverflow)
			p.FillRect(0, 20, 2, 2, blue) // x = maxTransformDepth + 50 = 306 (translation still works, stack capped)
			for range 50 {
				p.Restore()
			}
			// Restored back into the 256th layer, all prior 256 saved states are intact!
			p.FillRect(0, 30, 2, 2, red)
			for range maxTransformDepth {
				p.Restore()
			}
			p.FillRect(0, 40, 2, 2, blue) // x = 0
		}).Width(400).Height(100)
	})
	hDepth := NewHeadless(vDepth, HeadlessOptions{Width: 400, Height: 100})
	defer hDepth.Close()
	if errs := hDepth.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if wantMaxOverflow := maxTransformDepth - inlineTransformDepth; overflowCapAtPeak != wantMaxOverflow {
		t.Errorf("stackOverflow len at 306 saves = %d, want capped at %d", overflowCapAtPeak, wantMaxOverflow)
	}
	qs := sceneOf(hDepth).Quads
	if len(qs) != 4 {
		t.Fatalf("got %d quads, want 4", len(qs))
	}
	xAtCap = qs[0].Bounds.X
	xAtOverflow = qs[1].Bounds.X
	xAfterFullRestore = qs[3].Bounds.X
	if xAtCap != 9 || xAtOverflow != float32(maxTransformDepth+50) || xAfterFullRestore != 0 {
		t.Errorf("quad positions = (%.0f, %.0f, %.0f), want (9, %d, 0)", xAtCap, xAtOverflow, xAfterFullRestore, maxTransformDepth+50)
	}

	// 2. Painter.addQuad clamps huge corner radius in logical space before scaling,
	// preventing float32 +Inf overflow from silently dropping the quad.
	vRad := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Scale(10, 10)
			p.FillRoundedRect(1, 2, 20, 10, math.MaxFloat32, red)
			p.FillRoundedRect(1, 15, 20, 10, 1e38, blue)
			p.Restore()
		}).Width(300).Height(300)
	})
	hRad := NewHeadless(vRad, HeadlessOptions{Width: 300, Height: 300, Scale: 2})
	defer hRad.Close()
	if errs := hRad.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	scRad := sceneOf(hRad)
	if len(scRad.Quads) != 2 {
		t.Fatalf("huge corner radius produced %d quads, want 2 (must not be dropped on +Inf)", len(scRad.Quads))
	}
	for i, q := range scRad.Quads {
		// Scaled by 10 (CTM) * 2 (window scale) = 20; logical half-height = 5 -> radius = 100.
		if q.Bounds.W != 400 || q.Bounds.H != 200 || q.Radii != scene.UniformRadii(100) {
			t.Errorf("quad[%d] = Bounds:%v Radii:%v, want W=400 H=200 Radii=100", i, q.Bounds, q.Radii)
		}
	}
}

func TestCanvasTextAffineAlignmentScaleEffectAndColor(t *testing.T) {
	red := RGB(0xff0000)

	// Cover Align: Center/End, Baseline: Top/Middle/Bottom, singular CTM guard,
	// static ScaleEffect, ContentTransform zoom, and SystemFonts emoji if available.
	v := newView(func(cx *Cx) Element {
		c := Canvas(func(p *Painter) {
			p.Save()
			p.Scale(1.5, 1)
			p.DrawText(40, 20, "AB", TextStyle{Size: 16, Align: Center, Baseline: BaselineTop, Color: red})
			p.DrawText(80, 50, "CD", TextStyle{Size: 16, Align: End, Baseline: BaselineBottom, Color: red})
			p.Restore()

			// Singular CTM safely skips without error.
			p.Save()
			p.Scale(0, 1)
			p.DrawText(10, 10, "Skip", TextStyle{Size: 16, Color: red})
			p.Restore()

			// Color emoji (when available on host) under horizontal reflection.
			p.Save()
			p.Translate(120, 40)
			p.Scale(-1, 1)
			p.DrawText(0, 0, "😀", TextStyle{Size: 20, Align: Center, Baseline: BaselineMiddle, Color: red})
			p.Restore()
		}).Width(200).Height(100)
		return Div().Width(300).Height(150).ScaleEffect(1.25).Child(c)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 150, Scale: 2, SystemFonts: true})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	sc := sceneOf(h)
	if len(sc.Images) < 2 {
		t.Fatalf("expected >= 2 affine text images, got %d", len(sc.Images))
	}
	for i, im := range sc.Images {
		if im.Src == nil || im.Bounds.W <= 0 || im.Bounds.H <= 0 {
			t.Errorf("image[%d] empty: %+v", i, im)
		}
	}
}

func TestCanvasTextNaNAlphaAndClampedSize4096(t *testing.T) {
	nanCol := Color{R: 1, A: float32(math.NaN())}

	// 1. NaN color alpha short-circuits all Canvas primitives including Text.
	vNaN := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.FillRect(0, 0, 40, 40, nanCol)
			p.FillRoundedRect(0, 0, 40, 40, 6, nanCol)
			p.FillCircle(20, 20, 10, nanCol)
			p.StrokeLine(0, 0, 20, 20, Stroke{Width: 2}, nanCol)
			p.FillPath(NewPath().MoveTo(0, 0).LineTo(20, 0).LineTo(20, 20).Close(), nanCol)
			p.StrokePath(NewPath().MoveTo(0, 0).LineTo(20, 20), Stroke{Width: 2}, nanCol)
			p.DrawText(4, 20, "Hidden", TextStyle{Size: 16, Color: nanCol})
			p.Save()
			p.Scale(2, 1)
			p.DrawText(4, 20, "HiddenAffine", TextStyle{Size: 16, Color: nanCol})
			p.Restore()
		}).Width(100).Height(100)
	})
	hNaN := NewHeadless(vNaN, HeadlessOptions{Width: 100, Height: 100})
	defer hNaN.Close()
	scNaN := sceneOf(hNaN)
	if len(scNaN.Quads) != 0 || len(scNaN.Glyphs) != 0 || len(scNaN.Images) != 0 || len(scNaN.Shadows) != 0 || len(scNaN.Masks) != 0 {
		t.Fatalf("NaN alpha emitted scene primitives: quads=%d glyphs=%d images=%d shadows=%d masks=%d",
			len(scNaN.Quads), len(scNaN.Glyphs), len(scNaN.Images), len(scNaN.Shadows), len(scNaN.Masks))
	}

	// 2. Font size > 4096 matches FontSystem.Layout 4096 clamp on both simple and affine text paths.
	renderAtSize := func(sz float32) (mw, mh float32, sc *scene.Scene) {
		var w, h float32
		v := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				st := TextStyle{Size: sz, Color: RGB(0x112233)}
				w, h = p.MeasureText("H", st)
				// Simple scaled path (addGlyphs receives clamped size).
				p.Save()
				p.Translate(10, 40)
				p.Scale(0.01, 0.01)
				p.DrawText(0, 0, "H", st)
				p.Restore()
				// Affine path (appendAffineGlyphSprite receives clamped baseSize).
				p.Save()
				p.Translate(60, 40)
				p.Scale(0.02, 0.01)
				p.DrawText(0, 0, "H", st)
				p.Restore()
			}).Width(200).Height(120)
		})
		hd := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
		defer hd.Close()
		return w, h, sceneOf(hd)
	}
	w4096, h4096, sc4096 := renderAtSize(4096)
	w8192, h8192, sc8192 := renderAtSize(8192)
	if w4096 != w8192 || h4096 != h8192 {
		t.Fatalf("MeasureText(8192)=(%v,%v) != MeasureText(4096)=(%v,%v)", w8192, h8192, w4096, h4096)
	}
	if len(sc4096.Glyphs) == 0 || len(sc4096.Glyphs) != len(sc8192.Glyphs) {
		t.Fatalf("simple path glyph count mismatch: 4096=%d, 8192=%d", len(sc4096.Glyphs), len(sc8192.Glyphs))
	}
	for i := range sc4096.Glyphs {
		if sc4096.Glyphs[i].Key.Size != sc8192.Glyphs[i].Key.Size {
			t.Errorf("glyph[%d] size = %v (at 8192), want %v (at 4096)", i, sc8192.Glyphs[i].Key.Size, sc4096.Glyphs[i].Key.Size)
		}
	}
	if len(sc4096.Images) != 1 || len(sc8192.Images) != 1 {
		t.Fatalf("expected 1 affine text image each: 4096=%d, 8192=%d", len(sc4096.Images), len(sc8192.Images))
	}
	if sc4096.Images[0].Bounds != sc8192.Images[0].Bounds {
		t.Errorf("affine text bounds at 8192 = %+v, want %+v (at 4096)", sc8192.Images[0].Bounds, sc4096.Images[0].Bounds)
	}
}

func TestCanvasBrushAndFiveVerbs(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	grad := LinearGradient(0, 0, 40, 0, Stop(0, red), Stop(1, blue))

	// 1. Pointer brushes (*Color, *Gradient) draw, while nil interface and typed-nil
	// pointers ((*Color)(nil), (*Gradient)(nil)) and invalid radii/sizes/widths skip safely.
	var nilColor *Color
	var nilGrad *Gradient
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))

	degenerateCases := []struct {
		name string
		draw func(*Painter)
	}{
		{"FillRect_nil", func(p *Painter) { p.FillRect(0, 0, 20, 20, nil) }},
		{"FillRoundedRect_nilColor", func(p *Painter) { p.FillRoundedRect(0, 0, 20, 20, 4, nilColor) }},
		{"FillCircle_nilGrad", func(p *Painter) { p.FillCircle(10, 10, 5, nilGrad) }},
		{"FillEllipse_nilColor", func(p *Painter) { p.FillEllipse(10, 10, 6, 4, nilColor) }},
		{"FillPath_nilGrad", func(p *Painter) { p.FillPath(rectPath(0, 0, 10, 10), nilGrad) }},
		{"FillPathEvenOdd_nil", func(p *Painter) { p.FillPathEvenOdd(rectPath(0, 0, 10, 10), nil) }},
		{"StrokeRect_nil", func(p *Painter) { p.StrokeRect(0, 0, 20, 20, Stroke{Width: 2}, nil) }},
		{"StrokeRoundedRect_nilColor", func(p *Painter) { p.StrokeRoundedRect(0, 0, 20, 20, 4, Stroke{Width: 2}, nilColor) }},
		{"StrokeCircle_nilGrad", func(p *Painter) { p.StrokeCircle(10, 10, 5, Stroke{Width: 2}, nilGrad) }},
		{"StrokeEllipse_nilColor", func(p *Painter) { p.StrokeEllipse(10, 10, 6, 4, Stroke{Width: 2}, nilColor) }},
		{"StrokeLine_nilGrad", func(p *Painter) { p.StrokeLine(0, 0, 10, 10, Stroke{Width: 2}, nilGrad) }},
		{"StrokePath_nil", func(p *Painter) { p.StrokePath(rectPath(0, 0, 10, 10), Stroke{Width: 2}, nil) }},
		{"FillRect_w0", func(p *Painter) { p.FillRect(0, 0, 0, 10, red) }},
		{"FillRect_hNeg", func(p *Painter) { p.FillRect(0, 0, 10, -1, red) }},
		{"FillRoundedRect_rNaN", func(p *Painter) { p.FillRoundedRect(0, 0, 10, 10, nan, red) }},
		{"FillRoundedRect_rInf", func(p *Painter) { p.FillRoundedRect(0, 0, 10, 10, inf, red) }},
		{"FillCircle_r0", func(p *Painter) { p.FillCircle(10, 10, 0, red) }},
		{"FillCircle_rNeg", func(p *Painter) { p.FillCircle(10, 10, -3, red) }},
		{"FillCircle_rNaN", func(p *Painter) { p.FillCircle(10, 10, nan, red) }},
		{"FillEllipse_rx0", func(p *Painter) { p.FillEllipse(10, 10, 0, 5, red) }},
		{"FillEllipse_ryNeg", func(p *Painter) { p.FillEllipse(10, 10, 5, -2, red) }},
		{"FillEllipse_rxInf", func(p *Painter) { p.FillEllipse(10, 10, inf, 5, red) }},
		{"StrokeRect_w0", func(p *Painter) { p.StrokeRect(0, 0, 0, 10, Stroke{Width: 2}, red) }},
		{"StrokeRect_swNeg", func(p *Painter) { p.StrokeRect(0, 0, 10, 10, Stroke{Width: -1}, red) }},
		{"StrokeRect_swNaN", func(p *Painter) { p.StrokeRect(0, 0, 10, 10, Stroke{Width: nan}, red) }},
		{"StrokeRoundedRect_rNaN", func(p *Painter) { p.StrokeRoundedRect(0, 0, 10, 10, nan, Stroke{Width: 2}, red) }},
		{"StrokeCircle_r0", func(p *Painter) { p.StrokeCircle(10, 10, 0, Stroke{Width: 2}, red) }},
		{"StrokeCircle_rNeg", func(p *Painter) { p.StrokeCircle(10, 10, -2, Stroke{Width: 2}, red) }},
		{"StrokeEllipse_rxNeg", func(p *Painter) { p.StrokeEllipse(10, 10, -1, 5, Stroke{Width: 2}, red) }},
		{"StrokeEllipse_ry0", func(p *Painter) { p.StrokeEllipse(10, 10, 5, 0, Stroke{Width: 2}, red) }},
		{"StrokeEllipse_swNeg", func(p *Painter) { p.StrokeEllipse(10, 10, 5, 5, Stroke{Width: -0.5}, red) }},
		{"StrokeLine_NaN", func(p *Painter) { p.StrokeLine(0, 0, nan, 10, Stroke{Width: 2}, red) }},
		{"FillPath_empty", func(p *Painter) { p.FillPath(NewPath(), red) }},
		{"StrokePath_empty", func(p *Painter) { p.StrokePath(NewPath(), Stroke{Width: 2}, red) }},
	}
	for _, tc := range degenerateCases {
		vDeg := newView(func(*Cx) Element {
			return Canvas(tc.draw).Width(40).Height(40)
		})
		hDeg := NewHeadless(vDeg, HeadlessOptions{Width: 40, Height: 40})
		if errs := hDeg.Errors(); len(errs) != 0 {
			hDeg.Close()
			t.Fatalf("%s: unexpected errors: %v", tc.name, errs)
		}
		scDeg := sceneOf(hDeg)
		ol, rs := outlines(hDeg), rasters(hDeg)
		hDeg.Close()
		if len(scDeg.Quads) != 0 || len(scDeg.Masks) != 0 || len(scDeg.Images) != 0 || len(scDeg.Glyphs) != 0 || ol != 0 || rs != 0 {
			t.Fatalf("%s: emitted quads=%d masks=%d images=%d glyphs=%d outlines=%d rasters=%d",
				tc.name, len(scDeg.Quads), len(scDeg.Masks), len(scDeg.Images), len(scDeg.Glyphs), ol, rs)
		}
	}

	// 2. All five verb families, pointer brushes (*Color, *Gradient), rounded radius <= 0 fallback,
	// ellipse rx == ry fast path vs rx != ry cubic Bézier path, and zero-length line caps.
	vPtr := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.FillRect(2, 2, 12, 8, &red)
			p.FillRoundedRect(20, 2, 12, 8, -3, &blue) // r <= 0 degenerates to sharp rect (Radii == 0)
			p.FillCircle(44, 6, 4, &red)
			p.FillEllipse(60, 6, 4, 4, &blue)  // rx == ry reuses FillCircle Quad fast path
			p.FillEllipse(80, 10, 10, 5, &red) // rx != ry uses 4-cubic Bézier path
			p.FillPath(rectPath(2, 20, 10, 10), &grad)
			p.FillPathEvenOdd(rectPath(16, 20, 10, 10), &grad)

			p.StrokeRect(2, 36, 12, 8, Stroke{Width: 2}, &red)
			p.StrokeRoundedRect(20, 36, 12, 8, -2, Stroke{Width: 2, Join: JoinBevel}, &blue) // rr==0 & JoinBevel -> StrokePath
			p.StrokeCircle(44, 40, 4, Stroke{Width: 2}, &red)
			p.StrokeEllipse(60, 40, 4, 4, Stroke{Width: 2}, &blue) // rx == ry -> StrokeCircle Quad
			p.StrokeEllipse(80, 45, 12, 6, Stroke{Width: 2}, &red) // rx != ry -> StrokePath
			p.StrokeLine(2, 56, 22, 56, Stroke{Width: 2}, &blue)
			p.StrokePath(NewPath().MoveTo(2, 64).LineTo(22, 64), Stroke{Width: 2}, &grad)

			p.ClipRect(0, 70, 50, 20, func() {
				p.DrawText(4, 84, "OK", TextStyle{Size: 12, Color: red})
			})
		}).Width(120).Height(100)
	})
	hPtr := NewHeadless(vPtr, HeadlessOptions{Width: 120, Height: 100})
	defer hPtr.Close()
	if errs := hPtr.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	scPtr := sceneOf(hPtr)
	// Quads expected: FillRect, FillRoundedRect(r=-3), FillCircle, FillEllipse(4,4),
	// StrokeRect, StrokeCircle, StrokeEllipse(4,4), StrokeLine = 8 quads.
	if len(scPtr.Quads) != 8 {
		t.Fatalf("got %d quads, want 8", len(scPtr.Quads))
	}
	if scPtr.Quads[1].Radii != (scene.UniformRadii(0)) {
		t.Errorf("FillRoundedRect(r<=0) Radii = %v, want 0", scPtr.Quads[1].Radii)
	}
	// GradMasks expected: FillPath(grad), FillPathEvenOdd(grad), StrokePath(grad) = 3 gradient masks.
	if len(scPtr.Images) != 0 || len(scPtr.GradMasks) != 3 {
		t.Fatalf("got %d images and %d gradMasks, want 0 and 3", len(scPtr.Images), len(scPtr.GradMasks))
	}
	if len(scPtr.Glyphs) == 0 {
		t.Error("DrawText produced no glyphs")
	}
	// Check FillEllipse(80, 10, 10, 5): on major axis x=88,y=10 covered; beyond minor axis x=80,y=17 empty.
	if a := maskAlphaAt(scPtr.Masks, 88, 10); a != 255 {
		t.Errorf("FillEllipse major axis (88,10) alpha = %d, want 255", a)
	}
	if a := maskAlphaAt(scPtr.Masks, 80, 17); a != 0 {
		t.Errorf("FillEllipse outside minor axis (80,17) alpha = %d, want 0", a)
	}

	// 3. Zero-length StrokeLine obeys ADR-093 cap semantics and never uses Quad fast path.
	vDot := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.StrokeLine(10, 20, 10, 20, Stroke{Width: 8, Cap: CapButt}, red)  // butt: draws nothing
			p.StrokeLine(30, 20, 30, 20, Stroke{Width: 8, Cap: CapRound}, red) // round: disc
			p.Save()
			p.Translate(60, 20)
			p.Rotate(math.Pi / 4)
			p.StrokeLine(0, 0, 0, 0, Stroke{Width: 10, Cap: CapSquare}, blue) // rotated square dot
			p.Restore()
		}).Width(90).Height(40)
	})
	hDot := NewHeadless(vDot, HeadlessOptions{Width: 90, Height: 40})
	defer hDot.Close()
	scDot := sceneOf(hDot)
	if len(scDot.Quads) != 0 {
		t.Fatalf("zero-length StrokeLine emitted %d quads, want 0", len(scDot.Quads))
	}
	if a := maskAlphaAt(scDot.Masks, 10, 20); a != 0 {
		t.Errorf("zero-length CapButt at (10,20) alpha = %d, want 0", a)
	}
	if a := maskAlphaAt(scDot.Masks, 30, 20); a != 255 {
		t.Errorf("zero-length CapRound at (30,20) alpha = %d, want 255", a)
	}
	// Rotated square at (60,20) with half-width 5*sqrt(2) ~= 7.07 along x/y axes: (66,20) covered, (65,25) outside.
	if a := maskAlphaAt(scDot.Masks, 66, 20); a == 0 {
		t.Errorf("rotated zero-length CapSquare tip (66,20) alpha = 0, want > 0")
	}
	if a := maskAlphaAt(scDot.Masks, 65, 25); a != 0 {
		t.Errorf("rotated zero-length CapSquare corner (65,25) alpha = %d, want 0", a)
	}
}

func TestCanvasStrokeQuadFastPathRules(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)

	// 1. All compliant solid strokes go through scene.Quad with 0 pathCache rasters/outlines.
	vFast := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Scale(2, 2)
			// StrokeCircle: normal ring (r=10, w=4 -> outer box 24x24, r=12, bw=4 -> physical 48x48, r=24, bw=8).
			p.StrokeCircle(20, 20, 10, Stroke{Width: 4}, red)
			// StrokeCircle: solid degenerate when w == 2*r (r=5, w=10 -> solid Fill, bw=0).
			p.StrokeCircle(50, 20, 5, Stroke{Width: 10}, blue)
			// StrokeCircle: solid degenerate when w > 2*r (r=4, w=12).
			p.StrokeCircle(80, 20, 4, Stroke{Width: 12}, red)
			// StrokeRect: JoinMiter -> Radii=0, outer expanded by hw.
			p.StrokeRect(10, 40, 20, 10, Stroke{Width: 2, Join: JoinMiter}, red)
			// StrokeRect: JoinRound -> Radii=hw.
			p.StrokeRect(40, 40, 20, 10, Stroke{Width: 4, Join: JoinRound}, blue)
			// StrokeRect: w >= min(rw, rh) -> solid degenerate.
			p.StrokeRect(70, 40, 8, 12, Stroke{Width: 8, Join: JoinMiter}, red)
			// StrokeRoundedRect: rr > 0 even with JoinBevel uses Quad, outer radii rr + hw.
			p.StrokeRoundedRect(10, 65, 20, 14, 4, Stroke{Width: 2, Join: JoinBevel}, blue)
			// StrokeRoundedRect: w >= min(rw, rh) -> solid degenerate.
			p.StrokeRoundedRect(40, 65, 10, 16, 3, Stroke{Width: 10}, red)
			// StrokeRoundedRect: rr == 0 with JoinMiter -> Radii=0.
			p.StrokeRoundedRect(60, 65, 14, 10, 0, Stroke{Width: 0, Join: JoinMiter}, blue) // Width 0 -> 1
			// StrokeEllipse: rx == ry reuses StrokeCircle Quad.
			p.StrokeEllipse(90, 70, 6, 6, Stroke{Width: 2}, red)
			// StrokeLine: axis-aligned solid line.
			p.StrokeLine(10, 90, 50, 90, Stroke{Width: 2, Cap: CapRound}, blue)
			p.Restore()
		}).Width(260).Height(220)
	})
	hFast := NewHeadless(vFast, HeadlessOptions{Width: 260, Height: 220})
	defer hFast.Close()
	scFast := sceneOf(hFast)
	if rasters(hFast) != 0 || outlines(hFast) != 0 {
		t.Fatalf("fast-path strokes rasterized %d masks/images and %d outlines, want 0/0", rasters(hFast), outlines(hFast))
	}
	if len(scFast.Quads) != 11 || len(scFast.Masks) != 0 {
		t.Fatalf("fast-path emitted quads=%d masks=%d, want 11 quads and 0 masks", len(scFast.Quads), len(scFast.Masks))
	}
	// Verify key Quad conversions (under Scale(2, 2)):
	// [0] StrokeCircle(20,20,10, w=4): bounds (16,16,48,48), Radii=24, bw=8, Fill=0.
	q0 := scFast.Quads[0]
	if q0.Bounds != (scene.Rect{X: 16, Y: 16, W: 48, H: 48}) || q0.Radii != scene.UniformRadii(24) || q0.BorderWidth != 8 || q0.Fill != (scene.Color{}) {
		t.Errorf("StrokeCircle quad = %+v", q0)
	}
	// [1] StrokeCircle w == 2*r: degenerate solid, BorderWidth=0, Fill != 0.
	q1 := scFast.Quads[1]
	if q1.BorderWidth != 0 || q1.Fill != toSceneColor(blue, 1) || q1.Radii != scene.UniformRadii(20) {
		t.Errorf("StrokeCircle w==2*r degenerate = %+v", q1)
	}
	// [2] StrokeCircle w > 2*r: degenerate solid.
	if q2 := scFast.Quads[2]; q2.BorderWidth != 0 || q2.Fill != toSceneColor(red, 1) || q2.Radii != scene.UniformRadii(20) {
		t.Errorf("StrokeCircle w>2*r degenerate = %+v", q2)
	}
	// [3] StrokeRect JoinMiter: Radii=0, bw=4.
	if q3 := scFast.Quads[3]; q3.Bounds != (scene.Rect{X: 18, Y: 78, W: 44, H: 24}) || q3.Radii != scene.UniformRadii(0) || q3.BorderWidth != 4 {
		t.Errorf("StrokeRect JoinMiter = %+v", q3)
	}
	// [4] StrokeRect JoinRound: Radii=hw*2=4, bw=8.
	if q4 := scFast.Quads[4]; q4.Radii != scene.UniformRadii(4) || q4.BorderWidth != 8 {
		t.Errorf("StrokeRect JoinRound = %+v", q4)
	}
	// [5] StrokeRect w >= min(rw, rh): solid degenerate.
	if q5 := scFast.Quads[5]; q5.BorderWidth != 0 || q5.Fill != toSceneColor(red, 1) {
		t.Errorf("StrokeRect w>=min degenerate = %+v", q5)
	}
	// [6] StrokeRoundedRect rr=4, w=2, JoinBevel: outer r = (4+1)*2 = 10, bw=4.
	if q6 := scFast.Quads[6]; q6.Radii != scene.UniformRadii(10) || q6.BorderWidth != 4 {
		t.Errorf("StrokeRoundedRect rr>0 = %+v", q6)
	}
	// [7] StrokeRoundedRect w >= min(rw, rh): solid degenerate, outer r = (3+5)*2 = 16.
	if q7 := scFast.Quads[7]; q7.BorderWidth != 0 || q7.Radii != scene.UniformRadii(16) {
		t.Errorf("StrokeRoundedRect w>=min degenerate = %+v", q7)
	}
	// [8] StrokeRoundedRect rr=0, Width=0->1: bw=2.
	if q8 := scFast.Quads[8]; q8.Radii != scene.UniformRadii(0) || q8.BorderWidth != 2 {
		t.Errorf("StrokeRoundedRect rr=0 Width=0 = %+v", q8)
	}

	// 2. All fallback cases must avoid scene.Quad and rasterize via StrokePath.
	vFall := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.StrokeRect(10, 10, 20, 20, Stroke{Width: 4, Join: JoinBevel}, red)
			p.StrokeRoundedRect(40, 10, 20, 20, 0, Stroke{Width: 4, Join: JoinBevel}, red)
			p.StrokeCircle(80, 20, 10, Stroke{Width: 3, Dash: []float32{4, 3}}, blue)
			p.StrokeEllipse(110, 20, 14, 7, Stroke{Width: 2}, red)
			p.StrokeLine(10, 50, 40, 70, Stroke{Width: 2}, blue) // diagonal
			p.Save()
			p.Translate(70, 60)
			p.Rotate(0.4)
			p.StrokeCircle(0, 0, 10, Stroke{Width: 2}, red)
			p.Restore()
			p.Save()
			p.Translate(110, 60)
			p.Scale(1.5, 1)
			p.StrokeRect(-5, -5, 10, 10, Stroke{Width: 2}, blue)
			p.Restore()
		}).Width(160).Height(100)
	})
	hFall := NewHeadless(vFall, HeadlessOptions{Width: 160, Height: 100})
	defer hFall.Close()
	scFall := sceneOf(hFall)
	if len(scFall.Quads) != 0 || len(scFall.Masks) == 0 || rasters(hFall) == 0 {
		t.Fatalf("fallback strokes produced quads=%d masks=%d rasters=%d, want 0 quads and >0 masks/rasters",
			len(scFall.Quads), len(scFall.Masks), rasters(hFall))
	}

	// 3. Physical coordinate overflow guard: extreme finite logical sizes scaled by CTM/window
	// or static ScaleEffect never emit Inf/NaN quads into scene.Scene.
	vOverflow := newView(func(*Cx) Element {
		return Div().Width(100).Height(40).ScaleEffect(2).Child(Canvas(func(p *Painter) {
			p.StrokeRect(0, 0, 20, 20, Stroke{Width: 2e38}, red)
			p.StrokeRoundedRect(0, 0, 20, 20, 4, Stroke{Width: 2e38}, blue)
			p.StrokeCircle(10, 10, 8, Stroke{Width: 2e38}, red)
			p.StrokeLine(0, 10, 20, 10, Stroke{Width: 2e38}, blue)
			p.Save()
			p.Scale(2, 2)
			p.StrokeRect(0, 0, 2e38, 20, Stroke{Width: 4}, red)
			p.StrokeCircle(0, 0, 2e38, Stroke{Width: 4}, blue)
			p.StrokeLine(-2e38, 10, 2e38, 10, Stroke{Width: 4}, red)
			p.FillRect(0, 0, 2e38, 20, red)
			p.Restore()
		}).Width(100).Height(40))
	})
	hOverflow := NewHeadless(vOverflow, HeadlessOptions{Width: 220, Height: 100, Scale: 1})
	defer hOverflow.Close()
	if errs := hOverflow.Errors(); len(errs) != 0 {
		t.Fatalf("overflow test errors: %v", errs)
	}
	scOv := sceneOf(hOverflow)
	for i, q := range scOv.Quads {
		if !allFinite(q.Bounds.X, q.Bounds.Y, q.Bounds.W, q.Bounds.H, q.BorderWidth, q.Radii[0]) {
			t.Fatalf("overflow emitted non-finite quad[%d]: %+v", i, q)
		}
	}
	if len(scOv.Masks) == 0 {
		t.Error("expected huge finite strokes under ScaleEffect(2) to fall back to viewport-clipped path rasterization")
	}

	// 4. Tiny scale (0x1p-122) with huge finite user coords (~0x1p127) avoids float32 origin+size overflow
	// and preserves distinct multi-color gradients via normalized gradient matrices.
	vTiny := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Scale(0x1p-122, 0x1p-122)
			s := float32(0x1p126) // scales to 16 px; origin 0x1p127 + size s*2 would exceed float32 max
			big := float32(0x1p127)
			lin := LinearGradient(s, 0, big+s, 0, Stop(0, RGB(0xff0000)), Stop(1, RGB(0x0000ff)))
			rad := RadialGradient(big, s*1.5, s*1.5, Stop(0, RGB(0xff0000)), Stop(1, RGB(0x00ff00)))
			p.FillRect(big, s, big, s, red)
			p.StrokeRect(big, 0, big, s, Stroke{Width: s * 0.25}, lin)
			p.FillRoundedRect(s, s*2.5, s, s, s*0.25, blue)
			p.StrokeRoundedRect(big, s*2, big, s, s*0.25, Stroke{Width: s * 0.25}, rad)
			p.FillCircle(s*2, s, s*0.5, red)
			p.StrokeCircle(s*2, s*2, s*0.5, Stroke{Width: s * 0.25}, blue)
			p.FillEllipse(s, s*3, s*0.8, s*0.4, red)
			p.StrokeEllipse(big, s*3.5, s*0.8, s*0.4, Stroke{Width: s * 0.25}, lin)
			p.Restore()
		}).Width(120).Height(120)
	})
	hTiny := NewHeadless(vTiny, HeadlessOptions{Width: 120, Height: 120})
	defer hTiny.Close()
	if errs := hTiny.Errors(); len(errs) != 0 {
		t.Fatalf("tiny scale errors: %v", errs)
	}
	scTiny := sceneOf(hTiny)
	if len(scTiny.Masks) == 0 || len(scTiny.Images) < 1 || len(scTiny.GradMasks) < 2 {
		t.Fatalf("tiny scale expected non-empty masks, radial images, and linear gradMasks, got masks=%d images=%d gradMasks=%d", len(scTiny.Masks), len(scTiny.Images), len(scTiny.GradMasks))
	}
	for _, im := range scTiny.Images {
		if !allFinite(im.Bounds.X, im.Bounds.Y, im.Bounds.W, im.Bounds.H) || im.Src == nil {
			t.Fatalf("invalid tiny scale image: %+v", im)
		}
	}
	for _, gm := range scTiny.GradMasks {
		if !allFinite(gm.X, gm.Y, gm.T0, gm.GX, gm.GY, gm.Opacity) || gm.Src == nil {
			t.Fatalf("invalid tiny scale gradMask: %+v", gm)
		}
	}
	// Verify heterogeneous gradients produced distinct RGB colors at full-coverage pixels (A==255)
	// rather than false-passing on anti-aliased edge alpha deltas or collapsing to singular solid.
	rgbDist := func(a, b [3]uint8) int {
		ch := func(x, y uint8) int {
			if x > y {
				return int(x - y)
			}
			return int(y - x)
		}
		return ch(a[0], b[0]) + ch(a[1], b[1]) + ch(a[2], b[2])
	}
	for idx, im := range scTiny.Images {
		var first [3]uint8
		haveFirst, varied := false, false
		b := im.Src.Bounds()
		for y := b.Min.Y; y < b.Max.Y && !varied; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				px := im.Src.RGBAAt(x, y)
				if px.A != 255 {
					continue
				}
				cur := [3]uint8{px.R, px.G, px.B}
				if !haveFirst {
					first, haveFirst = cur, true
				} else if rgbDist(cur, first) >= 20 {
					varied = true
					break
				}
			}
		}
		if !haveFirst || !varied {
			t.Errorf("tiny-scale gradient image[%d] collapsed or lacked full-coverage RGB variation (haveFirst=%v varied=%v)", idx, haveFirst, varied)
		}
	}
	for idx, gm := range scTiny.GradMasks {
		var first [3]uint8
		haveFirst, varied := false, false
		b := gm.Src.Bounds()
		for y := range b.Dy() {
			for x := range b.Dx() {
				r, g, bl, a, ok := shadeGradMaskPixel(gm, x, y)
				if !ok || a != 255 {
					continue
				}
				cur := [3]uint8{r, g, bl}
				if !haveFirst {
					first, haveFirst = cur, true
				} else if rgbDist(cur, first) >= 20 {
					varied = true
					break
				}
			}
			if varied {
				break
			}
		}
		if !haveFirst || !varied {
			t.Errorf("tiny-scale gradient mask[%d] collapsed or lacked full-coverage RGB variation (haveFirst=%v varied=%v)", idx, haveFirst, varied)
		}
	}
}

func TestCanvasGradientStrokeAndCacheKeys(t *testing.T) {
	makeStops := func(n int) []GradientStop {
		out := make([]GradientStop, n)
		for i := range n {
			f := float32(i) / float32(n-1)
			out[i] = Stop(f, RGB(uint32(255*f)<<16|uint32(255*(1-f))))
		}
		return out
	}

	stops9 := makeStops(9)
	stops9Alt := slices.Clone(stops9)
	stops9Alt[8].Color = RGB(0x00ff00)

	linGrad := LinearGradient(0, 0, 40, 40, stops9...)
	linGradAlt := LinearGradient(0, 0, 40, 40, stops9Alt...)
	radGrad := RadialGradient(20, 20, 20, stops9...)

	box := rectPath(4, 4, 32, 32)
	v := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			// Same path: FillPath vs FillPathEvenOdd vs StrokePath vs altered stroke / >8th stop.
			p.FillPath(box, linGrad)
			p.FillPathEvenOdd(box, linGrad)
			p.StrokePath(box, Stroke{Width: 4, Join: JoinMiter}, linGrad)
			p.StrokePath(box, Stroke{Width: 6, Join: JoinMiter}, linGrad)
			p.StrokePath(box, Stroke{Width: 4, Join: JoinRound, Cap: CapRound}, linGrad)
			p.StrokePath(box, Stroke{Width: 4, Dash: []float32{6, 3}}, linGrad)
			p.StrokePath(box, Stroke{Width: 4}, linGradAlt)
			p.StrokePath(box, Stroke{Width: 4}, radGrad)

			// Shape Stroke* methods with Gradient brush + affine/ClipRect.
			p.Save()
			p.Translate(60, 0)
			p.StrokeRect(2, 2, 30, 30, Stroke{Width: 4}, linGrad)
			p.StrokeRoundedRect(40, 2, 30, 30, 6, Stroke{Width: 4}, radGrad)
			p.StrokeCircle(95, 17, 14, Stroke{Width: 4}, linGrad)
			p.StrokeEllipse(135, 17, 18, 10, Stroke{Width: 4}, radGrad)
			p.StrokeLine(2, 42, 150, 42, Stroke{Width: 4}, linGrad)
			p.Restore()

			// Rotated ClipRect + anisotropic Scale on gradient stroke.
			p.Save()
			p.Translate(100, 90)
			p.Rotate(math.Pi / 4)
			p.ClipRect(-20, -20, 40, 40, func() {
				p.Scale(2, 1)
				p.StrokeRect(-15, -15, 30, 30, Stroke{Width: 4}, linGrad)
			})
			p.Restore()
		}).Width(240).Height(150)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 150})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	sc := sceneOf(h)
	if len(sc.Images) != 14 {
		t.Fatalf("got %d gradient images, want 14", len(sc.Images))
	}
	// First 8 images share the exact same path box: all keys must be distinct (no collision).
	seen := map[uint64]int{}
	for i := range 8 {
		k := sc.Images[i].Key
		if prev, dup := seen[k]; dup {
			t.Fatalf("gradient cache key collision between image[%d] and image[%d]: key=%#x", prev, i, k)
		}
		seen[k] = i
	}
	// Rotated clipped gradient stroke must have non-empty pixels inside clip and zero outside rotated diamond.
	last := sc.Images[len(sc.Images)-1]
	if _, _, _, a, ok := imageColorAt([]scene.Image{last}, 100, 90); ok && a != 0 {
		t.Errorf("stroke hollow interior at (100,90) unexpectedly filled with alpha %d", a)
	}
	if _, _, _, _, ok := imageInkBounds(last, 32); !ok {
		t.Error("rotated clipped affine gradient stroke produced no visible pixels")
	}
}

func TestCanvasShapeColorZeroAllocs(t *testing.T) {
	col := RGB(0x3366cc)
	st := Stroke{Width: 4, Join: JoinRound}
	lineSt := Stroke{Width: 2, Cap: CapRound}

	shapes := []struct {
		name string
		draw func(*Painter)
	}{
		{"FillRect", func(p *Painter) { p.FillRect(10, 10, 80, 40, col) }},
		{"FillRoundedRect", func(p *Painter) { p.FillRoundedRect(10, 10, 80, 40, 8, col) }},
		{"FillCircle", func(p *Painter) { p.FillCircle(50, 50, 24, col) }},
		{"StrokeRect", func(p *Painter) { p.StrokeRect(10, 10, 80, 40, st, col) }},
		{"StrokeRoundedRect", func(p *Painter) { p.StrokeRoundedRect(10, 10, 80, 40, 8, st, col) }},
		{"StrokeCircle", func(p *Painter) { p.StrokeCircle(50, 50, 24, st, col) }},
		{"StrokeLine", func(p *Painter) { p.StrokeLine(10, 50, 120, 50, lineSt, col) }},
	}

	var sc scene.Scene
	bnd := builder{scale: 2}
	nd := node{bounds: Rect{Width: 200, Height: 200}, zoom: 1}
	p := Painter{b: &bnd, sc: &sc, n: &nd, opacity: 1, ctm: affine2D{a: 1, d: 1}}
	for _, tc := range shapes {
		sc.Reset(400, 400, scene.Color{A: 1})
		tc.draw(&p) // warm scene buffers
		if len(sc.Quads) == 0 {
			t.Fatalf("%s did not hit scene.Quad fast path", tc.name)
		}
		allocs := testing.AllocsPerRun(100, func() {
			sc.Reset(400, 400, scene.Color{A: 1})
			tc.draw(&p)
		})
		if allocs != 0 {
			t.Errorf("%s allocated %v times/op via Brush, want 0", tc.name, allocs)
		}
	}

	var pos Animated[float32]
	v := newView(func(cx *Cx) Element {
		pos.Loop(cx, Timing{Duration: 10 * time.Second, Easing: Linear}, 30, 170, 30)
		return Canvas(func(p *Painter) {
			p.StrokeCircle(pos.Value(p), 50, 24, st, col)
		}).ID("ring").Width(200).Height(100)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, Scale: 2, ManualClock: true})
	defer h.Close()
	for range 10 {
		h.Advance(33 * time.Millisecond)
	}
	if outlines(h) != 0 || rasters(h) != 0 {
		t.Fatalf("moving StrokeCircle Quad fast path produced outlines=%d rasters=%d, want 0/0", outlines(h), rasters(h))
	}
}

func TestCanvasR2HighAspectPartialRoundAndFlatEllipse(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)

	// 1. High-aspect invertible transform Scale(0x1p20, 0x1p-20) on FillRect(0, 0, 0x1p-14, 0x1p26)
	// maps to 64x64 and preserves heterogeneous linear & radial shading.
	for _, tc := range []struct {
		name string
		br   Brush
	}{
		{"linear", LinearGradient(0, 0, 0, 0x1p26, Stop(0, red), Stop(1, blue))},
		{"radial", RadialGradient(0, 0, 0x1p26, Stop(0, red), Stop(1, blue))},
	} {
		t.Run("high_aspect_"+tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.Save()
					p.Scale(0x1p20, 0x1p-20)
					p.FillRect(0, 0, 0x1p-14, 0x1p26, tc.br)
					p.Restore()
				}).Width(64).Height(64)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 64, Height: 64})
			defer h.Close()
			sc := sceneOf(h)
			rTop, bTop, aTop, okTop := rasterColorAt(sc, 32, 8)
			rBot, bBot, aBot, okBot := rasterColorAt(sc, 32, 56)
			if !okTop || !okBot || aTop != 255 || aBot != 255 || rTop <= 150 || bTop >= 100 || bBot <= 150 || rBot >= 100 {
				t.Fatalf("%s high-aspect gradient failed: (32,8)=(%d,*,%d,%d ok=%v) (32,56)=(%d,*,%d,%d ok=%v)",
					tc.name, rTop, bTop, aTop, okTop, rBot, bBot, aBot, okBot)
			}
		})
	}

	// 2. Partial ULP corner folding: far-right corners collapse at w=0x1p28 while visible left r=8 corners stay rounded.
	vRound := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.FillRoundedRect(20, 20, 0x1p28, 40, 8, LinearGradient(20, 20, 80, 60, Stop(0, red), Stop(1, blue)))
		}).Width(80).Height(80)
	})
	hRound := NewHeadless(vRound, HeadlessOptions{Width: 80, Height: 80})
	defer hRound.Close()
	scRound := sceneOf(hRound)
	if _, _, _, aCorner, ok := imageColorAt(scRound.Images, 20, 20); ok && aCorner != 0 {
		t.Errorf("visible top-left rounded corner (20,20) should stay transparent, got alpha=%d", aCorner)
	}
	if _, _, _, aIn, ok := imageColorAt(scRound.Images, 40, 40); !ok || aIn != 255 {
		t.Errorf("rounded rect interior (40,40) should be opaque, got ok=%v alpha=%d", ok, aIn)
	}

	// 3. Flat ellipse strokes use JoinRound to avoid miter spikes past r + w/2 (40+24+16 = 80).
	flatCases := []struct {
		name  string
		rx    float32
		ry    float32
		join  LineJoin
		brush Brush
		swap  bool
	}{
		{"miter", 24, 0x1p-7, JoinMiter, blue, false},
		{"bevel", 24, 0x1p-7, JoinBevel, blue, false},
		{"grad", 24, 0x1p-7, JoinMiter, LinearGradient(0, 0, 100, 80, Stop(0, red), Stop(1, blue)), false},
		{"swapped", 0x1p-7, 24, JoinMiter, blue, true},
	}
	for _, tc := range flatCases {
		t.Run("flat_ellipse_"+tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.StrokeEllipse(40, 40, tc.rx, tc.ry, Stroke{Width: 32, Join: tc.join}, tc.brush)
				}).Width(120).Height(120)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120})
			defer h.Close()
			sc := sceneOf(h)
			if len(sc.Masks) == 0 && len(sc.GradMasks) == 0 && len(sc.Images) == 0 {
				t.Fatal("flat ellipse emitted no rasterized primitives")
			}
			for _, m := range sc.Masks {
				b := m.Src.Rect
				for y := range b.Dy() {
					for x := range b.Dx() {
						if m.Src.AlphaAt(b.Min.X+x, b.Min.Y+y).A == 0 {
							continue
						}
						px, py := int(m.X)+x, int(m.Y)+y
						if tc.swap && py > 81 {
							t.Errorf("swapped ellipse mask ink at y=%d > 81", py)
						} else if !tc.swap && px > 81 {
							t.Errorf("ellipse mask ink at x=%d > 81", px)
						}
					}
				}
			}
			for _, im := range sc.Images {
				_, _, maxX, maxY, ok := imageInkBounds(im, 0)
				if !ok {
					continue
				}
				if tc.swap && maxY > 81 {
					t.Errorf("swapped ellipse gradient ink maxY=%d > 81", maxY)
				} else if !tc.swap && maxX > 81 {
					t.Errorf("ellipse gradient ink maxX=%d > 81", maxX)
				}
			}
			farX, farY := 90, 40
			if tc.swap {
				farX, farY = 40, 90
			}
			if a := maskAlphaAt(sc.Masks, farX, farY); a != 0 {
				t.Errorf("far point (%d,%d) mask alpha = %d, want 0", farX, farY, a)
			}
			if _, _, _, a, ok := imageColorAt(sc.Images, farX, farY); ok && a != 0 {
				t.Errorf("far point (%d,%d) image alpha = %d, want 0", farX, farY, a)
			}
		})
	}
}

func TestCanvasR3BlockingAndEdgeCases(t *testing.T) {
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	sameBlueGrad := LinearGradient(0, 0, 80, 80, Stop(0, blue), Stop(1, blue))

	// 1. Blocking #1: Anisotropically scaled tiny-user-radius circle/ellipse with thin stroke
	// (w < 2*maxR) must NOT collapse into solid fill; center hole stays transparent and ring paints.
	for _, tc := range []struct {
		name string
		draw func(*Painter)
		grad bool
	}{
		{"circle_color", func(p *Painter) { p.StrokeCircle(0, 0, 0x1p-21, Stroke{Width: 0x1p-23}, blue) }, false},
		{"circle_grad", func(p *Painter) { p.StrokeCircle(0, 0, 0x1p-21, Stroke{Width: 0x1p-23}, sameBlueGrad) }, true},
		{"ellipse_equal_color", func(p *Painter) { p.StrokeEllipse(0, 0, 0x1p-21, 0x1p-21, Stroke{Width: 0x1p-23}, blue) }, false},
	} {
		t.Run("aniso_ring_"+tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(0x1p25, 0x1p24)
					tc.draw(p)
					p.Restore()
				}).Width(80).Height(80)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer h.Close()
			sc := sceneOf(h)
			if tc.grad {
				// sameBlueGrad collapses to the solid Masks path.
				if aCenter := maskAlphaAt(sc.Masks, 40, 40); aCenter != 0 {
					t.Errorf("aniso ring center (40,40) unexpectedly filled alpha=%d", aCenter)
				}
				if aRing := maskAlphaAt(sc.Masks, 56, 40); aRing == 0 {
					t.Errorf("aniso ring edge (56,40) missing ink: alpha=%d", aRing)
				}
			} else {
				if a := maskAlphaAt(sc.Masks, 40, 40); a != 0 {
					t.Errorf("aniso ring center (40,40) unexpectedly filled mask alpha=%d", a)
				}
				if a := maskAlphaAt(sc.Masks, 56, 40); a == 0 {
					t.Error("aniso ring edge (56,40) missing mask coverage")
				}
			}
		})
	}

	// 2. Blocking #4: Collapsed closed unequal-radii oval (rx=2^-34, ry=2^-35, w=32) draws solid r=16 disc on all caps.
	for _, capTC := range []struct {
		name string
		cap  LineCap
	}{
		{"butt", CapButt},
		{"round", CapRound},
		{"square", CapSquare},
	} {
		for _, grad := range []bool{false, true} {
			name := "collapsed_oval_" + capTC.name
			if grad {
				name += "_grad"
			}
			t.Run(name, func(t *testing.T) {
				v := newView(func(*Cx) Element {
					return Canvas(func(p *Painter) {
						var br Brush = blue
						if grad {
							br = sameBlueGrad
						}
						p.StrokeEllipse(40, 40, 0x1p-34, 0x1p-35, Stroke{Width: 32, Cap: capTC.cap}, br)
					}).Width(80).Height(80)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
				defer h.Close()
				sc := sceneOf(h)
				if grad {
					if a := maskAlphaAt(sc.Masks, 40, 40); a != 255 {
						t.Errorf("center (40,40) a=%d, want 255", a)
					}
					if a := maskAlphaAt(sc.Masks, 55, 40); a == 0 {
						t.Errorf("disc edge (55,40) a=%d, want >0", a)
					}
					if a := maskAlphaAt(sc.Masks, 52, 52); a != 0 {
						t.Errorf("corner outside r=16 disc (52,52) alpha=%d, want 0 (not square cap)", a)
					}
				} else {
					if a := maskAlphaAt(sc.Masks, 40, 40); a != 255 {
						t.Errorf("center mask alpha=%d, want 255", a)
					}
					if a := maskAlphaAt(sc.Masks, 55, 40); a == 0 {
						t.Error("disc edge (55,40) mask alpha=0, want >0")
					}
					if a := maskAlphaAt(sc.Masks, 52, 52); a != 0 {
						t.Errorf("corner outside r=16 disc (52,52) mask alpha=%d, want 0", a)
					}
				}
			})
		}
	}

	// 3. Blocking #2: Rotated + extreme-aspect composite linear gradient preserves user-space direction.
	vGrad := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.Save()
			p.Scale(3, 0x1p32)
			p.Rotate(0x1p-30)
			p.Scale(0x1p14, 0x1p-46)
			g := LinearGradient(0, 0, 0x1p-10, 0, Stop(0, red), Stop(1, blue))
			p.FillRect(0, 0, 0x1p-10, 0x1p20, g)
			p.Restore()
		}).Width(128).Height(128)
	})
	hGrad := NewHeadless(vGrad, HeadlessOptions{Width: 128, Height: 128, Scale: 1})
	defer hGrad.Close()
	scGrad := sceneOf(hGrad)
	rMid, gMid, bMid, aMid, okMid := gradMaskColorAt(scGrad.GradMasks, 24, 64)
	if !okMid || aMid != 255 || gMid != 0 || rMid < 100 || rMid > 155 || bMid < 100 || bMid > 155 {
		t.Fatalf("composite linear gradient (24,64) = (%d,%d,%d,%d ok=%v), want ~0.51 red/blue mix", rMid, gMid, bMid, aMid, okMid)
	}
	rLeft, _, bLeft, aLeft, okLeft := gradMaskColorAt(scGrad.GradMasks, 8, 64)
	rRight, _, bRight, aRight, okRight := gradMaskColorAt(scGrad.GradMasks, 40, 64)
	if !okLeft || !okRight || aLeft != 255 || aRight != 255 || !(rLeft > bLeft && bRight > rRight) {
		t.Fatalf("composite gradient directional check failed: left=(%d,*,%d) right=(%d,*,%d)", rLeft, bLeft, rRight, bRight)
	}

	// 4. Blocking #3: Wide offscreen-origin strokes (-2^28, 20, 2^28, 40) exceed float32 quad tolerance (>0.5px)
	// and fall back to float64 path so visible right border at (2, 40) renders accurately; normal coords stay Quad.
	for _, tc := range []struct {
		name string
		draw func(*Painter)
	}{
		{"StrokeRoundedRect", func(p *Painter) { p.StrokeRoundedRect(-0x1p28, 20, 0x1p28, 40, 8, Stroke{Width: 8}, blue) }},
		{"StrokeRect", func(p *Painter) { p.StrokeRect(-0x1p28, 20, 0x1p28, 40, Stroke{Width: 8}, blue) }},
	} {
		t.Run("quad_precision_fallback_"+tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(tc.draw).Width(80).Height(80)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer h.Close()
			sc := sceneOf(h)
			if rasters(h) == 0 || len(sc.Masks) == 0 || len(sc.Quads) > 0 {
				t.Fatalf("%s expected float64 path fallback (no foreground quad), got rasters=%d masks=%d quads=%d",
					tc.name, rasters(h), len(sc.Masks), len(sc.Quads))
			}
			if a := maskAlphaAt(sc.Masks, 2, 40); a != 255 {
				t.Errorf("%s visible right stroke at (2,40) alpha=%d, want 255", tc.name, a)
			}
		})
	}

	vNormal := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.StrokeRoundedRect(10, 20, 40, 30, 8, Stroke{Width: 4}, blue)
		}).Width(80).Height(80)
	})
	hNormal := NewHeadless(vNormal, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
	defer hNormal.Close()
	if scN := sceneOf(hNormal); rasters(hNormal) != 0 || len(scN.Masks) != 0 || len(scN.Quads) == 0 {
		t.Fatalf("normal coordinates unexpectedly bypassed Quad fast path: rasters=%d masks=%d quads=%d",
			rasters(hNormal), len(scN.Masks), len(scN.Quads))
	}
}

func TestCanvasR4UnifiedConvergenceCases(t *testing.T) {
	blue := RGB(0x0033cc)
	sameBlueGrad := LinearGradient(0, 0, 80, 80, Stop(0, blue), Stop(1, blue))

	// 1. P1-R3-01: Power-of-two StrokeInUserSpace rescaling supports 2^38 / 2^-20 anisotropic scales & dashes.
	for _, tc := range []struct {
		name string
		sx   float32
		sy   float32
		r    float32
		w    float32
		grad bool
		oval bool
	}{
		{"high_zoom_circle_color", 0x1p38, 0x1p37, 0x1p-34, 0x1p-36, false, false},
		{"high_zoom_circle_grad", 0x1p38, 0x1p37, 0x1p-34, 0x1p-36, true, false},
		{"high_zoom_ellipse_eq", 0x1p38, 0x1p37, 0x1p-34, 0x1p-36, false, true},
		{"low_zoom_circle_color", 0x1p-20, 0x1p-21, 0x1p24, 0x1p22, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(tc.sx, tc.sy)
					var br Brush = blue
					if tc.grad {
						br = sameBlueGrad
					}
					if tc.oval {
						p.StrokeEllipse(0, 0, tc.r, tc.r, Stroke{Width: tc.w}, br)
					} else {
						p.StrokeCircle(0, 0, tc.r, Stroke{Width: tc.w}, br)
					}
					p.Restore()
				}).Width(80).Height(80)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer h.Close()
			sc := sceneOf(h)
			if tc.grad {
				// sameBlueGrad collapses to the solid Masks path.
				if aC := maskAlphaAt(sc.Masks, 40, 40); aC != 0 {
					t.Errorf("center (40,40) filled alpha=%d, want 0", aC)
				}
				if aR := maskAlphaAt(sc.Masks, 24, 40); aR == 0 {
					t.Errorf("ring (24,40) missing ink: alpha=%d", aR)
				}
			} else {
				if a := maskAlphaAt(sc.Masks, 40, 40); a != 0 {
					t.Errorf("center (40,40) mask alpha=%d, want 0", a)
				}
				if a := maskAlphaAt(sc.Masks, 24, 40); a == 0 {
					t.Error("ring (24,40) missing mask coverage")
				}
			}
		})
	}

	// 2. P1-R3-02: Physical diameter > 1e-6 anisotropic unequal oval (w >= 2*maxR) paints exact ellipse, not disc.
	for _, grad := range []bool{false, true} {
		name := "aniso_unequal_oval_color"
		if grad {
			name = "aniso_unequal_oval_grad"
		}
		t.Run(name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(0x1p25, 0x1p24)
					var br Brush = blue
					if grad {
						br = sameBlueGrad
					}
					p.StrokeEllipse(0, 0, 0x1p-21, 0x1p-23, Stroke{Width: 0x1p-20}, br)
					p.Restore()
				}).Width(80).Height(80)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer h.Close()
			sc := sceneOf(h)
			if grad {
				if a := maskAlphaAt(sc.Masks, 40, 49); a == 0 {
					t.Errorf("oval bottom edge (40,49) missing: a=%d", a)
				}
				if a := maskAlphaAt(sc.Masks, 40, 53); a != 0 {
					t.Errorf("outside oval Y=50 at (40,53) filled alpha=%d, want 0", a)
				}
			} else {
				if a := maskAlphaAt(sc.Masks, 40, 49); a == 0 {
					t.Error("oval bottom edge (40,49) mask alpha=0")
				}
				if a := maskAlphaAt(sc.Masks, 40, 53); a != 0 {
					t.Errorf("outside oval Y=50 at (40,53) mask alpha=%d, want 0", a)
				}
			}
		})
	}

	// 3. P1-R3-03: Huge quads exceeding maxSafeQuadCoord (1<<20) fall back to float64 path with exact left edges.
	for _, tc := range []struct {
		name string
		x    float32
		w    float32
		r    float32
		inX  int
		outX int
	}{
		{"rect_34_2p28m16", 34, 0x1p28 - 16, 0, 34, 24},
		{"rect_56_2p28m64", 56, 0x1p28 - 64, 0, 56, 46},
		{"rrect_34_2p28m16", 34, 0x1p28 - 16, 8, 34, 24},
		{"rrect_56_2p28m64", 56, 0x1p28 - 64, 8, 56, 46},
	} {
		t.Run("max_safe_quad_"+tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					if tc.r == 0 {
						p.StrokeRect(tc.x, 20, tc.w, 40, Stroke{Width: 16}, blue)
					} else {
						p.StrokeRoundedRect(tc.x, 20, tc.w, 40, tc.r, Stroke{Width: 16}, blue)
					}
				}).Width(80).Height(80)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer h.Close()
			sc := sceneOf(h)
			if rasters(h) == 0 || len(sc.Masks) == 0 || len(sc.Quads) > 0 {
				t.Fatalf("%s expected path fallback, got rasters=%d masks=%d quads=%d", tc.name, rasters(h), len(sc.Masks), len(sc.Quads))
			}
			if a := maskAlphaAt(sc.Masks, tc.inX, 40); a != 255 {
				t.Errorf("%s left border (%d,40) alpha=%d, want 255", tc.name, tc.inX, a)
			}
			if a := maskAlphaAt(sc.Masks, tc.outX, 40); a != 0 {
				t.Errorf("%s outside left (%d,40) alpha=%d, want 0", tc.name, tc.outX, a)
			}
		})
	}
}

func TestCanvasR5FinalConvergenceHeadless(t *testing.T) {
	blue, red := RGB(0x0033cc), RGB(0xff0000)
	gradRB := LinearGradient(0, 0, 80, 0, Stop(0, red), Stop(1, blue))

	// T01: Scale(512, 1024) tiny ellipse keeps full stroke (solid & R->B gradient) instead of disappearing.
	for _, useGrad := range []bool{false, true} {
		name := "T01_color"
		if useGrad {
			name = "T01_grad"
		}
		t.Run(name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.Save()
					p.Translate(40, 40)
					p.Scale(512, 1024)
					var br Brush = blue
					if useGrad {
						br = gradRB
					}
					p.StrokeEllipse(0, 0, 0x1p-32, 0x1p-30, Stroke{Width: 0x1p-5}, br)
					p.Restore()
				}).Width(80).Height(80)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer h.Close()
			sc := sceneOf(h)
			if useGrad {
				if _, _, _, aC, ok := gradMaskColorAt(sc.GradMasks, 40, 40); !ok || aC != 255 {
					t.Errorf("T01 grad center (40,40) ok=%v a=%d, want 255", ok, aC)
				}
			} else {
				if a := maskAlphaAt(sc.Masks, 40, 40); a != 255 {
					t.Errorf("T01 center (40,40) alpha=%d, want 255", a)
				}
				if a := maskAlphaAt(sc.Masks, 40, 52); a != 255 {
					t.Errorf("T01 vertical tip (40,52) alpha=%d, want 255", a)
				}
				if a := maskAlphaAt(sc.Masks, 55, 40); a != 0 {
					t.Errorf("T01 far (55,40) alpha=%d, want 0", a)
				}
			}
		})
	}

	// T02 & T03: Flat ellipse (Scale(2,1)) & diagonal CapSquare under shrink (Scale(2^-20,2^-21)).
	t.Run("T02_T03", func(t *testing.T) {
		v2 := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.Save()
				p.Translate(40, 40)
				p.Scale(2, 1)
				p.StrokeEllipse(0, 0, 0x1p-21, 0x1p-51, Stroke{Width: 16}, blue)
				p.Restore()
			}).Width(80).Height(80)
		})
		h2 := NewHeadless(v2, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
		defer h2.Close()
		if a := maskAlphaAt(sceneOf(h2).Masks, 40, 40); a != 255 {
			t.Errorf("T02 flat ellipse center alpha=%d, want 255", a)
		}

		v3 := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.Save()
				p.Translate(40, 40)
				p.Scale(0x1p-20, 0x1p-21)
				p.StrokeLine(0, 0, 0x1p-12, 0x1p-12, Stroke{Width: 0x1p25, Cap: CapSquare}, blue)
				p.Restore()
			}).Width(80).Height(80)
		})
		h3 := NewHeadless(v3, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
		defer h3.Close()
		if a58, a60 := maskAlphaAt(sceneOf(h3).Masks, 58, 40), maskAlphaAt(sceneOf(h3).Masks, 60, 40); a58 != 255 || a60 < 200 {
			t.Errorf("T03 diagonal CapSquare (58,40)=%d (60,40)=%d, want 255 and >=200", a58, a60)
		}
	})

	// T09 & T10: Canceling huge offset x=2^60 with Translate(-2^60, 0) & ScaleEffect(2).
	for _, scaleEff := range []float32{1, 2} {
		for _, tc := range []struct {
			name      string
			origX     float32
			wantRight float32
			inPt      [2]int
			outPt     [2]int
			draw      func(*Painter, Brush)
		}{
			{"StrokeRect", 0.5, 48, [2]int{40, 40}, [2]int{60, 40}, func(p *Painter, br Brush) { p.StrokeRect(0x1p60, 20, 40, 40, Stroke{Width: 16}, br) }},
			{"StrokeRoundedRect", 0.5, 48, [2]int{40, 40}, [2]int{60, 40}, func(p *Painter, br Brush) {
				p.StrokeRoundedRect(0x1p60, 20, 40, 40, 8, Stroke{Width: 16}, br)
			}},
			{"StrokeCircle", 0.5, 28, [2]int{8, 40}, [2]int{24, 40}, func(p *Painter, br Brush) { p.StrokeCircle(0x1p60, 40, 20, Stroke{Width: 16}, br) }},
			{"StrokeLineV", 0, 8, [2]int{8, 60}, [2]int{20, 60}, func(p *Painter, br Brush) { p.StrokeLine(0x1p60, 20, 0x1p60, 60, Stroke{Width: 16}, br) }},
		} {
			for _, slow := range []bool{false, true} {
				label := fmt.Sprintf("T09_T10_scaleEff=%.0f_%s_slow=%v", scaleEff, tc.name, slow)
				t.Run(label, func(t *testing.T) {
					v := newView(func(*Cx) Element {
						cv := Canvas(func(p *Painter) {
							p.Save()
							p.Translate(-0x1p60, 0)
							var br Brush = blue
							if slow {
								br = gradRB
							}
							tc.draw(p, br)
							p.Restore()
						}).Width(80).Height(80)
						if scaleEff != 1 {
							return Div().Width(80).Height(80).ScaleEffect(scaleEff).EffectOrigin(tc.origX, tc.origX).Child(cv)
						}
						return cv
					})
					h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
					defer h.Close()
					sc := sceneOf(h)
					if !slow && len(sc.Quads) != 1 {
						t.Fatalf("%s expected 1 Quad, got %d", label, len(sc.Quads))
					}
					if scaleEff == 1 {
						if !slow {
							if q := sc.Quads[0].Bounds; math.Abs(float64(q.X+q.W)-float64(tc.wantRight)) > 0.5 {
								t.Fatalf("%s quad right edge = %v, want ~%v", label, q.X+q.W, tc.wantRight)
							}
						} else if _, _, _, aOut, ok := gradMaskColorAt(sc.GradMasks, int(tc.wantRight+4), 40); ok && aOut != 0 {
							t.Fatalf("%s slow (%v,40) alpha=%d, want 0", label, tc.wantRight+4, aOut)
						}
					} else {
						wantScaledRight := float64(tc.wantRight) * 2
						if tc.origX == 0.5 {
							wantScaledRight = 40 + 2*(float64(tc.wantRight)-40)
						}
						if !slow {
							if q := sc.Quads[0].Bounds; math.Abs(float64(q.X+q.W)-wantScaledRight) > 0.5 {
								t.Fatalf("%s ScaleEffect(2) quad right edge = %v, want ~%v", label, q.X+q.W, wantScaledRight)
							}
						} else if _, _, _, aIn, ok := gradMaskColorAt(sc.GradMasks, tc.inPt[0], tc.inPt[1]); !ok || aIn == 0 {
							t.Fatalf("%s ScaleEffect(2) slow %v ok=%v a=%d, want >0", label, tc.inPt, ok, aIn)
						} else if _, _, _, aOut, okO := gradMaskColorAt(sc.GradMasks, tc.outPt[0], tc.outPt[1]); okO && aOut != 0 {
							t.Fatalf("%s ScaleEffect(2) slow %v a=%d, want 0", label, tc.outPt, aOut)
						}
					}
				})
			}
		}
	}

	// T12 & T13: Fragment-ULP wide StrokeRect fallback (no 4px band) and oversized FillCircle rejection.
	t.Run("T12_wide_rect_no_band", func(t *testing.T) {
		for _, x0 := range []float32{-16777230, -30} {
			v := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.StrokeRect(x0, x0, 33554460, 33554460, Stroke{Width: 33554400}, blue)
				}).Width(80).Height(80)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			sc := sceneOf(h)
			if len(sc.Quads) != 0 || rasters(h) == 0 {
				h.Close()
				t.Fatalf("T12 x0=%v must fall back to float64 path: quads=%d rasters=%d", x0, len(sc.Quads), rasters(h))
			}
			if x0 == -16777230 {
				if a29, a30 := maskAlphaAt(sc.Masks, 29, 10), maskAlphaAt(sc.Masks, 30, 10); a29 != 0 || a30 != 255 {
					h.Close()
					t.Fatalf("T12 inner edge alpha at x=29:%d x=30:%d, want 0 and 255", a29, a30)
				}
			}
			h.Close()
		}
	})
	t.Run("T13_oversized_circle_rejected", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.FillCircle(-33554390, 0, 33554430, blue)
			}).Width(80).Height(80)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
		defer h.Close()
		sc := sceneOf(h)
		if len(sc.Quads) != 0 || rasters(h) == 0 {
			t.Fatalf("T13 FillCircle(-33554390, 0, 33554430) must reject Quad, got quads=%d rasters=%d", len(sc.Quads), rasters(h))
		}
	})

	// T14: True large circle (-6360, 2^21+30, 2^21) FillCircle & StrokeCircle enter analytic Quad path at scale 1 & 2.
	for _, scale := range []float32{1, 2} {
		for _, stroked := range []bool{false, true} {
			name := fmt.Sprintf("T14_scale=%.0f_stroke=%v", scale, stroked)
			t.Run(name, func(t *testing.T) {
				v := newView(func(*Cx) Element {
					return Canvas(func(p *Painter) {
						if stroked {
							p.StrokeCircle(-6360, 0x1p21+30, 0x1p21, Stroke{Width: 4}, blue)
						} else {
							p.FillCircle(-6360, 0x1p21+30, 0x1p21, blue)
						}
					}).Width(80).Height(80)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: scale})
				defer h.Close()
				sc := sceneOf(h)
				if len(sc.Quads) != 1 || rasters(h) != 0 {
					t.Fatalf("%s expected 1 analytic circle Quad (0 rasters), got quads=%d rasters=%d", name, len(sc.Quads), rasters(h))
				}
				q := sc.Quads[0]
				if q.Bounds.W != q.Bounds.H || q.Radii[0] != q.Bounds.W*0.5 {
					t.Fatalf("%s non-circular quad emitted: bounds=%+v radii=%v", name, q.Bounds, q.Radii)
				}
			})
		}
	}

	// T15: ScaleEffect(2^19) half-pixel & sub-half-pixel clip-boundary rounding must fall back and preserve column 79.
	for _, num := range []float64{39.5, 39.75} {
		t.Run(fmt.Sprintf("T15_dx=%.2f", num), func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Div().Width(80).Height(80).ScaleEffect(0x1p19).EffectOrigin(0.5, 0.5).Child(Canvas(func(p *Painter) {
					p.Translate(40, 40)
					p.FillRect(float32(num/0x1p19), -float32(20/0x1p19), float32(2/0x1p19), float32(40/0x1p19), blue)
				}).Width(80).Height(80))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer h.Close()
			sc := sceneOf(h)
			if len(sc.Quads) != 0 || rasters(h) == 0 {
				t.Fatalf("T15 dx=%.2f expected path fallback (0 quads), got quads=%d rasters=%d", num, len(sc.Quads), rasters(h))
			}
			if a := maskAlphaAt(sc.Masks, 79, 40); a == 0 {
				t.Errorf("T15 dx=%.2f lost column 79 coverage (alpha=0)", num)
			}
		})
	}

	// T16: Single-edge thin (2^-34 x 32) and dual-tiny (2^-34 x 2^-34) rects keep ends consistent across Join/Cap/Brush.
	for _, join := range []LineJoin{JoinMiter, JoinRound, JoinBevel} {
		t.Run(fmt.Sprintf("T16_thin_join=%d", join), func(t *testing.T) {
			vC := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.StrokeRect(40, 24, 0x1p-34, 32, Stroke{Width: 16, Join: join}, blue)
				}).Width(80).Height(80)
			})
			vG := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					p.StrokeRect(40, 24, 0x1p-34, 32, Stroke{Width: 16, Join: join}, gradRB)
				}).Width(80).Height(80)
			})
			hC := NewHeadless(vC, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer hC.Close()
			hG := NewHeadless(vG, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
			defer hG.Close()
			_, _, _, aG, okG := gradMaskColorAt(sceneOf(hG).GradMasks, 40, 20)
			if join == JoinMiter || join == JoinRound {
				if !okG || aG != 255 {
					t.Errorf("T16 grad end (40,20) ok=%v a=%d, want 255", okG, aG)
				}
			} else if _, _, _, aC, _ := gradMaskColorAt(sceneOf(hG).GradMasks, 40, 24); aC != 255 || maskAlphaAt(sceneOf(hC).Masks, 40, 24) != 255 {
				t.Errorf("T16 JoinBevel center missing coverage")
			}
		})
	}

	// T17 & T18: True zero-length open line caps + integer-pixel tile reuse + >8 stop gradient stroke key uniqueness.
	t.Run("T17_T18_caps_cache", func(t *testing.T) {
		vButt := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) { p.StrokeLine(40, 40, 40, 40, Stroke{Width: 16, Cap: CapButt}, blue) }).Width(80).Height(80)
		})
		hButt := NewHeadless(vButt, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
		defer hButt.Close()
		if len(sceneOf(hButt).Masks) != 0 || len(sceneOf(hButt).Quads) != 0 {
			t.Errorf("T17 CapButt zero-length should draw nothing")
		}

		vRound := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) { p.StrokeLine(40, 40, 40, 40, Stroke{Width: 16, Cap: CapRound}, blue) }).Width(80).Height(80)
		})
		hRound := NewHeadless(vRound, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
		defer hRound.Close()
		if maskAlphaAt(sceneOf(hRound).Masks, 40, 40) != 255 || maskAlphaAt(sceneOf(hRound).Masks, 31, 40) != 0 {
			t.Errorf("T17 CapRound zero-length disc geometry mismatch")
		}

		// T18: Integer-pixel translation reuses cached raster tiles (rasters stays constant across shifted frames).
		var off float32
		vTile := newView(func(cx *Cx) Element {
			return Canvas(func(p *Painter) {
				p.StrokeEllipse(20+off, 20, 12, 8, Stroke{Width: 4}, blue)
			}).ID("tile").Width(100).Height(60).
				OnPointerMove(func(*Cx, PointerEvent) { off = 15 })
		})
		hTile := NewHeadless(vTile, HeadlessOptions{Width: 100, Height: 60, Scale: 1})
		defer hTile.Close()
		r0 := rasters(hTile)
		hTile.HoverAt(5, 5)
		if r1 := rasters(hTile); r0 == 0 || r1 != r0 || off != 15 {
			t.Errorf("T18 integer-pixel shift re-rasterized tiles: before=%d after=%d off=%v", r0, r1, off)
		}
	})
}
