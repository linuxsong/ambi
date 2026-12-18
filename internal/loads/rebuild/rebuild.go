// Package rebuild is the whole-tree rebuild load (D1176): a workspace with
// a navigation sidebar and four pages of about a thousand elements each,
// switched every StepInterval, and a secondary window opened every
// WindowEvery steps in place of the previous one.
//
// Each switch replaces the page's whole subtree, as navigating to another
// screen does: a 200-row table, a grid of cards with buttons, a form of
// text fields and checkboxes, or a document of wrapped paragraphs. A
// runner calls Step on the UI thread, typically through the Handle that
// Options.OnStart receives:
//
//	ws := rebuild.New(rebuild.Options{Seed: 1, Windows: true, OnStart: func(h *ui.Handle) { handle = h }})
//	...
//	handle.Update(ws.Step)
package rebuild

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// The load's logical window size and composition.
const (
	Width  = 1280
	Height = 800
	// StepInterval is how often a runner calls Step.
	StepInterval = 50 * time.Millisecond
	// WindowEvery is the number of steps between two secondary windows,
	// with Options.Windows.
	WindowEvery = 20
	// SecondaryWidth and SecondaryHeight are the secondary windows' size.
	SecondaryWidth  = 640
	SecondaryHeight = 480

	TableRows    = 200
	TableColumns = 5
	Cards        = 120
	Fields       = 120
	Paragraphs   = 80
)

// Page is one of the workspace's pages.
type Page int

// The pages, in the order Step visits them.
const (
	PageTable Page = iota
	PageCards
	PageForm
	PageDocument
	// Pages is the number of pages.
	Pages Page = iota
)

var pageNames = [Pages]string{"table", "cards", "form", "document"}

// String returns the page's name, also the ID of its body.
func (p Page) String() string { return pageNames[p] }

var (
	words = strings.Fields("alpha beta gamma delta epsilon zeta theta kappa lambda sigma omega frame layout " +
		"paint text glyph window scroll focus input render buffer cache queue thread value state model view " +
		"report build commit release review branch merge table column cell card form field document page")
	tableHeads = [TableColumns]string{"Name", "Owner", "Status", "Amount", "Updated"}
	owners     = []string{"ada", "grace", "linus", "ken", "barbara", "edsger", "margaret", "dennis"}
	states     = []string{"Draft", "Open", "In review", "Approved", "Shipped", "Blocked"}
)

// Options configures a workspace.
type Options struct {
	// Seed seeds the pages' content.
	Seed uint64
	// Windows makes Step open a secondary window every WindowEvery steps
	// and close the previous one.
	Windows bool
	// OnStart, if set, runs once on the UI thread when the workspace first
	// renders, with a handle to it.
	OnStart func(h *ui.Handle)
}

type card struct{ title, subtitle, tag1, tag2 string }

type field struct {
	label, value, hint string
	checked            bool
}

// Workspace is the main window content of rebuild.
type Workspace struct {
	table      [TableRows][TableColumns]string
	cards      [Cards]card
	fields     [Fields]field
	paragraphs [Paragraphs]string

	page      Page
	visits    int
	steps     int
	windows   bool
	secondary *ui.Window
	opened    int

	onStart func(h *ui.Handle)
	started bool
}

