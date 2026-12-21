package ui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// State styles as style reads (ADR-095 stage 1): a plain row's hover keeps
// its view build, and its painted style comes from the style overlay.

var (
	styleRowBase    = RGB(0x112233)
	styleRowHover   = RGB(0x335577)
	styleLabelBase  = RGB(0x445566)
	styleLabelHover = RGB(0x778899)
)

// styleRows is a root view embedding a view of n plain rows with hover
// styles.
type styleRows struct {
	n, height  int
	scroll     bool // the rows scroll in a 120-high container
	label      bool // each row has a text label with a hover style
	skip       int  // a row left out, or -1
	start      float32
	hover      func(*Style)       // the rows' hover style; a background by default
	hoverColor func(cx *Cx) Color // the default hover background, read while rendering
	extra      func(root *DivElement)
	rows, root *viewFunc
}

func newStyleRows(n int) *styleRows {
	r := &styleRows{n: n, height: 30, skip: -1}
	r.rows = newView(func(cx *Cx) Element {
		d := Div().ID("rows").Column().Width(200)
		if r.scroll {
			d.Height(120).OverflowYScroll()
		}
		hover := r.hover
		if hover == nil {
			c := styleRowHover
			if r.hoverColor != nil {
				c = r.hoverColor(cx)
			}
			hover = func(s *Style) { s.Background(c) }
		}
		for i := range r.n {
			if i == r.skip {
				continue
			}
			row := Div().ID(fmt.Sprint("r", i)).Column().Width(200).Height(float32(r.height)).Shrink(0).
				Background(styleRowBase).HoverStyle(hover)
			if r.start != 0 {
				row.PaddingStart(r.start)
			}
			if r.label {
				row.Child(Text("row").ID("label").TextColor(styleLabelBase).
					HoverStyle(func(s *Style) { s.TextColor(styleLabelHover) }))
			}
			d.Child(row)
		}
		return d
	})
	r.root = newView(func(*Cx) Element {
		d := Div().ID("root").Column().Child(Embed(r.rows))
		if r.extra != nil {
			r.extra(d)
		}
		return d
	})
	return r
}

func (r *styleRows) id(i int) string { return fmt.Sprint("root/rows/r", i) }

// rowPoint is a point of a row below its label.
func rowPoint(t *testing.T, h *Headless, id string) Point {
	t.Helper()
	var p Point
	ok := false
	h.do(func() {
		if n := h.w.presented.byID.get(id); n != nil {
			v := n.bounds.Intersect(n.clip)
			p, ok = Point{v.X + v.Width/2, v.Y + v.Height - 4}, v.Height > 8
		}
	})
	if !ok {
		t.Fatalf("row %q is not visible", id)
	}
	return p
}

func movePointer(h *Headless, p Point) { h.do(func() { h.w.pointer(pe(pMove, p)) }) }

// paintedStyle is the presented style of id, and builtStyle the style its
// build made.
func paintedStyle(t *testing.T, h *Headless, id string) (painted, built Style) {
	t.Helper()
	ok := false
	h.do(func() {
		f := h.w.presented
		if n := f.byID.get(id); n != nil {
			painted, built, ok = f.effectiveStyle(n), n.style, true
		}
	})
	if !ok {
		t.Fatalf("no element %q", id)
	}
	return painted, built
}

func readerCounts(h *Headless) (restyled, kept int) {
	h.do(func() { restyled, kept = h.w.restyledReaders, h.w.keptReaders })
	return restyled, kept
}

// styleOverlay returns the IDs in the presented frame's style overlay after
// checking that each entry is a node of the frame and the overlay is bounded.
func styleOverlay(t *testing.T, h *Headless) []string {
	t.Helper()
	var ids, bad []string
	h.do(func() {
		f := h.w.presented
		for n := range f.paintOverrides {
			ids = append(ids, n.id)
			if n.id == "" || f.byID.get(n.id) != n {
				bad = append(bad, n.id)
			}
		}
	})
	if len(bad) != 0 {
		t.Errorf("overlay entries %q are not nodes of the presented frame", bad)
	}
	if len(ids) > maxPaintOverrides {
		t.Errorf("overlay has %d entries", len(ids))
	}
	slices.Sort(ids)
	return ids
}

