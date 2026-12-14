package ui

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// zoomContent is content with every kind of painting a ContentTransform
// maps: boxes, borders, radii, shadows, text, icons and canvas paths.
func zoomContent() []Element {
	return []Element{
		Div().ID("box").Width(80).Height(30).Shrink(0).Background(RGB(0x336699)).Radius(6).
			Border(1, RGB(0x112233)).Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 6, Color: RGBA(0x000000, 0.3)}).
			Child(Text("Hello")),
		Div().Width(120).Shrink(0).Child(Text("label text").ID("label")),
		Icon(IconCheck),
		Canvas(func(p *Painter) {
			w, h := p.Size()
			p.FillRect(1, 2, w/2, h/2, RGB(0x884422))
			p.StrokePath(NewPath().MoveTo(0, 0).LineTo(w, h).CubicTo(w, 0, 0, h, 3, 4), Stroke{Width: 1.5}, RGB(0x224488))
		}).Width(60).Height(40).Shrink(0),
	}
}

func TestContentTransformWholePixelOffsetDrawsAsPlain(t *testing.T) {
	for _, scale := range []float32{1, 1.5, 2} {
		draw := func(transformed bool) scene.Scene {
			v := newView(func(cx *Cx) Element {
				vp := Div().ID("vp").Column().AlignItems(Start).Width(300).Height(200).OverflowHidden()
				if transformed {
					vp.ContentTransform(Transform{Scale: 1, X: 10, Y: 20})
				} else {
					vp.PaddingLeft(10).PaddingTop(20)
				}
				return Div().SizeFull().Child(vp.Child(zoomContent()...))
			})
			h := headless(t, v)
			h.Resize(400, 300, scale)
			noErrors(t, h)
			var sc scene.Scene
			h.do(func() { sc = *h.w.presented.scene })
			return sc
		}
		plain, transformed := draw(false), draw(true)
		if len(plain.Glyphs) == 0 || len(plain.Quads) == 0 {
			t.Fatalf("scale %g: content drew %d glyphs, %d quads", scale, len(plain.Glyphs), len(plain.Quads))
		}
		if !reflect.DeepEqual(plain, transformed) {
			t.Errorf("scale %g: Scale 1 at a whole-pixel offset draws differently from padding", scale)
		}
	}
}

// zoomProbe is a ContentTransform viewport with one element in its
// content, laid out at (0, 4) with size 20×10:
//
//	root
//	└─ vp (300×200 at 0,0; transform)
//	   ├─ spacer (4 high)
//	   └─ item (20×10)
type zoomProbe struct {
	transform Transform
	spacer    float32
	itemStyle func(*DivElement)
	moves     []PointerEvent
	drags     []DragEvent
	clicks    int
	sizes     []Size
	painted   Size
}

func (p *zoomProbe) Render(cx *Cx) Element {
	item := Div().ID("item").Width(20).Height(10).Shrink(0).
		OnPointerMove(func(cx *Cx, e PointerEvent) bool { p.moves = append(p.moves, e); return false }).
		OnDrag(func(cx *Cx, e DragEvent) { p.drags = append(p.drags, e) }).
		OnClick(func(cx *Cx) { p.clicks++ }).
		OnSizeChange(func(cx *Cx, s Size) { p.sizes = append(p.sizes, s) })
	if p.itemStyle != nil {
		p.itemStyle(item)
	}
	return Div().SizeFull().Child(
		Div().ID("vp").Column().AlignItems(Start).Width(300).Height(200).Shrink(0).OverflowHidden().
			ContentTransform(p.transform).Child(
			Div().Height(p.spacer).Shrink(0),
			item,
			Canvas(func(pt *Painter) {
				w, h := pt.Size()
				p.painted = Size{w, h}
				pt.FillRect(0, 0, w, h, RGB(0x446688))
			}).Width(33).Height(17).Shrink(0)))
}

