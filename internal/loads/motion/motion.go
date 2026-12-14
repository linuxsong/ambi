// Package motion is the animation load (D1176): a wrapping grid of 200
// tiles that enter, exit and move to their new places as the grid changes,
// a spinner, and a Canvas bar chart whose bars follow an Animated value.
//
// A runner creates the board with New, shows it in a window and changes
// the grid with Step every StepInterval, on the UI thread, typically through
// the Handle that Options.OnStart receives:
//
//	b := motion.New(motion.Options{Seed: 1, OnStart: func(h *ui.Handle) { handle = h }})
//	...
//	handle.Update(func(*ui.Cx) { b.Step() })
//
// Between steps the window animates by itself: the tiles' enter, exit and
// layout transitions (300 ms, longer than a step, so they overlap), the
// spinner and the chart's one-second loop. Stop ends the loop and removes
// the spinner, so the window goes idle once the transitions finish.
package motion

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// The load's logical window size and composition.
const (
	Width  = 1280
	Height = 800
	// Tiles is the number of tiles in the grid; Churn of them are replaced
	// each Step.
	Tiles = 200
	Churn = 10
	// StepInterval is how often a runner calls Step.
	StepInterval = 100 * time.Millisecond
	// Bars is the number of bars of the chart.
	Bars = 48
	// TransitionMS is the duration of the tiles' enter, exit and layout
	// transitions.
	TransitionMS = 300
)

// Options configures a board.
type Options struct {
	// Seed seeds the choice of the tiles a Step replaces.
	Seed uint64
	// OnStart, if set, runs once on the UI thread when the board first
	// renders, with a handle to it.
	OnStart func(h *ui.Handle)
}

// Board is the window content of motion.
type Board struct {
	rng     *rand.Rand
	keys    []int // the tiles in grid order
	next    int   // the key of the next new tile
	wave    ui.Animated[float32]
	stopped bool
	steps   int
	onStart func(h *ui.Handle)
	started bool
}

// New returns a board with tiles 0 to Tiles-1.
func New(opts Options) *Board {
	b := &Board{rng: rand.New(rand.NewPCG(opts.Seed, 0x6d6f74696f6e)), next: Tiles, onStart: opts.OnStart}
	b.keys = make([]int, Tiles, Tiles+Churn)
	for i := range b.keys {
		b.keys[i] = i
	}
	return b
}

// Name returns the load's name, as internal/cmd/load knows it.
func (*Board) Name() string { return "motion" }

// Summary reports the steps the board took.
func (b *Board) Summary() string {
	return fmt.Sprintf("motion: %d tiles, %d steps, %d tiles replaced", Tiles, b.steps, b.steps*Churn)
}

// Keys returns the keys of the tiles in grid order, valid until the next
// Step. The tile of key k has the ID "grid/t<k>".
func (b *Board) Keys() []int { return b.keys }

// Step removes Churn tiles chosen at random and inserts as many new ones
// at random places. It runs on the UI thread; the caller re-renders the
// board, as Handle.Update does.
func (b *Board) Step() {
	b.steps++
	for range Churn {
		i := b.rng.IntN(len(b.keys))
		b.keys = append(b.keys[:i], b.keys[i+1:]...)
	}
	for range Churn {
		i := b.rng.IntN(len(b.keys) + 1)
		b.keys = append(b.keys, 0)
		copy(b.keys[i+1:], b.keys[i:])
		b.keys[i] = b.next
		b.next++
	}
}

// Stop ends the chart's loop and removes the spinner. It runs on the UI
// thread; the caller re-renders the board.
func (b *Board) Stop() {
	b.stopped = true
	b.wave.Set(0)
}

// Render describes the window: the header "header" with the spinner
// "header/spinner" until Stop and the chart "header/wave", and the grid
// "grid" of tiles "grid/t<k>".
func (b *Board) Render(cx *ui.Cx) ui.Element {
	if !b.started {
		b.started = true
		if b.onStart != nil {
			b.onStart(cx.Handle())
		}
	}
	th := cx.Theme()
	if !b.stopped {
		b.wave.Loop(cx, ui.Timing{Duration: time.Second, Easing: ui.Linear}, 0, 1)
	}
	header := ui.Div().ID("header").Row().Gap(12).AlignItems(ui.Center).Height(32).
		Child(ui.Text("Motion").Bold())
	if !b.stopped {
		header.Child(ui.Spinner().ID("spinner").Label("Working"))
	}
	accent := th.Accent
	header.Child(ui.Canvas(func(p *ui.Painter) {
		phase := float64(b.wave.Value(p))
		_, h := p.Size()
		for i := range Bars {
			v := 0.5 + 0.5*math.Sin(2*math.Pi*(phase+float64(i)/Bars))
			bh := 2 + float32(v)*(h-2)
			p.FillRect(float32(i*6), h-bh, 4, bh, accent)
		}
	}).ID("wave").Width(Bars * 6).Height(24))
	grid := ui.Div().ID("grid").Row().FlexWrap().Gap(4)
	for _, k := range b.keys {
		grid.Child(ui.Div().ID("t" + strconv.Itoa(k)).Width(56).Height(40).Radius(6).
			Background(ui.HSL(float32(k*37%360), 0.55, 0.6)).AlignItems(ui.Center).JustifyContent(ui.Center).
			Enter(ui.Motion{Scale: 0.5}).Exit(ui.Motion{Scale: 0.5}).Transition(time.Duration(TransitionMS) * time.Millisecond).AnimateLayout().
			Child(ui.Text(strconv.Itoa(k)).FontSize(12)))
	}
	return ui.Div().Column().SizeFull().Gap(12).Padding(16).Background(th.Background).Child(header, grid)
}
