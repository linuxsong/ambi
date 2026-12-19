package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// motionPage shows animation timing and curves: a staggered entrance,
// separate enter and exit timing, the curves side by side, and animated
// values.
type motionPage struct {
	cards bool // the staggered cards are shown
	panel bool // the timed panel is shown
	atEnd bool // the curve dots are at the logical end of their tracks

	progress ui.Animated[float32] // the ring's fill, read in a Canvas
	status   string               // the ring's state, set when it starts and by OnSettled
	shake    ui.Animated[float32] // the code box's offset, read in Render
	dim      ui.Animated[float32] // how far the recording dot fades, read in a Canvas
	blinking bool

	switchOn      bool
	selectedTab   string
	selectedFruit int
	controlDialog bool

	scrollList ui.Ref
	scrollRows []int
	scrollInfo ui.ScrollInfo
	scrollDone string

	scrollbarStart ui.Ref
	scrollbarEnd   ui.Ref
	scrollbarView  ui.Ref
	scrollbarX     ui.ScrollbarVisibility
	scrollbarY     ui.ScrollbarVisibility
}

// motionCurves are the curves compared on the page.
var motionCurves = []struct {
	name  string
	curve ui.Easing
}{
	{"EaseOut", ui.EaseOut},
	{"EaseIn", ui.EaseIn},
	{"EaseInOut", ui.EaseInOut},
	{"Linear", ui.Linear},
	{"Spring", ui.Spring},
	{"SpringBounce(0)", ui.SpringBounce(0)},
	{"SpringBounce(0.6)", ui.SpringBounce(0.6)},
	{"CubicBezier(0.68, -0.6, 0.32, 1.6)", ui.CubicBezier(0.68, -0.6, 0.32, 1.6)},
}

func (p *motionPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title, note string, children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(10).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text(title).TextRole(ui.TextRoleHeadline)).
			Child(ui.Text(note).TextColor(th.TextMuted).TextRole(ui.TextRoleCaption)).
			Child(children...)
	}
	toggle := func(id string, on *bool, show, hide string) ui.Element {
		label := show
		if *on {
			label = hide
		}
		return ui.Button(id, label).OnClick(func(cx *ui.Cx) { *on = !*on })
	}

	cards := ui.Div().ID("cards").Row().FlexWrap().Gap(8).MinHeight(56)
	if p.cards {
		for i := range 12 {
			cards.Child(ui.Div().ID(fmt.Sprint("c", i)).Width(72).Height(56).Radius(8).Background(th.AccentFill).
				AlignItems(ui.Center).JustifyContent(ui.Center).
				Enter(ui.Motion{Y: 16}).Transition(280 * time.Millisecond).Ease(ui.SpringBounce(0.2)).Delay(time.Duration(i) * 40 * time.Millisecond).
				Exit(ui.Fade).ExitTiming(ui.Timing{Duration: 120 * time.Millisecond, Easing: ui.EaseIn}).
				Child(ui.Text(fmt.Sprint(i + 1)).TextColor(th.AccentText)))
		}
	}

	area := ui.Div().ID("panel-area").MinHeight(96)
	if p.panel {
		area.Child(ui.Div().ID("panel").Column().Gap(4).Padding(16).Width(280).Radius(10).
			Background(th.Background).Border(1, th.Border).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)}).
			Enter(ui.Motion{Scale: 0.9}).Exit(ui.Motion{Y: 8}).
			EnterTiming(ui.Timing{Duration: 420 * time.Millisecond, Easing: ui.SpringBounce(0.35)}).
			ExitTiming(ui.Timing{Duration: 140 * time.Millisecond, Easing: ui.EaseIn}).
			Child(ui.Text("Timed panel").TextRole(ui.TextRoleBodyStrong)).
			Child(ui.Text("Springs in over 420 ms, leaves in 140 ms.").TextColor(th.TextMuted).TextRole(ui.TextRoleCaption)))
	}

	curves := ui.Div().ID("curves").Column().Gap(8)
	for i, c := range motionCurves {
		track := ui.Div().ID("track").Row().Grow(1).Height(20).Radius(10).Background(th.SurfaceHover)
		if p.atEnd {
			track.JustifyContent(ui.End)
		}
		track.Child(ui.Div().ID("dot").Size(20).Radius(10).Background(th.Accent).
			AnimateLayout().Transition(900 * time.Millisecond).Ease(c.curve))
		curves.Child(ui.Div().ID(fmt.Sprint("curve", i)).Row().Gap(12).AlignItems(ui.Center).
			Child(ui.Text(c.name).Width(240).TextRole(ui.TextRoleCaption).Mono()).
			Child(track))
	}

	// Keep the curves above the examples whose height changes on toggle.
	return ui.Div().ID("motion").Column().Gap(16).
		Child(card("Control motion", "Switch tabs, move focus with Tab, and reopen a menu or selection while it fades.", p.controls())).
		Child(card("Curves", "Each dot glides 900 ms with its curve; the springs take as long as they need to settle.",
			toggle("run", &p.atEnd, "Move to end", "Move to start"), curves)).
		Child(card("Animated values", "Animated[T] read in Render renders the view each frame; read in a Canvas it only repaints.",
			p.values(cx))).
		Child(card("Enter and exit timing", "EnterTiming and ExitTiming replace Transition, Delay and Ease for one direction.",
			toggle("timed", &p.panel, "Show panel", "Hide panel"), area)).
		Child(card("Staggered entrance", "Each card waits Delay(time.Duration(i) * 40 * time.Millisecond) before it springs in; they leave together with ExitTiming.",
			toggle("stagger", &p.cards, "Show cards", "Hide cards"), cards)).
		Child(card("Smooth scroll", "3,000 rows. Scroll the list or choose a new target during movement.", p.smoothList(cx))).
		Child(card("Overlay scrollbars", "Scroll or approach an edge to reveal its thumb, then drag to explore the content.", p.overlayScrollbars(cx)))
}