func newZoomProbe(t *testing.T, tr Transform) (*zoomProbe, *Headless) {
	t.Helper()
	p := &zoomProbe{transform: tr, spacer: 4}
	h := NewHeadless(p, HeadlessOptions{Width: 400, Height: 300, ManualClock: true, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	return p, h
}

func TestContentTransformMapsBoundsAndPointer(t *testing.T) {
	p, h := newZoomProbe(t, Transform{Scale: 2, X: 5, Y: 7})
	want := Rect{5, 7 + 2*4, 40, 20}
	if b, err := h.bounds("vp/item"); err != nil || b != want {
		t.Fatalf("item bounds = %v, %v; want %v", b, err, want)
	}
	if sn := h.Find("vp/item"); sn == nil || sn.Bounds != [4]float32{want.X, want.Y, want.Width, want.Height} {
		t.Fatalf("semantic bounds = %+v", sn)
	}
	if err := h.Click("vp/item"); err != nil || p.clicks != 1 {
		t.Fatalf("click: %v, %d clicks", err, p.clicks)
	}
	h.HoverAt(25, 20)
	var last PointerEvent
	h.do(func() { last = p.moves[len(p.moves)-1] })
	if want := (PointerEvent{Phase: PointerMove, Primary: true, X: 25, Y: 20, LocalX: 10, LocalY: 2.5, Width: 20, Height: 10}); last != want {
		t.Fatalf("pointer event = %+v, want %+v", last, want)
	}
	var inside, outside string
	h.do(func() {
		if n := h.w.presented.hitTest(Point{44, 34}); n != nil {
			inside = n.id
		}
		if n := h.w.presented.hitTest(Point{46, 20}); n != nil {
			outside = n.id
		}
	})
	if inside != "vp/item" || outside == "vp/item" {
		t.Fatalf("hits inside and right of the scaled item reached %q and %q", inside, outside)
	}
	if p.painted != (Size{33, 17}) {
		t.Fatalf("Painter.Size = %v, want the laid-out 33×17", p.painted)
	}
}

func TestContentTransformDragKeepsWindowDeltas(t *testing.T) {
	p, h := newZoomProbe(t, Transform{Scale: 2, X: 5, Y: 7})
	h.PressAt(25, 20)
	h.MoveAt(35, 24)
	// Zooming mid-drag keeps the capture and the window-space deltas.
	update(h, p, func() { p.transform.Scale = 4 })
	h.MoveAt(45, 28)
	h.ReleaseAt(45, 28)
	noErrors(t, h)
	var drags []DragEvent
	h.do(func() { drags = p.drags })
	if len(drags) < 3 || drags[len(drags)-1].Phase != DragEnd {
		t.Fatalf("drag events = %+v", drags)
	}
	last := drags[len(drags)-1]
	if last.DX != 20 || last.DY != 8 || last.Width != 20 || last.Height != 10 {
		t.Fatalf("last drag event = %+v, want DX 20, DY 8 and the laid-out 20×10", last)
	}
	// At Scale 4 the item starts at 5 + 4·0, 7 + 4·4.
	if last.LocalX != (45-5)/4.0 || last.LocalY != (28-23)/4.0 {
		t.Fatalf("last drag local = %g,%g", last.LocalX, last.LocalY)
	}
}

func TestPointerAndDragUsePresentedScale(t *testing.T) {
	p := &zoomProbe{transform: Transform{Scale: 1}, itemStyle: func(d *DivElement) { d.Width(101).Height(61) }}
	h := headless(t, p)
	h.PressAt(10, 10)
	h.do(func() {
		p.moves, p.drags = nil, nil
		ph := (*platformHandler)(h.w)
		ph.Resized(400, 300, 1.25)
		// This point is inside the old 101×61 box but outside the new 100.8×60.8 one.
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 100.875, Y: 60.875})
		ph.Frame(platform.FrameInfo{})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 100.75, Y: 60.75})
	})
	noErrors(t, h)
	if len(p.moves) != 2 || len(p.drags) != 2 {
		t.Fatalf("moves = %+v, drags = %+v", p.moves, p.drags)
	}
	for i, want := range []Rect{{100.875, 60.875, 101, 61}, {100.75, 60.75, 100.8, 60.8}} {
		m, d := p.moves[i], p.drags[i]
		if (Rect{m.LocalX, m.LocalY, m.Width, m.Height}) != want {
			t.Errorf("move %d = %+v, want local geometry %v", i, m, want)
		}
		if d.Phase != DragMove || (Rect{d.LocalX, d.LocalY, d.Width, d.Height}) != want {
			t.Errorf("drag %d = %+v, want move with local geometry %v", i, d, want)
		}
	}
	h.ReleaseAt(100.75, 60.75)
}

