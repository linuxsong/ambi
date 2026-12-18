package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// wheelProbe is a view with nested OnWheel handlers around a scroll
// container:
//
//	root
//	├─ outer (OnWheel, 300×200)
//	│  └─ list (scrolls vertically, 200×100)
//	│     ├─ inner (OnWheel, 50 high)
//	│     └─ filler (400 high)
//	├─ other (OnWheel, 300×100; showOther)
//	└─ dialog (modal; modal)
type wheelProbe struct {
	got       []string
	events    []WheelEvent
	consume   map[string]bool
	showOther bool
	modal     bool
}

func (p *wheelProbe) handler(id string) func(cx *Cx, e WheelEvent) bool {
	return func(cx *Cx, e WheelEvent) bool {
		s := fmt.Sprintf("%s %s %g,%g", id, [...]string{"move", "start", "end"}[e.Phase], e.DeltaX, e.DeltaY)
		if e.Zoom != 1 {
			s += fmt.Sprintf(" zoom %g", e.Zoom)
		}
		if e.Momentum {
			s += " momentum"
		}
		p.got = append(p.got, s)
		p.events = append(p.events, e)
		return p.consume[id]
	}
}

func (p *wheelProbe) Render(cx *Cx) Element {
	root := Div().ID("root").Column().SizeFull().Child(
		Div().ID("outer").Width(300).Height(200).Shrink(0).OnWheel(p.handler("outer")).Child(
			Div().ID("list").Column().Width(200).Height(100).OverflowYScroll().Child(
				Div().ID("inner").Height(50).Shrink(0).OnWheel(p.handler("inner")),
				Div().Height(400).Shrink(0))))
	if p.showOther {
		root.Child(Div().ID("other").Width(300).Height(100).Shrink(0).OnWheel(p.handler("other")))
	}
	if p.modal {
		root.Child(Div().ID("dialog").Modal().Absolute().Left(0).Top(320).Width(50).Height(50))
	}
	return root
}

// take returns and clears the recorded handler calls.
func (p *wheelProbe) take(h *Headless) []string {
	var got []string
	h.do(func() { got, p.got = p.got, nil })
	return got
}

func newWheelProbe(t *testing.T) (*wheelProbe, *Headless) {
	t.Helper()
	p := &wheelProbe{consume: map[string]bool{}, showOther: true}
	h := NewHeadless(p, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	return p, h
}

// wheelAt sends e at the given offset from the element's top-left corner.
func wheelAt(t *testing.T, h *Headless, id string, x, y float32, e platform.ScrollEvent) {
	t.Helper()
	b, err := h.bounds(id)
	if err != nil {
		t.Fatal(err)
	}
	e.X, e.Y = b.X+x, b.Y+y
	h.do(func() { h.w.scrollEvent(e) })
}

func listScroll(h *Headless) Point {
	var p Point
	h.do(func() { p = h.w.state("root/outer/list").scroll })
	return p
}

func wantCalls(t *testing.T, step string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got  %s\n want %s", step, strings.Join(got, "; "), strings.Join(want, "; "))
	}
}

