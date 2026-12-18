package ui

import (
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestDirectionalScrollTracks(t *testing.T) {
	var info ScrollInfo
	v := newView(func(cx *Cx) Element {
		row := Div().ID("s").LayoutDirection(cx.LayoutDirection()).Row().Width(160).Height(80).OverflowScroll().
			OnScroll(func(cx *Cx, s ScrollInfo) { info = s })
		for _, id := range []string{"a", "b", "c"} {
			row.Child(Div().ID(id).Width(90).Height(180).Shrink(0).Focusable())
		}
		return Div().LayoutDirection(LayoutDirectionLeftToRight).ContentTransform(Transform{Scale: 2}).Child(row)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 250, LayoutDirection: LayoutDirectionRightToLeft, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if info.MinX != -110 || info.MaxX != 0 || info.X != 0 || info.MaxY != 100 {
		t.Fatalf("RTL range %+v", info)
	}
	track := func() (v, x, thumb Rect) {
		h.do(func() {
			f, n := h.w.presented, h.w.presentedNode("s")
			v, _ = f.windowScrollbar(n)
			x, _ = f.windowHScrollbar(n)
			thumb = f.windowHThumb(n)
		})
		return
	}
	vTrack, hTrack, thumb := track()
	if vTrack != (Rect{0, 0, 20, 160}) || hTrack != (Rect{20, 140, 300, 20}) || !near(thumb.X+thumb.Width, 320) {
		t.Fatalf("scaled RTL tracks vertical=%v horizontal=%v thumb=%v", vTrack, hTrack, thumb)
	}
	// Moving left on a real thumb traverses toward the physical minimum.
	at := thumb.Center()
	h.Drag(at.X, at.Y, at.X-400, at.Y)
	if info.X != info.MinX {
		t.Fatalf("thumb ended at %+v", info)
	}
	wheelAt(t, h, "s", 100, 60, platform.ScrollEvent{DX: 60, DY: 40})
	if info.X != -80 || info.Y != 20 {
		t.Fatalf("wheel at scale 2: %+v", info)
	}
	h.Focus("s/b")
	before := info
	h.do(func() { h.w.markDirty() })
	if info != before {
		t.Fatalf("same direction repaint changed scroll from %+v to %+v", before, info)
	}
	_, _, thumb = track()
	at = thumb.Center()
	h.PressAt(at.X, at.Y)
	h.do(func() { h.Window().SetLayoutDirection(LayoutDirectionLeftToRight) })
	h.MoveAt(300, at.Y)
	h.ReleaseAt(300, at.Y)
	vTrack, hTrack, thumb = track()
	if info.X != 0 || info.MinX != 0 || info.MaxX != 110 || info.Y != before.Y || h.Focused() != "s/b" ||
		vTrack.X != 300 || hTrack.X != 0 || thumb.X != 0 {
		t.Fatalf("switch during grab: %+v focus=%q tracks=%v,%v thumb=%v", info, h.Focused(), vTrack, hTrack, thumb)
	}
	h.do(func() {
		h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
		(&Cx{w: h.w}).ScrollIntoView("s/c", ScrollOptions{})
	})
	if info.X != -110 {
		t.Fatalf("same-frame reveal used the previous geometry: %+v", info)
	}
	noErrors(t, h)
}

func TestDirectionalScrollBothSides(t *testing.T) {
	// Absolute children overflow on both physical sides in either direction.
	// The old offset would still be legal after a switch.
	dir := LayoutDirectionLeftToRight
	hidden := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("s").Hidden(hidden).LayoutDirection(dir).Row().Width(100).Height(100).OverflowXScroll().Child(
			Div().Absolute().Left(-35).Size(20),
			Div().Absolute().Left(140).Size(20))
	})
	h := headless(t, v)
	read := func() (info ScrollInfo) {
		h.do(func() { info = h.w.presentedNode("s").scrollInfo(1) })
		return
	}
	for _, d := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
		update(h, v, func() { dir = d })
		if got := read(); got.MinX != -35 || got.MaxX != 60 || got.X != 0 {
			t.Fatalf("direction %v: %+v", d, got)
		}
		wheelAt(t, h, "s", 40, 40, platform.ScrollEvent{DX: 21})
		if got := read(); got.X != 21 {
			t.Fatalf("direction %v: no horizontal motion %+v", d, got)
		}
	}
	update(h, v, func() { hidden = true })
	update(h, v, func() { dir = LayoutDirectionLeftToRight })
	update(h, v, func() { hidden = false })
	if got := read(); got.X != 0 {
		t.Fatalf("hidden during direction change: %+v", got)
	}
	noErrors(t, h)
}

