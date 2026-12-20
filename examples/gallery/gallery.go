package main

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/ui"
)

type section struct {
	id, title string
	view      ui.View
}

var galleryAppearances = []ui.WindowAppearance{ui.WindowAppearanceSystem, ui.WindowAppearanceLight, ui.WindowAppearanceDark}

func galleryContentAppearance(app *ui.App) ui.Appearance {
	switch app.WindowAppearance() {
	case ui.WindowAppearanceLight:
		return ui.AppearanceLight
	case ui.WindowAppearanceDark:
		return ui.AppearanceDark
	default:
		return app.SystemPreferences().Appearance
	}
}

func setGalleryAppearance(app *ui.App, appearance ui.WindowAppearance) {
	app.SetWindowAppearance(appearance)
	if appearance == ui.WindowAppearanceSystem {
		app.SetTheme(nil)
		return
	}
	p := app.SystemPreferences()
	p.Appearance = galleryContentAppearance(app)
	app.SetTheme(ui.ThemeForPreferences(p))
}

func configureGalleryAppearance(app *ui.App) {
	setGalleryAppearance(app, ui.WindowAppearanceLight)
}

// Gallery is the root view: a sidebar of sections and the selected page.
type Gallery struct {
	sections []section
	current  int
	display  *displayPage
}

// NewGallery builds the gallery with all pages.
func NewGallery() *Gallery {
	display := &displayPage{}
	return &Gallery{display: display, sections: []section{
		{"controls", "Controls", &controlsPage{volume: 40, price: [2]float32{100, 300}}},
		{"forms", "Forms & inputs", newFormsPage()},
		{"collections", "Collections", newCollectionsPage()},
		{"text", "Text", &textPage{}},
		{"layout", "Layout", &layoutPage{}},
		{"grid", "Grid", newGridPage()},
		{"list", "Virtual list", newListPage(5000)},
		{"visuals", "Visuals & popups", newVisualsPage()},
		{"icons", "Icons", newIconsPage()},
		{"motion", "Motion", &motionPage{}},
		{"feedback", "Navigation & feedback", newFeedbackPage()},
		{"canvas", "Canvas", newCanvasPage()},
		{"charts", "Charts", newChartsPage()},
		{"components", "Custom components", &componentsPage{}},
		{"title-bar", "Title bar", &titleBarPage{}},
		{"display", "Display & input", display},
		{"accessibility", "Accessibility", newAccessibilityPage()},
	}}
}

// Render draws the sidebar and the current page.
func (g *Gallery) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	selected := max(0, slices.Index(galleryAppearances, cx.App().WindowAppearance()))
	nav := ui.Div().ID("nav").Column().Gap(4).Padding(12).Width(200).Shrink(0).OverflowYScroll().
		Background(th.Surface).Border(1, th.Border).
		Child(ui.Text("ambi").TextRole(ui.TextRoleTitle).MarginBottom(8)).
		Child(ui.Checkbox("rtl", cx.LayoutDirection() == ui.LayoutDirectionRightToLeft).Text("Right-to-left").
			OnToggle(func(cx *ui.Cx, rtl bool) {
				direction := ui.LayoutDirectionLeftToRight
				if rtl {
					direction = ui.LayoutDirectionRightToLeft
				}
				cx.App().SetLayoutDirection(direction)
			})).
		Child(ui.SelectStrings("appearance", []string{"System", "Light", "Dark"}).SelectedKey([]string{"System", "Light", "Dark"}[selected]).Label("Theme").
			OnSelect(func(cx *ui.Cx, _ string, item string) {
				if i := slices.Index([]string{"System", "Light", "Dark"}, item); i >= 0 {
					setGalleryAppearance(cx.App(), galleryAppearances[i])
				}
			}))
	for i, s := range g.sections {
		i := i
		item := ui.Div().ID(s.id).Row().AlignItems(ui.Center).PaddingX(10).Height(32).Radius(6).
			Role(ui.RoleButton).Label(s.title).Cursor(ui.CursorPointer).Focusable().
			HoverStyle(func(st *ui.Style) { st.Background(th.SurfaceHover) }).
			OnClick(func(cx *ui.Cx) { g.current = i }).
			Selected(i == g.current).
			Child(ui.Text(s.title))
		if i == g.current {
			item.Background(th.AccentFill).TextColor(th.AccentText).
				HoverStyle(func(st *ui.Style) { st.Background(th.AccentHover) })
		}
		nav.Child(item)
	}
	cur := g.sections[g.current]
	page := ui.Div().ID("page").Column().Grow(1).Padding(24).Gap(16).OverflowYScroll().
		Child(ui.Text(cur.title).TextRole(ui.TextRoleTitleLarge)).
		Child(ui.Embed(cur.view))
	return ui.Div().ID("gallery").Row().SizeFull().Child(nav).Child(page)
}

