package ui

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// TestIncrementalRandomScrollHover interleaves scrolling and hovering under
// the same pointer, in nested scrollers around a zoomed element, in both
// directions, in two windows. It is shared by ADR-095 (state styles as style
// reads) and ADR-096, which extends it.
func TestIncrementalRandomScrollHover(t *testing.T) {
	t.Parallel()
	steps := incrementalSteps(t, 500)
	for _, seed := range append([]int64{1, 42, 20261111}, extraIncrementalSeeds(t)...) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			runScrollHover(t, seed, steps)
		})
	}
}

var (
	scrollHoverBase  = RGB(0x203040)
	scrollHoverHover = RGB(0x406080)
	scrollHoverPress = RGB(0x80a0c0)
	scrollHoverLabel = RGB(0xc0d0e0)
)

const scrollHoverRowCount = 40

// scrollHoverRow tells the styles of row i: every seventh changes its layout
// when hovered, every fifth has a pressed style, every third a label.
func scrollHoverRow(i int) (layout, active, label bool) {
	return i%7 == 3, i%5 == 1, i%3 == 0
}

// scrollHoverWindow is a window's views and the state the test changes.
type scrollHoverWindow struct {
	h            *Headless
	zoom         float32
	skip         [2]int // a row left out of each rows view, or -1
	list, inner  *viewFunc
	root         *viewFunc
	rows         map[string]int // full row ID -> row index
	pointer      Point
	inside       bool
	pressed      bool
	snapshots    []repaintFrameSnapshot
	restyled     int
	kept         int
	overlaySteps int
}

func newScrollHoverWindow() *scrollHoverWindow {
	sw := &scrollHoverWindow{zoom: 1, skip: [2]int{-1, -1}, rows: map[string]int{}}
	rowsView := func(id string, which int) *viewFunc {
		return newView(func(*Cx) Element {
			d := Div().ID(id).Column().Width(150).Height(220).Shrink(0).OverflowYScroll()
			for i := range scrollHoverRowCount {
				if i == sw.skip[which] {
					continue
				}
				layout, active, label := scrollHoverRow(i)
				row := Div().ID(fmt.Sprint("r", i)).Column().Height(24).Shrink(0).Background(scrollHoverBase).
					HoverStyle(func(s *Style) {
						s.Background(scrollHoverHover)
						if layout {
							s.Padding(4)
						}
					})
				if active {
					// Pressing needs a press target.
					row.OnClick(func(*Cx) {}).ActiveStyle(func(s *Style) { s.Background(scrollHoverPress) })
				}
				if label {
					row.Child(Text(fmt.Sprint("Row ", i)).ID("label").
						HoverStyle(func(s *Style) { s.TextColor(scrollHoverLabel) }))
				}
				d.Child(row)
			}
			return d
		})
	}
	sw.list, sw.inner = rowsView("list", 0), rowsView("inner", 1)
	sw.root = newView(func(*Cx) Element {
		return Div().ID("root").Row().Gap(8).
			Child(Embed(sw.list)).
			Child(Div().ID("outer").Column().Width(170).Height(240).Shrink(0).OverflowYScroll().
				Child(Div().ID("zoom").Column().Width(160).Height(360).Shrink(0).OverflowHidden().
					ContentTransform(Transform{Scale: sw.zoom}).
					Child(Embed(sw.inner))))
	})
	for i := range scrollHoverRowCount {
		sw.rows[fmt.Sprint("root/list/r", i)] = i
		sw.rows[fmt.Sprint("root/outer/zoom/inner/r", i)] = i
	}
	return sw
}

// check verifies the presented frame of a settled window: the overlay holds
// nodes of the frame, and each row is painted for its state.
func (sw *scrollHoverWindow) check(t *testing.T, step int, op string) {
	t.Helper()
	h := sw.h
	h.do(func() {
		w := h.w
		f := w.presented
		if f == nil || w.needsFrame || len(w.styleDirty) != 0 {
			return
		}
		if err := checkSlots(w); err != nil {
			t.Fatalf("step %d (%s): %v", step, op, err)
		}
		if len(f.paintOverrides) > maxPaintOverrides {
			t.Fatalf("step %d (%s): overlay has %d entries", step, op, len(f.paintOverrides))
		}
		for n := range f.paintOverrides {
			if n.id == "" || f.byID.get(n.id) != n {
				t.Fatalf("step %d (%s): overlay entry %q is not a node of the frame", step, op, n.id)
			}
		}
		if len(f.paintOverrides) != 0 {
			sw.overlaySteps++
		}
		for id, i := range sw.rows {
			n := f.byID.get(id)
			if n == nil {
				continue
			}
			_, active, _ := scrollHoverRow(i)
			want := scrollHoverBase
			if st := w.states[id]; st != nil && st.hovered {
				want = scrollHoverHover
				if active && st.pressed {
					want = scrollHoverPress
				}
			}
			if got := f.effectiveStyle(n).bg; got != want {
				st := w.states[id]
				t.Fatalf("step %d (%s): %s painted %v, want %v (state %+v)", step, op, id, got, want, st)
			}
		}
	})
}