func TestDirectionalReverseScroll(t *testing.T) {
	for _, d := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
		v := newView(func(cx *Cx) Element {
			return Div().ID("row").LayoutDirection(d).RowReverse().OverflowXScroll().Width(100).Height(60).
				PaddingX(4).Child(Div().ID("a").Size(60).Shrink(0), Div().Size(60).Shrink(0))
		})
		h := headless(t, v)
		var info ScrollInfo
		h.do(func() { info = h.w.presentedNode("row").scrollInfo(1) })
		wantMin, wantMax := float32(-28), float32(0)
		if d == LayoutDirectionRightToLeft {
			wantMin, wantMax = 0, 28
		}
		if info.MinX != wantMin || info.MaxX != wantMax || info.X != 0 {
			t.Errorf("RowReverse direction %v: %+v, want [%g,%g] starting at 0", d, info, wantMin, wantMax)
		}
	}
}

// Visible overflow crosses an opposite-direction child in physical space.
func TestDirectionalPropagatedScrollRange(t *testing.T) {
	for _, parent := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
		child := LayoutDirectionRightToLeft
		if parent == LayoutDirectionRightToLeft {
			child = LayoutDirectionLeftToRight
		}
		v := newView(func(cx *Cx) Element {
			return Div().ID("s").LayoutDirection(parent).Row().Width(100).Height(80).OverflowXScroll().Child(
				Div().LayoutDirection(child).Width(40).Height(40).Child(
					Div().Absolute().Left(-100).Size(20),
					Div().Absolute().Left(140).Size(20)))
		})
		h := headless(t, v)
		var info ScrollInfo
		h.do(func() { info = h.w.presentedNode("s").scrollInfo(1) })
		// The 40-wide child is flush with its parent's start edge. Its
		// absolute children extend 100px left and 120px right of its box.
		wantMin, wantMax := float32(-100), float32(60)
		if parent == LayoutDirectionRightToLeft {
			wantMin, wantMax = -40, 120
		}
		if info.MinX != wantMin || info.MaxX != wantMax {
			t.Errorf("direction %v: physical range [%g,%g], want [%g,%g]", parent, info.MinX, info.MaxX, wantMin, wantMax)
		}
	}
}

