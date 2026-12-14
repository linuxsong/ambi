package ui

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

type colorBindingMode uint8

const (
	colorBindingPlain colorBindingMode = iota
	colorBindingValueGet
	colorBindingBgFrom
	colorBindingPaintStyle
)

type colorBindingTreeView struct {
	Observed
	colors []Value[Color]
	mode   colorBindingMode
}

func newColorBindingTreeView(rows int, mode colorBindingMode) *colorBindingTreeView {
	v := &colorBindingTreeView{
		colors: make([]Value[Color], rows),
		mode:   mode,
	}
	for i := range v.colors {
		v.colors[i].Set(RGB(uint32(0x101010 + (i%64)*0x020101)))
	}
	return v
}

func (v *colorBindingTreeView) Render(cx *Cx) Element {
	col := observableColumn()
	for i := range v.colors {
		idx := i
		row := Div().ID(fmt.Sprint("r", idx)).Row().Height(24).Shrink(0).Gap(8).
			Child(Text(fmt.Sprint("row ", idx)).Grow(1)).
			Child(Text(fmt.Sprint(idx * 7)))
		switch v.mode {
		case colorBindingPlain:
			row.Background(RGB(uint32(0x101010 + (idx%64)*0x020101)))
		case colorBindingValueGet:
			row.Background(v.colors[idx].Get(cx))
		case colorBindingBgFrom:
			row.BackgroundFrom(&v.colors[idx])
		case colorBindingPaintStyle:
			row.PaintStyle(func(at FrameClock, s *Style) {
				s.Background(v.colors[idx].Get(at))
			})
		}
		col.Child(row)
	}
	return Div().Column().Child(col)
}

func BenchmarkLargeTreeColorBinding(b *testing.B) {
	for _, count := range []int{300, 3000, 30000} {
		for _, tc := range []struct {
			name string
			mode colorBindingMode
		}{
			{"BgFrom", colorBindingBgFrom},
			{"PaintStyle", colorBindingPaintStyle},
		} {
			b.Run(fmt.Sprintf("%s/%d", tc.name, count), func(b *testing.B) {
				v := newColorBindingTreeView(count, tc.mode)
				h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
				defer h.Close()
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				var renders0, layouts0 int
				h.do(func() {
					renders0, layouts0 = h.w.renders, h.w.layouts
				})
				b.ReportAllocs()
				b.ResetTimer()
				for i := range b.N {
					h.do(func() {
						v.colors[5].Set(RGB(uint32(0x300000 + (i+1)*13)))
						h.w.produceFrame(true)
					})
				}
				b.StopTimer()
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				var renders1, layouts1 int
				var repainted bool
				h.do(func() {
					renders1, layouts1 = h.w.renders, h.w.layouts
					repainted = h.w.presented.repainted
				})
				if !repainted || renders1 != renders0 || layouts1 != layouts0 {
					b.Fatalf("expected repaint-only: repainted=%v renders %d->%d layouts %d->%d",
						repainted, renders0, renders1, layouts0, layouts1)
				}
			})
		}
	}

	b.Run("BgFromAfter100/3000", func(b *testing.B) {
		const count = 3000
		v := newColorBindingTreeView(count, colorBindingBgFrom)
		h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
		defer h.Close()
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
		// Warm up by mutating 120 distinct visible rows across 6 scroll positions
		// so more than 64 nodes have active/historic paint bindings before timing.
		for page := range 6 {
			start := page * 20
			h.do(func() {
				h.w.state("col").setScrollY(float32(start * 26))
				h.w.invalidate(v)
				h.w.produceFrame(true)
			})
			h.do(func() {
				for j := range 20 {
					idx := start + j
					v.colors[idx].Set(RGB(uint32(0x500000 + idx*17)))
				}
				h.w.produceFrame(true)
			})
		}
		h.do(func() {
			h.w.state("col").setScrollY(0)
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
		var renders0, layouts0 int
		h.do(func() {
			renders0, layouts0 = h.w.renders, h.w.layouts
		})
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			h.do(func() {
				v.colors[5].Set(RGB(uint32(0x600000 + (i+1)*19)))
				h.w.produceFrame(true)
			})
		}
		b.StopTimer()
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
		var renders1, layouts1 int
		var repainted bool
		h.do(func() {
			renders1, layouts1 = h.w.renders, h.w.layouts
			repainted = h.w.presented.repainted
		})
		if !repainted || renders1 != renders0 || layouts1 != layouts0 {
			b.Fatalf("expected repaint-only after 120 distinct bindings: repainted=%v renders %d->%d layouts %d->%d",
				repainted, renders0, renders1, layouts0, layouts1)
		}
	})

	b.Run("OffscreenNoop/3000", func(b *testing.B) {
		const count = 3000
		const offIdx = 2500
		v := newColorBindingTreeView(count, colorBindingBgFrom)
		h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
		defer h.Close()
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
		var renders0, layouts0 int
		var gen0 uint64
		var subs int
		h.do(func() {
			renders0, layouts0, gen0 = h.w.renders, h.w.layouts, h.w.gen
			subs = valueSubscriberCount(&v.colors[offIdx].source)
		})
		if subs != 0 {
			b.Fatalf("offscreen row %d subscribers = %d, want 0", offIdx, subs)
		}
		var scheduledFrame bool
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			h.do(func() {
				v.colors[offIdx].Set(RGB(uint32(0x700000 + (i+1)*23)))
				if h.w.needsFrame {
					scheduledFrame = true
				}
				h.w.produceFrame(true)
			})
		}
		b.StopTimer()
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
		var renders1, layouts1 int
		var gen1 uint64
		h.do(func() {
			renders1, layouts1, gen1 = h.w.renders, h.w.layouts, h.w.gen
		})
		if scheduledFrame || renders1 != renders0 || layouts1 != layouts0 || gen1 != gen0 {
			b.Fatalf("offscreen mutation triggered frame: scheduled=%v renders %d->%d layouts %d->%d gen %d->%d",
				scheduledFrame, renders0, renders1, layouts0, layouts1, gen0, gen1)
		}
	})
}

