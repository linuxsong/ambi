//go:build ambi_metrics

package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// These declarations mirror examples/counter/main.go and the Controls, List,
// and Visuals pages in examples/gallery. Keep their coexisting fields/images:
// removing those siblings would conceal a whole-frame repaint exclusion.
// This fixture and its input sequence are frozen across coverage comparisons.
// coverageCounter counts button presses.
type coverageCounter struct{ count int }

// Render describes the counter UI.
func (c *coverageCounter) Render(cx *Cx) Element {
	return Div().Column().Gap(12).Padding(24).AlignItems(Center).JustifyContent(Center).
		Child(Text(fmt.Sprintf("Count: %d", c.count)).FontSize(28).Bold()).
		Child(Div().Row().Gap(8).
			Child(Button("dec", "−").OnClick(func(cx *Cx) { c.count-- })).
			Child(Button("inc", "Increment").Primary().OnClick(func(cx *Cx) { c.count++ })))
}

type coverageControlsPage struct {
	clicks  int
	checked [3]bool
	size    int
	wifi    bool
	volume  float32
	name    string
	email   string
	notes   string
}

func (p *coverageControlsPage) Render(cx *Cx) Element {
	th := cx.Theme()
	card := func(title string, children ...Element) *DivElement {
		return Div().Column().Gap(12).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(Text(title).Bold()).Child(children...)
	}
	greeting := "Type your name above."
	if p.name != "" {
		greeting = "Hello, " + p.name + "!"
	}
	return Div().ID("controls").Column().Gap(16).
		Child(card("Buttons",
			Div().Row().Gap(8).FlexWrap().
				Child(Button("default", "Default").OnClick(func(cx *Cx) { p.clicks++ })).
				Child(Button("primary", "Primary").Primary().OnClick(func(cx *Cx) { p.clicks++ })).
				Child(Button("add", "Add").Icon(IconPlus).OnClick(func(cx *Cx) { p.clicks++ })).
				Child(Button("trash", "").Icon(IconTrash).Label("Delete").Tooltip("Delete").OnClick(func(cx *Cx) { p.clicks++ })).
				Child(Button("disabled", "Disabled").Disabled(true)).
				Child(Button("wide", "A button with a long label").Width(160)),
			Text(fmt.Sprintf("Clicked %d times", p.clicks)).ID("clicks").TextColor(th.TextMuted))).
		Child(card("Checkboxes",
			Checkbox("c0", p.checked[0]).Text("Receive notifications").OnToggle(func(cx *Cx, v bool) { p.checked[0] = v }),
			Checkbox("c1", p.checked[1]).Text("Dark mode").OnToggle(func(cx *Cx, v bool) {
				p.checked[1] = v
				if v {
					cx.App().SetTheme(DarkTheme())
				} else {
					cx.App().SetTheme(LightTheme())
				}
			}),
			Checkbox("c2", true).Text("Always on (disabled)").Disabled(true))).
		Child(card("Choices",
			RadioGroup("size", p.size).Label("Size").Row().Gap(16).
				OnSelect(func(cx *Cx, size int) { p.size = size }).
				Child(
					Radio("small", 0).Text("Small"),
					Radio("medium", 1).Text("Medium"),
					Radio("large", 2).Text("Large"),
				),
			Checkbox("wifi", p.wifi).Text("Wi-Fi").Switch().OnToggle(func(cx *Cx, v bool) { p.wifi = v }),
			Div().Row().Gap(12).AlignItems(Center).
				Child(Slider("volume", p.volume, 0, 100).Step(1).Width(240).Label("Volume").
					OnChange(func(cx *Cx, v float32) { p.volume = v })).
				Child(Text(fmt.Sprintf("%.0f%%", p.volume)).ID("volume-value").TextColor(th.TextMuted)))).
		Child(card("Text fields",
			TextField("name", p.name).OnChange(func(_ *Cx, s string) { p.name = s }).Placeholder("Your name"),
			TextField("email", p.email).OnChange(func(_ *Cx, s string) { p.email = s }).Placeholder("Email (optional)"),
			TextArea("notes", p.notes).OnChange(func(_ *Cx, s string) { p.notes = s }).Rows(4).Placeholder("Notes: Enter adds a line, mod-Enter submits"),
			Text(greeting).ID("greeting")))
}

type coverageEntry struct {
	n     int
	level string
}

type coverageListPage struct {
	items    []coverageEntry
	selected int
}

