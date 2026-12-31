package widgets_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestSegmentedControlSingleSelectRovingRTLAndSemantics(t *testing.T) {
	t.Parallel()

	selected := core.NewState("day")
	var picks []string
	rootRef := core.NewRef()
	gk := core.NewGlobalKey()
	cs := core.NewComponentStyles(core.ComponentStylesOptions{
		Segment: core.PartStyle{
			Selected: core.NewStyle().Bold().Build(),
		},
	})

	h := dev.NewHeadless(
		core.WithComponentStyles(cs, core.Func(func(cx *core.Cx) core.Element {
			icon := core.Div().Style(core.NewStyle().Width(10).Height(10).Build())
			return core.Column(
				widgets.Button("Before").ID("before").Element(),
				widgets.SegmentedControl(selected.Get(cx)).
					ID("seg-single").
					ScopeID("ss").
					Key("seg-key").
					GlobalKey(gk).
					Ref(rootRef).
					Private().
					Label("View mode").
					Paint(core.PaintBindings{}).
					Style(core.NewStyle().Margin(2).Build()).
					Add(
						widgets.Segment("day", "Day").ID("seg-day").Icon(icon),
						widgets.Segment("skip", "Skip").ID("seg-skip").Disabled(true),
						widgets.Segment("week", "Week").ID("seg-week"),
						widgets.Segment("grid", "").ID("seg-grid").Icon(core.Div().Style(core.NewStyle().Width(10).Height(10).Build())).Label("Grid view"),
						widgets.Segment("suppressed", "HiddenLabel").ID("seg-sup").Label(""),
					).
					Option("month", "Month").
					OnSelect(func(_ *core.Cx, key string) {
						picks = append(picks, key)
						selected.Set(key)
					}).
					Element(),
				widgets.Button("After").ID("after").Element(),
			)
		})),
		dev.WithSize(420, 160),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	group, ok := h.Find("ss/seg-single")
	if !ok || group.Role() != core.RoleRadioGroup || group.Label() != "View mode" {
		t.Fatalf("group = (%v, role=%v, label=%q), want RoleRadioGroup 'View mode'", ok, group.Role(), group.Label())
	}
	dayNode, ok := h.Find("ss/seg-day")
	if !ok || dayNode.Role() != core.RoleRadio || dayNode.Checked() != core.TriStateTrue || !dayNode.Selected() {
		t.Fatalf("dayNode = (%v, role=%v, checked=%v, selected=%v)", ok, dayNode.Role(), dayNode.Checked(), dayNode.Selected())
	}
	gridNode, ok := h.Find("ss/seg-grid")
	if !ok || gridNode.Label() != "Grid view" {
		t.Fatalf("gridNode label = (%v, %q), want 'Grid view'", ok, gridNode.Label())
	}
	supNode, ok := h.Find("ss/seg-sup")
	if !ok || supNode.Label() != "" {
		t.Fatalf("supNode explicit empty label = (%v, %q), want empty", ok, supNode.Label())
	}

	// Clicking already selected option does not fire OnSelect.
	if err := h.ClickPath("ss/seg-day"); err != nil {
		t.Fatalf("Click seg-day: %v", err)
	}
	if len(picks) != 0 {
		t.Fatalf("clicking selected segment emitted %v, want empty", picks)
	}

	// Tab focuses the active segment; Right skips disabled "skip" and activates "week".
	h.Click("before")
	h.Press(core.KeyTab)
	h.Press(core.KeyRight)
	h.Frame()
	if selected.Peek() != "week" {
		t.Fatalf("after Right selected = %q, want 'week'", selected.Peek())
	}

	// End jumps to last enabled segment ("month").
	h.Press(core.KeyEnd)
	h.Frame()
	if selected.Peek() != "month" {
		t.Fatalf("after End selected = %q, want 'month'", selected.Peek())
	}

	// Home jumps back to first enabled segment ("day").
	h.Press(core.KeyHome)
	h.Frame()
	if selected.Peek() != "day" {
		t.Fatalf("after Home selected = %q, want 'day'", selected.Peek())
	}

	// Clicking disabled option does not select it.
	_ = h.ClickPath("ss/seg-skip")
	if selected.Peek() != "day" {
		t.Fatalf("disabled segment changed selection to %q", selected.Peek())
	}

	if !slices.Equal(picks, []string{"week", "month", "day"}) {
		t.Fatalf("picks = %v, want [week month day]", picks)
	}

	h.Focus(dayNode.NodeID())
	h.Frame()
	for _, tc := range []struct {
		key  core.KeyName
		want string
	}{
		{key: core.KeyDown, want: "week"},
		{key: core.KeyUp, want: "day"},
		{key: core.KeyRight, want: "week"},
		{key: core.KeyLeft, want: "day"},
	} {
		h.Press(tc.key)
		h.Frame()
		if selected.Peek() != tc.want {
			t.Fatalf("after %v selected = %q, want %q", tc.key, selected.Peek(), tc.want)
		}
		focused, ok := h.Find("ss/seg-" + tc.want)
		if !ok || h.FocusedNode() != focused.NodeID() {
			t.Fatalf("after %v focused = %v, want %q", tc.key, h.FocusedNode(), tc.want)
		}
	}

	// Verify nil receiver chain safety.
	var nilSeg *widgets.SegmentElement
	var nilCtrl *widgets.SegmentedControlElement
	if nilSeg.ID("x").Icon(nil).Label("l").Disabled(true) != nil {
		t.Fatal("nil SegmentElement must stay nil")
	}
	if nilCtrl.Option("a", "A").Add(nil).OnSelect(nil).SelectedKeys(nil).OnToggle(nil).AllowEmpty(true).
		Disabled(true).ReadOnly(true).Label("l").Style().Paint(core.PaintBindings{}).Ref(nil).Private().
		ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil SegmentedControlElement must stay nil")
	}
}