func (p *motionPage) controls() ui.Element {
	selected := p.selectedTab
	if selected == "" {
		selected = "short"
	}
	fruit := []string{"Apple", "Blackberry", "Cherry", "Grape", "Orange", "Pear"}
	items := make([]ui.MenuItem, 0, len(fruit))
	for i, name := range fruit {
		items = append(items, ui.MenuItem{Title: name, OnSelect: func(*ui.Cx) { p.selectedFruit = i }})
	}
	section := ui.Div().ID("controls").Column().Gap(12).Child(
		ui.Checkbox("switch", p.switchOn).Switch().Text("Enable preview").OnToggle(func(_ *ui.Cx, on bool) { p.switchOn = on }),
		ui.Tabs("tabs", selected).Tab("short", "Preview").Tab("long", "Presentation settings").Tab("other", "Details").
			OnSelect(func(_ *ui.Cx, key string) { p.selectedTab = key }),
		ui.Div().Row().FlexWrap().Gap(8).Child(
			ui.Button("tooltip", "Hover for a tip").Tooltip("This tip fades in and out."),
			ui.Button("menu", "Fruit menu").Menu(items...),
			ui.SelectStrings("select", fruit).SelectedKey(fruit[p.selectedFruit]).OnSelect(func(_ *ui.Cx, _ string, item string) {
				if i := slices.Index(fruit, item); i >= 0 {
					p.selectedFruit = i
				}
			}),
			ui.Button("open", "Open dialog").OnClick(func(*ui.Cx) { p.controlDialog = true }),
		),
	)
	if p.controlDialog {
		close := func(*ui.Cx) { p.controlDialog = false }
		section.Child(ui.Dialog("dialog").Title("Preview settings").Message("The scrim and the dialog card have independent timing.").
			Confirm("Done", close).Cancel("Cancel", close).OnDismiss(close))
	}
	return section
}