func newCoverageListPage(n int) *coverageListPage {
	levels := []string{"INFO", "DEBUG", "WARN", "ERROR"}
	p := &coverageListPage{selected: -1}
	for i := 0; i < n; i++ {
		p.items = append(p.items, coverageEntry{n: i, level: levels[(i*7)%len(levels)]})
	}
	return p
}

func (p *coverageListPage) Render(cx *Cx) Element {
	th := cx.Theme()
	status := "Click a row to select it."
	if p.selected >= 0 {
		status = fmt.Sprintf("Selected row %d", p.selected)
	}
	return Div().ID("vlist").Column().Gap(8).
		Child(Text(fmt.Sprintf("%d rows, only visible rows are built.", len(p.items))).TextColor(th.TextMuted)).
		Child(List("rows", Slice(p.items, func(e coverageEntry) string { return strconv.Itoa(e.n) }),
			func(cx *Cx, e coverageEntry, _ int) Element {
				r := Div().ID("row").Row().AlignItems(Center).Gap(12).PaddingX(12).HeightFull().
					HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
					OnClick(func(cx *Cx) { p.selected = e.n }).
					Selected(e.n == p.selected).
					Child(Text(fmt.Sprintf("%05d", e.n)).Mono().TextColor(th.TextMuted)).
					Child(Text(e.level).Width(56).Bold()).
					Child(Text(fmt.Sprintf("Log message number %d with some detail text", e.n)).Truncate().Grow(1))
				if e.n == p.selected {
					r.Background(th.Selection)
				}
				return r
			}).RowHeight(28).Height(360).Border(1, th.Border).Radius(8).Background(th.Surface)).
		Child(Text(status).ID("status"))
}

// coverageVisualsPage shows shadows, rounded clipping, images and popups.
type coverageVisualsPage struct {
	avatar  *ImageData
	sizes   []string
	size    int
	lastCmd string
	wrap    bool
	zoom    int
}

func newCoverageVisualsPage() *coverageVisualsPage {
	return &coverageVisualsPage{
		avatar: NewImage(coverageGradient(128)),
		sizes:  []string{"Small", "Medium", "Large", "Extra large"},
		size:   1,
		zoom:   100,
	}
}

// coverageGradient draws a colorful test image.
func coverageGradient(n int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			fx, fy := float64(x)/float64(n), float64(y)/float64(n)
			r := uint8(255 * (0.5 + 0.5*math.Sin(6*fx)))
			g := uint8(255 * fy)
			b := uint8(255 * (0.5 + 0.5*math.Cos(5*(fx+fy))))
			img.SetRGBA(x, y, color.RGBA{r, g, b, 255})
		}
	}
	return img
}