func expectOverlay(t *testing.T, h *Headless, want ...string) {
	t.Helper()
	if got := styleOverlay(t, h); !slices.Equal(got, want) {
		t.Errorf("overlay = %q, want %q", got, want)
	}
}

// expectNoBuild runs fn, then checks that its frames built no view.
func expectNoBuild(t *testing.T, h *Headless, step string, fn func()) {
	t.Helper()
	before := pathCountsOf(h)
	fn()
	noErrors(t, h)
	after := pathCountsOf(h)
	if after.renders != before.renders || after.rebuilt != before.rebuilt || after.path != before.path {
		t.Errorf("%s: renders %d->%d, built anew %d->%d, paths %d->%d", step,
			before.renders, after.renders, before.rebuilt, after.rebuilt, before.path, after.path)
	}
}

func expectBg(t *testing.T, h *Headless, id string, want Color) {
	t.Helper()
	if s, _ := paintedStyle(t, h, id); s.bg != want {
		t.Errorf("%s painted %v, want %v", id, s.bg, want)
	}
}

func TestStateStyleHoverKeepsViewBuild(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		r := newStyleRows(8)
		r.scroll, r.label = true, true
		h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		buildKept := func(step string) {
			t.Helper()
			h.do(func() {
				if c := h.w.views[r.rows].build; c == nil || c.stale {
					t.Errorf("%s: the rows view lost its build", step)
				}
			})
		}
		// The first frame's placement writes back the scroller's viewport
		// and range end, which the rows build does not read (D3660).
		buildKept("first frame")
		r1, r2 := r.id(1), r.id(2)
		p1, p2 := rowPoint(t, h, r1), rowPoint(t, h, r2)

		_, kept := readerCounts(h)
		expectNoBuild(t, h, "hover", func() { movePointer(h, p1) })
		assertStateRepaint(t, h, true)
		buildKept("hover")
		expectOverlay(t, h, r1)
		if painted, built := paintedStyle(t, h, r1); painted.bg != styleRowHover || built.bg != styleRowBase {
			t.Errorf("hovered row painted %v over built %v", painted.bg, built.bg)
		}
		if _, k := readerCounts(h); k <= kept {
			t.Error("the repaint kept no style reader's build")
		}

		expectNoBuild(t, h, "move", func() { movePointer(h, p2); movePointer(h, p1) })
		assertStateRepaint(t, h, true)
		expectOverlay(t, h, r1)
		expectBg(t, h, r2, styleRowBase)

		// A full frame reusing the build carries the overlay.
		restyled, _ := readerCounts(h)
		expectNoBuild(t, h, "full frame", func() { h.do(func() { h.w.markDirty() }) })
		assertStateRepaint(t, h, false)
		expectOverlay(t, h, r1)
		expectBg(t, h, r1, styleRowHover)
		if got, _ := readerCounts(h); got != restyled {
			t.Errorf("a full frame without state changes resolved %d styles", got-restyled)
		}

		// A full frame resolves the changed states again.
		expectNoBuild(t, h, "move and full frame", func() {
			h.do(func() {
				h.w.pointer(pe(pMove, p2))
				h.w.markDirty()
			})
		})
		assertStateRepaint(t, h, false)
		buildKept("move and full frame")
		expectOverlay(t, h, r2)
		expectBg(t, h, r1, styleRowBase)
		expectBg(t, h, r2, styleRowHover)
		if got, _ := readerCounts(h); got != restyled+2 {
			t.Errorf("resolved %d styles again, want 2", got-restyled)
		}

		// Text is a style reader too.
		label := r2 + "/label"
		expectNoBuild(t, h, "label", func() {
			if err := h.Hover(label); err != nil {
				t.Fatal(err)
			}
		})
		assertStateRepaint(t, h, true)
		expectOverlay(t, h, r2, label)
		if painted, built := paintedStyle(t, h, label); painted.textColor != styleLabelHover || built.textColor != styleLabelBase {
			t.Errorf("hovered label painted %v over built %v", painted.textColor, built.textColor)
		}

		// Scrolling under a still pointer moves the hover to the next row.
		movePointer(h, p1)
		expectNoBuild(t, h, "scroll", func() {
			h.do(func() { h.w.scrollEvent(platform.ScrollEvent{X: p1.X, Y: p1.Y, DY: 30, Precise: true}) })
			h.do(func() {})
		})
		buildKept("scroll")
		h.do(func() {
			if !slices.Contains(h.w.interact.hover.chain, r2) || slices.Contains(h.w.interact.hover.chain, r1) {
				t.Errorf("hover chain after scrolling = %q", h.w.interact.hover.chain)
			}
		})
		expectBg(t, h, r1, styleRowBase)
		expectBg(t, h, r2, styleRowHover)
		styleOverlay(t, h)
	})
}

