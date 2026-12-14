package trading

import (
	"math"
	"math/rand/v2"
	"strconv"
	"time"
)

// TickInterval is the market data interval: ticks arrive at 200 Hz.
const TickInterval = 5 * time.Millisecond

const (
	symbolCount   = 100                     // watchlist rows
	levels        = 25                      // order book levels per side
	candleCount   = 120                     // chart candles, one per second
	tradeCapacity = 500                     // trades kept by the time and sales list
	openMillis    = (9*3600 + 30*60) * 1000 // the session starts at 09:30:00.000
	maxSpread     = 4                       // widest bid-ask spread in ticks
	shiftChance   = 0.02                    // chance per tick that the selected book shifts
)

// panel identifies a view of the workstation.
type panel uint8

const (
	panelHeader panel = iota
	panelBook
	panelWatchlist
	panelTrades
	panelChart
	panelCount
)

// Watchlist columns after the symbol, which does not change.
const (
	quoteLast = iota
	quoteChange
	quotePercent
	quoteBid
	quoteAsk
	quoteVolume
	quoteTime
	quoteCells
)

// Order book columns.
const (
	levelPrice = iota
	levelSize
	levelTotal
	levelCells
)

// Order book sides, in display order.
const (
	sideAsks = iota
	sideBids
)

// Chart header cells: the forming candle.
const (
	candleTime = iota
	candleOpen
	candleHigh
	candleLow
	candleClose
	candleVolume
	candleCells
)

// Cell indices of the values Step tracks. Each displayed value that can
// change has one; the rows a new trade adds are counted separately.
const (
	cellClock     = 0
	cellBook      = cellClock + 1 // asks, then bids, levelCells per level
	cellBookLast  = cellBook + 2*levels*levelCells
	cellWatchlist = cellBookLast + 1 // quoteCells per row
	cellChart     = cellWatchlist + symbolCount*quoteCells
	cellCount     = cellChart + candleCells
	tradeCells    = 3 // time, price and size of a new trade row
)

func bookCell(side, level, column int) int { return cellBook + (side*levels+level)*levelCells + column }
func quoteCell(row, column int) int        { return cellWatchlist + row*quoteCells + column }
func chartCell(column int) int             { return cellChart + column }

func panelOf(cell int) panel {
	switch {
	case cell < cellBook:
		return panelHeader
	case cell < cellWatchlist:
		return panelBook
	case cell < cellChart:
		return panelWatchlist
	default:
		return panelChart
	}
}

// quote is a watchlist row. Prices are in ticks of 0.01.
type quote struct {
	symbol    string
	prevClose int64
	last      int64
	change    int64 // last - prevClose
	percent   int64 // change in basis points of prevClose
	bid, ask  int64
	volume    int64
	time      int64 // of the last trade, seconds since midnight
}

// level is an order book level; total is the cumulative size from the best
// level.
type level struct{ price, size, total int64 }

// candle is a one-second candle; time is its start in seconds since midnight.
type candle struct{ time, open, high, low, close, volume int64 }

// trade is a row of the time and sales list.
type trade struct {
	key   string // list key
	time  int64  // milliseconds since midnight
	price int64
	size  int64
	buy   bool // the buyer took the ask
}

// event is a kind of market update.
type event uint8

const (
	eventShift      event = iota // the selected best bid or ask moves a tick: one book side shifts
	eventTrade                   // a trade in the selected symbol
	eventLevel                   // the size of one selected book level changes
	eventQuote                   // another symbol's bid or ask moves a tick
	eventQuoteTrade              // a trade in another symbol
)

// edit sets a tracked value.
type edit struct {
	cell  int
	field *int64
	value int64
}

// market is the synthetic market data of the workstation and its change
// tracking. The selected symbol (quotes[0]) has the order book, the trades
// and the chart.
type market struct {
	rng      *rand.Rand
	interval time.Duration // market time per step
	elapsed  time.Duration // market time since the open
	ticks    int64         // ticks so far
	clock    int64         // time of the latest tick, milliseconds since midnight
	now      int64         // time of the tick being applied

	quotes             []*quote
	books              [2][levels]level // asks and bids; level 0 is the best
	last               int64            // last trade price of the selected symbol
	candles            [candleCount]candle
	trades             [tradeCapacity]trade // ring buffer, newest at trades[newest]
	newest, tradeCount int
	seq                int64 // trades so far

	// Tracking of the current step: a cell changed when its value differs
	// from the value it had when the step started.
	step    uint32
	stamp   [cellCount]uint32 // step in which the cell was first edited
	start   [cellCount]int64  // the cell's value when that step started
	counts  [panelCount]int   // changed cells by panel
	dirty   [panelCount]bool  // panels whose data changed
	edits   []edit            // of the event being prepared
	pending *trade            // the trade the prepared event adds
	next    trade
	scratch [levels]level
}