func (p *coverageVisualsPage) Render(cx *Cx) Element {
	th := cx.Theme()
	card := func(title, body string, shadow func(*DivElement) *DivElement) Element {
		return shadow(Div().Column().Gap(6).Padding(16).Width(180).Background(th.Surface).Radius(10)).
			Child(Text(title).Bold()).Child(Text(body).TextColor(th.TextMuted).FontSize(12))
	}
	cmd := func(label string) func(cx *Cx) { return func(cx *Cx) { p.lastCmd = label } }
	area := Div().ID("canvas").Focusable().Height(120).Background(th.Surface).Border(1, th.Border).Radius(8).
		AlignItems(Center).JustifyContent(Center).
		ContextMenu(func(cx *Cx) []MenuItem {
			return []MenuItem{
				{ID: "cut", Title: "Cut", Keys: "mod-x", OnSelect: cmd("Cut")},
				{ID: "copy", Title: "Copy", Keys: "mod-c", OnSelect: cmd("Copy")},
				{ID: "paste", Title: "Paste", Keys: "mod-v", OnSelect: cmd("Paste")},
			}
		}).
		Child(Text("Right-click here for a context menu (or focus it and press Shift-F10)").TextColor(th.TextMuted))
	zoom := MenuRadioGroup("level", p.zoom).
		Item(75, MenuItem{ID: "75", Title: "75%"}).
		Item(100, MenuItem{ID: "100", Title: "100%"}).
		Item(125, MenuItem{ID: "125", Title: "125%"}).
		OnSelect(func(cx *Cx, v int) { p.zoom, p.lastCmd = v, fmt.Sprintf("Zoom %d%%", v) })
	// A menu button: separators, a disabled item, checkbox and radio items,
	// shortcut hints and a submenu.
	view := Button("view", "View").Menu(
		MenuItem{ID: "refresh", Title: "Refresh", Keys: "mod-r", OnSelect: cmd("Refresh")},
		MenuItem{ID: "export", Title: "Export…", Keys: "mod-shift-e", Disabled: true},
		MenuSeparator,
		MenuCheckboxItem(p.wrap, MenuItem{ID: "wrap", Title: "Wrap lines", OnSelect: func(cx *Cx) { p.wrap, p.lastCmd = !p.wrap, "Toggle wrap" }}),
		MenuItem{ID: "zoom", Title: "Zoom", Items: []MenuItem{zoom}},
		MenuSeparator,
		MenuItem{ID: "reset", Title: "Reset view", OnSelect: cmd("Reset view")},
	)
	more := Button("more", "").Icon(IconMore).Label("More").Menu(
		MenuItem{ID: "about", Title: "About ambi", OnSelect: cmd("About")},
	)
	status := "No command yet."
	if p.lastCmd != "" {
		status = "Last command: " + p.lastCmd
	}
	return Div().ID("visuals").Column().Gap(20).
		Child(Div().Row().Gap(24).Padding(8).
			Child(card("Small", "Offset Y: 1, Blur: 2", func(d *DivElement) *DivElement { return d.Shadow(shadowSmPreset) })).
			Child(card("Medium", "Offset Y: 4, Blur: 12", func(d *DivElement) *DivElement { return d.Shadow(shadowMdPreset) })).
			Child(card("Large", "Offset Y: 12, Blur: 32", func(d *DivElement) *DivElement { return d.Shadow(shadowLgPreset) }))).
		Child(Div().Row().Gap(16).AlignItems(Center).
			Child(Image(p.avatar).Size(64).Radius(32).Label("Round avatar")).
			Child(Image(p.avatar).Size(64).Radius(12).Label("Rounded image")).
			Child(Image(p.avatar).Height(64).Label("Square image")).
			Child(Div().Size(64).Radius(32).OverflowHidden().Border(2, th.Accent).
				Child(Div().Size(64).Background(th.Accent).Child(Text("clip").TextColor(White))))).
		Child(Div().Row().Gap(12).AlignItems(Center).
			Child(Text("Size:")).
			Child(SelectStrings("size", p.sizes).SelectedKey(p.sizes[p.size]).Width(160).OnSelect(func(cx *Cx, _ string, item string) {
				p.size = slices.Index(p.sizes, item)
			})).
			Child(Button("help", "Hover for help").Tooltip(fmt.Sprintf("You chose %s.", p.sizes[p.size]))).
			Child(view).Child(more)).
		Child(area).
		Child(Text(status).ID("status"))
}

// coverageGallery keeps Gallery's sidebar and selected-page wrapper. The three
// real page implementations above are the measured pages; sidebar destinations
// outside this fixture are not activated by the fixed trace.
type coverageGallery struct {
	page     string
	controls *coverageControlsPage
	list     *coverageListPage
	visuals  *coverageVisualsPage
}

func newCoverageGallery(page string) *coverageGallery {
	return &coverageGallery{page: page, controls: &coverageControlsPage{volume: 40},
		list: newCoverageListPage(5000), visuals: newCoverageVisualsPage()}
}

func (g *coverageGallery) Render(cx *Cx) Element {
	th := cx.Theme()
	nav := Div().ID("nav").Column().Gap(4).Padding(12).Width(200).Shrink(0).
		Background(th.Surface).Border(1, th.Border).Child(Text("ambi").FontSize(20).Bold().MarginBottom(8))
	title := ""
	for _, s := range []struct{ id, title string }{
		{"controls", "Controls"}, {"text", "Text"}, {"layout", "Layout"}, {"list", "Virtual list"},
		{"visuals", "Visuals & popups"}, {"feedback", "Navigation & feedback"},
		{"canvas", "Canvas"}, {"charts", "Charts"},
	} {
		item := Div().ID(s.id).Row().AlignItems(Center).PaddingX(10).Height(32).Radius(6).
			Role(RoleButton).Label(s.title).Cursor(CursorPointer).Focusable().
			HoverStyle(func(st *Style) { st.Background(th.SurfaceHover) }).
			OnClick(func(cx *Cx) { g.page = s.id }).Selected(s.id == g.page).Child(Text(s.title))
		if s.id == g.page {
			title = s.title
			item.Background(th.Accent).TextColor(th.AccentText).HoverStyle(func(st *Style) { st.Background(th.AccentHover) })
		}
		nav.Child(item)
	}
	var page View
	switch g.page {
	case "controls":
		page = g.controls
	case "list":
		page = g.list
	case "visuals":
		page = g.visuals
	default:
		panic("coverage trace activated an unmeasured Gallery page: " + g.page)
	}
	content := Div().ID("page").Column().Grow(1).Padding(24).Gap(16).OverflowYScroll().
		Child(Text(title).FontSize(24).Bold()).Child(Embed(page))
	return Div().ID("gallery").Row().SizeFull().Child(nav).Child(content)
}