func TestDirectionalNestedScrollReveal(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		inner := Div().ID("inner").Row().Width(100).Height(60).Shrink(0).OverflowXScroll()
		for i := range 5 {
			inner.Child(Div().ID(strconv.Itoa(i)).Width(40).Height(40).Shrink(0).Focusable())
		}
		return Div().ID("outer").Row().Width(180).Height(80).OverflowXScroll().Child(
			Div().Width(160).Shrink(0), inner, Div().Width(160).Shrink(0))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 80, LayoutDirection: LayoutDirectionRightToLeft, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	const last = "outer/inner/4"
	settled := false
	h.do(func() {
		(&Cx{w: h.w, view: v}).ScrollIntoView(last, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled = true }})
	})
	h.Advance(25 * time.Millisecond)
	if inner, outer := placedScroll(h, "outer/inner").X, placedScroll(h, "outer").X; inner >= 0 || outer >= 0 || settled {
		t.Fatalf("nested RTL reveal did not animate on both containers: inner %g, outer %g, settled %v", inner, outer, settled)
	}
	h.Advance(time.Second)
	if inner, outer := placedScroll(h, "outer/inner").X, placedScroll(h, "outer").X; inner != -100 || outer != -80 || !settled {
		t.Fatalf("outer reveal did not use the final inner offset: inner %g, outer %g, settled %v", inner, outer, settled)
	}
	h.Focus("outer/inner/3")
	if err := h.Press("tab"); err != nil {
		t.Fatal(err)
	}
	check := func(expected string) {
		t.Helper()
		if _, err := h.center(expected); err != nil {
			t.Fatal(err)
		}
	}
	check(last)
	if got := h.Focused(); got != last {
		t.Fatalf("Tab focused %q", got)
	}
	// The same physical path is used by Agent scroll_to and Tab focus.
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"outer/inner/0", last} {
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: id, Op: agent.OpScrollTo}); err != nil {
			t.Fatal(err)
		}
		check(id)
	}
	// At the inner scroller's physical minimum, another leftward wheel
	// step reaches the outer RTL scroller.
	var before, after Point
	h.do(func() { before = h.w.presentedNode("outer").scroll })
	p, err := h.center(last)
	if err != nil {
		t.Fatal(err)
	}
	h.do(func() { h.w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DX: -12}) })
	h.do(func() { after = h.w.presentedNode("outer").scroll })
	if after.X != before.X-12 {
		t.Fatalf("wheel at inner minimum: outer %v -> %v", before, after)
	}
	noErrors(t, h)
}

func TestDirectionalSmoothScroll(t *testing.T) {
	direction := LayoutDirectionRightToLeft
	var report LayoutDirection
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("s").LayoutDirection(direction).Row().Width(120).Height(80).OverflowScroll().
			OnScroll(func(cx *Cx, _ ScrollInfo) { report = cx.LayoutDirection() }).
			Child(Div().Width(400).Height(420).Shrink(0),
				Div().ID("target").Absolute().InsetStart(300).Top(350).Size(20).Focusable()))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	var interrupted, fresh LayoutDirection
	reveal := func(out *LayoutDirection) {
		(&Cx{w: h.w, view: v}).ScrollIntoView("s/target", ScrollOptions{Smooth: true, OnSettled: func(cx *Cx) {
			*out = cx.LayoutDirection()
		}})
	}
	h.do(func() { reveal(&interrupted) })
	h.Advance(25 * time.Millisecond)
	mid := placedScroll(h, "s")
	if mid.X >= 0 || mid.Y <= 0 || report != LayoutDirectionRightToLeft {
		t.Fatalf("RTL smooth reveal: offset %v, callback direction %v", mid, report)
	}
	update(h, v, func() { direction = LayoutDirectionLeftToRight })
	if got := placedScroll(h, "s"); got.X != 0 || got.Y != mid.Y || report != direction {
		t.Fatalf("switch started at %v (previous %v), callback direction %v", got, mid, report)
	}
	h.Advance(time.Second)
	if got := placedScroll(h, "s"); got.X != 0 || got.Y != 290 || interrupted != LayoutDirectionAutomatic {
		t.Fatalf("interrupted reveal: offset %v, callback direction %v", got, interrupted)
	}

	// A request submitted with another flip starts in the new signed range.
	update(h, v, func() {
		direction = LayoutDirectionRightToLeft
		reveal(&fresh)
	})
	h.Advance(25 * time.Millisecond)
	if got := placedScroll(h, "s"); got.X >= 0 || got.X <= -200 || got.Y != 290 {
		t.Fatalf("fresh RTL reveal: %v", got)
	}
	h.Advance(time.Second)
	if got := placedScroll(h, "s"); got.X != -200 || got.Y != 290 || fresh != direction {
		t.Fatalf("fresh settlement: offset %v, callback direction %v", got, fresh)
	}
	// A vertical-only request keeps moving and completes after a flip.
	vertical := LayoutDirectionAutomatic
	testScrollTo(h, v, "s", 0, ScrollOptions{Smooth: true, OnSettled: func(cx *Cx) { vertical = cx.LayoutDirection() }})
	h.Advance(25 * time.Millisecond)
	mid = placedScroll(h, "s")
	update(h, v, func() { direction = LayoutDirectionLeftToRight })
	if got := placedScroll(h, "s"); got.X != 0 || got.Y != mid.Y {
		t.Fatalf("vertical sample after switch %v, previous %v", got, mid)
	}
	h.Advance(time.Second)
	if got := placedScroll(h, "s"); got != (Point{}) || vertical != direction {
		t.Fatalf("vertical settlement: offset %v, callback direction %v", got, vertical)
	}
	noErrors(t, h)
}