type controlsPage struct {
	clicks         int
	notifications  bool
	size           int
	wifi           bool
	volume         float32
	price          [2]float32
	detailsOpen    bool
	filterRef      ui.Ref
	popoverOpen    bool
	popoverEnabled bool
	popoverFilter  string
	tbBold         bool
	tbItalic       bool
	tbMode         int
	tbNarrow       bool
	tbClicks       int
	tbResets       int
	name           string
	email          string
	notes          string
}

func (p *controlsPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title string, children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(12).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text(title).TextRole(ui.TextRoleHeadline)).Child(children...)
	}
	greeting := "Type your name above."
	if p.name != "" {
		greeting = "Hello, " + p.name + "!"
	}
	return ui.Div().ID("controls").Column().Gap(16).
		Child(card("Buttons",
			ui.Div().Row().Gap(8).FlexWrap().
				Child(ui.Button("default", "Default").OnClick(func(cx *ui.Cx) { p.clicks++ })).
				Child(ui.Button("primary", "Primary").Primary().OnClick(func(cx *ui.Cx) { p.clicks++ })).
				Child(ui.Button("add", "Add").Icon(ui.IconPlus).OnClick(func(cx *ui.Cx) { p.clicks++ })).
				Child(ui.Button("trash", "").Icon(ui.IconTrash).Label("Delete").Tooltip("Delete").OnClick(func(cx *ui.Cx) { p.clicks++ })).
				Child(ui.Button("disabled", "Disabled").Disabled(true)).
				Child(ui.Button("wide", "A button with a long label").Width(160)),
			ui.Text(fmt.Sprintf("Clicked %d times", p.clicks)).ID("clicks").TextColor(th.TextMuted))).
		Child(card("Checkboxes",
			ui.Checkbox("c0", p.notifications).Text("Receive notifications").OnToggle(func(cx *ui.Cx, v bool) { p.notifications = v }),
			ui.Checkbox("c1", galleryContentAppearance(cx.App()) == ui.AppearanceDark).Text("Dark mode").OnToggle(func(cx *ui.Cx, v bool) {
				appearance := ui.WindowAppearanceLight
				if v {
					appearance = ui.WindowAppearanceDark
				}
				setGalleryAppearance(cx.App(), appearance)
			}),
			ui.Checkbox("c2", true).Text("Always on (disabled)").Disabled(true))).
		Child(card("Choices",
			ui.RadioGroup("size", p.size).Label("Size").Row().Gap(16).
				OnSelect(func(cx *ui.Cx, size int) { p.size = size }).
				Child(
					ui.Radio("small", 0).Text("Small"),
					ui.Radio("medium", 1).Text("Medium"),
					ui.Radio("large", 2).Text("Large"),
				),
			ui.Checkbox("wifi", p.wifi).Text("Wi-Fi").Switch().OnToggle(func(cx *ui.Cx, v bool) { p.wifi = v }),
			ui.Div().Row().FlexWrap().Gap(12).AlignItems(ui.Center).
				Child(ui.Slider("volume", p.volume, 0, 100).Step(1).Width(200).Label("Volume").
					OnChange(func(cx *ui.Cx, v float32) { p.volume = v })).
				Child(ui.Text(fmt.Sprintf("%.0f%%", p.volume)).ID("volume-value").TextColor(th.TextMuted).MarginRight(20)).
				Child(ui.RangeSlider("price", p.price[0], p.price[1], 0, 500).Step(10).Width(200).Label("Price").
					OnChange(func(cx *ui.Cx, start, end float32) { p.price = [2]float32{start, end} })).
				Child(ui.Text(fmt.Sprintf("$%.0f – $%.0f", p.price[0], p.price[1])).ID("price-value").TextColor(th.TextMuted)))).
		Child(card("Text fields",
			ui.TextField("name", p.name).OnChange(func(_ *ui.Cx, s string) { p.name = s }).Placeholder("Your name"),
			ui.TextField("email", p.email).OnChange(func(_ *ui.Cx, s string) { p.email = s }).Placeholder("Email (optional)"),
			ui.TextArea("notes", p.notes).OnChange(func(_ *ui.Cx, s string) { p.notes = s }).Rows(4).Placeholder("Notes: Enter adds a line, mod-Enter submits"),
			ui.Text(greeting).ID("greeting"))).
		Child(card("Disclosure",
			ui.Disclosure("details", "More details", p.detailsOpen).
				OnToggle(func(cx *ui.Cx, open bool) { p.detailsOpen = open }).
				Content(ui.Column(
					ui.Text("Collapsible section content appears when expanded.").ID("note").TextColor(th.TextMuted),
				).Gap(4)))).
		Child(card("Popover", p.renderPopoverCard(th))).
		Child(card("Toolbar", p.renderToolbarCard(th)))
}