type coverageAction struct {
	kind, category, target string
	delta                  float32
}

func coverageMoves(targets ...string) []coverageAction {
	var actions []coverageAction
	for _, target := range targets {
		actions = append(actions, coverageAction{kind: "move", category: "hover", target: target},
			coverageAction{kind: "tick", category: "tick", delta: 16})
	}
	return actions
}

func coverageClick(target string) []coverageAction {
	return []coverageAction{
		{kind: "move", category: "hover", target: target},
		{kind: "down", category: "press", target: target},
		{kind: "up", category: "activation", target: target},
		{kind: "tick", category: "tick", delta: 160},
	}
}

func coverageCancelPress(target string) []coverageAction {
	return []coverageAction{
		{kind: "move", category: "hover", target: target},
		{kind: "down", category: "press", target: target},
		{kind: "move", category: "press", target: "outside"},
		{kind: "up", category: "press", target: "outside"},
		{kind: "leave", category: "hover"},
		{kind: "tick", category: "tick", delta: 160},
	}
}

type coverageCount struct {
	inputs, noFrame, attempts, committed, color, otherRepaint int
	reasons                                                   map[string]int
}

func (c *coverageCount) add(other coverageCount) {
	c.inputs += other.inputs
	c.noFrame += other.noFrame
	c.attempts += other.attempts
	c.committed += other.committed
	c.color += other.color
	c.otherRepaint += other.otherRepaint
	if c.reasons == nil {
		c.reasons = map[string]int{}
	}
	for reason, n := range other.reasons {
		c.reasons[reason] += n
	}
}

type coverageResult map[string]coverageCount

func (r coverageResult) add(other coverageResult) {
	for category, count := range other {
		c := r[category]
		c.add(count)
		r[category] = c
	}
}

func (r coverageResult) log(t *testing.T, scenario string) {
	t.Helper()
	for _, category := range []string{"total", "hover", "press", "activation", "scroll", "tick"} {
		c := r[category]
		if c.inputs == 0 {
			continue
		}
		keys := make([]string, 0, len(c.reasons))
		for reason := range c.reasons {
			keys = append(keys, reason)
		}
		slices.Sort(keys)
		reasons := make([]string, 0, len(keys))
		for _, reason := range keys {
			reasons = append(reasons, fmt.Sprintf("%s:%d", reason, c.reasons[reason]))
		}
		rate := 0.0
		if c.committed != 0 {
			rate = 100 * float64(c.color) / float64(c.committed)
		}
		t.Logf("coverage scenario=%s category=%s inputs=%d no-frame=%d attempts=%d color-fast=%d committed=%d other-repaint=%d rate=%.2f%% full-reasons=[%s]",
			scenario, category, c.inputs, c.noFrame, c.attempts, c.color, c.committed, c.otherRepaint, rate, strings.Join(reasons, ","))
	}
}