func TestContentTransformZoomKeepsSizes(t *testing.T) {
	p, h := newZoomProbe(t, Transform{Scale: 1})
	h.Resize(400, 300, 1.25)
	// Laid out as 123.2×7.2 (154×9 device pixels): sizes whose quotient
	// by most zooms is off by an ulp.
	update(h, p, func() { p.itemStyle = func(d *DivElement) { d.Width(123.3).Height(7.3) } })
	noErrors(t, h)
	var base int
	var want, painted Size
	h.do(func() { base, want, painted = len(p.sizes), p.sizes[len(p.sizes)-1], p.painted })
	for i := range 60 {
		s := 0.1 + float32(i)*0.0731
		if i == 30 {
			s = 1
		}
		update(h, p, func() { p.transform = Transform{Scale: s, X: s * 3.3, Y: -s} })
		noErrors(t, h)
		var sizes []Size
		var got Size
		h.do(func() { sizes, got = p.sizes[base:], p.painted })
		if len(sizes) != 0 {
			t.Fatalf("Scale %g: OnSizeChange fired with %v (laid out %v)", s, sizes, want)
		}
		if got != painted {
			t.Fatalf("Scale %g: Painter.Size = %v, at Scale 1 %v", s, got, painted)
		}
	}
}

func TestContentTransformLayoutAnimationIgnoresZoom(t *testing.T) {
	// glide returns the painted offset of the item halfway through moving
	// it down by 26 layout units at scale.
	glide := func(scale float32) float32 {
		p, h := newZoomProbe(t, Transform{Scale: 1})
		update(h, p, func() { p.itemStyle = func(d *DivElement) { d.AnimateLayout() } })
		h.Advance(time.Second)
		update(h, p, func() { p.transform = Transform{Scale: scale, X: 40, Y: -10} })
		if h.Animating() {
			t.Fatalf("zooming to %g and panning animated an AnimateLayout element", scale)
		}
		update(h, p, func() { p.spacer = 30 })
		h.Advance(100 * time.Millisecond)
		if !h.Animating() {
			t.Fatal("moving the element in the content did not animate")
		}
		var y float32
		h.do(func() { f := h.w.presented; y = f.motion[f.byID.get("vp/item")].layout.Y })
		return y
	}
	plain, zoomed := glide(1), glide(2.5)
	if plain >= 0 || math.Abs(float64(zoomed-2.5*plain)) > 1e-3 {
		t.Fatalf("glide offset %g at Scale 2.5, %g at Scale 1", zoomed, plain)
	}
}

func TestContentTransformTextScalesAndGreeks(t *testing.T) {
	var tr Transform
	v := newView(func(cx *Cx) Element {
		return Div().ID("vp").Width(300).Height(200).ContentTransform(tr).Child(Text("Zoomed").FontSize(10))
	})
	h := headless(t, v)
	sizes := func() (glyphs []float32, quads int) {
		h.do(func() {
			for _, g := range h.w.presented.scene.Glyphs {
				glyphs = append(glyphs, g.Key.Size)
			}
			quads = len(h.w.presented.scene.Quads)
		})
		return
	}
	update(h, v, func() { tr = Transform{Scale: 2} })
	g, _ := sizes()
	if len(g) == 0 || g[0] != 20 {
		t.Fatalf("glyph sizes at Scale 2 = %v, want 20", g)
	}
	update(h, v, func() { tr = Transform{Scale: 0.1} })
	g, q := sizes()
	if len(g) != 0 || q != 1 {
		t.Fatalf("text 1 px high drew %d glyphs and %d bars, want a bar", len(g), q)
	}
	noErrors(t, h)
}

func TestContentTransformWheelScrollsInLocalUnits(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("vp").Width(300).Height(200).ContentTransform(Transform{Scale: 2}).Child(
			Div().ID("list").Column().Width(100).Height(50).OverflowYScroll().Child(Div().Height(400).Shrink(0)))
	})
	h := headless(t, v)
	h.do(func() { h.w.scrollEvent(platform.ScrollEvent{X: 50, Y: 50, DY: 40, Precise: true}) })
	noErrors(t, h)
	var y float32
	h.do(func() { y = h.w.state("vp/list").scroll.Y })
	if y != 20 {
		t.Fatalf("40 px of wheel at Scale 2 scrolled %g, want 20", y)
	}
}

func TestContentTransformEditorClickMapsToText(t *testing.T) {
	caret := func(tr Transform, x, y float32) int {
		text := "hello zoomed world"
		v := newView(func(cx *Cx) Element {
			return Div().ID("vp").Width(380).Height(200).ContentTransform(tr).Child(
				Editor("ed", text).OnChange(func(_ *Cx, s string) { text = s }).Width(180).Height(60))
		})
		h := headless(t, v)
		h.ClickAt(x, y)
		noErrors(t, h)
		_, c, _ := h.FieldText("vp/ed")
		return c
	}
	plain := caret(Transform{}, 60, 12)
	if plain == 0 {
		t.Fatal("a click into the text left the caret at 0")
	}
	for _, s := range []float32{0.6, 1.5, 2} {
		if zoomed := caret(Transform{Scale: s, X: 10}, 10+s*60, s*12); zoomed != plain {
			t.Errorf("caret after a click at the same text point: %d at Scale %g, %d unscaled", zoomed, s, plain)
		}
	}
}

