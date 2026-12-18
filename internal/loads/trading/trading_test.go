package trading

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// BenchmarkTrading measures a frame of the trading workstation: one Step
// changing the given number of cells, then the frame it invalidates.
func BenchmarkTrading(b *testing.B) {
	for _, cells := range []int{50, 300} {
		b.Run("cells="+strconv.Itoa(cells), func(b *testing.B) {
			var handle *ui.Handle
			ws := New(Options{Seed: 1, OnStart: func(h *ui.Handle) { handle = h }})
			h := ui.NewHeadless(ws, ui.HeadlessOptions{Width: 1440, Height: 900, ManualClock: true})
			defer h.Close()
			changed := 0
			update := func(cx *ui.Cx) { changed += ws.Step(cx, cells).Cells() }
			step := func(*ui.App) { handle.Update(update) }
			for range 120 { // a simulated second, past the first candle
				h.Run(step)
			}
			changed = 0
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for range b.N {
				h.Run(step)
			}
			b.StopTimer()
			b.ReportMetric(float64(changed)/float64(b.N), "cells/op")
			if errs := h.Errors(); len(errs) > 0 {
				b.Fatal(errs)
			}
		})
	}
}

// TestTrading runs the workstation for a while. Each Step must change at
// most its budget of cells and nearly all of it, its counts must match a
// recount of the formatted values, and the window must show the values.
func TestTrading(t *testing.T) {
	const seed = 7
	var handle *ui.Handle
	ws := New(Options{Seed: seed, OnStart: func(h *ui.Handle) { handle = h }})
	h := ui.NewHeadless(ws, ui.HeadlessOptions{Width: 1440, Height: 900, ManualClock: true})
	defer h.Close()
	if handle == nil {
		t.Fatal("OnStart did not run")
	}
	twin := newMarket(seed, time.Second/120)
	budgets := []int{50, 150, 300}
	short := map[int]int{} // budget - changed cells, by number of steps
	for i := range 200 {
		budget := budgets[i%len(budgets)]
		var got Changes
		var before, after []string
		var added int64
		h.Run(func(*ui.App) {
			handle.Update(func(cx *ui.Cx) {
				before, added = cellTexts(ws.m), ws.m.seq
				got = ws.Step(cx, budget)
				after, added = cellTexts(ws.m), ws.m.seq-added
			})
		})
		want := Changes{Trades: tradeCells * int(added)}
		counts := []*int{panelHeader: &want.Header, panelBook: &want.Book, panelWatchlist: &want.Watchlist,
			panelChart: &want.Chart}
		for c := range before {
			if before[c] != after[c] {
				*counts[panelOf(c)]++
			}
		}
		if got != want {
			t.Fatalf("step %d: Step reported %+v, recount %+v", i, got, want)
		}
		if n := got.Cells(); n > budget || n < budget*9/10 {
			t.Fatalf("step %d: %d cells changed, budget %d", i, n, budget)
		}
		short[budget-got.Cells()]++
		twin.run(budget)
		if twin.counts != ws.m.counts || twin.clock != ws.m.clock {
			t.Fatalf("step %d: a second market with the same seed changed %v, not %v", i, twin.counts, ws.m.counts)
		}
		checkShown(t, h, ws.m)
	}
	t.Logf("steps by cells short of the budget: %v", short)
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}

	m := ws.m
	for id, want := range map[string]string{
		"ws/header/clock":                    formatMillis(m.clock),
		"ws/body/book/bid0/price":            formatPrice(m.books[sideBids][0].price),
		"ws/body/book/ask0/total":            formatCount(m.books[sideAsks][0].total),
		"ws/body/watchlist/list/AMBI/volume": formatCount(m.quotes[0].volume),
		"ws/body/right/chart/values/close":   formatPrice(m.forming().close),
		"ws/body/right/trades/list/t" + strconv.FormatInt(m.seq, 10) + "/time": formatMillis(m.tradeAt(0).time),
	} {
		if n := h.Find(id); n == nil || n.Label != want {
			t.Errorf("%s shows %v, want %q", id, n, want)
		}
	}
	if s := formatMillis(m.clock); s != "09:30:01.665" { // 200 steps of 1/120 s: 333 ticks
		t.Errorf("clock %s, want 09:30:01.665", s)
	}
}

