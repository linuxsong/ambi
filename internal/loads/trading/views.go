package trading

import (
	"strconv"

	"github.com/linuxsong/ambi/ui"
)

var (
	upColor   = ui.RGB(0x16a34a)
	downColor = ui.RGB(0xdc2626)
)

// Row IDs of the order book levels, made once rather than every Render.
var askIDs, bidIDs = levelIDs("ask"), levelIDs("bid")

func levelIDs(prefix string) (ids [levels]string) {
	for k := range ids {
		ids[k] = prefix + strconv.Itoa(k)
	}
	return ids
}

func panelBox(th *ui.Theme, id, title string) *ui.DivElement {
	return ui.Div().ID(id).Column().Padding(8).MinHeight(0).OverflowHidden().
		Background(th.Surface).Border(1, th.Border).Radius(6).
		Child(ui.Text(title).Bold().MarginBottom(4))
}

// columnHeads is a row of column titles; widths of 0 grow.
func columnHeads(th *ui.Theme, titles []string, widths []float32) *ui.DivElement {
	row := ui.Div().Row().Height(18).AlignItems(ui.Center).PaddingX(4).Shrink(0).TextColor(th.TextMuted)
	for i, title := range titles {
		t := ui.Text(title).TextAlign(ui.End).Shrink(0)
		if widths[i] > 0 {
			t.Width(widths[i])
		} else {
			t.Grow(1)
		}
		row.Child(t)
	}
	return row
}

func changeColor(th *ui.Theme, change int64) ui.Color {
	switch {
	case change > 0:
		return upColor
	case change < 0:
		return downColor
	}
	return th.Text
}

// bookView is the order book of the selected symbol: the asks above the
// last price, the bids below, best levels nearest the middle.
type bookView struct{ m *market }

var (
	bookTitles = []string{"Price", "Size", "Total"}
	bookWidths = []float32{72, 0, 84}
)

func (v *bookView) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	m := v.m
	p := panelBox(th, "book", "Order book").Width(280).Shrink(0).Mono().FontSize(11).
		Child(columnHeads(th, bookTitles, bookWidths))
	for k := levels - 1; k >= 0; k-- {
		p.Child(levelRow(askIDs[k], &m.books[sideAsks][k], downColor))
	}
	p.Child(ui.Div().ID("spread").Row().Height(26).AlignItems(ui.Center).PaddingX(4).Shrink(0).
		Child(ui.Text(formatPrice(m.last)).ID("last").FontSize(15).Bold()))
	for k := range levels {
		p.Child(levelRow(bidIDs[k], &m.books[sideBids][k], upColor))
	}
	return p
}

func levelRow(id string, l *level, c ui.Color) ui.Element {
	return ui.Div().ID(id).Row().Height(15).AlignItems(ui.Center).PaddingX(4).Shrink(0).
		Child(ui.Text(formatPrice(l.price)).ID("price").Width(bookWidths[0]).TextAlign(ui.End).TextColor(c)).
		Child(ui.Text(formatCount(l.size)).ID("size").Grow(1).TextAlign(ui.End)).
		Child(ui.Text(formatCount(l.total)).ID("total").Width(bookWidths[2]).TextAlign(ui.End))
}

// watchlistView lists every symbol with its quote; the selected symbol is
// the first row.
type watchlistView struct{ m *market }

var (
	quoteTitles = []string{"Symbol", "Last", "Change", "Chg %", "Bid", "Ask", "Volume", "Time"}
	quoteWidths = []float32{56, 72, 64, 64, 72, 72, 96, 64}
)

func (v *watchlistView) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	row := func(_ *ui.Cx, q *quote, _ int) ui.Element {
		c := changeColor(th, q.change)
		return ui.Div().Row().HeightFull().AlignItems(ui.Center).PaddingX(4).
			Child(quoteText(q.symbol, "symbol", 0).TextAlign(ui.Start).Bold()).
			Child(quoteText(formatPrice(q.last), "last", 1)).
			Child(quoteText(formatSigned(q.change), "change", 2).TextColor(c)).
			Child(quoteText(formatPercent(q.percent), "percent", 3).TextColor(c)).
			Child(quoteText(formatPrice(q.bid), "bid", 4)).
			Child(quoteText(formatPrice(q.ask), "ask", 5)).
			Child(quoteText(formatCount(q.volume), "volume", 6)).
			Child(quoteText(formatSeconds(q.time), "time", 7))
	}
	return panelBox(th, "watchlist", "Watchlist").Grow(1).Basis(0).Mono().FontSize(12).
		Child(columnHeads(th, quoteTitles, quoteWidths)).
		Child(ui.List("list", ui.Slice(v.m.quotes, quoteKey), row).RowHeight(18).Selected(0).Grow(1))
}