func (p *controlsPage) renderToolbarCard(th *ui.Theme) ui.Element {
	hostWidth := float32(520)
	if p.tbNarrow {
		hostWidth = 230
	}
	modeLabel := "List"
	if p.tbMode == 1 {
		modeLabel = "Grid"
	}
	return ui.Column(
		ui.Div().Row().Gap(8).AlignItems(ui.Center).Child(
			ui.Checkbox("tb-narrow", p.tbNarrow).Text("Narrow width (230px)").
				OnToggle(func(_ *ui.Cx, v bool) { p.tbNarrow = v }),
			ui.Button("tb-subtle", "Subtle button").Subtle().OnClick(func(*ui.Cx) { p.tbClicks++ }),
		),
		ui.Div().ID("tb-host").Width(hostWidth).Padding(6).Background(th.Background).Border(1, th.Border).Radius(8).Child(
			ui.Toolbar("tb").Label("Editor toolbar").
				OverflowItems(ui.MenuItem{ID: "reset", Title: "Reset toolbar", OnSelect: func(*ui.Cx) {
					p.tbBold, p.tbItalic, p.tbMode = false, false, 0
					p.tbResets++
				}}).
				Child(
					ui.ToolbarItem(ui.Button("new", "New").Icon(ui.IconPlus).OnClick(func(*ui.Cx) { p.tbClicks++ })).Pin(),
					ui.Button("bold", "Bold").Checked(p.tbBold).OnToggle(func(_ *ui.Cx, v bool) { p.tbBold = v }),
					ui.Button("italic", "Italic").Checked(p.tbItalic).OnToggle(func(_ *ui.Cx, v bool) { p.tbItalic = v }),
					ui.Divider(),
					ui.Button("export", "Export").OnClick(func(*ui.Cx) { p.tbClicks++ }),
					ui.Spacer(),
					ui.ToolbarItem(
						ui.RadioGroup("mode", p.tbMode).Row().Label("View mode").
							OnSelect(func(_ *ui.Cx, v int) { p.tbMode = v }).
							Child(ui.Radio("list", 0).Text("List"), ui.Radio("grid", 1).Text("Grid")),
					).Priority(ui.ToolbarPriorityLow).Overflow(
						ui.MenuRadioGroup("mode", p.tbMode).
							Item(0, ui.MenuItem{ID: "list", Title: "List"}).
							Item(1, ui.MenuItem{ID: "grid", Title: "Grid"}).
							OnSelect(func(_ *ui.Cx, v int) { p.tbMode = v }),
					),
				),
		),
		ui.Text(fmt.Sprintf("Bold %v · Italic %v · Mode %s · Clicks %d · Resets %d",
			p.tbBold, p.tbItalic, modeLabel, p.tbClicks, p.tbResets)).
			ID("tb-status").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted),
	).Gap(10)
}