func newMarket(seed uint64, interval time.Duration) *market {
	m := &market{rng: rand.New(rand.NewPCG(seed, 0x9e3779b97f4a7c15)), interval: interval, clock: openMillis,
		newest: tradeCapacity - 1, edits: make([]edit, 0, 2*levels*levelCells+8)}
	rng := m.rng
	ask := int64(10013)
	for k := range levels {
		m.books[sideAsks][k].price = ask + int64(k)
		m.books[sideBids][k].price = ask - 1 - int64(k)
		for s := range m.books {
			m.books[s][k].size = 1 + rng.Int64N(2000)
		}
	}
	for s := range m.books {
		total := int64(0)
		for k := range levels {
			total += m.books[s][k].size
			m.books[s][k].total = total
		}
	}
	m.last = ask
	openSeconds := int64(openMillis / 1000)
	names := map[string]bool{"AMBI": true}
	m.quotes = make([]*quote, symbolCount)
	for i := range m.quotes {
		q := &quote{symbol: "AMBI", prevClose: 10000, last: m.last, bid: m.books[sideBids][0].price, ask: ask}
		if i > 0 {
			q.symbol = symbolName(rng, names)
			q.prevClose = 500 + rng.Int64N(49500)
			q.last = max(1, q.prevClose+q.prevClose*(rng.Int64N(601)-300)/10000)
			q.bid = max(1, q.last-rng.Int64N(2))
			q.ask = q.bid + 1 + rng.Int64N(maxSpread)
		}
		q.change, q.percent = q.last-q.prevClose, percentOf(q.last-q.prevClose, q.prevClose)
		q.volume = 10_000 + rng.Int64N(5_000_000)
		q.time = openSeconds - rng.Int64N(60)
		m.quotes[i] = q
	}
	// The chart history ends with a forming candle at the open.
	m.candles[candleCount-1] = candle{time: openSeconds, open: m.last, high: m.last, low: m.last, close: m.last}
	c := m.last
	for i := candleCount - 2; i >= 0; i-- {
		open := c + rng.Int64N(7) - 3
		m.candles[i] = candle{time: openSeconds - int64(candleCount-1-i), open: open, close: c,
			high: max(open, c) + rng.Int64N(3), low: min(open, c) - rng.Int64N(3), volume: 200 + rng.Int64N(3000)}
		c = open
	}
	for i := range tradeCapacity {
		buy := rng.IntN(2) == 0
		price := m.books[sideBids][0].price
		if buy {
			price = ask
		}
		m.addTrade(trade{time: openMillis - int64(tradeCapacity-i)*23, price: price + rng.Int64N(5) - 2, size: m.tradeSize(), buy: buy})
	}
	return m
}

// symbolName returns a new ticker of three or four letters.
func symbolName(rng *rand.Rand, taken map[string]bool) string {
	for {
		b := make([]byte, 3+rng.IntN(2))
		for i := range b {
			b[i] = byte('A' + rng.IntN(26))
		}
		if s := string(b); !taken[s] {
			taken[s] = true
			return s
		}
	}
}

func percentOf(change, base int64) int64 {
	return int64(math.Round(float64(change) * 10000 / float64(base)))
}

func (m *market) tradeSize() int64 { return 1 + int64(m.rng.ExpFloat64()*60) }

func (m *market) addTrade(t trade) {
	m.seq++
	t.key = "t" + strconv.FormatInt(m.seq, 10)
	m.newest = (m.newest + 1) % tradeCapacity
	m.trades[m.newest] = t
	m.tradeCount = min(m.tradeCount+1, tradeCapacity)
}

// tradeAt returns the i-th newest trade.
func (m *market) tradeAt(i int) *trade {
	return &m.trades[(m.newest-i+tradeCapacity)%tradeCapacity]
}

func (m *market) forming() *candle { return &m.candles[candleCount-1] }

// changed returns the number of cells the current step changed.
func (m *market) changed() int {
	n := 0
	for _, c := range m.counts {
		n += c
	}
	return n
}