func quoteKey(q *quote) string { return q.symbol }

func quoteText(s, id string, column int) *ui.TextElement {
	return ui.Text(s).ID(id).Width(quoteWidths[column]).TextAlign(ui.End).Shrink(0)
}

// tradesView is the time and sales list of the selected symbol, newest
// first.
type tradesView struct{ m *market }

var (
	tradeTitles = []string{"Time", "Price", "Size"}
	tradeWidths = []float32{110, 90, 0}
)

// tradeModel exposes the trade ring buffer, newest first.
type tradeModel struct{ m *market }

func (t tradeModel) Len() int          { return t.m.tradeCount }
func (t tradeModel) Key(i int) string  { return t.m.tradeAt(i).key }
func (t tradeModel) Item(i int) *trade { return t.m.tradeAt(i) }

func tradeRow(_ *ui.Cx, t *trade, _ int) ui.Element {
	c := downColor
	if t.buy {
		c = upColor
	}
	return ui.Div().Row().HeightFull().AlignItems(ui.Center).PaddingX(4).
		Child(ui.Text(formatMillis(t.time)).ID("time").Width(tradeWidths[0]).TextAlign(ui.End).Shrink(0)).
		Child(ui.Text(formatPrice(t.price)).ID("price").Width(tradeWidths[1]).TextAlign(ui.End).Shrink(0).TextColor(c)).
		Child(ui.Text(formatCount(t.size)).ID("size").Grow(1).TextAlign(ui.End))
}

func (v *tradesView) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	return panelBox(th, "trades", "Time and sales").Grow(1).Basis(0).Mono().FontSize(12).
		Child(columnHeads(th, tradeTitles, tradeWidths)).
		Child(ui.List("list", tradeModel{v.m}, tradeRow).RowHeight(18).Grow(1))
}

// chartView is the one-second candlestick chart of the selected symbol
// with the forming candle's values above it.
type chartView struct {
	m     *market
	title string
}

func (v *chartView) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	k := v.m.forming()
	value := func(name, id, s string) ui.Element {
		return ui.Div().Row().Gap(4).
			Child(ui.Text(name).TextColor(th.TextMuted)).
			Child(ui.Text(s).ID(id))
	}
	values := ui.Div().ID("values").Row().Gap(12).AlignItems(ui.Center).Height(18).Shrink(0).Mono().FontSize(12).
		Child(ui.Text(formatSeconds(k.time)).ID("time")).
		Child(value("O", "open", formatPrice(k.open))).
		Child(value("H", "high", formatPrice(k.high))).
		Child(value("L", "low", formatPrice(k.low))).
		Child(value("C", "close", formatPrice(k.close))).
		Child(value("V", "volume", formatCount(k.volume)))
	grid, last := th.Border, th.Accent
	plot := ui.Canvas(func(p *ui.Painter) { v.paint(p, grid, last) }).ID("plot").Label("Candlestick chart").
		Grow(1).MarginTop(6)
	return panelBox(th, "chart", v.title).Height(460).Shrink(0).Child(values).Child(plot)
}

// paint draws the candles over the price range they cover, the volume
// bars below them and a line at the last price.
func (v *chartView) paint(p *ui.Painter, grid, last ui.Color) {
	width, height := p.Size()
	candles := &v.m.candles
	lo, hi, peak := candles[0].low, candles[0].high, int64(1)
	for i := range candles {
		lo, hi, peak = min(lo, candles[i].low), max(hi, candles[i].high), max(peak, candles[i].volume)
	}
	lo, hi = lo-2, hi+2
	priceHeight, volumeHeight := height*0.78, height*0.18
	y := func(price int64) float32 { return float32(hi-price) / float32(hi-lo) * priceHeight }
	for i := range 5 {
		p.FillRect(0, float32(i)*priceHeight/4, width, 1, grid)
	}
	slot := width / candleCount
	body := max(1, slot-2)
	for i := range candles {
		k := &candles[i]
		c := upColor
		if k.close < k.open {
			c = downColor
		}
		x := float32(i) * slot
		top, bottom := y(max(k.open, k.close)), y(min(k.open, k.close))
		p.FillRect(x+slot/2-0.5, y(k.high), 1, max(1, y(k.low)-y(k.high)), c)
		p.FillRect(x+1, top, body, max(1, bottom-top), c)
		bar := volumeHeight * float32(k.volume) / float32(peak)
		p.FillRect(x+1, height-bar, body, bar, c.WithAlpha(0.45))
	}
	p.FillRect(0, y(candles[candleCount-1].close), width, 1, last)
}