func (p *controlsPage) renderPopoverCard(th *ui.Theme) ui.Element {
	status := "Filter: inactive"
	if p.popoverEnabled || p.popoverFilter != "" {
		mode := "all"
		if p.popoverEnabled {
			mode = "only active"
		}
		if p.popoverFilter != "" {
			status = fmt.Sprintf("Filter: %s, keyword %q", mode, p.popoverFilter)
		} else {
			status = "Filter: " + mode
		}
	}
	row := ui.Div().Row().Gap(12).AlignItems(ui.Center).
		Child(ui.Button("pop-trigger", "Quick filter").Ref(&p.filterRef).
			OnClick(func(cx *ui.Cx) { p.popoverOpen = !p.popoverOpen })).
		Child(ui.Text(status).ID("pop-status").TextColor(th.TextMuted))
	if p.popoverOpen {
		row.Child(ui.Popover("filter").Label("Quick filter").
			Trigger(&p.filterRef).FocusOnOpen(true).Gap(6).
			OnDismiss(func(*ui.Cx) { p.popoverOpen = false }).
			Content(ui.Column(
				ui.Checkbox("enabled", p.popoverEnabled).Text("Only active").
					OnToggle(func(_ *ui.Cx, v bool) { p.popoverEnabled = v }),
				ui.TextField("keyword", p.popoverFilter).OnChange(func(_ *ui.Cx, s string) { p.popoverFilter = s }).Width(180).Placeholder("Keyword"),
			).Gap(8)))
	}
	return row
}

type textPage struct{}

const selectableSample = "Service: validator\nRequest: health check"

func (p *textPage) selectableText(cx *ui.Cx, card *ui.DivElement) *ui.DivElement {
	copyItems := func(*ui.Cx) []ui.MenuItem {
		return []ui.MenuItem{{ID: "copy", Title: "Copy text", OnSelect: func(cx *ui.Cx) {
			_ = cx.App().WriteClipboard(ui.TextPackage(selectableSample))
		}}}
	}
	value := ui.Text(selectableSample).ID("value").Selectable().
		HoverStyle(func(s *ui.Style) { s.Underline(ui.UnderlineDashed) }).
		Menu(copyItems)
	demo := ui.Div().ID("selectable").Column().ContextMenu(copyItems).Child(value)
	return card.Child(
		ui.Text("Selectable text").TextRole(ui.TextRoleHeadline),
		ui.Text("Click either line or right-click for a menu. Drag or double-click to select text.").TextColor(cx.Theme().TextMuted),
		demo,
	)
}

const lorem = "ambi lays out text with a flexbox engine ported from Taffy, shapes it with HarfBuzz (go-text) and renders glyphs from a persistent GPU atlas. Resize the window to watch this paragraph wrap."

