package main

import (
	"image"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

type galleryThemeProbe struct {
	*Gallery
	theme *ui.Theme
}

func (p *galleryThemeProbe) Render(cx *ui.Cx) ui.Element {
	p.theme = cx.Theme()
	return p.Gallery.Render(cx)
}

func TestGalleryAppearance(t *testing.T) {
	probe := &galleryThemeProbe{Gallery: NewGallery()}
	w := ui.NewHeadless(probe, ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	w.Run(configureGalleryAppearance)

	const checkbox = "gallery/page/controls/c1"
	const selectID = "gallery/nav/appearance"
	check := func(want ui.WindowAppearance, dark bool) {
		t.Helper()
		w.Run(func(app *ui.App) {
			if got := app.WindowAppearance(); got != want {
				t.Errorf("WindowAppearance = %v, want %v", got, want)
			}
			theme := ui.LightTheme()
			if dark {
				theme = ui.DarkTheme()
			}
			if probe.theme.Background != theme.Background {
				t.Errorf("content background = %v, want %v", probe.theme.Background, theme.Background)
			}
		})
		if n := w.Find(checkbox); n == nil || n.Checked == nil || *n.Checked != dark {
			t.Errorf("Dark mode checkbox = %+v, want checked %v", n, dark)
		}
	}
	choose := func(index int) {
		t.Helper()
		must(t, w.Click(selectID))
		opts := w.Find(selectID + "/options")
		if opts == nil || index >= len(opts.Children) {
			t.Fatalf("appearance options missing for index %d: %+v", index, opts)
		}
		must(t, w.Click(opts.Children[index].ID))
	}

	check(ui.WindowAppearanceLight, false)
	choose(2)
	check(ui.WindowAppearanceDark, true)
	w.SetSystemPreferences(ui.SystemPreferences{Appearance: ui.AppearanceDark})
	w.SetSystemPreferences(ui.SystemPreferences{Appearance: ui.AppearanceLight})
	check(ui.WindowAppearanceDark, true)
	choose(0)
	check(ui.WindowAppearanceSystem, false)
	w.SetSystemPreferences(ui.SystemPreferences{Appearance: ui.AppearanceDark})
	check(ui.WindowAppearanceSystem, true)
	must(t, w.Click(checkbox))
	check(ui.WindowAppearanceLight, false)
	must(t, w.Click(checkbox))
	check(ui.WindowAppearanceDark, true)
	choose(1)
	check(ui.WindowAppearanceLight, false)
}

func TestNavigationAndMotionFills(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1600})
	defer w.Close()
	th := ui.DarkTheme()
	th.AccentFill = ui.RGB(0xff00ff)
	w.Run(func(app *ui.App) { app.SetTheme(th) })
	must(t, w.Click("gallery/nav/motion"))
	must(t, w.Click("gallery/page/motion/stagger"))
	img := screenshot(t, w)
	for _, id := range []string{"gallery/nav/motion", "gallery/page/motion/cards/c0"} {
		b := w.Find(id).Bounds
		if c := img.RGBAAt(int(b[0]+4), int(b[1]+b[3]/2)); c.R < 250 || c.G > 5 || c.B < 250 {
			t.Errorf("%s: background %v, want AccentFill", id, c)
		}
	}
}