// New returns a workspace showing PageTable, its content generated from
// opts.Seed.
func New(opts Options) *Workspace {
	rng := rand.New(rand.NewPCG(opts.Seed, 0x7265627569))
	word := func() string { return words[rng.IntN(len(words))] }
	pick := func(s []string) string { return s[rng.IntN(len(s))] }
	ws := &Workspace{windows: opts.Windows, onStart: opts.OnStart}
	for i := range ws.table {
		ws.table[i] = [TableColumns]string{
			word() + "-" + word() + "-" + strconv.Itoa(i),
			pick(owners),
			pick(states),
			fmt.Sprintf("%d.%02d", rng.IntN(100000), rng.IntN(100)),
			fmt.Sprintf("2026-%02d-%02d %02d:%02d", 1+rng.IntN(12), 1+rng.IntN(28), rng.IntN(24), rng.IntN(60)),
		}
	}
	for i := range ws.cards {
		ws.cards[i] = card{
			title:    strings.ToUpper(word()[:1]) + word()[1:] + " " + word(),
			subtitle: sentence(rng, 6+rng.IntN(6)),
			tag1:     word(),
			tag2:     pick(states),
		}
	}
	for i := range ws.fields {
		ws.fields[i] = field{
			label:   strings.ToUpper(word()[:1]) + word()[1:] + " " + strconv.Itoa(i+1),
			value:   word() + " " + word(),
			hint:    sentence(rng, 4+rng.IntN(5)),
			checked: rng.IntN(2) == 0,
		}
	}
	for i := range ws.paragraphs {
		ws.paragraphs[i] = sentence(rng, 40+rng.IntN(40))
	}
	return ws
}

// sentence returns n random words, the first capitalized, ending with a
// period.
func sentence(rng *rand.Rand, n int) string {
	var b strings.Builder
	for i := range n {
		w := words[rng.IntN(len(words))]
		if i == 0 {
			w = strings.ToUpper(w[:1]) + w[1:]
		} else {
			b.WriteByte(' ')
		}
		b.WriteString(w)
	}
	b.WriteByte('.')
	return b.String()
}

// Name returns the load's name, as internal/cmd/load knows it.
func (*Workspace) Name() string { return "rebuild" }

// Summary reports the switches and windows the workspace went through.
func (ws *Workspace) Summary() string {
	return fmt.Sprintf("rebuild: %d page switches, %d secondary windows", ws.visits, ws.opened)
}

// Page returns the page shown.
func (ws *Workspace) Page() Page { return ws.page }

// Secondary returns the open secondary window, or nil.
func (ws *Workspace) Secondary() *ui.Window { return ws.secondary }

// Show switches to page p.
func (ws *Workspace) Show(p Page) {
	if p != ws.page {
		ws.page = p
		ws.visits++
	}
}

// Step switches to the next page and, with Options.Windows, every
// WindowEvery steps opens a secondary window and closes the previous one.
// It runs on the UI thread with the workspace's Cx.
func (ws *Workspace) Step(cx *ui.Cx) {
	ws.steps++
	ws.Show((ws.page + 1) % Pages)
	if ws.windows && ws.steps%WindowEvery == 0 {
		ws.OpenSecondary(cx)
	}
}

// OpenSecondary opens a secondary window showing one of the pages and
// closes the previous one. It runs on the UI thread.
func (ws *Workspace) OpenSecondary(cx *ui.Cx) {
	ws.opened++
	prev := ws.secondary
	ws.secondary = cx.App().OpenWindow(ui.WindowOptions{
		Title:  "Rebuild " + strconv.Itoa(ws.opened),
		Width:  SecondaryWidth,
		Height: SecondaryHeight,
	}, &sheet{ws: ws, page: Page(ws.opened) % Pages, n: ws.opened})
	prev.Close()
}

// Stop closes the secondary window. It runs on the UI thread.
func (ws *Workspace) Stop() {
	ws.secondary.Close()
	ws.secondary = nil
}