func (p *motionPage) smoothList(cx *ui.Cx) ui.Element {
	const rowHeight = 28
	if p.scrollRows == nil {
		p.scrollRows = make([]int, 3000)
		for i := range p.scrollRows {
			p.scrollRows[i] = i + 1
		}
	}
	options := func(target string) ui.ScrollOptions {
		return ui.ScrollOptions{Smooth: true, OnSettled: func(*ui.Cx) { p.scrollDone = "Reached " + target }}
	}
	controls := ui.Div().Row().Gap(8).Child(
		ui.Button("top", "Top").OnClick(func(cx *ui.Cx) { p.scrollList.ScrollTo(cx, float32(math.Inf(-1)), options("top")) }),
		ui.Button("middle", "Row 500").OnClick(func(cx *ui.Cx) { p.scrollList.ScrollToIndex(cx, 499, options("row 500")) }),
		ui.Button("bottom", "Bottom").OnClick(func(cx *ui.Cx) { p.scrollList.ScrollTo(cx, float32(math.Inf(1)), options("bottom")) }),
	)
	rows := ui.List("rows", ui.Slice(p.scrollRows, strconv.Itoa), func(cx *ui.Cx, row, _ int) ui.Element {
		return ui.Div().Row().AlignItems(ui.Center).PaddingX(8).Child(ui.Text(fmt.Sprintf("Row %d", row)))
	}).RowHeight(rowHeight).Height(252).Focusable().Ref(&p.scrollList).Label("Scroll demo rows").Border(1, cx.Theme().Border).
		OnScroll(func(_ *ui.Cx, info ui.ScrollInfo) { p.scrollInfo = info })
	first := 1 + int(max(0, p.scrollInfo.Y)/rowHeight)
	status := fmt.Sprintf("First visible row %d · Offset %.0f px", first, p.scrollInfo.Y)
	return ui.Div().ID("smooth").Column().Gap(8).Child(controls, rows,
		ui.Text(status).ID("offset").TextColor(cx.Theme().TextMuted), ui.Text(p.scrollDone).ID("settled"))
}

func (p *motionPage) overlayScrollbars(cx *ui.Cx) ui.Element {
	theme := cx.Theme()
	start := ui.Text("Top left").ID("near").Ref(&p.scrollbarStart).Absolute().Top(12).Left(12).Bold()
	end := ui.Text("Bottom right").ID("far").Ref(&p.scrollbarEnd).Absolute().Bottom(12).Right(12).Bold()
	lines := ui.Div().Column().Padding(8).Gap(8).Shrink(0)
	for i := 1; i <= 12; i++ {
		lines.Child(ui.Text(fmt.Sprintf("Nested row %d", i)))
	}
	nested := ui.Div().ID("nested").Absolute().Top(50).Left(12).Width(240).Height(94).
		Column().OverflowYScroll().Background(theme.Surface).Border(1, theme.Border).Child(lines)
	content := ui.Div().Width(1040).Height(360).Shrink(0).Background(theme.Background).Child(start, nested, end)
	viewport := ui.Div().ID("viewport").Ref(&p.scrollbarView).Column().Height(168).OverflowScroll().
		ScrollbarVisibilityX(p.scrollbarX).ScrollbarVisibilityY(p.scrollbarY).
		Border(1, theme.Border).Child(content)
	buttons := ui.Div().Row().Gap(8).Child(
		ui.Button("show-start", "Show top left").OnClick(func(cx *ui.Cx) {
			p.scrollbarStart.ScrollIntoView(cx, ui.ScrollOptions{Smooth: true})
		}),
		ui.Button("show-end", "Show bottom right").OnClick(func(cx *ui.Cx) {
			p.scrollbarEnd.ScrollIntoView(cx, ui.ScrollOptions{Smooth: true})
		}),
	)
	policy := func(id, axis string, value *ui.ScrollbarVisibility) ui.Element {
		names := [...]string{"Automatic", "Hidden", "Visible"}
		return ui.Button(id, axis+" scrollbar: "+names[*value]).OnClick(func(*ui.Cx) {
			*value = (*value + 1) % ui.ScrollbarVisibility(len(names))
		})
	}
	settings := ui.Div().Row().FlexWrap().Gap(8).Child(
		policy("scrollbar-x", "Horizontal", &p.scrollbarX),
		policy("scrollbar-y", "Vertical", &p.scrollbarY),
		ui.Button("flash", "Flash scrollbars").OnClick(p.scrollbarView.FlashScrollbars),
	)
	return ui.Div().ID("scrollbars").Column().Gap(8).Child(buttons, settings, viewport)
}

