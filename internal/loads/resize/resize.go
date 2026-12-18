// Package resize is the window resize load (D1176): a responsive page
// whose window is resized continuously, between MinSize and MaxSize and
// back every Period, as a user dragging a window edge does.
//
// The page has a sidebar shown from SidebarFrom wide, a header showing the
// window size, a wrapping grid of cards and paragraphs that reflow with
// the width. A runner calls Step on the UI thread on every frame tick,
// typically through the Handle that Options.OnStart receives; Step sets
// the window size from the time since the first Step with Window.SetSize:
//
//	v := resize.New(resize.Options{Seed: 1, OnStart: func(h *ui.Handle) { handle = h }})
//	...
//	handle.Update(v.Step)
//
// Window.SetSize goes through the platform's programmatic resize, not the
// live resize of a user's drag (macOS's live resize loop, the X11 and
// Wayland configure sequence, Windows' modal size loop); see D1176.
package resize

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// The load's sizes, in logical pixels, and composition.
var (
	MinSize = ui.Size{Width: 800, Height: 600}
	MaxSize = ui.Size{Width: 1440, Height: 900}
)

const (
	// Period is the time from MinSize to MaxSize and back.
	Period = 2 * time.Second
	// SidebarFrom is the narrowest width that shows the sidebar.
	SidebarFrom = 1000
	// Cards and Paragraphs are the number of cards and paragraphs.
	Cards      = 48
	Paragraphs = 12
	// CardWidth is a card's width.
	CardWidth = 200
)

var words = strings.Fields("alpha beta gamma delta epsilon zeta theta kappa lambda sigma omega frame layout " +
	"paint text glyph window scroll focus input render buffer cache queue thread value state model view")

// SizeAt returns the window size d after the first Step: a triangle wave
// from MinSize to MaxSize and back, every Period.
func SizeAt(d time.Duration) ui.Size {
	p := float32(d%Period) / float32(Period) * 2
	if p > 1 {
		p = 2 - p
	}
	return ui.Size{
		Width:  float32(int(MinSize.Width + p*(MaxSize.Width-MinSize.Width))),
		Height: float32(int(MinSize.Height + p*(MaxSize.Height-MinSize.Height))),
	}
}

// Options configures the page.
type Options struct {
	// Seed seeds the page's text.
	Seed uint64
	// OnStart, if set, runs once on the UI thread when the page first
	// renders, with a handle to it.
	OnStart func(h *ui.Handle)
}

// View is the window content of resize.
type View struct {
	cards      [Cards][2]string
	paragraphs [Paragraphs]string

	start   time.Time
	steps   int
	sizes   map[ui.Size]struct{}
	onStart func(h *ui.Handle)
	started bool
}

// New returns the page, its text generated from opts.Seed.
func New(opts Options) *View {
	rng := rand.New(rand.NewPCG(opts.Seed, 0x726573697a65))
	text := func(n int) string {
		w := make([]string, n)
		for i := range w {
			w[i] = words[rng.IntN(len(words))]
		}
		return strings.Join(w, " ")
	}
	v := &View{onStart: opts.OnStart, sizes: map[ui.Size]struct{}{}}
	for i := range v.cards {
		v.cards[i] = [2]string{text(2), text(10 + rng.IntN(10))}
	}
	for i := range v.paragraphs {
		v.paragraphs[i] = text(50 + rng.IntN(50))
	}
	return v
}

// Name returns the load's name, as internal/cmd/load knows it.
func (*View) Name() string { return "resize" }

// Summary reports the size changes the page asked for.
func (v *View) Summary() string {
	return fmt.Sprintf("resize: %d steps, %d sizes", v.steps, len(v.sizes))
}

// Step sets the window's size to SizeAt the time since the first Step.
// It runs on the UI thread with the page's Cx.
func (v *View) Step(cx *ui.Cx) {
	now := cx.Now()
	if v.steps == 0 {
		v.start = now
	}
	v.steps++
	s := SizeAt(now.Sub(v.start))
	v.sizes[s] = struct{}{}
	cx.Window().SetSize(s)
}

// Render describes the window: the sidebar "nav" from SidebarFrom wide,
// the header "main/size" showing the size, the grid "main/grid" of cards
// "main/grid/c<i>" and the paragraphs "main/p<i>".
func (v *View) Render(cx *ui.Cx) ui.Element {
	if !v.started {
		v.started = true
		if v.onStart != nil {
			v.onStart(cx.Handle())
		}
	}
	th := cx.Theme()
	size := cx.WindowSize()
	root := ui.Div().Row().SizeFull().Background(th.Background)
	if size.Width >= SidebarFrom {
		nav := ui.Div().ID("nav").Column().Width(220).Gap(6).Padding(12).Background(th.Surface)
		for i := range 12 {
			nav.Child(ui.Text("Section " + strconv.Itoa(i+1)).Padding(4))
		}
		root.Child(nav)
	}
	grid := ui.Div().ID("grid").Row().FlexWrap().Gap(12)
	for i := range v.cards {
		c := &v.cards[i]
		grid.Child(ui.Div().ID("c"+strconv.Itoa(i)).Column().Width(CardWidth).Gap(4).Padding(10).
			Radius(th.Radius).Border(1, th.Border).Background(th.Surface).Child(
			ui.Text(c[0]).Bold().Truncate(),
			ui.Text(c[1]).TextColor(th.TextMuted).FontSize(12)))
	}
	main := ui.Div().ID("main").Column().Grow(1).MinWidth(0).Gap(12).Padding(16).OverflowYScroll().Child(
		ui.Text(fmt.Sprintf("%.0f × %.0f", size.Width, size.Height)).ID("size").FontSize(20).Bold(),
		grid)
	for i, p := range v.paragraphs {
		main.Child(ui.Text(p).ID("p" + strconv.Itoa(i)).LineHeight(1.4))
	}
	return root.Child(main)
}