func TestWheelRoutesInnermostFirstAfterScrollContainers(t *testing.T) {
	p, h := newWheelProbe(t)
	const inner, list = "root/outer/list/inner", "root/outer/list"

	// The innermost handler sees the whole step; the list then scrolls
	// vertically and the outer handler gets the horizontal rest.
	wheelAt(t, h, inner, 10, 10, platform.ScrollEvent{DX: 10, DY: 30, Precise: true})
	wantCalls(t, "diagonal over inner", p.take(h), "inner move 10,30", "outer move 10,0")
	if s := listScroll(h); s.Y != 30 {
		t.Fatalf("list scroll = %v, want y 30", s)
	}

	// A step the list takes entirely reaches no outer handler.
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 20})
	wantCalls(t, "vertical over list", p.take(h))
	if s := listScroll(h); s.Y != 50 {
		t.Fatalf("list scroll = %v, want y 50", s)
	}

	// At the end of the list the step passes outwards unchanged.
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 1000})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 40})
	wantCalls(t, "past the end", p.take(h), "outer move 0,40")

	// A consuming handler stops the event before the scroll container and
	// re-renders its view; one passing it on does not.
	p.consume["inner"] = true
	h.do(func() { h.w.state(list).setScroll(Point{}); h.w.markDirty() })
	renders := h.Renders()
	wheelAt(t, h, inner, 10, 10, platform.ScrollEvent{DY: 30})
	wantCalls(t, "consumed by inner", p.take(h), "inner move 0,30")
	if s := listScroll(h); s.Y != 0 {
		t.Fatalf("list scrolled to %v under a consuming handler", s)
	}
	if h.Renders() == renders {
		t.Fatal("consuming handler did not re-render its view")
	}
	p.consume["inner"] = false
	renders = h.Renders()
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: -10})
	wantCalls(t, "passed on", p.take(h), "outer move 0,-10")
	if h.Renders() != renders {
		t.Fatal("handlers returning false re-rendered their view")
	}

	// Pinches skip scroll containers and reach every handler outwards.
	wheelAt(t, h, inner, 10, 10, platform.ScrollEvent{Pinch: true, Magnify: 0.25, Phase: platform.ScrollUpdate})
	wantCalls(t, "pinch", p.take(h), "inner move 0,0 zoom 1.25", "outer move 0,0 zoom 1.25")
	wheelAt(t, h, inner, 10, 10, platform.ScrollEvent{Pinch: true, Magnify: -1, Phase: platform.ScrollUpdate})
	wantCalls(t, "degenerate pinch", p.take(h))

	// Covered by a modal: nothing outside it gets wheel events.
	update(h, p, func() { p.modal = true })
	wheelAt(t, h, inner, 10, 10, platform.ScrollEvent{DY: 30})
	wantCalls(t, "under a modal", p.take(h))
	if s := listScroll(h); s.Y != 0 {
		t.Fatalf("list scrolled to %v under a modal", s)
	}
}

func TestWheelGestureLatch(t *testing.T) {
	p, h := newWheelProbe(t)
	const list, other = "root/outer/list", "root/other"
	p.consume["outer"], p.consume["other"] = true, true

	// Gesture start and end events go through the list to the outer
	// handler; once it takes the gesture, the rest bypasses the list and
	// follows the pointer nowhere else.
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 5, Precise: true, Phase: platform.ScrollBegin})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 6, Precise: true, Phase: platform.ScrollUpdate})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{Precise: true, Phase: platform.ScrollEnd})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 7, Precise: true, Phase: platform.ScrollMomentum})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 1, Precise: true, Phase: platform.ScrollMomentumEnd})
	wantCalls(t, "latched gesture", p.take(h),
		"outer start 0,0", "outer move 0,5", "outer move 0,6", "outer end 0,0",
		"outer move 0,7 momentum", "outer move 0,1 momentum", "outer end 0,0 momentum")
	if s := listScroll(h); s.Y != 0 {
		t.Fatalf("list scrolled to %v during a latched gesture", s)
	}

	// A latched handler gets the events even when it returns false.
	p.consume["outer"] = false
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Precise: true, Phase: platform.ScrollBegin})
	wantCalls(t, "start not taken", p.take(h), "outer start 0,0")
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 8, Precise: true, Phase: platform.ScrollUpdate})
	wantCalls(t, "list scrolls when no handler took the gesture", p.take(h))
	if s := listScroll(h); s.Y != 8 {
		t.Fatalf("list scroll = %v, want y 8", s)
	}
	// Once the list scrolled, no handler takes the gesture, not even one
	// the pointer moves to.
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 1, Precise: true, Phase: platform.ScrollUpdate})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 2, Precise: true, Phase: platform.ScrollUpdate})
	wantCalls(t, "scrolled gesture", p.take(h))
	if s := listScroll(h); s.Y != 10 {
		t.Fatalf("list scroll = %v, want y 10", s)
	}

	// A gesture that has scrolled nothing can be taken midway.
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Precise: true, Phase: platform.ScrollBegin})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 1, Precise: true, Phase: platform.ScrollUpdate})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 2, Precise: true, Phase: platform.ScrollUpdate})
	wantCalls(t, "taken mid-gesture", p.take(h), "outer start 0,0", "other move 0,1", "other move 0,2")

	// A mouse wheel notch ends the latch.
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 40})
	wantCalls(t, "wheel notch after a gesture", p.take(h))
	if s := listScroll(h); s.Y != 50 {
		t.Fatalf("list scroll = %v, want y 50", s)
	}

	// Scroll and pinch gestures latch separately.
	// A pinch start with a scale step splits like a scroll start.
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{Pinch: true, Magnify: 0.25, Phase: platform.ScrollBegin})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Precise: true, Phase: platform.ScrollBegin})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Pinch: true, Magnify: 0.5, Phase: platform.ScrollUpdate})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Pinch: true, Phase: platform.ScrollEnd})
	wantCalls(t, "pinch and scroll", p.take(h), "other start 0,0", "other move 0,0 zoom 1.25", "outer start 0,0",
		"other move 0,0 zoom 1.5", "other end 0,0")

	// The latched element going away ends the latch.
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{Precise: true, Phase: platform.ScrollBegin})
	update(h, p, func() { p.showOther = false })
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 3, Precise: true, Phase: platform.ScrollUpdate})
	wantCalls(t, "latched element removed", p.take(h), "other start 0,0")
	if s := listScroll(h); s.Y != 53 {
		t.Fatalf("list scroll = %v, want y 53", s)
	}

	// So does a modal covering it.
	update(h, p, func() { p.showOther = true })
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{Precise: true, Phase: platform.ScrollBegin})
	update(h, p, func() { p.modal = true })
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 4, Precise: true, Phase: platform.ScrollUpdate})
	wantCalls(t, "latched element covered", p.take(h), "other start 0,0")
	noErrors(t, h)
}