func TestDisplayDiagnostics(t *testing.T) {
	g := NewGallery()
	logger := slog.New(&displayLog{Handler: slog.DiscardHandler, page: g.display})
	logger.Debug("ambi window backend", "backend", "wayland")
	logger.Debug("ambi window size", "window", "w1", "scale", 1.25)
	w := ui.NewHeadless(g, ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must(t, w.Click("gallery/nav/display"))
	const page = "gallery/page/display/"
	if n := w.Find(page + "backend"); n == nil || n.Label != "Window backend: wayland" {
		t.Fatalf("backend = %+v", n)
	}
	w.Run(func(*ui.App) {
		logger.Debug("ambi window size", "window", "w1", "scale", 1.5)
		logger.Debug("ambi window size", "window", "w2", "scale", 2.0)
	})
	if n := w.Find(page + "scale"); n == nil || n.Label != "Surface scale: 1.5×" {
		t.Fatalf("scale = %+v", n)
	}
	must(t, w.Scroll(page+"wheel-pad", 7))
	if n := w.Find(page + "wheel-pad/event"); n == nil || !strings.Contains(n.Label, "Precise = true") {
		t.Fatalf("wheel = %+v", n)
	}
}

func TestDisplayHiddenTargetClosesWithGallery(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must(t, w.Click("gallery/nav/display"))
	must(t, w.Click("gallery/page/display/activate"))
	windows := w.Windows()
	if len(windows) != 2 || !windows[1].Visible() {
		t.Fatal("activation target did not open")
	}
	must(t, windows[1].Click("hide"))
	if windows[1].Visible() || len(w.Windows()) != 2 {
		t.Fatal("expected a hidden test window")
	}
	if !w.RequestClose() || len(w.Windows()) != 0 {
		t.Fatal("closing the gallery left a window open")
	}
}

func TestGalleryPages(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	if err := w.Click("gallery/page/controls/primary"); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("gallery/page/controls/clicks").Label; got != "Clicked 1 times" {
		t.Fatalf("clicks = %q", got)
	}
	if err := w.Click("gallery/page/controls/name"); err != nil {
		t.Fatal(err)
	}
	w.Type("Ada")
	if got := w.Find("gallery/page/controls/greeting").Label; got != "Hello, Ada!" {
		t.Fatalf("greeting = %q", got)
	}
	if err := w.Click("gallery/page/controls/notes"); err != nil {
		t.Fatal(err)
	}
	w.Type("line one")
	w.Press("enter")
	w.Type("line two")
	if got := w.Find("gallery/page/controls/notes").Value; got != "line one\nline two" {
		t.Fatalf("notes = %q", got)
	}
	if w.Find("gallery/page/controls/details/content/note") != nil {
		t.Fatal("disclosure content visible while collapsed")
	}
	w.Focus("gallery/page/controls/details/title")
	if err := w.Click("gallery/page/controls/details/title"); err != nil {
		t.Fatal(err)
	}
	if n := w.Find("gallery/page/controls/details/title"); n == nil || n.Expanded == nil || !*n.Expanded {
		t.Fatalf("disclosure title after expand = %+v", n)
	}
	if w.Find("gallery/page/controls/details/content/note") == nil {
		t.Fatal("disclosure content missing after expand")
	}
	if err := w.Click("gallery/page/controls/details/title"); err != nil {
		t.Fatal(err)
	}
	if w.Find("gallery/page/controls/details/content/note") != nil {
		t.Fatal("disclosure content remained in semantics after collapse")
	}
	w.Focus("gallery/page/controls/pop-trigger")
	if err := w.Click("gallery/page/controls/pop-trigger"); err != nil {
		t.Fatal(err)
	}
	if w.Find("gallery/page/controls/filter") == nil {
		t.Fatal("popover missing after clicking trigger")
	}
	if got := w.Focused(); got != "gallery/page/controls/filter/enabled" {
		t.Fatalf("popover initial focus = %q, want gallery/page/controls/filter/enabled", got)
	}
	w.Press("space")
	if err := w.Click("gallery/page/controls/filter/keyword"); err != nil {
		t.Fatal(err)
	}
	w.Type("ui")
	if got := w.Find("gallery/page/controls/pop-status").Label; got != `Filter: only active, keyword "ui"` {
		t.Fatalf("popover status = %q", got)
	}
	w.Press("tab")
	if w.Find("gallery/page/controls/filter") == nil {
		t.Fatal("tabbing out of popover unexpectedly dismissed it")
	}
	w.Focus("gallery/page/controls/filter/keyword")
	w.Press("escape")
	if w.Find("gallery/page/controls/filter") != nil {
		t.Fatal("escape did not dismiss popover")
	}
	if got := w.Focused(); got != "gallery/page/controls/pop-trigger" {
		t.Fatalf("popover Esc return focus = %q, want gallery/page/controls/pop-trigger", got)
	}
	if err := w.Click("gallery/page/controls/pop-trigger"); err != nil {
		t.Fatal(err)
	}
	if w.Find("gallery/page/controls/filter") == nil {
		t.Fatal("popover failed to reopen")
	}
	if err := w.Click("gallery/page/controls/pop-trigger"); err != nil {
		t.Fatal(err)
	}
	if w.Find("gallery/page/controls/filter") != nil {
		t.Fatal("clicking trigger did not dismiss popover cleanly")
	}

	// Dynamic Toolbar card: scroll into view, verify overflow under narrow width, MenuRadioGroup projection, and recovery.
	must(t, w.Scroll("gallery/page", 400))
	const tbHost = "gallery/page/controls/tb-host/"
	if w.Find(tbHost+"tb/bold") == nil || w.Find(tbHost+"tb/mode") == nil {
		t.Fatal("toolbar items missing in wide gallery state")
	}
	must(t, w.Click("gallery/page/controls/tb-narrow"))
	if w.Find(tbHost+"tb/new") == nil || w.Find(tbHost+"tb/mode") != nil || w.Find(tbHost+"tb/overflow") == nil {
		t.Fatal("narrow toolbar did not keep pinned New and overflow low-priority Mode")
	}
	must(t, w.Click(tbHost+"tb/overflow"))
	if err := w.Click(tbHost + "tb/overflow/menu/mode/grid"); err != nil {
		t.Fatalf("projected MenuRadioGroup click failed: %v", err)
	}
	if got := w.Find("gallery/page/controls/tb-status").Label; !strings.Contains(got, "Mode Grid") {
		t.Fatalf("toolbar status after overflow select = %q", got)
	}
	must(t, w.Click("gallery/page/controls/tb-narrow"))
	if w.Find(tbHost+"tb/mode") == nil {
		t.Fatal("toolbar mode group did not recover when widened")
	}
	must(t, w.Scroll("gallery/page", -400))
	for _, id := range []string{"forms", "collections", "text", "layout", "list", "visuals", "motion", "feedback", "canvas", "components", "controls"} {
		if err := w.Click("gallery/nav/" + id); err != nil {
			t.Fatalf("nav %s: %v", id, err)
		}
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatalf("page %s: %v", id, errs)
		}
	}
	if err := w.Click("gallery/nav/list"); err != nil {
		t.Fatal(err)
	}
	if err := w.Click("gallery/page/vlist/rows/3/row"); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("gallery/page/vlist/status").Label; got != "Selected row 3" {
		t.Fatalf("status = %q", got)
	}
}