// run applies one step that changes at most cells cells; see Workstation.Step.
func (m *market) run(cells int) {
	m.step++
	m.counts, m.dirty = [panelCount]int{}, [panelCount]bool{}
	m.elapsed += m.interval
	tick := TickInterval.Milliseconds()
	total := int64(m.elapsed / TickInterval)
	first, n := m.ticks+1, int(total-m.ticks)
	m.ticks = total
	if n > 0 {
		m.force(cellClock, &m.clock, openMillis+total*tick)
		m.roll(m.clock / 1000)
	}
	ticks := max(n, 1)
	for j := range ticks {
		m.now = m.clock
		if n > 0 {
			m.now = openMillis + (first+int64(j))*tick
		}
		target := cells * (j + 1) / ticks
		if m.rng.Float64() < shiftChance {
			m.try(eventShift, cells) // may use the budget of later ticks
		}
		m.try(eventTrade, target) // the forming candle moves with each tick
		for attempts := 32 + 4*(target-m.changed()); m.changed() < target && attempts > 0; attempts-- {
			var e event
			switch r := m.rng.IntN(100); {
			case r < 40:
				e = eventLevel
			case r < 75:
				e = eventQuote
			default:
				e = eventQuoteTrade
			}
			m.try(e, target)
		}
	}
}

// force applies one edit whatever the budget.
func (m *market) force(cell int, field *int64, value int64) {
	m.edits = m.edits[:0]
	m.add(cell, field, value)
	m.commit()
}

// roll starts the candles up to second sec.
func (m *market) roll(sec int64) {
	for k := m.forming(); k.time < sec; {
		prev := *k
		copy(m.candles[:], m.candles[1:]) // k keeps prev
		m.edits = m.edits[:0]
		m.add(chartCell(candleTime), &k.time, prev.time+1)
		m.add(chartCell(candleOpen), &k.open, prev.close)
		m.add(chartCell(candleHigh), &k.high, prev.close)
		m.add(chartCell(candleLow), &k.low, prev.close)
		m.add(chartCell(candleVolume), &k.volume, 0)
		m.commit()
		m.dirty[panelChart] = true // the candles moved
	}
}

// try prepares an event and applies it if it changes a value and the
// step's changed cells stay within limit. An event can lower the count: a
// value set back to its value at the start of the step no longer counts.
func (m *market) try(e event, limit int) bool {
	m.edits, m.pending = m.edits[:0], nil
	switch e {
	case eventShift:
		m.prepareShift()
	case eventTrade:
		m.prepareTrade()
	case eventLevel:
		m.prepareLevel()
	case eventQuote:
		m.prepareQuote()
	case eventQuoteTrade:
		i := 1 + m.rng.IntN(len(m.quotes)-1)
		q := m.quotes[i]
		price := q.bid
		if m.rng.IntN(2) == 0 {
			price = q.ask
		}
		m.prepareQuoteTrade(i, price, m.tradeSize())
	}
	cost := 0
	if m.pending != nil {
		cost = tradeCells
	}
	for _, ed := range m.edits {
		cost += m.delta(ed)
	}
	if (len(m.edits) == 0 && m.pending == nil) || m.changed()+cost > limit {
		return false
	}
	m.commit()
	return true
}

// add records an edit of the event being prepared. An event edits each
// cell at most once.
func (m *market) add(cell int, field *int64, value int64) {
	if *field != value {
		m.edits = append(m.edits, edit{cell, field, value})
	}
}