func TestWheelModalOpenedDuringDispatch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		phase   platform.ScrollPhase
		consume bool
	}{
		{"begin", platform.ScrollBegin, false},
		{"consumed begin", platform.ScrollBegin, true},
		{"move", platform.ScrollUpdate, false},
		{"end with delta", platform.ScrollEnd, false},
		{"notch", platform.ScrollNoPhase, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var inner, outer int
			v := newView(func(*Cx) Element {
				return Div().ID("list").Column().Width(160).Height(100).OverflowYScroll().
					OnWheel(func(*Cx, WheelEvent) bool { outer++; return false }).
					Child(Div().ID("item").Height(400).Shrink(0).OnWheel(func(cx *Cx, _ WheelEvent) bool {
						inner++
						if inner == 1 {
							cx.App().OpenWindow(WindowOptions{Parent: cx.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow}, emptyView())
						}
						return tc.consume
					}))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 100, verifyIncremental: true})
			defer h.Close()
			wheelAt(t, h, "list/item", 10, 10, platform.ScrollEvent{DY: 30, Precise: true, Phase: tc.phase})
			wheelAt(t, h, "list/item", 10, 10, platform.ScrollEvent{DY: 30, Precise: true, Phase: platform.ScrollMomentum})
			var offset float32
			var latch string
			h.do(func() {
				offset = h.w.state("list").scroll.Y
				latch = h.w.interact.wheelLatch[gestureScroll]
			})
			if !h.Blocked() || inner != 1 || outer != 0 || offset != 0 || latch != "" {
				t.Fatalf("blocked=%v handlers=(%d,%d) offset=%v latch=%q", h.Blocked(), inner, outer, offset, latch)
			}
			noErrors(t, h)
		})
	}
}

