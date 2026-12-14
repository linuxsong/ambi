// Package trading is the trading workstation load: an order book, a
// watchlist, a time and sales list and a candlestick chart fed by a
// synthetic market at 200 Hz, each frame changing a given number of cells
// (docs/adr/草案-性能测量与剖析.md §4, docs/adr/草案-可观察状态与局部重算.md
// §6 stage 0).
//
// It is written the way an application is written today: the panels are
// views holding plain fields, embedded in a root view, and an update calls
// Cx.NotifyView for the panels it changed. It imports public packages only,
// so it measures what an application would get.
//
// A benchmark or a runner creates the root view with New, shows it in a
// window and applies one frame's market updates at a time with Step, on the
// UI thread, typically through the Handle that Options.OnStart receives:
//
//	ws := trading.New(trading.Options{Seed: 1, OnStart: func(h *ui.Handle) { handle = h }})
//	...
//	handle.Update(func(cx *ui.Cx) { ws.Step(cx, 150) })
//
// The market is deterministic: the same seed, step interval and cell
// budgets give the same updates. Its times come from a simulated clock
// that starts at 09:30:00 and advances by the step interval each step.
package trading

import (
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Options configures a workstation.
type Options struct {
	// Seed seeds the synthetic market.
	Seed uint64
	// StepInterval is the market time a Step covers (default 1/120 s, a
	// frame of a 120 Hz display). A Step applies the ticks that arrived in
	// it, one per TickInterval: at the default, two steps in three have
	// two ticks and the others one.
	StepInterval time.Duration
	// OnStart, if set, runs once on the UI thread when the workstation
	// first renders, with a handle to it.
	OnStart func(h *ui.Handle)
}

// Workstation is the root view of the trading workstation.
type Workstation struct {
	m       *market
	onStart func(h *ui.Handle)
	started bool

	book      *bookView
	watchlist *watchlistView
	trades    *tradesView
	chart     *chartView
	views     [panelCount]ui.View // by panel, for Step
}

// New returns a workstation whose market is at the open, with a full
// history of candles and trades.
func New(opts Options) *Workstation {
	interval := opts.StepInterval
	if interval <= 0 {
		interval = time.Second / 120
	}
	m := newMarket(opts.Seed, interval)
	w := &Workstation{m: m, onStart: opts.OnStart,
		book: &bookView{m}, watchlist: &watchlistView{m}, trades: &tradesView{m},
		chart: &chartView{m: m, title: m.quotes[0].symbol + " 1s"}}
	w.views = [panelCount]ui.View{panelHeader: w, panelBook: w.book, panelWatchlist: w.watchlist,
		panelTrades: w.trades, panelChart: w.chart}
	return w
}

// Changes counts the cells a Step changed, by panel. A cell is one
// displayed text value; it changed when its text at the end of the Step
// differs from its text at the start, so a value that changes and changes
// back within a Step does not count. A new row of the time and sales list
// counts as its three cells. Watchlist rows count whether or not they are
// scrolled into view.
type Changes struct {
	Header    int // the market clock
	Book      int // order book prices, sizes and totals, and the last price
	Watchlist int
	Trades    int
	Chart     int // the forming candle's time, open, high, low, close and volume
}

// Cells returns the total number of changed cells.
func (c Changes) Cells() int { return c.Header + c.Book + c.Watchlist + c.Trades + c.Chart }

// Step applies the market updates of one step and notifies the views it
// changed. It runs on the UI thread with a context of any view of the
// workstation's window.
//
// It changes at most cells cells and as many as it can up to that,
// spreading them over the step's ticks: each tick has a trade in the
// selected symbol, which moves the forming candle, then order book, quote
// and trade updates chosen at random. The clock and, each simulated
// second, the five values of a new candle change whatever the budget, so
// a budget below 6 may be exceeded.
func (w *Workstation) Step(cx *ui.Cx, cells int) Changes {
	m := w.m
	m.run(cells)
	for p, dirty := range m.dirty {
		if dirty {
			cx.NotifyView(w.views[p])
		}
	}
	return Changes{Header: m.counts[panelHeader], Book: m.counts[panelBook],
		Watchlist: m.counts[panelWatchlist], Trades: m.counts[panelTrades], Chart: m.counts[panelChart]}
}

// Render implements ui.View.
func (w *Workstation) Render(cx *ui.Cx) ui.Element {
	if !w.started {
		w.started = true
		if w.onStart != nil {
			w.onStart(cx.Handle())
		}
	}
	th := cx.Theme()
	header := ui.Div().ID("header").Row().AlignItems(ui.Center).Gap(16).Height(24).Shrink(0).
		Child(ui.Text("Trading workstation").Bold()).
		Child(ui.Text("market data 200 Hz").TextColor(th.TextMuted)).
		Child(ui.Spacer()).
		Child(ui.Text(formatMillis(w.m.clock)).ID("clock").Mono())
	body := ui.Div().ID("body").Row().Gap(8).Grow(1).MinHeight(0).
		Child(ui.Embed(w.watchlist)).
		Child(ui.Embed(w.book)).
		Child(ui.Div().ID("right").Column().Gap(8).Width(520).Shrink(0).MinHeight(0).
			Child(ui.Embed(w.chart)).
			Child(ui.Embed(w.trades)))
	return ui.Div().ID("ws").Column().SizeFull().Padding(8).Gap(8).Background(th.Background).TextColor(th.Text).
		Child(header).Child(body)
}
