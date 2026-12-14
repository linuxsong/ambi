package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGridViewSmoothScrollFollowsKeyAcrossReflow(t *testing.T) {
	items := intKeys(10003)
	width := float32(220)
	var ref Ref
	var lastFrame uint64
	var built, reports, settled int
	const gridID, cellID = "root/list", "root/list/9311"
	v := newView(func(*Cx) Element {
		grid := GridView("list", Slice(items, rowKey), func(*Cx, rowItem, int) Element {
			built++
			return Div()
		}).
			Ref(&ref).CellSize(40, 19).GapX(5).GapY(6).Padding(6).Width(width).Height(81).
			OnScroll(func(cx *Cx, info ScrollInfo) {
				f := cx.w.presented
				n := f.byID.get(gridID)
				if reports > 0 && lastFrame == f.gen {
					t.Errorf("multiple OnScroll calls for frame %d", lastFrame)
				}
				if want := n.scrollInfo(f.scale); info != want {
					t.Errorf("reported scroll %+v, presented %+v", info, want)
				}
				rows := n.children[0].children
				if len(rows) > 9 {
					t.Errorf("built %d visual rows for an 81px viewport", len(rows))
				}
				lastFrame = f.gen
				reports++
			})
		return Div().ID("root").Column().Child(grid)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 250, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		ref.ScrollToIndex(&Cx{w: h.w, view: v}, 9311, ScrollOptions{Smooth: true, OnSettled: func(cx *Cx) {
			settled++
			f := cx.w.presented
			grid, cell := f.byID.get(gridID), f.byID.get(cellID)
			if cell == nil || cell.bounds.Intersect(grid.paddingBox()) != cell.bounds {
				t.Error("settled before presenting the requested cell")
			}
		}})
	})
	if !h.Animating() || settled != 0 || placedScroll(h, gridID).Y != 0 {
		t.Fatal("smooth scroll jumped or settled while accepting the request")
	}
	built = 0
	h.Advance(25 * time.Millisecond)
	if built == 0 || built > 200 {
		t.Fatalf("intermediate frame built %d cells from a %d-item model", built, len(items))
	}
	before := placedScroll(h, gridID)
	if before.Y <= 0 || h.Find(cellID) != nil {
		t.Fatalf("expected a virtualized intermediate viewport at %v", before)
	}
	update(h, v, func() {
		width = 145
		items = slices.Clone(items)
		items[2100], items[9311] = items[9311], items[2100]
	})
	if p := placedScroll(h, gridID); p != before {
		t.Fatalf("reflow interrupted the presented offset: %v -> %v", before, p)
	}
	finishSmoothIndex(t, h)
	if !vlFullyVisible(h, cellID) || settled != 1 || reports < 3 {
		t.Fatalf("reflowed destination visible=%v; OnSettled=%d, OnScroll=%d", vlFullyVisible(h, cellID), settled, reports)
	}
	h.do(func() {
		f := h.w.presented
		if col, i := f.byID.get(gridID).list.grid.columns, f.byID.get(cellID).attrs.index; col != 3 || i != 2100 {
			t.Errorf("reflow ended with %d columns and model index %d", col, i)
		}
	})
	noErrors(t, h)
}

func TestGridViewScrollInterruptionAndReducedMotion(t *testing.T) {
	items := intKeys(2003)
	var ref Ref
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(GridView("list", Slice(items, rowKey), func(*Cx, rowItem, int) Element { return Div() }).
			Ref(&ref).CellSize(30, 20).GapY(4).PaddingBottom(7).Width(155).Height(80))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	const id = "root/list"
	start := func(index int, calls *int) {
		h.do(func() {
			(&Cx{w: h.w, view: v}).ScrollToIndex(id, index, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { *calls++ }})
		})
	}
	var first, second int
	start(1990, &first)
	h.Advance(30 * time.Millisecond)
	before := placedScroll(h, id)
	var speed Point
	h.do(func() { _, speed = h.w.scrollMotions[id].segment.sample(h.w.now()) })
	if before.Y <= 0 || speed.Y <= 0 {
		t.Fatal("first request did not move")
	}
	start(0, &second)
	h.do(func() {
		m := h.w.scrollMotions[id]
		if m.segment.from != before || m.segment.velocity != speed {
			t.Errorf("retarget began at %v, speed %v; want %v, %v", m.segment.from, m.segment.velocity, before, speed)
		}
	})
	finishSmoothIndex(t, h)
	if first != 0 || second != 1 || placedScroll(h, id).Y != 0 {
		t.Fatalf("superseded settlements %d/%d, offset %v", first, second, placedScroll(h, id))
	}

	start(1700, &first)
	h.Advance(25 * time.Millisecond)
	update(h, v, func() { items = slices.Delete(slices.Clone(items), 1700, 1701) })
	if first != 0 || h.Animating() {
		t.Fatal("removing the requested key should cancel its motion and callback")
	}

	// Keyboard navigation reveals its model index immediately and cancels
	// the programmatic segment, including its settlement callback.
	h.Focus(id)
	start(1500, &first)
	h.Advance(25 * time.Millisecond)
	must(t, h.Press("ctrl-end"))
	if !vlFullyVisible(h, "root/list/2002") || first != 0 {
		t.Fatal("keyboard navigation did not immediately reveal the last cell")
	}
	h.do(func() {
		if _, active := h.w.scrollMotions[id]; active {
			t.Error("keyboard navigation left a programmatic segment active")
		}
	})

	for _, mode := range []platform.MotionMode{platform.MotionWithoutMovement, platform.MotionInstant} {
		setTestMotionMode(h, mode)
		// Start each request at the top and include an incomplete final row
		// and trailing padding when revealing an out-of-range index by Ref.
		start(0, &second)
		before := second
		h.do(func() {
			ref.ScrollToIndex(&Cx{w: h.w, view: v}, len(items)+10, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { second++ }})
			if second != before {
				t.Error("OnSettled ran inside ScrollToIndex")
			}
		})
		if h.Animating() || !vlFullyVisible(h, "root/list/2002") || second != before+1 {
			t.Fatalf("motion policy %v: no immediate settlement on the last cell", mode)
		}
		h.do(func() {
			n := h.w.presented.byID.get(id)
			if n.scroll.Y != n.scrollMax.Y {
				t.Errorf("offset %v omitted bottom padding at %v", n.scroll.Y, n.scrollMax.Y)
			}
		})
	}
	noErrors(t, h)
}
