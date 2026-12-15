package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type dndList struct {
	items   []string
	clicks  int
	log     []string
	scrolls bool
}

func (l *dndList) Render(cx *Cx) Element {
	col := Div().ID("col").Column().Width(200).
		OnDrop(func(cx *Cx, e DropEvent) { l.log = append(l.log, fmt.Sprintf("end<-%v", e.Data)) })
	if l.scrolls {
		col.Height(100).OverflowYScroll()
	}
	for i, it := range l.items {
		col.Child(Div().ID(it).Height(30).Shrink(0).
			Draggable(i).
			OnClick(func(cx *Cx) { l.clicks++ }).
			DraggingStyle(func(s *Style) { s.Opacity(0.4) }).
			DragOverStyle(func(s *Style) { s.Background(RGB(0xff0000)) }).
			OnDrop(func(cx *Cx, e DropEvent) {
				l.log = append(l.log, fmt.Sprintf("%s<-%v@%.0f/%.0f %s", it, e.Data, e.Y, e.Height, e.Source))
			}).
			Child(Button("x", "x").OnClick(func(cx *Cx) { l.clicks += 100 })))
	}
	return Div().ID("root").Child(col)
}

func TestDragAndDrop(t *testing.T) {
	l := &dndList{items: []string{"a", "b", "c"}}
	h := NewHeadless(l, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()

	// Mid-drag: the source and the target show their styles.
	if err := h.StartDrag("root/col/a"); err != nil {
		t.Fatal(err)
	}
	if err := h.DragOverAt("root/col/c", 10, 5); err != nil {
		t.Fatal(err)
	}
	var srcOpacity float32
	var overBg Color
	h.do(func() {
		srcOpacity = h.w.presented.byID.get("root/col/a").style.opacity
		overBg = h.w.presented.byID.get("root/col/c").style.bg
	})
	if srcOpacity != 0.4 || overBg != RGB(0xff0000) {
		t.Fatalf("mid-drag styles: source opacity %v, target bg %v", srcOpacity, overBg)
	}
	h.Drop()
	if strings.Join(l.log, ",") != "c<-0@5/30 root/col/a" || l.clicks != 0 {
		t.Fatalf("log %v clicks %d", l.log, l.clicks)
	}
	h.do(func() { overBg = h.w.presented.byID.get("root/col/c").style.bg })
	if overBg == RGB(0xff0000) {
		t.Fatal("drag-over style stays after the drop")
	}

	// Starting on a button inside the source still drags and clicks nothing;
	// released over the source itself, nothing is dropped.
	l.log = nil
	if err := h.DragTo("root/col/b/x", "root/col/b"); err != nil {
		t.Fatal(err)
	}
	if len(l.log) != 0 || l.clicks != 0 {
		t.Fatalf("drop on itself: log %v clicks %d", l.log, l.clicks)
	}
	// Below the items, the column receives it.
	if err := h.StartDrag("root/col/b/x"); err != nil {
		t.Fatal(err)
	}
	h.DragOverAt("root/col", 100, 150)
	h.Drop()
	if strings.Join(l.log, ",") != "end<-1" || l.clicks != 0 {
		t.Fatalf("log %v clicks %d", l.log, l.clicks)
	}

	// Escape cancels; a plain click still clicks.
	l.log = nil
	if err := h.StartDrag("root/col/c"); err != nil {
		t.Fatal(err)
	}
	h.DragOver("root/col/a")
	h.Press("escape")
	h.Drop()
	if len(l.log) != 0 {
		t.Fatalf("cancelled drag dropped: %v", l.log)
	}
	if err := h.Click("root/col/c"); err != nil || l.clicks != 1 {
		t.Fatalf("click after drag: %v clicks %d", err, l.clicks)
	}
	if err := h.StartDrag("root/col"); err == nil {
		t.Fatal("StartDrag outside a Draggable should fail")
	}
}

func TestDragAutoScroll(t *testing.T) {
	l := &dndList{scrolls: true}
	for i := 0; i < 20; i++ {
		l.items = append(l.items, fmt.Sprint("i", i))
	}
	h := NewHeadless(l, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	if err := h.StartDrag("root/col/i0"); err != nil {
		t.Fatal(err)
	}
	if err := h.DragOverAt("root/col", 100, 98); err != nil { // near the bottom edge
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		h.Advance(50 * time.Millisecond)
	}
	var y float32
	h.do(func() { y = h.w.states["root/col"].scroll.Y })
	if y < 100 {
		t.Fatalf("auto-scrolled %v px", y)
	}
	h.Drop()
}

func TestDragOverEvents(t *testing.T) {
	var log []string
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Width(200)
		for _, id := range []string{"a", "b"} {
			col.Child(Div().ID(id).Height(40).Shrink(0).Draggable(id).
				OnDrop(func(cx *Cx, e DropEvent) { log = append(log, "drop "+id) }).
				OnDragOver(func(cx *Cx, e DropEvent) {
					if e.Leave {
						log = append(log, "leave "+id)
					} else {
						log = append(log, fmt.Sprintf("over %s %v %.0f", id, e.Data, e.Y))
					}
				}))
		}
		return Div().ID("root").Child(col)
	})
	h := headless(t, v)
	h.StartDrag("root/col/a")
	h.DragOverAt("root/col/b", 5, 10)
	h.DragOverAt("root/col/b", 5, 30)
	h.DragOver("root/col/a") // back over the source: leaves b
	h.DragOverAt("root/col/b", 5, 20)
	h.Drop()
	want := "over b a 10,over b a 30,leave b,over b a 20,leave b,drop b"
	if got := strings.Join(log, ","); got != want {
		t.Fatalf("events\n got %s\nwant %s", got, want)
	}
}