func TestStateStyleOverlayClearedOnRebuild(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		r := newStyleRows(6)
		h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		r1, r3 := r.id(1), r.id(3)
		movePointer(h, rowPoint(t, h, r1))
		assertStateRepaint(t, h, true)
		expectOverlay(t, h, r1)
		var snap repaintFrameSnapshot
		h.do(func() { snap = snapshotRepaintFrame(h.w.presented) })

		// The rebuilt row's style holds its state.
		renders := h.Renders()
		update(h, r.rows, func() {})
		noErrors(t, h)
		if h.Renders() != renders+1 {
			t.Errorf("rendered %d views, want 1", h.Renders()-renders)
		}
		expectOverlay(t, h)
		if _, built := paintedStyle(t, h, r1); built.bg != styleRowHover {
			t.Errorf("rebuilt hovered row has %v", built.bg)
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerLeave})
			h.w.invalidate(r.rows)
		})
		noErrors(t, h)
		expectOverlay(t, h)
		if painted, built := paintedStyle(t, h, r1); painted.bg != styleRowBase || built.bg != styleRowBase {
			t.Errorf("row left before its rebuild painted %v, built %v", painted.bg, built.bg)
		}

		// A removed row's entry goes with it.
		movePointer(h, rowPoint(t, h, r3))
		assertStateRepaint(t, h, true)
		expectOverlay(t, h, r3)
		update(h, r.rows, func() { r.skip = 3 })
		noErrors(t, h)
		if ids := styleOverlay(t, h); slices.Contains(ids, r3) {
			t.Errorf("overlay kept the removed row: %q", ids)
		}
		expectBg(t, h, r.id(4), styleRowHover) // under the pointer now
		h.do(func() { assertRepaintSnapshot(t, snap) })
	})
}