// Render describes the window: the sidebar "nav" with a toggle button
// "nav/<page>" for each page, checked for the page shown, and the page "main" with its title
// "main/title" and its body "main/<page>".
func (ws *Workspace) Render(cx *ui.Cx) ui.Element {
	if !ws.started {
		ws.started = true
		if ws.onStart != nil {
			ws.onStart(cx.Handle())
		}
	}
	th := cx.Theme()
	nav := ui.Div().ID("nav").Column().Width(180).Gap(4).Padding(12).Background(th.Surface)
	for p := range Pages {
		nav.Child(ui.Button(p.String(), strings.ToUpper(p.String()[:1])+p.String()[1:]).
			Checked(p == ws.page).OnToggle(func(*ui.Cx, bool) { ws.Show(p) }))
	}
	title := ui.Text(fmt.Sprintf("%s · visit %d", ws.page, ws.visits)).ID("title").FontSize(20).Bold()
	main := ui.Div().ID("main").Column().Grow(1).MinWidth(0).Gap(12).Padding(16).
		Child(title, ws.body(th, ws.page).Grow(1).MinHeight(0))
	return ui.Div().Row().SizeFull().Background(th.Background).Child(nav, main)
}

// body returns page p's body, scrolling vertically.
func (ws *Workspace) body(th *ui.Theme, p Page) *ui.DivElement {
	d := ui.Div().ID(p.String()).Column().OverflowYScroll()
	switch p {
	case PageTable:
		head := ui.Div().Row().Gap(8).Padding(4).Background(th.Surface)
		for _, h := range tableHeads {
			head.Child(ui.Text(h).Bold().Width(200))
		}
		d.Child(head)
		for i := range ws.table {
			row := &ws.table[i]
			r := ui.Div().ID("r" + strconv.Itoa(i)).Row().Gap(8).Padding(4)
			for c, v := range row {
				t := ui.Text(v).Width(200).Truncate()
				if c == 3 {
					t.Mono().TextAlign(ui.End)
				}
				r.Child(t)
			}
			d.Child(r)
		}
	case PageCards:
		grid := ui.Div().Row().FlexWrap().Gap(12)
		for i := range ws.cards {
			c := &ws.cards[i]
			grid.Child(ui.Div().ID("c"+strconv.Itoa(i)).Column().Width(220).Gap(6).Padding(12).
				Radius(th.Radius).Border(1, th.Border).Background(th.Surface).Child(
				ui.Text(c.title).Bold().Truncate(),
				ui.Text(c.subtitle).TextColor(th.TextMuted).FontSize(12),
				ui.Div().Row().Gap(6).Child(
					ui.Text(c.tag1).FontSize(11).Padding(2).Background(th.SurfaceHover),
					ui.Text(c.tag2).FontSize(11).Padding(2).Background(th.SurfaceHover)),
				ui.Button("open", "Open")))
		}
		d.Child(grid)
	case PageForm:
		for i := range ws.fields {
			f := &ws.fields[i]
			d.Child(ui.Div().ID("f"+strconv.Itoa(i)).Row().Gap(12).Padding(4).AlignItems(ui.Center).Child(
				ui.Text(f.label).Width(160),
				ui.TextField("value", f.value).Label(f.label).Width(260).OnChange(func(_ *ui.Cx, s string) { f.value = s }),
				ui.Checkbox("enabled", f.checked).Text("Enabled").OnToggle(func(_ *ui.Cx, on bool) { f.checked = on }),
				ui.Text(f.hint).TextColor(th.TextMuted).FontSize(12).Grow(1).Truncate()))
		}
	case PageDocument:
		for i, s := range &ws.paragraphs {
			if i%10 == 0 {
				d.Child(ui.Text(fmt.Sprintf("Section %d", i/10+1)).FontSize(18).Bold().Padding(4))
			}
			d.Child(ui.Text(s).ID("p" + strconv.Itoa(i)).LineHeight(1.4).Padding(4))
		}
	}
	return d
}

// sheet is a secondary window's content: one of the workspace's pages.
type sheet struct {
	ws   *Workspace
	page Page
	n    int
}

func (s *sheet) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	return ui.Div().Column().SizeFull().Gap(12).Padding(16).Background(th.Background).Child(
		ui.Text(fmt.Sprintf("Window %d: %s", s.n, s.page)).ID("title").FontSize(20).Bold(),
		s.ws.body(th, s.page).Grow(1).MinHeight(0))
}