// Released without moving after auto-scroll, the drop goes to the element
// now under the pointer, not to the one it was over before scrolling.
func TestDropAfterAutoScrollHitsCurrentTarget(t *testing.T) {
	l := &dndList{scrolls: true}
	for i := 0; i < 20; i++ {
		l.items = append(l.items, fmt.Sprint("i", i))
	}
	h := NewHeadless(l, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	if err := h.StartDrag("root/col/i0"); err != nil {
		t.Fatal(err)
	}
	if err := h.DragOverAt("root/col", 100, 98); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		h.Advance(50 * time.Millisecond)
	}
	var under string
	h.do(func() {
		for n := h.w.presented.hitTest(h.w.interact.pointerPos); n != nil; n = h.w.presented.parent(n) {
			if n.onDrop != nil {
				under = n.id
				break
			}
		}
	})
	h.Drop()
	if len(l.log) != 1 || !strings.HasPrefix(l.log[0], strings.TrimPrefix(under, "root/col/")+"<-") {
		t.Fatalf("dropped %v, pointer is over %s", l.log, under)
	}
	var y float32
	if _, err := fmt.Sscanf(l.log[0][strings.Index(l.log[0], "@")+1:], "%f", &y); err != nil || y < 0 || y > 30 {
		t.Fatalf("drop Y %v outside the target (%v)", y, l.log)
	}
}

// A disabled Draggable (or one inside a disabled container) does not drag.
func TestDisabledDraggableDoesNotDrag(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Disabled(true).Child(Div().ID("a").Width(100).Height(40).Draggable(1))
	})
	h := headless(t, v)
	if err := h.StartDrag("root/a"); err == nil {
		t.Fatal("dragged a disabled element")
	}
}

func TestDragRechecksArmedSource(t *testing.T) {
	for _, mode := range []string{"revoked", "disabled", "hidden", "clipped", "modal"} {
		t.Run(mode, func(t *testing.T) {
			var changed bool
			var drops int
			v := newView(func(*Cx) Element {
				src := Div().ID("src").Width(100).Height(40).
					Disabled(changed && mode == "disabled").Hidden(changed && mode == "hidden")
				if !changed || mode != "revoked" {
					src.Draggable("stale")
				}
				if changed && mode == "clipped" {
					src.MarginTop(50)
				}
				root := Div().ID("root").Column().Child(
					Div().Height(40).OverflowHidden().Child(src),
					Div().ID("dst").Height(60).OnDrop(func(*Cx, DropEvent) { drops++ }))
				if changed && mode == "modal" {
					root.Child(Div().ID("dialog").Modal().Absolute().Top(120).Width(50).Height(50))
				}
				return root
			})
			h := headless(t, v)
			h.PressAt(10, 10)
			h.do(func() {
				if d := h.w.interact.dnd; d == nil || d.active {
					t.Error("press did not arm a drag")
				}
			})
			update(h, v, func() { changed = true })
			h.MoveAt(10, 60)
			h.do(func() {
				if h.w.interact.dnd != nil {
					t.Error("source still armed or active after invalidation")
				}
			})
			h.Drop()
			if drops != 0 {
				t.Fatalf("delivered %d drops after source invalidation", drops)
			}
			noErrors(t, h)
		})
	}
}

