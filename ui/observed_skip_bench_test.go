package ui

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

type observedComponentRow struct {
	ComponentBase
	Observed
	index, tick int
}

func (r *observedComponentRow) Build(*Cx) Element {
	return observableRow(r.index, r.tick, nil).HoverStyle(func(s *Style) { s.Background(RGB(0x1e2832)) })
}

func observedOwnerRenderView(rows int, kind string, tick *int) View {
	if kind == "plain" || kind == "memo" {
		return memoOwnerRenderView(rows, kind == "memo", tick)
	}
	return newView(func(*Cx) Element {
		col := observableColumn()
		for i := range rows {
			rowTick := 0
			if i == 5 {
				rowTick = *tick
			}
			col.Child(&observedComponentRow{index: i, tick: rowTick})
		}
		return Div().Column().Child(col)
	})
}

func TestObservedOwnerRenderEquivalence(t *testing.T) {
	const rows = 300
	plainTick, memoTick, obsTick := 0, 0, 0
	plainView := observedOwnerRenderView(rows, "plain", &plainTick)
	memoView := observedOwnerRenderView(rows, "memo", &memoTick)
	obsView := observedOwnerRenderView(rows, "observed", &obsTick)

	hp := NewHeadless(plainView, HeadlessOptions{Width: 800, Height: 600})
	defer hp.Close()
	hm := NewHeadless(memoView, HeadlessOptions{Width: 800, Height: 600})
	defer hm.Close()
	ho := NewHeadless(obsView, HeadlessOptions{Width: 800, Height: 600})
	defer ho.Close()

	checkEqual := func(step string) {
		t.Helper()
		obsNoErrors(t, hp)
		obsNoErrors(t, hm)
		obsNoErrors(t, ho)
		for i := range rows {
			id := fmt.Sprintf("col/r%d", i)
			np := presentedNode(hp, id)
			nm := presentedNode(hm, id)
			no := presentedNode(ho, id)
			if np == nil || nm == nil || no == nil ||
				len(np.children) != 2 || len(nm.children) != 2 || len(no.children) != 2 {
				t.Fatalf("%s: row %d missing or malformed: plain=%v memo=%v observed=%v", step, i, np, nm, no)
			}
			if np.children[0].text != nm.children[0].text || np.children[1].text != nm.children[1].text ||
				np.children[0].text != no.children[0].text || np.children[1].text != no.children[1].text {
				t.Fatalf("%s: row %d text mismatch: plain=(%q,%q) memo=(%q,%q) observed=(%q,%q)",
					step, i,
					np.children[0].text, np.children[1].text,
					nm.children[0].text, nm.children[1].text,
					no.children[0].text, no.children[1].text)
			}
		}
	}

	checkEqual("initial")
	for step := 1; step <= 3; step++ {
		hp.Run(func(*App) { plainTick = step; hp.w.invalidate(plainView) })
		hm.Run(func(*App) { memoTick = step; hm.w.invalidate(memoView) })
		ho.Run(func(*App) { obsTick = step; ho.w.invalidate(obsView) })
		checkEqual(fmt.Sprintf("tick-%d", step))
	}
}

func BenchmarkLargeTreeOwnerRenderObserved(b *testing.B) {
	for _, size := range []int{300, 3000, 30000} {
		for _, kind := range []struct {
			name string
			arg  string
		}{
			{"Plain", "plain"},
			{"Memo", "memo"},
			{"Observed", "observed"},
		} {
			b.Run(fmt.Sprintf("%s/%d", kind.name, size), func(b *testing.B) {
				tick := 0
				owner := observedOwnerRenderView(size, kind.arg, &tick)
				h := NewHeadless(owner, HeadlessOptions{Width: 800, Height: 600})
				defer h.Close()
				stepFrame := func() {
					tick++
					h.w.invalidate(owner)
					h.w.produceFrame(true)
				}
				h.do(stepFrame)
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					h.do(stepFrame)
				}
				b.StopTimer()
				var label string
				h.do(func() {
					if row := h.w.presented.byID.get("col/r5"); row != nil && len(row.children) > 0 {
						label = row.children[0].text
					}
				})
				if want := fmt.Sprint("tick ", b.N+1); label != want {
					b.Fatalf("row 5 displays %q, want %q", label, want)
				}
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
			})
		}
	}
}

func TestObservedInitialHeap(t *testing.T) {
	kind := os.Getenv("AMBI_OBSERVED_HEAP")
	if kind == "" {
		t.Skip("set AMBI_OBSERVED_HEAP to plain, memo, or observed for an isolated heap sample")
	}
	if kind != "plain" && kind != "memo" && kind != "observed" {
		t.Fatalf("unknown AMBI_OBSERVED_HEAP %q (want plain, memo, or observed)", kind)
	}
	rows, err := strconv.Atoi(os.Getenv("AMBI_OBSERVED_ROWS"))
	if err != nil || (rows != 3000 && rows != 30000) {
		t.Fatal("set AMBI_OBSERVED_ROWS to 3000 or 30000")
	}

	h := headless(t, newView(func(*Cx) Element { return Text("host") }))
	before := memoLiveBytes()
	started := time.Now()

	tick := 0
	root := observedOwnerRenderView(rows, kind, &tick)
	var window *windowRuntime
	h.Run(func(a *App) { window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, root) })
	first := time.Since(started)

	row := window.presented.byID.get("col/r5")
	if row == nil || len(row.children) == 0 || row.children[0].text != "tick 0" {
		t.Fatal("the first measured frame did not present row 5")
	}
	if (kind == "memo" || kind == "observed") && len(window.skipSlots) != rows {
		t.Fatalf("skipSlots = %d, want %d", len(window.skipSlots), rows)
	}
	live := memoLiveBytes()

	root = nil
	var remainSlots, remainManaged, remainKeyed int
	h.Run(func(*App) {
		window.closeRuntime()
		remainSlots = len(window.skipSlots)
		remainManaged = len(window.managedComponents)
		remainKeyed = len(window.keyed)
		window = nil
	})
	if remainSlots != 0 || remainManaged != 0 || remainKeyed != 0 {
		t.Fatalf("closed window retained state: skipSlots=%d managed=%d keyed=%d", remainSlots, remainManaged, remainKeyed)
	}
	closed := memoLiveBytes()
	obsNoErrors(t, h)
	t.Logf("heap kind=%s rows=%d first_ns=%d before_B=%d live_B=%d closed_B=%d net_live_B=%d net_closed_B=%d",
		kind, rows, first.Nanoseconds(), before, live, closed, live-before, closed-before)
}