// The input method places its candidate window from the caret box handed
// to the platform (Linux, Windows) or from the rectangles it queries
// (macOS); under a ContentTransform both are the unscaled ones mapped.
func TestContentTransformEditorIMEFollowsZoom(t *testing.T) {
	type geometry struct {
		caret, mark Rect
	}
	measure := func(tr Transform) geometry {
		text := "hello"
		v := newView(func(cx *Cx) Element {
			return Div().ID("vp").Width(380).Height(200).ContentTransform(tr).Child(
				Editor("ed", text).OnChange(func(_ *Cx, s string) { text = s }).Width(180).Height(60))
		})
		h := headless(t, v)
		fw := &fakeWindow{}
		h.do(func() { h.w.plat = fw })
		h.Focus("vp/ed")
		h.do(func() { h.w.preeditInput("你好", len("你")) })
		noErrors(t, h)
		var g geometry
		var ok bool
		h.do(func() {
			st, _ := h.w.imeState()
			var x, y, wd, ht float32
			x, y, wd, ht, ok = h.w.imeRect(st.MarkStart, st.MarkStart+len("你"))
			g.mark = Rect{x, y, wd, ht}
		})
		ti := fw.last()
		if !ok || ti == nil || ti.ID != "vp/ed" {
			t.Fatalf("Scale %g: text input %+v, composition rect found %v", tr.Scale, ti, ok)
		}
		g.caret = Rect{ti.CaretX, ti.CaretY, 0, ti.CaretH}
		return g
	}
	plain := measure(Transform{})
	if plain.mark.Width <= 0 || plain.caret.X <= plain.mark.X {
		t.Fatalf("unscaled composition %v, caret %v", plain.mark, plain.caret)
	}
	for _, tr := range []Transform{{Scale: 0.6, X: 7, Y: 3}, {Scale: 1.5, X: -12, Y: 9}} {
		got := measure(tr)
		mapped := func(r Rect) Rect {
			return Rect{tr.X + tr.Scale*r.X, tr.Y + tr.Scale*r.Y, tr.Scale * r.Width, tr.Scale * r.Height}
		}
		// Text laid out at another size may advance by a fraction of a
		// pixel more or less.
		for _, c := range []struct {
			name      string
			got, want Rect
		}{{"caret", got.caret, mapped(plain.caret)}, {"composition", got.mark, mapped(plain.mark)}} {
			if !within(c.got.X, c.want.X, 1) || !within(c.got.Y, c.want.Y, 1) ||
				!within(c.got.Width, c.want.Width, 1) || !within(c.got.Height, c.want.Height, 1) {
				t.Errorf("Scale %g: %s at %v, want about %v", tr.Scale, c.name, c.got, c.want)
			}
		}
	}
}

func within(a, b, eps float32) bool { return math.Abs(float64(a-b)) <= float64(eps) }

// zoomViewport is a zoomable, pannable viewport written the way an
// application writes one (ADR-017): pinches and Ctrl/Cmd+wheel zoom at the
// pointer, trackpad scrolls and drags pan. Its 1000×800 content has cards,
// a scroll list and an Editor; the 600×400 viewport sits at (20, 30).
//
//	card0 (40,40 200×80)  card1 (280,40)  card2 (520,40)
//	list  (40,200 200×100, 30 rows of 20)  editor (300,200 240×60)
type zoomViewport struct {
	tr           Transform
	dragX, dragY float32
	text         string
	clicked      string
	sizes        int
}

func (v *zoomViewport) zoomAt(lx, ly, z float32) {
	v.tr = Transform{Scale: v.tr.Scale * z, X: lx - (lx-v.tr.X)*z, Y: ly - (ly-v.tr.Y)*z}
}