// cellTexts returns the text of every cell Step tracks.
func cellTexts(m *market) []string {
	s := make([]string, cellCount)
	s[cellClock] = formatMillis(m.clock)
	for side := range m.books {
		for k := range m.books[side] {
			l := &m.books[side][k]
			s[bookCell(side, k, levelPrice)] = formatPrice(l.price)
			s[bookCell(side, k, levelSize)] = formatCount(l.size)
			s[bookCell(side, k, levelTotal)] = formatCount(l.total)
		}
	}
	s[cellBookLast] = formatPrice(m.last)
	for i, q := range m.quotes {
		s[quoteCell(i, quoteLast)] = formatPrice(q.last)
		s[quoteCell(i, quoteChange)] = formatSigned(q.change)
		s[quoteCell(i, quotePercent)] = formatPercent(q.percent)
		s[quoteCell(i, quoteBid)] = formatPrice(q.bid)
		s[quoteCell(i, quoteAsk)] = formatPrice(q.ask)
		s[quoteCell(i, quoteVolume)] = formatCount(q.volume)
		s[quoteCell(i, quoteTime)] = formatSeconds(q.time)
	}
	k := m.forming()
	s[chartCell(candleTime)] = formatSeconds(k.time)
	s[chartCell(candleOpen)] = formatPrice(k.open)
	s[chartCell(candleHigh)] = formatPrice(k.high)
	s[chartCell(candleLow)] = formatPrice(k.low)
	s[chartCell(candleClose)] = formatPrice(k.close)
	s[chartCell(candleVolume)] = formatCount(k.volume)
	return s
}

// checkShown checks that the window shows the market's values: every
// book and chart cell, and every cell of the watchlist and trade rows in
// view.
func checkShown(t *testing.T, h *ui.Headless, m *market) {
	t.Helper()
	want := map[string]string{"ws/header/clock": formatMillis(m.clock),
		"ws/body/book/spread/last": formatPrice(m.last)}
	for side, ids := range [][levels]string{sideAsks: askIDs, sideBids: bidIDs} {
		for k := range m.books[side] {
			l := &m.books[side][k]
			row := "ws/body/book/" + ids[k] + "/"
			want[row+"price"], want[row+"size"], want[row+"total"] = formatPrice(l.price), formatCount(l.size), formatCount(l.total)
		}
	}
	for _, q := range m.quotes {
		row := "ws/body/watchlist/list/" + q.symbol + "/"
		want[row+"symbol"], want[row+"last"] = q.symbol, formatPrice(q.last)
		want[row+"change"], want[row+"percent"] = formatSigned(q.change), formatPercent(q.percent)
		want[row+"bid"], want[row+"ask"] = formatPrice(q.bid), formatPrice(q.ask)
		want[row+"volume"], want[row+"time"] = formatCount(q.volume), formatSeconds(q.time)
	}
	k := m.forming()
	values := "ws/body/right/chart/values/"
	want[values+"time"], want[values+"open"], want[values+"high"] = formatSeconds(k.time), formatPrice(k.open), formatPrice(k.high)
	want[values+"low"], want[values+"close"], want[values+"volume"] = formatPrice(k.low), formatPrice(k.close), formatCount(k.volume)
	for i := range m.tradeCount {
		tr := m.tradeAt(i)
		row := "ws/body/right/trades/list/" + tr.key + "/"
		want[row+"time"], want[row+"price"], want[row+"size"] = formatMillis(tr.time), formatPrice(tr.price), formatCount(tr.size)
	}
	shown := map[string]int{}
	h.Tree().Walk(func(n *ui.SemNode) {
		if n.Role != "statictext" || n.ID == "" {
			return
		}
		w, ok := want[n.ID]
		if !ok {
			t.Fatalf("unexpected text %s %q", n.ID, n.Label)
		}
		if n.Label != w {
			t.Fatalf("%s shows %q, want %q", n.ID, n.Label, w)
		}
		shown[panelPrefix(n.ID)]++
	})
	// The book shows all its cells; the lists the rows in view.
	if shown["book"] != 2*levels*levelCells+1 || shown["chart"] != candleCells || shown["header"] != 1 ||
		shown["watchlist"] < 40*8 || shown["trades"] < 15*3 {
		t.Fatalf("shown cells by panel: %v", shown)
	}
	newest := "ws/body/right/trades/list/" + m.tradeAt(0).key + "/price"
	if h.Find(newest) == nil {
		t.Fatalf("the newest trade %s is not shown", newest)
	}
}

func panelPrefix(id string) string {
	for _, p := range []string{"header", "book", "watchlist", "chart", "trades"} {
		if strings.Contains(id, "/"+p+"/") {
			return p
		}
	}
	return "other"
}
