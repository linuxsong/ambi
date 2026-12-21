package ui

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestSheetEdgesSizingAndRTL(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	const winW, winH = 600, 420

	for _, tc := range []struct {
		name      string
		edge      SheetEdge
		dir       LayoutDirection
		override  LayoutDirection
		modal     bool
		size      float32
		hasSize   bool
		want      Rect
		borderIdx int // 0=top, 1=right, 2=bottom, 3=left
	}{
		{"start-ltr-modal", SheetEdgeStart, ltr, LayoutDirectionAutomatic, true, 0, false, Rect{0, 0, 320, winH}, 1},
		{"start-rtl-modal", SheetEdgeStart, rtl, LayoutDirectionAutomatic, true, 0, false, Rect{winW - 320, 0, 320, winH}, 3},
		{"end-ltr-modal", SheetEdgeEnd, ltr, LayoutDirectionAutomatic, true, 0, false, Rect{winW - 320, 0, 320, winH}, 3},
		{"end-rtl-modal", SheetEdgeEnd, rtl, LayoutDirectionAutomatic, true, 0, false, Rect{0, 0, 320, winH}, 1},
		{"bottom-modal", SheetEdgeBottom, ltr, LayoutDirectionAutomatic, true, 0, false, Rect{0, winH - 360, winW, 360}, 0},
		{"top-modal", SheetEdgeTop, ltr, LayoutDirectionAutomatic, true, 0, false, Rect{0, 0, winW, 360}, 2},
		{"start-override-rtl-nonmodal", SheetEdgeStart, ltr, rtl, false, 240, true, Rect{winW - 240, 0, 240, winH}, 3},
		{"end-override-ltr-nonmodal", SheetEdgeEnd, rtl, ltr, false, 260, true, Rect{winW - 260, 0, 260, winH}, 3},
		{"bottom-nonmodal-sized", SheetEdgeBottom, ltr, LayoutDirectionAutomatic, false, 180, true, Rect{0, winH - 180, winW, 180}, 0},
		{"top-nonmodal-sized", SheetEdgeTop, ltr, LayoutDirectionAutomatic, false, 150, true, Rect{0, 0, winW, 150}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				s := Sheet("sheet").Edge(tc.edge).Modal(tc.modal).Title("Panel").
					OnDismiss(func(*Cx) {}).
					Child(Text("Body").ID("msg"))
				if tc.hasSize {
					s.Size(tc.size)
				}
				if tc.override != LayoutDirectionAutomatic {
					s.LayoutDirection(tc.override)
				}
				return Div().ID("root").Child(s)
			})
			h := NewHeadless(v, HeadlessOptions{Width: winW, Height: winH, LayoutDirection: tc.dir, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			got := mustBounds(t, h, "root/sheet")
			if got != tc.want {
				t.Fatalf("bounds = %+v, want %+v", got, tc.want)
			}
			sn := h.Find("root/sheet")
			if sn == nil || sn.Modal != tc.modal {
				t.Fatalf("semantics = %+v, want Modal=%v", sn, tc.modal)
			}
			n := presentedNode(h, "root/sheet")
			var wantBorder [4]float32
			wantBorder[tc.borderIdx] = 1
			if n.style.borderW != wantBorder {
				t.Fatalf("inner borderW = %v, want %v", n.style.borderW, wantBorder)
			}
		})
	}

	// Viewport clamping, MinSize/MaxSize, percentage sizing, and narrow-window scrim margin.
	t.Run("clamping-and-constraints", func(t *testing.T) {
		modal := true
		edge := SheetEdgeStart
		w, hgt := float32(340), float32(400)
		var size, minS, maxS float32 = 320, 0, 0
		usePct := false
		v := newView(func(*Cx) Element {
			s := Sheet("s").Edge(edge).Modal(modal).Title("Clamp").Child(Text("Body").ID("b"))
			if usePct {
				s.WidthPercent(50)
			} else {
				s.Size(size)
			}
			if minS != 0 {
				s.MinSize(minS)
			}
			if maxS != 0 {
				s.MaxSize(maxS)
			}
			return Div().ID("root").Child(s)
		})
		h := NewHeadless(v, HeadlessOptions{Width: w, Height: hgt, verifyIncremental: true})
		defer h.Close()

		// Modal Start at width=340 (>=320): clamped to 340-48 = 292 to preserve clickable scrim edge.
		if got := mustBounds(t, h, "root/s"); got.Width != 292 || got.Height != 400 {
			t.Fatalf("340px modal start sheet = %+v, want 292x400", got)
		}

		// Non-modal Start at width=340 uses full Size(320).
		update(h, v, func() { modal = false })
		if got := mustBounds(t, h, "root/s"); got.Width != 320 || got.Height != 400 {
			t.Fatalf("340px non-modal start sheet = %+v, want 320x400", got)
		}

		// Non-modal WidthPercent(50) resolves against Definite bound.Width (340 * 50% = 170).
		update(h, v, func() { usePct = true })
		if got := mustBounds(t, h, "root/s"); got.Width != 170 {
			t.Fatalf("non-modal 50%% sheet width = %v, want 170", got.Width)
		}

		// Very narrow window (<320): modal Start clamps to full bound.Width without negative size.
		h.Resize(280, 300, 1)
		update(h, v, func() { usePct = false; modal = true; size = 320 })
		if got := mustBounds(t, h, "root/s"); got.Width != 280 || got.Height != 300 {
			t.Fatalf("280px narrow modal sheet = %+v, want 280x300", got)
		}

		// MinSize and MaxSize clamp target Size, and NaN/Inf/negative values are ignored.
		h.Resize(600, 400, 1)
		update(h, v, func() { size = 180; minS = 240; maxS = 400 })
		if got := mustBounds(t, h, "root/s"); got.Width != 240 {
			t.Fatalf("MinSize clamp width = %v, want 240", got.Width)
		}
		update(h, v, func() { size = 500; minS = 240; maxS = 380 })
		if got := mustBounds(t, h, "root/s"); got.Width != 380 {
			t.Fatalf("MaxSize clamp width = %v, want 380", got.Width)
		}
		update(h, v, func() { size = float32(math.NaN()); minS = float32(math.Inf(1)); maxS = -10 })
		// With NaN Size ignored -> defaults back to 320, Inf/neg min/max ignored.
		if got := mustBounds(t, h, "root/s"); got.Width != 320 {
			t.Fatalf("invalid size fallback width = %v, want 320", got.Width)
		}
		noErrors(t, h)
	})

	// Standard title bar and VisibleArea restrict Sheet bounds.
	t.Run("layerBounds-titlebar-and-visibleArea", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(Sheet("s").Edge(SheetEdgeEnd).Title("Inspector").Child(Text("x")))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		h.do(func() {
			h.w.setTitleBar(&standardTitleBarProbe{height: 36})
			h.w.visible = visibleArea{Rect{40, 20, 500, 340}, true}
			h.w.markDirty()
		})
		h.Settle()

		// Intersection of full {0,36,600,364} and visible {40,20,500,340} is {40,36,500,324}.
		want := Rect{40 + 500 - 320, 36, 320, 324}
		if got := mustBounds(t, h, "root/s"); got != want {
			t.Fatalf("bounded sheet = %+v, want %+v", got, want)
		}
		noErrors(t, h)
	})

	// Open(false), Hidden(true), and disabled declaration ancestor.
	t.Run("open-hidden-and-disabled-parent", func(t *testing.T) {
		open := false
		hidden := false
		behindClicks := 0
		sheetClicks := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Button("behind", "Behind").OnClick(func(*Cx) { behindClicks++ }),
				Div().ID("disabled-wrap").Disabled(true).Child(
					Sheet("s").Open(open).Hidden(hidden).Title("Active").
						Child(Button("act", "Act").OnClick(func(*Cx) { sheetClicks++ })),
				),
			)
		})
		h := headless(t, v)

		// Open(false) does not render sheet or block background.
		must(t, h.Click("root/behind"))
		if behindClicks != 1 || h.Find("root/disabled-wrap/s") != nil {
			t.Fatalf("Open(false): behindClicks=%d node=%v", behindClicks, h.Find("root/disabled-wrap/s"))
		}

		// Open(true) + Hidden(true) stays closed.
		update(h, v, func() { open = true; hidden = true })
		must(t, h.Click("root/behind"))
		if behindClicks != 2 || h.Find("root/disabled-wrap/s") != nil {
			t.Fatalf("Hidden(true): behindClicks=%d node=%v", behindClicks, h.Find("root/disabled-wrap/s"))
		}

		// Visible Sheet declared inside disabled parent remains interactive.
		update(h, v, func() { hidden = false })
		must(t, h.Click("root/disabled-wrap/s/body/act"))
		if sheetClicks != 1 {
			t.Fatalf("sheet button click inside disabled parent = %d, want 1", sheetClicks)
		}
		noErrors(t, h)
	})
}