func (p *textPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	box := func() *ui.DivElement {
		return ui.Div().Column().Gap(6).Padding(12).Background(th.Surface).Border(1, th.Border).Radius(8)
	}
	return ui.Div().ID("text").Column().Gap(16).
		Child(p.selectableText(cx, box())).
		Child(box().
			Child(ui.Text("Heading 28").TextRole(ui.TextRoleDisplay)).
			Child(ui.Text("Heading 20 semibold").TextRole(ui.TextRoleTitle).FontWeight(ui.Semibold)).
			Child(ui.Text("Body 14 regular")).
			Child(ui.Text("Caption 12 muted").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)).
			Child(ui.Text("Monospace: func main() { fmt.Println(42) }").Mono())).
		Child(box().Child(ui.Text("Wrapping").TextRole(ui.TextRoleHeadline)).Child(ui.Text(lorem))).
		Child(box().Child(ui.Text("Rich text").TextRole(ui.TextRoleHeadline)).Child(ui.Rich(
			ui.Span("Rich text mixes "), ui.Span("bold").Bold(), ui.Span(", "),
			ui.Span("monospace code").Mono().TextColor(th.Accent), ui.Span(", "),
			ui.Span("underlined").Underline(), ui.Span(" and "), ui.Span("struck").Strikethrough().TextColor(th.TextMuted),
			ui.Span(" spans 🎉 that wrap together like one paragraph when the window is narrow."),
		).ID("rich"))).
		Child(box().Child(ui.Text("Truncate").TextRole(ui.TextRoleHeadline)).Child(ui.Text(lorem).Truncate())).
		Child(box().Child(ui.Text("Max 2 lines").TextRole(ui.TextRoleHeadline)).Child(ui.Text(lorem + " " + lorem).MaxLines(2))).
		Child(box().
			Child(ui.Text("中文与混排").TextRole(ui.TextRoleHeadline)).
			Child(ui.Text("你好，世界！ambi 支持中文、日本語のかな、한국어 与 English 混排，并在窄窗口中按字符换行。")).
			Child(ui.Text("居中对齐的一行文字").TextAlign(ui.Center))).
		Child(box().ID("directions").LayoutDirection(ui.LayoutDirectionRightToLeft).
			Child(ui.Text("العربية والعبرية · ערבית ועברית").TextRole(ui.TextRoleHeadline)).
			Child(ui.Div().Row().Gap(12).
				Child(ui.Text("مرحبا").ID("arabic"), ui.Text("שלום").ID("hebrew"))).
			Child(ui.Div().ID("latin").LayoutDirection(ui.LayoutDirectionLeftToRight).Row().Gap(12).
				Child(ui.Text("Reference").ID("label"), ui.Text("123-456").ID("code")))).
		Child(langBox(box()))
}

// hanSample holds Han characters whose shapes differ between Chinese,
// Japanese and Korean conventions.
const hanSample = "直 骨 次 化 遍 写 角 今 令 关"

// langBox shows the same Han characters in each language (Style.Lang) and
// a Japanese span inside Chinese rich text (TextSpan.Lang).
func langBox(box *ui.DivElement) *ui.DivElement {
	box.ID("langs").Child(ui.Text("Language-specific glyphs").TextRole(ui.TextRoleHeadline))
	for _, l := range []struct{ tag, name string }{
		{"zh-Hans", "Simplified Chinese"}, {"zh-Hant", "Traditional Chinese"}, {"zh-HK", "Hong Kong"},
		{"ja", "Japanese"}, {"ko", "Korean"},
	} {
		box.Child(ui.Div().Row().Gap(12).AlignItems(ui.Center).
			Child(ui.Text(l.name).TextRole(ui.TextRoleCaption).Width(140)).
			Child(ui.Text(hanSample).FontSize(22).Lang(l.tag).ID("lang-" + l.tag)))
	}
	return box.Child(ui.Rich(ui.Span("中文引用日文书名《"), ui.Span("直角三角形の今").Lang("ja"), ui.Span("》")).
		Lang("zh-Hans").FontSize(16).ID("lang-rich"))
}

type layoutPage struct{}

