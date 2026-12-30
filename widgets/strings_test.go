package widgets_test

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

type buildCountComp struct {
	builds *int
}

func (c *buildCountComp) Build(cx *core.Cx) core.Element {
	if !core.IsVerifyReadOnly(cx) {
		*c.builds++
	}
	return core.Column(
		widgets.Button("").ID("str-btn").Content(core.Text("Go")).Loading(true).Element(),
		widgets.BadgeCount(120).ID("str-badge").Max(99).Element(),
	)
}

func TestWidgetsStringsScopeDefaultAndCustomStableOracle(t *testing.T) {
	t.Parallel()

	def := widgets.DefaultStrings()
	if def.Loading != "Loading" || def.CountOverflow != nil {
		t.Fatalf("DefaultStrings() = %+v, want Loading=%q CountOverflow=nil", def, "Loading")
	}

	// Zero StringSet{}, empty NewStrings(Strings{}), and NewStrings(DefaultStrings())
	// must all normalize identically with zero unnecessary rebuilds and zero Oracle mismatch,
	// while real Button/BadgeCount consumers react immediately when StringSet changes.
	mode := core.NewState(0)
	tick := core.NewState(0)
	childBuilds := 0

	stableCustom1 := widgets.NewStrings(widgets.Strings{
		Loading:       "Please wait",
		CountOverflow: func(limit int) string { return fmt.Sprintf(">%d", limit) },
	})
	stableCustom2 := widgets.NewStrings(widgets.Strings{
		Loading:       "Still waiting",
		CountOverflow: func(limit int) string { return fmt.Sprintf("%d++", limit) },
	})

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			var set widgets.StringSet
			switch mode.Get(cx) {
			case 0:
				set = widgets.StringSet{}
			case 1:
				set = widgets.NewStrings(widgets.DefaultStrings())
			case 2:
				set = widgets.NewStrings(widgets.Strings{})
			case 3:
				set = widgets.StringSet{}
			case 4:
				set = widgets.NewStrings(widgets.Strings{Loading: "Working"})
			case 5:
				set = widgets.NewStrings(widgets.Strings{Loading: "Saving"})
			case 6:
				set = stableCustom1
			case 7:
				set = stableCustom2
			}
			return core.Column(
				widgets.WithStrings(set, core.Mount(func(*core.InitContext) *buildCountComp {
					return &buildCountComp{builds: &childBuilds}
				})),
				widgets.WithStrings(set, nil),
			)
		}),
		dev.WithSize(200, 140),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	assertConsumerStrings := func(stage, wantBtn, wantBadge string) {
		t.Helper()
		st := h.SemanticTree()
		btnSem, ok := st.Find("str-btn")
		if !ok || btnSem.Label() != wantBtn {
			t.Fatalf("%s str-btn label = %q (ok=%v), want %q", stage, btnSem.Label(), ok, wantBtn)
		}
		badgeSem, ok := st.Find("str-badge")
		if !ok || badgeSem.Label() != wantBadge {
			t.Fatalf("%s str-badge label = %q (ok=%v), want %q", stage, badgeSem.Label(), ok, wantBadge)
		}
	}

	if childBuilds != 1 {
		t.Fatalf("initial childBuilds = %d, want 1", childBuilds)
	}
	assertConsumerStrings("mode 0", "Loading", "99+")
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}

	// Step through equivalent defaults and per-frame reconstructed value-equal sets:
	// child must stay at 0 extra rebuilds and Oracle must stay green.
	for _, m := range []int{1, 2, 3} {
		mode.Set(m)
		h.Frame()
		assertConsumerStrings(fmt.Sprintf("mode %d", m), "Loading", "99+")
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("mode %d VerifyIncremental: %v", m, err)
		}
	}
	// Re-trigger root rebuild with NewStrings(DefaultStrings()) every frame.
	mode.Set(1)
	h.Frame()
	tick.Set(1)
	h.Frame()
	if childBuilds != 1 {
		t.Fatalf("default StringSet transitions rebuilt child: got %d, want 1", childBuilds)
	}

	// Non-default string-only sets reconstructed each frame compare equal by value and update consumers.
	mode.Set(4)
	h.Frame()
	assertConsumerStrings("mode 4", "Working", "99+")
	tick.Set(2)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 4 VerifyIncremental: %v", err)
	}
	mode.Set(5)
	h.Frame()
	assertConsumerStrings("mode 5", "Saving", "99+")
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 5 VerifyIncremental: %v", err)
	}

	// Cached custom CountOverflow handle updates consumers and stays stable across frames.
	mode.Set(6)
	h.Frame()
	assertConsumerStrings("mode 6", "Please wait", ">99")
	tick.Set(3)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 6 stable custom VerifyIncremental: %v", err)
	}

	// Switching to a second cached custom handle exercises customFuncs != 0 inequality path.
	mode.Set(7)
	h.Frame()
	assertConsumerStrings("mode 7", "Still waiting", "99++")
	tick.Set(4)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 7 custom VerifyIncremental: %v", err)
	}

	// Direct consumer rebuild-stability proof: with Oracle disabled so CountOverflow is invoked
	// strictly by real consumer frames, reusing a cached StringSet yields +0 consumer invocations
	// across root ticks, whereas reconstructing a fresh closure each frame triggers consumer updates.
	cachedCalls := 0
	cachedSet := widgets.NewStrings(widgets.Strings{
		CountOverflow: func(limit int) string {
			cachedCalls++
			return fmt.Sprintf(">%d", limit)
		},
	})
	freshCalls := 0
	useFresh := core.NewState(false)
	tick2 := core.NewState(0)
	hStable := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick2.Get(cx)
			set := cachedSet
			if useFresh.Get(cx) {
				set = widgets.NewStrings(widgets.Strings{
					CountOverflow: func(limit int) string {
						freshCalls++
						return fmt.Sprintf("fresh>%d", limit)
					},
				})
			}
			return widgets.WithStrings(set, core.Mount(func(*core.InitContext) *buildCountComp {
				return &buildCountComp{builds: new(int)}
			}))
		}),
		dev.WithSize(200, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(false),
	)
	defer hStable.Close()

	if cachedCalls != 1 {
		t.Fatalf("initial cached CountOverflow calls = %d, want 1", cachedCalls)
	}
	tick2.Set(1)
	hStable.Frame()
	tick2.Set(2)
	hStable.Frame()
	if cachedCalls != 1 {
		t.Fatalf("reusing cached StringSet rebuilt BadgeCount consumer: calls=%d, want 1", cachedCalls)
	}
	useFresh.Set(true)
	hStable.Frame()
	tick2.Set(3)
	hStable.Frame()
	if freshCalls != 2 {
		t.Fatalf("fresh per-frame CountOverflow calls = %d, want 2 (inequality path control)", freshCalls)
	}

	// Verify sentinel errors remain distinct non-nil errors.
	if widgets.ErrRadioOutsideGroup == nil || widgets.ErrRadioTypeMismatch == nil || widgets.ErrRadioUncomparableValue == nil {
		t.Fatal("sentinel errors must be non-nil")
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected headless errors: %v", h.Errors())
	}
}