func TestStateStyleOverlayCap(t *testing.T) {
	setup := func(t *testing.T, verify bool) (*styleRows, *Headless) {
		r := newStyleRows(maxPaintOverrides + 1)
		r.height = 2
		h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: verify})
		t.Cleanup(h.Close)
		noErrors(t, h)
		return r, h
	}
	hover := func(h *Headless, r *styleRows, from, to int, full bool) {
		h.do(func() {
			for i := from; i < to; i++ {
				h.w.state(r.id(i)).setHovered(true)
				if !full {
					h.w.markPaintState(r.id(i))
				}
			}
			if full {
				h.w.markDirty()
			}
		})
	}
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprint("full=", full), func(t *testing.T) {
			r, h := setup(t, true)
			restyled, kept := readerCounts(h)
			expectNoBuild(t, h, "64 entries", func() { hover(h, r, 0, maxPaintOverrides, full) })
			assertStateRepaint(t, h, !full)
			if n := len(styleOverlay(t, h)); n != maxPaintOverrides {
				t.Errorf("overlay has %d entries, want %d", n, maxPaintOverrides)
			}
			rs, k := readerCounts(h)
			if full && rs-restyled != maxPaintOverrides || !full && k-kept != maxPaintOverrides {
				t.Errorf("restyled %d, kept %d readers", rs-restyled, k-kept)
			}
			// The fallback builds the rows view anew from its element.
			before := pathCountsOf(h)
			hover(h, r, maxPaintOverrides, maxPaintOverrides+1, full)
			assertStateRepaint(t, h, false)
			if after := pathCountsOf(h); after.rebuilt != before.rebuilt+1 {
				t.Errorf("the 65th entry built %d views anew, want the rows view", after.rebuilt-before.rebuilt)
			}
			expectOverlay(t, h)
			for i := range maxPaintOverrides + 1 {
				if painted, built := paintedStyle(t, h, r.id(i)); painted.bg != styleRowHover || built.bg != styleRowHover {
					t.Fatalf("row %d painted %v, built %v", i, painted.bg, built.bg)
				}
			}
		})
	}
	// The repaint's per-input cap also counts the style-dirty readers the
	// input did not mark (unionStyleDirty): only row 0 is marked here.
	for _, n := range []int{maxPaintOverrides, maxPaintOverrides + 1} {
		t.Run(fmt.Sprint("union=", n), func(t *testing.T) {
			r, h := setup(t, true)
			mark := func() {
				h.do(func() {
					for i := range n {
						h.w.state(r.id(i)).setHovered(true)
					}
					h.w.markPaintState(r.id(0))
				})
			}
			if n == maxPaintOverrides {
				expectNoBuild(t, h, "64 style-dirty readers", mark)
				assertStateRepaint(t, h, true)
				if got := len(styleOverlay(t, h)); got != n {
					t.Errorf("overlay has %d entries, want %d", got, n)
				}
			} else {
				before := pathCountsOf(h)
				mark()
				assertStateRepaint(t, h, false)
				if after := pathCountsOf(h); after.rebuilt != before.rebuilt+1 {
					t.Errorf("65 style-dirty readers built %d views anew, want the rows view", after.rebuilt-before.rebuilt)
				}
				expectOverlay(t, h)
			}
			for i := range n {
				if painted, _ := paintedStyle(t, h, r.id(i)); painted.bg != styleRowHover {
					t.Fatalf("row %d painted %v", i, painted.bg)
				}
			}
		})
	}
	// classifyRestyle counts what applyRestyle sets, so the latter's own
	// fallback is reached only when the two disagree.
	t.Run("apply", func(t *testing.T) {
		r, h := setup(t, false)
		h.do(func() {
			w, p := h.w, h.w.presented
			for i := range maxPaintOverrides + 1 {
				w.state(r.id(i)).setHovered(true)
			}
			w.restyleOff = false
			w.restyle = make(map[string]restyleEntry)
			for i := range maxPaintOverrides + 1 {
				s := p.byID.get(r.id(i)).style
				s.Background(styleRowHover)
				w.restyle[r.id(i)] = restyleEntry{style: s}
			}
			f := *p
			f.paintOverrides, f.paintTextColors = nil, nil
			b := &builder{w: w, f: &f}
			b.applyRestyle()
			if !w.restyleOff || !b.restart || f.paintOverrides != nil || len(w.restyle) != 0 {
				t.Errorf("overflowing overlay: off=%v restart=%v overrides=%d restyle=%d",
					w.restyleOff, b.restart, len(f.paintOverrides), len(w.restyle))
			}
			if c := w.views[r.rows].build; c != nil && !c.stale {
				t.Error("an overflowing overlay kept the readers' build")
			}
			w.markDirty()
		})
		noErrors(t, h)
		expectOverlay(t, h)
		expectBg(t, h, r.id(maxPaintOverrides), styleRowHover)
	})
}

func TestStateStyleLayoutFallback(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		r := newStyleRows(4)
		r.hover = func(s *Style) { s.Padding(4) }
		h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		r1, r2 := r.id(1), r.id(2)
		p2 := rowPoint(t, h, r2)
		restyled, kept := readerCounts(h)
		before := pathCountsOf(h)
		movePointer(h, rowPoint(t, h, r1))
		assertStateRepaint(t, h, false)
		if after := pathCountsOf(h); after.rebuilt != before.rebuilt+1 {
			t.Errorf("a layout-level hover built %d views anew, want the rows view", after.rebuilt-before.rebuilt)
		}
		expectOverlay(t, h)
		if _, built := paintedStyle(t, h, r1); built.padding[0] != 4 {
			t.Errorf("hovered row built with padding %v", built.padding)
		}
		before = pathCountsOf(h)
		h.do(func() {
			h.w.pointer(pe(pMove, p2))
			h.w.markDirty()
		})
		noErrors(t, h)
		if after := pathCountsOf(h); after.rebuilt != before.rebuilt+1 {
			t.Errorf("a layout-level hover in a full frame built %d views anew, want the rows view", after.rebuilt-before.rebuilt)
		}
		expectOverlay(t, h)
		_, b1 := paintedStyle(t, h, r1)
		_, b2 := paintedStyle(t, h, r2)
		if b1.padding[0] != 0 || b2.padding[0] != 4 {
			t.Errorf("rows built with paddings %v and %v", b1.padding, b2.padding)
		}
		if rs, k := readerCounts(h); rs != restyled || k != kept {
			t.Errorf("layout-level styles went through the overlay: restyled %d, kept %d", rs-restyled, k-kept)
		}
	})
}

