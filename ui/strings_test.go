package ui

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/linuxsong/ambi/internal/platform"
)

func testCustomStrings() Strings {
	return Strings{
		Undo:      "Revoke",
		Redo:      "Reapply",
		Cut:       "Snip",
		Copy:      "Duplicate",
		Paste:     "Insert",
		SelectAll: "Select Every",

		ModifierControl: "Strg",
		ModifierAlt:     "Wahl",
		ModifierShift:   "Umschalt",
		ModifierSuper:   "Befehl",
		KeyNames: map[KeyName]string{
			KeyEnter:  "Eingabe",
			KeyEscape: "Abbruch",
			KeySpace:  "Leerzeichen",
		},

		ClearSearch:          "Clear query text",
		Close:                "Shut sheet",
		Clear:                "Wipe value",
		SearchPlaceholder:    "Filter items",
		NoMatches:            "Nothing found",
		Suggestions:          "Hints list",
		Completions:          "Code picks",
		DismissToast:         "Close banner",
		MoreOptions:          "Extra tools",
		ChooseDate:           "Pick calendar day",
		EmptyDate:            "Unset",
		Calendar:             "Schedule grid",
		CalendarYears:        "Year choices",
		CalendarUnavailable:  "Blocked day",
		ColorPicker:          "Swatch selector",
		ChooseColor:          "Pick pigment",
		ClearColor:           "Remove pigment",
		ColorNone:            "Empty tint",
		ColorArea:            "Saturation brightness grid",
		ColorRestorePrevious: "Revert old pigment",
		ColorHex:             "Hex code",
		ColorSwatches:        "Preset pigments",
		ColorRed:             "Crimson",
		ColorGreen:           "Emerald",
		ColorBlue:            "Cobalt",
		ColorHue:             "Tint angle",
		ColorSaturation:      "Chroma",
		ColorLightness:       "Tone",
		ColorBrightness:      "Luminance",
		ColorAlpha:           "Opacity",
		ColorFormat:          func(format string) string { return "Notation: " + format },
		ColorSaturationBrightness: func(saturationPercent, brightnessPercent int, hex string) string {
			return fmt.Sprintf("Chroma %d%%, Lum %d%% (%s)", saturationPercent, brightnessPercent, hex)
		},
		Degrees:      func(degrees int) string { return strconv.Itoa(degrees) + " deg" },
		CloseTab:     func(title string) string { return "Shut " + title },
		ResizeColumn: func(title string) string { return "Adjust col " + title },
		ResizePane:   func(label string) string { return "Adjust pane " + label },
		RangeSliderStart: func(label string) string {
			if label == "" {
				return "Begin"
			}
			return label + " begin"
		},
		RangeSliderEnd: func(label string) string {
			if label == "" {
				return "Finish"
			}
			return label + " finish"
		},

		WindowMinimize: "Shrink",
		WindowMaximize: "Expand",
		WindowRestore:  "Unexpand",
		WindowClose:    "Shut window",

		OK:     "Confirm",
		Cancel: "Abort",
		WebDialogTitle: func(host string, mainFrame bool) string {
			if host != "" && mainFrame {
				return "Host " + host
			}
			if host != "" {
				return "Frame " + host
			}
			if mainFrame {
				return "Main prompt"
			}
			return "Frame prompt"
		},
		WebViewSnapshot:      "Snapshot active",
		WebViewUnsupported:   "Unsupported host",
		WebViewStopped:       "Process halted",
		WebViewUnavailable:   "Load failed",
		DateRangePlaceholder: "From date - To date",
	}
}

func findSemNode(root *SemNode, pred func(*SemNode) bool) *SemNode {
	if root == nil {
		return nil
	}
	var found *SemNode
	root.Walk(func(n *SemNode) {
		if found == nil && pred(n) {
			found = n
		}
	})
	return found
}

func assertStringsApplied(t *testing.T, h *Headless, s Strings) {
	t.Helper()
	tree := h.Tree()

	if n := tree.Find("root/sf/clear"); n == nil || n.Label != s.ClearSearch {
		t.Fatalf("SearchField clear button = %+v, want Label %q", n, s.ClearSearch)
	}
	if n := tree.Find("root/tabs/a/close"); n == nil || n.Label != s.CloseTab("Alpha") {
		t.Fatalf("Tabs close button = %+v, want Label %q", n, s.CloseTab("Alpha"))
	}
	if n := findSemNode(tree, func(n *SemNode) bool {
		return strings.HasPrefix(n.ID, "root/tbl/") && n.Role == string(RoleSeparator)
	}); n == nil || n.Label != s.ResizeColumn("Name") {
		t.Fatalf("Table resize handle = %+v, want Label %q", n, s.ResizeColumn("Name"))
	}
	if n := tree.Find("root/split/p1-divider"); n == nil || n.Label != s.ResizePane("Left") {
		t.Fatalf("Split divider = %+v, want Label %q", n, s.ResizePane("Left"))
	}
	if n := tree.Find("root/rs1/start"); n == nil || n.Label != s.RangeSliderStart("") {
		t.Fatalf("RangeSlider start (unlabeled) = %+v, want %q", n, s.RangeSliderStart(""))
	}
	if n := tree.Find("root/rs1/end"); n == nil || n.Label != s.RangeSliderEnd("") {
		t.Fatalf("RangeSlider end (unlabeled) = %+v, want %q", n, s.RangeSliderEnd(""))
	}
	if n := tree.Find("root/rs2/start"); n == nil || n.Label != s.RangeSliderStart("Price") {
		t.Fatalf("RangeSlider start (Price) = %+v, want %q", n, s.RangeSliderStart("Price"))
	}
	if n := tree.Find("root/rs2/end"); n == nil || n.Label != s.RangeSliderEnd("Price") {
		t.Fatalf("RangeSlider end (Price) = %+v, want %q", n, s.RangeSliderEnd("Price"))
	}
	if n := tree.Find("root/ib/close"); n == nil || n.Label != s.DismissToast {
		t.Fatalf("InfoBar close button = %+v, want Label %q", n, s.DismissToast)
	}
	if n := tree.Find("root/tb/overflow"); n == nil || n.Label != s.MoreOptions {
		t.Fatalf("Toolbar overflow button = %+v, want Label %q", n, s.MoreOptions)
	}
}