func TestSheetStructureSlotsAndScroll(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		title := "Filters"
		showCloseSet := false
		showCloseVal := false
		useHeader := false
		useFooter := false
		padMode := ""
		contentMode := "children"
		dismisses := 0
		tick := 0

		v := newView(func(*Cx) Element {
			_ = tick
			s := Sheet("sheet").Title(title).OnDismiss(func(*Cx) { dismisses++ })
			if showCloseSet {
				s.ShowCloseButton(showCloseVal)
			}
			if useHeader {
				s.Header(Text("Custom Header").ID("hdr-txt"))
			}
			if useFooter {
				s.Footer(Button("apply", "Apply"))
			}
			switch padMode {
			case "zero":
				s.Padding(0)
			case "start8":
				s.PaddingStart(8)
			}
			switch contentMode {
			case "children":
				var items []Element
				for i := range 30 {
					items = append(items, Button(
						"item"+string(rune('a'+i/10))+string(rune('0'+i%10)),
						"Item",
					).Height(32))
				}
				s.Child(nil).Child(items...)
			case "appended":
				var empty *DivElement
				s.Child(Text("First").ID("first"), nil, empty).Child(Text("Second").ID("second"))
			case "nil":
				s.Child(nil)
			case "typed-nil":
				var empty *DivElement
				s.Child(empty)
			}
			return Div().ID("root").Child(s)
		})

		h := headless(t, v)
		noErrors(t, h)

		// Title sets label and shows close button by default.
		sn := h.Find("root/sheet")
		closeBtn := h.Find("root/sheet/close")
		if sn == nil || sn.Label != "Filters" || closeBtn == nil || closeBtn.Role != string(RoleButton) || closeBtn.Label != "Close" {
			t.Fatalf("sheet=%+v close=%+v", sn, closeBtn)
		}

		// Close button triggers OnDismiss via click and keyboard.
		must(t, h.Click("root/sheet/close"))
		if dismisses != 1 {
			t.Fatalf("close button click dismisses = %d, want 1", dismisses)
		}
		h.Focus("root/sheet/close")
		pressKeys(t, h, "enter")
		if dismisses != 2 {
			t.Fatalf("close button Enter dismisses = %d, want 2", dismisses)
		}

		// Scroll body persists scroll offset across unrelated re-renders.
		bodyID := "root/sheet/body"
		h.do(func() {
			body := h.w.presented.byID.get(bodyID)
			if body == nil || !body.scrollable || body.scrollSpanY() <= 0 {
				t.Fatalf("body not scrollable: %+v", body)
			}
			h.w.state(bodyID).setScrollY(120)
			h.w.markDirty()
		})
		h.Settle()
		update(h, v, func() { tick++ })
		h.do(func() {
			if got := h.w.presented.byID.get(bodyID).scroll.Y; got != 120 {
				t.Fatalf("body scroll.Y after rerender = %v, want 120", got)
			}
		})

		// ShowCloseButton(false) overrides non-empty Title regardless of chaining.
		update(h, v, func() { showCloseSet, showCloseVal = true, false })
		if h.Find("root/sheet/close") != nil {
			t.Fatal("ShowCloseButton(false) kept close button")
		}

		// ShowCloseButton(true) without Title still shows close button.
		update(h, v, func() { title = ""; showCloseSet, showCloseVal = true, true })
		if h.Find("root/sheet/close") == nil {
			t.Fatal("ShowCloseButton(true) without Title did not show close button")
		}

		// Custom Header & Footer slots render in place, and Child appends while skipping nil and typed-nil.
		update(h, v, func() {
			title = "Edit"
			useHeader = true
			useFooter = true
			contentMode = "appended"
		})
		if h.Find("root/sheet/hdr-txt") == nil || h.Find("root/sheet/apply") == nil ||
			h.Find("root/sheet/body/first") == nil || h.Find("root/sheet/body/second") == nil {
			t.Fatal("header/footer/child setup failed")
		}
		if kids := presentedNode(h, "root/sheet/body").children; len(kids) != 2 {
			t.Fatalf("body children len = %d, want 2", len(kids))
		}
		// Footer sits at bottom of the sheet card.
		cardB := mustBounds(t, h, "root/sheet")
		applyB := mustBounds(t, h, "root/sheet/apply")
		if applyB.Y+applyB.Height < cardB.Y+cardB.Height-20 {
			t.Fatalf("footer button not pinned near bottom: card=%v apply=%v", cardB, applyB)
		}

		// Padding(0) and logical PaddingStart override the default 16px body padding.
		firstBefore := mustBounds(t, h, "root/sheet/body/first")
		if firstBefore.X-cardB.X < 15 {
			t.Fatalf("expected default 16px body padding, got %v", firstBefore.X-cardB.X)
		}
		update(h, v, func() { padMode = "zero" })
		firstZero := mustBounds(t, h, "root/sheet/body/first")
		if firstZero.X != cardB.X {
			t.Fatalf("Padding(0) body content X = %v, want %v", firstZero.X, cardB.X)
		}
		update(h, v, func() { padMode = "start8" })
		firstStart := mustBounds(t, h, "root/sheet/body/first")
		if firstStart.X != cardB.X+8 {
			t.Fatalf("PaddingStart(8) body content X = %v, want %v", firstStart.X, cardB.X+8)
		}

		// Child(nil) and typed-nil leave body unmounted while preserving pinned footer.
		for _, mode := range []string{"nil", "typed-nil"} {
			update(h, v, func() { contentMode = mode })
			if h.Find("root/sheet/body") != nil || h.Find("root/sheet/apply") == nil {
				t.Fatalf("%s did not leave body empty while keeping footer", mode)
			}
		}
		noErrors(t, h)
	})
}

