package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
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
			for _, step := range []time.Duration{10 * time.Millisecond, 50 * time.Millisecond, 50 * time.Millisecond} {
				events = nil
				previous := want.id
				h.Advance(step)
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

func TestDragIgnorePreventsAncestorDrag(t *testing.T) {
	var drops, ignoredClicks, nestedDrops int
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			Div().ID("card").Row().Width(220).Height(40).Draggable("card").
				Child(
					Button("plain", "Plain").Width(60).Height(30),
					Div().ID("guard").DragIgnore().Row().Gap(4).Child(
						Button("close", "Close").Width(60).Height(30).OnClick(func(*Cx) { ignoredClicks++ }),
						Div().ID("inner").Width(50).Height(30).Draggable("inner"),
					),
				),
			Div().ID("target").Width(220).Height(60).
				OnDrop(func(_ *Cx, e DropEvent) {
					switch e.Source {
					case "root/card":
						drops++
					case "root/card/guard/inner":
						nestedDrops++
					}
				}),
		)
	})
	h := headless(t, v)

	// Pressing and dragging from a DragIgnore descendant does not arm the ancestor drag,
	// so StartDrag's release completes the button click normally.
	if err := h.StartDrag("root/card/guard/close"); err == nil {
		t.Fatal("StartDrag on DragIgnore child unexpectedly armed ancestor drag")
	}
	if ignoredClicks != 1 {
		t.Fatalf("clicks after un-armed drag release on DragIgnore button = %d, want 1", ignoredClicks)
	}
	if err := h.Click("root/card/guard/close"); err != nil || ignoredClicks != 2 {
		t.Fatalf("click on DragIgnore button: err=%v clicks=%d", err, ignoredClicks)
	}

	// A plain child button without DragIgnore still starts the ancestor drag.
	if err := h.DragTo("root/card/plain", "root/target"); err != nil {
		t.Fatal(err)
	}
	if drops != 1 {
		t.Fatalf("drops from plain child button = %d, want 1", drops)
	}

	// A Draggable nested inside a DragIgnore container still drags independently.
	if err := h.DragTo("root/card/guard/inner", "root/target"); err != nil {
		t.Fatal(err)
	}
	if nestedDrops != 1 {
		t.Fatalf("nestedDrops = %d, want 1", nestedDrops)
	}
	noErrors(t, h)
}

func TestDragAutoScroll2DNestedAndRTL(t *testing.T) {
	// Nested horizontal outer scroller and vertical inner scroller scroll on both axes.
	t.Run("nested_xy", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Div().ID("xscroll").Row().Width(140).Height(120).OverflowXScroll().Child(
					Div().ID("yscroll").Column().Width(320).Height(120).Shrink(0).OverflowYScroll().Child(
						Div().ID("src").Width(320).Height(30).Shrink(0).Draggable("src"),
						Div().Width(320).Height(260).Shrink(0),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 180, ManualClock: true})
		defer h.Close()
		must(t, h.StartDrag("root/xscroll/yscroll/src"))
		must(t, h.DragOverAt("root/xscroll", 138, 118))
		for range 8 {
			h.Advance(50 * time.Millisecond)
		}
		var sx, sy float32
		h.do(func() {
			sx = h.w.states["root/xscroll"].scroll.X
			sy = h.w.states["root/xscroll/yscroll"].scroll.Y
		})
		if sx <= 0 || sy <= 0 {
			t.Fatalf("nested auto-scroll = (%v, %v), want both > 0", sx, sy)
		}
		h.Drop()
		noErrors(t, h)
	})

	// RTL horizontal container auto-scrolls toward negative X at its leading (left) edge.
	t.Run("rtl_x", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Child(
				Div().ID("strip").Row().Width(140).Height(40).OverflowXScroll().Child(
					Div().ID("item0").Width(100).Height(40).Shrink(0).Draggable("0"),
					Div().ID("item1").Width(100).Height(40).Shrink(0),
					Div().ID("item2").Width(100).Height(40).Shrink(0),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 80, ManualClock: true})
		defer h.Close()
		must(t, h.StartDrag("root/strip/item0"))
		must(t, h.DragOverAt("root/strip", 2, 20))
		for range 6 {
			h.Advance(50 * time.Millisecond)
		}
		var sx float32
		h.do(func() { sx = h.w.states["root/strip"].scroll.X })
		if sx >= 0 {
			t.Fatalf("RTL auto-scroll X = %v, want < 0", sx)
		}
		h.Drop()
		noErrors(t, h)
	})

	// External OS drag hovering near the right edge auto-scrolls X.
	t.Run("external_x", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Div().ID("strip").Row().Width(140).Height(60).OverflowXScroll().
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }).
					Child(Div().Width(360).Height(60).Shrink(0)),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
		defer h.Close()
		h.DragExternalAt(138, 30, DataFormatText, DropCopy)
		for range 8 {
			h.Advance(50 * time.Millisecond)
		}
		var sx float32
		h.do(func() { sx = h.w.states["root/strip"].scroll.X })
		if sx <= 0 {
			t.Fatalf("external drag auto-scroll X = %v, want > 0", sx)
		}
		h.do(func() { h.w.externalDragLeave() })
		noErrors(t, h)
	})
}

