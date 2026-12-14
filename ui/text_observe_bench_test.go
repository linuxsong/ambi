package ui

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

type labelBindingMode uint8

const (
	labelBindingPlain labelBindingMode = iota
	labelBindingTextFrom
	labelBindingTextFunc
	labelBindingObserve
)

type labelBindingTreeView struct {
	Observed
	count int
	mode  labelBindingMode
	label Value[string]
	tick  Value[int]
	rows  []Value[string]
	ticks []Value[int]
}

func newLabelBindingFifthTree(count int, mode labelBindingMode) *labelBindingTreeView {
	v := &labelBindingTreeView{count: count, mode: mode}
	v.label.Set("tick 0")
	return v
}

func (v *labelBindingTreeView) Render(*Cx) Element {
	col := observableColumn()
	if len(v.rows) != 0 || len(v.ticks) != 0 {
		for i := range v.count {
			idx := i
			var row Element
			switch v.mode {
			case labelBindingTextFrom:
				row = Div().ID(fmt.Sprint("r", idx)).Row().Gap(8).
					Child(TextFrom(&v.rows[idx]).Grow(1)).Child(Text(fmt.Sprint(idx * 7)))
			case labelBindingTextFunc:
				row = Div().ID(fmt.Sprint("r", idx)).Row().Gap(8).
					Child(TextFunc(func(at FrameClock) string {
						return fmt.Sprint("tick ", v.ticks[idx].Get(at))
					}).Grow(1)).Child(Text(fmt.Sprint(idx * 7)))
			case labelBindingObserve:
				row = Observe(func(cx *Cx) Element {
					return observableRow(idx, v.ticks[idx].Get(cx), nil)
				})
			}
			col.Child(row)
		}
		return observableTreeElement(col, false)
	}
	for i := range v.count {
		if i != 5 {
			col.Child(observableRow(i, 0, nil))
			continue
		}
		switch v.mode {
		case labelBindingPlain:
			col.Child(observableRow(i, 0, nil))
		case labelBindingTextFrom:
			col.Child(Div().ID("r5").Row().Gap(8).
				Child(TextFrom(&v.label).Grow(1)).Child(Text(fmt.Sprint(5 * 7))))
		case labelBindingTextFunc:
			col.Child(Div().ID("r5").Row().Gap(8).
				Child(TextFunc(func(at FrameClock) string {
					return fmt.Sprint("tick ", v.tick.Get(at))
				}).Grow(1)).Child(Text(fmt.Sprint(5 * 7))))
		case labelBindingObserve:
			col.Child(Observe(func(cx *Cx) Element {
				return observableRow(5, v.tick.Get(cx), nil)
			}))
		}
	}
	return observableTreeElement(col, false)
}

func BenchmarkLargeTreeLabelBinding(b *testing.B) {
	for _, tc := range []struct {
		name string
		mode labelBindingMode
	}{
		{"TextFrom", labelBindingTextFrom},
		{"TextFunc", labelBindingTextFunc},
		{"Observe", labelBindingObserve},
	} {
		for _, count := range []int{300, 3000, 30000} {
			b.Run(fmt.Sprintf("%s/%d", tc.name, count), func(b *testing.B) {
				v := newLabelBindingFifthTree(count, tc.mode)
				h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
				defer h.Close()
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				var renders0 int
				h.do(func() { renders0 = h.w.renders })
				b.ReportAllocs()
				b.ResetTimer()
				for i := range b.N {
					h.do(func() {
						if tc.mode == labelBindingTextFrom {
							v.label.Set(fmt.Sprint("tick ", i+1))
						} else {
							v.tick.Set(i + 1)
						}
						h.w.produceFrame(true)
					})
				}
				b.StopTimer()
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				var renders1 int
				var label string
				h.do(func() {
					renders1 = h.w.renders
					if row := h.w.presented.byID.get("col/r5"); row != nil {
						label = row.children[0].text
					}
				})
				if want := fmt.Sprint("tick ", b.N); label != want {
					b.Fatalf("fifth row displays %q, want %q", label, want)
				}
				if renders1 != renders0 {
					b.Fatalf("expected 0 root View renders, got %d -> %d", renders0, renders1)
				}
			})
		}
	}
}