var testSheetBlockedAction = NewAction("test.sheet.blocked", Mutate)
var testSheetAllowedAction = NewAction("test.sheet.allowed", Mutate)

func TestSheetModalBehaviorAndFocusTrap(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		open := false
		dismissOnBackdrop := true
		hasBackdropSet := false
		dismissOnEscape := true
		hasFocusable := true
		hasTitle := true
		input := ""
		var log []string

		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().
				On(testSheetBlockedAction.Handle(func(*Cx) error { log = append(log, "blocked"); return nil })).
				On(testSheetAllowedAction.Handle(func(*Cx) error { log = append(log, "allowed"); return nil })).
				Child(
					Button("open", "Open").OnClick(func(*Cx) { open = true }),
					Button("behind", "Behind").OnClick(func(*Cx) { log = append(log, "behind") }),
				)
			if open {
				s := Sheet("sheet").Edge(SheetEdgeStart).DismissOnEscape(dismissOnEscape).
					OnDismiss(func(*Cx) { log = append(log, "dismiss"); open = false })
				if hasTitle {
					s.Title("Drawer")
				}
				if hasBackdropSet {
					s.DismissOnBackdrop(dismissOnBackdrop)
				}
				if hasFocusable {
					s.Child(
						TextField("name", input).OnChange(func(_ *Cx, s string) { input = s }),
						Button("save", "Save").Action(testSheetAllowedAction),
					)
				} else {
					s.Child(Text("Static content").ID("static"))
				}
				root.Child(s)
			}
			return root
		})

		h := headless(t, v)
		h.Run(func(a *App) {
			a.BindKeys(Key("mod-b", testSheetBlockedAction), Key("mod-s", testSheetAllowedAction))
		})

		h.Focus("root/open")
		pressKeys(t, h, "enter")
		if !open {
			t.Fatal("sheet did not open")
		}

		// Initial focus prefers first content focusable over close button.
		if got := h.Focused(); got != "root/sheet/body/name" {
			t.Fatalf("initial focus = %q, want root/sheet/body/name", got)
		}

		// Tab stays trapped inside the modal sheet (close -> name -> save -> close).
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/sheet/body/save" {
			t.Fatalf("Tab 1 = %q, want save", got)
		}
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/sheet/close" {
			t.Fatalf("Tab 2 = %q, want close", got)
		}
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/sheet/body/name" {
			t.Fatalf("Tab wrap = %q, want name", got)
		}

		// Background click, indirect blocked shortcut, and Agent OpActivate on background are blocked.
		_ = h.Click("root/behind")
		pressKeys(t, h, "mod-b")
		c, rev := agentHello(t, h, agent.CapMutate)
		_, err := c.Act(agent.ActParams{Rev: rev, Target: "root/behind", Op: agent.OpActivate})
		var ae *agent.Error
		if !errors.As(err, &ae) || ae.Code != agent.ErrDisabled {
			t.Fatalf("background Agent act err = %v, want ErrDisabled", err)
		}
		if len(log) != 0 {
			t.Fatalf("blocked interactions leaked: %v", log)
		}
		// Shortcut bound inside the modal runs normally.
		pressKeys(t, h, "mod-s")
		if !slices.Equal(log, []string{"allowed"}) {
			t.Fatalf("modal-exposed shortcut log = %v, want [allowed]", log)
		}
		log = nil

		// Right-click, middle-click, and inside-card click do NOT dismiss on backdrop.
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 360, Y: 200, Button: platform.PointerButtonSecondary, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 360, Y: 200, Button: platform.PointerButtonSecondary, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 360, Y: 200, Button: platform.PointerButtonMiddle, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 360, Y: 200, Button: platform.PointerButtonMiddle, Clicks: 1})
		})
		h.ClickAt(100, 200)
		if !open || len(log) != 0 {
			t.Fatalf("non-primary or inside click dismissed modal sheet: open=%v log=%v", open, log)
		}

		// Primary click on scrim (outside 320px sheet inside 400px viewport, e.g. x=360) dismisses by default and restores focus!
		h.ClickAt(360, 200)
		if open || !slices.Equal(log, []string{"dismiss"}) || h.Focused() != "root/open" {
			t.Fatalf("default scrim dismiss: open=%v log=%v focus=%q", open, log, h.Focused())
		}
		log = nil

		// DismissOnBackdrop(false) disables scrim click dismissal, while Escape still works.
		update(h, v, func() { open = true; hasBackdropSet = true; dismissOnBackdrop = false })
		h.ClickAt(360, 200)
		if !open || len(log) != 0 {
			t.Fatalf("DismissOnBackdrop(false) closed on scrim click")
		}
		pressKeys(t, h, "escape")
		if open || !slices.Equal(log, []string{"dismiss"}) || h.Focused() != "root/open" {
			t.Fatalf("Escape dismiss: open=%v log=%v focus=%q", open, log, h.Focused())
		}
		log = nil

		// DismissOnEscape(false) ignores Escape.
		update(h, v, func() { open = true; dismissOnEscape = false })
		pressKeys(t, h, "escape")
		if !open || len(log) != 0 {
			t.Fatalf("DismissOnEscape(false) closed on Escape")
		}

		// Fallback focus priority: static body + close button -> close button; no close button -> sheet root itself.
		update(h, v, func() { hasFocusable = false })
		if got := h.Focused(); got != "root/sheet/close" {
			t.Fatalf("static body + close focus = %q, want root/sheet/close", got)
		}
		update(h, v, func() { hasTitle = false })
		if got := h.Focused(); got != "root/sheet" {
			t.Fatalf("static body without close focus = %q, want root/sheet", got)
		}
		noErrors(t, h)
	})

	// Modal replacement returns focus to original opener (not the replaced sheet).
	t.Run("modal-replacement-returns-focus", func(t *testing.T) {
		step := 0
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Child(Button("open", "Open").OnClick(func(*Cx) { step = 1 }))
			switch step {
			case 1:
				root.Child(Sheet("first").Title("First").
					Child(Button("next", "Next").OnClick(func(*Cx) { step = 2 })))
			case 2:
				root.Child(Sheet("second").Title("Second").
					OnDismiss(func(*Cx) { step = 0 }).
					Child(Button("done", "Done").OnClick(func(*Cx) { step = 0 })))
			}
			return root
		})
		h := headless(t, v)
		h.Focus("root/open")
		pressKeys(t, h, "enter")
		if h.Focused() != "root/first/body/next" {
			t.Fatalf("first sheet focus = %q", h.Focused())
		}
		pressKeys(t, h, "enter")
		if step != 2 || h.Focused() != "root/second/body/done" {
			t.Fatalf("second sheet focus = %q (step=%d)", h.Focused(), step)
		}
		pressKeys(t, h, "escape")
		if step != 0 || h.Focused() != "root/open" {
			t.Fatalf("after replacement close focus = %q (step=%d), want root/open", h.Focused(), step)
		}
		noErrors(t, h)
	})
}