func TestSegmentedControlRTLAndMultiSelect(t *testing.T) {
	t.Parallel()

	t.Run("rtl_arrow_mirroring", func(t *testing.T) {
		t.Parallel()
		selected := core.NewState("a")
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SegmentedControl(selected.Get(cx)).
					ID("seg-rtl").
					Add(
						widgets.Segment("a", "A").ID("a"),
						widgets.Segment("b", "B").ID("b"),
						widgets.Segment("c", "C").ID("c"),
					).
					OnSelect(func(_ *core.Cx, k string) { selected.Set(k) }).
					Element()
			}),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
			dev.WithSize(300, 100),
		)
		defer h.Close()

		h.Press(core.KeyTab)
		// In RTL, Left advances toward logical next ("b").
		h.Press(core.KeyLeft)
		h.Frame()
		if selected.Peek() != "b" {
			t.Fatalf("RTL KeyLeft selected = %q, want 'b'", selected.Peek())
		}
		h.Press(core.KeyRight)
		h.Frame()
		if selected.Peek() != "a" {
			t.Fatalf("RTL KeyRight selected = %q, want 'a'", selected.Peek())
		}
	})

	t.Run("multi_select_allow_empty_and_readonly_disabled", func(t *testing.T) {
		t.Parallel()
		active := core.NewState("bold")
		allowEmpty := core.NewState(false)
		readOnly := core.NewState(false)
		disabled := core.NewState(false)
		var toggles []string

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				var keys []string
				switch active.Get(cx) {
				case "bold":
					keys = []string{"bold"}
				case "both":
					keys = []string{"bold", "italic"}
				case "none":
					keys = nil
				}
				return widgets.SegmentedControl("").
					ID("seg-multi").
					SelectedKeys(keys).
					AllowEmpty(allowEmpty.Get(cx)).
					ReadOnly(readOnly.Get(cx)).
					Disabled(disabled.Get(cx)).
					Add(
						widgets.Segment("bold", "B").ID("b"),
						widgets.Segment("italic", "I").ID("i"),
					).
					OnToggle(func(_ *core.Cx, key string, next bool) {
						tag := key + ":off"
						if next {
							tag = key + ":on"
						}
						toggles = append(toggles, tag)
						switch {
						case next && key == "italic":
							active.Set("both")
						case !next && active.Peek() == "both":
							active.Set("bold")
						case !next && key == "bold":
							active.Set("none")
						}
					}).
					Element()
			}),
			dev.WithSize(300, 100),
		)
		defer h.Close()

		grp, ok := h.Find("seg-multi")
		if !ok || grp.Role() != core.RoleGroup || !grp.Multiselectable() {
			t.Fatalf("multi group = (%v, role=%v, multi=%v)", ok, grp.Role(), grp.Multiselectable())
		}
		bNode, ok := h.Find("b")
		if !ok || bNode.Role() != core.RoleButton || bNode.Checked() != core.TriStateTrue {
			t.Fatalf("bold node = (%v, role=%v, checked=%v)", ok, bNode.Role(), bNode.Checked())
		}

		// AllowEmpty=false prevents turning off the last selected segment.
		if err := h.Click("b"); err != nil {
			t.Fatalf("click b: %v", err)
		}
		if len(toggles) != 0 {
			t.Fatalf("AllowEmpty=false allowed turning off last item: %v", toggles)
		}

		// Moving focus via ArrowRight in multi mode must not toggle italic.
		h.Press(core.KeyRight)
		h.Frame()
		if len(toggles) != 0 {
			t.Fatalf("multi roving arrow unexpectedly toggled: %v", toggles)
		}
		// Space toggles italic on.
		h.Press(core.KeySpace)
		h.Frame()
		if active.Peek() != "both" {
			t.Fatalf("after Space active = %q, want 'both'", active.Peek())
		}

		// ReadOnly blocks click toggle.
		readOnly.Set(true)
		h.Frame()
		countBefore := len(toggles)
		_ = h.Click("i")
		if len(toggles) != countBefore {
			t.Fatalf("ReadOnly allowed toggle: %v", toggles)
		}

		// AllowEmpty=true allows turning off the final segment.
		readOnly.Set(false)
		allowEmpty.Set(true)
		h.Frame()
		_ = h.Click("i")
		_ = h.Click("b")
		if active.Peek() != "none" {
			t.Fatalf("AllowEmpty=true active = %q, want 'none'", active.Peek())
		}

		// Disabled blocks interaction and clears tab stops.
		disabled.Set(true)
		h.Frame()
		countBefore = len(toggles)
		_ = h.Click("b")
		if len(toggles) != countBefore {
			t.Fatalf("Disabled allowed toggle: %v", toggles)
		}
		if len(h.FocusOrder()) != 0 {
			t.Fatalf("Disabled segmented control still had focus stops: %v", h.FocusOrder())
		}
	})

	t.Run("r2_duplicate_keys_allow_empty_part_style_and_injective_keys", func(t *testing.T) {
		t.Parallel()
		var toggles []string
		cs := core.NewComponentStyles(core.ComponentStylesOptions{
			Segment: core.PartStyle{
				Base: core.NewStyle().HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorDanger)
				}).Build(),
			},
		})
		h := dev.NewHeadless(
			core.WithComponentStyles(cs, core.Func(func(_ *core.Cx) core.Element {
				return widgets.SegmentedControl("").
					ID("seg-dup").
					SelectedKeys([]string{"a"}).
					AllowEmpty(false).
					Add(
						widgets.Segment("a", "A1").ID("a1"),
						widgets.Segment("a", "A2").ID("a2"),
						widgets.Segment("a\x00#1", "AHash1").ID("ah1"),
					).
					OnToggle(func(_ *core.Cx, key string, next bool) {
						toggles = append(toggles, key+":"+map[bool]string{true: "on", false: "off"}[next])
					}).
					Element()
			})),
			dev.WithSize(320, 100),
		)
		defer h.Close()

		// Duplicate key "a" must still count as 1 unique selected key so AllowEmpty(false) blocks turning it off.
		if err := h.Click("a1"); err != nil {
			t.Fatalf("click a1: %v", err)
		}
		if len(toggles) != 0 {
			t.Fatalf("duplicate selected key bypassed AllowEmpty(false): %v", toggles)
		}
		// Clicking distinct key "a\x00#1" toggles it on without colliding with disambiguated duplicate "a".
		if err := h.Click("ah1"); err != nil {
			t.Fatalf("click ah1: %v", err)
		}
		if !slices.Equal(toggles, []string{"a\x00#1:on"}) {
			t.Fatalf("toggles = %v, want [a\\x00#1:on]", toggles)
		}
		// Hovering selected segment must not apply Base.Hover danger background (PartNoSelectedBaseHover);
		// hovering unselected segment confirms Base.Hover danger is active as a positive control.
		var wantDanger core.ResolvedColor
		h.Run(func(a *core.App) {
			wantDanger = core.ColorDanger.Resolve(a.Theme())
		})
		baseInfo, err := dev.Inspect(h, "a1")
		if err != nil {
			t.Fatalf("Inspect a1 baseline: %v", err)
		}
		a1, ok := h.Find("a1")
		if !ok {
			t.Fatal("a1 not found")
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Position: a1.Bounds().Center(),
		})
		h.Frame()
		info, err := dev.Inspect(h, "a1")
		if err != nil {
			t.Fatalf("Inspect a1 hover: %v", err)
		}
		if info.Style.Background == wantDanger || info.Style.Background != baseInfo.Style.Background {
			t.Fatalf("selected segment leaked Base.Hover: hover=%+v base=%+v danger=%+v", info.Style.Background, baseInfo.Style.Background, wantDanger)
		}
	})

	t.Run("r4_unselected_hover_control_and_single_select_duplicate_key", func(t *testing.T) {
		t.Parallel()
		var wantDanger core.ResolvedColor
		cs := core.NewComponentStyles(core.ComponentStylesOptions{
			Segment: core.PartStyle{
				Base: core.NewStyle().HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorDanger)
				}).Build(),
			},
		})
		h := dev.NewHeadless(
			core.WithComponentStyles(cs, core.Func(func(cx *core.Cx) core.Element {
				wantDanger = core.ColorDanger.Resolve(cx.Theme())
				return widgets.SegmentedControl("a").
					ID("seg-single-dup").
					Add(
						widgets.Segment("a", "A1").ID("sd-a1"),
						widgets.Segment("a", "A2").ID("sd-a2"),
						widgets.Segment("b", "B").ID("sd-b"),
					).Element()
			})),
			dev.WithSize(300, 100),
		)
		defer h.Close()

		// Only the first matching option for duplicate key "a" may be selected/checked.
		a1, _ := h.Find("sd-a1")
		a2, _ := h.Find("sd-a2")
		if !a1.Selected() || a1.Checked() != core.TriStateTrue {
			t.Fatalf("first duplicate option not selected: sel=%v checked=%v", a1.Selected(), a1.Checked())
		}
		if a2.Selected() || a2.Checked() == core.TriStateTrue {
			t.Fatalf("second duplicate option also selected: sel=%v checked=%v", a2.Selected(), a2.Checked())
		}
		// Hovering unselected option confirms Base.Hover danger background resolves properly.
		bNode, _ := h.Find("sd-b")
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Position: bNode.Bounds().Center(),
		})
		h.Frame()
		bInfo, err := dev.Inspect(h, "sd-b")
		if err != nil {
			t.Fatalf("Inspect sd-b: %v", err)
		}
		if bInfo.Style.Background != wantDanger {
			t.Fatalf("unselected hover positive control got %+v, want danger %+v", bInfo.Style.Background, wantDanger)
		}
	})

	t.Run("r3_readonly_cursor_and_decorative_icon", func(t *testing.T) {
		t.Parallel()
		cs := core.NewComponentStyles(core.ComponentStylesOptions{
			Segment: core.PartStyle{
				Base: core.NewStyle().Cursor(core.CursorPointer).Build(),
			},
		})
		h := dev.NewHeadless(
			core.WithComponentStyles(cs, widgets.SegmentedControl("a").
				ID("seg-ro").
				ReadOnly(true).
				Add(
					widgets.Segment("a", "Alpha").ID("ro-a").Icon(widgets.Button("IconBtn").ID("seg-icon-btn").Element()),
					widgets.Segment("b", "Beta").ID("ro-b"),
				).Element()),
			dev.WithSize(300, 100),
		)
		defer h.Close()

		info, err := dev.Inspect(h, "ro-a")
		if err != nil {
			t.Fatalf("Inspect ro-a: %v", err)
		}
		if info.Style.Cursor != core.CursorDefault {
			t.Fatalf("readonly segment leaked cursor %v, want CursorDefault", info.Style.Cursor)
		}
		if _, ok := h.Find("seg-icon-btn"); ok {
			t.Fatal("decorative segment icon leaked into semantic tree")
		}
		roA, ok := h.Find("ro-a")
		if !ok {
			t.Fatal("ro-a not found")
		}
		if order := h.FocusOrder(); len(order) != 1 || order[0] != roA.NodeID() {
			t.Fatalf("expected single roving focus stop on ro-a %v (icon excluded), got %v", roA.NodeID(), order)
		}
	})
}