func TestDefaultStringsValuesAndBoundaries(t *testing.T) {
	t.Parallel()

	def := widgets.DefaultStrings()

	stringChecks := []struct {
		name string
		got  string
		want string
	}{
		{"Loading", def.Loading, "Loading"},
		{"Undo", def.Undo, "Undo"},
		{"Redo", def.Redo, "Redo"},
		{"Cut", def.Cut, "Cut"},
		{"Copy", def.Copy, "Copy"},
		{"Paste", def.Paste, "Paste"},
		{"SelectAll", def.SelectAll, "Select All"},
		{"ClearSearch", def.ClearSearch, "Clear search"},
		{"DismissToast", def.DismissToast, "Dismiss"},
		{"Clear", def.Clear, "Clear"},
		{"Suggestions", def.Suggestions, "Suggestions"},
		{"Close", def.Close, "Close"},
		{"Done", def.Done, "Done"},
		{"OK", def.OK, "OK"},
		{"Cancel", def.Cancel, "Cancel"},
		{"MoreOptions", def.MoreOptions, "More options"},
		{"AllTabs", def.AllTabs, "All tabs"},
		{"MoreTabs", def.MoreTabs, "More tabs"},
		{"ColorPicker", def.ColorPicker, "Color picker"},
		{"ChooseColor", def.ChooseColor, "Choose color"},
		{"ClearColor", def.ClearColor, "Clear color"},
		{"ColorNone", def.ColorNone, "None"},
		{"ColorArea", def.ColorArea, "Color saturation and brightness"},
		{"ColorRestorePrevious", def.ColorRestorePrevious, "Restore previous color"},
		{"ColorHex", def.ColorHex, "Hex color"},
		{"ColorSwatches", def.ColorSwatches, "Color swatches"},
		{"ColorRed", def.ColorRed, "Red"},
		{"ColorGreen", def.ColorGreen, "Green"},
		{"ColorBlue", def.ColorBlue, "Blue"},
		{"ColorHue", def.ColorHue, "Hue"},
		{"ColorSaturation", def.ColorSaturation, "Saturation"},
		{"ColorLightness", def.ColorLightness, "Lightness"},
		{"ColorBrightness", def.ColorBrightness, "Brightness"},
		{"ColorAlpha", def.ColorAlpha, "Alpha"},
		{"SearchPlaceholder", def.SearchPlaceholder, "Search"},
		{"NoMatches", def.NoMatches, "No matches"},
		{"PinToStart", def.PinToStart, "Pin to Start"},
		{"PinToEnd", def.PinToEnd, "Pin to End"},
		{"Unpin", def.Unpin, "Unpin"},
		{"MoveLeft", def.MoveLeft, "Move Left"},
		{"MoveRight", def.MoveRight, "Move Right"},
		{"ResetColumns", def.ResetColumns, "Reset Columns"},
		{"SortAscending", def.SortAscending, "Ascending"},
		{"SortDescending", def.SortDescending, "Descending"},
	}
	for _, tc := range stringChecks {
		if tc.got != tc.want {
			t.Errorf("DefaultStrings().%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}

	if def.CountOverflow != nil {
		t.Fatalf("DefaultStrings().CountOverflow != nil, want nil")
	}

	fnChecks := []struct {
		name string
		got  string
		want string
	}{
		{"RangeSliderStart/empty", def.RangeSliderStart(""), "Start"},
		{"RangeSliderStart/label", def.RangeSliderStart("Price"), "Price start"},
		{"RangeSliderEnd/empty", def.RangeSliderEnd(""), "End"},
		{"RangeSliderEnd/label", def.RangeSliderEnd("Price"), "Price end"},
		{"TooltipShortcut/emptyLabel", def.TooltipShortcut("", "Ctrl+S"), "Ctrl+S"},
		{"TooltipShortcut/emptyShortcut", def.TooltipShortcut("Save", ""), "Save"},
		{"TooltipShortcut/both", def.TooltipShortcut("Save", "Ctrl+S"), "Save (Ctrl+S)"},
		{"CloseTab", def.CloseTab("Home"), "Close Home"},
		{"ResizePane", def.ResizePane("Sidebar"), "Resize Sidebar"},
		{"MovedItemAnnouncement/empty", def.MovedItemAnnouncement("", 2, 5), "Moved to position 2 of 5"},
		{"MovedItemAnnouncement/label", def.MovedItemAnnouncement("Row A", 2, 5), "Moved Row A to position 2 of 5"},
		{"ColorFormat", def.ColorFormat("HEX"), "Color format: HEX"},
		{"ColorSaturationBrightness", def.ColorSaturationBrightness(40, 80, "#AABBCC"), "Saturation 40%, Brightness 80%, #AABBCC"},
		{"Degrees/zero", def.Degrees(0), "0°"},
		{"Degrees/positive", def.Degrees(180), "180°"},
		{"MoreCount", def.MoreCount(3), "+3"},
		{"SelectSummary/zeroRemaining", def.SelectSummary("Alpha", 0), "Alpha"},
		{"SelectSummary/negRemaining", def.SelectSummary("Alpha", -1), "Alpha"},
		{"SelectSummary/emptyPreview", def.SelectSummary("", 3), "+3"},
		{"SelectSummary/both", def.SelectSummary("Alpha", 3), "Alpha (+3)"},
		{"RemoveItem/empty", def.RemoveItem(""), "Remove"},
		{"RemoveItem/label", def.RemoveItem("Tag"), "Remove Tag"},
		{"ResizeColumn", def.ResizeColumn("Name"), "Resize Name"},
		{"SortPriority/zeroPriority", def.SortPriority("Ascending", 0), "Ascending"},
		{"SortPriority/negPriority", def.SortPriority("Ascending", -1), "Ascending"},
		{"SortPriority/emptyDir", def.SortPriority("", 2), "2"},
		{"SortPriority/both", def.SortPriority("Ascending", 2), "Ascending (2)"},
		{"DragItemsCount/zero", def.DragItemsCount(0), "0 items"},
		{"DragItemsCount/one", def.DragItemsCount(1), "1 item"},
		{"DragItemsCount/many", def.DragItemsCount(3), "3 items"},
	}
	for _, tc := range fnChecks {
		if tc.got != tc.want {
			t.Errorf("DefaultStrings().%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestNewStringsFallbackOverridesAndEquality(t *testing.T) {
	t.Parallel()

	stringOverrides := []struct {
		name  string
		apply func(*widgets.Strings, string)
	}{
		{"Loading", func(s *widgets.Strings, v string) { s.Loading = v }},
		{"Undo", func(s *widgets.Strings, v string) { s.Undo = v }},
		{"Redo", func(s *widgets.Strings, v string) { s.Redo = v }},
		{"Cut", func(s *widgets.Strings, v string) { s.Cut = v }},
		{"Copy", func(s *widgets.Strings, v string) { s.Copy = v }},
		{"Paste", func(s *widgets.Strings, v string) { s.Paste = v }},
		{"SelectAll", func(s *widgets.Strings, v string) { s.SelectAll = v }},
		{"ClearSearch", func(s *widgets.Strings, v string) { s.ClearSearch = v }},
		{"DismissToast", func(s *widgets.Strings, v string) { s.DismissToast = v }},
		{"Clear", func(s *widgets.Strings, v string) { s.Clear = v }},
		{"Suggestions", func(s *widgets.Strings, v string) { s.Suggestions = v }},
		{"Close", func(s *widgets.Strings, v string) { s.Close = v }},
		{"Done", func(s *widgets.Strings, v string) { s.Done = v }},
		{"OK", func(s *widgets.Strings, v string) { s.OK = v }},
		{"Cancel", func(s *widgets.Strings, v string) { s.Cancel = v }},
		{"MoreOptions", func(s *widgets.Strings, v string) { s.MoreOptions = v }},
		{"AllTabs", func(s *widgets.Strings, v string) { s.AllTabs = v }},
		{"MoreTabs", func(s *widgets.Strings, v string) { s.MoreTabs = v }},
		{"ColorPicker", func(s *widgets.Strings, v string) { s.ColorPicker = v }},
		{"ChooseColor", func(s *widgets.Strings, v string) { s.ChooseColor = v }},
		{"ClearColor", func(s *widgets.Strings, v string) { s.ClearColor = v }},
		{"ColorNone", func(s *widgets.Strings, v string) { s.ColorNone = v }},
		{"ColorArea", func(s *widgets.Strings, v string) { s.ColorArea = v }},
		{"ColorRestorePrevious", func(s *widgets.Strings, v string) { s.ColorRestorePrevious = v }},
		{"ColorHex", func(s *widgets.Strings, v string) { s.ColorHex = v }},
		{"ColorSwatches", func(s *widgets.Strings, v string) { s.ColorSwatches = v }},
		{"ColorRed", func(s *widgets.Strings, v string) { s.ColorRed = v }},
		{"ColorGreen", func(s *widgets.Strings, v string) { s.ColorGreen = v }},
		{"ColorBlue", func(s *widgets.Strings, v string) { s.ColorBlue = v }},
		{"ColorHue", func(s *widgets.Strings, v string) { s.ColorHue = v }},
		{"ColorSaturation", func(s *widgets.Strings, v string) { s.ColorSaturation = v }},
		{"ColorLightness", func(s *widgets.Strings, v string) { s.ColorLightness = v }},
		{"ColorBrightness", func(s *widgets.Strings, v string) { s.ColorBrightness = v }},
		{"ColorAlpha", func(s *widgets.Strings, v string) { s.ColorAlpha = v }},
		{"SearchPlaceholder", func(s *widgets.Strings, v string) { s.SearchPlaceholder = v }},
		{"NoMatches", func(s *widgets.Strings, v string) { s.NoMatches = v }},
		{"PinToStart", func(s *widgets.Strings, v string) { s.PinToStart = v }},
		{"PinToEnd", func(s *widgets.Strings, v string) { s.PinToEnd = v }},
		{"Unpin", func(s *widgets.Strings, v string) { s.Unpin = v }},
		{"MoveLeft", func(s *widgets.Strings, v string) { s.MoveLeft = v }},
		{"MoveRight", func(s *widgets.Strings, v string) { s.MoveRight = v }},
		{"ResetColumns", func(s *widgets.Strings, v string) { s.ResetColumns = v }},
		{"SortAscending", func(s *widgets.Strings, v string) { s.SortAscending = v }},
		{"SortDescending", func(s *widgets.Strings, v string) { s.SortDescending = v }},
	}

	funcOverrides := []struct {
		name  string
		apply func(*widgets.Strings, string)
	}{
		{"CountOverflow", func(s *widgets.Strings, tag string) {
			s.CountOverflow = func(int) string { return tag }
		}},
		{"RangeSliderStart", func(s *widgets.Strings, tag string) {
			s.RangeSliderStart = func(string) string { return tag }
		}},
		{"RangeSliderEnd", func(s *widgets.Strings, tag string) {
			s.RangeSliderEnd = func(string) string { return tag }
		}},
		{"TooltipShortcut", func(s *widgets.Strings, tag string) {
			s.TooltipShortcut = func(string, string) string { return tag }
		}},
		{"CloseTab", func(s *widgets.Strings, tag string) {
			s.CloseTab = func(string) string { return tag }
		}},
		{"ResizePane", func(s *widgets.Strings, tag string) {
			s.ResizePane = func(string) string { return tag }
		}},
		{"MovedItemAnnouncement", func(s *widgets.Strings, tag string) {
			s.MovedItemAnnouncement = func(string, int, int) string { return tag }
		}},
		{"ColorFormat", func(s *widgets.Strings, tag string) {
			s.ColorFormat = func(string) string { return tag }
		}},
		{"ColorSaturationBrightness", func(s *widgets.Strings, tag string) {
			s.ColorSaturationBrightness = func(int, int, string) string { return tag }
		}},
		{"Degrees", func(s *widgets.Strings, tag string) {
			s.Degrees = func(int) string { return tag }
		}},
		{"MoreCount", func(s *widgets.Strings, tag string) {
			s.MoreCount = func(int) string { return tag }
		}},
		{"SelectSummary", func(s *widgets.Strings, tag string) {
			s.SelectSummary = func(string, int) string { return tag }
		}},
		{"RemoveItem", func(s *widgets.Strings, tag string) {
			s.RemoveItem = func(string) string { return tag }
		}},
		{"ResizeColumn", func(s *widgets.Strings, tag string) {
			s.ResizeColumn = func(string) string { return tag }
		}},
		{"SortPriority", func(s *widgets.Strings, tag string) {
			s.SortPriority = func(string, int) string { return tag }
		}},
		{"DragItemsCount", func(s *widgets.Strings, tag string) {
			s.DragItemsCount = func(int) string { return tag }
		}},
	}

	activeSet := core.NewState(widgets.NewStrings(widgets.DefaultStrings()))
	tick := core.NewState(0)
	tickVal := 0

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			return widgets.WithStrings(activeSet.Get(cx), core.Column(
				widgets.Button("").ID("eq-btn").Content(core.Text("Go")).Loading(true).Element(),
				widgets.BadgeCount(120).ID("eq-badge").Max(99).Element(),
			))
		}),
		dev.WithSize(200, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	assertLabels := func(stage, wantBtn, wantBadge string) {
		t.Helper()
		st := h.SemanticTree()
		if btnSem, ok := st.Find("eq-btn"); !ok || btnSem.Label() != wantBtn {
			t.Fatalf("%s eq-btn label = %q (ok=%v), want %q", stage, btnSem.Label(), ok, wantBtn)
		}
		if badgeSem, ok := st.Find("eq-badge"); !ok || badgeSem.Label() != wantBadge {
			t.Fatalf("%s eq-badge label = %q (ok=%v), want %q", stage, badgeSem.Label(), ok, wantBadge)
		}
	}

	assertLabels("initial default", "Loading", "99+")

	// Empty config, zero StringSet, and NewStrings(DefaultStrings()) all resolve
	// to default English semantics with clean incremental verification.
	for _, tc := range []struct {
		name string
		set  widgets.StringSet
	}{
		{"empty-cfg", widgets.NewStrings(widgets.Strings{})},
		{"zero-set", widgets.StringSet{}},
		{"default-cfg", widgets.NewStrings(widgets.DefaultStrings())},
	} {
		activeSet.Set(tc.set)
		h.Frame()
		assertLabels(tc.name, "Loading", "99+")
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("%s VerifyIncremental: %v", tc.name, err)
		}
	}

	// Pass every string field through override -> identical value -> empty fallback -> default.
	// Loading is directly observable on eq-btn; the other fields do not yet have ported
	// widget consumers in this prep stage, so this verifies NewStrings/stringFieldsEqual
	// execution, fallback safety, and Oracle parity without fake rebuild assertions.
	for _, tc := range stringOverrides {
		cfg := widgets.DefaultStrings()
		override := "override-" + tc.name
		tc.apply(&cfg, override)
		wantBtn := "Loading"
		if tc.name == "Loading" {
			wantBtn = override
		}

		activeSet.Set(widgets.NewStrings(cfg))
		h.Frame()
		assertLabels("override "+tc.name, wantBtn, "99+")

		// Reconstruct a distinct StringSet with identical string values (keeping default funcs).
		activeSet.Set(widgets.NewStrings(cfg))
		h.Frame()
		assertLabels("value-equal "+tc.name, wantBtn, "99+")

		// Empty string falls back to default English.
		tc.apply(&cfg, "")
		activeSet.Set(widgets.NewStrings(cfg))
		h.Frame()
		assertLabels("fallback "+tc.name, "Loading", "99+")

		activeSet.Set(widgets.NewStrings(widgets.DefaultStrings()))
		h.Frame()
		assertLabels("restore default after "+tc.name, "Loading", "99+")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("after stringOverrides VerifyIncremental: %v", err)
	}

	// Pass every function field through custom handle reuse -> distinct handle -> default.
	for _, tc := range funcOverrides {
		cfg1 := widgets.DefaultStrings()
		tc.apply(&cfg1, "custom-1-"+tc.name)
		handle1 := widgets.NewStrings(cfg1)
		wantBadge := "99+"
		if tc.name == "CountOverflow" {
			wantBadge = "custom-1-CountOverflow"
		}

		activeSet.Set(handle1)
		h.Frame()
		assertLabels("custom "+tc.name, "Loading", wantBadge)

		tickVal++
		tick.Set(tickVal)
		h.Frame()
		assertLabels("reused "+tc.name, "Loading", wantBadge)

		cfg2 := widgets.DefaultStrings()
		tc.apply(&cfg2, "custom-2-"+tc.name)
		wantBadge2 := "99+"
		if tc.name == "CountOverflow" {
			wantBadge2 = "custom-2-CountOverflow"
		}
		activeSet.Set(widgets.NewStrings(cfg2))
		h.Frame()
		assertLabels("fresh "+tc.name, "Loading", wantBadge2)

		activeSet.Set(widgets.NewStrings(widgets.DefaultStrings()))
		h.Frame()
		assertLabels("restore after "+tc.name, "Loading", "99+")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("after funcOverrides VerifyIncremental: %v", err)
	}

	// Explicit handle-identity proof on the live CountOverflow consumer:
	// reusing one StringSet keeps calls at 1, whereas wrapping the exact same
	// function pointer in a newly constructed StringSet triggers inequality.
	sameFnCalls := 0
	sameFn := func(limit int) string {
		sameFnCalls++
		return fmt.Sprintf("x%d", limit)
	}
	cachedHandle := widgets.NewStrings(widgets.Strings{CountOverflow: sameFn})
	rebuildTick := core.NewState(0)
	useFreshHandle := core.NewState(false)
	hIdent := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = rebuildTick.Get(cx)
			set := cachedHandle
			if useFreshHandle.Get(cx) {
				set = widgets.NewStrings(widgets.Strings{CountOverflow: sameFn})
			}
			// Mount isolates BadgeCount from root ticks so sameFn only fires when
			// WithStrings reports inequality through the environment scope.
			return widgets.WithStrings(set, core.Mount(func(*core.InitContext) *buildCountComp {
				return &buildCountComp{builds: new(int)}
			}))
		}),
		dev.WithSize(200, 80),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(false),
	)
	defer hIdent.Close()

	if sameFnCalls != 1 {
		t.Fatalf("initial sameFnCalls = %d, want 1", sameFnCalls)
	}
	rebuildTick.Set(1)
	hIdent.Frame()
	if sameFnCalls != 1 {
		t.Fatalf("reusing cached StringSet handle invoked CountOverflow: got %d, want 1", sameFnCalls)
	}
	useFreshHandle.Set(true)
	hIdent.Frame()
	rebuildTick.Set(2)
	hIdent.Frame()
	if sameFnCalls != 3 {
		t.Fatalf("fresh StringSet handles wrapping same func must not compare equal: got %d, want 3", sameFnCalls)
	}

	// Nested WithStrings scopes isolate inner overrides from outer and default siblings.
	outer := widgets.NewStrings(widgets.Strings{Loading: "Outer"})
	inner := widgets.NewStrings(widgets.Strings{Loading: "Inner"})
	hNested := dev.NewHeadless(
		core.Column(
			widgets.Button("").ID("default-btn").Content(core.Text("D")).Loading(true).Element(),
			widgets.WithStrings(outer, core.Column(
				widgets.Button("").ID("outer-btn").Content(core.Text("A")).Loading(true).Element(),
				widgets.WithStrings(inner,
					widgets.Button("").ID("inner-btn").Content(core.Text("B")).Loading(true).Element(),
				),
				widgets.WithStrings(inner, nil),
			)),
		),
		dev.WithSize(200, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer hNested.Close()

	st := hNested.SemanticTree()
	if defSem, ok := st.Find("default-btn"); !ok || defSem.Label() != "Loading" {
		t.Fatalf("default-btn label = %q (ok=%v), want %q", defSem.Label(), ok, "Loading")
	}
	if outerSem, ok := st.Find("outer-btn"); !ok || outerSem.Label() != "Outer" {
		t.Fatalf("outer-btn label = %q (ok=%v), want %q", outerSem.Label(), ok, "Outer")
	}
	if innerSem, ok := st.Find("inner-btn"); !ok || innerSem.Label() != "Inner" {
		t.Fatalf("inner-btn label = %q (ok=%v), want %q", innerSem.Label(), ok, "Inner")
	}
	if err := hNested.VerifyIncremental(); err != nil {
		t.Fatalf("nested VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 || len(hIdent.Errors()) != 0 || len(hNested.Errors()) != 0 {
		t.Fatalf("unexpected headless errors: h=%v hIdent=%v hNested=%v", h.Errors(), hIdent.Errors(), hNested.Errors())
	}
}