func TestDragAutoScrollRefreshesStationaryHover(t *testing.T) {
	for _, external := range []bool{false, true} {
		t.Run(fmt.Sprintf("external=%t", external), func(t *testing.T) {
			type event struct {
				id    string
				y     float32
				leave bool
			}
			var events []event
			var dropped event
			v := newView(func(*Cx) Element {
				col := Div().ID("col").Width(200).Height(100).Column().OverflowYScroll()
				for i := range 6 {
					key := fmt.Sprint("row", i)
					id := "col/" + key
					col.Child(Div().ID(key).Height(30).Shrink(0).Draggable(key).
						DragOverStyle(func(s *Style) { s.Background(red) }).
						OnDragOver(func(_ *Cx, e DropEvent) {
							events = append(events, event{id, e.Y, e.Leave})
						}).
						OnDrop(func(_ *Cx, e DropEvent) { dropped = event{id, e.Y, false} }).
						OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
							events = append(events, event{id, e.Y, e.Leave})
							return DropCopy
						}).
						OnExternalDrop(DataFormatText, func(_ *Cx, e ExternalDropEvent) bool {
							dropped = event{id, e.Y, false}
							return true
						}))
				}
				return Div().Child(col)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			p := Point{100, 98}
			if external {
				if op := h.DragExternalAt(p.X, p.Y, DataFormatText, DropCopy); op != DropCopy {
					t.Fatalf("initial operation = %v", op)
				}
			} else {
				if err := h.StartDrag("col/row0"); err != nil {
					t.Fatal(err)
				}
				h.MoveAt(p.X, p.Y)
			}
			// A short step moves within one row, then two longer steps
			// cross rows and reach the end. No more pointer moves occur.
			want := event{"col/row3", 8, false}
			if len(events) != 1 || events[0] != want {
				t.Fatalf("initial events = %v", events)
			}
			for _, ms := range []time.Duration{10, 50, 50} {
				events = nil
				previous := want.id
				h.Advance(ms * time.Millisecond)
				h.do(func() {
					f := h.w.presented
					n := f.hitTest(p)
					want = event{n.id, f.local(n, p).Y, false}
					if h.w.interact.dnd.over != n.id || f.effectiveStyle(n).bg != red {
						t.Errorf("over=%q, pointer hits %q with color %v", h.w.interact.dnd.over, n.id, f.effectiveStyle(n).bg)
					}
					if previous != n.id && f.effectiveStyle(f.byID.get(previous)).bg == red {
						t.Errorf("previous target %q is still highlighted", previous)
					}
				})
				if previous != want.id {
					if len(events) != 2 || !events[0].leave || events[0].id != previous {
						t.Fatalf("missing leave for %q: %v", previous, events)
					}
					events = events[1:]
				}
				if len(events) != 1 || events[0] != want {
					t.Fatalf("stationary hover = %v, want %v", events, want)
				}
			}
			h.do(func() {
				if h.w.autoScrolling() {
					t.Error("stationary hover restarted scrolling at the end")
				}
			})
			if external {
				h.DropExternalAt(p.X, p.Y, TextPackage("test"))
			} else {
				h.Drop()
			}
			if dropped != want {
				t.Fatalf("drop = %v, want last hover %v", dropped, want)
			}
			noErrors(t, h)
		})
	}
}

// One scroll step can exceed a short virtual viewport and its overscan.
func TestDragAutoScrollLeavesUnloadedTarget(t *testing.T) {
	keys := make([]string, 50)
	for i := range keys {
		keys[i] = fmt.Sprint("k", i)
	}
	for _, external := range []bool{false, true} {
		t.Run(fmt.Sprintf("external=%t", external), func(t *testing.T) {
			var log []string
			v := newView(func(*Cx) Element {
				return Div().Column().Child(
					List("list", Slice(keys, func(k string) string { return k }), func(_ *Cx, k string, _ int) Element {
						return Div().ID("card").Height(5).Draggable(k).
							OnDrop(func(*Cx, DropEvent) {}).
							OnDragOver(func(_ *Cx, e DropEvent) { log = append(log, fmt.Sprint(k, "/", e.Leave)) }).
							OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }).
							OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
								log = append(log, fmt.Sprint(k, "/", e.Leave))
								return DropCopy
							})
					}).RowHeight(5).Width(160).Height(20))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 80, ManualClock: true})
			defer h.Close()
			if external {
				h.DragExternalAt(80, 19, DataFormatText, DropCopy)
			} else {
				h.PressAt(80, 2)
				h.MoveAt(80, 19)
			}
			h.Advance(50 * time.Millisecond)
			h.do(func() {
				if h.w.presented.byID.get("list/k3/card") != nil {
					t.Error("test did not unload the previous target")
				}
			})
			if len(log) != 3 || log[0] != "k3/false" || log[1] != "k3/true" || log[2] == log[0] {
				t.Fatalf("missing hover transition: %v", log)
			}
			noErrors(t, h)
		})
	}
}