// values shows Animated: a progress ring with a completion callback, a
// shake and a blinking dot.
func (p *motionPage) values(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	status := p.status
	if status == "" {
		status = "Idle"
	}
	load := "Load"
	if p.progress.Target() == 1 {
		load = "Reset"
	}
	ring := ui.Canvas(func(pt *ui.Painter) {
		v := p.progress.Value(pt)
		w, h := pt.Size()
		r := min(w, h)/2 - 5
		pt.StrokeCircle(w/2, h/2, r, ui.Stroke{Width: 8}, th.SurfaceHover)
		if v > 0 {
			start := float32(-math.Pi / 2)
			pt.StrokePath(ui.NewPath().Arc(w/2, h/2, r, start, start+2*math.Pi*v), ui.Stroke{Width: 8, Cap: ui.CapRound}, th.Accent)
		}
		pt.DrawText(w/2, h/2, fmt.Sprintf("%d%%", int(v*100+0.5)), ui.TextStyle{Size: 13, Color: th.Text, Bold: true, Align: ui.Center, Baseline: ui.BaselineMiddle})
	}).ID("ring").Size(72)
	// A fixed column: the longer status text does not push what follows.
	progress := ui.Div().Row().Gap(12).AlignItems(ui.Center).Child(ring,
		ui.Div().Column().Gap(6).Width(130).AlignItems(ui.Start).Child(
			ui.Button("load", load).OnClick(func(cx *ui.Cx) {
				if p.progress.Target() == 1 {
					p.progress.Set(0)
					p.status = ""
					return
				}
				p.status = "Loading…"
				p.progress.AnimateTo(cx, 1, ui.Timing{Duration: 1600 * time.Millisecond, Easing: ui.EaseInOut}).
					OnSettled(func(cx *ui.Cx) { p.status = "Done: OnSettled ran" })
			}),
			ui.Text(status).ID("status").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)))

	shake := ui.Div().Row().Gap(12).AlignItems(ui.Center).Child(
		ui.Button("shake", "Shake").OnClick(func(cx *ui.Cx) {
			p.shake.Keyframes(cx, ui.Timing{Duration: 450 * time.Millisecond, Easing: ui.EaseOut}, 0, -10, 10, -8, 8, -4, 4, 0)
		}),
		// A fixed slot: the shake moves the box, not what follows it.
		ui.Div().Row().Width(130).Child(
			ui.Div().ID("code").Padding(8).Radius(6).Border(1, th.Danger).MarginLeft(10+p.shake.Value(cx)).
				Child(ui.Text("Wrong code").TextColor(th.Danger).TextRole(ui.TextRoleCaption))))

	blinkLabel := "Record"
	if p.blinking {
		blinkLabel = "Stop"
	}
	dot := ui.Canvas(func(pt *ui.Painter) {
		w, h := pt.Size()
		pt.FillCircle(w/2, h/2, 7, th.Danger.WithAlpha(1-p.dim.Value(pt)))
	}).ID("dot").Size(16)
	blink := ui.Div().Row().Gap(12).AlignItems(ui.Center).Child(
		ui.Button("blink", blinkLabel).OnClick(func(cx *ui.Cx) {
			p.blinking = !p.blinking
			if p.blinking {
				p.dim.Loop(cx, ui.Timing{Duration: 1200 * time.Millisecond, Easing: ui.EaseInOut}, 0, 0.85, 0)
			} else {
				p.dim.Set(0)
			}
		}),
		dot, ui.Text("Loop").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))
	return ui.Div().ID("values").Row().Gap(32).AlignItems(ui.Center).Child(progress, shake, blink)
}
