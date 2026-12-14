package ui

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestKeySelectorInitialHeap(t *testing.T) {
	kind := os.Getenv("AMBI_KEY_SELECTOR_HEAP")
	if kind == "" {
		t.Skip("set AMBI_KEY_SELECTOR_HEAP to row-value or selector for an isolated heap sample")
	}
	rows, err := strconv.Atoi(os.Getenv("AMBI_KEY_SELECTOR_ROWS"))
	if err != nil || (rows != 3000 && rows != 30000) {
		t.Fatal("set AMBI_KEY_SELECTOR_ROWS to 3000 or 30000")
	}
	h := headless(t, newView(func(*Cx) Element { return Text("host") }))
	before := keySelectorLiveBytes()
	started := time.Now()

	var root View
	var selector *KeySelector[int]
	var selected *Value[SelectedKey[int]]
	switch kind {
	case "selector":
		tree := newKeySelectorBenchmarkTree(rows)
		root, selector, selected = tree, tree.selector, tree.selected
	case "row-value":
		items := make([]*selectionBenchmarkRowValue, rows)
		for i := range items {
			items[i] = &selectionBenchmarkRowValue{index: i}
		}
		items[0].selected.Set(true)
		root = newView(func(*Cx) Element {
			col := observableColumn()
			for _, row := range items {
				col.Child(row)
			}
			return observableTreeElement(col, false)
		})
	default:
		t.Fatalf("unknown AMBI_KEY_SELECTOR_HEAP %q (want row-value or selector)", kind)
	}

	var window *windowRuntime
	h.Run(func(a *App) { window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, root) })
	first := time.Since(started)
	row := window.presented.byID.get("col/r0")
	if row == nil || row.children[0].text != selectionBenchmarkLabel(0, true) {
		t.Fatal("the first measured frame did not show the initial selection")
	}
	live := keySelectorLiveBytes()
	root = nil
	h.Run(func(*App) { window.closeRuntime(); window = nil })
	closed := keySelectorLiveBytes()
	if selector != nil {
		checkKeySelectorClosed(t, h, selector, selected)
	}
	noErrors(t, h)
	t.Logf("heap kind=%s rows=%d first_ns=%d before_B=%d live_B=%d closed_B=%d net_live_B=%d net_closed_B=%d",
		kind, rows, first.Nanoseconds(), before, live, closed, live-before, closed-before)
	runtime.KeepAlive(selector)
	runtime.KeepAlive(selected)
}

func keySelectorLiveBytes() int64 {
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return int64(mem.HeapAlloc)
}

func keySelectorRSSBytes(t *testing.T) int64 {
	t.Helper()
	out, err := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		t.Fatal(err)
	}
	kib, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return kib * 1024
}

func checkKeySelectorClosed[K comparable](t *testing.T, h *Headless, s *KeySelector[K], src *Value[SelectedKey[K]]) {
	t.Helper()
	domain := h.w.app.values
	if s.entries != nil || s.windows != nil || s.downstream != nil || s.node.source.hasReaders() ||
		src.source.hasReaders() || domain.hasPendingDerived() {
		t.Fatalf("closed selector retained state: entries=%d windows=%d downstream=%d nodeSubs=%d srcSubs=%d pending=%v",
			len(s.entries), len(s.windows), len(s.downstream),
			valueSubscriberCount(&s.node.source), valueSubscriberCount(&src.source), domain.hasPendingDerived())
	}
}

type churnDirectOrdinaryRow struct {
	ComponentBase
	index    int
	offset   *Value[int]
	selected *Value[SelectedKey[int]]
}

func (r *churnDirectOrdinaryRow) Build(cx *Cx) Element {
	key := r.offset.Get(cx) + r.index
	sel, ok := r.selected.Get(cx).Key()
	return Text(fmt.Sprint(ok && sel == key)).ID(fmt.Sprint("d", r.index))
}

type churnDirectSelectorRow struct {
	ComponentBase
	index    int
	offset   *Value[int]
	selector *KeySelector[int]
}

func (r *churnDirectSelectorRow) Build(cx *Cx) Element {
	key := r.offset.Get(cx) + r.index
	return Text(fmt.Sprint(r.selector.IsSelected(cx, key))).ID(fmt.Sprint("d", r.index))
}

type churnDerivedRow struct {
	ComponentBase
	index   int
	derived *Derived[bool]
}

func (r *churnDerivedRow) Build(cx *Cx) Element {
	return Text(fmt.Sprint(r.derived.Get(cx))).ID(fmt.Sprint("s", r.index))
}

type churnTreeView struct {
	Observed
	rows []Element
}

func (v *churnTreeView) Render(*Cx) Element {
	col := Div().Column()
	for _, row := range v.rows {
		col.Child(row)
	}
	return col
}

