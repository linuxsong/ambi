package widgets_test

import (
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestButtonVariantsOrderLoadingAndForegroundSpinner(t *testing.T) {
	t.Parallel()

	t.Run("variants_last_wins_destructive_checked_blend_order_and_disabled", func(t *testing.T) {
		t.Parallel()
		actBtn := core.NewAction("btn.commit", core.Mutate)
		var order []string
		btnRef := core.NewRef()
		btnGK := core.NewGlobalKey()

		app := core.NewApp()
		app.On(actBtn.Handle(func(*core.Cx) error {
			order = append(order, "action")
			return nil
		}))

		checked := core.NewState(false)
		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(420, 360),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				ch := checked.Get(cx)
				return core.Column(
					// Primary/Subtle last-wins
					widgets.Button("SubtleLast").ID("btn-subtle-last").Primary().Subtle().Element(),
					widgets.Button("PrimaryLast").ID("btn-primary-last").Subtle().Primary().Element(),
					// Orthogonal Destructive + Subtle/Solid + Checked
					widgets.Button("DelSolid").ID("btn-del-solid").Destructive().Element(),
					widgets.Button("DelSubtle").ID("btn-del-subtle").Subtle().Destructive().Element(),
					widgets.Button("DelChecked").ID("btn-del-checked").Destructive().Checked(true).Element(),
					widgets.Button("DelSubtleChecked").ID("btn-del-subtle-checked").Subtle().Destructive().Checked(true).Element(),
					widgets.Button("ToggleOn").ID("btn-tog-on").Checked(true).Element(),
					widgets.Button("ToggleSubtleOn").ID("btn-tog-sub-on").Subtle().Checked(true).Element(),
					// Zero-value theme Destructive+Checked hits blendOver outA<=0 -> core.White fallback.
					core.WithTheme(&core.Theme{}, widgets.Button("ZeroThemeDel").ID("btn-zero-del").Destructive().Checked(true).Element()),
					// Plain vs ToggleOff vs ToggleOn + OnClick -> OnToggle -> Action order.
					widgets.Button("Plain").ID("btn-plain").Element(),
					widgets.Button("Ordered").ID("btn-ordered").
						Checked(ch).
						OnClick(func(*core.Cx) { order = append(order, "click") }).
						OnToggle(func(_ *core.Cx, next bool) {
							if next {
								order = append(order, "toggle:true")
							} else {
								order = append(order, "toggle:false")
							}
							checked.Set(next)
						}).
						Action(actBtn).
						Ref(btnRef).Private().ScopeID("bs").Key("bk").GlobalKey(btnGK).
						Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(1).Build()).Element(),
					// Disabled
					widgets.Button("Disabled").ID("btn-dis").Disabled(true).
						OnClick(func(*core.Cx) { order = append(order, "disabled") }).Element(),
				)
			})),
		)
		defer h.Close()

		// Primary vs Subtle last-wins check via resolved border width / background alpha.
		subInfo, err := dev.Inspect(h, "btn-subtle-last")
		if err != nil {
			t.Fatalf("Inspect(btn-subtle-last): %v", err)
		}
		priInfo, err := dev.Inspect(h, "btn-primary-last")
		if err != nil {
			t.Fatalf("Inspect(btn-primary-last): %v", err)
		}
		if subInfo.Style.BorderWidths[0] != 0 {
			t.Fatalf("Primary().Subtle() must be borderless (last-wins), got border=%v", subInfo.Style.BorderWidths)
		}
		if priInfo.Style.BorderWidths[0] != 1 || priInfo.Style.Background.A == 0 {
			t.Fatalf("Subtle().Primary() must have solid primary fill & border, got bg=%+v border=%v", priInfo.Style.Background, priInfo.Style.BorderWidths)
		}

		// Zero-theme Destructive+Checked falls back to white base surface (opaque background).
		zeroDelInfo, err := dev.Inspect(h, "btn-zero-del")
		if err != nil {
			t.Fatalf("Inspect(btn-zero-del): %v", err)
		}
		if zeroDelInfo.Style.Background.A < 0.99 {
			t.Fatalf("zero-theme Destructive+Checked background alpha = %v, want opaque white-composited", zeroDelInfo.Style.Background.A)
		}

		// Three-state semantics: Plain (Unset), ToggleOff (False), ToggleOn (True).
		st := h.SemanticTree()
		plainSem, _ := st.Find("btn-plain")
		if plainSem.Role() != core.RoleButton || plainSem.Checked() != core.TriStateUnset {
			t.Fatalf("plain button sem mismatch: role=%q checked=%v", plainSem.Role(), plainSem.Checked())
		}
		ordSem, _ := st.Find("bs/btn-ordered")
		if ordSem.Role() != core.RoleButton || ordSem.Checked() != core.TriStateFalse || !ordSem.Private() {
			t.Fatalf("toggle-off button sem mismatch: role=%q checked=%v priv=%v", ordSem.Role(), ordSem.Checked(), ordSem.Private())
		}
		if !btnRef.NodeID().Valid() {
			t.Fatal("btnRef must bind to button root")
		}

		// Activation order: OnClick -> OnToggle(true) -> Action, then OnClick -> OnToggle(false) -> Action.
		if err := h.ClickPath("bs/btn-ordered"); err != nil {
			t.Fatalf("ClickPath(bs/btn-ordered) #1: %v", err)
		}
		want1 := []string{"click", "toggle:true", "action"}
		if !slices.Equal(order, want1) {
			t.Fatalf("activation order #1 = %v, want %v", order, want1)
		}
		ordSem, _ = h.SemanticTree().Find("bs/btn-ordered")
		if ordSem.Checked() != core.TriStateTrue {
			t.Fatalf("after toggle #1 checked = %v, want TriStateTrue", ordSem.Checked())
		}
		order = nil
		if err := h.ClickPath("bs/btn-ordered"); err != nil {
			t.Fatalf("ClickPath(bs/btn-ordered) #2: %v", err)
		}
		want2 := []string{"click", "toggle:false", "action"}
		if !slices.Equal(order, want2) {
			t.Fatalf("activation order #2 = %v, want %v", order, want2)
		}

		// Disabled button ignores clicks and stays unfocusable.
		disSem, _ := h.SemanticTree().Find("btn-dis")
		disInfo, _ := dev.Inspect(h, "btn-dis")
		if !disSem.Disabled() || disInfo.Focusable {
			t.Fatalf("disabled button mismatch: semDisabled=%v focusable=%v", disSem.Disabled(), disInfo.Focusable)
		}
		order = nil
		_ = h.Click("btn-dis")
		if len(order) != 0 {
			t.Fatalf("disabled button fired callbacks: %v", order)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("loading_all_5_modes_zero_jitter_centered_spinner_label_and_inner_isolation", func(t *testing.T) {
		t.Parallel()
		loading := core.NewState(false)
		outerClicks := 0
		innerClicks := 0
		customStrings := widgets.NewStrings(widgets.Strings{Loading: "Submitting"})

		iconBox := func() core.Element {
			return core.Div().Style(core.NewStyle().Width(14).Height(14).Background(core.ColorAccent).Build())
		}

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				isLoad := loading.Get(cx)
				return widgets.WithStrings(customStrings, core.Column(
					// Mode 1: Plain text
					widgets.Button("Save Changes").ID("m1-text").ScopeID("m1").Loading(isLoad).OnClick(func(*core.Cx) { outerClicks++ }).Element(),
					// Mode 2: Content only (with nested focusable inner Button to prove full isolation!)
					widgets.Button("").ID("m2-content").ScopeID("m2").Loading(isLoad).OnClick(func(*core.Cx) { outerClicks++ }).
						Content(core.Row(
							core.Text("Custom Body"),
							widgets.Button("Inner").ID("inner-btn").OnClick(func(*core.Cx) { innerClicks++ }).Element(),
						)).Element(),
					// Mode 3: Leading + Text
					widgets.Button("Download").ID("m3-leading").ScopeID("m3").Leading(iconBox()).Loading(isLoad).Element(),
					// Mode 4: Leading + Content
					widgets.Button("").ID("m4-lead-content").ScopeID("m4").Leading(iconBox()).
						Content(core.Text("Upload Pack")).Loading(isLoad).Element(),
					// Mode 5: IconButton
					widgets.IconButton(iconBox(), "Refresh").ID("m5-icon").ScopeID("m5").Loading(isLoad).Element(),
					// Explicit Label("") must stay "" in BOTH non-loading and loading states.
					widgets.Button("Save").ID("m6-empty-lbl").Label("").Loading(isLoad).Element(),
					// Default strings Content fallback check.
					widgets.WithStrings(widgets.StringSet{},
						widgets.Button("").ID("m7-default-load").Content(core.Text("Go")).Loading(isLoad).Element()),
				))
			}),
			dev.WithSize(320, 320),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		if h.Animating() {
			t.Fatal("non-loading buttons must report Animating() == false")
		}
		if s, _ := h.SemanticTree().Find("m6-empty-lbl"); s.Label() != "" {
			t.Fatalf(`non-loading Button("Save").Label("") got %q, want ""`, s.Label())
		}

		type modeTarget struct {
			id    string
			scope string
		}
		modes := []modeTarget{
			{"m1-text", "m1"},
			{"m2-content", "m2"},
			{"m3-leading", "m3"},
			{"m4-lead-content", "m4"},
			{"m5-icon", "m5"},
		}
		beforeBounds := make(map[string]core.Rect, len(modes))
		for _, mt := range modes {
			info, err := dev.Inspect(h, mt.id)
			if err != nil {
				t.Fatalf("Inspect(%s) before loading: %v", mt.id, err)
			}
			beforeBounds[mt.id] = info.Bounds
		}

		// Enable Loading(true).
		loading.Set(true)
		h.Frame()

		if !h.Animating() {
			t.Fatal("Loading(true) buttons must report Animating() == true")
		}
		// Zero width/height jitter across all 5 modes + off-flow overlay centered on button center.
		for _, mt := range modes {
			afterInfo, err := dev.Inspect(h, mt.id)
			if err != nil {
				t.Fatalf("Inspect(%s) during loading: %v", mt.id, err)
			}
			before := beforeBounds[mt.id]
			if afterInfo.Bounds.Width != before.Width || afterInfo.Bounds.Height != before.Height {
				t.Fatalf("%s size jitter on Loading(true): before=%vx%v after=%vx%v",
					mt.id, before.Width, before.Height, afterInfo.Bounds.Width, afterInfo.Bounds.Height)
			}
			spinPath := mt.scope + "/~canvas[0]"
			spinInfo, err := dev.InspectPath(h, spinPath)
			if err != nil {
				t.Fatalf("InspectPath(%s) spinner: %v", spinPath, err)
			}
			btnCX := afterInfo.Bounds.X + afterInfo.Bounds.Width/2
			btnCY := afterInfo.Bounds.Y + afterInfo.Bounds.Height/2
			spCX := spinInfo.Bounds.X + spinInfo.Bounds.Width/2
			spCY := spinInfo.Bounds.Y + spinInfo.Bounds.Height/2
			if math.Abs(float64(btnCX-spCX)) > 1 || math.Abs(float64(btnCY-spCY)) > 1 {
				t.Fatalf("%s spinner not centered: btnCenter=(%v,%v) spinnerCenter=(%v,%v)", mt.id, btnCX, btnCY, spCX, spCY)
			}
		}

		// Semantic Busy, labels, and inner button AX/semantic pruning.
		st := h.SemanticTree()
		if s, _ := st.Find("m1/m1-text"); !s.Busy() || s.Label() != "Save Changes" || s.ChildCount() != 0 {
			t.Fatalf("m1-text loading sem mismatch: busy=%v label=%q children=%d", s.Busy(), s.Label(), s.ChildCount())
		}
		if s, _ := st.Find("m2/m2-content"); !s.Busy() || s.Label() != "Submitting" || s.ChildCount() != 0 {
			t.Fatalf("m2-content loading sem mismatch: busy=%v label=%q children=%d", s.Busy(), s.Label(), s.ChildCount())
		}
		if s, _ := st.Find("m7-default-load"); s.Label() != "Loading" {
			t.Fatalf("m7-default-load fallback label = %q, want Loading", s.Label())
		}
		if s, _ := st.Find("m6-empty-lbl"); s.Label() != "" {
			t.Fatalf(`loading Button("Save").Label("") got %q, want ""`, s.Label())
		}
		if _, ok := st.Find("m2/inner-btn"); ok {
			t.Fatal("inner-btn inside Loading(true) Button must be pruned from SemanticTree")
		}
		if h.PerformAction("m2/inner-btn", "activate", "") {
			t.Fatal("PerformAction on inner-btn inside Loading(true) Button must return false")
		}
		if h.PerformAction("m1/m1-text", "activate", "") {
			t.Fatal("PerformAction on Loading(true) Button must return false")
		}

		// Inner button isolation: pointer click, programmatic focus, Tab order, Space, Enter.
		innerInfo, err := dev.Inspect(h, "inner-btn")
		if err != nil {
			t.Fatalf("Inspect(inner-btn): %v", err)
		}
		for _, fid := range h.FocusOrder() {
			if fid == innerInfo.NodeID {
				t.Fatal("inner-btn inside Loading(true) Button must be excluded from Tab FocusOrder")
			}
		}
		h.ClickAt(innerInfo.Bounds.Center())
		h.Focus(innerInfo.NodeID)
		h.Frame()
		if h.FocusedNode() == innerInfo.NodeID {
			t.Fatal("inner-btn inside Loading(true) Button must refuse programmatic focus")
		}
		// Focus outer loading button and press Space & Enter -> blocked by BlockActivation.
		m1Info, _ := dev.Inspect(h, "m1-text")
		h.Focus(m1Info.NodeID)
		h.Frame()
		if h.FocusedNode() != m1Info.NodeID {
			t.Fatal("Loading(true) outer button itself must remain focusable")
		}
		h.Press(core.KeySpace)
		h.Press(core.KeyEnter)
		if outerClicks != 0 || innerClicks != 0 {
			t.Fatalf("loading isolation leaked activations: outer=%d inner=%d, want 0/0", outerClicks, innerClicks)
		}

		// Switching back to Loading(false) stops animation cleanly.
		loading.Set(false)
		h.Frame()
		if h.Animating() {
			t.Fatal("returning to Loading(false) must report Animating() == false")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("loading_strips_caller_hover_and_active_styles_preserving_layout_and_paint", func(t *testing.T) {
		t.Parallel()
		hoverColor := core.RGB(0x11aa44)
		activeColor := core.RGB(0xaa2244)
		paintBgColor1 := core.RGB(0x2244aa)
		paintBgColor2 := core.RGB(0x3366cc)
		paintBg := core.NewState(paintBgColor1)
		customStyle := core.NewStyle().
			MinWidth(132).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(hoverColor) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(activeColor) }).
			Build()

		h := dev.NewHeadless(
			core.Column(
				widgets.Button("LoadingStyled").ID("btn-load-style").Loading(true).
					Style(customStyle).Element(),
				widgets.Button("LoadingPainted").ID("btn-load-paint").Loading(true).
					Paint(core.PaintBindings{Background: paintBg}).Style(customStyle).Element(),
				// Control button (Loading=false) verifies custom Hover/Active triggers under identical pointer sequence.
				widgets.Button("NormalStyled").ID("btn-norm-style").
					Style(customStyle).Element(),
			),
			dev.WithSize(260, 180),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		th := core.LightTheme()
		wantHover := hoverColor.Resolve(th)
		wantActive := activeColor.Resolve(th)
		wantPaintBg1 := paintBgColor1.Resolve(th)
		wantPaintBg2 := paintBgColor2.Resolve(th)

		// Control check: non-loading button applies caller Hover and Active styles.
		normInfo, err := dev.Inspect(h, "btn-norm-style")
		if err != nil {
			t.Fatalf("Inspect(btn-norm-style): %v", err)
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Position: normInfo.Bounds.Center(),
		})
		h.Frame()
		if got, _ := dev.Inspect(h, "btn-norm-style"); got.Style.Background != wantHover {
			t.Fatalf("control non-loading button hover bg = %+v, want %+v", got.Style.Background, wantHover)
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: normInfo.Bounds.Center(),
		})
		h.Frame()
		if got, _ := dev.Inspect(h, "btn-norm-style"); got.Style.Background != wantActive {
			t.Fatalf("control non-loading button active bg = %+v, want %+v", got.Style.Background, wantActive)
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Button:   core.PointerButtonPrimary,
			Position: normInfo.Bounds.Center(),
		})
		h.Frame()

		// Loading buttons retain non-interactive MinWidth(132) and dynamic Paint bindings while stripping caller Hover & Active styles.
		for _, id := range []string{"btn-load-style", "btn-load-paint"} {
			baseInfo, err := dev.Inspect(h, id)
			if err != nil {
				t.Fatalf("Inspect(%s): %v", id, err)
			}
			if baseInfo.Bounds.Width < 132 {
				t.Fatalf("%s lost non-interactive MinWidth(132): width=%v", id, baseInfo.Bounds.Width)
			}
			baseBg := baseInfo.Style.Background
			if id == "btn-load-paint" && baseBg != wantPaintBg1 {
				t.Fatalf("btn-load-paint lost dynamic PaintBindings.Background: got=%+v want=%+v", baseBg, wantPaintBg1)
			}

			h.SendPointer(core.PointerEvent{
				Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Position: baseInfo.Bounds.Center(),
			})
			h.Frame()
			hoverInfo, _ := dev.Inspect(h, id)
			if hoverInfo.Style.Background == wantHover || hoverInfo.Style.Background != baseBg {
				t.Fatalf("%s leaked caller Hover style during Loading: got=%+v base=%+v", id, hoverInfo.Style.Background, baseBg)
			}

			h.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
				Position: baseInfo.Bounds.Center(),
			})
			h.Frame()
			activeInfo, _ := dev.Inspect(h, id)
			if activeInfo.Style.Background == wantActive || activeInfo.Style.Background != baseBg {
				t.Fatalf("%s leaked caller Active style during Loading: got=%+v base=%+v", id, activeInfo.Style.Background, baseBg)
			}

			h.SendPointer(core.PointerEvent{
				Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Button:   core.PointerButtonPrimary,
				Position: baseInfo.Bounds.Center(),
			})
			h.Frame()
		}

		// Updating PaintBindings.Background dynamically updates the loading button root.
		paintBg.Set(paintBgColor2)
		h.Frame()
		if got, err := dev.Inspect(h, "btn-load-paint"); err != nil {
			t.Fatalf("Inspect(btn-load-paint) after paint update: %v", err)
		} else if got.Style.Background != wantPaintBg2 {
			t.Fatalf("btn-load-paint dynamic Paint update = %+v, want %+v", got.Style.Background, wantPaintBg2)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}