// Exercise the sidebar's real pointer route on both sides of every page.
func TestGalleryPageDirections(t *testing.T) {
	pairs := map[string][2]string{
		"controls":    {"controls/default", "controls/primary"},
		"layout":      {"layout/inbox", "layout/badge"},
		"forms":       {"forms/style/bold", "forms/style/italic"},
		"grid":        {"grid/spans/sidebar", "grid/spans/main"},
		"collections": {"collections/fruits", "collections/project"},
		"visuals":     {"visuals/view", "visuals/more"},
		"feedback":    {"feedback/bar", "feedback/percent"},
		"charts":      {"charts/status", "charts/share"},
		"components":  {"components/food/stars", "components/food/value"},
		"title-bar":   {"title-bar/sidebar", "title-bar/controls"},
	}
	g := NewGallery()
	w := ui.NewHeadless(g, ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	for _, section := range g.sections {
		t.Run(section.id, func(t *testing.T) {
			must(t, w.Click("gallery/nav/"+section.id))
			for _, rtl := range []bool{false, true} {
				if rtl {
					must(t, w.Click("gallery/nav/rtl"))
				}
				nav := w.Find("gallery/nav/" + section.id)
				page := w.Find("gallery/page")
				if nav == nil || !nav.Selected || page == nil || (nav.Bounds[0] > page.Bounds[0]) != rtl {
					t.Fatalf("rtl=%v: selected item %+v, page %+v", rtl, nav, page)
				}
				if pair, ok := pairs[section.id]; ok {
					first, second := w.Find("gallery/page/"+pair[0]), w.Find("gallery/page/"+pair[1])
					if first == nil || second == nil || (first.Bounds[0] > second.Bounds[0]) != rtl {
						t.Fatalf("rtl=%v: page elements %+v, %+v", rtl, first, second)
					}
				}
				switch section.id {
				case "motion":
					const base = "gallery/page/motion/curves/curve0/track"
					track, dot := w.Find(base), w.Find(base+"/dot")
					if track == nil || dot == nil || (dot.Bounds[0] > track.Bounds[0]) != rtl {
						t.Fatalf("rtl=%v: track %+v, dot %+v", rtl, track, dot)
					}
				case "list":
					must(t, w.Click("gallery/page/vlist/rows/3/row"))
					if got := w.Find("gallery/page/vlist/status").Label; got != "Selected row 3" {
						t.Fatal(got)
					}
				case "canvas":
					chart := w.Find("gallery/page/canvas/chart").Bounds
					w.HoverAt(chart[0]+chart[2]-1, chart[1]+chart[3]/2)
					if got := w.Find("gallery/page/canvas/status").Label; !strings.HasPrefix(got, "Point 119:") {
						t.Fatalf("rtl=%v: physical rightmost sample: %q", rtl, got)
					}
					if imgCanvas := w.Find("gallery/page/canvas/images"); imgCanvas == nil || imgCanvas.Bounds[2] <= 0 {
						t.Fatalf("rtl=%v: missing canvas DrawImage showcase", rtl)
					}
					must(t, w.Scroll("gallery/page", 400))
					must(t, w.Click("gallery/page/canvas/swap-atlas"))
					must(t, w.Scroll("gallery/page", -400))
				}
				if section.id == "text" {
					const sample = "gallery/page/text/directions/"
					if w.Find(sample + "arabic").Bounds[0] <= w.Find(sample + "hebrew").Bounds[0] ||
						w.Find(sample + "latin/label").Bounds[0] >= w.Find(sample + "latin/code").Bounds[0] {
						t.Fatalf("nested direction sample, window RTL=%v", rtl)
					}
				}
				if errs := w.Errors(); len(errs) != 0 {
					t.Fatalf("rtl=%v: %v", rtl, errs)
				}
			}
			must(t, w.Click("gallery/nav/rtl"))
		})
	}
}

func TestTitleBarPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must(t, w.Click("gallery/nav/title-bar"))
	const page = "gallery/page/title-bar/"
	for i, example := range []struct {
		button string
		title  string
	}{
		{"sidebar", "Title bar: sidebar and tabs"},
		{"controls", "Title bar: app-placed controls"},
	} {
		must(t, w.Click(page+example.button))
		windows := w.Windows()
		if len(windows) != i+2 || windows[i+1].Title() != example.title {
			t.Fatalf("opening %q: got %d windows", example.title, len(windows))
		}
		demo := windows[i+1]
		const root = "title-bar-demo/"
		if n := demo.Find(root + "toolbar/status"); n == nil || n.Label != "Standard title bar" {
			t.Fatalf("standard title bar fallback: %+v", n)
		}
		must(t, demo.Click(root+"header/tabs/activity"))
		if n := demo.Find(root + "panel"); n == nil || n.Label != "Activity" {
			t.Fatalf("activity panel: %+v", n)
		}
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestTitleBarExamplePhysicalInsets(t *testing.T) {
	area := ui.TitleBarArea{Height: 44, LeftInset: 65, RightInset: 20}
	for _, direction := range []ui.LayoutDirection{ui.LayoutDirectionLeftToRight, ui.LayoutDirectionRightToLeft} {
		w := ui.NewHeadless(&titleBarExample{placeControls: true, selected: "overview"}, ui.HeadlessOptions{
			Width: 720, Height: 400, TitleBar: ui.TitleBarOverlay, TitleBarArea: area, PlaceWindowControls: true,
			LayoutDirection: direction,
		})
		tabs := w.Find("title-bar-demo/header/tabs")
		if tabs == nil {
			t.Errorf("direction %v: tabs missing", direction)
		} else if direction == ui.LayoutDirectionLeftToRight && tabs.Bounds[0] != area.LeftInset+24 ||
			direction == ui.LayoutDirectionRightToLeft && tabs.Bounds[0]+tabs.Bounds[2] != 720-area.RightInset-24 {
			t.Errorf("direction %v: tabs %+v, want start edge to reserve the physical inset and padding", direction, tabs)
		}
		if errs := w.Errors(); len(errs) != 0 {
			t.Error(errs)
		}
		w.Close()
	}
}

func TestTitleBarExampleSidebarDirections(t *testing.T) {
	const ltr, rtl = ui.LayoutDirectionLeftToRight, ui.LayoutDirectionRightToLeft
	const width, sidebarWidth = 560, 208
	for _, tc := range []struct {
		name        string
		direction   ui.LayoutDirection
		left, right float32
	}{
		{"Windows LTR", ltr, 0, 138},
		{"Windows RTL", rtl, 138, 0},
		{"macOS LTR", ltr, 76, 0},
		{"macOS RTL", rtl, 0, 76},
		{"macOS with application override", rtl, 76, 0},
		{"X11 split", rtl, 111, 37},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := ui.NewHeadless(&titleBarExample{selected: "overview"}, ui.HeadlessOptions{
				Width: width, Height: 300, TitleBar: ui.TitleBarOverlay, LayoutDirection: tc.direction,
				TitleBarArea: ui.TitleBarArea{Height: 48, LeftInset: tc.left, RightInset: tc.right},
			})
			defer w.Close()
			const root = "title-bar-demo/"
			workspace := w.Find(root + "sidebar/workspace")
			tabs := w.Find(root + "header/tabs")
			if workspace == nil || tabs == nil || len(tabs.Children) != 2 {
				t.Fatalf("workspace = %+v, tabs = %+v", workspace, tabs)
			}
			left, right := float32(0), float32(sidebarWidth)
			if tc.direction == rtl {
				left, right = width-sidebarWidth, width
			}
			x, size := workspace.Bounds[0], workspace.Bounds[2]
			if size < 70 || x < max(left, tc.left) || x+size > min(right, width-tc.right) {
				t.Errorf("workspace at %g, width %g, sidebar [%g,%g], insets %g/%g", x, size, left, right, tc.left, tc.right)
			}
			if x, size := tabs.Bounds[0], tabs.Bounds[2]; x < tc.left || x+size > width-tc.right ||
				(tc.direction == rtl && x+size > left) || (tc.direction == ltr && x < right) {
				t.Errorf("tabs %v overlap the sidebar or window controls", tabs.Bounds)
			}
			if errs := w.Errors(); len(errs) != 0 {
				t.Error(errs)
			}
		})
	}
}