func (p *layoutPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	chip := func(label string, c ui.Color) *ui.DivElement {
		return ui.Div().Padding(10).Radius(6).Background(c).TextColor(ui.White).Child(ui.Text(label))
	}
	row := func(title string, d *ui.DivElement) ui.Element {
		return ui.Div().Column().Gap(6).
			Child(ui.Text(title).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)).
			Child(d.Padding(8).Background(th.Surface).Border(1, th.Border).Radius(8))
	}
	colors := []ui.Color{ui.RGB(0x2f6fde), ui.RGB(0x1f9d72), ui.RGB(0xd9822b), ui.RGB(0xb83280)}
	chips := func() []ui.Element {
		out := make([]ui.Element, len(colors))
		for i, c := range colors {
			out[i] = chip(strconv.Itoa(i+1), c)
		}
		return out
	}
	wrap := ui.Div().Row().FlexWrap().Gap(8)
	for i := 0; i < 14; i++ {
		wrap.Child(chip(fmt.Sprintf("item %d", i+1), colors[i%len(colors)]))
	}
	return ui.Div().ID("layout").Column().Gap(16).
		Child(row("JustifyContent(Start)", ui.Div().Row().Gap(8).Child(chips()...))).
		Child(row("JustifyContent(Center)", ui.Div().Row().Gap(8).JustifyContent(ui.Center).Child(chips()...))).
		Child(row("JustifyContent(SpaceBetween)", ui.Div().Row().JustifyContent(ui.SpaceBetween).Child(chips()...))).
		Child(row("Grow: 1 / 2 / 1", ui.Div().Row().Gap(8).
			Child(chip("1", colors[0]).Grow(1)).Child(chip("2", colors[1]).Grow(2)).Child(chip("1", colors[2]).Grow(1)))).
		Child(row("FlexWrap", wrap)).
		Child(row("Absolute badge", ui.Div().Height(60).
			Child(chip("Inbox", colors[0]).ID("inbox").Width(120)).
			Child(ui.Div().ID("badge").Absolute().Top(2).InsetStart(110).Size(22).Radius(11).Background(th.Danger).
				AlignItems(ui.Center).JustifyContent(ui.Center).
				Child(ui.Text("9").FontSize(11).TextColor(ui.White)))))
}

type entry struct {
	n      int
	level  string
	header bool
}

type listPage struct {
	items    []entry
	ordinary int
	selected int
}

func newListPage(n int) *listPage {
	p := &listPage{ordinary: n, selected: -1}
	errorCount := min(3, n)
	warnCount := min(4, n-errorCount)
	infoCount := (n - errorCount - warnCount) / 2
	debugCount := n - errorCount - warnCount - infoCount
	counts := []struct {
		level string
		count int
	}{
		{"ERROR", errorCount},
		{"WARN", warnCount},
		{"INFO", infoCount},
		{"DEBUG", debugCount},
	}
	next := 0
	for _, g := range counts {
		if g.count == 0 {
			continue
		}
		p.items = append(p.items, entry{level: g.level, header: true})
		for range g.count {
			p.items = append(p.items, entry{n: next, level: g.level})
			next++
		}
	}
	return p
}

func (p *listPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	status := "Click a row to select it."
	if p.selected >= 0 && p.selected < len(p.items) && !p.items[p.selected].header {
		status = fmt.Sprintf("Selected row %d", p.items[p.selected].n)
	}
	return ui.Div().ID("vlist").Column().Gap(8).
		Child(ui.Text(fmt.Sprintf("%d rows in 4 sections, only visible rows are built.", p.ordinary)).TextColor(th.TextMuted)).
		Child(ui.List("rows", ui.Slice(p.items, func(e entry) string {
			if e.header {
				return "sec-" + e.level
			}
			return strconv.Itoa(e.n)
		}), func(cx *ui.Cx, e entry, _ int) ui.Element {
			if e.header {
				return ui.SectionHeader(e.level).PaddingX(12).HeightFull().Row().AlignItems(ui.Center)
			}
			return ui.Div().ID("row").Row().AlignItems(ui.Center).Gap(12).PaddingX(12).HeightFull().
				Child(ui.Text(fmt.Sprintf("%05d", e.n)).Mono().TextColor(th.TextMuted)).
				Child(ui.Text(e.level).Width(56).Bold()).
				Child(ui.Text(fmt.Sprintf("Log message number %d with some detail text", e.n)).Truncate().Grow(1))
		}).SectionHeaders(func(i int) bool { return p.items[i].header }).
			Selected(p.selected).
			OnSelect(func(cx *ui.Cx, i int) { p.selected = i }).
			Typeahead(func(e entry) string { return fmt.Sprintf("%05d %s", e.n, e.level) }).
			RowHeight(28).Height(360).Border(1, th.Border).Radius(8).Background(th.Surface)).
		Child(ui.Text(status).ID("status"))
}