func TestSetStringsUpdatesLabels(t *testing.T) {
	t.Run("controls_and_memo", func(t *testing.T) {
		q := "ambi"
		type item struct{ name string }
		model := Slice([]item{{"Row 1"}}, func(it item) string { return it.name })
		col := TextCol("name", "Name", func(it item) string { return it.name })

		v := newView(func(cx *Cx) Element {
			return Memo("static", func(cx *Cx) Element {
				return Div().ID("root").Column().SizeFull().Gap(4).Child(
					SearchField("sf", q).OnChange(func(_ *Cx, s string) { q = s }).Width(200),
					Tabs("tabs", "a").Tab("a", "Alpha").OnClose(func(*Cx, string) {}),
					Table("tbl", model, col).Height(80).Width(200).OnColumnResize(func(*Cx, string, float32) {}),
					Split("split",
						Pane("p1", Div().SizeFull()).Size(80).Label("Left"),
						Pane("p2", Div().SizeFull()).Flex(1),
					).Height(60).Width(200),
					RangeSlider("rs1", 10, 40, 0, 100).Width(160),
					RangeSlider("rs2", 10, 40, 0, 100).Label("Price").Width(160),
					InfoBar("ib", InfoBarInformational).Message("Notice").OnClose(func(*Cx) {}),
					Toolbar("tb").Width(90).Child(
						Button("b1", "One").Width(60),
						Button("b2", "Two").Width(60),
						Button("b3", "Three").Width(60),
					),
				)
			})
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 600, verifyIncremental: true})
		defer h.Close()

		assertStringsApplied(t, h, DefaultStrings())

		custom := testCustomStrings()
		h.Run(func(a *App) {
			a.SetStrings(custom)
			if a.stringsVersion != 1 {
				t.Fatalf("stringsVersion = %d, want 1", a.stringsVersion)
			}
			got := a.Strings()
			got.KeyNames[KeyEnter] = "MUTATED"
			if a.Strings().KeyNames[KeyEnter] != custom.KeyNames[KeyEnter] {
				t.Fatal("App.Strings().KeyNames aliased internal map")
			}
		})
		assertStringsApplied(t, h, custom)

		second := testCustomStrings()
		second.ClearSearch = "Reset search"
		second.DismissToast = "Hide alert"
		h.Run(func(a *App) {
			a.SetStrings(second)
			if a.stringsVersion != 2 {
				t.Fatalf("stringsVersion = %d, want 2", a.stringsVersion)
			}
		})
		assertStringsApplied(t, h, second)
		noErrors(t, h)
	})

	t.Run("select_combobox_editor_toast_textmenu", func(t *testing.T) {
		var toastID string
		cbVal := ""
		edVal := ""
		tfVal := "hello"
		selIdx := 0

		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Padding(10).Gap(8).Child(
				Button("toastBtn", "Toast").OnClick(func(cx *Cx) {
					toastID = cx.Toast(Toast{Text: "Saved", Duration: -1})
				}),
				SelectStrings("sel", []string{"Apple", "Banana"}).SelectedKey([]string{"Apple", "Banana"}[selIdx]).Width(180).Searchable().
					OnSelect(func(_ *Cx, _ string, item string) {
						if item == "Banana" {
							selIdx = 1
						} else {
							selIdx = 0
						}
					}),
				Combobox("cb", cbVal, []string{"Alpha", "Beta"}).OnChange(func(_ *Cx, s string) { cbVal = s }).Width(180),
				Editor("ed", edVal).OnChange(func(_ *Cx, s string) { edVal = s }).Width(220).Height(80).Complete(func(_ *Cx, r *CompletionRequest) {
					r.Show([]Completion{{Label: "GROUP BY", To: r.Caret}})
				}),
				TextField("tf", tfVal).OnChange(func(_ *Cx, s string) { tfVal = s }).Width(180),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 600, verifyIncremental: true})
		defer h.Close()

		custom := testCustomStrings()

		// Toast close button label (including live update without recreating toast).
		if err := h.Click("root/toastBtn"); err != nil {
			t.Fatal(err)
		}
		if n := h.Find(toastID + "/close"); n == nil || n.Label != "Dismiss" {
			t.Fatalf("toast close = %+v, want Dismiss", n)
		}
		h.Run(func(a *App) { a.SetStrings(custom) })
		if n := h.Find(toastID + "/close"); n == nil || n.Label != custom.DismissToast {
			t.Fatalf("toast close after SetStrings = %+v, want %q", n, custom.DismissToast)
		}

		// Searchable Select placeholder + empty state while open.
		h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
		if err := h.Click("root/sel"); err != nil {
			t.Fatal(err)
		}
		h.Type("zzz")
		checkSelect := func(placeholder, empty string) {
			t.Helper()
			search := h.Find("root/sel/search")
			if search == nil || (search.Label != placeholder && search.Placeholder != placeholder) {
				t.Fatalf("select search = %+v, want placeholder/label %q", search, placeholder)
			}
			opts := h.Find("root/sel/options")
			if opts == nil || findSemNode(opts, func(n *SemNode) bool { return n.Label == empty }) == nil {
				t.Fatalf("select options missing empty text %q: %+v", empty, opts)
			}
		}
		checkSelect("Search", "No matches")
		h.Run(func(a *App) { a.SetStrings(custom) })
		checkSelect(custom.SearchPlaceholder, custom.NoMatches)
		h.Press("escape")

		// Combobox suggestions list label.
		h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
		if err := h.Click("root/cb"); err != nil {
			t.Fatal(err)
		}
		h.Type("a")
		checkList := func(want string) {
			t.Helper()
			lb := findSemNode(h.Tree(), func(n *SemNode) bool {
				return n.Role == string(RoleList) && n.Label == want
			})
			if lb == nil {
				t.Fatalf("list with Label %q not found in tree", want)
			}
		}
		checkList("Suggestions")
		h.Run(func(a *App) { a.SetStrings(custom) })
		checkList(custom.Suggestions)
		h.Press("escape")

		// Editor completions list label.
		h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
		if err := h.Click("root/ed"); err != nil {
			t.Fatal(err)
		}
		h.Type("gr")
		checkList("Completions")
		h.Run(func(a *App) { a.SetStrings(custom) })
		checkList(custom.Completions)
		h.Press("escape")

		// TextField context menu items.
		h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
		if err := h.RightClick("root/tf"); err != nil {
			t.Fatal(err)
		}
		checkMenuLabels := func(wants ...string) {
			t.Helper()
			menu := findSemNode(h.Tree(), func(n *SemNode) bool { return n.Role == string(RoleMenu) })
			if menu == nil {
				t.Fatalf("context menu not found in tree")
			}
			var got []string
			menu.Walk(func(n *SemNode) {
				if n.Role == string(RoleMenuItem) {
					got = append(got, n.Label)
				}
			})
			if !slices.Equal(got, wants) {
				t.Fatalf("context menu items = %v, want %v", got, wants)
			}
		}
		checkMenuLabels("Cut", "Copy", "Paste", "Select All")
		h.Press("escape")

		h.Run(func(a *App) { a.SetStrings(custom) })
		if err := h.RightClick("root/tf"); err != nil {
			t.Fatal(err)
		}
		checkMenuLabels(custom.Cut, custom.Copy, custom.Paste, custom.SelectAll)
		noErrors(t, h)
	})

	t.Run("date_and_calendar", func(t *testing.T) {
		picked := DateOf(2026, time.May, 10)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Padding(10).Gap(8).Child(
				DateField("df", Date{}),
				Calendar("cal", picked).Unavailable(func(d Date) bool { return d.Day() == 15 }),
				Calendar("cal2", picked).Label("Meeting day"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 700, verifyIncremental: true})
		defer h.Close()

		checkDateCalendar := func(s Strings, expectPopup bool) {
			t.Helper()
			df := h.Find("root/df")
			if df == nil {
				t.Fatal("missing DateField")
			}
			emptySeg := findSemNode(df, func(n *SemNode) bool {
				return n.Role == string(RoleSpinButton) && n.ValueText == s.EmptyDate
			})
			if emptySeg == nil {
				t.Fatalf("DateField missing empty segment with ValueText %q", s.EmptyDate)
			}
			calBtn := h.Find("root/df/" + datePopupButton)
			if calBtn == nil || calBtn.Label != s.ChooseDate {
				t.Fatalf("DateField calendar button = %+v, want Label %q", calBtn, s.ChooseDate)
			}
			if expectPopup {
				dlg := h.Find("root/df/" + datePopupDialog)
				if dlg == nil || dlg.Role != string(RoleDialog) || dlg.Label != s.ChooseDate {
					t.Fatalf("DateField popup dialog = %+v, want Label %q", dlg, s.ChooseDate)
				}
			}
			if cal := h.Find("root/cal"); cal == nil || cal.Label != s.Calendar {
				t.Fatalf("Calendar root = %+v, want Label %q", cal, s.Calendar)
			}
			if cal2 := h.Find("root/cal2"); cal2 == nil || cal2.Label != "Meeting day" {
				t.Fatalf("explicitly labeled Calendar = %+v, want Meeting day", cal2)
			}
			if day := h.Find("root/cal/grid/2026-05-15"); day == nil || day.Description != s.CalendarUnavailable {
				t.Fatalf("unavailable day cell = %+v, want Description %q", day, s.CalendarUnavailable)
			}
		}

		// Open DateField calendar popup.
		if err := h.Click("root/df/" + datePopupButton); err != nil {
			t.Fatal(err)
		}
		checkDateCalendar(DefaultStrings(), true)

		custom := testCustomStrings()
		h.Run(func(a *App) { a.SetStrings(custom) })
		checkDateCalendar(custom, true)
		h.Press("escape")

		// Open Calendar year picker.
		if err := h.Click("root/cal/" + calendarTitleID); err != nil {
			t.Fatal(err)
		}
		if years := h.Find("root/cal/" + calendarYearsID); years == nil || years.Label != custom.CalendarYears {
			t.Fatalf("year picker list = %+v, want Label %q", years, custom.CalendarYears)
		}
		h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
		if years := h.Find("root/cal/" + calendarYearsID); years == nil || years.Label != "Years" {
			t.Fatalf("year picker list after reset = %+v, want Label Years", years)
		}
		noErrors(t, h)
	})

	t.Run("date_range_and_calendar", func(t *testing.T) {
		pickedRange := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 14))
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Padding(10).Gap(8).Child(
				DateRangeField("dr-empty", DateRange{}).Locale(Locale{RegionalFormat: "en-US"}),
				DateRangeField("dr-val", pickedRange).Clearable(true).Locale(Locale{RegionalFormat: "en-US"}),
				RangeCalendar("rc", pickedRange).Locale(Locale{RegionalFormat: "en-US"}).
					Unavailable(func(d Date) bool { return d.Day() == 15 }),
				RangeCalendar("rc2", pickedRange).Label("Trip window").Locale(Locale{RegionalFormat: "en-US"}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 700, Height: 820, verifyIncremental: true})
		defer h.Close()

		checkDateRangeCalendar := func(s Strings, expectPopup bool) {
			t.Helper()
			if dr := h.Find("root/dr-empty"); dr == nil || dr.ValueText != s.DateRangePlaceholder {
				t.Fatalf("empty DateRangeField = %+v, want ValueText %q", dr, s.DateRangePlaceholder)
			}
			if btn := h.Find("root/dr-empty/" + dateRangePopupButton); btn == nil || btn.Label != s.ChooseDate {
				t.Fatalf("DateRangeField calendar button = %+v, want Label %q", btn, s.ChooseDate)
			}
			if clr := h.Find("root/dr-val/" + dateRangeClearButton); clr == nil || clr.Label != s.Clear {
				t.Fatalf("DateRangeField clear button = %+v, want Label %q", clr, s.Clear)
			}
			if expectPopup {
				dlg := h.Find("root/dr-empty/" + dateRangePopupDialog)
				if dlg == nil || dlg.Role != string(RoleDialog) || dlg.Label != s.ChooseDate {
					t.Fatalf("DateRangeField popup dialog = %+v, want Label %q", dlg, s.ChooseDate)
				}
			}
			if rc := h.Find("root/rc"); rc == nil || rc.Label != s.Calendar {
				t.Fatalf("RangeCalendar root = %+v, want Label %q", rc, s.Calendar)
			}
			if rc2 := h.Find("root/rc2"); rc2 == nil || rc2.Label != "Trip window" {
				t.Fatalf("explicitly labeled RangeCalendar = %+v, want Trip window", rc2)
			}
			if day := h.Find("root/rc/" + calendarGridID + "/2026-05-15"); day == nil || day.Description != s.CalendarUnavailable {
				t.Fatalf("RangeCalendar unavailable cell = %+v, want Description %q", day, s.CalendarUnavailable)
			}
		}

		if err := h.Click("root/dr-empty/" + dateRangePopupButton); err != nil {
			t.Fatal(err)
		}
		checkDateRangeCalendar(DefaultStrings(), true)

		custom := testCustomStrings()
		h.Run(func(a *App) { a.SetStrings(custom) })
		checkDateRangeCalendar(custom, true)
		h.Press("escape")

		if err := h.Click("root/rc/" + rangeCalendarTitleID(0)); err != nil {
			t.Fatal(err)
		}
		if years := h.Find("root/rc/" + calendarYearsID); years == nil || years.Label != custom.CalendarYears {
			t.Fatalf("RangeCalendar year picker = %+v, want Label %q", years, custom.CalendarYears)
		}
		h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
		if years := h.Find("root/rc/" + calendarYearsID); years == nil || years.Label != "Years" {
			t.Fatalf("RangeCalendar year picker after reset = %+v, want Label Years", years)
		}
		noErrors(t, h)
	})

	t.Run("window_controls", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("body").SizeFull().MovesWindow()
		})
		tb := &headlessTitleBar{
			controlStyle:    platform.WindowControlStyleGNOME,
			mirrorDirection: true,
			left:            []platform.WindowControl{platform.WindowControlMinimize},
			right:           []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose},
		}
		h := NewHeadless(v, HeadlessOptions{
			Width: 420, Height: 200, TitleBar: TitleBarOverlay,
			PlaceWindowControls: false, TitleBarArea: TitleBarArea{Height: 40},
			titleBar: tb, verifyIncremental: true,
		})
		defer h.Close()

		custom := testCustomStrings()
		checkControls := func(s Strings, maximized bool) {
			t.Helper()
			if n := h.Find(windowControlsScope + "/window-controls-left/minimize"); n == nil || n.Label != s.WindowMinimize {
				t.Fatalf("minimize = %+v, want %q", n, s.WindowMinimize)
			}
			wantMax := s.WindowMaximize
			if maximized {
				wantMax = s.WindowRestore
			}
			if n := h.Find(windowControlsScope + "/window-controls-right/maximize"); n == nil || n.Label != wantMax {
				t.Fatalf("maximize = %+v, want %q", n, wantMax)
			}
			if n := h.Find(windowControlsScope + "/window-controls-right/close"); n == nil || n.Label != s.WindowClose {
				t.Fatalf("close = %+v, want %q", n, s.WindowClose)
			}
		}

		checkControls(DefaultStrings(), false)
		h.Run(func(a *App) { a.SetStrings(custom) })
		checkControls(custom, false)

		h.do(func() {
			tb.maximized = true
			(*platformHandler)(h.w).TitleBarChanged()
		})
		checkControls(custom, true)
		h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
		checkControls(DefaultStrings(), true)
		noErrors(t, h)
	})

	t.Run("web_dialog", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(400).
				Child(WebView("wv").Width(360).Height(240).URL("https://example.com"))
		})
		h := openDialogHost(t, v)

		checkDialog := func(s Strings, origin string, mainFrame bool) {
			t.Helper()
			host := ""
			if strings.HasPrefix(origin, "https://") {
				host = strings.TrimPrefix(origin, "https://")
			}
			card := h.Find(dialogHost + "/dialog")
			if card == nil || card.Label != s.WebDialogTitle(host, mainFrame) {
				t.Fatalf("dialog card = %+v, want Label %q", card, s.WebDialogTitle(host, mainFrame))
			}
			if ok := h.Find(dialogHost + "/dialog/ok"); ok == nil || ok.Label != s.OK {
				t.Fatalf("dialog OK = %+v, want %q", ok, s.OK)
			}
			if cancel := h.Find(dialogHost + "/dialog/cancel"); cancel == nil || cancel.Label != s.Cancel {
				t.Fatalf("dialog Cancel = %+v, want %q", cancel, s.Cancel)
			}
		}

		custom := testCustomStrings()
		cases := []struct {
			origin    string
			mainFrame bool
		}{
			{"https://example.com", true},
			{"https://sub.example.com", false},
			{"null", true},
			{"null", false},
		}
		for i, tc := range cases {
			ev := webDialogEvent(platform.WebViewDialogConfirm, uint64(i+1))
			ev.Origin, ev.MainFrame = tc.origin, tc.mainFrame
			h.Run(func(a *App) { a.SetStrings(DefaultStrings()) })
			h.emitHostEvent(dialogHost, ev)
			checkDialog(DefaultStrings(), tc.origin, tc.mainFrame)
			h.Run(func(a *App) { a.SetStrings(custom) })
			checkDialog(custom, tc.origin, tc.mainFrame)
			h.Press("escape")
		}
		noErrors(t, h)
	})

	t.Run("webview_placeholders", func(t *testing.T) {
		occlude := false
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Size(320).
				Child(WebView("wv").Width(240).Height(120).URL("https://example.com"))
			if occlude {
				root.Child(Div().ID("modal").Modal().Size(80))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		shortStr := Strings{
			WebViewSnapshot:    "SS",
			WebViewUnsupported: "UU",
			WebViewStopped:     "PP",
			WebViewUnavailable: "XX",
		}
		longStr := Strings{
			WebViewSnapshot:    strings.Repeat("S", 24),
			WebViewUnsupported: strings.Repeat("U", 24),
			WebViewStopped:     strings.Repeat("P", 24),
			WebViewUnavailable: strings.Repeat("X", 24),
		}
		glyphCount := func() int {
			var n int
			h.do(func() { n = len(h.w.presented.scene.Glyphs) })
			return n
		}

		// 1. WebViewSnapshot: occluded modal forces HostSnapshot without native snapshot image.
		occlude = true
		h.nextFrame()
		h.Run(func(a *App) { a.SetStrings(shortStr) })
		gShort := glyphCount()
		h.Run(func(a *App) { a.SetStrings(longStr) })
		gLong := glyphCount()
		if gShort == 0 || gLong <= gShort+10 {
			t.Fatalf("WebViewSnapshot glyphs short=%d long=%d, want significant increase", gShort, gLong)
		}

		// 2. WebViewUnavailable: loadErr != nil in HostLive.
		occlude = false
		h.nextFrame()
		h.emitHostEvent(dialogHost, platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: errors.New("failed")})
		h.Run(func(a *App) { a.SetStrings(shortStr) })
		gShort = glyphCount()
		h.Run(func(a *App) { a.SetStrings(longStr) })
		gLong = glyphCount()
		if gShort == 0 || gLong <= gShort+10 {
			t.Fatalf("WebViewUnavailable glyphs short=%d long=%d, want significant increase", gShort, gLong)
		}

		// 3. WebViewStopped: wv.stopped == true.
		h.do(func() {
			if n := h.w.presented.byID.get(dialogHost); n != nil && n.wv != nil {
				n.wv.stopped = true
			}
			h.w.invalidate(v)
		})
		h.Settle()
		h.Run(func(a *App) { a.SetStrings(shortStr) })
		gShort = glyphCount()
		h.Run(func(a *App) { a.SetStrings(longStr) })
		gLong = glyphCount()
		if gShort == 0 || gLong <= gShort+10 {
			t.Fatalf("WebViewStopped glyphs short=%d long=%d, want significant increase", gShort, gLong)
		}

		// 4. WebViewUnsupported: hostUnsupported == true.
		h.do(func() {
			h.w.hostUnsupported = true
			h.w.lastHosts = nil
			h.w.invalidate(v)
		})
		h.Settle()
		h.Run(func(a *App) { a.SetStrings(shortStr) })
		gShort = glyphCount()
		h.Run(func(a *App) { a.SetStrings(longStr) })
		gLong = glyphCount()
		if gShort == 0 || gLong <= gShort+10 {
			t.Fatalf("WebViewUnsupported glyphs short=%d long=%d, want significant increase", gShort, gLong)
		}
		noErrors(t, h)
	})
}