func (v *zoomViewport) wheel(cx *Cx, e WheelEvent) bool {
	switch {
	case e.Zoom != 1:
		v.zoomAt(e.LocalX, e.LocalY, e.Zoom)
	case e.Phase != WheelMove:
		// Taking WheelStart would latch the gesture before a scroll
		// container under the pointer sees it.
		return false
	case e.Mods&(ModCtrl|ModCmd) != 0:
		v.zoomAt(e.LocalX, e.LocalY, float32(math.Exp(float64(-e.DeltaY/200))))
	default:
		v.tr.X, v.tr.Y = v.tr.X-e.DeltaX, v.tr.Y-e.DeltaY
	}
	return true
}

func (v *zoomViewport) Render(cx *Cx) Element {
	content := Div().Absolute().Left(0).Top(0).Width(1000).Height(800).Child(
		Canvas(func(p *Painter) {
			for i := range 8 {
				y := float32(30 + i*90)
				s := Stroke{Width: 1.2, Join: JoinRound}
				if i%3 == 0 {
					s.Dash = []float32{5, 4}
				}
				p.StrokePath(NewPath().MoveTo(10, y).CubicTo(300, y-120, 700, y+120, 990, y), s, RGB(0x6b7280))
			}
		}).Absolute().Left(0).Top(0).Width(1000).Height(800))
	for i := range 3 {
		id := fmt.Sprintf("card%d", i)
		card := Div().ID(id).Absolute().Left(float32(40+i*240)).Top(40).Width(200).Height(80).
			Column().Padding(8).Background(White).Border(1, RGB(0xd1d5db)).Radius(8).Shadow(shadowMdPreset).
			HoverStyle(func(s *Style) { s.BorderColor(RGB(0x2563eb)) }).
			OnClick(func(cx *Cx) { v.clicked = id }).
			Child(Text(fmt.Sprintf("service-%02d", i)).Bold(), Text("12.3 ms · 0.2%").FontSize(8))
		if i == 0 {
			card.OnSizeChange(func(cx *Cx, s Size) { v.sizes++ })
		}
		content.Child(card)
	}
	list := Div().ID("list").Absolute().Left(40).Top(200).Width(200).Height(100).Column().OverflowYScroll()
	for i := range 30 {
		list.Child(Text(fmt.Sprintf("span %02d", i)).Height(20).Shrink(0))
	}
	content.Child(list, Div().Absolute().Left(300).Top(200).Child(Editor("ed", v.text).OnChange(func(_ *Cx, s string) { v.text = s }).Width(240).Height(60)))
	return Div().SizeFull().PaddingLeft(20).PaddingTop(30).Child(
		Div().ID("vp").Width(600).Height(400).Shrink(0).OverflowHidden().ContentTransform(v.tr).
			OnWheel(v.wheel).
			OnDrag(func(cx *Cx, e DragEvent) {
				if e.Phase == DragStart {
					v.dragX, v.dragY = v.tr.X, v.tr.Y
				}
				v.tr.X, v.tr.Y = v.dragX+e.DX, v.dragY+e.DY
				cx.Notify()
			}).
			Child(content))
}