// delta returns how an edit changes the number of changed cells.
func (m *market) delta(e edit) int {
	old := *e.field
	if m.stamp[e.cell] != m.step {
		return b2i(e.value != old)
	}
	start := m.start[e.cell]
	return b2i(e.value != start) - b2i(old != start)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// commit applies the prepared event.
func (m *market) commit() {
	for _, e := range m.edits {
		p := panelOf(e.cell)
		m.counts[p] += m.delta(e)
		if m.stamp[e.cell] != m.step {
			m.stamp[e.cell], m.start[e.cell] = m.step, *e.field
		}
		*e.field = e.value
		m.dirty[p] = true
	}
	if m.pending != nil {
		m.addTrade(*m.pending)
		m.counts[panelTrades] += tradeCells
		m.dirty[panelTrades] = true
	}
}

// prepareShift moves the selected best bid or ask by a tick, keeping the
// spread within 1 to maxSpread ticks: a better price inserts a level, the
// best level trading away removes one. The side's rows all shift.
func (m *market) prepareShift() {
	bid, ask := m.books[sideBids][0].price, m.books[sideAsks][0].price
	type move struct {
		side   int
		insert bool
	}
	var moves [4]move
	n := 0
	if ask-bid > 1 {
		moves[0], moves[1], n = move{sideBids, true}, move{sideAsks, true}, 2
	}
	if ask-bid < maxSpread {
		moves[n], moves[n+1], n = move{sideBids, false}, move{sideAsks, false}, n+2
	}
	mv := moves[m.rng.IntN(n)]
	side := &m.books[mv.side]
	outward := int64(1) // the price step away from the spread
	if mv.side == sideBids {
		outward = -1
	}
	rows := &m.scratch
	if mv.insert {
		rows[0] = level{price: side[0].price - outward, size: 1 + m.rng.Int64N(2000)}
		copy(rows[1:], side[:levels-1])
	} else {
		copy(rows[:levels-1], side[1:])
		rows[levels-1] = level{price: side[levels-1].price + outward, size: 1 + m.rng.Int64N(2000)}
	}
	total := int64(0)
	for k := range rows {
		total += rows[k].size
		m.add(bookCell(mv.side, k, levelPrice), &side[k].price, rows[k].price)
		m.add(bookCell(mv.side, k, levelSize), &side[k].size, rows[k].size)
		m.add(bookCell(mv.side, k, levelTotal), &side[k].total, total)
	}
	q := m.quotes[0]
	if mv.side == sideBids {
		m.add(quoteCell(0, quoteBid), &q.bid, rows[0].price)
	} else {
		m.add(quoteCell(0, quoteAsk), &q.ask, rows[0].price)
	}
}

// prepareTrade adds a trade in the selected symbol at its best bid or ask.
func (m *market) prepareTrade() {
	buy := m.rng.IntN(2) == 0
	price := m.books[sideBids][0].price
	if buy {
		price = m.books[sideAsks][0].price
	}
	size := m.tradeSize()
	m.next = trade{time: m.now, price: price, size: size, buy: buy}
	m.pending = &m.next
	m.add(cellBookLast, &m.last, price)
	m.prepareQuoteTrade(0, price, size)
	k := m.forming()
	m.add(chartCell(candleHigh), &k.high, max(k.high, price))
	m.add(chartCell(candleLow), &k.low, min(k.low, price))
	m.add(chartCell(candleClose), &k.close, price)
	m.add(chartCell(candleVolume), &k.volume, k.volume+size)
}

// prepareLevel changes the size of a selected book level, more often near
// the best price; the totals from it outward change too.
func (m *market) prepareLevel() {
	s := m.rng.IntN(2)
	side := &m.books[s]
	u := m.rng.Float64()
	k := int(u * u * levels)
	size := 1 + m.rng.Int64N(2000)
	if size == side[k].size {
		size = size%2000 + 1
	}
	d := size - side[k].size
	m.add(bookCell(s, k, levelSize), &side[k].size, size)
	for j := k; j < levels; j++ {
		m.add(bookCell(s, j, levelTotal), &side[j].total, side[j].total+d)
	}
}

// prepareQuote moves another symbol's bid or ask by a tick, keeping the
// spread within 1 to maxSpread ticks.
func (m *market) prepareQuote() {
	i := 1 + m.rng.IntN(len(m.quotes)-1)
	q := m.quotes[i]
	up := m.rng.IntN(2) == 0
	if m.rng.IntN(2) == 0 {
		if q.bid+1 >= q.ask || (!up && (q.ask-q.bid >= maxSpread || q.bid <= 1)) {
			up = q.bid+1 < q.ask
		}
		next := q.bid - 1
		if up {
			next = q.bid + 1
		}
		m.add(quoteCell(i, quoteBid), &q.bid, next)
		return
	}
	if q.ask-1 <= q.bid || (up && q.ask-q.bid >= maxSpread) {
		up = q.ask-1 <= q.bid
	}
	next := q.ask - 1
	if up {
		next = q.ask + 1
	}
	m.add(quoteCell(i, quoteAsk), &q.ask, next)
}

// prepareQuoteTrade updates watchlist row i for a trade.
func (m *market) prepareQuoteTrade(i int, price, size int64) {
	q := m.quotes[i]
	change := price - q.prevClose
	m.add(quoteCell(i, quoteLast), &q.last, price)
	m.add(quoteCell(i, quoteChange), &q.change, change)
	m.add(quoteCell(i, quotePercent), &q.percent, percentOf(change, q.prevClose))
	m.add(quoteCell(i, quoteVolume), &q.volume, q.volume+size)
	m.add(quoteCell(i, quoteTime), &q.time, m.now/1000)
}