func TestSetStringsFallsBackToEnglish(t *testing.T) {
	def := DefaultStrings()
	partial := Strings{
		ClearSearch:     "X",
		ModifierControl: "Ctrl-Custom",
		KeyNames: map[KeyName]string{
			KeyEnter:  "Return-Custom",
			KeyEscape: "", // empty value must fall back to DefaultStrings
		},
	}

	resolved := resolveStrings(Strings{})
	if resolved.Undo != def.Undo || resolved.Redo != def.Redo || resolved.Cut != def.Cut ||
		resolved.Copy != def.Copy || resolved.Paste != def.Paste || resolved.SelectAll != def.SelectAll ||
		resolved.ModifierControl != def.ModifierControl || resolved.ModifierAlt != def.ModifierAlt ||
		resolved.ModifierShift != def.ModifierShift || resolved.ModifierSuper != def.ModifierSuper ||
		resolved.ClearSearch != def.ClearSearch || resolved.Close != def.Close || resolved.SearchPlaceholder != def.SearchPlaceholder ||
		resolved.NoMatches != def.NoMatches || resolved.Suggestions != def.Suggestions ||
		resolved.Completions != def.Completions || resolved.DismissToast != def.DismissToast ||
		resolved.MoreOptions != def.MoreOptions || resolved.ChooseDate != def.ChooseDate ||
		resolved.EmptyDate != def.EmptyDate || resolved.Calendar != def.Calendar ||
		resolved.CalendarYears != def.CalendarYears || resolved.CalendarUnavailable != def.CalendarUnavailable ||
		resolved.Clear != def.Clear || resolved.ColorPicker != def.ColorPicker ||
		resolved.ChooseColor != def.ChooseColor || resolved.ClearColor != def.ClearColor ||
		resolved.ColorNone != def.ColorNone || resolved.ColorArea != def.ColorArea ||
		resolved.ColorRestorePrevious != def.ColorRestorePrevious || resolved.ColorHex != def.ColorHex ||
		resolved.ColorSwatches != def.ColorSwatches || resolved.ColorRed != def.ColorRed ||
		resolved.ColorGreen != def.ColorGreen || resolved.ColorBlue != def.ColorBlue ||
		resolved.ColorHue != def.ColorHue || resolved.ColorSaturation != def.ColorSaturation ||
		resolved.ColorLightness != def.ColorLightness || resolved.ColorBrightness != def.ColorBrightness ||
		resolved.ColorAlpha != def.ColorAlpha ||
		resolved.WindowMinimize != def.WindowMinimize || resolved.WindowMaximize != def.WindowMaximize ||
		resolved.WindowRestore != def.WindowRestore || resolved.WindowClose != def.WindowClose ||
		resolved.OK != def.OK || resolved.Cancel != def.Cancel ||
		resolved.WebViewSnapshot != def.WebViewSnapshot || resolved.WebViewUnsupported != def.WebViewUnsupported ||
		resolved.WebViewStopped != def.WebViewStopped || resolved.WebViewUnavailable != def.WebViewUnavailable ||
		resolved.MenuServices != def.MenuServices || resolved.MenuHideOthers != def.MenuHideOthers ||
		resolved.MenuShowAll != def.MenuShowAll || resolved.MenuEdit != def.MenuEdit ||
		resolved.MenuWindow != def.MenuWindow || resolved.MenuMinimize != def.MenuMinimize ||
		resolved.MenuZoom != def.MenuZoom || resolved.MenuCloseWindow != def.MenuCloseWindow ||
		resolved.MenuBringAllToFront != def.MenuBringAllToFront || resolved.MenuEnterFullScreen != def.MenuEnterFullScreen ||
		resolved.DateRangePlaceholder != def.DateRangePlaceholder {
		t.Fatalf("empty Strings did not fall back to DefaultStrings: %+v", resolved)
	}
	if resolved.CloseTab("A") != "Close A" || resolved.ResizeColumn("B") != "Resize B" ||
		resolved.ColorFormat("RGB") != "Color format: RGB" ||
		resolved.ColorSaturationBrightness(67, 60, "#336699") != "Saturation 67%, Brightness 60%, #336699" ||
		resolved.Degrees(210) != "210°" ||
		resolved.ResizePane("C") != "Resize C" || resolved.RangeSliderStart("") != "Start" ||
		resolved.RangeSliderStart("Price") != "Price start" || resolved.RangeSliderEnd("") != "End" ||
		resolved.RangeSliderEnd("Price") != "Price end" ||
		resolved.WebDialogTitle("example.com", true) != "example.com says" ||
		resolved.WebDialogTitle("example.com", false) != "An embedded page at example.com says" ||
		resolved.WebDialogTitle("", true) != "This page says" ||
		resolved.WebDialogTitle("", false) != "An embedded page on this page says" ||
		resolved.MenuAbout("App") != "About App" || resolved.MenuAbout("") != "About" ||
		resolved.MenuHide("App") != "Hide App" || resolved.MenuHide("") != "Hide" ||
		resolved.MenuQuit("App") != "Quit App" || resolved.MenuQuit("") != "Quit" {
		t.Fatalf("empty Strings function fields did not fall back to DefaultStrings")
	}

	app := newApp(nil, nil)
	app.SetStrings(partial)
	got := app.Strings()
	if got.ClearSearch != "X" || got.ModifierControl != "Ctrl-Custom" {
		t.Fatalf("partial custom fields overwritten: %+v", got)
	}
	if got.OK != "OK" || got.Calendar != "Calendar" || got.CloseTab("Doc") != "Close Doc" {
		t.Fatalf("partial Strings did not fill defaults: %+v", got)
	}
	if got.KeyNames[KeyEnter] != "Return-Custom" {
		t.Fatalf("KeyEnter = %q, want Return-Custom", got.KeyNames[KeyEnter])
	}
	if got.KeyNames[KeyEscape] != def.KeyNames[KeyEscape] {
		t.Fatalf("empty KeyEscape override = %q, want %q", got.KeyNames[KeyEscape], def.KeyNames[KeyEscape])
	}
	if got.KeyNames[KeySpace] != def.KeyNames[KeySpace] {
		t.Fatalf("missing KeySpace = %q, want %q", got.KeyNames[KeySpace], def.KeyNames[KeySpace])
	}
}

