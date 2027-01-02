package widgets_test

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/theme"
	"github.com/linuxsong/ambi/widgets"
)

func TestControlSizeMetricsTextRoleAndCSSMinHeight(t *testing.T) {
	t.Parallel()

	overflowStrings := widgets.NewStrings(widgets.Strings{
		Loading:       "BusyNow",
		CountOverflow: func(limit int) string { return fmt.Sprintf("%d+items", limit) },
	})
	customCBColor := core.RGB(0x118844)
	customRadColor := core.RGB(0x8833aa)
	csOpts := theme.DefaultComponentStyles().Options()
	csOpts.CheckboxBox.Checked = core.NewStyle().Background(customCBColor).Build()
	csOpts.RadioCircle.Checked = core.NewStyle().Background(customRadColor).Build()
	customCS := core.NewComponentStyles(csOpts)

	h := dev.NewHeadless(
		core.WithComponentStyles(customCS,
			widgets.WithStrings(overflowStrings,
				core.Column(
					// 3 density tiers: Compact (24 / 12), Regular (30 / 14), Large (38 / 16).
					core.WithControlSize(core.ControlSizeCompact, core.Row(
						widgets.Button("Compact").ID("btn-compact").Element(),
						widgets.Spinner().ID("sp-c").Element(),
					)),
					core.WithControlSize(core.ControlSizeRegular, core.Row(
						widgets.Button("Regular").ID("btn-regular").Element(),
						widgets.Spinner().ID("sp-r").Element(),
					)),
					core.WithControlSize(core.ControlSizeLarge, core.Row(
						widgets.Button("Large").ID("btn-large").Element(),
						widgets.Spinner().ID("sp-l").Element(),
					)),
					// Zero-value boundary theme under Compact: Compact radius clamps to max(0-2, 4) = 4.
					core.WithTheme(&core.Theme{},
						core.WithControlSize(core.ControlSizeCompact,
							widgets.Button("ZeroCompact").ID("btn-zero-compact").Element(),
						),
					),
					// TextRole shorthand overrides control FontSize, and CSS MinHeight overrides control MinHeight.
					widgets.Button("BigTitle").ID("btn-textrole").ScopeID("tr").
						Style(core.NewStyle().TextRole(core.TextRoleTitle).MinHeight(52).Build()).Element(),
					// ComponentStyles CheckboxBox + RadioCircle custom override integration.
					widgets.Checkbox(true).ID("cb-themed").ScopeID("cbt").Text("Themed CB").Element(),
					widgets.RadioGroup("x",
						widgets.Radio("x").ID("rad-themed").ScopeID("radt").Text("Themed Radio").Element(),
					).Element(),
					// Badged(Button, BadgeCount) end-to-end with Strings.CountOverflow.
					widgets.Badged(
						widgets.Button("Inbox").ID("btn-inbox").Label("Inbox, 99+ unread").Element(),
						widgets.BadgeCount(120).ID("inbox-badge").ScopeID("ovb").Label("120 unread"),
					).ID("badged-btn").Element(),
				),
			),
		),
		dev.WithSize(420, 420),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Verify 3 ControlSize button heights (24 / 30 / 38) and spinner sizes (12 / 14 / 16).
	for _, tc := range []struct {
		id    string
		wantH float32
	}{
		{"btn-compact", 24},
		{"btn-regular", 30},
		{"btn-large", 38},
		{"sp-c", 12},
		{"sp-r", 14},
		{"sp-l", 16},
		{"btn-textrole", 52},
	} {
		info, err := dev.Inspect(h, tc.id)
		if err != nil {
			t.Fatalf("Inspect(%s): %v", tc.id, err)
		}
		if info.Bounds.Height != tc.wantH {
			t.Fatalf("%s height = %v, want %v", tc.id, info.Bounds.Height, tc.wantH)
		}
	}

	// Zero-value theme under Compact clamps corner radius to 4.
	zcInfo, err := dev.Inspect(h, "btn-zero-compact")
	if err != nil {
		t.Fatalf("Inspect(btn-zero-compact): %v", err)
	}
	if zcInfo.Style.CornerRadii[0] != 4 || zcInfo.Bounds.Height != 24 {
		t.Fatalf("zero-theme Compact button: radius=%v height=%v, want 4 / 24", zcInfo.Style.CornerRadii[0], zcInfo.Bounds.Height)
	}

	// TextRole shorthand overrides button's default 14px FontSize -> Title is 18px (14+4).
	trText, err := dev.InspectPath(h, "tr/~text[0]")
	if err != nil {
		t.Fatalf("InspectPath(tr/~text[0]): %v", err)
	}
	if trText.Text == nil || trText.Text.FontSize != 18 {
		t.Fatalf("TextRoleTitle FontSize = %+v, want 18", trText.Text)
	}

	// Custom ComponentStyles overrides distinguish CheckboxBox and RadioCircle from default ColorAccentFill.
	cbBox, err := dev.InspectPath(h, "cbt/~div[0]")
	if err != nil {
		t.Fatalf("InspectPath(cbt/~div[0]): %v", err)
	}
	radCircle, err := dev.InspectPath(h, "radt/~div[0]")
	if err != nil {
		t.Fatalf("InspectPath(radt/~div[0]): %v", err)
	}
	th := core.LightTheme()
	defaultAccent := core.ColorAccentFill.Resolve(th)
	wantCB := customCBColor.Resolve(th)
	wantRad := customRadColor.Resolve(th)
	if cbBox.Style.Background != wantCB || cbBox.Style.Background == defaultAccent {
		t.Fatalf("ComponentStyles CheckboxBox override mismatch: got=%+v want=%+v (default=%+v)",
			cbBox.Style.Background, wantCB, defaultAccent)
	}
	if radCircle.Style.Background != wantRad || radCircle.Style.Background == defaultAccent {
		t.Fatalf("ComponentStyles RadioCircle override mismatch: got=%+v want=%+v (default=%+v)",
			radCircle.Style.Background, wantRad, defaultAccent)
	}

	// Badged(Button, BadgeCount) end-to-end renders custom Strings.CountOverflow ("99+items")
	// while keeping explicit accessible label ("120 unread").
	if bSem, ok := h.SemanticTree().Find("btn-inbox"); !ok || bSem.Role() != core.RoleButton {
		t.Fatalf("btn-inbox sem mismatch: ok=%v role=%q", ok, bSem.Role())
	}
	if badgeSem, ok := h.SemanticTree().Find("ovb/inbox-badge"); !ok || badgeSem.Role() != core.RoleText || badgeSem.Label() != "120 unread" {
		t.Fatalf("inbox-badge sem mismatch: ok=%v role=%q label=%q", ok, badgeSem.Role(), badgeSem.Label())
	}
	ovText, err := dev.InspectPath(h, "ovb/~text[0]")
	if err != nil {
		t.Fatalf("InspectPath(ovb/~text[0]): %v", err)
	}
	if ovText.Text == nil || ovText.Text.Content != "99+items" {
		t.Fatalf("inbox-badge rendered overflow text = %+v, want %q", ovText.Text, "99+items")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestWidgetsIntegrationTextInputNativeSetValueReceipts(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"field", "search", "area"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			value := core.NewState("abc")
			readOnly := core.NewState(false)
			disabled := core.NewState(false)
			reject := core.NewState(false)
			var changes []string
			filter := func(change core.TextEditChange) (string, core.TextSelection, bool) {
				if reject.Peek() || change.NewText == "bad" || change.NewText == "" {
					return "", core.TextSelection{}, false
				}
				return change.NewText, change.NewSelection, true
			}
			h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
				current := value.Get(cx)
				ro := readOnly.Get(cx)
				dis := disabled.Get(cx)
				onChange := func(_ *core.Cx, next string) {
					changes = append(changes, next)
					value.Set(next)
				}
				switch kind {
				case "field":
					return widgets.TextField(current).ID("host").ReadOnly(ro).Disabled(dis).
						InputFilter(filter).OnChange(onChange).Element()
				case "search":
					return widgets.SearchField(current).ID("host").ReadOnly(ro).Disabled(dis).
						InputFilter(filter).OnChange(onChange).Element()
				default:
					return widgets.TextArea(current).ID("host").ReadOnly(ro).Disabled(dis).
						InputFilter(filter).OnChange(onChange).Element()
				}
			}))
			h.Settle()
			if !h.PerformAction("host/input", "set_value", "next") {
				t.Fatal("native set_value normal write was rejected")
			}
			h.Settle()
			requireTextInputValue(t, h, "host/input", "next")
			if !slices.Equal(changes, []string{"next"}) {
				t.Fatalf("set_value changes = %v", changes)
			}
			if h.PerformAction("host/input", "set_value", "bad") {
				t.Fatal("InputFilter rejection returned true")
			}
			h.Settle()
			requireTextInputValue(t, h, "host/input", "next")
			if h.PerformAction("host/input", "set_value", "") {
				t.Fatal("set_value(empty) bypassed InputFilter")
			}
			h.Settle()
			requireTextInputValue(t, h, "host/input", "next")
			readOnly.Set(true)
			h.Settle()
			if h.PerformAction("host/input", "set_value", "readonly") {
				t.Fatal("ReadOnly set_value returned true")
			}
			readOnly.Set(false)
			disabled.Set(true)
			h.Settle()
			if h.PerformAction("host/input", "set_value", "disabled") {
				t.Fatal("Disabled set_value returned true")
			}
			disabled.Set(false)
			h.Settle()
			focusTextInput(t, h, "host/input")
			sendTextInputKey(t, h, "mod-z")
			requireTextInputValue(t, h, "host/input", "abc")
			sendTextInputKey(t, h, "mod-shift-z")
			requireTextInputValue(t, h, "host/input", "next")
			requireTextInputHealthy(t, h)
		})
	}
}