// target is a point over a random visible row, or anywhere in the window.
func (sw *scrollHoverWindow) target(rng *rand.Rand) Point {
	p := Point{float32(rng.Intn(400)), float32(rng.Intn(300))}
	if rng.Intn(3) == 0 {
		return p
	}
	i := rng.Intn(scrollHoverRowCount)
	id := fmt.Sprint("root/list/r", i)
	if rng.Intn(2) == 0 {
		id = fmt.Sprint("root/outer/zoom/inner/r", i)
	}
	sw.h.do(func() {
		if n := sw.h.w.presented.byID.get(id); n != nil {
			if v := n.bounds.Intersect(n.clip); v.Width > 2 && v.Height > 2 {
				p = Point{v.X + v.Width/2, v.Y + 1 + rng.Float32()*(v.Height-2)}
			}
		}
	})
	return p
}

func runScrollHover(t *testing.T, seed int64, steps int) {
	rng := rand.New(rand.NewSource(seed))
	windows := []*scrollHoverWindow{newScrollHoverWindow(), newScrollHoverWindow()}
	h := NewHeadless(windows[0].root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) {
		a.OpenWindow(WindowOptions{Width: 400, Height: 300}, windows[1].root).rt.verifyIncremental = true
	})
	all := h.Windows()
	if len(all) != 2 {
		t.Fatalf("%d windows", len(all))
	}
	windows[0].h, windows[1].h = h, all[1]
	for _, sw := range windows {
		sw.h.do(func() {
			for _, id := range []string{"root/list/r0", "root/outer/zoom/inner/r0"} {
				if sw.h.w.presented.byID.get(id) == nil {
					t.Fatalf("no row %q", id)
				}
			}
		})
	}
	noErrors(t, h)
	names := []string{"hover", "hover", "scroll", "hover+scroll", "hover+full", "press", "direction", "zoom", "rebuild", "full", "leave", "history"}
	counts := make([]int, len(names))
	for step := range steps {
		sw := windows[0]
		if rng.Intn(4) == 0 {
			sw = windows[1]
		}
		w := sw.h.w
		op := rng.Intn(len(names))
		counts[op]++
		scroll := func() {
			e := platform.ScrollEvent{X: sw.pointer.X, Y: sw.pointer.Y, DY: float32(rng.Intn(161) - 80), Precise: true}
			w.scrollEvent(e)
		}
		switch names[op] {
		case "hover":
			sw.pointer, sw.inside = sw.target(rng), true
			sw.h.do(func() { w.pointer(pe(pMove, sw.pointer)) })
		case "scroll":
			sw.h.do(scroll)
		case "hover+scroll":
			p := sw.target(rng)
			sw.h.do(func() {
				sw.pointer, sw.inside = p, true
				w.pointer(pe(pMove, p))
				scroll()
			})
		case "hover+full":
			p := sw.target(rng)
			sw.h.do(func() {
				sw.pointer, sw.inside = p, true
				w.pointer(pe(pMove, p))
				w.markDirty()
			})
		case "press":
			sw.h.do(func() {
				if sw.pressed {
					w.pointer(pe(pUp, sw.pointer))
				} else {
					w.pointer(pe(pDown, sw.pointer))
				}
				sw.pressed = !sw.pressed
			})
		case "direction":
			sw.h.do(func() {
				if w.resolvedDirection() == LayoutDirectionRightToLeft {
					sw.h.Window().SetLayoutDirection(LayoutDirectionLeftToRight)
				} else {
					sw.h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
				}
			})
		case "zoom":
			sw.h.do(func() {
				sw.zoom = []float32{0.75, 1, 1.5}[rng.Intn(3)]
				w.invalidate(sw.root)
			})
		case "rebuild":
			sw.h.do(func() {
				which := rng.Intn(2)
				sw.skip[which] = rng.Intn(scrollHoverRowCount+8) - 8
				if sw.skip[which] < 0 {
					sw.skip[which] = -1
				}
				w.invalidate([]*viewFunc{sw.list, sw.inner}[which])
			})
		case "full":
			sw.h.do(w.markDirty)
		case "leave":
			sw.h.do(func() {
				if sw.pressed {
					w.pointer(pe(pUp, sw.pointer))
					sw.pressed = false
				}
				w.pointer(platform.PointerEvent{Phase: platform.PointerLeave})
				sw.inside = false
			})
		case "history":
			sw.h.do(func() {
				if f := w.presented; len(f.paintOverrides) != 0 && len(sw.snapshots) < 6 {
					sw.snapshots = append(sw.snapshots, snapshotRepaintFrame(f))
				}
				for _, s := range sw.snapshots {
					assertRepaintSnapshot(t, s)
				}
			})
		}
		sw.h.do(nil)
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("seed %d step %d (%s): %v", seed, step, names[op], errs)
		}
		for _, sw := range windows {
			sw.check(t, step, names[op])
		}
		if t.Failed() {
			return
		}
	}
	for _, sw := range windows {
		sw.h.do(func() {
			for _, s := range sw.snapshots {
				assertRepaintSnapshot(t, s)
			}
			sw.restyled, sw.kept = sw.h.w.restyledReaders, sw.h.w.keptReaders
		})
	}
	restyled := windows[0].restyled + windows[1].restyled
	kept := windows[0].kept + windows[1].kept
	overlays := windows[0].overlaySteps + windows[1].overlaySteps
	snapshots := len(windows[0].snapshots) + len(windows[1].snapshots)
	t.Logf("seed %d: ops %v %v; %d style readers resolved again, %d kept through repaints, %d checks with an overlay, %d retained frames",
		seed, names, counts, restyled, kept, overlays, snapshots)
	if restyled == 0 || kept == 0 || overlays == 0 || snapshots == 0 {
		t.Errorf("the style overlay paths were not reached: resolved again %d, kept %d, overlay checks %d, retained frames %d",
			restyled, kept, overlays, snapshots)
	}
}
