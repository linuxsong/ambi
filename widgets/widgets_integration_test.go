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
	))
	for _, path := range []string{"field-scope/chain-field/input", "search-scope/chain-search/input", "area-scope/chain-area/input"} {
		semantic, ok := h.Find(path)
		if !ok || !semantic.Invalid() || !semantic.Private() {
			t.Fatalf("common chain semantic %q = %+v ok=%v", path, semantic, ok)
		}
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

	// 1. All 6 single-slot widgets accept empty single-slot subtrees (When(false,...)) cleanly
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