func TestWidgetsIntegrationTextInputStrictReceiptAndExternalState(t *testing.T) {
	t.Parallel()
	t.Run("strict_reject_and_rewrite", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("base")
		rewrite := core.NewState(false)
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.TextField(value.Get(cx)).ID("host").OnChange(func(_ *core.Cx, next string) {
				changes = append(changes, next)
				if rewrite.Peek() {
					value.Set("rewritten")
				}
			}).Element()
		}))
		h.Settle()
		if !h.PerformAction("host/input", "set_value", "proposal") {
			t.Fatal("strict immediate edit receipt must be true even when parent rejects")
		}
		h.Settle()
		requireTextInputValue(t, h, "host/input", "base")
		rewrite.Set(true)
		h.Settle()
		if !h.PerformAction("host/input", "set_value", "proposal") {
			t.Fatal("strict rewrite immediate edit was rejected")
		}
		h.Settle()
		requireTextInputValue(t, h, "host/input", "rewritten")
		if !slices.Equal(changes, []string{"proposal", "proposal"}) {
			t.Fatalf("strict set_value changes = %v", changes)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("external", func(t *testing.T) {
		t.Parallel()
		external := core.NewTextFieldState("")
		var changes []string
		h := newTextInputHeadless(t, widgets.TextArea("abc").ID("host").State(external).
			OnChange(func(_ *core.Cx, next string) { changes = append(changes, next) }).Element())
		h.Settle()
		if !h.PerformAction("host/input", "set_value", "external") {
			t.Fatal("external native set_value was rejected")
		}
		h.Settle()
		if external.PeekText() != "external" || !slices.Equal(changes, []string{"external"}) {
			t.Fatalf("external set_value text=%q changes=%v", external.PeekText(), changes)
		}
		if !external.Undo() || !external.Redo() {
			t.Fatal("external native set_value history unavailable")
		}
		h.Settle()
		if !slices.Equal(changes, []string{"external"}) {
			t.Fatalf("external programmatic history emitted OnChange: %v", changes)
		}
		requireTextInputHealthy(t, h)
	})
}

func TestWidgetsIntegrationTextInputDynamicStateAndIdentity(t *testing.T) {
	t.Parallel()
	invalid := core.NewState(true)
	readOnly := core.NewState(false)
	disabled := core.NewState(false)
	value := core.NewState("abc")
	rootRef := core.NewRef()
	globalKey := core.NewGlobalKey()
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return widgets.TextField(value.Get(cx)).ID("dynamic").Ref(rootRef).Private().
			Key("field-key").GlobalKey(globalKey).
			Invalid(invalid.Get(cx)).ReadOnly(readOnly.Get(cx)).Disabled(disabled.Get(cx)).
			OnChange(func(_ *core.Cx, next string) { value.Set(next) }).Element()
	}))
	root, err := dev.Inspect(h, "dynamic")
	if err != nil {
		t.Fatal(err)
	}
	if !root.Private || rootRef.NodeID() != root.NodeID || root.Style.BorderColor != core.ColorDanger.Resolve(core.LightTheme()) {
		t.Fatalf("dynamic root identity/invalid = %+v", root)
	}
	semantic, ok := h.Find("dynamic/input")
	if !ok || !semantic.Invalid() || semantic.ReadOnly() || semantic.Disabled() {
		t.Fatalf("initial semantics = %+v ok=%v", semantic, ok)
	}
	readOnly.Set(true)
	h.Settle()
	semantic, _ = h.Find("dynamic/input")
	if !semantic.ReadOnly() {
		t.Fatal("ReadOnly semantic was not applied")
	}
	if _, err := dev.InspectPath(h, "dynamic/clear"); err == nil {
		t.Fatal("non-clearable field unexpectedly has a clear button")
	}
	disabled.Set(true)
	h.Settle()
	root, _ = dev.Inspect(h, "dynamic")
	semantic, _ = h.Find("dynamic/input")
	if !root.Disabled || root.Style.Opacity != 0.5 || !semantic.Disabled() {
		t.Fatalf("disabled root=%+v semantic=%+v", root, semantic)
	}
	invalid.Set(false)
	readOnly.Set(false)
	disabled.Set(false)
	h.Settle()
	root, _ = dev.Inspect(h, "dynamic")
	if root.Style.BorderColor != core.ColorBorder.Resolve(core.LightTheme()) {
		t.Fatalf("valid border = %+v", root.Style.BorderColor)
	}
	requireTextInputHealthy(t, h)
}

func TestWidgetsIntegrationTextInputFocusDelegateAndStaleRef(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"field", "search", "area"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			mounted := core.NewState(true)
			disabled := core.NewState(false)
			value := core.NewState("abc")
			rootRef := core.NewRef()
			var changes []string
			h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
				onChange := func(_ *core.Cx, next string) {
					changes = append(changes, next)
					value.Set(next)
				}
				var input core.Element
				if mounted.Get(cx) {
					switch kind {
					case "field":
						input = widgets.TextField(value.Get(cx)).ID("host").Ref(rootRef).
							Clearable(true).Disabled(disabled.Get(cx)).OnChange(onChange).Element()
					case "search":
						input = widgets.SearchField(value.Get(cx)).ID("host").Ref(rootRef).
							Disabled(disabled.Get(cx)).OnChange(onChange).Element()
					default:
						input = widgets.TextArea(value.Get(cx)).ID("host").Ref(rootRef).
							Disabled(disabled.Get(cx)).OnChange(onChange).Element()
					}
				}
				return core.Column(
					input,
					widgets.Button("Focus Host").ID("trigger").OnClick(func(ecx *core.Cx) {
						rootRef.Focus(ecx)
					}).Element(),
				)
			}))

			root := mustInspectTextInputRoot(t, h, "host")
			inputNode := mustInspectTextInput(t, h, "host/input")
			if byID, err := dev.Inspect(h, "host"); err != nil || byID.NodeID != root.NodeID {
				t.Fatalf("%s Inspect(host) mismatch: %+v err=%v", kind, byID, err)
			}
			if _, ok := h.Find("host"); !ok {
				t.Fatalf("%s semantic tree missing canonical root path \"host\"", kind)
			}
			if slices.Contains(h.FocusOrder(), root.NodeID) {
				t.Fatalf("%s root %d must not be a Tab stop", kind, root.NodeID)
			}
			if !h.PerformAction("host", "focus", "") {
				t.Fatalf("%s PerformAction(host, focus) returned false", kind)
			}
			h.Settle()
			if h.FocusedNode() != inputNode.NodeID || !h.FocusVisible() {
				t.Fatalf("%s semantic focus on root landed on (%d,%v), want (%d,true)",
					kind, h.FocusedNode(), h.FocusVisible(), inputNode.NodeID)
			}
			h.Blur()
			h.Settle()
			if err := h.ClickPath("trigger"); err != nil {
				t.Fatalf("ClickPath(trigger): %v", err)
			}
			if h.FocusedNode() != inputNode.NodeID || !h.FocusVisible() {
				t.Fatalf("%s Ref.Focus focus=%d visible=%v, want %d/true",
					kind, h.FocusedNode(), h.FocusVisible(), inputNode.NodeID)
			}
			requireTextInputHealthy(t, h)

			// Disabled host does not delegate focus; current focus stays on trigger.
			disabled.Set(true)
			h.Settle()
			trigger := mustInspectTextInput(t, h, "trigger")
			h.Focus(trigger.NodeID)
			h.Settle()
			if err := h.ClickPath("trigger"); err != nil {
				t.Fatalf("ClickPath(trigger) disabled: %v", err)
			}
			if h.FocusedNode() != trigger.NodeID {
				t.Fatalf("%s disabled Ref.Focus moved focus to %d, want %d", kind, h.FocusedNode(), trigger.NodeID)
			}

			// Unmounted host: stale Ref.Focus and stale semantic actions have zero side effects.
			disabled.Set(false)
			mounted.Set(false)
			h.Settle()
			h.Focus(trigger.NodeID)
			h.Settle()
			if err := h.ClickPath("trigger"); err != nil {
				t.Fatalf("ClickPath(trigger) unmounted: %v", err)
			}
			if h.FocusedNode() != trigger.NodeID {
				t.Fatalf("%s stale Ref.Focus moved focus to %d, want %d", kind, h.FocusedNode(), trigger.NodeID)
			}
			if h.PerformAction("host/input", "set_value", "stale") {
				t.Fatalf("%s stale set_value unexpectedly succeeded", kind)
			}
			if h.PerformAction("host/clear", "activate", "") {
				t.Fatalf("%s stale clear activate unexpectedly succeeded", kind)
			}
			if len(changes) != 0 {
				t.Fatalf("%s stale interactions emitted OnChange: %v", kind, changes)
			}
			for _, err := range h.Errors() {
				if !strings.Contains(err.Error(), "invalid focus target") {
					t.Fatalf("%s unexpected error after stale Ref.Focus: %v", kind, err)
				}
			}
			verifyTextInputIncremental(t, h)
		})
	}
}