func TestKeystrokeLabelUsesStrings(t *testing.T) {
	kCtrlShiftEnter, err := parseKeystroke("ctrl-shift-enter")
	if err != nil {
		t.Fatal(err)
	}
	kSuperAltSpace, err := parseKeystroke("super-alt-space")
	if err != nil {
		t.Fatal(err)
	}
	kEsc, err := parseKeystroke("escape")
	if err != nil {
		t.Fatal(err)
	}

	custom := testCustomStrings()
	if got := formatKeystrokeLabel(kCtrlShiftEnter, &custom, false); got != "Strg+Umschalt+Eingabe" {
		t.Fatalf("non-macOS custom KeystrokeLabel = %q, want Strg+Umschalt+Eingabe", got)
	}
	if got := formatKeystrokeLabel(kSuperAltSpace, &custom, false); got != "Wahl+Befehl+Leerzeichen" {
		t.Fatalf("non-macOS custom Super+Alt+Space = %q, want Wahl+Befehl+Leerzeichen", got)
	}
	if got := formatKeystrokeLabel(kCtrlShiftEnter, &custom, true); got != "⌃⇧↩" {
		t.Fatalf("macOS KeystrokeLabel = %q, want ⌃⇧↩", got)
	}
	if got := formatKeystrokeLabel(kSuperAltSpace, &custom, true); got != "⌥⌘Space" {
		t.Fatalf("macOS Super+Alt+Space = %q, want ⌥⌘Space", got)
	}

	partial := resolveStrings(Strings{
		ModifierControl: "Ktrl",
		KeyNames:        map[KeyName]string{KeyEnter: "Intro", KeyEscape: ""},
	})
	if got := formatKeystrokeLabel(kCtrlShiftEnter, &partial, false); got != "Ktrl+Shift+Intro" {
		t.Fatalf("partial non-macOS label = %q, want Ktrl+Shift+Intro", got)
	}
	if got := formatKeystrokeLabel(kEsc, &partial, false); got != "Esc" {
		t.Fatalf("empty KeyEscape fallback = %q, want Esc", got)
	}

	// Verify App.KeystrokeLabel, App.SetMenus, and App.NewTray follow SetStrings.
	v := newView(func(cx *Cx) Element { return Div().SizeFull() })
	h := NewHeadless(v, HeadlessOptions{})
	defer h.Close()
	app := h.App()

	if runtime.GOOS == "darwin" {
		if got := app.KeystrokeLabel(kCtrlShiftEnter); got != "⌃⇧↩" {
			t.Fatalf("darwin App.KeystrokeLabel = %q, want ⌃⇧↩", got)
		}
	} else {
		if got := app.KeystrokeLabel(kCtrlShiftEnter); got != "Ctrl+Shift+Enter" {
			t.Fatalf("default App.KeystrokeLabel = %q, want Ctrl+Shift+Enter", got)
		}
		app.SetStrings(custom)
		if got := app.KeystrokeLabel(kCtrlShiftEnter); got != "Strg+Umschalt+Eingabe" {
			t.Fatalf("updated App.KeystrokeLabel = %q, want Strg+Umschalt+Eingabe", got)
		}
	}

	act := NewAction("strings.test.cmd", 0)
	tr, err := h.App().NewTray(TrayOptions{
		Icon: trayIcon(),
		Menu: []MenuItem{{Title: "Go", Keys: "ctrl-shift-enter", Action: act}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Run(func(a *App) { a.SetStrings(custom) })
	wantTrayLabel := h.App().KeystrokeLabel(kCtrlShiftEnter)
	if len(tr.platMenu) != 1 || tr.platMenu[0].KeyLabel != wantTrayLabel {
		t.Fatalf("tray platMenu after SetStrings = %+v, want KeyLabel %q", tr.platMenu, wantTrayLabel)
	}

	// Native menu preparation also uses App.KeystrokeLabel and updates on SetStrings.
	plat := &menuTestPlatform{}
	platApp := newApp(plat, nil)
	if err := platApp.SetMenus(Menu{
		Title: "File",
		Items: []MenuItem{{Title: "Go", Keys: "ctrl-shift-enter", Action: act}},
	}); err != nil {
		t.Fatal(err)
	}
	if got := plat.menus[0].Items[0].KeyLabel; got != platApp.KeystrokeLabel(kCtrlShiftEnter) {
		t.Fatalf("SetMenus KeyLabel = %q, want %q", got, platApp.KeystrokeLabel(kCtrlShiftEnter))
	}
	platApp.SetStrings(custom)
	if len(plat.menus) == 0 || plat.menus[0].Items[0].KeyLabel != platApp.KeystrokeLabel(kCtrlShiftEnter) {
		t.Fatalf("SetMenus KeyLabel after SetStrings = %+v", plat.menus)
	}

	// SetStrings must still update tray shortcut labels and native menus when a window holds
	// a shadowed conflicting definition for the same action name (A -> A unchanged source),
	// keep old/new descriptors synced in App registry, and revoke replaced descriptors.
	var appErrs []error
	conflictAct := NewAction("strings.tray.shared", Interact)
	winConflict := NewAction("strings.tray.shared", Mutate)
	reboundAct := NewAction("strings.tray.rebound", Read)
	winConflictCalls, reboundCalls := 0, 0
	showTrayWinConflict := false
	h2 := NewHeadless(newView(func(*Cx) Element {
		d := Div().ID("r")
		if showTrayWinConflict {
			d.On(winConflict.Handle(func(*Cx) error { winConflictCalls++; return nil })).
				Child(Button("b", "B").Action(winConflict))
		}
		return d
	}), HeadlessOptions{})
	defer h2.Close()
	var tr2 *Tray
	var terr error
	h2.Run(func(a *App) {
		a.OnError(func(err error) { appErrs = append(appErrs, err) })
		a.On(reboundAct.Handle(func(*Cx) error { reboundCalls++; return nil }))
		tr2, terr = a.NewTray(TrayOptions{
			Icon: trayIcon(),
			Menu: []MenuItem{{Title: "Go", Keys: "ctrl-shift-enter", Action: conflictAct}},
		})
	})
	if terr != nil {
		t.Fatal(terr)
	}
	h2.Run(func(a *App) {
		showTrayWinConflict = true
		a.invalidateRoots()
	})
	h2.Settle()
	appErrs = nil
	var gotActive, gotTray *actionMeta
	var gotCall ActionCall
	h2.Run(func(a *App) {
		a.SetStrings(custom)
		gotActive = a.lookupAction("strings.tray.shared")
		gotTray = tr2.actions["strings.tray.shared"]
		gotCall = tr2.calls[tr2.platMenu[0].ID]
	})
	if len(appErrs) != 0 {
		t.Fatalf("SetStrings with shadowed window conflict emitted unexpected errors: %v", appErrs)
	}
	wantLabel := h2.App().KeystrokeLabel(kCtrlShiftEnter)
	if len(tr2.platMenu) != 1 || tr2.platMenu[0].KeyLabel != wantLabel {
		t.Fatalf("tray KeyLabel after SetStrings under window conflict = %+v, want %q", tr2.platMenu, wantLabel)
	}
	if gotActive != conflictAct.actionMeta() || gotTray != conflictAct.actionMeta() || actionMetaOfCall(gotCall) != conflictAct.actionMeta() {
		t.Fatalf("SetStrings lost active tray descriptor: active=%v tray=%v call=%v", gotActive, gotTray, gotCall)
	}
	// Replace the tray menu descriptor and refresh Strings: old descriptor is revoked and new one activates.
	var setMenuErr error
	var keptOld bool
	var promotedWin, activeRebound, trayRebound *actionMeta
	h2.Run(func(a *App) {
		setMenuErr = tr2.SetMenu([]MenuItem{{Title: "Rebound", Keys: "ctrl-shift-enter", Action: reboundAct}})
		a.SetStrings(Strings{ModifierControl: "CtrlAlt", KeyNames: map[KeyName]string{KeyEnter: "Ret"}})
		_, keptOld = tr2.actions["strings.tray.shared"]
		promotedWin = a.lookupAction("strings.tray.shared")
		activeRebound = a.lookupAction("strings.tray.rebound")
		trayRebound = tr2.actions["strings.tray.rebound"]
		(*trayEvents)(tr2).MenuSelected(tr2.platMenu[0].ID)
	})
	if setMenuErr != nil {
		t.Fatalf("tr2.SetMenu: %v", setMenuErr)
	}
	if keptOld || promotedWin != winConflict.actionMeta() {
		t.Fatalf("after SetMenu+SetStrings old revocation=%v promoted=%v, want false and %v", keptOld, promotedWin, winConflict.actionMeta())
	}
	if activeRebound != reboundAct.actionMeta() || trayRebound != reboundAct.actionMeta() {
		t.Fatalf("after SetMenu+SetStrings rebound active=%v tray=%v", activeRebound, trayRebound)
	}
	h2.Click("r/b")
	wantReboundLabel := h2.App().KeystrokeLabel(kCtrlShiftEnter)
	if len(tr2.platMenu) != 1 || tr2.platMenu[0].KeyLabel != wantReboundLabel || reboundCalls != 1 || winConflictCalls != 1 {
		t.Fatalf("after SetMenu+SetStrings tray=%+v wantLabel=%q reboundCalls=%d winConflictCalls=%d", tr2.platMenu, wantReboundLabel, reboundCalls, winConflictCalls)
	}
	// Verify SetStrings itself syncs tray action changes: revoke old tray-only descriptor and activate new descriptor.
	trayOnlyOld := NewAction("strings.tray.only.old", Interact)
	refreshedAct := NewAction("strings.tray.refreshed", Mutate)
	refreshedCalls := 0
	var oldBefore, oldStale, newLive *actionMeta
	var oldKept bool
	var setMenuOnlyErr error
	h2.Run(func(a *App) {
		setMenuOnlyErr = tr2.SetMenu([]MenuItem{{Title: "OldOnly", Keys: "ctrl-shift-enter", Action: trayOnlyOld}})
		oldBefore = a.lookupAction("strings.tray.only.old")
		a.On(refreshedAct.Handle(func(*Cx) error { refreshedCalls++; return nil }))
		tr2.opts.Menu[0].Action = refreshedAct
		a.SetStrings(custom)
		oldStale = a.lookupAction("strings.tray.only.old")
		_, oldKept = tr2.actions["strings.tray.only.old"]
		newLive = a.lookupAction("strings.tray.refreshed")
		(*trayEvents)(tr2).MenuSelected(tr2.platMenu[0].ID)
	})
	if setMenuOnlyErr != nil || oldBefore != trayOnlyOld.actionMeta() {
		t.Fatalf("setup trayOnlyOld: err=%v oldBefore=%v", setMenuOnlyErr, oldBefore)
	}
	if oldStale != nil || oldKept || newLive != refreshedAct.actionMeta() || tr2.actions["strings.tray.refreshed"] != refreshedAct.actionMeta() || refreshedCalls != 1 || reboundCalls != 1 {
		t.Fatalf("SetStrings tray sync mismatch: oldStale=%v oldKept=%v newLive=%v tray=%+v refreshedCalls=%d reboundCalls=%d", oldStale, oldKept, newLive, tr2.actions, refreshedCalls, reboundCalls)
	}

	// SetStrings must also update localized Role menu titles (e.g. MenuAbout) without clearing A->A actions.
	menuAct := NewAction("strings.menu.about", Read)
	menuWinConflict := NewAction("strings.menu.about", Mutate)
	plat2 := &menuTestPlatform{Platform: &modalTestPlatform{}}
	app2 := newApp(plat2, nil)
	app2.gpu = &fakeGPUBackend{}
	var app2Errs []error
	app2.OnError(func(err error) { app2Errs = append(app2Errs, err) })
	if err := app2.SetMenus(Menu{Title: "Help", Role: MenuRoleHelp, Items: []MenuItem{{Role: MenuItemRoleAbout, Action: menuAct}}}); err != nil {
		t.Fatal(err)
	}
	w2 := app2.OpenWindow(WindowOptions{Title: "MenuStrings", Hidden: true}, newView(func(*Cx) Element {
		return Div().ID("r").Child(Div().ID("b").Size(20).Action(menuWinConflict))
	}))
	w2.rt.produceFrame(true)
	if len(app2Errs) != 1 || !strings.Contains(app2Errs[0].Error(), "conflicting definitions") {
		t.Fatalf("expected single conflict error before SetStrings, got %v", app2Errs)
	}
	app2Errs = nil
	customAbout := custom
	customAbout.MenuAbout = func(app string) string { return "关于 " + app }
	app2.SetStrings(customAbout)
	if len(app2Errs) != 0 {
		t.Fatalf("SetStrings emitted unexpected errors: %v", app2Errs)
	}
	if app2.menus[0].Items[0].Action == nil || app2.menus[0].Items[0].Disabled || app2.lookupAction("strings.menu.about") != menuAct.actionMeta() {
		t.Fatalf("SetStrings cleared/disabled menu action under window conflict: %+v active=%v", app2.menus[0].Items[0], app2.lookupAction("strings.menu.about"))
	}
	var gotAboutTitle string
	for _, m := range plat2.menus {
		for _, it := range m.Items {
			if it.Role == platform.MenuItemRoleAbout {
				gotAboutTitle = it.Title
			}
		}
	}
	if !strings.HasPrefix(gotAboutTitle, "关于 ") {
		t.Fatalf("localized MenuItemRoleAbout title after SetStrings = %q, want prefix '关于 '", gotAboutTitle)
	}
	app2.shutdown()
}

// TestBuiltinStringsGuard scans all non-test files in ui/ (excluding
// strings.go) to ensure user-visible control text, placeholders, accessibility
// labels/descriptions/valueText, and menu item titles do not hardcode English
// strings instead of reading from App.Strings.
func TestBuiltinStringsGuard(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") && name != "strings.go" {
			files = append(files, name)
		}
	}
	sort.Strings(files)

	// Method/function parameter index carrying user-visible or semantic text.
	textArgCalls := map[string]int{
		"Label":        0,
		"Description":  0,
		"ValueText":    0,
		"Placeholder":  0,
		"Title":        0,
		"Message":      0,
		"Tooltip":      0,
		"Text":         0,
		"Button":       1,
		"ButtonAction": 0, // InfoBarElement.ButtonAction(text string, call ActionCall)
		"Checkbox":     1,
		"Switch":       1,
		"Tab":          1,
		"Layout":       0,
		"LayoutRuns":   0,
	}
	textFields := map[string]bool{
		"Title":       true,
		"placeholder": true,
		"valueText":   true,
		"description": true,
		"label":       true,
	}

	containsLetter := func(s string) bool {
		for _, r := range s {
			if unicode.IsLetter(r) {
				return true
			}
		}
		return false
	}

	stringLiterals := func(expr ast.Expr) []string {
		var out []string
		ast.Inspect(expr, func(n ast.Node) bool {
			// Trace/verification keys in verifyValue/verifyPureValue are debug labels, not UI text.
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && (id.Name == "verifyValue" || id.Name == "verifyPureValue") {
					return false
				}
			}
			if bl, ok := n.(*ast.BasicLit); ok && bl.Kind == token.STRING {
				if s, err := strconv.Unquote(bl.Value); err == nil && containsLetter(s) {
					out = append(out, s)
				}
			}
			return true
		})
		return out
	}

	fset := token.NewFileSet()
	var violations []string
	for _, name := range files {
		src, err := os.ReadFile(filepath.Clean(name))
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				var fnName string
				switch fun := node.Fun.(type) {
				case *ast.Ident:
					fnName = fun.Name
				case *ast.SelectorExpr:
					fnName = fun.Sel.Name
				}
				idx, ok := textArgCalls[fnName]
				if !ok || idx >= len(node.Args) {
					return true
				}
				// WebView/Canvas or internal helper methods may also be named Label/Text/Title in unrelated contexts?
				// Record every literal inside that argument so new hardcodes are caught immediately.
				if lits := stringLiterals(node.Args[idx]); len(lits) > 0 {
					pos := fset.Position(node.Args[idx].Pos())
					violations = append(violations, name+":"+strconv.Itoa(pos.Line)+": "+fnName+"("+strings.Join(lits, ", ")+")")
				}
			case *ast.KeyValueExpr:
				if id, ok := node.Key.(*ast.Ident); ok && textFields[id.Name] {
					if lits := stringLiterals(node.Value); len(lits) > 0 {
						pos := fset.Position(node.Value.Pos())
						violations = append(violations, name+":"+strconv.Itoa(pos.Line)+": field "+id.Name+": "+strings.Join(lits, ", "))
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range node.Lhs {
					if i >= len(node.Rhs) {
						continue
					}
					if sel, ok := lhs.(*ast.SelectorExpr); ok && textFields[sel.Sel.Name] {
						if lits := stringLiterals(node.Rhs[i]); len(lits) > 0 {
							pos := fset.Position(node.Rhs[i].Pos())
							violations = append(violations, name+":"+strconv.Itoa(pos.Line)+": assign ."+sel.Sel.Name+": "+strings.Join(lits, ", "))
						}
					}
				}
			}
			return true
		})
	}
	if len(violations) > 0 {
		t.Fatalf("hardcoded UI strings found (must read from App.Strings):\n%s", strings.Join(violations, "\n"))
	}
}
