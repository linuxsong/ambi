package widgets_test

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestInfoBarSeveritiesActionsSemanticsAndLayout(t *testing.T) {
	t.Parallel()

	t.Run("severities_roles_live_politeness_and_fallback", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Column(
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-info").ScopeID("s-info").Title("Info").Message("Neutral detail").Element(),
				widgets.InfoBar(widgets.InfoBarSuccess).ID("ib-ok").ScopeID("s-ok").Title("Saved").Message("Changes persisted").Element(),
				widgets.InfoBar(widgets.InfoBarWarning).ID("ib-warn").ScopeID("s-warn").Title("Caution").Message("Disk almost full").Element(),
				widgets.InfoBar(widgets.InfoBarError).ID("ib-err").ScopeID("s-err").Title("Error").Message("Sync failed").Element(),
				widgets.InfoBar(widgets.InfoBarSeverity(99)).ID("ib-unk").ScopeID("s-unk").Title("Unknown").Message("Normalized to info").Element(),
			),
			dev.WithSize(420, 340),
		)
		defer h.Close()

		// Rasterize all four severity glyphs offscreen so vector paint callbacks execute cleanly.
		shot, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot severities: %v", err)
		}

		th := core.LightTheme()
		surfaceBg := th.Surface.Resolve(th)
		cases := []struct {
			name       string
			path       string
			stripePath string
			glyphPath  string
			wantRole   core.SemanticRole
			wantLive   core.LivePoliteness
			wantColor  core.ResolvedColor
		}{
			{"info", "s-info/ib-info", "s-info/~div[0]", "s-info/ib-info/~canvas[0]", core.RoleStatus, core.LivePolite, th.Accent.Resolve(th)},
			{"success", "s-ok/ib-ok", "s-ok/~div[0]", "s-ok/ib-ok/~canvas[0]", core.RoleStatus, core.LivePolite, th.Success.Resolve(th)},
			{"warning", "s-warn/ib-warn", "s-warn/~div[0]", "s-warn/ib-warn/~canvas[0]", core.RoleStatus, core.LivePolite, th.Warning.Resolve(th)},
			{"error", "s-err/ib-err", "s-err/~div[0]", "s-err/ib-err/~canvas[0]", core.RoleAlert, core.LiveAssertive, th.Danger.Resolve(th)},
			{"unknown", "s-unk/ib-unk", "s-unk/~div[0]", "s-unk/ib-unk/~canvas[0]", core.RoleStatus, core.LivePolite, th.Accent.Resolve(th)},
		}
		masks := make([][]bool, len(cases))
		peaks := make([]core.ResolvedColor, len(cases))
		for i, tc := range cases {
			sem, ok := h.SemanticTree().Find(tc.path)
			if !ok {
				t.Fatalf("missing InfoBar %s in SemanticTree", tc.path)
			}
			if sem.Role() != tc.wantRole || sem.Live() != tc.wantLive {
				t.Fatalf("%s sem = (role=%q live=%v), want (%q, %v)", tc.path, sem.Role(), sem.Live(), tc.wantRole, tc.wantLive)
			}
			stripeInfo, err := dev.InspectPath(h, tc.stripePath)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", tc.stripePath, err)
			}
			if stripeInfo.Style.Background != tc.wantColor {
				t.Fatalf("%s stripe color = %+v, want %+v", tc.path, stripeInfo.Style.Background, tc.wantColor)
			}
			glyphInfo, err := dev.InspectPath(h, tc.glyphPath)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", tc.glyphPath, err)
			}
			mask, peak, ink := cropInkMaskAndPeakColor(shot, glyphInfo.Bounds, surfaceBg)
			if ink == 0 {
				t.Fatalf("%s severity glyph drew zero ink pixels", tc.name)
			}
			if d := colorDistance(peak, tc.wantColor); d > 0.35 {
				t.Fatalf("%s glyph foreground color %+v diverges from theme accent %+v (dist=%.3f)", tc.name, peak, tc.wantColor, d)
			}
			masks[i] = mask
			peaks[i] = peak
		}
		// Distinct pixel signatures across the 4 primary severities; unknown normalizes identically to info.
		for i := range 4 {
			for j := i + 1; j < 4; j++ {
				if diff := inkMaskDiffCount(masks[i], masks[j]); diff < 6 {
					t.Fatalf("severity glyphs %s and %s lack distinct shapes: pixel mask diff=%d", cases[i].name, cases[j].name, diff)
				}
				if colorDistance(peaks[i], peaks[j]) < 0.2 {
					t.Fatalf("severity glyphs %s and %s colors too similar: %+v vs %+v", cases[i].name, cases[j].name, peaks[i], peaks[j])
				}
			}
		}
		if diff := inkMaskDiffCount(masks[0], masks[4]); diff != 0 {
			t.Fatalf("unknown severity glyph diverged from informational: mask diff=%d", diff)
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("label_priority_and_empty_suppression", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Column(
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-explicit").
					Title("Title").Message("Message").Label("Explicit Label").Element(),
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-suppressed").
					Title("Hidden Title").Message("Hidden Message").Label("").Element(),
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-title").
					Title("Title Wins").Message("Message Second").Element(),
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-msg").
					Message("Message Fallback").Element(),
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-empty").Element(),
			),
			dev.WithSize(420, 300),
		)
		defer h.Close()

		want := map[string]string{
			"ib-explicit":   "Explicit Label",
			"ib-suppressed": "",
			"ib-title":      "Title Wins",
			"ib-msg":        "Message Fallback",
			"ib-empty":      "",
		}
		for id, wantLabel := range want {
			sem, ok := h.SemanticTree().Find(id)
			if !ok {
				t.Fatalf("missing %s", id)
			}
			if sem.Label() != wantLabel {
				t.Fatalf("%s label = %q, want %q", id, sem.Label(), wantLabel)
			}
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("action_button_mutex_close_strings_escape_and_disabled", func(t *testing.T) {
		t.Parallel()
		actRetry := core.NewAction("infobar.retry", core.Interact)
		var events []string
		app := core.NewApp()
		app.On(actRetry.Handle(func(*core.Cx) error {
			events = append(events, "action:retry")
			return nil
		}))

		customStrings := widgets.NewStrings(widgets.Strings{DismissToast: "Close notice"})
		disabledClicks := 0
		ancDisabledClicks := 0
		closeClicks := 0

		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(460, 420),
			dev.WithRoot(widgets.WithStrings(customStrings, core.Column(
				// Button replaced by ButtonAction -> only Action fires.
				widgets.InfoBar(widgets.InfoBarError).ID("ib-act").Title("Net Error").
					Button("Old", func(*core.Cx) { events = append(events, "fn:old") }).
					ButtonAction("Retry", actRetry).
					OnClose(func(*core.Cx) { closeClicks++ }).Element(),
				// ButtonAction replaced by Button -> only callback fires.
				widgets.InfoBar(widgets.InfoBarWarning).ID("ib-fn").Title("Warn").
					ButtonAction("OldAct", actRetry).
					Button("Fix", func(*core.Cx) { events = append(events, "fn:fix") }).Element(),
				// Empty text clears previous button; nil callback button stays inert.
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-cleared").Title("Cleared").
					Button("Gone", func(*core.Cx) { events = append(events, "gone") }).
					Button("", nil).Element(),
				widgets.InfoBar(widgets.InfoBarInformational).ID("ib-inert").Title("Inert").
					Button("Static", nil).Element(),
				// Self Disabled(true): entire InfoBar, action, close, and Content button disabled with single-pass 0.5 (no 0.25).
				widgets.InfoBar(widgets.InfoBarWarning).ID("ib-dis").ScopeID("s-dis").
					Title("Disabled Notice").Message("Disabled detail").
					Disabled(true).
					Content(widgets.Button("ContentBtn").ID("cbtn").OnClick(func(*core.Cx) { disabledClicks++ }).Element()).
					Button("ActDis", func(*core.Cx) { disabledClicks++ }).
					OnClose(func(*core.Cx) { disabledClicks++ }).Element(),
				// Ancestor physical Disabled(true): single-pass 0.5 opacity (no 0.25).
				core.Div(
					widgets.InfoBar(widgets.InfoBarInformational).ID("ib-anc").ScopeID("s-anc").
						Title("Anc Notice").Message("Anc detail").
						Button("AncAct", func(*core.Cx) { ancDisabledClicks++ }).
						OnClose(func(*core.Cx) { ancDisabledClicks++ }).Element(),
				).Disabled(true),
			))),
		)
		defer h.Close()

		// Root is not focusable; action and close buttons are in Tab FocusOrder; localized close label matches DismissToast.
		focusOrder := h.FocusOrder()
		actRootInfo, _ := dev.InspectPath(h, "ib-act")
		if actRootInfo.Focusable || slices.Contains(focusOrder, actRootInfo.NodeID) {
			t.Fatal("InfoBar root must not be focusable")
		}
		actBtnInfo, err := dev.InspectPath(h, "ib-act/action")
		if err != nil {
			t.Fatalf("InspectPath(ib-act/action): %v", err)
		}
		closeBtnInfo, err := dev.InspectPath(h, "ib-act/close")
		if err != nil {
			t.Fatalf("InspectPath(ib-act/close): %v", err)
		}
		if !slices.Contains(focusOrder, actBtnInfo.NodeID) || !slices.Contains(focusOrder, closeBtnInfo.NodeID) {
			t.Fatalf("InfoBar action/close buttons missing from FocusOrder")
		}
		if closeSem, ok := h.SemanticTree().Find("ib-act/close"); !ok || closeSem.Label() != "Close notice" {
			t.Fatalf("close button label = (%q, %v), want Close notice", closeSem.Label(), ok)
		}

		// Pressing Escape on focused InfoBar button never invokes OnClose.
		h.Focus(actBtnInfo.NodeID)
		h.Frame()
		h.Press(core.KeyEscape)
		if closeClicks != 0 {
			t.Fatalf("Escape dismissed InfoBar: closeClicks=%d", closeClicks)
		}

		// Button / ButtonAction mutual exclusion + empty text clears button + close click.
		if err := h.ClickPath("ib-act/action"); err != nil {
			t.Fatalf("ClickPath(ib-act/action): %v", err)
		}
		if err := h.ClickPath("ib-fn/action"); err != nil {
			t.Fatalf("ClickPath(ib-fn/action): %v", err)
		}
		if !slices.Equal(events, []string{"action:retry", "fn:fix"}) {
			t.Fatalf("action mutex events = %v, want [action:retry fn:fix]", events)
		}
		if _, err := dev.InspectPath(h, "ib-cleared/action"); err == nil {
			t.Fatal("empty Button text must remove action button")
		}
		if err := h.ClickPath("ib-inert/action"); err != nil {
			t.Fatalf("ClickPath(ib-inert/action): %v", err)
		}
		if err := h.ClickPath("ib-act/close"); err != nil {
			t.Fatalf("ClickPath(ib-act/close): %v", err)
		}
		if closeClicks != 1 {
			t.Fatalf("closeClicks = %d, want 1", closeClicks)
		}

		// Self-disabled and ancestor-disabled InfoBar: all interactive controls AND static
		// decorative wrappers (stripe, iconWrap, textBox) resolve single-pass 0.5 opacity (no 0.25).
		for _, staticPath := range []string{
			"s-dis/~div[0]",
			"s-dis/ib-dis/~div[1]",
			"s-dis/ib-dis/~div[2]",
			"s-anc/~div[0]",
			"s-anc/ib-anc/~div[1]",
			"s-anc/ib-anc/~div[2]",
		} {
			sInfo, err := dev.InspectPath(h, staticPath)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", staticPath, err)
			}
			if math.Abs(float64(sInfo.Style.EffectiveOpacity-0.5)) > 0.01 {
				t.Fatalf("static disabled node %s EffectiveOpacity = %v, want 0.5", staticPath, sInfo.Style.EffectiveOpacity)
			}
		}
		for _, path := range []string{
			"s-dis/ib-dis/action",
			"s-dis/ib-dis/close",
			"s-dis/ib-dis/content/cbtn",
			"s-anc/ib-anc/action",
			"s-anc/ib-anc/close",
		} {
			sem, ok := h.SemanticTree().Find(path)
			if !ok || !sem.Disabled() {
				t.Fatalf("%s must be disabled: ok=%v dis=%v", path, ok, sem.Disabled())
			}
			info, err := dev.InspectPath(h, path)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", path, err)
			}
			if slices.Contains(focusOrder, info.NodeID) {
				t.Fatalf("%s must not appear in FocusOrder while disabled", path)
			}
			if math.Abs(float64(info.Style.EffectiveOpacity-0.5)) > 0.01 {
				t.Fatalf("%s EffectiveOpacity = %v, want 0.5 (no 0.25 compounding)", path, info.Style.EffectiveOpacity)
			}
			hoverAt(h, info.Bounds.Center())
			if h.Cursor() != core.CursorDefault {
				t.Fatalf("%s hover cursor = %v, want CursorDefault", path, h.Cursor())
			}
			h.ClickAt(info.Bounds.Center())
		}
		if disabledClicks != 0 || ancDisabledClicks != 0 {
			t.Fatalf("disabled InfoBar fired clicks: self=%d anc=%d", disabledClicks, ancDisabledClicks)
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("narrow_width_text_wrap_and_action_visibility", func(t *testing.T) {
		t.Parallel()
		const maxW float32 = 180
		actionClicks, closeClicks := 0, 0
		unbreakable := "SupercalifragilisticexpialidociousUnbreakableTokenIdentifier1234567890"

		h := dev.NewHeadless(
			core.Div(
				widgets.InfoBar(widgets.InfoBarWarning).
					ID("narrow").
					Title("LongWarningTitlePrefix").
					Message(unbreakable).
					Button("Fix", func(*core.Cx) { actionClicks++ }).
					OnClose(func(*core.Cx) { closeClicks++ }).
					Element(),
			).Style(core.NewStyle().Column().Width(maxW).Build()),
			dev.WithSize(280, 260),
		)
		defer h.Close()

		barInfo, err := dev.InspectPath(h, "narrow")
		if err != nil {
			t.Fatalf("InspectPath(narrow): %v", err)
		}
		actInfo, err := dev.InspectPath(h, "narrow/action")
		if err != nil {
			t.Fatalf("InspectPath(narrow/action): %v", err)
		}
		closeInfo, err := dev.InspectPath(h, "narrow/close")
		if err != nil {
			t.Fatalf("InspectPath(narrow/close): %v", err)
		}
		titleInfo, err := dev.InspectPath(h, "narrow/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(narrow/~text[0]): %v", err)
		}
		msgInfo, err := dev.InspectPath(h, "narrow/~text[1]")
		if err != nil {
			t.Fatalf("InspectPath(narrow/~text[1]): %v", err)
		}

		// Unbreakable long word must wrap onto multiple lines with height > single line.
		if msgInfo.Text == nil || msgInfo.Text.Lines < 2 {
			t.Fatalf("unbreakable message did not wrap across multiple lines: %+v", msgInfo.Text)
		}
		if msgInfo.Text.LineHeight > 0 && msgInfo.Bounds.Height < msgInfo.Text.LineHeight*1.8 {
			t.Fatalf("wrapped message height = %v too small for >=2 lines (lineHeight=%v)", msgInfo.Bounds.Height, msgInfo.Text.LineHeight)
		}
		// Text must stay within bar and never overlap action or close buttons.
		if titleInfo.Bounds.X+titleInfo.Bounds.Width > actInfo.Bounds.X+0.5 {
			t.Fatalf("title overlaps action button: title=%+v act=%+v", titleInfo.Bounds, actInfo.Bounds)
		}
		if msgInfo.Bounds.X+msgInfo.Bounds.Width > actInfo.Bounds.X+0.5 {
			t.Fatalf("message overlaps action button: msg=%+v act=%+v", msgInfo.Bounds, actInfo.Bounds)
		}
		// Action and close buttons must stay completely inside the InfoBar bounds and remain clickable.
		barRight := barInfo.Bounds.X + barInfo.Bounds.Width
		if actInfo.Bounds.Width <= 0 || closeInfo.Bounds.Width <= 0 ||
			actInfo.Bounds.X+actInfo.Bounds.Width > closeInfo.Bounds.X+0.5 ||
			closeInfo.Bounds.X+closeInfo.Bounds.Width > barRight+0.5 {
			t.Fatalf("narrow buttons overflow or overlap: bar=%+v act=%+v close=%+v",
				barInfo.Bounds, actInfo.Bounds, closeInfo.Bounds)
		}
		if err := h.ClickPath("narrow/action"); err != nil {
			t.Fatalf("ClickPath(narrow/action): %v", err)
		}
		if err := h.ClickPath("narrow/close"); err != nil {
			t.Fatalf("ClickPath(narrow/close): %v", err)
		}
		if actionClicks != 1 || closeClicks != 1 {
			t.Fatalf("narrow button clicks = action:%d close:%d, want 1/1", actionClicks, closeClicks)
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("content_slot_alignment_rtl_stripe_anonymous_and_nil_safety", func(t *testing.T) {
		t.Parallel()
		// 1. Empty title & message still reserve Grow(1) alignment slot (with or without Content),
		// keeping action/close buttons anchored at the trailing edge rather than hugging the icon.
		// Content sits in <id>/content/... sub-scope so user IDs "action" / "close" never collide
		// with InfoBar's own action and close buttons.
		var collisionClicks []string
		hAlign := dev.NewHeadless(
			core.Div(
				core.Column(
					widgets.InfoBar(widgets.InfoBarInformational).ID("slot-empty").
						Button("Action", func(*core.Cx) {}).
						OnClose(func(*core.Cx) {}).Element(),
					widgets.InfoBar(widgets.InfoBarSuccess).ID("slot-content").
						Content(core.Text("Custom Only").ID("custom")).
						Button("Action", func(*core.Cx) {}).Element(),
					widgets.InfoBar(widgets.InfoBarInformational).ID("slot-cleared").
						Content(core.When(false, core.Text("Hidden"))).
						Button("Action", func(*core.Cx) {}).Element(),
					widgets.InfoBar(widgets.InfoBarInformational).ID("bar").Title("With Action").
						Content(widgets.Button("InnerAct").ID("action").OnClick(func(*core.Cx) { collisionClicks = append(collisionClicks, "content:action") }).Element()).
						Button("Go", func(*core.Cx) { collisionClicks = append(collisionClicks, "bar:action") }).Element(),
					widgets.InfoBar(widgets.InfoBarInformational).ID("bar2").
						Content(widgets.Button("InnerClose").ID("close").OnClick(func(*core.Cx) { collisionClicks = append(collisionClicks, "content:close") }).Element()).
						OnClose(func(*core.Cx) { collisionClicks = append(collisionClicks, "bar2:close") }).Element(),
					// Anonymous InfoBars coexist without duplicate ID errors and preserve Content child IDs.
					widgets.InfoBar(widgets.InfoBarInformational).Title("Anon 1").
						Content(core.Text("Anon Content").ID("anon-content")).
						Button("Ok", func(*core.Cx) {}).OnClose(func(*core.Cx) {}).Element(),
					widgets.InfoBar(widgets.InfoBarSuccess).Title("Anon 2").
						Button("Ok", func(*core.Cx) {}).OnClose(func(*core.Cx) {}).Element(),
				),
			).Style(core.NewStyle().Column().Width(380).Build()),
			dev.WithSize(420, 440),
		)
		defer hAlign.Close()

		for _, id := range []string{"slot-empty", "slot-content", "slot-cleared"} {
			barInfo, err := dev.InspectPath(hAlign, id)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", id, err)
			}
			actInfo, err := dev.InspectPath(hAlign, id+"/action")
			if err != nil {
				t.Fatalf("InspectPath(%s/action): %v", id, err)
			}
			if actInfo.Bounds.X <= barInfo.Bounds.X+barInfo.Bounds.Width/2 {
				t.Fatalf("%s action button collapsed toward icon: bar=%+v act=%+v", id, barInfo.Bounds, actInfo.Bounds)
			}
		}
		if _, err := dev.InspectPath(hAlign, "slot-content/content/custom"); err != nil {
			t.Fatalf("InspectPath(slot-content/content/custom): %v", err)
		}
		if _, err := dev.InspectPath(hAlign, "anon-content"); err != nil {
			t.Fatalf("anonymous InfoBar Content child lost its ID: %v", err)
		}
		for _, path := range []string{"bar/action", "bar/content/action", "bar2/close", "bar2/content/close"} {
			if err := hAlign.ClickPath(path); err != nil {
				t.Fatalf("ClickPath(%s): %v", path, err)
			}
		}
		wantCol := []string{"bar:action", "content:action", "bar2:close", "content:close"}
		if !slices.Equal(collisionClicks, wantCol) {
			t.Fatalf("InfoBar content sub-scope isolation clicks = %v, want %v", collisionClicks, wantCol)
		}
		checkNoHeadlessErrors(t, hAlign)

		// 2. RTL stripe sits on the right (start) edge of the InfoBar.
		hRTL := dev.NewHeadless(
			core.Div(
				widgets.InfoBar(widgets.InfoBarWarning).ID("rtl-bar").ScopeID("rtls").
					Title("RTL Notice").Element(),
			).Style(core.NewStyle().Column().Width(300).Build()),
			dev.WithSize(340, 100),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
		)
		defer hRTL.Close()

		rtlBar, err := dev.InspectPath(hRTL, "rtls/rtl-bar")
		if err != nil {
			t.Fatalf("InspectPath(rtls/rtl-bar): %v", err)
		}
		rtlStripe, err := dev.InspectPath(hRTL, "rtls/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(rtls/~div[0]): %v", err)
		}
		if rtlStripe.Bounds.Width != 3 || rtlStripe.Bounds.X < rtlBar.Bounds.X+rtlBar.Bounds.Width-5 {
			t.Fatalf("RTL stripe not on right start edge: bar=%+v stripe=%+v", rtlBar.Bounds, rtlStripe.Bounds)
		}
		checkNoHeadlessErrors(t, hRTL)

		// 3. SingleSlot rejects Fragment(a, b) in Content.
		var caught error
		hFrag := dev.NewHeadless(
			core.ErrorBoundary(
				func(*core.Cx) core.Element {
					return widgets.InfoBar(widgets.InfoBarInformational).
						Content(core.Fragment(core.Text("A"), core.Text("B"))).Element()
				},
				func(err error, _ func()) core.Element {
					caught = err
					return core.Text("fallback")
				},
			),
			dev.WithSize(200, 100),
		)
		defer hFrag.Close()
		if caught == nil || !strings.Contains(caught.Error(), "multi-element control flow") {
			t.Fatalf("Fragment in InfoBar.Content caught=%v, want multi-element control flow error", caught)
		}
		checkNoHeadlessErrors(t, hFrag)

		// 4. Nil safety + full shell identity methods + builder freeze isolation.
		var nilIB *widgets.InfoBarElement
		if nilIB.Title("t").Message("m").Content(core.Text("c")).
			Button("b", func(*core.Cx) {}).ButtonAction("a", nil).OnClose(func(*core.Cx) {}).
			Disabled(true).Label("l").Style(core.NewStyle().Build()).
			Paint(core.PaintBindings{}).Ref(core.NewRef()).Private().
			ID("i").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil InfoBarElement chain must return nil and return nil Element")
		}

		rootRef := core.NewRef()
		gk := core.NewGlobalKey()
		ibBuilder := widgets.InfoBar(widgets.InfoBarSuccess).
			ID("frz").ScopeID("sc").Key("ik").GlobalKey(gk).
			Ref(rootRef).Private().
			Paint(core.PaintBindings{}).
			Style(core.NewStyle().Margin(2).Build()).
			Title("Frozen Title").Message("Frozen Msg")
		frozenEl := ibBuilder.Element()
		// Mutate builder after Element() -> frozen snapshot must stay intact.
		ibBuilder.Title("Mutated").Disabled(true).Label("MutatedLabel")

		hFrz := dev.NewHeadless(frozenEl, dev.WithSize(320, 120))
		defer hFrz.Close()
		if !rootRef.NodeID().Valid() {
			t.Fatal("rootRef must bind to frozen InfoBar")
		}
		frzInfo, err := dev.InspectPath(hFrz, "sc/frz")
		if err != nil || !frzInfo.Private || frzInfo.Disabled {
			t.Fatalf("frozen InfoBar inspect mismatch: err=%v private=%v disabled=%v", err, frzInfo.Private, frzInfo.Disabled)
		}
		if sem, ok := hFrz.SemanticTree().Find("sc/frz"); !ok || sem.Label() != "Frozen Title" {
			t.Fatalf("frozen InfoBar label = (%q, %v), want Frozen Title", sem.Label(), ok)
		}
		checkNoHeadlessErrors(t, hFrz)
	})
}