// TestKeySelectorChurn runs 30 minutes of symmetric key churn (200 direct row
// components + 100 downstream Derived row components) with a window reopen
// every 30 seconds and per-minute forced-GC samples.
func TestKeySelectorChurn(t *testing.T) {
	variant := os.Getenv("AMBI_KEY_SELECTOR_CHURN")
	if variant == "" {
		t.Skip("set AMBI_KEY_SELECTOR_CHURN to ordinary or selector for the 30-minute churn test")
	}
	if variant != "ordinary" && variant != "selector" {
		t.Fatalf("unknown AMBI_KEY_SELECTOR_CHURN %q (want ordinary or selector)", variant)
	}

	const (
		totalRows   = 300
		directCount = 200
		derivedRows = totalRows - directCount
	)
	var selected Value[SelectedKey[int]]
	var offset Value[int]
	var selector *KeySelector[int]
	if variant == "selector" {
		selector = NewKeySelector(&selected)
	}
	h := headless(t, newView(func(*Cx) Element { return Text("host") }))

	newRoot := func() View {
		rows := make([]Element, 0, totalRows)
		for i := range directCount {
			if variant == "selector" {
				rows = append(rows, &churnDirectSelectorRow{index: i, offset: &offset, selector: selector})
			} else {
				rows = append(rows, &churnDirectOrdinaryRow{index: i, offset: &offset, selected: &selected})
			}
		}
		for i := range derivedRows {
			idx := directCount + i
			var d *Derived[bool]
			if variant == "selector" {
				d = Derive(func(at ReadContext) bool {
					return selector.IsSelected(at, offset.Get(at)+idx)
				})
			} else {
				d = Derive(func(at ReadContext) bool {
					key := offset.Get(at) + idx
					sel, ok := selected.Get(at).Key()
					return ok && sel == key
				})
			}
			rows = append(rows, &churnDerivedRow{index: i, derived: d})
		}
		return &churnTreeView{rows: rows}
	}

	var window *windowRuntime
	h.Run(func(a *App) { window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, newRoot()) })
	started := time.Now()
	minute := time.Minute
	nextSample := minute
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	checkActiveInvariants := func(cycle int) {
		if variant == "selector" {
			if len(selector.entries) != totalRows || len(selector.windows) != 1 || len(selector.downstream) != derivedRows ||
				valueSubscriberCount(&selected.source) != 1 || selector.windows[window].active != directCount || selector.windows[window].staged != 0 {
				t.Fatalf("cycle %d selector state: keys=%d windows=%d direct=%d staged=%d downstream=%d upstream=%d",
					cycle, len(selector.entries), len(selector.windows),
					selector.windows[window].active, selector.windows[window].staged,
					len(selector.downstream), valueSubscriberCount(&selected.source))
			}
		} else {
			if subs := valueSubscriberCount(&selected.source); subs != totalRows {
				t.Fatalf("cycle %d ordinary state: selected subscribers=%d, want %d", cycle, subs, totalRows)
			}
		}
	}
	checkClosedInvariants := func() {
		if variant == "selector" {
			checkKeySelectorClosed(t, h, selector, &selected)
		} else if selected.source.hasReaders() {
			t.Fatalf("closed window retained ordinary selection subscribers: %d", valueSubscriberCount(&selected.source))
		}
		if offset.source.hasReaders() {
			t.Fatalf("closed window retained offset subscribers: %d", valueSubscriberCount(&offset.source))
		}
	}

	checkActiveInvariants(0)
	for cycle := 1; ; cycle++ {
		<-ticker.C
		if cycle%30 == 0 {
			h.Run(func(*App) { window.closeRuntime(); window = nil })
			checkClosedInvariants()
		}
		h.Run(func(a *App) {
			first := cycle * totalRows
			offset.Set(first)
			if cycle%10 == 0 {
				selected.Set(SelectedKey[int]{})
			} else {
				sel, err := NewSelectedKey(first + cycle%totalRows)
				if err != nil {
					t.Fatal(err)
				}
				selected.Set(sel)
			}
			if window == nil {
				window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, newRoot())
			}
		})
		noErrors(t, h)
		checkActiveInvariants(cycle)
		if elapsed := time.Since(started); elapsed >= nextSample {
			if variant == "selector" {
				t.Logf("churn variant=selector minutes=%d cycles=%d keys=%d direct=%d downstream=%d staged=%d upstream=%d live_B=%d rss_B=%d",
					int(nextSample/minute), cycle, len(selector.entries), selector.windows[window].active,
					len(selector.downstream), selector.windows[window].staged,
					valueSubscriberCount(&selected.source), keySelectorLiveBytes(), keySelectorRSSBytes(t))
			} else {
				t.Logf("churn variant=ordinary minutes=%d cycles=%d direct=%d downstream=%d total_subs=%d live_B=%d rss_B=%d",
					int(nextSample/minute), cycle, directCount, derivedRows,
					valueSubscriberCount(&selected.source), keySelectorLiveBytes(), keySelectorRSSBytes(t))
			}
			if nextSample == 30*minute {
				break
			}
			nextSample += minute
		}
	}
	h.Run(func(*App) { window.closeRuntime(); window = nil })
	checkClosedInvariants()
	if variant == "selector" {
		t.Logf("churn closed variant=selector keys=%d upstream=%d live_B=%d rss_B=%d",
			len(selector.entries), valueSubscriberCount(&selected.source), keySelectorLiveBytes(), keySelectorRSSBytes(t))
	} else {
		t.Logf("churn closed variant=ordinary total_subs=%d live_B=%d rss_B=%d",
			valueSubscriberCount(&selected.source), keySelectorLiveBytes(), keySelectorRSSBytes(t))
	}
	runtime.KeepAlive(selector)
	runtime.KeepAlive(&selected)
	runtime.KeepAlive(&offset)
}