func TestDragPreviewCapsuleAndIndicatorOverlay(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("src").Width(80).Height(30).Background(blue).Draggable("src"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, ManualClock: true})
	defer h.Close()
	customCountCalled := 0
	s := DefaultStrings()
	s.DragItemsCount = func(n int) string {
		customCountCalled++
		return fmt.Sprintf("%d selected", n)
	}
	h.Run(func(a *App) { a.SetStrings(s) })
	theme := LightTheme()
	h.Run(func(a *App) { a.SetTheme(theme) })

	must(t, h.StartDrag("root/src"))
	h.do(func() {
		d := h.w.interact.dnd
		d.preview = &dragPreview{label: "Dragged item", count: 3}
		d.axisLock = dragAxisX
		d.indicator = dragIndicator{
			active:   true,
			kind:     indicatorLine,
			rect:     Rect{X: 120, Y: 0, Width: 2, Height: 30},
			clip:     Rect{X: 0, Y: 0, Width: 300, Height: 100},
			startDot: true,
			vertical: true,
		}
		if got := d.previewOrigin(Point{X: 160, Y: 90}); got.Y != d.start.Y-d.grab.Y {
			t.Fatalf("axisLock X did not lock Y: got %v, start %v, grab %v", got, d.start, d.grab)
		}
		d.axisLock = dragAxisY
		if got := d.previewOrigin(Point{X: 160, Y: 90}); got.X != d.start.X-d.grab.X {
			t.Fatalf("axisLock Y did not lock X: got %v, start %v, grab %v", got, d.start, d.grab)
		}
		d.axisLock = dragAxisNone
		h.w.markDirty()
	})
	h.Advance(0)
	if customCountCalled == 0 {
		t.Fatal("capsule preview did not call Strings.DragItemsCount")
	}
	var hasBadge, hasIndicator, hasGlyphs bool
	h.do(func() {
		sc := h.w.presented.scene
		hasGlyphs = len(sc.Glyphs) > 0
		for _, q := range sc.Quads {
			if q.Fill == toSceneColor(theme.AccentFill, 1) {
				hasBadge = true
			}
			if q.Fill == toSceneColor(theme.Accent, 1) {
				hasIndicator = true
			}
		}
	})
	if !hasBadge || !hasIndicator || !hasGlyphs {
		t.Fatalf("overlay missing: badge=%v indicator=%v glyphs=%v", hasBadge, hasIndicator, hasGlyphs)
	}

	// Verify indicatorRing overlay.
	h.do(func() {
		h.w.interact.dnd.indicator = dragIndicator{
			active: true,
			kind:   indicatorRing,
			rect:   Rect{X: 10, Y: 40, Width: 100, Height: 24},
		}
		h.w.markDirty()
	})
	h.Advance(0)
	hasRing := false
	h.do(func() {
		for _, q := range h.w.presented.scene.Quads {
			if q.BorderColor == toSceneColor(theme.Accent, 1) && q.BorderWidth > 0 {
				hasRing = true
			}
		}
	})
	if !hasRing {
		t.Fatal("indicatorRing border quad missing")
	}
	h.Drop()
	noErrors(t, h)
}

func TestDragDesktopCancelPathsDoNotDrop(t *testing.T) {
	cases := []struct {
		name   string
		cancel func(h *Headless)
	}{
		{"escape", func(h *Headless) { must(t, h.Press("escape")) }},
		{"focus_lost", func(h *Headless) {
			h.do(func() {
				(*platformHandler)(h.w).FocusChanged(false)
			})
		}},
		{"hide", func(h *Headless) {
			h.do(func() {
				plan := h.w.retireAllInternal(retireHide)
				h.w.applyTeardownPaintOnly(&plan)
			})
		}},
		{"modal_block", func(h *Headless) {
			h.do(func() {
				plan := h.w.retireAllInternal(retireModalBlock)
				h.w.applyTeardownPaintOnly(&plan)
			})
		}},
		{"button_canceled", func(h *Headless) {
			h.do(func() {
				prev := h.w.activeCancelMask
				h.w.activeCancelMask |= buttonBitMask(platform.PointerButtonPrimary)
				defer func() { h.w.activeCancelMask = prev }()
				h.w.dragRelease(h.w.interact.pointerPos)
			})
		}},
		{"input_revoked", func(h *Headless) {
			h.do(func() {
				h.w.hidden = true
				defer func() { h.w.hidden = false }()
				h.w.dragRelease(h.w.interact.pointerPos)
			})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			drops := 0
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Gap(8).Child(
					Div().ID("src").Width(80).Height(30).Draggable("src"),
					Div().ID("dst").Width(80).Height(30).OnDrop(func(*Cx, DropEvent) { drops++ }),
				)
			})
			h := headless(t, v)
			must(t, h.StartDrag("root/src"))
			must(t, h.DragOver("root/dst"))
			tc.cancel(h)
			h.Drop()
			if drops != 0 {
				t.Fatalf("%s unexpectedly fired OnDrop (%d)", tc.name, drops)
			}
			var active bool
			h.do(func() { active = h.w.interact.dnd != nil })
			if active {
				t.Fatalf("%s left dndState active", tc.name)
			}
			noErrors(t, h)
		})
	}
}