// No handler takes a trackpad scroll that has scrolled the list: handlers
// further out get neither the sideways rest of a diagonal swipe nor what
// is left at the end of the list, momentum included, and consuming its
// WheelEnd does not latch it. A gesture starting at the end of the list
// passes outwards as before.
func TestWheelHandlersDoNotTakeScrolledGestures(t *testing.T) {
	p, h := newWheelProbe(t)
	const list = "root/outer/list"
	step := func(dx, dy float32, phase platform.ScrollPhase) platform.ScrollEvent {
		return platform.ScrollEvent{DX: dx, DY: dy, Precise: true, Phase: phase}
	}
	wheelAt(t, h, list, 10, 90, step(0, 0, platform.ScrollBegin))
	wheelAt(t, h, list, 10, 90, step(3, 10, platform.ScrollUpdate))
	wheelAt(t, h, list, 10, 90, step(2, 0, platform.ScrollUpdate))
	p.consume["outer"] = true
	wheelAt(t, h, list, 10, 90, step(0, 1000, platform.ScrollUpdate))
	wheelAt(t, h, list, 10, 90, step(0, 0, platform.ScrollEnd))
	wheelAt(t, h, list, 10, 90, step(1, 5, platform.ScrollMomentum))
	wheelAt(t, h, list, 10, 90, step(0, -50, platform.ScrollMomentum))
	wheelAt(t, h, list, 10, 90, step(0, 0, platform.ScrollMomentumEnd))
	wantCalls(t, "gesture that scrolled the list", p.take(h), "outer start 0,0", "outer end 0,0", "outer end 0,0 momentum")
	if s := listScroll(h); s.Y != 300 {
		t.Fatalf("list scroll = %v, want y 300 (the end, 350, less 50)", s)
	}

	// At the end of the list a new gesture reaches the outer handler, which
	// takes it, even back the way the list could scroll.
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 1000})
	p.consume["outer"] = false
	wheelAt(t, h, list, 10, 90, step(0, 0, platform.ScrollBegin))
	p.consume["outer"] = true
	wheelAt(t, h, list, 10, 90, step(0, 10, platform.ScrollUpdate))
	wheelAt(t, h, list, 10, 90, step(0, -20, platform.ScrollUpdate))
	wantCalls(t, "gesture from the end of the list", p.take(h), "outer start 0,0", "outer move 0,10", "outer move 0,-20")
	if s := listScroll(h); s.Y != 350 {
		t.Fatalf("list scroll = %v, want y 350", s)
	}
	noErrors(t, h)
}

func TestWheelEventGeometry(t *testing.T) {
	var got WheelEvent
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Div().ID("pad").Margin(20).Width(100).Height(60).
			OnWheel(func(cx *Cx, e WheelEvent) bool { got = e; return true }))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() { h.w.scrollEvent(platform.ScrollEvent{X: 30, Y: 45, DY: 40, Mods: platform.Modifiers(ModCtrl)}) })
	want := WheelEvent{X: 30, Y: 45, LocalX: 10, LocalY: 25, Width: 100, Height: 60, DeltaY: 40, Zoom: 1, Mods: ModCtrl}
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestWheelUsesPresentedScale(t *testing.T) {
	var got []Rect
	h := headless(t, newView(func(*Cx) Element {
		return Div().SizeFull().Child(Div().ID("pad").Width(101).Height(61).
			OnWheel(func(_ *Cx, e WheelEvent) bool {
				got = append(got, Rect{e.LocalX, e.LocalY, e.Width, e.Height})
				return true
			}))
	}))
	h.do(func() {
		ph := (*platformHandler)(h.w)
		ph.Resized(400, 300, 1.25)
		ph.Scroll(platform.ScrollEvent{X: 100.875, Y: 60.875, DY: 40})
		ph.Frame(platform.FrameInfo{})
		ph.Scroll(platform.ScrollEvent{X: 100.75, Y: 60.75, DY: 40})
	})
	noErrors(t, h)
	if want := []Rect{{100.875, 60.875, 101, 61}, {100.75, 60.75, 100.8, 60.8}}; !slices.Equal(got, want) {
		t.Fatalf("wheel local geometry = %v, want %v", got, want)
	}
}