func TestWidgetsIntegrationTextInputGlobalKeyMigrationAndExternalRemount(t *testing.T) {
	t.Parallel()
	t.Run("global_key_migration", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"field", "search", "area"} {
			t.Run(kind, func(t *testing.T) {
				t.Parallel()
				inFirst := core.NewState(true)
				value := core.NewState("init")
				globalKey := core.NewGlobalKey()
				h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
					onChange := func(_ *core.Cx, next string) { value.Set(next) }
					var field core.Element
					switch kind {
					case "field":
						field = widgets.TextField(value.Get(cx)).ID("migrated").GlobalKey(globalKey).OnChange(onChange).Element()
					case "search":
						field = widgets.SearchField(value.Get(cx)).ID("migrated").GlobalKey(globalKey).OnChange(onChange).Element()
					default:
						field = widgets.TextArea(value.Get(cx)).ID("migrated").GlobalKey(globalKey).OnChange(onChange).Element()
					}
					if inFirst.Get(cx) {
						return core.Row(core.Column(field).ID("left"), core.Column().ID("right"))
					}
					return core.Row(core.Column().ID("left"), core.Column(field).ID("right"))
				}))

				originalInput := focusTextInput(t, h, "migrated/input")
				h.Type("!")
				requireTextInputValue(t, h, "migrated/input", "init!")

				inFirst.Set(false)
				h.Settle()
				migratedInput := mustInspectTextInput(t, h, "migrated/input")
				if migratedInput.NodeID != originalInput || h.FocusedNode() != originalInput {
					t.Fatalf("%s GlobalKey migration lost node/focus: orig=%d cur=%d focused=%d",
						kind, originalInput, migratedInput.NodeID, h.FocusedNode())
				}
				requireTextInputValue(t, h, "migrated/input", "init!")
				sendTextInputKey(t, h, "mod-z")
				requireTextInputValue(t, h, "migrated/input", "init")
				requireTextInputHealthy(t, h)
			})
		}
	})

	t.Run("external_state_unmount_remount", func(t *testing.T) {
		t.Parallel()
		external := core.NewTextFieldState("seed")
		mounted := core.NewState(true)
		declared := core.NewState("v1")
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			if !mounted.Get(cx) {
				return core.Div()
			}
			return widgets.TextField(declared.Get(cx)).ID("remount").State(external).
				OnChange(func(_ *core.Cx, next string) { changes = append(changes, next) }).Element()
		}))
		requireTextInputValue(t, h, "remount/input", "v1")
		focusTextInput(t, h, "remount/input")
		h.Type("!")
		if external.PeekText() != "v1!" {
			t.Fatalf("external text before unmount = %q, want v1!", external.PeekText())
		}

		mounted.Set(false)
		h.Settle()
		if external.PeekText() != "v1!" {
			t.Fatalf("unmount cleared external state text: %q", external.PeekText())
		}

		declared.Set("v2")
		mounted.Set(true)
		h.Settle()
		requireTextInputValue(t, h, "remount/input", "v2")
		focusTextInput(t, h, "remount/input")
		h.Type("?")
		requireTextInputValue(t, h, "remount/input", "v2?")
		if !slices.Equal(changes, []string{"v1!", "v2?"}) {
			t.Fatalf("external remount changes = %v, want [v1! v2?]", changes)
		}
		requireTextInputHealthy(t, h)
	})
}

func TestWidgetsIntegrationTextInputFocusRingOwnership(t *testing.T) {
	t.Parallel()
	th := *core.LightTheme()
	th.Focus = core.RGB(0xff00aa)
	th.Background = core.White
	th.Surface = core.White
	th.Border = core.RGB(0xcccccc)

	fieldRef := core.NewRef()
	searchRef := core.NewRef()
	areaRef := core.NewRef()
	h := dev.NewHeadless(
		core.WithTheme(&th, core.Column(
			core.Div(
				widgets.TextField("focus").ID("ring-field").Ref(fieldRef).
					Style(core.NewStyle().Width(240).Build()).
					Leading(core.Div().ID("lead").Style(core.NewStyle().Width(36).Height(18).Build())).
					Trailing(core.Div().ID("trail").Style(core.NewStyle().Width(36).Height(18).Build())).
					Element(),
				widgets.SearchField("query").ID("ring-search").Ref(searchRef).
					Style(core.NewStyle().Width(240).Build()).Element(),
				widgets.TextArea("line one\nline two").ID("ring-area").Ref(areaRef).
					Style(core.NewStyle().Width(240).Padding(10).Build()).Element(),
			).Style(core.NewStyle().Column().Gap(16).Padding(12).Background(core.White).Build()),
		)),
		dev.WithSize(320, 280),
		dev.WithScale(1),
		dev.WithManualClock(),
	)
	t.Cleanup(h.Close)

	assertSingleRootRing := func(id string) {
		t.Helper()
		root := mustInspectTextInputRoot(t, h, id)
		input := mustInspectTextInput(t, h, id+"/input")
		h.Focus(root.NodeID)
		h.Settle()
		if h.FocusedNode() != input.NodeID || !h.FocusVisible() {
			t.Fatalf("%s focus=%d visible=%v, want %d/true", id, h.FocusedNode(), h.FocusVisible(), input.NodeID)
		}
		img, err := h.Screenshot()
		if err != nil {
			t.Fatalf("%s Screenshot: %v", id, err)
		}
		rx0, ry0 := int(root.Bounds.X), int(root.Bounds.Y)
		rx1, ry1 := int(root.Bounds.X+root.Bounds.Width), int(root.Bounds.Y+root.Bounds.Height)
		midY := (ry0 + ry1) / 2
		if !focusRingPixelPresent(img, rx0-4, midY-2, rx0+3, midY+3) {
			t.Fatalf("%s missing left FocusRingWithin edge on root", id)
		}
		if !focusRingPixelPresent(img, rx1-3, midY-2, rx1+4, midY+3) {
			t.Fatalf("%s missing right FocusRingWithin edge on root", id)
		}
		ix0 := int(input.Bounds.X)
		ix1 := int(input.Bounds.X + input.Bounds.Width)
		if focusRingPixelPresent(img, ix0-2, midY-2, ix0+3, midY+3) {
			t.Fatalf("%s painted a duplicate inner focus ring on input left boundary", id)
		}
		if focusRingPixelPresent(img, ix1-3, midY-2, ix1+2, midY+3) {
			t.Fatalf("%s painted a duplicate inner focus ring on input right boundary", id)
		}
	}

	assertSingleRootRing("ring-field")
	assertSingleRootRing("ring-search")
	assertSingleRootRing("ring-area")
	requireTextInputHealthy(t, h)
}