// Auto-scrolling a virtualized List takes the dragged row out of the built
// rows; the drag goes on and drops.
func TestDragListRowPastVirtualization(t *testing.T) {
	keys := make([]string, 100)
	for i := range keys {
		keys[i] = fmt.Sprint("k", i)
	}
	var drops []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(keys, func(k string) string { return k }), func(cx *Cx, k string, i int) Element {
				return Div().ID("card").Height(30).Draggable(k).
					OnDrop(func(cx *Cx, e DropEvent) { drops = append(drops, fmt.Sprint(e.Data, "->", k)) })
			}).RowHeight(30).Width(200).Height(100))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	if err := h.StartDrag("root/list/k0/card"); err != nil {
		t.Fatal(err)
	}
	if err := h.DragOverAt("root/list", 100, 98); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		h.Advance(50 * time.Millisecond)
	}
	h.do(func() {
		if h.w.presented.byID.get("root/list/k0/card") != nil || h.w.interact.dnd == nil || !h.w.interact.dnd.active {
			t.Error("active drag did not outlive its virtualized source")
		}
	})
	h.Drop()
	if len(drops) != 1 || !strings.HasPrefix(drops[0], "k0->") || drops[0] == "k0->k0" {
		t.Fatalf("drops %v", drops)
	}
	noErrors(t, h)
}

func TestDragPreviewKeepsGrabPointAcrossReflowAndScroll(t *testing.T) {
	var gap float32
	v := newView(func(*Cx) Element {
		return Div().Child(Div().ID("col").Column().Width(200).Height(140).OverflowYScroll().Child(
			Div().Height(gap).Shrink(0),
			Div().ID("src").Height(30).Shrink(0).Background(red).Draggable(1).
				AnimateLayout().Transition(100*time.Millisecond).Ease(Linear),
			Div().Height(200).Shrink(0),
		))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, ManualClock: true})
	defer h.Close()
	h.PressAt(12, 5)
	h.MoveAt(100, 75)
	check := func(y float32) {
		t.Helper()
		var preview Rect
		h.do(func() { preview = h.w.presented.dragPreview })
		if preview != (Rect{88, 70, 200, 30}) {
			t.Errorf("drag preview = %v, want origin (88,70)", preview)
		}
		if qs := quads(h, red); len(qs) != 2 || qs[0].Bounds.Y != y || qs[1].Bounds.X != 88 || qs[1].Bounds.Y != 70 {
			t.Errorf("source and preview after source moved to y=%g: %+v", y, qs)
		}
	}
	check(0)
	update(h, v, func() { gap = 30 })
	check(0) // The layout moved but the source has just started gliding.
	h.Advance(100 * time.Millisecond)
	check(30)
	testScrollTo(h, v, "col", 20, ScrollOptions{})
	check(10)
	h.Drop()
	if q := quadOf(t, h, red); q.Bounds.X != 88 || q.Bounds.Y != 70 {
		t.Errorf("return glide started at %v, want the preview's origin", q.Bounds)
	}
	noErrors(t, h)
}

func TestDragOverSwitchRequestFrameCloseBeforeNewTarget(t *testing.T) {
	var seq []string
	var bOverCount int
	armClose := false
	var win *Window
	plat := &pcTestPlatform{
		onRequestFrame: func() {
			if armClose {
				armClose = false
				win.Close()
			}
		},
	}
	app := newApp(plat, pcTestFonts(t))
	app.SetQuitOnLastWindowClosed(false)
	defer app.shutdown()

	win = app.OpenWindow(WindowOptions{
		Width:    240,
		Height:   200,
		OnClosed: func() { seq = append(seq, "onClosed") },
	}, newView(func(*Cx) Element {
		return Div().ID("root").Column().Size(240).Child(
			Div().ID("src").Width(200).Height(50).Draggable("item"),
			Div().ID("a").Width(200).Height(60).
				DragOverStyle(func(s *Style) { s.Background(RGB(0x112233)) }).
				OnDragOver(func(_ *Cx, e DropEvent) {
					if e.Leave {
						seq = append(seq, "leave:a")
					} else {
						seq = append(seq, "over:a")
					}
				}).
				OnDrop(func(*Cx, DropEvent) {}),
			Div().ID("b").Width(200).Height(60).
				DragOverStyle(func(s *Style) { s.Background(RGB(0x445566)) }).
				OnDragOver(func(*Cx, DropEvent) {
					bOverCount++
					seq = append(seq, "over:b")
				}).
				OnDrop(func(*Cx, DropEvent) {}),
		)
	}))
	win.rt.produceFrame(true)

	srcPt := win.rt.presentedNode("root/src").bounds.Center()
	aPt := win.rt.presentedNode("root/a").bounds.Center()
	bPt := win.rt.presentedNode("root/b").bounds.Center()

	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: srcPt.X, Y: srcPt.Y})
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: srcPt.X, Y: srcPt.Y, Clicks: 1})
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: aPt.X, Y: aPt.Y})
	win.rt.produceFrame(true)

	seq = nil
	armClose = true
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bPt.X, Y: bPt.Y})

	want := []string{"leave:a", "onClosed"}
	if !slices.Equal(seq, want) || bOverCount != 0 {
		t.Fatalf("switch close order = %v bOver=%d, want %v / 0", seq, bOverCount, want)
	}
	if bSt := win.rt.states["root/b"]; bSt != nil && bSt.dragOver {
		t.Fatal("target b left dragOver=true after switch close")
	}
}