func TestDirectionalAutoHideTrack(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("s").Row().Width(160).Height(100).OverflowScroll().Child(
			Div().Width(300).Height(250).Shrink(0))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 100, ManualClock: true, LayoutDirection: LayoutDirectionRightToLeft, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	h.Advance(2 * time.Second)
	check := func(x float32, want scrollbarAxis, visibleOnly bool) {
		t.Helper()
		h.do(func() {
			f, p := h.w.presented, Point{x, 94}
			at, axis := f.scrollbarAt(f.hitTest(p), p, visibleOnly)
			if at == nil || at.id != "s" || axis != want {
				t.Errorf("track at %v: target %v, axis %v", p, at, axis)
			}
		})
	}
	check(4, scrollbarVertical, false)
	check(18, scrollbarHorizontal, false)
	h.MoveAt(4, 94)
	h.Advance(200 * time.Millisecond)
	check(4, scrollbarVertical, true)
	h.PressAt(4, 94)
	h.do(func() { h.Window().SetLayoutDirection(LayoutDirectionLeftToRight) })
	h.do(func() {
		s := h.w.presented.scrollbars
		if h.w.interact.scroll.id != "" || s.drag.id != "" || s.axes["s"].vertical.held {
			t.Errorf("new track retained old grab: %+v, snapshot %+v", h.w.interact.scroll.id, s)
		}
	})
	check(4, scrollbarHorizontal, false)
	check(156, scrollbarVertical, false)
	h.ReleaseAt(4, 94)
	noErrors(t, h)
}

// TestDirectionalClippedTrack checks a nested scroller that its parent clips
// on both axes: the vertical track follows the visible logical end edge, but
// keeps the full height, so scrolling the parent does not resize the thumb.
func TestDirectionalClippedTrack(t *testing.T) {
	for _, c := range []struct {
		dir    LayoutDirection
		trackX float32
	}{{LayoutDirectionLeftToRight, 190}, {LayoutDirectionRightToLeft, 0}} {
		v := newView(func(*Cx) Element {
			return Div().ID("outer").Column().Width(200).Height(100).OverflowScroll().Child(
				Div().Height(60).Shrink(0),
				Div().ID("inner").Column().Width(300).Height(120).Shrink(0).OverflowScroll().Child(
					Div().Width(300).Height(400).Shrink(0)),
				Div().Height(200).Shrink(0))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, LayoutDirection: c.dir})
		for _, y := range []float32{0, 70} {
			h.do(func() {
				h.w.state("outer").setScroll(Point{0, y})
				h.w.markDirty()
			})
			h.Settle()
			h.do(func() {
				n := h.w.presented.byID.get("outer/inner")
				pb, vis := n.paddingBox(), h.w.presented.visible(n) // in the outer content space
				track, ok := n.scrollbar(vis)
				want := Rect{c.trackX, pb.Y, scrollbarSize, pb.Height}
				if th := n.thumb(vis); !ok || track != want || th.Y != pb.Y || th.Height != 36 {
					t.Errorf("%v at outer scroll %v: track %v ok=%v thumb %v, want track %v and a 36 px thumb at the top", c.dir, y, track, ok, th, want)
				}
			})
		}
		noErrors(t, h)
		h.Close()
	}
}