func TestWidgetsIntegrationTextInputReadOnlyBehavior(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"field", "search", "area"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			initial := "alpha beta gamma delta epsilon zeta eta theta iota"
			if kind == "area" {
				initial = strings.Repeat("alpha line\n", 10)
			}
			controller := core.NewScrollController()
			var changes []string
			scrollCallbacks := 0
			outerEscapes := 0
			h := newTextInputHeadless(t, core.Div(core.Func(func(*core.Cx) core.Element {
				onChange := func(_ *core.Cx, next string) { changes = append(changes, next) }
				onScroll := func(*core.Cx, core.ScrollInfo) { scrollCallbacks++ }
				switch kind {
				case "field":
					return widgets.TextField(initial).ID("ro").ReadOnly(true).Clearable(true).
						Style(core.NewStyle().Width(120).Build()).
						ScrollController(controller).OnScroll(onScroll).OnChange(onChange).Element()
				case "search":
					return widgets.SearchField(initial).ID("ro").ReadOnly(true).
						Style(core.NewStyle().Width(120).Build()).
						ScrollController(controller).OnScroll(onScroll).OnChange(onChange).Element()
				default:
					return widgets.TextArea(initial).ID("ro").ReadOnly(true).Rows(2).MaxRows(2).
						Style(core.NewStyle().Width(180).Build()).
						ScrollController(controller).OnScroll(onScroll).OnChange(onChange).Element()
				}
			})).OnKeyDown(func(_ *core.Cx, event core.KeyEvent) bool {
				if event.Key == core.KeyEscape {
					outerEscapes++
				}
				return false
			}))

			assertNoClearButton(t, h, "ro/clear")
			inputID := focusTextInput(t, h, "ro/input")
			if h.FocusedNode() != inputID {
				t.Fatalf("%s read-only failed to receive focus", kind)
			}

			// Selection and copy remain active in ReadOnly mode via keyboard navigation.
			sendTextInputKey(t, h, "mod-a")
			h.Press(core.KeyLeft)
			for range 5 {
				h.Press(core.KeyRight, core.ModifierShift)
			}
			_, caret, anchor, ok := h.FieldTextPath("ro/input")
			if !ok || min(caret, anchor) != 0 || max(caret, anchor) != 5 {
				t.Fatalf("%s read-only selection = (%d,%d) ok=%v, want (0,5)", kind, anchor, caret, ok)
			}
			sendTextInputKey(t, h, "mod-c")
			if got := h.ClipboardData().Text; got != "alpha" {
				t.Fatalf("%s read-only copy = %q, want alpha", kind, got)
			}

			// Scrolling remains active in ReadOnly mode.
			if kind == "area" {
				area := mustInspectTextInput(t, h, "ro/input")
				h.Scroll(area.Bounds.Center().X, area.Bounds.Center().Y, 0, -1000)
				h.Settle()
				before := scrollCallbacks
				h.Scroll(area.Bounds.Center().X, area.Bounds.Center().Y, 0, 40)
				h.Settle()
				if controller.Offset().Y <= 0 || scrollCallbacks <= before {
					t.Fatalf("area read-only scroll failed: offset=%+v callbacks=%d/%d", controller.Offset(), before, scrollCallbacks)
				}
			} else {
				input := mustInspectTextInput(t, h, "ro/input")
				sendTextInputKey(t, h, "mod-a")
				h.Press(core.KeyLeft)
				imgStart, err := h.Screenshot()
				if err != nil {
					t.Fatalf("%s read-only start screenshot: %v", kind, err)
				}
				sendTextInputKey(t, h, "mod-a")
				h.Press(core.KeyRight)
				_, endCaret, _, _ := h.FieldTextPath("ro/input")
				imgEnd, err := h.Screenshot()
				if err != nil {
					t.Fatalf("%s read-only end screenshot: %v", kind, err)
				}
				midX0 := int(input.Bounds.X) + 16
				midX1 := int(input.Bounds.X+input.Bounds.Width) - 16
				midY0 := int(input.Bounds.Y) + 2
				midY1 := int(input.Bounds.Y+input.Bounds.Height) - 2
				if endCaret != len(initial) || regionPixelsEqual(imgStart, imgEnd, midX0, midY0, midX1, midY1) {
					t.Fatalf("%s read-only horizontal scroll did not move visible text: caret=%d want %d", kind, endCaret, len(initial))
				}
			}

			// Edits, paste, semantic set_value, and Search Escape clear are all rejected.
			if err := h.SetClipboardText("paste"); err != nil {
				t.Fatal(err)
			}
			h.Type("Z")
			h.Press(core.KeyBackspace)
			sendTextInputKey(t, h, "mod-v")
			if h.PerformAction("ro/input", "set_value", "mutated") {
				t.Fatalf("%s read-only set_value returned true", kind)
			}
			if kind == "search" {
				h.Press(core.KeyEscape)
				if outerEscapes != 1 {
					t.Fatalf("read-only search Escape did not bubble: %d", outerEscapes)
				}
			}
			requireTextInputValue(t, h, "ro/input", initial)
			if len(changes) != 0 {
				t.Fatalf("%s read-only emitted OnChange: %v", kind, changes)
			}
			requireTextInputHealthy(t, h)
		})
	}
}

func TestWidgetsIntegrationTextInputFieldIntegration(t *testing.T) {
	t.Parallel()
	buildKindInField := func(kind, id, value string, placeholder string, label *string, onChange func(*core.Cx, string)) core.Element {
		switch kind {
		case "field":
			b := widgets.TextField(value).ID(id).Placeholder(placeholder).Clearable(true).OnChange(onChange)
			if label != nil {
				b.Label(*label)
			}
			return b.Element()
		case "search":
			b := widgets.SearchField(value).ID(id).Placeholder(placeholder).OnChange(onChange)
			if label != nil {
				b.Label(*label)
			}
			return b.Element()
		default:
			b := widgets.TextArea(value).ID(id).Placeholder(placeholder).OnChange(onChange)
			if label != nil {
				b.Label(*label)
			}
			return b.Element()
		}
	}

	for _, kind := range []string{"field", "search", "area"} {
		t.Run(kind+"_label_precedence_and_relations", func(t *testing.T) {
			t.Parallel()
			custom, empty := "Custom", ""
			h := newTextInputHeadless(t, core.Column(
				widgets.Field("Email", buildKindInField(kind, "inherit", "", "user@example.com", nil, nil)).Note("helper").Element(),
				widgets.Field("Email", buildKindInField(kind, "own", "", "user@example.com", &custom, nil)).Note("helper").Element(),
				widgets.Field("Email", buildKindInField(kind, "empty", "", "user@example.com", &empty, nil)).Note("helper").Element(),
				widgets.Field("", buildKindInField(kind, "fallback", "", "Fallback hint", nil, nil)).Note("helper").Element(),
			))

			inherited := fieldAX(t, h, "inherit/input")
			fieldAssertRelations(t, inherited, 1, 1, kind+" inherit")
			if inherited.Label != "Email" || inherited.Description != "helper" {
				t.Fatalf("%s inherit label=%q desc=%q, want Email/helper", kind, inherited.Label, inherited.Description)
			}
			own := fieldAX(t, h, "own/input")
			fieldAssertRelations(t, own, 0, 1, kind+" own")
			if own.Label != "Custom" {
				t.Fatalf("%s own label=%q, want Custom", kind, own.Label)
			}
			emptyLabel := fieldAX(t, h, "empty/input")
			fieldAssertRelations(t, emptyLabel, 0, 1, kind+" empty")
			if emptyLabel.Label != "" {
				t.Fatalf("%s explicit empty label=%q, want empty", kind, emptyLabel.Label)
			}
			fallback := fieldAX(t, h, "fallback/input")
			fieldAssertRelations(t, fallback, 0, 1, kind+" fallback")
			if fallback.Label != "Fallback hint" {
				t.Fatalf("%s fallback label=%q, want Fallback hint", kind, fallback.Label)
			}
			requireTextInputHealthy(t, h)
		})

		t.Run(kind+"_state_readonly_no_stickiness_and_disabled_cursor", func(t *testing.T) {
			t.Parallel()
			st := newFieldStates()
			value := core.NewState("abc")
			var changes []string
			outerEscapes := 0
			h := newTextInputHeadless(t, core.Div(core.Func(func(cx *core.Cx) core.Element {
				ctl := buildKindInField(kind, "ctl", value.Get(cx), "Hint", nil, func(_ *core.Cx, next string) {
					changes = append(changes, next)
					value.Set(next)
				})
				return st.field(cx, "Name", ctl).Element()
			})).OnKeyDown(func(_ *core.Cx, event core.KeyEvent) bool {
				if event.Key == core.KeyEscape {
					outerEscapes++
				}
				return false
			}))

			hasClear := kind != "area"
			if hasClear {
				clearBtn := mustInspectTextInput(t, h, "ctl/clear")
				h.SendPointer(core.PointerEvent{
					Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
					Position: clearBtn.Bounds.Center(),
				})
				h.Settle()
				if h.Cursor() != core.CursorPointer {
					t.Fatalf("%s enabled clear cursor = %v, want CursorPointer", kind, h.Cursor())
				}
			}

			st.errText.Set("bad")
			st.required.Set(true)
			st.readOnly.Set(true)
			h.Settle()
			root := mustInspectTextInputRoot(t, h, "ctl")
			if root.Style.BorderColor != core.ColorDanger.Resolve(core.LightTheme()) {
				t.Fatalf("%s Field.Error border = %+v, want danger", kind, root.Style.BorderColor)
			}
			ax := fieldAX(t, h, "ctl/input")
			if !ax.Invalid || !ax.Required || !ax.ReadOnly || ax.Description != "bad" {
				t.Fatalf("%s inherited field state mismatch: %+v", kind, ax)
			}
			if hasClear {
				assertNoClearButton(t, h, "ctl/clear")
			}
			focusTextInput(t, h, "ctl/input")
			h.Type("Z")
			if h.PerformAction("ctl/input", "set_value", "blocked") {
				t.Fatalf("%s Field.ReadOnly allowed set_value", kind)
			}
			if kind == "search" {
				h.Press(core.KeyEscape)
				if outerEscapes != 1 {
					t.Fatalf("search Field.ReadOnly Escape did not bubble: %d", outerEscapes)
				}
			}
			requireTextInputValue(t, h, "ctl/input", "abc")
			if len(changes) != 0 {
				t.Fatalf("%s Field.ReadOnly emitted OnChange: %v", kind, changes)
			}

			// Clearing Field.ReadOnly and Field.Error leaves zero stickiness.
			st.readOnly.Set(false)
			st.errText.Set("")
			st.required.Set(false)
			h.Settle()
			root = mustInspectTextInputRoot(t, h, "ctl")
			if root.Style.BorderColor != core.ColorBorder.Resolve(core.LightTheme()) {
				t.Fatalf("%s cleared border = %+v, want default border", kind, root.Style.BorderColor)
			}
			ax = fieldAX(t, h, "ctl/input")
			if ax.Invalid || ax.Required || ax.ReadOnly {
				t.Fatalf("%s inherited state stuck after clearing: %+v", kind, ax)
			}
			if hasClear {
				mustInspectTextInput(t, h, "ctl/clear")
			}
			focusTextInput(t, h, "ctl/input")
			h.Type("!")
			requireTextInputValue(t, h, "ctl/input", "abc!")
			if !h.PerformAction("ctl/input", "set_value", "ok") {
				t.Fatalf("%s set_value rejected after leaving Field.ReadOnly", kind)
			}
			h.Settle()
			requireTextInputValue(t, h, "ctl/input", "ok")

			// Field.Disabled physically disables subtree and converges clear cursor to CursorDefault.
			st.disabled.Set(true)
			h.Settle()
			if hasClear {
				clearBtn := mustInspectTextInput(t, h, "ctl/clear")
				h.SendPointer(core.PointerEvent{
					Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
					Position: clearBtn.Bounds.Center(),
				})
				h.Settle()
				if h.Cursor() != core.CursorDefault {
					t.Fatalf("%s ancestor-disabled clear cursor = %v, want CursorDefault", kind, h.Cursor())
				}
			}
			if h.PerformAction("ctl/input", "set_value", "disabled") {
				t.Fatalf("%s Field.Disabled allowed set_value", kind)
			}
			requireTextInputValue(t, h, "ctl/input", "ok")
			requireTextInputHealthy(t, h)
		})

		channels := []string{"send_text", "input_semantic_set_value"}
		if kind == "search" {
			channels = append(channels, "search_escape")
		}
		if kind != "area" {
			channels = append(channels, "clear_pointer_down", "clear_semantic_activate")
		}
		for _, channel := range channels {
			t.Run(kind+"_readonly_before_settle_"+channel, func(t *testing.T) {
				t.Parallel()
				ro := core.NewState(false)
				value := core.NewState("abc")
				var changes []string
				outerEscapes := 0
				h := newTextInputHeadless(t, core.Div(core.Func(func(cx *core.Cx) core.Element {
					ctl := buildKindInField(kind, "bs", value.Get(cx), "Hint", nil, func(_ *core.Cx, next string) {
						changes = append(changes, next)
						value.Set(next)
					})
					return widgets.Field("Name", ctl).ReadOnly(ro.Get(cx)).Element()
				})).OnKeyDown(func(_ *core.Cx, event core.KeyEvent) bool {
					if event.Key == core.KeyEscape {
						outerEscapes++
					}
					return false
				}))
				focusTextInput(t, h, "bs/input")
				var clearCenter core.Point
				if kind != "area" {
					clearCenter = mustInspectTextInput(t, h, "bs/clear").Bounds.Center()
				}

				// Flip inherited ReadOnly without settling; dispatch exactly this channel as the first input.
				ro.Set(true)
				switch channel {
				case "send_text":
					h.SendText("x")
				case "search_escape":
					h.SendKey(core.KeyEvent{Key: core.KeyEscape})
				case "clear_pointer_down":
					h.SendPointer(core.PointerEvent{
						Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
						Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
						Position: clearCenter,
					})
				case "clear_semantic_activate":
					if h.PerformAction("bs/clear", "activate", "") {
						t.Fatalf("%s same-frame read-only accepted clear activate", kind)
					}
				case "input_semantic_set_value":
					if h.PerformAction("bs/input", "set_value", "leak") {
						t.Fatalf("%s same-frame read-only accepted set_value", kind)
					}
				}
				h.Settle()
				requireTextInputValue(t, h, "bs/input", "abc")
				if len(changes) != 0 {
					t.Fatalf("%s/%s same-frame read-only leaked OnChange: %v", kind, channel, changes)
				}
				if channel == "search_escape" && outerEscapes != 1 {
					t.Fatalf("search same-frame read-only Escape did not bubble: %d", outerEscapes)
				}
				requireTextInputHealthy(t, h)
			})
		}
	}

	t.Run("clear_field_context_isolates_leading_and_trailing_checkboxes", func(t *testing.T) {
		t.Parallel()
		ro := core.NewState(false)
		value := core.NewState("abc")
		var seenInChange widgets.FieldContext
		leadToggles, trailToggles := 0, 0
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.Field("Host",
				widgets.TextField(value.Get(cx)).ID("tf").
					Leading(widgets.Checkbox(false).ID("lead-cb").Text("L").OnToggle(func(*core.Cx, bool) { leadToggles++ }).Element()).
					Trailing(widgets.Checkbox(false).ID("trail-cb").Text("T").OnToggle(func(*core.Cx, bool) { trailToggles++ }).Element()).
					OnChange(func(ecx *core.Cx, next string) {
						seenInChange = widgets.ReadFieldContext(ecx)
						value.Set(next)
					}).
					Element(),
			).Note("note").Error("bad").Required(true).ReadOnly(ro.Get(cx)).Element()
		}))

		inputAX := fieldAX(t, h, "tf/input")
		fieldAssertRelations(t, inputAX, 1, 1, "tf/input")
		if !inputAX.Invalid || !inputAX.Required {
			t.Fatalf("tf/input missing field invalid/required: %+v", inputAX)
		}
		// Input event callbacks must still see the enclosing FieldContext.
		focusTextInput(t, h, "tf/input")
		h.Type("!")
		if !seenInChange.Invalid || !seenInChange.Required || seenInChange.LabelRef == nil || seenInChange.NoteRef == nil {
			t.Fatalf("input OnChange did not observe enclosing FieldContext: %+v", seenInChange)
		}
		for _, path := range []string{"tf/lead-cb", "tf/trail-cb"} {
			cbAX := fieldAX(t, h, path)
			fieldAssertRelations(t, cbAX, 0, 0, path)
			if cbAX.Invalid || cbAX.Required || cbAX.ReadOnly {
				t.Fatalf("%s leaked FieldContext: %+v", path, cbAX)
			}
		}

		// InheritedReadOnly still flows through ClearFieldContext to nested controls.
		ro.Set(true)
		h.Settle()
		for _, path := range []string{"tf/lead-cb", "tf/trail-cb"} {
			if cbAX := fieldAX(t, h, path); !cbAX.ReadOnly || cbAX.Invalid || cbAX.Required {
				t.Fatalf("%s inherited ReadOnly mismatch: %+v", path, cbAX)
			}
			if err := h.ClickPath(path); err != nil {
				t.Fatalf("ClickPath(%s): %v", path, err)
			}
		}
		if leadToggles != 0 || trailToggles != 0 {
			t.Fatalf("inherited ReadOnly accessories toggled: lead=%d trail=%d", leadToggles, trailToggles)
		}

		ro.Set(false)
		h.Settle()
		if err := h.ClickPath("tf/lead-cb"); err != nil {
			t.Fatal(err)
		}
		if err := h.ClickPath("tf/trail-cb"); err != nil {
			t.Fatal(err)
		}
		if leadToggles != 1 || trailToggles != 1 {
			t.Fatalf("writable accessories failed to toggle: lead=%d trail=%d", leadToggles, trailToggles)
		}
		requireTextInputHealthy(t, h)
	})
}