func TestDragReleaseDoesNotCancelReentrantReplacementSession(t *testing.T) {
	var aDrops, bLeaves, bOverCount int
	var armSwap, injected bool
	var h *Headless
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Size(240).Child(
			Div().ID("src").Width(200).Height(50).Draggable("item"),
			Div().ID("a").Width(200).Height(60).
				OnDragOver(func(_ *Cx, e DropEvent) {
					if !e.Leave && armSwap && !injected {
						injected = true
						bPt := h.w.presentedNode("root/b").bounds.Center()
						h.w.externalDragMove(bPt, DataFormatText, DropCopy)
					}
				}).
				OnDrop(func(*Cx, DropEvent) { aDrops++ }),
			Div().ID("b").Width(200).Height(60).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						bLeaves++
						return DropNone
					}
					bOverCount++
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
		)
	})
	h = headless(t, v)

	h.do(func() {
		srcPt := h.w.presentedNode("root/src").bounds.Center()
		aPt := h.w.presentedNode("root/a").bounds.Center()
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: srcPt.X, Y: srcPt.Y, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: aPt.X, Y: aPt.Y})
		if h.w.interact.dnd == nil || h.w.interact.dnd.external || !h.w.interact.dnd.active || h.w.interact.dnd.over != "root/a" {
			t.Fatalf("expected active internal drag over root/a before release: %+v", h.w.interact.dnd)
		}
		armSwap = true
		// Release triggers dragMove -> OnDragOver on a -> swaps to external drag on b.
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: aPt.X + 4, Y: aPt.Y})

		if !injected {
			t.Fatal("expected OnDragOver during dragRelease to inject external drag")
		}
		if h.w.interact.dnd == nil || !h.w.interact.dnd.external || h.w.interact.dnd.over != "root/b" {
			t.Fatalf("old dragRelease canceled replacement external session: %+v", h.w.interact.dnd)
		}
		if aDrops != 0 || bLeaves != 0 || bOverCount != 1 || !h.w.states["root/b"].dragOver {
			t.Fatalf("unexpected drop/leave on replacement: aDrops=%d bLeaves=%d bOver=%d bSt=%+v",
				aDrops, bLeaves, bOverCount, h.w.states["root/b"])
		}
	})
	noErrors(t, h)
}

func TestDragReleaseFrameSwapRejectsStaleDrop(t *testing.T) {
	var swapped bool
	var oldLeaves, oldDrops, newDrops int
	var h *Headless
	v := newView(func(cx *Cx) Element {
		dropFn := func(*Cx, DropEvent) { oldDrops++ }
		if swapped {
			dropFn = func(*Cx, DropEvent) { newDrops++ }
		}
		return Div().ID("root").Column().Size(240).Child(
			Div().ID("src").Width(200).Height(50).Draggable("item"),
			Div().ID("a").Width(200).Height(80).
				OnDragOver(func(cx *Cx, e DropEvent) {
					if e.Leave && !swapped {
						oldLeaves++
						swapped = true
						cx.Notify()
						h.w.produceFrame(true)
					}
				}).
				OnDrop(dropFn),
		)
	})
	h = headless(t, v)

	h.do(func() {
		srcPt := h.w.presentedNode("root/src").bounds.Center()
		aPt := h.w.presentedNode("root/a").bounds.Center()
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: srcPt.X, Y: srcPt.Y, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: aPt.X, Y: aPt.Y})
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: aPt.X, Y: aPt.Y})
	})
	if oldLeaves != 1 || oldDrops != 0 || newDrops != 0 {
		t.Fatalf("frame swap during dragRelease Leave delivered stale drop: leaves=%d oldDrops=%d newDrops=%d",
			oldLeaves, oldDrops, newDrops)
	}
	noErrors(t, h)
}