// BenchmarkLayoutDirection measures a scrolling RTL row of text cards and
// the same row changing window direction every frame.
func BenchmarkLayoutDirection(b *testing.B) {
	for _, mode := range []string{"RTLScroll", "Switch"} {
		b.Run(mode, func(b *testing.B) {
			v := newView(func(cx *Cx) Element {
				row := Div().ID("row").Row().OverflowXScroll().SizeFull()
				for i := range 100 {
					row.Child(Div().Width(96).Shrink(0).PaddingStart(6).
						Child(Text("مرحبا")).Child(Text(strconv.Itoa(i))))
				}
				return row
			})
			dir := LayoutDirectionRightToLeft
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 100, LayoutDirection: dir})
			defer h.Close()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h.do(func() {
					if mode == "Switch" {
						if dir == LayoutDirectionRightToLeft {
							dir = LayoutDirectionLeftToRight
						} else {
							dir = LayoutDirectionRightToLeft
						}
						h.Window().SetLayoutDirection(dir)
					} else {
						n := h.w.presentedNode("row")
						dx := float32(-32)
						if n.scroll.X <= n.scrollMin.X {
							dx = -n.scrollMin.X
						}
						h.w.scrollEvent(platform.ScrollEvent{X: 300, Y: 50, DX: dx})
					}
					h.w.produceFrame(true)
				})
			}
		})
	}
	b.Run("OpenMenus", func(b *testing.B) {
		view := newView(func(*Cx) Element {
			return Button("menu", "Menu").Width(130).Menu(MenuItem{ID: "more", Title: "More", Items: []MenuItem{
				{Title: "One", OnSelect: func(*Cx) {}},
				{Title: "Two", OnSelect: func(*Cx) {}},
			}})
		})
		h := NewHeadless(view, HeadlessOptions{Width: 460, Height: 280, LayoutDirection: LayoutDirectionRightToLeft})
		defer h.Close()
		h.Focus("menu")
		for _, key := range []string{"enter", "left"} {
			if err := h.Press(key); err != nil {
				b.Fatal(err)
			}
		}
		if h.Find("menu/menu/more/menu") == nil {
			b.Fatal("submenu is not open")
		}
		b.ReportAllocs()
		for b.Loop() {
			h.do(func() {
				h.w.markDirty()
				h.w.produceFrame(true)
			})
		}
	})
	b.Run("TableHorizontalScroll", func(b *testing.B) {
		items := make([]string, 10000)
		for i := range items {
			items[i] = strconv.Itoa(i)
		}
		model := Slice(items, func(s string) string { return s })
		value := func(s string) string { return s }
		view := newView(func(*Cx) Element {
			return Table("table", model, TextCol("first", "First", value).Width(260),
				TextCol("second", "Second", value).Width(240), TextCol("third", "Third", value).Width(250)).
				SizeFull().OnSelect(func(*Cx, int) {})
		})
		h := NewHeadless(view, HeadlessOptions{Width: 480, Height: 320, LayoutDirection: LayoutDirectionRightToLeft})
		defer h.Close()
		h.Focus("table/rows")
		if err := h.Press("left"); err != nil || presentedNode(h, "table").scroll.X != -40 {
			b.Fatalf("left key did not scroll table: %v", err)
		}
		key := KeyLeft
		b.ReportAllocs()
		for b.Loop() {
			h.do(func() {
				n := h.w.presentedNode("table")
				if n.scroll.X == n.scrollMin.X {
					key = KeyRight
				} else if n.scroll.X == n.scrollMax.X {
					key = KeyLeft
				}
				h.w.key(platform.KeyEvent{Down: true, Key: string(key)})
				h.w.produceFrame(true)
			})
		}
	})
	b.Run("DirectionalIcons", func(b *testing.B) {
		view := newView(func(*Cx) Element {
			row := Div().Row().Gap(2)
			for range 25 {
				row.Child(Icon(IconChevronForward), Icon(IconChevronBackward),
					Icon(IconChevronRight), Icon(IconEdit).MirrorInRightToLeft())
			}
			return row
		})
		h := NewHeadless(view, HeadlessOptions{Width: 1820, Height: 100, LayoutDirection: LayoutDirectionRightToLeft})
		defer h.Close()
		b.ReportAllocs()
		for b.Loop() {
			h.do(func() {
				h.w.invalidate(view)
				h.w.produceFrame(true)
			})
		}
	})
}