func newZoomViewport(t *testing.T, tr Transform) (*zoomViewport, *Headless) {
	t.Helper()
	v := &zoomViewport{tr: tr, text: "zoomed editor"}
	h := NewHeadless(v, HeadlessOptions{Width: 700, Height: 500, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	return v, h
}

func (v *zoomViewport) transform(h *Headless) (tr Transform) {
	h.do(func() { tr = v.tr })
	return tr
}

// trackpad sends platform scroll events at window point (x, y).
func trackpad(h *Headless, x, y float32, events ...platform.ScrollEvent) {
	for _, e := range events {
		e.X, e.Y, e.Precise = x, y, true
		h.do(func() { h.w.scrollEvent(e) })
	}
}

func pinchStep(magnify float32, phase platform.ScrollPhase) platform.ScrollEvent {
	return platform.ScrollEvent{Pinch: true, Magnify: magnify, Phase: phase}
}

func scrollStep(dy float32, phase platform.ScrollPhase) platform.ScrollEvent {
	return platform.ScrollEvent{DY: dy, Phase: phase}
}

func TestContentTransformPinchZoomsAtPointer(t *testing.T) {
	v, h := newZoomViewport(t, Transform{Scale: 1})
	// fraction returns where window point (x, y) falls in id's box.
	fraction := func(id string, x, y float32) Point {
		t.Helper()
		b, err := h.bounds(id)
		if err != nil {
			t.Fatal(err)
		}
		return Point{(x - b.X) / b.Width, (y - b.Y) / b.Height}
	}
	stays := func(step, id string, x, y float32, at Point, scale float32) {
		t.Helper()
		noErrors(t, h)
		if s := v.transform(h).Scale; !within(s, scale, 1e-4) {
			t.Fatalf("%s: Scale %g, want %g", step, s, scale)
		}
		// The offset is snapped to device pixels.
		b, _ := h.bounds(id)
		if ax, ay := b.X+at.X*b.Width, b.Y+at.Y*b.Height; !within(ax, x, 0.5) || !within(ay, y, 0.5) {
			t.Fatalf("%s: the content point under the pointer moved to (%g, %g)", step, ax, ay)
		}
		var hit bool
		h.do(func() {
			f := h.w.presented
			for n := f.hitTest(Point{x, y}); n != nil && !hit; n = f.parent(n) {
				hit = n.id == id
			}
		})
		if !hit {
			t.Fatalf("%s: the pointer misses %s", step, id)
		}
	}

	const px, py = 100, 90 // over card0, at window (60, 70)
	at := fraction("vp/card0", px, py)
	trackpad(h, px, py, pinchStep(0, platform.ScrollBegin), pinchStep(0.5, platform.ScrollUpdate),
		pinchStep(0.2, platform.ScrollUpdate), pinchStep(0, platform.ScrollEnd))
	stays("pinch", "vp/card0", px, py, at, 1.8)

	h.do(func() {
		h.w.scrollEvent(platform.ScrollEvent{X: px, Y: py, DY: 40, Mods: platform.Modifiers(ModCmd)})
	})
	scale := 1.8 * float32(math.Exp(-0.2))
	stays("Cmd+wheel", "vp/card0", px, py, at, scale)

	// Over the scroll list a pinch still zooms the viewport.
	b, _ := h.bounds("vp/list")
	lx, ly := b.X+b.Width/2, b.Y+b.Height/4
	at = fraction("vp/list", lx, ly)
	trackpad(h, lx, ly, pinchStep(0, platform.ScrollBegin), pinchStep(-0.5, platform.ScrollUpdate),
		pinchStep(0, platform.ScrollEnd))
	var listY float32
	h.do(func() { listY = h.w.state("vp/list").scroll.Y })
	if listY != 0 {
		t.Fatalf("pinching over the list scrolled it to %g", listY)
	}
	stays("pinch over the list", "vp/list", lx, ly, at, scale/2)
}

func TestContentTransformTrackpadPansOrScrollsTheList(t *testing.T) {
	// The list is at window (60, 230) 300×150.
	start := Transform{Scale: 1.5, X: -20, Y: -100}
	v, h := newZoomViewport(t, start)
	listY := func() (y float32) {
		h.do(func() { y = h.w.state("vp/list").scroll.Y })
		return y
	}

	// A gesture that starts over the list scrolls it, momentum included,
	// by the fingers' distance on screen.
	trackpad(h, 210, 300, scrollStep(0, platform.ScrollBegin), scrollStep(30, platform.ScrollUpdate),
		scrollStep(0, platform.ScrollEnd), scrollStep(15, platform.ScrollMomentum),
		scrollStep(0, platform.ScrollMomentumEnd))
	noErrors(t, h)
	if y, tr := listY(), v.transform(h); y != 30 || tr != start {
		t.Fatalf("scroll over the list: list at %g (want 30), viewport %+v", y, tr)
	}

	// Fingers drifting sideways do not hand the gesture to the viewport,
	// though the list scrolls vertically only.
	trackpad(h, 210, 300, platform.ScrollEvent{Phase: platform.ScrollBegin},
		platform.ScrollEvent{DX: 0.5, DY: 15, Phase: platform.ScrollUpdate},
		platform.ScrollEvent{DX: 2, Phase: platform.ScrollUpdate},
		platform.ScrollEvent{DY: 15, Phase: platform.ScrollUpdate},
		platform.ScrollEvent{Phase: platform.ScrollEnd},
		platform.ScrollEvent{DX: 1, DY: 15, Phase: platform.ScrollMomentum},
		platform.ScrollEvent{Phase: platform.ScrollMomentumEnd})
	noErrors(t, h)
	if y, tr := listY(), v.transform(h); y != 60 || tr != start {
		t.Fatalf("diagonal scroll over the list: list at %g (want 60), viewport %+v", y, tr)
	}

	// One that starts above it pans the viewport and keeps panning, momentum
	// included, after the list moved under the pointer.
	trackpad(h, 210, 220, scrollStep(0, platform.ScrollBegin), scrollStep(20, platform.ScrollUpdate),
		scrollStep(10, platform.ScrollUpdate), scrollStep(0, platform.ScrollEnd),
		scrollStep(5, platform.ScrollMomentum), scrollStep(0, platform.ScrollMomentumEnd))
	noErrors(t, h)
	if y, tr := listY(), v.transform(h); y != 60 || tr != (Transform{Scale: 1.5, X: -20, Y: -135}) {
		t.Fatalf("scroll above the list: list at %g (want 60), viewport %+v", y, tr)
	}

	// A drag on the background pans too.
	h.Drag(500, 350, 530, 370)
	noErrors(t, h)
	if tr := v.transform(h); tr != (Transform{Scale: 1.5, X: 10, Y: -115}) {
		t.Fatalf("drag: viewport %+v", tr)
	}
	var sizes int
	h.do(func() { sizes = v.sizes })
	if sizes != 1 {
		t.Fatalf("OnSizeChange fired %d times while panning, want once", sizes)
	}
}

// Hovering and clicking hit what is drawn at each zoom; the viewport clips
// hits as it clips painting.
func TestContentTransformHitsAtScales(t *testing.T) {
	for _, tr := range []Transform{{Scale: 0.3, X: 50, Y: 20}, {Scale: 1, X: -15.5, Y: 8}, {Scale: 3, X: -800, Y: -100}} {
		v, h := newZoomViewport(t, tr)
		b, err := h.bounds("vp/card1")
		want := Rect{20 + snapPx(tr.X, 1) + tr.Scale*280, 30 + snapPx(tr.Y, 1) + tr.Scale*40, tr.Scale * 200, tr.Scale * 80}
		if err != nil || !within(b.X, want.X, 1e-3) || !within(b.Y, want.Y, 1e-3) ||
			!within(b.Width, want.Width, 1e-3) || !within(b.Height, want.Height, 1e-3) {
			t.Fatalf("Scale %g: card1 at %v, %v; want %v", tr.Scale, b, err, want)
		}
		hovered := func(x, y float32) (on bool) {
			h.HoverAt(x, y)
			h.do(func() { on = h.w.state("vp/card1").hovered })
			return on
		}
		cx, cy := b.X+min(b.Width, 620-b.X)/2, b.Y+b.Height/2
		if !hovered(cx, cy) || hovered(b.X-1, cy) || hovered(cx, b.Y+b.Height+1) {
			t.Errorf("Scale %g: hover over, left of and below card1 at %v", tr.Scale, b)
		}
		clicked := func(x, y float32) (id string) {
			h.do(func() { v.clicked = "" })
			h.ClickAt(x, y)
			h.do(func() { id = v.clicked })
			return id
		}
		if got := clicked(cx, cy); got != "card1" {
			t.Errorf("Scale %g: click at the center of card1 reached %q", tr.Scale, got)
		}
		if b.X+b.Width > 630 {
			if clicked(625, cy) != "" || hovered(625, cy) {
				t.Errorf("Scale %g: card1 took a hit outside the viewport", tr.Scale)
			}
		}
		noErrors(t, h)
	}
}

// Paint culling bounds what zoomed content paints (ink): shadows, glyph
// margins, decorations, icons and spinners grow with the zoom. Panning
// content across the viewport's edge at each scale, verification paints
// every culled child and fails if it adds anything.
func TestContentTransformCullsByZoomedInk(t *testing.T) {
	var tr Transform
	v := newView(func(cx *Cx) Element {
		return Div().SizeFull().Child(
			Div().ID("vp").Column().AlignItems(Start).Width(300).Height(200).Shrink(0).OverflowHidden().
				ContentTransform(tr).Child(
				Div().Width(40).Height(20).Shrink(0).Background(RGB(0x336699)).Shadow(BoxShadow{Offset: Point{-10, -12}, Blur: 8, Spread: 2, Color: RGBA(0x000000, 0.4)}),
				Text("plain text line"),
				Rich(Span("underlined").Underline(), Span(" and plain")),
				Icon(IconCheck),
				Spinner()))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, ManualClock: true, verifyIncremental: true})
	t.Cleanup(h.Close)
	for _, scale := range []float32{3, 0.1} {
		for d := float32(-450); d <= 320; d += 5 {
			for _, xy := range [][2]float32{{d, 0}, {0, d}} {
				update(h, v, func() { tr = Transform{Scale: scale, X: xy[0], Y: xy[1]} })
				if errs := h.Errors(); len(errs) > 0 {
					t.Fatalf("Scale %g at %v: %v", scale, xy, errs[0])
				}
			}
		}
	}
}

// Zoomed content is not a scaled picture: at Scale 2 it draws what device
// scale 2 draws, so it is as sharp as on a 2× display.
func TestContentTransformDrawsLikeDeviceScale(t *testing.T) {
	draw := func(scale, device float32) scene.Scene {
		v := newView(func(cx *Cx) Element {
			vp := Div().ID("vp").Column().AlignItems(Start).Width(300 * scale).Height(200 * scale).OverflowHidden()
			if scale != 1 {
				vp.ContentTransform(Transform{Scale: scale})
			}
			return Div().SizeFull().Child(vp.Child(zoomContent()...))
		})
		h := headless(t, v)
		h.Resize(400*scale, 300*scale, device)
		noErrors(t, h)
		var sc scene.Scene
		h.do(func() { sc = *h.w.presented.scene.Clone() })
		return sc
	}
	zoomed, native := draw(2, 1), draw(1, 2)
	if len(native.Glyphs) == 0 || len(native.Masks) == 0 || len(native.Shadows) == 0 {
		t.Fatalf("content drew %d glyphs, %d masks, %d shadows", len(native.Glyphs), len(native.Masks), len(native.Shadows))
	}
	// Pens advance in 64ths of a pixel and may round the other way.
	for i := range min(len(zoomed.Glyphs), len(native.Glyphs)) {
		z, n := &zoomed.Glyphs[i], &native.Glyphs[i]
		if within(z.X, n.X, 1.0/32) && within(z.Y, n.Y, 1.0/32) {
			z.X, z.Y = n.X, n.Y
		}
	}
	if !reflect.DeepEqual(zoomed, native) {
		t.Errorf("Scale 2 draws differently from device scale 2:\nzoomed %+v\nnative %+v", zoomed, native)
	}
}

func TestContentTransformErrors(t *testing.T) {
	text := ""
	for _, tc := range []struct {
		name string
		el   func() Element
		want string
	}{
		{"negative scale", func() Element { return Div().ContentTransform(Transform{Scale: -1}) }, "Scale must be > 0"},
		{"offset without scale", func() Element { return Div().ContentTransform(Transform{X: 5}) }, "Scale must be > 0"},
		{"NaN", func() Element { return Div().ContentTransform(Transform{Scale: 1, Y: float32(math.NaN())}) }, "finite"},
		{"scroll container", func() Element {
			return Div().ID("s").OverflowYScroll().ContentTransform(Transform{Scale: 2})
		}, "scroll container"},
		{"text field", func() Element {
			return Div().ContentTransform(Transform{Scale: 2}).Child(TextField("f", text).OnChange(func(_ *Cx, s string) { text = s }))
		}, "inside a ContentTransform"},
		{"web view", func() Element {
			return Div().ContentTransform(Transform{Scale: 2}).Child(Div().Child(WebView("web").Size(50)))
		}, "inside a ContentTransform"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeadless(newView(func(cx *Cx) Element { return tc.el() }), HeadlessOptions{Width: 200, Height: 200})
			defer h.Close()
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), tc.want) {
				t.Fatalf("errors = %v, want %q", errs, tc.want)
			}
		})
	}
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ContentTransform(Transform{Scale: 2}).Child(Editor("ed", text).OnChange(func(_ *Cx, s string) { text = s }).Height(40))
	}))
	noErrors(t, h)
}

func TestTransformPlainScrollerFarContent(t *testing.T) {
	const far = 1 << 25
	clicks := 0
	v := newView(func(*Cx) Element {
		return Div().Child(Div().ID("scroll").Size(128).OverflowYScroll().Child(
			Div().ID("item").Absolute().Top(far).Left(0).Size(128).Background(red).
				OnClick(func(*Cx) { clicks++ }),
		))
	})
	h := headless(t, v)
	testScrollTo(h, v, "scroll", far, ScrollOptions{})
	if got := placedScroll(h, "scroll").Y; got != far {
		t.Fatalf("scroll offset = %g, want %d", got, far)
	}
	var visible Rect
	h.do(func() {
		f := h.w.presented
		item := f.byID.get("scroll/item")
		visible = f.windowBounds(item).Intersect(f.window(item).clip)
	})
	if visible != (Rect{0, 0, 128, 128}) {
		t.Errorf("visible bounds = %v", visible)
	}
	h.ClickAt(64, 64)
	h.ClickAt(64, 144)
	if clicks != 1 {
		t.Errorf("clicks = %d, want one inside the viewport", clicks)
	}
	noErrors(t, h)
}