func TestSheetNonModalBehaviorAndTabOrder(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trig Ref
		open := false
		dismissOnBackdrop := false
		orderBeforeModal := false
		dismissOnEscape := true
		focusOnOpen := true
		withTrigger := true
		hasFocusable := true
		hasTitle := true
		mainClicks, trigClicks, dismisses := 0, 0, 0
		mainText := ""

		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().AlignItems(Start).Gap(6).Child(
				Button("before", "Before"),
				Button("trig", "Inspector").Ref(&trig).OnClick(func(*Cx) {
					trigClicks++
					open = !open
				}),
				Button("after-trig", "After Trig"),
				Div().ID("decl").Column().AlignItems(Start).Child(
					Button("decl-first", "Decl First"),
				),
				Button("main-btn", "Main Action").OnClick(func(*Cx) { mainClicks++ }),
				TextField("main-input", mainText).OnChange(func(_ *Cx, s string) { mainText = s }).Width(180),
			)
			if open {
				s := Sheet("inspector").Edge(SheetEdgeEnd).Size(140).
					DismissOnEscape(dismissOnEscape).
					FocusOnOpen(focusOnOpen).
					OnDismiss(func(*Cx) { dismisses++; open = false })
				if orderBeforeModal {
					s.DismissOnBackdrop(dismissOnBackdrop).Modal(false)
				} else {
					s.Modal(false).DismissOnBackdrop(dismissOnBackdrop)
				}
				if withTrigger {
					s.Trigger(&trig)
				}
				if hasTitle {
					s.Title("Inspector")
				}
				if hasFocusable {
					s.Child(Button("prop1", "Prop 1"), Button("prop2", "Prop 2"))
				} else {
					s.Child(Text("Readonly").ID("ro"))
				}
				decl := root.children[3].(*DivElement)
				decl.Child(s, Button("decl-last", "Decl Last"))
			} else {
				decl := root.children[3].(*DivElement)
				decl.Child(Button("decl-last", "Decl Last"))
			}
			return root
		})

		h := headless(t, v)

		// Open with keyboard: FocusOnOpen(true) focuses content first (prop1), preserving focusVisible.
		h.Focus("root/trig")
		pressKeys(t, h, "enter")
		if !open || h.Focused() != "root/decl/inspector/body/prop1" || !h.w.focusVisible {
			t.Fatalf("open non-modal: open=%v focus=%q visible=%v", open, h.Focused(), h.w.focusVisible)
		}
		if n := presentedNode(h, "root/decl/inspector"); n == nil || n.layer == nil || n.layer.popover || n.layer.sheetEdge == 0 || n.layer.scrim {
			t.Fatalf("unexpected non-modal layer flags: node=%v", n)
		}

		// Tab order follows natural header->body DOM order after Trigger (close sits before prop1),
		// flowing cleanly past the sheet to after-trig without trapping or dismissing.
		wantForward := []string{
			"root/decl/inspector/body/prop2",
			"root/after-trig",
			"root/decl/decl-first",
			"root/decl/decl-last",
			"root/main-btn",
			"root/main-input",
			"root/before",
			"root/trig",
			"root/decl/inspector/close",
			"root/decl/inspector/body/prop1",
		}
		for i, want := range wantForward {
			pressKeys(t, h, "tab")
			if got := h.Focused(); got != want {
				t.Fatalf("Tab step %d: focus=%q, want %q", i, got, want)
			}
		}
		// Shift+Tab from prop1 returns through close to trig; forward Tab from trig walks close -> prop1 -> prop2 -> after-trig.
		for i, want := range []string{"root/decl/inspector/close", "root/trig"} {
			pressKeys(t, h, "shift-tab")
			if got := h.Focused(); got != want {
				t.Fatalf("Shift+Tab step %d: focus=%q, want %q", i, got, want)
			}
		}
		for i, want := range []string{
			"root/decl/inspector/close",
			"root/decl/inspector/body/prop1",
			"root/decl/inspector/body/prop2",
			"root/after-trig",
		} {
			pressKeys(t, h, "tab")
			if got := h.Focused(); got != want {
				t.Fatalf("trig->sheet Tab step %d: focus=%q, want %q", i, got, want)
			}
		}
		if !open || dismisses != 0 {
			t.Fatalf("Tab closed non-modal sheet: open=%v dismisses=%d", open, dismisses)
		}

		// Default DismissOnBackdrop(false): background clicks, typing, and Agent actions keep sheet open.
		must(t, h.Click("root/main-btn"))
		must(t, h.Click("root/main-input"))
		h.Type("abc")
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/main-btn", Op: agent.OpActivate}); err != nil {
			t.Fatal(err)
		}
		if !open || mainClicks != 2 || mainText != "abc" || dismisses != 0 {
			t.Fatalf("background interaction affected non-modal sheet: open=%v clicks=%d text=%q dismisses=%d",
				open, mainClicks, mainText, dismisses)
		}

		// Escape while focus is outside (root/main-input) closes non-modal sheet and preserves external focus.
		pressKeys(t, h, "escape")
		if open || dismisses != 1 || h.Focused() != "root/main-input" {
			t.Fatalf("Esc close while external focus: open=%v dismisses=%d focus=%q, want false 1 root/main-input",
				open, dismisses, h.Focused())
		}

		// Escape while focus is inside closes non-modal sheet, returns focus to Trigger, and shows focus ring.
		must(t, h.Click("root/trig"))
		if !open || h.Focused() != "root/decl/inspector/body/prop1" {
			t.Fatalf("reopen non-modal focus: open=%v focus=%q", open, h.Focused())
		}
		pressKeys(t, h, "escape")
		if open || dismisses != 2 || h.Focused() != "root/trig" || !h.w.focusVisible {
			t.Fatalf("Esc close non-modal: open=%v dismisses=%d focus=%q visible=%v", open, dismisses, h.Focused(), h.w.focusVisible)
		}

		// Click close button inside non-modal sheet closes and returns focus to Trigger.
		must(t, h.Click("root/trig"))
		if !open {
			t.Fatal("reopen failed")
		}
		must(t, h.Click("root/decl/inspector/close"))
		if open || dismisses != 3 || h.Focused() != "root/trig" {
			t.Fatalf("close button non-modal: open=%v dismisses=%d focus=%q", open, dismisses, h.Focused())
		}

		// FocusOnOpen(false) leaves focus on opener; DismissOnEscape(false) ignores Escape.
		update(h, v, func() { focusOnOpen = false; dismissOnEscape = false })
		h.Focus("root/trig")
		pressKeys(t, h, "enter")
		if !open || h.Focused() != "root/trig" {
			t.Fatalf("FocusOnOpen(false) moved focus to %q", h.Focused())
		}
		pressKeys(t, h, "escape")
		if !open || dismisses != 3 {
			t.Fatalf("DismissOnEscape(false) closed on Escape")
		}

		// Chaining DismissOnBackdrop(true) before Modal(false) enables light dismiss & trigger suppression.
		update(h, v, func() {
			orderBeforeModal = true
			dismissOnBackdrop = true
			focusOnOpen = true
			dismissOnEscape = true
		})
		h.Focus("root/decl/inspector/body/prop1")
		beforeTrigClicks := trigClicks
		// Click trigger: closes sheet and suppresses trigger OnClick.
		must(t, h.Click("root/trig"))
		if open || trigClicks != beforeTrigClicks || dismisses != 4 {
			t.Fatalf("light-dismiss trigger suppression: open=%v trigClicks=%d->%d dismisses=%d",
				open, beforeTrigClicks, trigClicks, dismisses)
		}

		// Re-open, then click outside without Trigger set (declared inside root/decl): still closes!
		update(h, v, func() { withTrigger = false })
		must(t, h.Click("root/trig"))
		if !open {
			t.Fatal("reopen without trigger failed")
		}
		must(t, h.Click("root/main-btn"))
		if open || dismisses != 5 || h.Focused() != "root/main-btn" {
			t.Fatalf("light-dismiss click outside without trigger: open=%v dismisses=%d focus=%q",
				open, dismisses, h.Focused())
		}

		// Text-only non-modal sheet without close button makes card focusable in Tab order.
		update(h, v, func() { hasFocusable = false; hasTitle = false; dismissOnBackdrop = false; open = true })
		h.Focus("root/decl/decl-first")
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/inspector" {
			t.Fatalf("text-only non-modal Tab = %q, want root/decl/inspector", got)
		}
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/decl-last" {
			t.Fatalf("Tab past text-only non-modal = %q, want decl-last", got)
		}
		noErrors(t, h)
	})
}