func TestVisualsPopups(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680, ManualClock: true})
	defer w.Close()
	if err := w.Click("gallery/nav/visuals"); err != nil {
		t.Fatal(err)
	}
	if err := w.Click("gallery/page/visuals/size"); err != nil {
		t.Fatal(err)
	}
	sizeOpts := w.Find("gallery/page/visuals/size/options")
	if sizeOpts == nil || len(sizeOpts.Children) < 4 {
		t.Fatalf("size options missing: %+v", sizeOpts)
	}
	if err := w.Click(sizeOpts.Children[3].ID); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("gallery/page/visuals/size").Value; got != "Extra large" {
		t.Fatalf("select value %q", got)
	}
	const pg = "gallery/page/visuals/"
	status := func() string { return w.Find(pg + "status").Label }
	// Context menu: right click, then Shift-F10 on the focused canvas.
	must(t, w.RightClick(pg+"canvas"))
	must(t, w.Click(pg+"canvas/menu/copy"))
	if status() != "Last command: Copy" || w.Find(pg+"canvas/menu") != nil {
		t.Fatalf("status %q", status())
	}
	must(t, w.Press("shift-f10"))
	if m := w.Find(pg + "canvas/menu"); m == nil || !m.Children[0].Selected {
		t.Fatalf("shift-f10: %+v focus %q", m, w.Focused())
	}
	must(t, w.Press("enter"))
	if status() != "Last command: Cut" {
		t.Fatalf("status %q focus %q errs %v", status(), w.Focused(), w.Errors())
	}
	// Paste reads the clipboard: an image another program copied, then text.
	must(t, w.SetClipboardData(ui.DataPackage{Text: "photo.png", Image: image.NewRGBA(image.Rect(0, 0, 40, 30))}))
	must(t, w.RightClick(pg+"canvas"))
	must(t, w.Click(pg+"canvas/menu/paste"))
	w.Settle()
	if status() != "Last command: Paste: 40×30 image" {
		t.Fatalf("status %q errs %v", status(), w.Errors())
	}
	must(t, w.SetClipboardData(ui.TextPackage("héllo")))
	must(t, w.RightClick(pg+"canvas"))
	must(t, w.Click(pg+"canvas/menu/paste"))
	w.Settle()
	if status() != "Last command: Paste: 5 characters" {
		t.Fatalf("status %q errs %v", status(), w.Errors())
	}
	// Menu button with a submenu: the disabled item is skipped, the check
	// mark follows the state.
	must(t, w.Click(pg+"view"))
	if n := w.Find(pg + "view/menu/export"); n == nil || !n.Disabled {
		t.Fatal("export not disabled")
	}
	must(t, w.Hover(pg+"view/menu/zoom"))
	w.Advance(100 * time.Millisecond)
	must(t, w.Click(pg+"view/menu/zoom/menu/level/125"))
	if status() != "Last command: Zoom 125%" {
		t.Fatalf("status %q", status())
	}
	must(t, w.Press("down")) // focus is back on the button: Down opens the menu
	for _, k := range []string{"down", "down", "right"} {
		must(t, w.Press(k))
	}
	if n := w.Find(pg + "view/menu/zoom/menu/level/125"); n == nil || n.Role != string(ui.RoleMenuItemRadio) || n.Checked == nil || !*n.Checked {
		t.Fatalf("zoom 125%% not checked: %+v", n)
	}
	must(t, w.Press("escape"))
	must(t, w.Press("escape"))
	if w.Find(pg+"view/menu") != nil || w.Focused() != pg+"view" {
		t.Fatalf("focus %q", w.Focused())
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCanvasHover(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must(t, w.Click("gallery/nav/canvas"))
	const pg = "gallery/page/canvas/"
	status := func() string { return w.Find(pg + "status").Label }
	if status() != "Move the pointer over the chart." {
		t.Fatalf("status %q", status())
	}
	chart := w.Find(pg + "chart")
	if chart == nil {
		t.Fatal("no chart")
	}
	x, y, cw, ch := chart.Bounds[0], chart.Bounds[1], chart.Bounds[2], chart.Bounds[3]
	// The right end of the chart is the last sample.
	w.HoverAt(x+cw-1, y+ch/2)
	if got := status(); got[:10] != "Point 119:" {
		t.Fatalf("status %q", got)
	}
	if w.Find(pg+"chart/tip") == nil {
		t.Fatal("no tooltip")
	}
	// The tooltip under the pointer does not end the hover.
	w.HoverAt(x+cw/2, y+ch/2)
	w.HoverAt(x+cw/2+14, y+ch/2+14)
	if got := status(); got[:7] != "Point 6" || w.Find(pg+"chart/tip") == nil {
		t.Fatalf("status %q", got)
	}
	w.LeaveWindow()
	if status() != "Move the pointer over the chart." || w.Find(pg+"chart/tip") != nil {
		t.Fatalf("after leave: %q", status())
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestChartsPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1400})
	defer w.Close()
	must(t, w.Click("gallery/nav/charts"))
	const pg = "gallery/page/charts/"
	for _, id := range []string{"latency", "qps", "status", "share", "histogram", "cpu"} {
		if n := w.Find(pg + id); n == nil || n.Role != "chart" || n.Value == "" {
			t.Fatalf("%s: %+v", id, n)
		}
	}
	plot := w.Find(pg + "histogram/plot")
	x, y, pw, ph := plot.Bounds[0], plot.Bounds[1], plot.Bounds[2], plot.Bounds[3]
	w.Drag(x+pw*0.3, y+ph/2, x+pw*0.6, y+ph/2)
	if got := w.Find(pg + "selection").Label; !strings.HasPrefix(got, "Selected 09:") {
		t.Fatalf("status %q", got)
	}
	w.HoverAt(x+pw*0.5, y+ph/2)
	if w.Find(pg+"histogram/plot/tip") == nil {
		t.Fatal("no tooltip")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestListPageSectionHeaders(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must(t, w.Click("gallery/nav/list"))

	const listID = "gallery/page/vlist/rows"
	listNode := w.Find(listID)
	if listNode == nil || listNode.Count == nil || *listNode.Count != 5000 {
		t.Fatalf("list Count = %+v, want 5000", listNode)
	}
	for _, secID := range []string{"sec-ERROR", "sec-WARN"} {
		hdr := w.Find(listID + "/" + secID)
		if hdr == nil || hdr.Role != "heading" || hdr.Index != nil {
			t.Fatalf("header %s = %+v, want heading without Index", secID, hdr)
		}
	}
	must(t, w.Click(listID+"/sec-ERROR"))
	if got := w.Find("gallery/page/vlist/status").Label; got != "Click a row to select it." {
		t.Fatalf("after clicking header status = %q", got)
	}
	for key, wantIdx := range map[string]int{"0": 0, "2": 2, "3": 3} {
		r := w.Find(listID + "/" + key)
		if r == nil || r.Role != "row" || r.Index == nil || *r.Index != wantIdx {
			t.Fatalf("row %s = %+v, want row with Index=%d", key, r, wantIdx)
		}
	}
	must(t, w.Click(listID+"/2/row"))
	if got := w.Find("gallery/page/vlist/status").Label; got != "Selected row 2" {
		t.Fatalf("status after row 2 = %q", got)
	}
	must(t, w.Press("down"))
	if got := w.Find("gallery/page/vlist/status").Label; got != "Selected row 3" {
		t.Fatalf("down should skip WARN header: status = %q", got)
	}
	must(t, w.Press("home"))
	if got := w.Find("gallery/page/vlist/status").Label; got != "Selected row 0" {
		t.Fatalf("home should skip ERROR header: status = %q", got)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestIconsPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1200})
	defer w.Close()
	must(t, w.Click("gallery/nav/icons"))
	const pg = "gallery/page/icons/"
	if n := w.Find(pg + "summary"); n == nil || n.Label != "126 built-in vector icons + 4 RTL directional aliases (24×24 grid)." {
		t.Fatalf("summary = %+v", n)
	}
	total := 0
	seen := map[ui.IconName]string{}
	for _, g := range builtInIconGroups {
		for _, entry := range g.items {
			total++
			if prev, ok := seen[entry.icon]; ok {
				t.Errorf("icon %s repeats %s", entry.name, prev)
			}
			seen[entry.icon] = entry.name
			if w.Find(pg+g.id+"/"+entry.id) == nil {
				t.Errorf("missing icon tile %s/%s", g.id, entry.id)
			}
		}
	}
	if total != 126 {
		t.Fatalf("gallery built-in icon count = %d, want 126", total)
	}
	for _, entry := range directionalIconAliases {
		if w.Find(pg+"directional/"+entry.id) == nil {
			t.Errorf("missing directional alias tile %s", entry.id)
		}
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestGridPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 900})
	defer w.Close()
	must(t, w.Click("gallery/nav/grid"))
	const pg = "gallery/page/grid/"
	for id, label := range map[string]string{"name": "Name", "email": "Email address", "notes": "Notes"} {
		if n := w.Find(pg + "form/" + id); n == nil || n.Label != label {
			t.Errorf("grid field %s = %+v, want label %q", id, n, label)
		}
	}

	must(t, w.Click(pg+"form/actions/save"))
	if got := w.Find(pg + "form-status").Label; got != "Saved Ada Lovelace <ada@example.com>" {
		t.Fatalf("form status = %q", got)
	}

	sidebar := w.Find(pg + "spans/sidebar")
	mainTile := w.Find(pg + "spans/main")
	if sidebar == nil || mainTile == nil || sidebar.Bounds[3] <= mainTile.Bounds[3] {
		t.Fatalf("expected sidebar row-span taller than main: sidebar=%+v main=%+v", sidebar, mainTile)
	}

	// Switch auto-flow from sparse row to dense row and verify tile f2 backfills row 0 col 0.
	f2Sparse := w.Find(pg + "flow-grid/f2")
	must(t, w.Click(pg+"flow/row-dense"))
	f2Dense := w.Find(pg + "flow-grid/f2")
	if f2Sparse == nil || f2Dense == nil || f2Dense.Bounds[1] >= f2Sparse.Bounds[1] {
		t.Fatalf("expected dense row backfill to move f2 up: sparse=%+v dense=%+v", f2Sparse, f2Dense)
	}

	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