func TestDragIgnoreWithDynamicPaintStyleAndBusySource(t *testing.T) {
	v := newView(func(*Cx) Element {
		guard := Div().ID("guard").DragIgnore().Width(60).Height(30).
			PaintStyle(func(_ FrameClock, s *Style) { s.ScaleEffect(1.05) })
		plainDynamic := Div().ID("plain").Width(60).Height(30).
			PaintStyle(func(_ FrameClock, s *Style) { s.Background(blue) })
		busySrc := Div().ID("busy").Width(60).Height(30).Draggable("busy")
		busySrc.attrs().busy = true
		return Div().ID("root").Column().Gap(4).Child(
			Div().ID("card").Row().Width(180).Height(40).Draggable("card").Child(guard, plainDynamic),
			busySrc,
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	h.do(func() {
		gn := h.w.presented.byID.get("root/card/guard")
		if gn == nil || !gn.dragIgnore() {
			t.Fatalf("guard lost dragIgnore bit: %+v", gn)
		}
		if gn.buildFlags&nodeStyleProbed == 0 {
			t.Fatal("DragIgnore PaintStyle node was not probed (nodeStyleProbed bit collision?)")
		}
		if !gn.hasDynamicEffect() {
			t.Fatal("transform PaintStyle on DragIgnore node did not set hasDynamicEffect")
		}
		pn := h.w.presented.byID.get("root/card/plain")
		if pn == nil || pn.buildFlags&nodeStyleProbed == 0 {
			t.Fatalf("plain PaintStyle node was not probed: %+v", pn)
		}
		if pn.dragIgnore() {
			t.Fatal("probed plain PaintStyle node falsely acquired dragIgnore bit")
		}
		if pn.hasDynamicEffect() {
			t.Fatal("non-transform PaintStyle falsely reported hasDynamicEffect")
		}
	})
	// DragIgnore child with transform PaintStyle still prevents ancestor drag.
	if err := h.StartDrag("root/card/guard"); err == nil {
		t.Fatal("DragIgnore + PaintStyle child unexpectedly armed ancestor drag")
	}
	// Plain PaintStyle child without DragIgnore must still arm ancestor drag.
	if err := h.StartDrag("root/card/plain"); err != nil {
		t.Fatalf("plain PaintStyle child failed to arm ancestor drag: %v", err)
	}
	h.Drop()
	// Busy draggable source refuses to arm.
	if err := h.StartDrag("root/busy"); err == nil {
		t.Fatal("busy draggable source unexpectedly armed drag")
	}
	// Busy source during pre-activation dragMove cancels cleanly.
	h.do(func() {
		src := h.w.presented.byID.get("root/card")
		r := h.w.presented.windowBounds(src)
		h.w.interact.dnd = &dndState{src: src.id, start: r.Center(), grab: Point{10, 10}}
		src.attrs = &semAttrs{busy: true}
		if h.w.dragMove(Point{r.Center().X + 40, r.Center().Y}) {
			t.Error("dragMove activated a busy source")
		}
		if h.w.interact.dnd != nil {
			t.Error("dragMove did not cancel busy pre-active drag")
		}
	})
	noErrors(t, h)
}

func TestDragIndicatorUsesRealClipForDot(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Child(Div().ID("src").Width(80).Height(30).Draggable("src"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, ManualClock: true})
	defer h.Close()
	theme := LightTheme()
	h.Run(func(a *App) { a.SetTheme(theme) })

	must(t, h.StartDrag("root/src"))
	h.do(func() {
		d := h.w.interact.dnd
		d.indicator = dragIndicator{
			active:   true,
			kind:     indicatorLine,
			rect:     Rect{X: 100, Y: 20, Width: 2, Height: 30},
			clip:     Rect{X: 90, Y: 20, Width: 40, Height: 30},
			startDot: true,
			vertical: true,
		}
		h.w.markDirty()
	})
	h.Advance(0)
	var dotFound bool
	var clipCount int
	h.do(func() {
		sc := h.w.presented.scene
		clipCount = len(sc.Clips)
		for _, q := range sc.Quads {
			if q.Fill == toSceneColor(theme.Accent, 1) && q.Radii == scene.UniformRadii(pillRadius) {
				if !close01(q.Bounds.W, 6) || !close01(q.Bounds.H, 6) {
					t.Errorf("indicator dot was squashed by clip intersection: %+v", q.Bounds)
				}
				dotFound = true
			}
		}
	})
	if !dotFound || clipCount == 0 {
		t.Fatalf("expected un-squashed dot under scene clip: dot=%v clips=%d", dotFound, clipCount)
	}
	h.Drop()
	noErrors(t, h)
}