func TestSheetNestedPopupsDismissOrder(t *testing.T) {
	for _, modal := range []bool{true, false} {
		modeName := "modal"
		if !modal {
			modeName = "nonmodal-light-dismiss"
		}
		for _, kind := range []string{"select", "menu", "popover"} {
			t.Run(modeName+"-"+kind, func(t *testing.T) {
				inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
					var outerTrig, popTrig Ref
					open := false
					popOpen := false
					selIdx := 0

					v := newView(func(*Cx) Element {
						root := Div().ID("root").Child(
							Button("open", "Open").Ref(&outerTrig).OnClick(func(*Cx) { open = true }),
						)
						if open {
							var inner Element
							switch kind {
							case "select":
								opts := []string{"Alpha", "Beta"}
								inner = SelectStrings("pick", opts).SelectedKey(opts[selIdx]).
									OnSelect(func(_ *Cx, _ string, item string) {
										if item == "Beta" {
											selIdx = 1
										} else {
											selIdx = 0
										}
									})
							case "menu":
								inner = Button("more", "More").Menu(MenuItem{Title: "One"})
							case "popover":
								box := Div().ID("box").Child(
									Button("ptrig", "Pop").Ref(&popTrig).OnClick(func(*Cx) { popOpen = !popOpen }),
								)
								if popOpen {
									box.Child(Popover("pop").Trigger(&popTrig).Label("Details").
										OnDismiss(func(*Cx) { popOpen = false }).
										Content(Button("pin", "Inside Pop")))
								}
								inner = box
							}
							root.Child(Sheet("sheet").Edge(SheetEdgeStart).Modal(modal).
								DismissOnBackdrop(true).Trigger(&outerTrig).Title("Sheet").
								Child(inner).
								OnDismiss(func(*Cx) { popOpen = false; open = false }))
						}
						return root
					})

					h := headless(t, v)
					h.Focus("root/open")
					pressKeys(t, h, "enter")
					if !open {
						t.Fatal("sheet failed to open")
					}

					var trigID, popupID string
					switch kind {
					case "select":
						trigID = "root/sheet/body/pick"
						popupID = "root/sheet/body/pick/options"
					case "menu":
						trigID = "root/sheet/body/more"
						popupID = "root/sheet/body/more/menu"
					case "popover":
						trigID = "root/sheet/body/box/ptrig"
						popupID = "root/sheet/body/box/pop"
					}

					// Open nested popup inside Sheet.
					must(t, h.Click(trigID))
					if h.Find(popupID) == nil {
						t.Fatalf("nested %s (%s) did not open", kind, popupID)
					}

					// First backdrop / outside click closes ONLY the nested popup, keeping Sheet open.
					h.ClickAt(360, 200)
					if h.Find(popupID) != nil {
						t.Fatalf("first outside click did not close nested %s", kind)
					}
					if !open || h.Find("root/sheet") == nil {
						t.Fatalf("first outside click also closed sheet (modal=%v open=%v)", modal, open)
					}

					// Second backdrop / outside click closes the Sheet and returns/clears cleanly.
					h.ClickAt(360, 200)
					if open || h.Find("root/sheet") != nil {
						t.Fatalf("second outside click did not close sheet (modal=%v open=%v)", modal, open)
					}

					// Re-open Sheet and nested popup, test Escape priority.
					h.Focus("root/open")
					pressKeys(t, h, "enter")
					must(t, h.Click(trigID))
					if h.Find(popupID) == nil {
						t.Fatalf("reopened nested %s missing", kind)
					}
					pressKeys(t, h, "escape")
					if h.Find(popupID) != nil || !open {
						t.Fatalf("first Escape: popup=%v open=%v", h.Find(popupID), open)
					}
					pressKeys(t, h, "escape")
					if open || h.Focused() != "root/open" {
						t.Fatalf("second Escape: open=%v focus=%q", open, h.Focused())
					}
					noErrors(t, h)
				})
			})
		}
	}

	// Toast above modal Sheet: clicking toast action does not dismiss Sheet.
	t.Run("toast-above-modal-sheet", func(t *testing.T) {
		open, actions := true, 0
		v := newView(func(*Cx) Element {
			root := Div().ID("root")
			if open {
				root.Child(Sheet("sheet").Title("Sheet").
					Child(Button("toast", "Show Toast").OnClick(func(cx *Cx) {
						cx.Toast(Toast{Text: "Done", Action: "Undo", OnAction: func(*Cx) { actions++ }})
					})).
					OnDismiss(func(*Cx) { open = false }))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/sheet/body/toast"))
		must(t, h.Click("toasts/t1/action"))
		if actions != 1 || !open || h.Find("root/sheet") == nil {
			t.Fatalf("toast action dismissed sheet: actions=%d open=%v", actions, open)
		}
		noErrors(t, h)
	})
}

func TestSheetSemanticsRolesAndAccessKit(t *testing.T) {
	role := RoleDialog
	customLabel := ""
	modal := true
	v := newView(func(*Cx) Element {
		s := Sheet("panel").Title("Navigation").Modal(modal).Child(Text("Link").ID("lnk"))
		if role != RoleDialog {
			s.Role(role)
		}
		if customLabel != "" {
			s.Label(customLabel)
		}
		return Div().ID("root").Child(s)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
	defer h.Close()

	check := func(wantRole Role, wantLabel string, wantModal bool) {
		t.Helper()
		sn := h.Find("root/panel")
		if sn == nil || sn.Role != string(wantRole) || sn.Label != wantLabel || sn.Modal != wantModal {
			t.Fatalf("Agent SemNode = %+v, want role=%q label=%q modal=%v", sn, wantRole, wantLabel, wantModal)
		}
		ax := axNode(sn, nil)
		if ax.Role != string(wantRole) || ax.Label != wantLabel || ax.Modal != wantModal {
			t.Fatalf("AXNode = %+v, want role=%q label=%q modal=%v", ax, wantRole, wantLabel, wantModal)
		}
	}

	check(RoleDialog, "Navigation", true)
	update(h, v, func() { role = RoleNavigation; customLabel = "Main Menu" })
	check(RoleNavigation, "Main Menu", true)
	update(h, v, func() { role = RoleComplementary; customLabel = "Inspector"; modal = false })
	check(RoleComplementary, "Inspector", false)
	noErrors(t, h)
}

func TestSheetMotionAndReducedMotion(t *testing.T) {
	// Test slide direction across all four edges and LTR/RTL + scrim fade + repaint fast path.
	for _, tc := range []struct {
		name  string
		edge  SheetEdge
		dir   LayoutDirection
		modal bool
		wantX float32
		wantY float32
	}{
		{"start-ltr", SheetEdgeStart, LayoutDirectionLeftToRight, true, -160, 0},
		{"start-rtl", SheetEdgeStart, LayoutDirectionRightToLeft, true, 160, 0},
		{"end-ltr", SheetEdgeEnd, LayoutDirectionLeftToRight, false, 160, 0},
		{"end-rtl", SheetEdgeEnd, LayoutDirectionRightToLeft, false, -160, 0},
		{"bottom", SheetEdgeBottom, LayoutDirectionLeftToRight, true, 0, 180},
		{"top", SheetEdgeTop, LayoutDirectionLeftToRight, false, 0, -180},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open := false
			v := newView(func(*Cx) Element {
				root := Div().ID("root")
				if open {
					root.Child(Sheet("s").Edge(tc.edge).Modal(tc.modal).Title("Slide").
						OnDismiss(func(*Cx) { open = false }).
						Child(Text("Item").ID("item")))
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, LayoutDirection: tc.dir, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) {
				th := LightTheme()
				th.DurationFast = 100 * time.Millisecond
				th.DurationMedium = 200 * time.Millisecond
				th.EasingEnter = Linear
				th.EasingExit = Linear
				a.SetTheme(th)
			})

			update(h, v, func() { open = true })
			rev := h.Rev()
			h.Advance(100 * time.Millisecond) // midpoint of DurationMedium (200ms)
			h.do(func() {
				f := h.w.presented
				n := f.byID.get("root/s")
				if n == nil {
					t.Fatal("sheet node missing")
				}
				fx, moving := f.motionOf(n)
				if !moving || fx.shift.X != tc.wantX || fx.shift.Y != tc.wantY || fx.alpha != 1 || fx.scale != 0 {
					t.Fatalf("enter midpoint fx = %+v, want shift=(%v,%v) alpha=1 scale=0", fx, tc.wantX, tc.wantY)
				}
				if !f.repainted {
					t.Fatal("sheet animation frame did not use repaint fast path")
				}
				if tc.modal {
					// Scrim already completed fast fade (100ms) and did not allocate a full-window group layer.
					for _, l := range f.scene.Layers {
						if l.Bounds.W >= 600 && l.Bounds.H >= 400 {
							t.Error("modal sheet scrim allocated a full-window group layer")
						}
					}
				}
			})
			if tc.modal {
				if q := quadOf(t, h, Black); !close01(q.Fill.A, 0.35) {
					t.Fatalf("modal scrim alpha = %v, want 0.35", q.Fill.A)
				}
			} else if len(quads(h, Black)) != 0 {
				t.Fatal("non-modal sheet drew a backdrop scrim")
			}
			if h.Rev() != rev {
				t.Fatalf("enter animation bumped semantic revision %d -> %d", rev, h.Rev())
			}

			// Settle enter, then close and check exit ghost midpoint (DurationFast = 100ms).
			h.Advance(100 * time.Millisecond)
			if h.Animating() {
				t.Fatal("sheet enter did not settle")
			}
			update(h, v, func() { open = false })
			h.Advance(50 * time.Millisecond)
			h.do(func() {
				f := h.w.presented
				if len(f.exitGhosts()) != 1 || !f.repainted {
					t.Fatalf("exit ghosts=%d repainted=%v, want 1 and true", len(f.exitGhosts()), f.repainted)
				}
				g := f.exitGhosts()[0]
				if g.id != "root/s" || !close01(g.p, 0.5) {
					t.Fatalf("exit ghost id=%q p=%v", g.id, g.p)
				}
			})

			// Interrupt exit mid-flight by reopening: must resume smoothly via ghostReturn.
			update(h, v, func() { open = true })
			h.do(func() {
				f := h.w.presented
				n := f.byID.get("root/s")
				if !f.returningFromExit("root/s") {
					t.Fatal("reopening during exit did not trigger returningFromExit")
				}
				fx, moving := f.motionOf(n)
				if !moving || !close01(fx.shift.X, tc.wantX) || !close01(fx.shift.Y, tc.wantY) {
					t.Fatalf("reopen initial return shift = %+v, want (%v,%v)", fx, tc.wantX, tc.wantY)
				}
			})
			h.Advance(200 * time.Millisecond)
			if h.Animating() {
				t.Fatal("reopened sheet did not settle")
			}
			noErrors(t, h)
		})
	}

	// Reduced motion modes: MotionWithoutMovement converts slide to in-place fade; MotionInstant snaps immediately.
	t.Run("reduced-motion", func(t *testing.T) {
		open := false
		v := newView(func(*Cx) Element {
			root := Div().ID("root")
			if open {
				root.Child(Sheet("s").Edge(SheetEdgeStart).Title("Reduced").Child(Text("Body")))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) {
			th := LightTheme()
			th.DurationFast, th.DurationMedium = 100*time.Millisecond, 200*time.Millisecond
			th.EasingEnter, th.EasingExit = Linear, Linear
			a.SetTheme(th)
		})

		setTestMotionMode(h, platform.MotionWithoutMovement)
		update(h, v, func() { open = true })
		h.Advance(100 * time.Millisecond)
		h.do(func() {
			f := h.w.presented
			n := f.byID.get("root/s")
			fx, moving := f.motionOf(n)
			if !moving || fx.shift != (Point{}) || !close01(fx.alpha, 0.5) {
				t.Fatalf("MotionWithoutMovement enter = %+v, want shift=(0,0) alpha=0.5", fx)
			}
		})
		h.Advance(100 * time.Millisecond)
		update(h, v, func() { open = false })
		h.Advance(50 * time.Millisecond)
		h.do(func() {
			f := h.w.presented
			fades := 0
			for _, l := range f.scene.Layers {
				if close01(l.Opacity, 0.5) && l.Scale == 1 {
					fades++
				}
			}
			if fades != 1 {
				t.Fatalf("MotionWithoutMovement exit fade layers = %d, want 1", fades)
			}
		})
		h.Advance(50 * time.Millisecond)

		setTestMotionMode(h, platform.MotionInstant)
		update(h, v, func() { open = true })
		if h.Animating() || h.Find("root/s") == nil {
			t.Fatalf("MotionInstant enter animating=%v node=%v", h.Animating(), h.Find("root/s"))
		}
		update(h, v, func() { open = false })
		if h.Animating() || h.Find("root/s") != nil {
			t.Fatalf("MotionInstant exit animating=%v node=%v", h.Animating(), h.Find("root/s"))
		}
		noErrors(t, h)
	})
}

func TestSheetSteadyZeroAllocs(t *testing.T) {
	for _, modal := range []bool{true, false} {
		name := "modal"
		if !modal {
			name = "nonmodal"
		}
		t.Run(name, func(t *testing.T) {
			var trig Ref
			open := true
			v := newView(func(*Cx) Element {
				root := Div().ID("root").Column().Child(
					Button("trig", "Open").Ref(&trig),
					Button("other", "Other"),
				)
				if open {
					root.Child(Sheet("s").Modal(modal).Trigger(&trig).Title("Panel").
						OnDismiss(func(*Cx) { open = false }).
						Child(Button("inside", "Inside")))
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true})
			defer h.Close()
			h.Advance(500 * time.Millisecond)
			noErrors(t, h)

			h.do(func() {
				f := h.w.presented
				other := f.byID.get("root/other")
				if other == nil {
					t.Fatal("missing node")
				}
				if allocs := testing.AllocsPerRun(100, func() {
					if h.w.needsFrame {
						t.Fatal("steady open sheet unexpectedly needs frame")
					}
					h.w.commitPopoverFocus(f, f, focusState{focus: h.w.focus, visible: h.w.focusVisible})
					h.w.commitPopoverWarnings(f)
					if !modal {
						h.w.dismissFromFocus(other)
					}
				}); allocs != 0 {
					t.Fatalf("steady %s sheet allocated %.2f times per run, want 0", name, allocs)
				}
			})
		})
	}
}

func TestSheetRenderedPixels(t *testing.T) {
	toRGB := func(c Color) [3]uint8 {
		return [3]uint8{uint8(c.R*255 + 0.5), uint8(c.G*255 + 0.5), uint8(c.B*255 + 0.5)}
	}
	maxDiff := func(a, b [3]uint8) int {
		best := 0
		for i := range 3 {
			d := int(a[i]) - int(b[i])
			if d < 0 {
				d = -d
			}
			if d > best {
				best = d
			}
		}
		return best
	}

	const scale = 2.0
	for _, tc := range []struct {
		name     string
		theme    *Theme
		darkMode bool
	}{
		{"light", LightTheme(), false},
		{"dark", DarkTheme(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.theme
			open := false
			modal := true
			edge := SheetEdgeStart
			rtl := false
			v := newView(func(*Cx) Element {
				dir := LayoutDirectionLeftToRight
				if rtl {
					dir = LayoutDirectionRightToLeft
				}
				root := Div().ID("root").SizeFull().LayoutDirection(dir).Background(th.Background).
					Padding(20).Child(Text("Main Canvas").ID("main"))
				if open {
					root.Child(Sheet("sheet").Edge(edge).Modal(modal).Title("Details").
						Size(220).
						OnDismiss(func(*Cx) { open = false }).
						Child(Text("Sheet Body").ID("body-txt")).
						Footer(Button("done", "Done")))
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 360, Scale: scale, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			if tc.darkMode {
				h.Run(func(a *App) { a.SetTheme(th) })
				h.Advance(time.Second)
			}
			noErrors(t, h)

			snap := func() func(px, py int) [3]uint8 {
				t.Helper()
				img, err := h.Screenshot()
				if errors.Is(err, ErrNoRenderer) {
					t.Skip(err)
				}
				if err != nil {
					t.Fatal(err)
				}
				return func(px, py int) [3]uint8 {
					c := img.RGBAAt(px, py)
					return [3]uint8{c.R, c.G, c.B}
				}
			}
			toPhys := func(v float32) int { return int(math.Round(float64(v) * scale)) }
			countDiff := func(atPhys func(int, int) [3]uint8, base [3]uint8, b Rect, minDiff int) int {
				x0, y0 := int(math.Floor(float64(b.X)*scale)), int(math.Floor(float64(b.Y)*scale))
				x1, y1 := int(math.Ceil(float64(b.X+b.Width)*scale)), int(math.Ceil(float64(b.Y+b.Height)*scale))
				hits := 0
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						if maxDiff(atPhys(x, y), base) >= minDiff {
							hits++
						}
					}
				}
				return hits
			}

			bgWant := toRGB(th.Background)
			surfWant := toRGB(th.Surface)

			// 1. Modal Start LTR: dimmed backdrop on right half, sheet surface & text ink on left 220px.
			update(h, v, func() { open = true; modal = true; edge = SheetEdgeStart; rtl = false })
			h.Advance(time.Second)
			modalPhys := snap()
			sheetB := mustBounds(t, h, "root/sheet")
			bodyTxtB := mustBounds(t, h, "root/sheet/body/body-txt")
			if sheetB != (Rect{0, 0, 220, 360}) {
				t.Fatalf("modal start sheet bounds = %+v", sheetB)
			}
			if d := maxDiff(modalPhys(toPhys(110), toPhys(180)), surfWant); d > 8 {
				t.Errorf("sheet surface RGB=%v, want %v", modalPhys(toPhys(110), toPhys(180)), surfWant)
			}
			if hits := countDiff(modalPhys, surfWant, bodyTxtB, 30); hits < 20 {
				t.Errorf("sheet body text ink hits=%d, want >= 20", hits)
			}
			// Scrim outside sheet (x=450) should be visibly dimmed compared to background.
			scrimSample := modalPhys(toPhys(450), toPhys(180))
			if maxDiff(scrimSample, bgWant) < 10 {
				t.Errorf("modal scrim sample RGB=%v too close to bg=%v", scrimSample, bgWant)
			}

			// 2. Non-modal Start RTL: docks on right (380..600), left area stays exact background (no scrim).
			update(h, v, func() { modal = false; rtl = true })
			h.Advance(time.Second)
			rtlPhys := snap()
			sheetB = mustBounds(t, h, "root/sheet")
			if sheetB != (Rect{380, 0, 220, 360}) {
				t.Fatalf("non-modal RTL start sheet bounds = %+v", sheetB)
			}
			bgSample := rtlPhys(toPhys(150), toPhys(180))
			if d := maxDiff(bgSample, bgWant); d > 4 {
				t.Errorf("non-modal background sample RGB=%v, want %v", bgSample, bgWant)
			}

			// 3. Bottom modal sheet: docks at bottom (140..360) and closes cleanly without ghost artifacts.
			update(h, v, func() { modal = true; edge = SheetEdgeBottom; rtl = false })
			h.Advance(time.Second)
			sheetB = mustBounds(t, h, "root/sheet")
			if sheetB != (Rect{0, 140, 600, 220}) {
				t.Fatalf("modal bottom sheet bounds = %+v", sheetB)
			}
			update(h, v, func() { open = false })
			h.Advance(time.Second)
			closedPhys := snap()
			if leftovers := countDiff(closedPhys, bgWant, Rect{0, 130, 600, 230}, 4); leftovers != 0 {
				t.Errorf("closed sheet left %d non-background pixels", leftovers)
			}
			noErrors(t, h)
		})
	}
}

func TestIsNilElement(t *testing.T) {
	var nilDiv *DivElement
	var nilText *TextElement
	var nilBtn *ButtonElement
	var nilChk *CheckboxElement
	var nilTF *TextFieldElement
	var nilTA *TextAreaElement
	var nilWV *WebViewElement
	var nilEmbed *embedEl
	var nilSheet *SheetElement

	for _, el := range []Element{
		nil,
		nilDiv,
		nilText,
		nilBtn,
		nilChk,
		nilTF,
		nilTA,
		nilWV,
		nilEmbed,
		nilSheet,
	} {
		if !isNilElement(el) {
			t.Fatalf("isNilElement(%T) = false, want true", el)
		}
	}

	for _, el := range []Element{
		Div(),
		Text("hi"),
		Button("ok", "OK"),
		Sheet("s"),
	} {
		if isNilElement(el) {
			t.Fatalf("isNilElement(%T) = true, want false", el)
		}
	}
}

func TestSheetCloseButtonUsesAppStrings(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").SizeFull().Child(
			Sheet("panel").Open(true).Title("Inspector").Child(Text("Body")),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 360, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if n := h.Tree().Find("root/panel/close"); n == nil || n.Label != "Close" {
		t.Fatalf("default sheet close label = %+v, want %q", n, "Close")
	}

	h.Run(func(a *App) { a.SetStrings(Strings{Close: "关闭面板"}) })
	if n := h.Tree().Find("root/panel/close"); n == nil || n.Label != "关闭面板" {
		t.Fatalf("custom sheet close label = %+v, want %q", n, "关闭面板")
	}

	h.Run(func(a *App) { a.SetStrings(Strings{}) })
	if n := h.Tree().Find("root/panel/close"); n == nil || n.Label != "Close" {
		t.Fatalf("reset sheet close label = %+v, want %q", n, "Close")
	}
	noErrors(t, h)
}