func coveragePoint(t *testing.T, h *Headless, target string) Point {
	t.Helper()
	if target == "outside" {
		return Point{-10, -10}
	}
	var point Point
	var err error
	h.do(func() {
		f := h.w.presented
		n := f.byID.get(target)
		if strings.HasPrefix(target, "@") {
			for _, candidate := range frameNodes(f) {
				if candidate.kind == kindImage && candidate.label == target[1:] {
					n = candidate
					break
				}
			}
		}
		if n == nil {
			err = fmt.Errorf("trace target %q is missing", target)
			return
		}
		shift, clip := refWindow(f, n)
		visible := n.bounds.translate(shift).Intersect(clip)
		if visible.Empty() {
			err = fmt.Errorf("trace target %q is outside its viewport", target)
			return
		}
		point = visible.Center()
		// Validate without invoking the instrumented hitTest: fixture setup
		// must not add synthetic input work to the next frame's metrics.
		if hit := referenceHit(f, point); !f.contains(n, hit) {
			err = fmt.Errorf("trace target %q is obscured at %v", target, point)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return point
}

// Every input is followed through to idle before its records are drained.
// Cascaded frames retain the initiating action's category. In particular a
// click-triggered Notify and its later hover refresh cannot enter the hover
// denominator. A Notify caused by an actual move remains in that denominator.
func runCoverageTrace(t *testing.T, root View, width, height float32, actions []coverageAction) coverageResult {
	t.Helper()
	h := NewHeadless(root, HeadlessOptions{Width: width, Height: height, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() }) // initial construction is setup, not coverage
	result := coverageResult{}
	for index, action := range actions {
		var point Point
		if action.kind == "move" || action.kind == "down" || action.kind == "up" {
			point = coveragePoint(t, h, action.target)
		}
		var captured bool
		var unexpected []frameMetrics
		h.do(func() { captured = h.w.captureID() != ""; unexpected = recorder.Drain() })
		if len(unexpected) != 0 {
			t.Fatalf("action %d has unclassified background frames: %+v", index, unexpected)
		}
		if action.category == "hover" && captured {
			t.Fatalf("action %d mislabeled captured input as hover", index)
		}
		switch action.kind {
		case "move", "down", "up", "leave":
			kind := map[string]platform.PointerPhase{"move": platform.PointerMove, "down": platform.PointerDown,
				"up": platform.PointerUp, "leave": platform.PointerLeave}[action.kind]
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: kind, Button: platform.PointerButtonPrimary,
					X: point.X, Y: point.Y, Clicks: 1})
			})
		case "tick":
			h.Advance(time.Duration(action.delta) * time.Millisecond)
		case "scroll":
			var err error
			h.do(func() {
				n := h.w.presented.byID.get(action.target)
				if n == nil {
					err = fmt.Errorf("missing scroll target %s", action.target)
					return
				}
				r := n.bounds.Intersect(n.clip)
				h.w.scrollEvent(platform.ScrollEvent{X: r.X + 2, Y: r.Y + 2, DY: action.delta, Precise: true})
			})
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unknown coverage action %q", action.kind)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("action %d %s/%s %s: %v", index, action.category, action.kind, action.target, errs)
		}
		var records []frameMetrics
		h.do(func() { records = recorder.Drain() })
		c := coverageCount{inputs: 1, attempts: len(records), reasons: map[string]int{}}
		for _, m := range records {
			if !m.Committed {
				if m.Produced {
					t.Fatalf("action %d produced an uncommitted frame: %+v", index, m)
				}
				continue
			}
			c.committed++
			if m.ColorRepaint {
				if !m.Repainted {
					t.Fatalf("color repaint lacks repaint marker: %+v", m)
				}
				c.color++
			} else if m.Repainted {
				c.otherRepaint++
			} else {
				c.reasons[m.Fallback.String()]++
			}
		}
		if c.committed == 0 {
			c.noFrame++
		}
		for _, category := range []string{action.category, "total"} {
			combined := result[category]
			combined.add(c)
			result[category] = combined
		}
	}
	if result["hover"].committed == 0 {
		t.Fatal("trace produced no hover frames")
	}
	for category, c := range result {
		full := 0
		for _, n := range c.reasons {
			full += n
		}
		if full+c.color+c.otherRepaint != c.committed {
			t.Fatalf("category %s has inconsistent outcome counts: %+v", category, c)
		}
	}
	return result
}