func TestWidgetsIntegrationTextInputDeclaredActionsLifecycle(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"field", "search", "area"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			mounted := core.NewState(true)
			action := core.NewAction("textinput.declare."+kind, core.Mutate)
			h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
				if !mounted.Get(cx) {
					return core.Div()
				}
				switch kind {
				case "field":
					return widgets.TextField("v").ID("act").Action(action).Element()
				case "search":
					return widgets.SearchField("v").ID("act").Action(action).Element()
				default:
					return widgets.TextArea("v").ID("act").Action(action).Element()
				}
			}))

			hasAction := func(list []dev.ActionInfo, name string) bool {
				for _, item := range list {
					if item.Name == name && item.Capability == core.Mutate {
						return true
					}
				}
				return false
			}
			if !hasAction(h.Actions(), action.Name()) {
				t.Fatalf("%s mounted action %q missing from Actions(): %+v", kind, action.Name(), h.Actions())
			}
			mounted.Set(false)
			h.Settle()
			if hasAction(h.Actions(), action.Name()) {
				t.Fatalf("%s unmounted action %q remained in Actions(): %+v", kind, action.Name(), h.Actions())
			}
			requireTextInputHealthy(t, h)
		})
	}
}

func TestWidgetsIntegrationTextInputIncrementalOracle(t *testing.T) {
	t.Parallel()
	st := newFieldStates()
	value := core.NewState("alpha")
	query := core.NewState("beta")
	notes := core.NewState("one\ntwo")
	showAccessory := core.NewState(true)
	inLeft := core.NewState(true)
	gk := core.NewGlobalKey()
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		var lead core.Element
		if showAccessory.Get(cx) {
			lead = core.Text("L")
		}
		tf := st.field(cx, "Field", widgets.TextField(value.Get(cx)).ID("ora-field").Clearable(true).
			Leading(lead).GlobalKey(gk).
			OnChange(func(_ *core.Cx, next string) { value.Set(next) }).Element()).Element()
		sf := st.field(cx, "Search", widgets.SearchField(query.Get(cx)).ID("ora-search").
			OnChange(func(_ *core.Cx, next string) { query.Set(next) }).Element()).Element()
		ta := st.field(cx, "Notes", widgets.TextArea(notes.Get(cx)).ID("ora-area").Rows(2).MaxRows(4).
			OnChange(func(_ *core.Cx, next string) { notes.Set(next) }).Element()).Element()
		if inLeft.Get(cx) {
			return core.Column(core.Row(tf, core.Div()), sf, ta)
		}
		return core.Column(core.Row(core.Div(), tf), sf, ta)
	}), dev.WithVerifyIncremental(true))

	steps := []func(){
		func() {
			if !h.PerformAction("ora-field", "focus", "") {
				t.Fatal("oracle PerformAction(ora-field, focus) returned false")
			}
		},
		func() {
			input := mustInspectTextInput(t, h, "ora-field/input")
			if h.FocusedNode() != input.NodeID {
				t.Fatalf("oracle focus landed on %d, want %d", h.FocusedNode(), input.NodeID)
			}
			h.Type("!")
		},
		func() {
			requireTextInputValue(t, h, "ora-field/input", "alpha!")
			showAccessory.Set(false)
		},
		func() { st.errText.Set("bad"); st.required.Set(true) },
		func() { st.readOnly.Set(true) },
		func() { inLeft.Set(false) },
		func() { st.readOnly.Set(false); st.errText.Set(""); showAccessory.Set(true) },
		func() {
			if !h.PerformAction("ora-search/clear", "activate", "") {
				t.Fatal("oracle PerformAction(ora-search/clear, activate) returned false")
			}
		},
		func() {
			requireTextInputValue(t, h, "ora-search/input", "")
			focusTextInput(t, h, "ora-area/input")
			h.SendPreedit("ni", 2)
		},
		func() {
			ime, ok := h.IMEState()
			if !ok || !ime.Active || ime.Session == 0 || ime.Preedit != "ni" {
				t.Fatalf("oracle preedit IME state = %+v ok=%v, want active preedit", ime, ok)
			}
			h.SendIMECommit(dev.IMECommit{Session: ime.Session, FromComposition: true, Text: "好"})
		},
		func() {
			want := "one\ntwo好"
			text, caret, anchor, ok := h.FieldTextPath("ora-area/input")
			if !ok || text != want || caret != len(want) || anchor != len(want) {
				t.Fatalf("oracle area after IME commit = %q (%d,%d) ok=%v, want %q (%d,%d)",
					text, anchor, caret, ok, want, len(want), len(want))
			}
			st.disabled.Set(true)
		},
		func() { st.disabled.Set(false) },
	}
	for i, step := range steps {
		step()
		h.Settle()
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("oracle step %d: VerifyIncremental: %v", i, err)
		}
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("oracle unexpected errors: %v", errs)
	}
}