func TestWheelHandlerNeedsID(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Div().OnWheel(func(cx *Cx, e WheelEvent) bool { return true }))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100})
	defer h.Close()
	if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "needs an ID") {
		t.Fatalf("errors = %v", errs)
	}
}

func TestWheelMomentumInterruptedLatchReset(t *testing.T) {
	p, h := newWheelProbe(t)
	const list, other = "root/outer/list", "root/other"
	p.consume["outer"], p.consume["other"] = true, true

	// Hand 1 latches onto outer, enters momentum over other, then is interrupted
	// by a new ScrollBegin over other (ScrollMomentumEnd immediately before ScrollBegin).
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 4, Precise: true, Phase: platform.ScrollBegin})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Precise: true, Phase: platform.ScrollEnd})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 6, Precise: true, Phase: platform.ScrollMomentum})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{Precise: true, Phase: platform.ScrollMomentumEnd})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 9, Precise: true, Phase: platform.ScrollBegin})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{Precise: true, Phase: platform.ScrollEnd})
	wantCalls(t, "latched momentum interrupted by new gesture", p.take(h),
		"outer start 0,0", "outer move 0,4", "outer end 0,0",
		"outer move 0,6 momentum", "outer end 0,0 momentum",
		"other start 0,0", "other move 0,9", "other end 0,0")

	// A gesture that scrolled the list resets wheelScrolled when interrupted by
	// ScrollMomentumEnd + ScrollBegin so the next gesture can latch onto outer.
	p.consume["outer"] = false
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 20, Precise: true, Phase: platform.ScrollBegin})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Precise: true, Phase: platform.ScrollEnd})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 10, Precise: true, Phase: platform.ScrollMomentum})
	p.consume["outer"] = true
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 15, Precise: true, Phase: platform.ScrollMomentum})
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{Precise: true, Phase: platform.ScrollMomentumEnd})
	p.take(h)
	wheelAt(t, h, list, 10, 90, platform.ScrollEvent{DY: 7, Precise: true, Phase: platform.ScrollBegin})
	wheelAt(t, h, other, 10, 10, platform.ScrollEvent{DY: 5, Precise: true, Phase: platform.ScrollUpdate})
	wantCalls(t, "scrolled momentum interrupted resets wheelScrolled", p.take(h),
		"outer start 0,0", "outer move 0,7", "outer move 0,5")
	if s := listScroll(h); s.Y != 45 {
		t.Fatalf("list scroll = %v, want 45 (second gesture consumed by outer)", s)
	}
	noErrors(t, h)
}