func TestRepaintCoverageFixedTraces(t *testing.T) {
	galleryTotal, applications := coverageResult{}, coverageResult{}
	run := func(name string, root View, width, height float32, actions []coverageAction, gallery, supplemental bool) {
		t.Run(name, func(t *testing.T) {
			result := runCoverageTrace(t, root, width, height, actions)
			result.log(t, name)
			if gallery {
				galleryTotal.add(result)
			}
			if !supplemental {
				applications.add(result)
			}
		})
	}
	counter := &coverageCounter{}
	actions := coverageMoves("dec", "inc", "inc") // repeated move records a genuine no-frame input
	actions = append(actions, coverageAction{kind: "leave", category: "hover"})
	actions = append(actions, coverageClick("inc")...)
	actions = append(actions, coverageCancelPress("dec")...)
	run("counter", counter, 360, 240, actions, false, false)
	if counter.count != 1 {
		t.Errorf("counter activation/cancel trace changed count to %d, want 1", counter.count)
	}

	controls := newCoverageGallery("controls")
	actions = coverageMoves("gallery/nav/controls", "gallery/nav/list", "gallery/page/controls/default",
		"gallery/page/controls/primary", "gallery/page/controls/add", "gallery/page/controls/trash",
		"gallery/page/controls/disabled", "gallery/page/controls/wide", "gallery/page/controls/c0",
		"gallery/page/controls/c1", "gallery/page/controls/c2")
	actions = append(actions, coverageAction{kind: "scroll", category: "scroll", target: "gallery/page", delta: 250})
	actions = append(actions, coverageMoves("gallery/page/controls/size/small", "gallery/page/controls/size/medium",
		"gallery/page/controls/size/large", "gallery/page/controls/wifi", "gallery/page/controls/volume")...)
	actions = append(actions, coverageAction{kind: "scroll", category: "scroll", target: "gallery/page", delta: 10000})
	actions = append(actions, coverageMoves("gallery/page/controls/name", "gallery/page/controls/email", "gallery/page/controls/notes")...)
	actions = append(actions, coverageClick("gallery/page/controls/name")...)
	actions = append(actions, coverageAction{kind: "scroll", category: "scroll", target: "gallery/page", delta: -10000})
	actions = append(actions, coverageClick("gallery/page/controls/default")...)
	actions = append(actions, coverageCancelPress("gallery/page/controls/primary")...)
	run("gallery-controls", controls, 920, 680, actions, true, false)
	if controls.controls.clicks != 1 {
		t.Errorf("controls activation/cancel trace counted %d clicks, want 1", controls.controls.clicks)
	}

	list := newCoverageGallery("list")
	actions = coverageMoves("gallery/nav/list", "gallery/nav/controls")
	for _, row := range []int{0, 3, 7, 11, 3} {
		actions = append(actions, coverageMoves(fmt.Sprintf("gallery/page/vlist/rows/%d/row", row))...)
	}
	actions = append(actions, coverageClick("gallery/page/vlist/rows/3/row")...)
	actions = append(actions, coverageCancelPress("gallery/page/vlist/rows/7/row")...)
	run("gallery-list", list, 920, 680, actions, true, false)
	if list.list.selected != 3 {
		t.Errorf("list selected row %d, want 3", list.list.selected)
	}

	visuals := newCoverageGallery("visuals")
	actions = coverageMoves("gallery/nav/visuals", "gallery/nav/controls", "@Round avatar", "@Rounded image", "@Square image",
		"gallery/page/visuals/size", "gallery/page/visuals/help", "gallery/page/visuals/view", "gallery/page/visuals/more", "gallery/page/visuals/canvas")
	actions = append(actions, coverageClick("gallery/page/visuals/view")...)
	actions = append(actions, coverageMoves("gallery/page/visuals/view/menu/refresh", "gallery/page/visuals/view/menu/export",
		"gallery/page/visuals/view/menu/wrap", "gallery/page/visuals/view/menu/reset")...)
	actions = append(actions, coverageClick("gallery/page/visuals/view/menu/refresh")...)
	actions = append(actions, coverageCancelPress("gallery/page/visuals/more")...)
	run("gallery-visuals", visuals, 920, 680, actions, true, false)
	if visuals.visuals.lastCmd != "Refresh" {
		t.Errorf("menu activation recorded %q, want Refresh", visuals.visuals.lastCmd)
	}

	// Gallery currently has no linked spans. This supplemental diagnostic is
	// intentionally excluded from the application/Gallery coverage totals.
	links := newView(func(cx *Cx) Element {
		return Div().ID("links").Column().Gap(16).Padding(24).Child(
			Button("neighbor", "Neighbor"), Rich(Span("Read "), Span("first link").Link(func(cx *Cx) {}),
				Span(" or "), Span("second link").Link(func(cx *Cx) {})).ID("rich"))
	})
	actions = coverageMoves("links/neighbor", "links/rich/link0", "links/rich/link1", "links/rich/link0")
	actions = append(actions, coverageClick("links/rich/link1")...)
	actions = append(actions, coverageCancelPress("links/neighbor")...)
	run("supplemental-links", links, 480, 240, actions, false, true)
	galleryTotal.log(t, "gallery-total")
	applications.log(t, "application-total")
}
