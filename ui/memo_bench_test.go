package ui

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"
)

type memoOwnerRowKey struct {
	index int
	tick  int
}

func memoOwnerRenderView(rows int, useMemo bool, tick *int) View {
	return newView(func(*Cx) Element {
		col := observableColumn()
		for i := range rows {
			rowTick := 0
			if i == 5 {
				rowTick = *tick
			}
			if useMemo {
				idx := i
				col.Child(Memo(memoOwnerRowKey{index: idx, tick: rowTick}, func(*Cx) Element {
					return observableRow(idx, rowTick, nil).HoverStyle(func(s *Style) { s.Background(RGB(0x1e2832)) })
				}))
			} else {
				col.Child(&referenceComponentRow{index: i, tick: rowTick})
			}
		}
		return Div().Column().Child(col)
	})
}

func TestMemoOwnerRenderEquivalence(t *testing.T) {
	const rows = 300
	plainTick, memoTick := 0, 0
	plainView := memoOwnerRenderView(rows, false, &plainTick)
	memoView := memoOwnerRenderView(rows, true, &memoTick)

	hp := NewHeadless(plainView, HeadlessOptions{Width: 800, Height: 600})
	defer hp.Close()
	hm := NewHeadless(memoView, HeadlessOptions{Width: 800, Height: 600})
	defer hm.Close()

	checkEqual := func(step string) {
		t.Helper()
		memoNoErrors(t, hp)
		memoNoErrors(t, hm)
		for i := range rows {
			id := fmt.Sprintf("col/r%d", i)
			np := presentedNode(hp, id)
			nm := presentedNode(hm, id)
			if np == nil || nm == nil || len(np.children) != 2 || len(nm.children) != 2 {
				t.Fatalf("%s: row %d missing or malformed: plain=%v memo=%v", step, i, np, nm)
			}
			if np.children[0].text != nm.children[0].text || np.children[1].text != nm.children[1].text {
				t.Fatalf("%s: row %d text mismatch: plain=(%q,%q) memo=(%q,%q)",
					step, i, np.children[0].text, np.children[1].text, nm.children[0].text, nm.children[1].text)
			}
		}
	}

	checkEqual("initial")
	for step := 1; step <= 3; step++ {
		hp.Run(func(*App) { plainTick = step; hp.w.invalidate(plainView) })
		hm.Run(func(*App) { memoTick = step; hm.w.invalidate(memoView) })
		checkEqual(fmt.Sprintf("tick-%d", step))
	}
}

func BenchmarkLargeTreeOwnerRender(b *testing.B) {
	for _, size := range []int{300, 3000, 30000} {
		for _, kind := range []string{"Plain", "Memo"} {
			b.Run(fmt.Sprintf("%s/%d", kind, size), func(b *testing.B) {
				tick := 0
				owner := memoOwnerRenderView(size, kind == "Memo", &tick)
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

func memoLiveBytes() int64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

func TestMemoInitialHeap(t *testing.T) {
	kind := os.Getenv("AMBI_MEMO_HEAP")
	if kind == "" {
		t.Skip("set AMBI_MEMO_HEAP to plain or memo for an isolated heap sample")
	}
	if kind != "plain" && kind != "memo" {
		t.Fatalf("unknown AMBI_MEMO_HEAP %q (want plain or memo)", kind)
	}
	rows, err := strconv.Atoi(os.Getenv("AMBI_MEMO_ROWS"))
	if err != nil || (rows != 3000 && rows != 30000) {
		t.Fatal("set AMBI_MEMO_ROWS to 3000 or 30000")
	}

	h := headless(t, newView(func(*Cx) Element { return Text("host") }))
	before := memoLiveBytes()
	started := time.Now()

	tick := 0
	root := memoOwnerRenderView(rows, kind == "memo", &tick)
	var window *windowRuntime
	h.Run(func(a *App) { window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, root) })
	first := time.Since(started)

	row := window.presented.byID.get("col/r5")
	if row == nil || len(row.children) == 0 || row.children[0].text != "tick 0" {
		t.Fatal("the first measured frame did not present row 5")
	}
	if kind == "memo" && len(window.skipSlots) != rows {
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
	memoNoErrors(t, h)
	t.Logf("heap kind=%s rows=%d first_ns=%d before_B=%d live_B=%d closed_B=%d net_live_B=%d net_closed_B=%d",
		kind, rows, first.Nanoseconds(), before, live, closed, live-before, closed-before)
}