func TestWheelHeadlessPhasesMomentumAndZoom(t *testing.T) {
	type record struct {
		phase    WheelPhase
		dx, dy   float32
		zoom     float32
		precise  bool
		momentum bool
		mods     Modifiers
	}
	var got []record
	consumeHandler := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Width(420).Height(220).Child(
			Div().ID("hscroll").Row().Width(240).Height(160).Shrink(0).OverflowXScroll().Child(
				Div().ID("vscroll").Column().Width(180).Height(120).Shrink(0).OverflowYScroll().
					OnWheel(func(cx *Cx, e WheelEvent) bool {
						got = append(got, record{
							phase:    e.Phase,
							dx:       e.DeltaX,
							dy:       e.DeltaY,
							zoom:     e.Zoom,
							precise:  e.Precise,
							momentum: e.Momentum,
							mods:     e.Mods,
						})
						return consumeHandler
					}).
					Child(Div().Width(420).Height(400).Shrink(0)),
				Div().Width(200).Height(120).Shrink(0),
			),
			Div().ID("pad").Width(160).Height(160).Shrink(0).
				OnWheel(func(cx *Cx, e WheelEvent) bool {
					got = append(got, record{
						phase:    e.Phase,
						dx:       e.DeltaX,
						dy:       e.DeltaY,
						zoom:     e.Zoom,
						precise:  e.Precise,
						momentum: e.Momentum,
						mods:     e.Mods,
					})
					return consumeHandler
				}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 220, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Keep the pointer fixed inside the viewport overlap so scrolled content does
	// not move the test point out of hscroll/vscroll.
	injectAt := func(x, y float32, e platform.ScrollEvent) {
		e.X, e.Y = x, y
		h.do(func() { h.w.scrollEvent(e) })
	}
	inject := func(e platform.ScrollEvent) { injectAt(40, 40, e) }

	// 1. Diagonal trackpad scroll + momentum across nested vertical/horizontal scroll
	// containers: scroll containers absorb all deltas and block WheelMove from
	// reaching handlers, while gesture edges still pass with Precise=true.
	inject(platform.ScrollEvent{DX: 12, DY: 30, Precise: true, Phase: platform.ScrollBegin})
	inject(platform.ScrollEvent{DX: 8, DY: 15, Precise: true, Phase: platform.ScrollUpdate})
	inject(platform.ScrollEvent{Precise: true, Phase: platform.ScrollEnd})
	inject(platform.ScrollEvent{DX: 10, DY: 20, Precise: true, Phase: platform.ScrollMomentum})
	inject(platform.ScrollEvent{Precise: true, Phase: platform.ScrollMomentumEnd})

	wantEdges := []record{
		{phase: WheelStart, zoom: 1, precise: true},
		{phase: WheelEnd, zoom: 1, precise: true},
		{phase: WheelEnd, zoom: 1, precise: true, momentum: true},
	}
	if !slices.Equal(got, wantEdges) {
		t.Fatalf("scroll container edges:\n got  %+v\n want %+v", got, wantEdges)
	}
	var vx, vy, hx float32
	h.do(func() {
		vx = h.w.state("root/hscroll/vscroll").scroll.X
		vy = h.w.state("root/hscroll/vscroll").scroll.Y
		hx = h.w.state("root/hscroll").scroll.X
	})
	if vx != 0 || vy != 65 || hx != 30 {
		t.Fatalf("nested scroll offsets = (vx=%v, vy=%v, hx=%v), want (0, 65, 30)", vx, vy, hx)
	}

	// 2. Consuming handler on a non-scroll-container view receives full phase, delta,
	// momentum, Precise, and Mods, including trailing deltas on ScrollMomentumEnd,
	// and mouse wheel keeps Precise=false.
	got = nil
	consumeHandler = true
	injectAt(300, 40, platform.ScrollEvent{DX: 12, DY: 30, Precise: true, Phase: platform.ScrollBegin})
	injectAt(300, 40, platform.ScrollEvent{DX: 8, DY: 15, Precise: true, Phase: platform.ScrollUpdate})
	injectAt(300, 40, platform.ScrollEvent{Precise: true, Phase: platform.ScrollEnd})
	injectAt(300, 40, platform.ScrollEvent{DX: 10, DY: 20, Precise: true, Phase: platform.ScrollMomentum})
	injectAt(300, 40, platform.ScrollEvent{DX: 3, DY: 4, Precise: true, Phase: platform.ScrollMomentumEnd})
	injectAt(300, 40, platform.ScrollEvent{DY: 40, Precise: false, Phase: platform.ScrollNoPhase, Mods: platform.Modifiers(ModCtrl)})

	wantFull := []record{
		{phase: WheelStart, zoom: 1, precise: true},
		{phase: WheelMove, dx: 12, dy: 30, zoom: 1, precise: true},
		{phase: WheelMove, dx: 8, dy: 15, zoom: 1, precise: true},
		{phase: WheelEnd, zoom: 1, precise: true},
		{phase: WheelMove, dx: 10, dy: 20, zoom: 1, precise: true, momentum: true},
		{phase: WheelMove, dx: 3, dy: 4, zoom: 1, precise: true, momentum: true},
		{phase: WheelEnd, zoom: 1, precise: true, momentum: true},
		{phase: WheelMove, dy: 40, zoom: 1, precise: false, mods: ModCtrl},
	}
	if !slices.Equal(got, wantFull) {
		t.Fatalf("full handler sequence:\n got  %+v\n want %+v", got, wantFull)
	}

	// 3. Pinch zoom bypasses scroll containers (even when handler does not consume),
	// forces DeltaX=DeltaY=0 and Precise=true, maps Zoom=1+Magnify, and drops
	// degenerate Magnify <= -1 / NaN / +Inf values.
	got = nil
	consumeHandler = false
	inject(platform.ScrollEvent{Pinch: true, Magnify: 0.25, DX: 99, DY: 99, Precise: false, Phase: platform.ScrollBegin})
	inject(platform.ScrollEvent{Pinch: true, Magnify: -0.2, Phase: platform.ScrollUpdate})
	inject(platform.ScrollEvent{Pinch: true, Magnify: 0, Phase: platform.ScrollUpdate})
	inject(platform.ScrollEvent{Pinch: true, Magnify: -1, Phase: platform.ScrollUpdate})
	inject(platform.ScrollEvent{Pinch: true, Magnify: -1.5, Phase: platform.ScrollUpdate})
	inject(platform.ScrollEvent{Pinch: true, Magnify: float32(math.NaN()), Phase: platform.ScrollUpdate})
	inject(platform.ScrollEvent{Pinch: true, Magnify: float32(math.Inf(1)), Phase: platform.ScrollUpdate})
	inject(platform.ScrollEvent{Pinch: true, Phase: platform.ScrollEnd})

	wantPinch := []record{
		{phase: WheelStart, zoom: 1, precise: true},
		{phase: WheelMove, zoom: 1.25, precise: true},
		{phase: WheelMove, zoom: 0.8, precise: true},
		{phase: WheelMove, zoom: 1, precise: true},
		{phase: WheelEnd, zoom: 1, precise: true},
	}
	if !slices.Equal(got, wantPinch) {
		t.Fatalf("pinch sequence:\n got  %+v\n want %+v", got, wantPinch)
	}
	h.do(func() {
		vx = h.w.state("root/hscroll/vscroll").scroll.X
		vy = h.w.state("root/hscroll/vscroll").scroll.Y
		hx = h.w.state("root/hscroll").scroll.X
	})
	if vx != 0 || vy != 65 || hx != 30 {
		t.Fatalf("scroll offsets changed during pinch/consumed handler: (%v, %v, %v)", vx, vy, hx)
	}
	noErrors(t, h)
}

func TestWebViewWheelMomentumStaysWithOriginalInstance(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	script := "first"
	v := newView(func(*Cx) Element {
		return Div().Child(WebView("web").Width(100).Height(100).Script(script))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 150, compositedHost: cw})
	defer h.Close()
	step := func(phase platform.ScrollPhase, x float32) {
		h.do(func() {
			h.w.scrollEvent(platform.ScrollEvent{X: x, Y: 30, DY: 5, Precise: true, Phase: phase})
		})
	}
	step(platform.ScrollBegin, 30)
	step(platform.ScrollEnd, 30)
	step(platform.ScrollMomentum, 150)
	h.do(func() {
		if len(cw.scrolls) != 3 || cw.scrolls[2].ev.Phase != platform.ScrollMomentum {
			t.Errorf("momentum left the original host: %v", cw.scrolls)
		}
		cw.resetForwarded()
	})
	update(h, v, func() { script = "second" })
	step(platform.ScrollMomentum, 30)
	step(platform.ScrollMomentumEnd, 30)
	step(platform.ScrollBegin, 30)
	step(platform.ScrollEnd, 30)
	update(h, v, func() { script = "third" })
	step(platform.ScrollMomentum, 30)
	step(platform.ScrollMomentumEnd, 30)
	step(platform.ScrollNoPhase, 30)
	h.do(func() {
		if len(cw.scrolls) != 3 || cw.scrolls[0].ev.Phase != platform.ScrollBegin ||
			cw.scrolls[1].ev.Phase != platform.ScrollEnd || cw.scrolls[2].ev.Phase != platform.ScrollNoPhase {
			t.Errorf("scrolls across host replacement = %v", cw.scrolls)
		}
	})
	noErrors(t, h)
}
