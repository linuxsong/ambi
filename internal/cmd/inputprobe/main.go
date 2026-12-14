// Command inputprobe shows a window that reports the pointer input it
// receives, for checking system input injection (D1170): the e2e test
// TestInjectPointer clicks, wheels, scrolls and moves into it and reads
// what arrived from the Agent tree. Each event is also printed on stderr.
//
// The window has a text field, a 4×6 grid of clickable cells and a
// scrolling list; the status texts below them hold the counts and the last
// values received. With -multiline a multi-line text field of numbered
// lines takes the place of the grid and the list, for
// TestInjectMultiLineScroll (ADR-047).
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

const (
	rows, cols = 4, 6
	listRows   = 200
	notesLines = 24
)

type probe struct {
	multiline    bool
	notes        string
	text         string
	moves        int
	moveX, moveY float32
	clicks       int
	cell         string
	wheels       int
	wheelStarts  int
	wheelUpdates int
	wheelEnds    int
	wheel        ui.WheelEvent
	scrollY      float32
}

func (p *probe) recordWheel(e ui.WheelEvent) {
	p.wheels++
	p.wheel = e
	switch e.Phase {
	case ui.WheelStart:
		p.wheelStarts++
	case ui.WheelMove:
		p.wheelUpdates++
	case ui.WheelEnd:
		p.wheelEnds++
	}
}

func (p *probe) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	pad := ui.Div().ID("pad").Column().Gap(4).Grow(1)
	for r := range rows {
		row := ui.Div().Row().Gap(4).Grow(1)
		for c := range cols {
			id := fmt.Sprintf("c%d-%d", r, c)
			row.Child(ui.Div().ID(id).Role(ui.RoleButton).Label(id).Grow(1).Background(th.Surface).
				OnClick(func(*ui.Cx) {
					p.clicks++
					p.cell = id
					fmt.Fprintf(os.Stderr, "inputprobe: click %s\n", id)
				}))
		}
		pad.Child(row)
	}
	list := ui.Div().ID("list").Column().Width(240).Height(360).OverflowYScroll().
		OnScroll(func(_ *ui.Cx, s ui.ScrollInfo) {
			p.scrollY = s.Y
			fmt.Fprintf(os.Stderr, "inputprobe: scroll y=%.1f\n", s.Y)
		})
	for i := range listRows {
		list.Child(ui.Text("Row " + strconv.Itoa(i)))
	}
	var body ui.Element = ui.Div().Row().Gap(8).Height(360).Child(pad, list)
	if p.multiline {
		// The notes take the wheel notches they can scroll and pass the
		// rest on to the probe's handler at their ends.
		body = ui.TextArea("notes", p.notes).OnChange(func(_ *ui.Cx, s string) { p.notes = s }).Height(160)
	}
	w := p.wheel
	return ui.Div().ID("probe").Column().Gap(8).PaddingX(16).PaddingY(16).Background(th.Background).
		OnPointerMove(func(_ *ui.Cx, e ui.PointerEvent) bool {
			p.moves++
			p.moveX, p.moveY = e.X, e.Y
			fmt.Fprintf(os.Stderr, "inputprobe: move %.1f,%.1f\n", e.X, e.Y)
			return true
		}).
		OnWheel(func(cx *ui.Cx, e ui.WheelEvent) bool {
			p.recordWheel(e)
			fmt.Fprintf(os.Stderr, "inputprobe: wheel at %.1f,%.1f delta %.1f,%.1f precise=%t phase=%d momentum=%t\n",
				e.X, e.Y, e.DeltaX, e.DeltaY, e.Precise, e.Phase, e.Momentum)
			// Passing the event on does not re-render (ui.OnWheel), and
			// consuming it would latch gestures away from the list.
			cx.Notify()
			return false
		}).
		Child(
			ui.TextField("field", p.text).OnChange(func(_ *ui.Cx, s string) { p.text = s }),
			body,
			ui.Text(fmt.Sprintf("moves %d at %.1f,%.1f", p.moves, p.moveX, p.moveY)).ID("moves"),
			ui.Text(fmt.Sprintf("clicks %d cell %s", p.clicks, p.cell)).ID("clicks"),
			ui.Text(fmt.Sprintf("wheels %d at %.1f,%.1f delta %.1f,%.1f precise %t phase %d start %d update %d end %d",
				p.wheels, w.X, w.Y, w.DeltaX, w.DeltaY, w.Precise, w.Phase, p.wheelStarts, p.wheelUpdates, p.wheelEnds)).ID("wheels"),
			ui.Text(fmt.Sprintf("scroll %.1f", p.scrollY)).ID("scroll"),
		)
}

func main() {
	multiline := flag.Bool("multiline", false, "show numbered lines in a multi-line text field instead of the grid and the list")
	flag.Parse()
	p := &probe{multiline: *multiline}
	if p.multiline {
		lines := make([]string, notesLines)
		for i := range lines {
			lines[i] = fmt.Sprintf("Line %02d", i+1)
		}
		p.notes = strings.Join(lines, "\n")
	}
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Ambi input probe", Width: 800, Height: 600}, p)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