func TestWidgetsIntegrationTextInputCommonBuilderChains(t *testing.T) {
	t.Parallel()
	newRef := core.NewRef
	onChange := func(*core.Cx, string) {}
	onSelection := func(*core.Cx, core.TextSelection) {}
	onEditEnd := func(*core.Cx, core.EditEndEvent) {}
	onPaste := func(*core.Cx, core.PasteEvent) bool { return false }
	onSubmit := func(*core.Cx) {}
	onScroll := func(*core.Cx, core.ScrollInfo) {}
	style := core.NewStyle().Margin(1).Build()
	h := newTextInputHeadless(t, core.Column(
		widgets.TextField("").State(core.NewTextFieldState("")).Placeholder("Field").Label("Field").
			Disabled(false).ReadOnly(false).Invalid(true).InputFilter(nil).
			OnChange(onChange).OnSelectionChange(onSelection).OnEditEnd(onEditEnd).OnPaste(onPaste).
			OnSubmit(onSubmit).Action(core.NewAction("field.submit", core.Mutate)).
			ScrollController(core.NewScrollController()).OnScroll(onScroll).ScrollChain(core.ScrollChainPropagate).
			Leading(core.Text("L")).Trailing(core.Text("T")).Clearable(true).
			Style(style).Paint(core.PaintBindings{}).Ref(newRef()).Private().ID("chain-field").
			ScopeID("field-scope").Key("field").GlobalKey(core.NewGlobalKey()).Element(),
		widgets.SearchField("").State(core.NewTextFieldState("")).Placeholder("Search").Label("Search").
			Disabled(false).ReadOnly(false).Invalid(true).InputFilter(nil).
			OnChange(onChange).OnSelectionChange(onSelection).OnEditEnd(onEditEnd).OnPaste(onPaste).
			OnSubmit(onSubmit).Action(core.NewAction("search.submit", core.Mutate)).
			ScrollController(core.NewScrollController()).OnScroll(onScroll).ScrollChain(core.ScrollChainPropagate).
			Style(style).Paint(core.PaintBindings{}).Ref(newRef()).Private().ID("chain-search").
			ScopeID("search-scope").Key("search").GlobalKey(core.NewGlobalKey()).Element(),
		widgets.TextArea("").State(core.NewTextFieldState("")).Placeholder("Area").Label("Area").
			Disabled(false).ReadOnly(false).Invalid(true).InputFilter(nil).
			OnChange(onChange).OnSelectionChange(onSelection).OnEditEnd(onEditEnd).OnPaste(onPaste).
			OnSubmit(onSubmit).Action(core.NewAction("area.submit", core.Mutate)).
			ScrollController(core.NewScrollController()).OnScroll(onScroll).ScrollChain(core.ScrollChainPropagate).
			Rows(2).MaxRows(3).AcceptsTab(true).
			Style(style).Paint(core.PaintBindings{}).Ref(newRef()).Private().ID("chain-area").
			ScopeID("area-scope").Key("area").GlobalKey(core.NewGlobalKey()).Element(),
		widgets.PasswordField("").State(core.NewTextFieldState("")).Placeholder("Password").Label("Password").
			Disabled(false).ReadOnly(false).Invalid(true).InputFilter(nil).
			OnChange(onChange).OnSelectionChange(onSelection).OnEditEnd(onEditEnd).OnPaste(onPaste).
			OnSubmit(onSubmit).Action(core.NewAction("password.submit", core.Mutate)).
			ScrollController(core.NewScrollController()).OnScroll(onScroll).ScrollChain(core.ScrollChainPropagate).
			RevealToggle(true).
			Style(style).Paint(core.PaintBindings{}).Ref(newRef()).Private().ID("chain-password").
			ScopeID("password-scope").Key("password").GlobalKey(core.NewGlobalKey()).Element(),
		widgets.NumberField(0).State(core.NewTextFieldState("")).Label("Number").
			Disabled(false).ReadOnly(false).Invalid(true).InputFilter(nil).
			OnChange(func(*core.Cx, float64) {}).OnSelectionChange(onSelection).OnEditEnd(onEditEnd).OnPaste(onPaste).
			OnSubmit(onSubmit).Action(core.NewAction("number.submit", core.Mutate)).
			ScrollController(core.NewScrollController()).OnScroll(onScroll).ScrollChain(core.ScrollChainPropagate).
			Min(0).Max(100).Step(1).Precision(2).Locale(core.Locale{RegionalFormat: "en-US"}).
			Style(style).Paint(core.PaintBindings{}).Ref(newRef()).Private().ID("chain-number").
			ScopeID("number-scope").Key("number").GlobalKey(core.NewGlobalKey()).Element(),
	))
	for _, rootPath := range []string{
		"field-scope/chain-field",
		"search-scope/chain-search",
		"area-scope/chain-area",
		"password-scope/chain-password",
		"number-scope/chain-number",
	} {
		mustInspectTextInputRoot(t, h, rootPath)
		semantic, ok := h.Find(rootPath + "/input")
		if !ok || !semantic.Invalid() || !semantic.Private() {
			t.Fatalf("common chain semantic %q = %+v ok=%v", rootPath+"/input", semantic, ok)
		}
	}
	requireTextInputHealthy(t, h)
}

func TestWidgetsIntegrationPasswordAndNumberFieldSwapAndFieldContext(t *testing.T) {
	t.Parallel()
	kind := core.NewState(0) // 0: PasswordField, 1: TextField, 2: NumberField
	pw := core.NewState("secret")
	tf := core.NewState("public")
	num := core.NewState(42.0)
	var pwFC, numFC widgets.FieldContext

	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		var child core.Element
		switch kind.Get(cx) {
		case 0:
			child = widgets.PasswordField(pw.Get(cx)).ID("swap").
				OnChange(func(ecx *core.Cx, next string) {
					pwFC = widgets.ReadFieldContext(ecx)
					pw.Set(next)
				}).Element()
		case 1:
			child = widgets.TextField(tf.Get(cx)).ID("swap").
				OnChange(func(_ *core.Cx, next string) { tf.Set(next) }).Element()
		default:
			child = widgets.NumberField(num.Get(cx)).ID("swap").
				OnChange(func(ecx *core.Cx, next float64) {
					numFC = widgets.ReadFieldContext(ecx)
					num.Set(next)
				}).Element()
		}
		return widgets.Field("Dynamic", child).Note("note").Error("bad").Required(true).Element()
	}))

	// Edit PasswordField inside Field -> callback sees FieldContext.
	mustInspectTextInputRoot(t, h, "swap")
	focusTextInput(t, h, "swap/input")
	h.Type("!")
	if pw.Peek() != "secret!" || !pwFC.Invalid || !pwFC.Required || pwFC.LabelRef == nil || pwFC.NoteRef == nil {
		t.Fatalf("PasswordField FieldContext mismatch: pw=%q fc=%+v", pw.Peek(), pwFC)
	}

	// Swap to TextField -> Undo must never leak secret.
	kind.Set(1)
	h.Settle()
	focusTextInput(t, h, "swap/input")
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "swap/input", "public")

	// Swap to NumberField -> clean steady state & callback sees FieldContext.
	kind.Set(2)
	h.Settle()
	mustInspectTextInputRoot(t, h, "swap")
	focusTextInput(t, h, "swap/input")
	h.Press(core.KeyUp)
	if num.Peek() != 43 || !numFC.Invalid || !numFC.Required || numFC.LabelRef == nil || numFC.NoteRef == nil {
		t.Fatalf("NumberField FieldContext mismatch: num=%v fc=%+v", num.Peek(), numFC)
	}
	requireTextInputHealthy(t, h)
}