func TestStateStyleOverlayEdges(t *testing.T) {
	t.Run("failed frame", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			r := newStyleRows(4)
			h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			r1, r2 := r.id(1), r.id(2)
			p2 := rowPoint(t, h, r2)
			movePointer(h, rowPoint(t, h, r1))
			assertStateRepaint(t, h, true)
			// The state changes with a frame that fails.
			h.do(func() {
				r.extra = func(d *DivElement) { d.Child(Div().ID("rows")) }
				h.w.invalidate(r.root)
				h.w.pointer(pe(pMove, p2))
			})
			errs := len(h.Errors())
			if errs == 0 {
				t.Fatal("the duplicate ID did not fail the frame")
			}
			renders := h.Renders()
			update(h, r.root, func() { r.extra = nil })
			if len(h.Errors()) != errs {
				t.Fatal(h.Errors()[errs:])
			}
			if h.Renders() <= renders {
				t.Error("recovering rendered no view")
			}
			// Recovery may build the rows anew in their current state, or
			// reuse them with r2 in the overlay; r1 keeps no entry either way.
			if ids := styleOverlay(t, h); len(ids) > 1 || len(ids) == 1 && ids[0] != r2 {
				t.Errorf("overlay = %q, want none or [%q]", ids, r2)
			}
			expectBg(t, h, r1, styleRowBase)
			expectBg(t, h, r2, styleRowHover)
		})
	})
	t.Run("ID reuse", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			r := newStyleRows(4)
			h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			r1, r2 := r.id(1), r.id(2)
			movePointer(h, rowPoint(t, h, r1))
			expectOverlay(t, h, r1)
			update(h, r.rows, func() { r.skip = 1 })
			noErrors(t, h)
			if ids := styleOverlay(t, h); slices.Contains(ids, r1) {
				t.Errorf("overlay kept the removed row: %q", ids)
			}
			expectBg(t, h, r2, styleRowHover)
			update(h, r.rows, func() { r.skip = -1 })
			noErrors(t, h)
			styleOverlay(t, h)
			expectBg(t, h, r1, styleRowHover)
			expectBg(t, h, r2, styleRowBase)
		})
	})
	t.Run("RTL", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			r := newStyleRows(4)
			r.start = 8
			h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, LayoutDirection: LayoutDirectionRightToLeft, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			r1, r2 := r.id(1), r.id(2)
			// The 200-wide rows span x 100..300 in RTL and 0..200 in LTR:
			// x 150 stays over r2 after the direction changes.
			p2 := rowPoint(t, h, r2)
			p2.X = 150
			expectNoBuild(t, h, "hover", func() { movePointer(h, rowPoint(t, h, r1)) })
			assertStateRepaint(t, h, true)
			expectOverlay(t, h, r1)
			if s, _ := paintedStyle(t, h, r1); s.bg != styleRowHover || s.padding[1] != 8 || s.padding[3] != 0 {
				t.Errorf("RTL row painted %v with padding %v", s.bg, s.padding)
			}
			expectNoBuild(t, h, "full frame", func() {
				h.do(func() {
					h.w.pointer(pe(pMove, p2))
					h.w.markDirty()
				})
			})
			expectOverlay(t, h, r2)
			if s, _ := paintedStyle(t, h, r2); s.bg != styleRowHover || s.padding[1] != 8 || s.padding[3] != 0 {
				t.Errorf("RTL row resolved in a full frame painted %v with padding %v", s.bg, s.padding)
			}
			expectBg(t, h, r1, styleRowBase)
			before := pathCountsOf(h)
			h.do(func() { h.Window().SetLayoutDirection(LayoutDirectionLeftToRight) })
			noErrors(t, h)
			if after := pathCountsOf(h); after.rebuilt == before.rebuilt {
				t.Error("a direction change rebuilt no view")
			}
			expectOverlay(t, h)
			if _, b := paintedStyle(t, h, r2); b.bg != styleRowHover || b.padding[1] != 0 || b.padding[3] != 8 {
				t.Errorf("LTR row built %v with padding %v", b.bg, b.padding)
			}
		})
	})
	t.Run("theme", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			var seen Color
			r := newStyleRows(4)
			r.hoverColor = func(cx *Cx) Color { seen = cx.Theme().SurfaceHover; return seen }
			h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			r1, r2 := r.id(1), r.id(2)
			p2 := rowPoint(t, h, r2)
			movePointer(h, rowPoint(t, h, r1))
			assertStateRepaint(t, h, true)
			light := seen
			expectBg(t, h, r1, light)
			renders := h.Renders()
			h.Run(func(a *App) { a.SetTheme(DarkTheme()) })
			noErrors(t, h)
			if h.Renders() == renders || seen == light {
				t.Fatalf("the theme change rendered %d views, hover %v", h.Renders()-renders, seen)
			}
			expectOverlay(t, h)
			if _, b := paintedStyle(t, h, r1); b.bg != seen {
				t.Errorf("row rebuilt under the dark theme has %v, want %v", b.bg, seen)
			}
			expectNoBuild(t, h, "hover", func() { movePointer(h, p2) })
			assertStateRepaint(t, h, true)
			expectBg(t, h, r2, seen)
			expectBg(t, h, r1, styleRowBase)
		})
	})
	t.Run("windows", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			r, other := newStyleRows(4), newStyleRows(4)
			h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: verify})
			defer h.Close()
			h.Run(func(a *App) {
				a.OpenWindow(WindowOptions{Width: 300, Height: 300}, other.root).rt.verifyIncremental = verify
			})
			noErrors(t, h)
			h2 := h.Windows()[1]
			idle := func(h *Headless) bool {
				var ok bool
				h.do(func() { ok = len(h.w.styleDirty) == 0 && len(h.w.presented.paintOverrides) == 0 })
				return ok
			}
			movePointer(h, rowPoint(t, h, r.id(1)))
			assertStateRepaint(t, h, true)
			expectOverlay(t, h, r.id(1))
			if !idle(h2) {
				t.Error("hovering window 1 reached window 2")
			}
			movePointer(h2, rowPoint(t, h2, other.id(2)))
			assertStateRepaint(t, h2, true)
			expectOverlay(t, h2, other.id(2))
			expectOverlay(t, h, r.id(1))
			h.do(func() {
				if len(h.w.styleDirty) != 0 {
					t.Errorf("hovering window 2 marked window 1's %v", h.w.styleDirty)
				}
			})
		})
	})
	t.Run("relayout pass", func(t *testing.T) {
		// A pass that ends early for a list's new viewport is verified too:
		// its replay needs the reused rows' callback values of the new state.
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			r := newStyleRows(4)
			listHeight := float32(60)
			names := make([]string, 40)
			for i := range names {
				names[i] = fmt.Sprint("item", i)
			}
			items := Slice(names, func(s string) string { return s })
			r.extra = func(d *DivElement) {
				d.Child(List("list", items, func(_ *Cx, s string, _ int) Element {
					return Div().Height(20).Child(Text(s))
				}).Height(listHeight))
			}
			h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			r1 := r.id(1)
			p1 := rowPoint(t, h, r1)
			before := pathCountsOf(h)
			h.do(func() {
				listHeight = 100
				h.w.invalidate(r.root)
				h.w.pointer(pe(pMove, p1))
			})
			noErrors(t, h)
			if after := pathCountsOf(h); after.passes < before.passes+2 {
				t.Errorf("the frame built %d passes, want a relayout", after.passes-before.passes)
			}
			h.do(func() {
				if c := h.w.views[r.rows].build; c == nil || c.stale {
					t.Error("the rows view lost its build")
				}
			})
			expectOverlay(t, h, r1)
			expectBg(t, h, r1, styleRowHover)
		})
	})
}