func TestColorBindingEquivalence(t *testing.T) {
	const rows = 300
	vValue := newColorBindingTreeView(rows, colorBindingValueGet)
	vBgFrom := newColorBindingTreeView(rows, colorBindingBgFrom)
	vPaintStyle := newColorBindingTreeView(rows, colorBindingPaintStyle)

	hv := NewHeadless(vValue, HeadlessOptions{Width: 800, Height: 600})
	defer hv.Close()
	hb := NewHeadless(vBgFrom, HeadlessOptions{Width: 800, Height: 600})
	defer hb.Close()
	hp := NewHeadless(vPaintStyle, HeadlessOptions{Width: 800, Height: 600})
	defer hp.Close()

	checkEqual := func(step string, markerColor Color) {
		t.Helper()
		noErrors(t, hv)
		noErrors(t, hb)
		noErrors(t, hp)
		for i := range rows {
			id := fmt.Sprintf("col/r%d", i)
			nv := presentedNode(hv, id)
			nb := presentedNode(hb, id)
			np := presentedNode(hp, id)
			if nv == nil || nb == nil || np == nil ||
				len(nv.children) != 2 || len(nb.children) != 2 || len(np.children) != 2 {
				t.Fatalf("%s: row %d missing or malformed", step, i)
			}
			if nv.children[0].text != nb.children[0].text || nv.children[1].text != nb.children[1].text ||
				nv.children[0].text != np.children[0].text || nv.children[1].text != np.children[1].text {
				t.Fatalf("%s: row %d text mismatch", step, i)
			}
		}
		if markerColor != (Color{}) {
			qv := quadOf(t, hv, markerColor)
			qb := quadOf(t, hb, markerColor)
			qp := quadOf(t, hp, markerColor)
			if qv != qb || qv != qp {
				t.Fatalf("%s: visible quad mismatch value=%+v bgfrom=%+v paintstyle=%+v", step, qv, qb, qp)
			}
		}
	}

	checkEqual("initial", Color{})
	var hbRenders0, hbLayouts0, hpRenders0, hpLayouts0 int
	hb.do(func() { hbRenders0, hbLayouts0 = hb.w.renders, hb.w.layouts })
	hp.do(func() { hpRenders0, hpLayouts0 = hp.w.renders, hp.w.layouts })

	steps := []struct {
		row   int
		color Color
	}{
		{5, RGB(0xe12345)},
		{10, RGB(0x22cc88)},
		{5, RGB(0x3366ff)},
	}
	for i, s := range steps {
		hv.Run(func(*App) { vValue.colors[s.row].Set(s.color) })
		hb.Run(func(*App) { vBgFrom.colors[s.row].Set(s.color) })
		hp.Run(func(*App) { vPaintStyle.colors[s.row].Set(s.color) })
		checkEqual(fmt.Sprintf("step-%d", i), s.color)

		var bRep, pRep bool
		var bRen, bLay, pRen, pLay int
		hb.do(func() { bRep, bRen, bLay = hb.w.presented.repainted, hb.w.renders, hb.w.layouts })
		hp.do(func() { pRep, pRen, pLay = hp.w.presented.repainted, hp.w.renders, hp.w.layouts })
		if !bRep || bRen != hbRenders0 || bLay != hbLayouts0 {
			t.Fatalf("step %d BgFrom expected repaint-only: repainted=%v renders %d->%d layouts %d->%d",
				i, bRep, hbRenders0, bRen, hbLayouts0, bLay)
		}
		if !pRep || pRen != hpRenders0 || pLay != hpLayouts0 {
			t.Fatalf("step %d PaintStyle expected repaint-only: repainted=%v renders %d->%d layouts %d->%d",
				i, pRep, hpRenders0, pRen, hpLayouts0, pLay)
		}
	}
}