type slotIdentityComp struct {
	mounts *int
}

func (c *slotIdentityComp) OnMount(*core.Cx) { *c.mounts++ }
func (c *slotIdentityComp) Build(*core.Cx) core.Element {
	return core.Text("MountedSlot")
}

func TestSingleSlotContractAndMultiChildPreservation(t *testing.T) {
	t.Parallel()

	// 1. All single-slot widgets accept empty single-slot subtrees (When(false,...)) cleanly
	// and deterministically surface errMultiElementInSingleSlot for Fragment(a, b).
	multi := core.Fragment(core.Text("A"), core.Text("B"))
	empty := core.When(false, core.Text("None"))

	hEmpty := dev.NewHeadless(
		core.Column(
			widgets.Badged(empty, widgets.Badge()).Element(),
			widgets.GroupBox("G").HeaderTrailing(empty).Element(),
			widgets.Button("B").Leading(empty).Content(empty).Element(),
			widgets.IconButton(empty, "Icon").Element(),
			widgets.RadioGroup("a", widgets.Radio("a").Content(empty).Text("A").Element()).Element(),
			widgets.TextField("a").Leading(empty).Trailing(empty).Element(),
			widgets.WithStrings(widgets.StringSet{}, empty),
		),
		dev.WithSize(200, 200),
		dev.WithVerifyIncremental(true),
	)
	t.Cleanup(hEmpty.Close)
	if len(hEmpty.Errors()) != 0 {
		t.Fatalf("empty single slots reported unexpected errors: %v", hEmpty.Errors())
	}

	multiCases := []struct {
		name string
		el   core.Element
	}{
		{"Badged.target", widgets.Badged(multi, widgets.Badge()).Element()},
		{"GroupBox.HeaderTrailing", widgets.GroupBox("G").HeaderTrailing(multi).Element()},
		{"Button.Leading", widgets.Button("B").Leading(multi).Element()},
		{"Button.Content", widgets.Button("B").Content(multi).Element()},
		{"IconButton.icon", widgets.IconButton(multi, "I").Element()},
		{"Radio.Content", widgets.RadioGroup("a", widgets.Radio("a").Content(multi).Element()).Element()},
		{"TextField.Leading", widgets.TextField("a").Leading(multi).Element()},
		{"TextField.Trailing", widgets.TextField("a").Trailing(multi).Element()},
		{"WithStrings.child", widgets.WithStrings(widgets.StringSet{}, multi)},
	}
	for _, tc := range multiCases {
		t.Run("multi_root_"+tc.name, func(t *testing.T) {
			t.Parallel()
			var caught error
			h := dev.NewHeadless(
				core.ErrorBoundary(
					func(*core.Cx) core.Element { return tc.el },
					func(err error, _ func()) core.Element {
						caught = err
						return core.Text("fallback")
					},
				),
				dev.WithSize(200, 120),
			)
			defer h.Close()
			if caught == nil || !strings.Contains(caught.Error(), "multi-element control flow") {
				t.Fatalf("%s caught = %v, want multi-element control flow error", tc.name, caught)
			}
		})
	}

	// 2. All 3 multi-child containers (Card, GroupBox, RadioGroup) preserve nil / When(cond) slotIndex
	// so toggling an earlier optional child NEVER remounts a following stateful component!
	showOpt := core.NewState(false)
	cardMounts, gbMounts, rgMounts := 0, 0, 0
	hMulti := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			show := showOpt.Get(cx)
			return core.Column(
				widgets.Card(
					core.When(show, core.Text("OptCard")),
					core.Mount(func(*core.InitContext) *slotIdentityComp { return &slotIdentityComp{mounts: &cardMounts} }),
				).Element(),
				widgets.GroupBox("GB",
					core.When(show, core.Text("OptGB")),
					core.Mount(func(*core.InitContext) *slotIdentityComp { return &slotIdentityComp{mounts: &gbMounts} }),
				).Element(),
				widgets.RadioGroup("a",
					core.When(show, widgets.Radio("opt").Text("OptRadio").Element()),
					core.Mount(func(*core.InitContext) *slotIdentityComp { return &slotIdentityComp{mounts: &rgMounts} }),
				).Element(),
			)
		}),
		dev.WithSize(260, 260),
		dev.WithVerifyIncremental(true),
	)
	t.Cleanup(hMulti.Close)

	showOpt.Set(true)
	hMulti.Frame()
	showOpt.Set(false)
	hMulti.Frame()
	if cardMounts != 1 || gbMounts != 1 || rgMounts != 1 {
		t.Fatalf("multi-child containers failed to preserve slotIndex: card=%d gb=%d rg=%d, want 1/1/1",
			cardMounts, gbMounts, rgMounts)
	}
	if err := hMulti.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestNilReceiversSnapshotFreezeAnonIDsAndOracleParity(t *testing.T) {
	t.Parallel()

	// 1. All 12 configurable builders must be nil-receiver safe across every method and return nil from Element().
	var (
		nilSep    *widgets.SeparatorElement
		nilBadge  *widgets.BadgeElement
		nilBadged *widgets.BadgedElement
		nilCard   *widgets.CardElement
		nilGB     *widgets.GroupBoxElement
		nilBtn    *widgets.ButtonElement
		nilCB     *widgets.CheckboxElement
		nilSW     *widgets.SwitchElement
		nilRG     *widgets.RadioGroupElement[string]
		nilRad    *widgets.RadioElement[string]
		nilPB     *widgets.ProgressBarElement
		nilSpin   *widgets.SpinnerElement
	)
	gk := core.NewGlobalKey()
	st := core.NewStyle().Opacity(1).Build()
	pb := core.PaintBindings{}
	ref := core.NewRef()
	ps := core.PartStyle{}

	if nilSep.Vertical().Orientation(widgets.SeparatorVertical).Semantic(true).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil SeparatorElement must return nil")
	}
	if nilBadge.Tone(widgets.BadgeAccent).Max(9).ShowZero(true).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil BadgeElement must return nil")
	}
	if nilBadged.Placement(widgets.BadgeBottomStart).Offset(1, 2).
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil BadgedElement must return nil")
	}
	if nilCard.Child(core.Text("x")).Elevated(true).Interactive(true).OnClick(nil).Action(nil).Disabled(true).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil CardElement must return nil")
	}
	if nilGB.Variant(widgets.GroupBoxFilled).Description("d").HeaderTrailing(nil).Footer("f").Child(nil).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil GroupBoxElement must return nil")
	}
	if nilBtn.Leading(nil).Content(nil).Primary().Subtle().Destructive().Loading(true).Disabled(true).Checked(true).
		OnClick(nil).OnToggle(nil).Action(nil).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil ButtonElement must return nil")
	}
	if nilCB.Text("t").Indeterminate(true).Wrap(1).OnToggle(nil).Action(nil).Disabled(true).ReadOnly(true).Invalid(true).
		Label("x").BoxStyle(ps).
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil CheckboxElement must return nil")
	}
	if nilSW.Text("t").Wrap(1).OnToggle(nil).Action(nil).Disabled(true).ReadOnly(true).Invalid(true).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil SwitchElement must return nil")
	}
	if nilRG.Child(nil).OnSelect(nil).Action(nil).Disabled(true).ReadOnly(true).Invalid(true).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil RadioGroupElement must return nil")
	}
	if nilRad.Text("t").Content(nil).Wrap(1).Disabled(true).Label("x").CircleStyle(ps).
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil RadioElement must return nil")
	}
	if nilPB.Indeterminate().Color(core.ColorAccent).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil ProgressBarElement must return nil")
	}
	if nilSpin.Size(16).Color(core.ColorAccent).Label("x").
		Style(st).Paint(pb).Ref(ref).Private().ID("x").ScopeID("s").Key("k").GlobalKey(gk).Element() != nil {
		t.Fatal("nil SpinnerElement must return nil")
	}

	// 2. Snapshot freeze: mutating a builder AFTER calling .Element() must NOT affect the frozen element!
	btnBuilder := widgets.Button("FrozenLabel").ID("frozen-btn")
	frozenBtn := btnBuilder.Element()
	btnBuilder.Label("MutatedLater").Disabled(true).Style(core.NewStyle().Opacity(0.1).Build())

	cardBuilder := widgets.Card(core.Text("First")).ID("frozen-card").Label("FrozenCard")
	frozenCard := cardBuilder.Element()
	cardBuilder.Child(core.Text("AddedLater")).Label("MutatedCard")

	// 3. Anonymous sibling widgets must have ZERO internal fixed IDs (0 duplicate-id errors) & pass Oracle!
	h := dev.NewHeadless(
		core.Column(
			frozenBtn,
			frozenCard,
			widgets.SectionHeader("H"),
			widgets.SectionHeader("H"),
			widgets.Separator().Element(),
			widgets.Separator().Element(),
			widgets.Badge().Element(),
			widgets.BadgeCount(3).Element(),
			widgets.BadgeText("Tag").Element(),
			widgets.Badged(widgets.Button("B1").Element(), widgets.BadgeCount(1)).Element(),
			widgets.Badged(widgets.Button("B2").Element(), widgets.BadgeCount(2)).Element(),
			widgets.Card(core.Text("C1")).Element(),
			widgets.Card(core.Text("C2")).Element(),
			widgets.GroupBox("G1", core.Text("A")).Element(),
			widgets.GroupBox("G2", core.Text("B")).Element(),
			widgets.Checkbox(true).Text("CB1").Element(),
			widgets.Checkbox(false).Text("CB2").Element(),
			widgets.Switch(true).Text("SW1").Element(),
			widgets.Switch(false).Text("SW2").Element(),
			widgets.RadioGroup("a",
				widgets.Radio("a").Text("R1").Element(),
				widgets.Radio("b").Text("R2").Element(),
			).Element(),
			widgets.RadioGroup("x",
				widgets.Radio("x").Text("R3").Element(),
				widgets.Radio("y").Text("R4").Element(),
			).Element(),
			widgets.ProgressBar(0.4).Element(),
			widgets.ProgressBar(0.8).Element(),
			widgets.Spinner().Element(),
			widgets.Spinner().Element(),
		),
		dev.WithSize(360, 640),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	if len(h.Errors()) != 0 {
		t.Fatalf("anonymous widget siblings reported errors (possible duplicate internal ID): %v", h.Errors())
	}
	fb, ok := h.SemanticTree().Find("frozen-btn")
	if !ok || fb.Label() != "FrozenLabel" || fb.Disabled() {
		t.Fatalf("Button snapshot not frozen: ok=%v label=%q disabled=%v", ok, fb.Label(), fb.Disabled())
	}
	fc, ok := h.SemanticTree().Find("frozen-card")
	if !ok || fc.Label() != "FrozenCard" {
		t.Fatalf("Card snapshot not frozen: ok=%v label=%q", ok, fc.Label())
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTextScaleControlMetricsAndNoDoubleFontScale(t *testing.T) {
	t.Parallel()

	h := dev.NewHeadless(
		core.Column(
			core.WithControlSize(core.ControlSizeCompact, core.Row(
				widgets.Button("C").ID("ts-btn-c").Element(),
				widgets.Checkbox(false).ID("ts-cb-c").Element(),
				widgets.Spinner().ID("ts-sp-c").Element(),
			)),
			core.WithControlSize(core.ControlSizeRegular, core.Row(
				widgets.Button("Regular").ID("ts-btn-r").ScopeID("tsbr").Element(),
				widgets.Checkbox(false).ID("ts-cb-r").ScopeID("tscbr").Text("CB").Element(),
				widgets.Switch(false).ID("ts-sw-r").ScopeID("tsswr").Text("SW").Element(),
				widgets.RadioGroup("a",
					widgets.Radio("a").ID("ts-rad-r").ScopeID("tsradr").Text("RD").Element(),
				).Element(),
				widgets.Spinner().ID("ts-sp-r").Element(),
				widgets.BadgeCount(5).ID("ts-badge-cnt").Element(),
				widgets.BadgeText("Hi").ID("ts-badge-txt").Element(),
			)),
			core.WithControlSize(core.ControlSizeLarge, core.Row(
				widgets.Button("L").ID("ts-btn-l").Element(),
				widgets.Checkbox(false).ID("ts-cb-l").Element(),
				widgets.Spinner().ID("ts-sp-l").Element(),
			)),
		),
		dev.WithSize(640, 420),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	assertHeight := func(stage, id string, want float32) {
		t.Helper()
		info, err := dev.Inspect(h, id)
		if err != nil {
			t.Fatalf("%s Inspect(%s): %v", stage, id, err)
		}
		if info.Bounds.Height != want {
			t.Fatalf("%s %s height = %v, want %v", stage, id, info.Bounds.Height, want)
		}
	}
	assertTextSize := func(stage, path string, want float32) {
		t.Helper()
		info, err := dev.InspectPath(h, path)
		if err != nil {
			t.Fatalf("%s InspectPath(%s): %v", stage, path, err)
		}
		if info.Text == nil || math.Abs(float64(info.Text.FontSize-want)) > 1e-3 {
			t.Fatalf("%s %s Text.FontSize = %+v, want %v", stage, path, info.Text, want)
		}
	}

	// Baseline TextScale == 1.0.
	assertHeight("scale=1.0", "ts-btn-c", 24)
	assertHeight("scale=1.0", "ts-btn-r", 30)
	assertHeight("scale=1.0", "ts-btn-l", 38)
	assertHeight("scale=1.0", "ts-cb-c", 18)
	assertHeight("scale=1.0", "ts-cb-r", 20)
	assertHeight("scale=1.0", "ts-cb-l", 24)
	assertHeight("scale=1.0", "ts-sw-r", 20)
	assertHeight("scale=1.0", "ts-rad-r", 20)
	assertHeight("scale=1.0", "ts-sp-c", 12)
	assertHeight("scale=1.0", "ts-sp-r", 14)
	assertHeight("scale=1.0", "ts-sp-l", 16)
	assertHeight("scale=1.0", "ts-badge-cnt", 18)
	assertHeight("scale=1.0", "ts-badge-txt", 18)
	assertTextSize("scale=1.0", "tsbr/~text[0]", 14)
	assertTextSize("scale=1.0", "tscbr/~text[0]", 14)
	assertTextSize("scale=1.0", "tsswr/~text[0]", 14)
	assertTextSize("scale=1.0", "tsradr/~text[0]", 14)

	// Raise TextScale to 1.5: heights/spinners/badges scale by round(base * 1.5),
	// while text FontSize scales ONCE (14 * 1.5 = 21, never double-scaled to 31.5).
	h.SetSystemPreferences(core.SystemPreferences{TextScale: 1.5})
	h.Frame()
	assertHeight("scale=1.5", "ts-btn-c", 36)
	assertHeight("scale=1.5", "ts-btn-r", 45)
	assertHeight("scale=1.5", "ts-btn-l", 57)
	assertHeight("scale=1.5", "ts-cb-c", 27)
	assertHeight("scale=1.5", "ts-cb-r", 30)
	assertHeight("scale=1.5", "ts-cb-l", 36)
	assertHeight("scale=1.5", "ts-sw-r", 30)
	assertHeight("scale=1.5", "ts-rad-r", 30)
	assertHeight("scale=1.5", "ts-sp-c", 18)
	assertHeight("scale=1.5", "ts-sp-r", 21)
	assertHeight("scale=1.5", "ts-sp-l", 24)
	assertHeight("scale=1.5", "ts-badge-cnt", 27)
	assertHeight("scale=1.5", "ts-badge-txt", 27)
	assertTextSize("scale=1.5", "tsbr/~text[0]", 21)
	assertTextSize("scale=1.5", "tscbr/~text[0]", 21)
	assertTextSize("scale=1.5", "tsswr/~text[0]", 21)
	assertTextSize("scale=1.5", "tsradr/~text[0]", 21)
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("scale=1.5 VerifyIncremental: %v", err)
	}

	// Lower TextScale to 0.75: control heights floor at scale=1.0 (max(1, textScale)),
	// while text FontSize scales down cleanly to 14 * 0.75 = 10.5.
	h.SetSystemPreferences(core.SystemPreferences{TextScale: 0.75})
	h.Frame()
	assertHeight("scale=0.75", "ts-btn-r", 30)
	assertHeight("scale=0.75", "ts-cb-r", 20)
	assertHeight("scale=0.75", "ts-sp-r", 14)
	assertHeight("scale=0.75", "ts-badge-cnt", 18)
	assertTextSize("scale=0.75", "tsbr/~text[0]", 10.5)
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("scale=0.75 VerifyIncremental: %v", err)
	}

	// D4675: App.SetTextScaleRange clamps effective logical TextScale exposed via
	// Cx.TextScale / PreferenceSources().TextScale (1.2) in lockstep with core text
	// layout while App.SystemPreferences().TextScale preserves raw OS reading (1.5).
	h.SetSystemPreferences(core.SystemPreferences{TextScale: 1.5})
	h.App().SetTextScaleRange(0.5, 1.2)
	h.Frame()
	if got := h.App().SystemPreferences().TextScale; got != 1.5 {
		t.Fatalf("SetTextScaleRange mutated raw SystemPreferences().TextScale = %v, want 1.5", got)
	}
	if got := h.App().PreferenceSources().TextScale.Peek(); got != 1.2 {
		t.Fatalf("PreferenceSources().TextScale = %v, want clamped 1.2", got)
	}
	assertHeight("range=1.2", "ts-btn-r", 36)
	assertHeight("range=1.2", "ts-cb-r", 24)
	assertHeight("range=1.2", "ts-sw-r", 24)
	assertHeight("range=1.2", "ts-rad-r", 24)
	assertHeight("range=1.2", "ts-sp-r", 17)
	assertHeight("range=1.2", "ts-badge-cnt", 22)
	assertHeight("range=1.2", "ts-badge-txt", 22)
	assertTextSize("range=1.2", "tsbr/~text[0]", 16.8)
	assertTextSize("range=1.2", "tscbr/~text[0]", 16.8)
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("range=1.2 VerifyIncremental: %v", err)
	}
}