// The oracle notices a style reader whose registration is missing: the
// full frame reuses its build without its new state.
func TestStateStyleVerifyMissedRegistration(t *testing.T) {
	r := newStyleRows(4)
	h := NewHeadless(r.root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	r1 := r.id(1)
	h.do(func() {
		h.w.dropStyleWatch = r1
		h.w.invalidate(r.rows)
	})
	noErrors(t, h)
	p := rowPoint(t, h, r1)
	h.do(func() {
		h.w.pointer(pe(pMove, p))
		h.w.markDirty()
	})
	if len(h.Errors()) == 0 {
		t.Fatal("verification missed a style reader without a registration")
	}
}

// Painter.DrawText's default color is the painted text color of the Canvas, not
// the one its build inherited.
func TestStateStyleCanvasDefaultTextColor(t *testing.T) {
	expectGlyphs := func(t *testing.T, h *Headless, step string, want, not Color) {
		t.Helper()
		if n, m := glyphsColored(h, want), glyphsColored(h, not); n == 0 || m != 0 {
			t.Errorf("%s: %d glyphs in %v, %d in %v", step, n, want, m, not)
		}
	}
	// A row's hover text color reaches the Canvas through the style
	// overlay while the row's view build is kept.
	t.Run("hover", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			calls := 0
			rows := newView(func(*Cx) Element {
				return Div().ID("rows").Column().Width(200).Child(
					Div().ID("r0").Width(200).Height(40).Shrink(0).TextColor(styleLabelBase).
						HoverStyle(func(s *Style) { s.TextColor(styleLabelHover) }).
						Child(Canvas(func(p *Painter) {
							calls++
							p.DrawText(4, 30, "Ab", TextStyle{Size: 16})
						}).Width(200).Height(40)),
					Div().ID("r1").Width(200).Height(40).Shrink(0),
				)
			})
			root := newView(func(*Cx) Element { return Div().ID("root").Column().Child(Embed(rows)) })
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			expectGlyphs(t, h, "first frame", styleLabelBase, styleLabelHover)
			r0 := "root/rows/r0"
			p0, p1 := rowPoint(t, h, r0), rowPoint(t, h, "root/rows/r1")
			callsNow := func() (n int) {
				h.do(func() { n = calls })
				return n
			}

			// A Canvas makes the frame colorUnsafe, so a state change
			// takes a full frame, never a paint-only repaint. The frame
			// keeps the view build, restyles the row through the overlay
			// and runs the Canvas callback again on a fresh scene.
			before := callsNow()
			expectNoBuild(t, h, "hover", func() { movePointer(h, p0) })
			assertStateRepaint(t, h, false)
			h.do(func() {
				if !h.w.presented.colorUnsafe {
					t.Error("a frame with a Canvas is not colorUnsafe")
				}
			})
			if callsNow() == before {
				t.Error("the hover frame did not run the Canvas callback")
			}
			expectOverlay(t, h, r0)
			expectGlyphs(t, h, "hover", styleLabelHover, styleLabelBase)

			before = callsNow()
			expectNoBuild(t, h, "leave", func() { movePointer(h, p1) })
			assertStateRepaint(t, h, false)
			if callsNow() == before {
				t.Error("the leave frame did not run the Canvas callback")
			}
			expectOverlay(t, h)
			expectGlyphs(t, h, "leave", styleLabelBase, styleLabelHover)
		})
	})
	// A dynamic text color binding above the Canvas reaches it too. This
	// gap predates ADR-095: Painter.DrawText read the built color.
	t.Run("binding", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			var fg Value[Color]
			fg.Set(styleLabelBase)
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Size(200).TextColorFrom(&fg).Child(
					Canvas(func(p *Painter) { p.DrawText(4, 30, "Ab", TextStyle{Size: 16}) }).Width(200).Height(40))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			expectGlyphs(t, h, "first frame", styleLabelBase, styleLabelHover)
			h.do(func() { fg.Set(styleLabelHover) })
			noErrors(t, h)
			expectGlyphs(t, h, "binding", styleLabelHover, styleLabelBase)
			h.do(func() { fg.Set(styleLabelBase) })
			noErrors(t, h)
			expectGlyphs(t, h, "binding back", styleLabelBase, styleLabelHover)
		})
	})
}