func TestLabelBindingEquivalence(t *testing.T) {
	const rows = 300
	vValue := &observableBenchmarkTree{count: rows}
	vFrom := newLabelBindingFifthTree(rows, labelBindingTextFrom)
	vFunc := newLabelBindingFifthTree(rows, labelBindingTextFunc)
	vObs := newLabelBindingFifthTree(rows, labelBindingObserve)

	hv := NewHeadless(vValue, HeadlessOptions{Width: 800, Height: 600})
	defer hv.Close()
	hf := NewHeadless(vFrom, HeadlessOptions{Width: 800, Height: 600})
	defer hf.Close()
	hfn := NewHeadless(vFunc, HeadlessOptions{Width: 800, Height: 600})
	defer hfn.Close()
	ho := NewHeadless(vObs, HeadlessOptions{Width: 800, Height: 600})
	defer ho.Close()

	for step := range 5 {
		if step > 0 {
			txt := fmt.Sprint("tick ", step)
			hv.Run(func(*App) { vValue.tick.Set(step) })
			hf.Run(func(*App) { vFrom.label.Set(txt) })
			hfn.Run(func(*App) { vFunc.tick.Set(step) })
			ho.Run(func(*App) { vObs.tick.Set(step) })
		}
		noErrors(t, hv)
		noErrors(t, hf)
		noErrors(t, hfn)
		noErrors(t, ho)
		for i := range rows {
			id := fmt.Sprintf("col/r%d", i)
			nv := presentedNode(hv, id)
			nf := presentedNode(hf, id)
			nfn := presentedNode(hfn, id)
			no := presentedNode(ho, id)
			if nv == nil || nf == nil || nfn == nil || no == nil ||
				len(nv.children) != 2 || len(nf.children) != 2 || len(nfn.children) != 2 || len(no.children) != 2 {
				t.Fatalf("step %d row %d malformed", step, i)
			}
			if nv.children[0].text != nf.children[0].text ||
				nv.children[0].text != nfn.children[0].text ||
				nv.children[0].text != no.children[0].text ||
				nv.children[1].text != nf.children[1].text ||
				nv.children[1].text != nfn.children[1].text ||
				nv.children[1].text != no.children[1].text {
				t.Fatalf("step %d row %d text mismatch: value=%q from=%q func=%q obs=%q",
					step, i, nv.children[0].text, nf.children[0].text, nfn.children[0].text, no.children[0].text)
			}
			if nv.bounds != nf.bounds || nv.bounds != nfn.bounds || nv.bounds != no.bounds {
				t.Fatalf("step %d row %d bounds mismatch: v=%+v from=%+v func=%+v obs=%+v",
					step, i, nv.bounds, nf.bounds, nfn.bounds, no.bounds)
			}
		}
	}
}

func TestTextObserveInitialHeap(t *testing.T) {
	kind := os.Getenv("AMBI_TEXT_OBSERVE_HEAP")
	if kind == "" {
		t.Skip("set AMBI_TEXT_OBSERVE_HEAP to plain, textfrom, textfunc, or observe for an isolated heap sample")
	}
	var mode labelBindingMode
	switch kind {
	case "plain":
		mode = labelBindingPlain
	case "textfrom":
		mode = labelBindingTextFrom
	case "textfunc":
		mode = labelBindingTextFunc
	case "observe":
		mode = labelBindingObserve
	default:
		t.Fatalf("unknown AMBI_TEXT_OBSERVE_HEAP %q (want plain, textfrom, textfunc, or observe)", kind)
	}
	rows, err := strconv.Atoi(os.Getenv("AMBI_TEXT_OBSERVE_ROWS"))
	if err != nil || (rows != 3000 && rows != 30000) {
		t.Fatal("set AMBI_TEXT_OBSERVE_ROWS to 3000 or 30000")
	}
	scope := os.Getenv("AMBI_TEXT_OBSERVE_SCOPE")
	if scope == "" {
		scope = "all"
	}

	h := headless(t, newView(func(*Cx) Element { return Text("host") }))
	before := memoLiveBytes()
	started := time.Now()

	var root *labelBindingTreeView
	if scope == "fifth" || mode == labelBindingPlain {
		root = newLabelBindingFifthTree(rows, mode)
	} else {
		root = &labelBindingTreeView{count: rows, mode: mode}
		if mode == labelBindingTextFrom {
			root.rows = make([]Value[string], rows)
			for i := range rows {
				root.rows[i].Set(fmt.Sprint("tick ", i))
			}
		} else {
			root.ticks = make([]Value[int], rows)
			for i := range rows {
				root.ticks[i].Set(i)
			}
		}
	}

	var window *windowRuntime
	h.Run(func(a *App) { window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, root) })
	first := time.Since(started)

	if row := window.presented.byID.get("col/r5"); row == nil {
		t.Fatal("the first measured frame did not present row 5")
	}
	live := memoLiveBytes()

	rowVals := root.rows
	rowTicks := root.ticks
	singleLabel := &root.label
	singleTick := &root.tick
	root = nil

	var remainReaders int
	h.Run(func(*App) {
		window.closeRuntime()
		remainReaders = len(window.values.readers)
		window = nil
	})
	if remainReaders != 0 {
		t.Fatalf("closed window retained %d value readers", remainReaders)
	}
	if singleLabel.source.hasReaders() || singleTick.source.hasReaders() {
		t.Fatal("closed window retained single-row subscriber")
	}
	for i := range rowVals {
		if rowVals[i].source.hasReaders() {
			t.Fatalf("rowVals[%d] retained subscriber after closeRuntime", i)
		}
	}
	for i := range rowTicks {
		if rowTicks[i].source.hasReaders() {
			t.Fatalf("rowTicks[%d] retained subscriber after closeRuntime", i)
		}
	}
	closed := memoLiveBytes()
	noErrors(t, h)
	t.Logf("heap kind=%s scope=%s rows=%d first_ns=%d before_B=%d live_B=%d closed_B=%d net_live_B=%d net_closed_B=%d",
		kind, scope, rows, first.Nanoseconds(), before, live, closed, live-before, closed-before)
}