func TestColorBindingInitialHeap(t *testing.T) {
	kind := os.Getenv("AMBI_COLOR_BINDING_HEAP")
	if kind == "" {
		t.Skip("set AMBI_COLOR_BINDING_HEAP to plain, bgfrom, or paintstyle for an isolated heap sample")
	}
	var mode colorBindingMode
	switch kind {
	case "plain":
		mode = colorBindingPlain
	case "bgfrom":
		mode = colorBindingBgFrom
	case "paintstyle":
		mode = colorBindingPaintStyle
	default:
		t.Fatalf("unknown AMBI_COLOR_BINDING_HEAP %q (want plain, bgfrom, or paintstyle)", kind)
	}
	rows, err := strconv.Atoi(os.Getenv("AMBI_COLOR_BINDING_ROWS"))
	if err != nil || (rows != 3000 && rows != 30000) {
		t.Fatal("set AMBI_COLOR_BINDING_ROWS to 3000 or 30000")
	}

	h := headless(t, newView(func(*Cx) Element { return Text("host") }))
	before := memoLiveBytes()
	started := time.Now()

	root := newColorBindingTreeView(rows, mode)
	var window *windowRuntime
	h.Run(func(a *App) { window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, root) })
	first := time.Since(started)

	if row := window.presented.byID.get("col/r5"); row == nil {
		t.Fatal("the first measured frame did not present row 5")
	}
	var subs int
	for i := range root.colors {
		if root.colors[i].source.hasReaders() {
			subs++
		}
	}
	if mode == colorBindingPlain {
		if subs != 0 {
			t.Fatalf("plain tree subs = %d, want 0", subs)
		}
	} else {
		if subs == 0 || subs >= 64 {
			t.Fatalf("%s viewport subs = %d, want in (0, 64) for %d rows", kind, subs, rows)
		}
	}
	live := memoLiveBytes()

	colors := root.colors
	root = nil
	var remainCanvases int
	h.Run(func(*App) {
		window.closeRuntime()
		remainCanvases = len(window.values.canvases)
		window = nil
	})
	if remainCanvases != 0 {
		t.Fatalf("closed window retained %d canvas/paint readers", remainCanvases)
	}
	for i := range colors {
		if colors[i].source.hasReaders() {
			t.Fatalf("row %d retained subscriber after closeRuntime", i)
		}
	}
	closed := memoLiveBytes()
	noErrors(t, h)
	t.Logf("heap kind=%s rows=%d subs=%d first_ns=%d before_B=%d live_B=%d closed_B=%d net_live_B=%d net_closed_B=%d",
		kind, rows, subs, first.Nanoseconds(), before, live, closed, live-before, closed-before)
}
