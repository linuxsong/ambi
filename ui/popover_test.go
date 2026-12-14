package ui

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestPopoverAppearanceSemanticsAndContent(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		th := LightTheme()
		mode := "first"
		hidden := false
		v := newView(func(cx *Cx) Element {
			p := Popover("card").Label("Details")
			switch mode {
			case "first":
				p.Content(Text("Replaced").ID("old")).Content(Div().ID("body").Child(Text("Hello").ID("msg")))
			case "nil":
				p.Content(Text("Replaced").ID("old")).Content(nil)
			case "typed-nil":
				var empty *DivElement
				p.Content(Text("Replaced").ID("old")).Content(empty)
			case "unlabeled":
				p = Popover("card").Content(Text("No label").ID("msg"))
			}
			if hidden {
				p.Hidden(true)
			}
			return Div().ID("root").Column().Child(Text("Anchor").ID("anchor"), p)
		})
		h := headless(t, v)
		noErrors(t, h)

		sn := h.Find("root/card")
		if sn == nil || sn.Role != string(RoleDialog) || sn.Label != "Details" || sn.Modal {
			t.Fatalf("popover semantics = %+v", sn)
		}
		ax := axNode(sn, nil)
		if ax.Role != string(RoleDialog) || ax.Label != "Details" || ax.Modal {
			t.Fatalf("popover AXNode = %+v", ax)
		}
		n := presentedNode(h, "root/card")
		if n == nil {
			t.Fatal("popover node missing")
		}
		if n.style.bg != th.Surface || n.style.borderC != th.Border || n.style.borderW != ([4]float32{1, 1, 1, 1}) ||
			n.style.radii != ([4]float32{th.Radius, th.Radius, th.Radius, th.Radius}) || n.style.shadowValue() == (BoxShadow{}) {
			t.Fatalf("popover card style = %+v", n.style)
		}
		if got := n.style.padding; got != ([4]float32{12, 12, 12, 12}) {
			t.Fatalf("popover padding = %v, want 12 on all sides", got)
		}
		if h.Find("root/card/body/msg") == nil || h.Find("root/card/old") != nil {
			t.Fatal("Content did not replace previous element")
		}

		for _, cleared := range []string{"nil", "typed-nil"} {
			update(h, v, func() { mode = cleared })
			if pn := presentedNode(h, "root/card"); pn == nil || len(pn.children) != 0 {
				t.Fatalf("%s did not clear popover content: %+v", cleared, pn)
			}
		}

		// Unlabeled popover is allowed without error; screen readers see empty label.
		update(h, v, func() { mode = "unlabeled" })
		noErrors(t, h)
		if sn := h.Find("root/card"); sn == nil || sn.Role != string(RoleDialog) || sn.Label != "" {
			t.Fatalf("unlabeled popover = %+v", sn)
		}

		// Hidden popover is not rendered or exposed in semantics.
		update(h, v, func() { hidden = true })
		if h.Find("root/card") != nil || presentedNode(h, "root/card") != nil {
			t.Fatal("hidden popover still present")
		}
	})
}

func TestPopoverPlacement(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft

	// With Trigger set (without AnchorRect), placement anchors to the Trigger element
	// rather than the declaring container, including Beside in LTR and RTL.
	for _, tc := range []struct {
		name       string
		dir        LayoutDirection
		above      bool
		beside     bool
		gap        float32
		hasGap     bool
		useTrigger bool
		attachRef  bool
		anchorRect *Rect
		wantX      float32
		wantY      float32
	}{
		{"below trigger LTR", ltr, false, false, 0, false, true, true, nil, 150, 100 + 24 + 4},
		{"below trigger RTL", rtl, false, false, 0, false, true, true, nil, 150 + 40 - 60, 100 + 24 + 4},
		{"above trigger", ltr, true, false, 6, true, true, true, nil, 150, 100 - 20 - 6},
		{"beside trigger LTR", ltr, false, true, 8, true, true, true, nil, 150 + 40 + 8, 100 - 8},
		{"beside trigger RTL", rtl, false, true, 8, true, true, true, nil, 150 - 60 - 8, 100 - 8},
		{"AnchorRect overrides trigger", ltr, false, false, 4, true, true, true, &Rect{X: 20, Y: 30, Width: 25, Height: 10}, 20, 44},
		{"unattached Ref falls back to declaring parent", ltr, false, false, 0, false, true, false, nil, 10, 40 + 30 + 4},
		{"no trigger uses declaring parent", ltr, false, true, 5, true, false, false, nil, 10 + 260 + 5, 40 - 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trigger Ref
			v := newView(func(*Cx) Element {
				btn := Button("trigger", "Go").Absolute().Left(150).Top(100).Width(40).Height(24)
				if tc.attachRef {
					btn.Ref(&trigger)
				}
				p := Popover("pop").Label("Info").Padding(0).Border(0, Transparent).Radius(0).
					Content(Div().Width(60).Height(20)).OnDismiss(func(*Cx) {})
				if tc.useTrigger {
					p.Trigger(&trigger)
				}
				if tc.above {
					p.Above()
				}
				if tc.beside {
					p.Beside()
				}
				if tc.hasGap {
					p.Gap(tc.gap)
				}
				if tc.anchorRect != nil {
					p.AnchorRect(*tc.anchorRect)
				}
				decl := Div().ID("decl").Absolute().Left(10).Top(40).Width(260).Height(30).Child(p)
				return Div().ID("root").SizeFull().Child(btn, decl)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, LayoutDirection: tc.dir, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			got := mustBounds(t, h, "root/decl/pop")
			want := Rect{X: tc.wantX, Y: tc.wantY, Width: 60, Height: 20}
			if got != want {
				t.Fatalf("popover bounds = %+v, want %+v", got, want)
			}
		})
	}
}

func TestPopoverDismissRules(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trigger Ref
		open := true
		triggerClicks, otherClicks, dismisses := 0, 0, 0
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Gap(8).Padding(12).Child(
				Button("trigger", "Toggle").Ref(&trigger).OnClick(func(*Cx) {
					triggerClicks++
					open = true
				}),
				Button("other", "Other").OnClick(func(*Cx) { otherClicks++ }),
			)
			if open {
				root.Child(Popover("pop").Label("Options").Trigger(&trigger).
					OnDismiss(func(*Cx) {
						dismisses++
						open = false
					}).
					Content(Button("inside", "Inside")))
			}
			return root
		})
		h := headless(t, v)

		// Click on trigger closes popover and suppresses trigger's OnClick.
		must(t, h.Click("root/trigger"))
		if open || dismisses != 1 || triggerClicks != 0 {
			t.Fatalf("click trigger: open=%v dismisses=%d triggerClicks=%d", open, dismisses, triggerClicks)
		}

		// Re-open, then keyboard-activate trigger: closes without re-opening.
		must(t, h.Click("root/trigger"))
		if !open || triggerClicks != 1 {
			t.Fatalf("reopen: open=%v triggerClicks=%d", open, triggerClicks)
		}
		h.Focus("root/trigger")
		pressKeys(t, h, "enter")
		if open || dismisses != 2 || triggerClicks != 1 {
			t.Fatalf("key activate trigger: open=%v dismisses=%d triggerClicks=%d", open, dismisses, triggerClicks)
		}

		// Re-open, then Agent-activate trigger: closes without running OnClick.
		must(t, h.Click("root/trigger"))
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/trigger", Op: agent.OpActivate}); err != nil {
			t.Fatal(err)
		}
		if open || dismisses != 3 || triggerClicks != 2 {
			t.Fatalf("agent activate trigger: open=%v dismisses=%d triggerClicks=%d", open, dismisses, triggerClicks)
		}

		// Re-open, then click outside: dismisses AND passes click through to "other".
		must(t, h.Click("root/trigger"))
		must(t, h.Click("root/other"))
		if open || dismisses != 4 || otherClicks != 1 {
			t.Fatalf("click outside: open=%v dismisses=%d otherClicks=%d", open, dismisses, otherClicks)
		}

		// Re-open, then Escape closes it.
		must(t, h.Click("root/trigger"))
		pressKeys(t, h, "escape")
		if open || dismisses != 5 {
			t.Fatalf("escape: open=%v dismisses=%d", open, dismisses)
		}
		noErrors(t, h)
	})
}

func TestPopoverTriggerPressSurvivesMiddleClick(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trigger Ref
		dismisses, triggerClicks := 0, 0
		h := headless(t, newView(func(*Cx) Element {
			root := Div().Child(Button("trigger", "Toggle").Ref(&trigger).OnClick(func(*Cx) { triggerClicks++ }))
			if dismisses == 0 {
				root.Child(Popover("pop").Label("Options").Trigger(&trigger).
					OnDismiss(func(*Cx) { dismisses++ }).Content(Button("inside", "Inside")))
			}
			return root
		}))
		p, err := h.center("trigger")
		must(t, err)
		h.PressAt(p.X, p.Y)
		must(t, h.MiddleClick("trigger"))
		h.ReleaseAt(p.X, p.Y)
		noErrors(t, h)
		if dismisses != 1 || triggerClicks != 0 {
			t.Fatalf("dismisses=%d triggerClicks=%d", dismisses, triggerClicks)
		}
	})
}

func TestPopoverNestedAndSiblingDismiss(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var tOuter, tInner, tSibling Ref
		outerOpen, innerOpen, siblingOpen := true, false, false
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Row().Gap(20).Padding(12).Child(
				Button("outer-btn", "Outer").Ref(&tOuter).OnClick(func(*Cx) { outerOpen = !outerOpen }),
				Button("sibling-btn", "Sibling").Ref(&tSibling).OnClick(func(*Cx) { siblingOpen = true }),
			)
			if outerOpen {
				var innerPop Element
				if innerOpen {
					innerPop = Popover("inner").Label("Inner").Trigger(&tInner).
						OnDismiss(func(*Cx) { innerOpen = false }).
						Content(Button("inner-act", "Inner Act"))
				}
				root.Child(Popover("outer").Label("Outer").Trigger(&tOuter).
					OnDismiss(func(*Cx) { outerOpen = false; innerOpen = false }).
					Content(Column(
						Button("open-inner", "Open Inner").Ref(&tInner).OnClick(func(*Cx) { innerOpen = true }),
						innerPop,
					).Gap(4)))
			}
			if siblingOpen {
				root.Child(Popover("sibling").Label("Sibling").Trigger(&tSibling).
					OnDismiss(func(*Cx) { siblingOpen = false }).
					Content(Text("Sibling card").ID("sib-msg")))
			}
			return root
		})
		h := headless(t, v)

		// Opening nested popover from inside outer keeps outer open.
		must(t, h.Click("root/outer/open-inner"))
		if !outerOpen || !innerOpen || h.Find("root/outer/inner") == nil {
			t.Fatalf("nested open: outer=%v inner=%v", outerOpen, innerOpen)
		}

		// Pressing sibling trigger closes both outer and inner, and opens sibling on release.
		must(t, h.Click("root/sibling-btn"))
		if outerOpen || innerOpen || !siblingOpen || h.Find("root/outer") != nil || h.Find("root/sibling") == nil {
			t.Fatalf("sibling press: outer=%v inner=%v sibling=%v", outerOpen, innerOpen, siblingOpen)
		}

		// Closing outer while inner is open removes inner from tree too.
		must(t, h.Click("root/outer-btn"))
		must(t, h.Click("root/outer/open-inner"))
		if !outerOpen || !innerOpen {
			t.Fatal("failed to open nested pair")
		}
		update(h, v, func() { outerOpen = false })
		if h.Find("root/outer") != nil || h.Find("root/outer/inner") != nil {
			t.Fatal("closing outer did not remove nested popover")
		}
		noErrors(t, h)
	})
}

func TestPopoverBuildErrorsReportedOncePerOpen(t *testing.T) {
	var trigger Ref
	open := true
	emptyID := false
	tick := 0
	v := newView(func(*Cx) Element {
		row := Div().ID("root").Column().Child(
			Button("open", "Open").Ref(&trigger),
			Text("tick").ID("tick"),
		)
		if open {
			id := "pop"
			if emptyID {
				id = ""
			}
			row.Child(Popover(id).Label("Warn").Trigger(&trigger).Content(Text("Body").ID("body")))
		}
		_ = tick
		return row
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()

	// Trigger without OnDismiss reports once and still displays the popover.
	if h.Find("root/pop") == nil {
		t.Fatal("popover with build warning was not shown")
	}
	errs := h.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "OnDismiss") {
		t.Fatalf("initial errors = %v, want 1 OnDismiss error", errs)
	}

	// Subsequent frames while still open do not duplicate the error.
	update(h, v, func() { tick++ })
	update(h, v, func() { tick++ })
	if len(h.Errors()) != 1 {
		t.Fatalf("errors repeated while open: %v", h.Errors())
	}

	// Closing and reopening reports once again.
	update(h, v, func() { open = false })
	update(h, v, func() { open = true })
	if len(h.Errors()) != 2 {
		t.Fatalf("errors after reopen = %v, want 2", h.Errors())
	}

	// Empty ID + Trigger without OnDismiss reports both once while open.
	update(h, v, func() { open = false })
	before := len(h.Errors())
	update(h, v, func() { open = true; emptyID = true })
	if h.Find("root/body") == nil {
		t.Fatal("empty-ID popover was not shown")
	}
	if got := h.Errors()[before:]; len(got) != 2 {
		t.Fatalf("empty-ID + Trigger errors = %v, want 2", got)
	}
	update(h, v, func() { tick++ })
	if got := h.Errors()[before:]; len(got) != 2 {
		t.Fatalf("empty-ID errors repeated while open: %v", got)
	}
}

func TestPopoverMotion(t *testing.T) {
	open := false
	above := false
	v := newView(func(*Cx) Element {
		anchor := Div().ID("anchor").Absolute().Left(20).Top(80).Width(80).Height(24)
		if open {
			p := Popover("pop").Label("Motion").OnDismiss(func(*Cx) { open = false }).
				Content(Div().Width(100).Height(40))
			if above {
				p.Above()
			}
			anchor.Child(p)
		}
		return Div().ID("root").SizeFull().Child(anchor)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) {
		th := LightTheme()
		th.DurationFast, th.EasingEnter, th.EasingExit = 80*time.Millisecond, Linear, Linear
		a.SetTheme(th)
	})

	// Enter downwards: alpha=0.5, scale=0.985, shift.Y=-2, origin=(0.5, 0).
	update(h, v, func() { open = true })
	h.Advance(40 * time.Millisecond)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/anchor/pop")
		if n == nil {
			t.Fatal("popover node missing")
		}
		fx, moving := f.motionOf(n)
		x, y := n.style.effectOrigin()
		if !moving || !close01(fx.alpha, 0.5) || !close01(fx.scale, 0.985) || fx.shift.Y != -2 || x != 0.5 || y != 0 {
			t.Fatalf("downward midpoint: %+v origin=(%v,%v)", fx, x, y)
		}
	})
	h.Advance(40 * time.Millisecond)

	// Exit fades out with a ghost and settles.
	update(h, v, func() { open = false })
	h.Advance(40 * time.Millisecond)
	h.do(func() {
		f := h.w.presented
		fades := 0
		for _, l := range f.scene.Layers {
			if close01(l.Opacity, 0.5) && l.Scale == 1 {
				fades++
			}
		}
		if fades != 1 || !f.repainted {
			t.Fatalf("exit midpoint: fades=%d repainted=%v", fades, f.repainted)
		}
	})
	h.Advance(40 * time.Millisecond)
	if h.Animating() {
		t.Fatal("popover exit did not settle")
	}

	// Upward placement flips enter.Y and EffectOrigin(0.5, 1), same as popupMotion.
	update(h, v, func() { open, above = true, true })
	h.Advance(40 * time.Millisecond)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/anchor/pop")
		fx, moving := f.motionOf(n)
		x, y := n.style.effectOrigin()
		if !moving || !close01(fx.alpha, 0.5) || !close01(fx.scale, 0.985) || fx.shift.Y != 2 || x != 0.5 || y != 1 {
			t.Fatalf("upward midpoint: %+v origin=(%v,%v)", fx, x, y)
		}
	})
	h.Advance(40 * time.Millisecond)

	// Reduced motion: MotionWithoutMovement fades without scale/shift; MotionInstant completes immediately.
	setTestMotionMode(h, platform.MotionWithoutMovement)
	update(h, v, func() { open = false })
	h.Advance(40 * time.Millisecond)
	h.do(func() {
		f := h.w.presented
		fades := 0
		for _, l := range f.scene.Layers {
			if close01(l.Opacity, 0.5) && l.Scale == 1 {
				fades++
			}
		}
		if fades != 1 {
			t.Fatalf("MotionWithoutMovement exit fades=%d, want 1", fades)
		}
	})
	h.Advance(40 * time.Millisecond)

	setTestMotionMode(h, platform.MotionInstant)
	update(h, v, func() { open = true })
	if h.Animating() {
		t.Fatal("MotionInstant enter should settle immediately")
	}
	var quadsNow []scene.Quad
	h.do(func() { quadsNow = h.w.presented.scene.Quads })
	if len(quadsNow) == 0 {
		t.Fatal("expected painted popover quads under MotionInstant")
	}
	noErrors(t, h)
}

func TestPopoverTabOrder(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trigger Ref
		withTrigger := true
		attachRef := true
		triggerDisabled, triggerHidden := false, false
		textOnly := false
		checkVal := false
		textVal := ""
		dismisses := 0
		v := newView(func(*Cx) Element {
			trig := Button("trigger", "Trigger").Disabled(triggerDisabled).Hidden(triggerHidden)
			if attachRef {
				trig.Ref(&trigger)
			}
			var content Element
			if textOnly {
				content = Text("Read only info").ID("info")
			} else {
				content = Column(
					Checkbox("opt", checkVal).Text("Option").OnToggle(func(*Cx, bool) {}),
					TextField("note", textVal).OnChange(func(_ *Cx, s string) { textVal = s }),
				).Gap(4)
			}
			pop := Popover("pop").Label("Panel").OnDismiss(func(*Cx) { dismisses++ }).Content(content)
			if withTrigger {
				pop.Trigger(&trigger)
			}
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				trig,
				Button("after-trigger", "After Trigger"),
				Div().ID("decl").Column().Child(
					Button("decl-first", "Decl First"),
					pop,
					Button("decl-last", "Decl Last"),
				),
				Button("tail", "Tail"),
			)
		})
		h := headless(t, v)

		// With Trigger: popover contents follow the trigger in Tab and Shift+Tab,
		// and tabbing through does not call OnDismiss.
		h.Focus("root/trigger")
		wantForward := []string{"root/decl/pop/opt", "root/decl/pop/note", "root/after-trigger", "root/decl/decl-first", "root/decl/decl-last", "root/tail", "root/before", "root/trigger"}
		for i, want := range wantForward {
			pressKeys(t, h, "tab")
			if got := h.Focused(); got != want {
				t.Fatalf("forward step %d: focused %q, want %q", i, got, want)
			}
		}
		wantBackward := []string{"root/before", "root/tail", "root/decl/decl-last", "root/decl/decl-first", "root/after-trigger", "root/decl/pop/note", "root/decl/pop/opt", "root/trigger"}
		for i, want := range wantBackward {
			pressKeys(t, h, "shift-tab")
			if got := h.Focused(); got != want {
				t.Fatalf("backward step %d: focused %q, want %q", i, got, want)
			}
		}
		if dismisses != 0 {
			t.Fatalf("Tab navigation dismissed popover %d times", dismisses)
		}

		// Disabled trigger still anchors Tab position for the popover.
		update(h, v, func() { triggerDisabled = true })
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/pop/opt" {
			t.Fatalf("with disabled trigger, Tab from before landed on %q, want popover opt", got)
		}

		// A hidden trigger retains its Ref and insertion point, but loses its stop.
		update(h, v, func() { triggerDisabled, triggerHidden = false, true })
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/pop/opt" {
			t.Fatalf("Tab past hidden trigger landed on %q", got)
		}
		pressKeys(t, h, "shift-tab")
		if got := h.Focused(); got != "root/before" {
			t.Fatalf("Shift+Tab past hidden trigger landed on %q", got)
		}
		update(h, v, func() { triggerHidden = false })
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/trigger" {
			t.Fatalf("restored trigger lost its stop: %q", got)
		}

		// Text-only popover card itself is focusable in Tab order even with FocusOnOpen(false).
		update(h, v, func() { triggerDisabled = false; textOnly = true })
		h.Focus("root/trigger")
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/pop" {
			t.Fatalf("text-only popover Tab landed on %q, want root/decl/pop", got)
		}
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/after-trigger" {
			t.Fatalf("Tab out of text-only popover landed on %q, want root/after-trigger", got)
		}

		// Without Trigger: spliced at its exact declaration position (between decl-first and decl-last).
		update(h, v, func() { withTrigger = false; textOnly = false })
		h.Focus("root/decl/decl-first")
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/pop/opt" {
			t.Fatalf("triggerless Tab landed on %q, want popover opt", got)
		}
		pressKeys(t, h, "tab")
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/decl-last" {
			t.Fatalf("triggerless Tab past popover landed on %q, want decl-last", got)
		}

		// Unattached Ref falls back to declaration position as well.
		update(h, v, func() { withTrigger = true; attachRef = false })
		h.Focus("root/decl/decl-first")
		pressKeys(t, h, "tab")
		if got := h.Focused(); got != "root/decl/pop/opt" {
			t.Fatalf("unattached Ref Tab landed on %q, want popover opt", got)
		}
		noErrors(t, h)
	})
}

func TestPopoverTriggerInPassThroughLayer(t *testing.T) {
	var trigger Ref
	h := headless(t, newView(func(*Cx) Element {
		return Column(
			Button("before", "Before"),
			Anchored(Column(Button("trigger", "Trigger").Ref(&trigger))).PassThrough(),
			Popover("panel").Label("Panel").Trigger(&trigger).OnDismiss(func(*Cx) {}).
				Content(Button("inside", "Inside")),
		)
	}))
	h.Focus("before")
	pressKeys(t, h, "tab")
	if got := h.Focused(); got != "panel/inside" {
		t.Fatalf("Tab reached %q instead of the interactive layer", got)
	}
	noErrors(t, h)
}

func TestPopoverFocusMoveVsD057OutsideActions(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trigger Ref
		open := true
		dismisses := 0
		outsideChecked := false
		outsideText := "init"
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Gap(6).Child(
				Button("trigger", "Open").Ref(&trigger).OnClick(func(*Cx) { open = true }),
				Button("other", "Other").OnClick(func(*Cx) {}),
				Checkbox("check", outsideChecked).Text("Outside check").OnToggle(func(_ *Cx, b bool) { outsideChecked = b }),
				TextField("field", outsideText).OnChange(func(_ *Cx, s string) { outsideText = s }),
			)
			if open {
				root.Child(Popover("pop").Label("Panel").Trigger(&trigger).
					OnDismiss(func(*Cx) {
						dismisses++
						open = false
					}).
					Content(Button("inside", "Inside")))
			}
			return root
		})
		h := headless(t, v)

		// Tab, cx.Focus, Agent OpFocus and AX focus outside do NOT dismiss Popover.
		h.Focus("root/pop/inside")
		pressKeys(t, h, "tab")
		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			cx.Focus("root/other")
		})
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/trigger", Op: agent.OpFocus}); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			(*platformHandler)(h.w).AXAction("root/check", "focus")
		})
		if !open || dismisses != 0 {
			t.Fatalf("focus moves dismissed popover: open=%v dismisses=%d", open, dismisses)
		}

		// Keyboard Enter/Space on an outside focusable element dismisses Popover (D057).
		h.Focus("root/check")
		pressKeys(t, h, "space")
		if open || dismisses != 1 || !outsideChecked {
			t.Fatalf("outside Space activation: open=%v dismisses=%d checked=%v", open, dismisses, outsideChecked)
		}

		// Agent activate outside dismisses Popover.
		must(t, h.Click("root/trigger"))
		obs, _ := c.Observe(agent.ObserveParams{})
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/other", Op: agent.OpActivate}); err != nil {
			t.Fatal(err)
		}
		if open || dismisses != 2 {
			t.Fatalf("agent activate outside: open=%v dismisses=%d", open, dismisses)
		}

		// Agent set_value outside dismisses Popover.
		must(t, h.Click("root/trigger"))
		obs, _ = c.Observe(agent.ObserveParams{})
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/field", Op: agent.OpSetValue, Value: []byte(`"updated"`)}); err != nil {
			t.Fatal(err)
		}
		if open || dismisses != 3 || outsideText != "updated" {
			t.Fatalf("agent set_value outside: open=%v dismisses=%d text=%q", open, dismisses, outsideText)
		}

		// AX press outside dismisses Popover.
		must(t, h.Click("root/trigger"))
		h.do(func() {
			(*platformHandler)(h.w).AXAction("root/other", "press")
		})
		if open || dismisses != 4 {
			t.Fatalf("AX press outside: open=%v dismisses=%d", open, dismisses)
		}
		noErrors(t, h)
	})
}

func TestPopoverFocusOnOpenAndReturn(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trigger Ref
		open := false
		focusOnOpen := false
		hasFocusable := true
		allowDismiss := true
		triggerDisabled := false
		tick := 0
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Gap(6).Child(
				Button("before", "Before"),
				Button("trigger", "Open").Disabled(triggerDisabled).Ref(&trigger).OnClick(func(*Cx) { open = true }),
				Button("outside", "Outside"),
			)
			if open {
				var content Element
				if hasFocusable {
					content = Column(
						Text("Header").ID("hdr"),
						Button("first", "First"),
						Button("second", "Second"),
					).Gap(4)
				} else {
					content = Text("Static text").ID("static")
				}
				root.Child(Popover("pop").Label("Dialog").Trigger(&trigger).FocusOnOpen(focusOnOpen).
					OnDismiss(func(*Cx) {
						if allowDismiss {
							open = false
						}
					}).
					Content(content))
			}
			_ = tick
			return root
		})
		h := headless(t, v)

		// Default FocusOnOpen(false) keeps focus on the opener.
		h.Focus("root/trigger")
		pressKeys(t, h, "enter")
		if got := h.Focused(); got != "root/trigger" {
			t.Fatalf("FocusOnOpen(false) moved focus to %q", got)
		}

		// Close and reopen with FocusOnOpen(true): focuses first focusable descendant and preserves focusVisible.
		update(h, v, func() { open = false; focusOnOpen = true })
		h.Focus("root/trigger")
		pressKeys(t, h, "enter")
		if got := h.Focused(); got != "root/pop/first" || !h.w.focusVisible {
			t.Fatalf("FocusOnOpen(true) focus=%q visible=%v, want root/pop/first true", got, h.w.focusVisible)
		}

		// While open, FocusOnOpen does not steal focus back on subsequent frames.
		h.Focus("root/pop/second")
		update(h, v, func() { tick++ })
		if got := h.Focused(); got != "root/pop/second" {
			t.Fatalf("FocusOnOpen stole focus back to %q", got)
		}

		// If OnDismiss refuses to close on Esc, a later programmatic close must not treat it as Esc.
		allowDismiss = false
		pressKeys(t, h, "escape")
		if !open {
			t.Fatal("popover closed when OnDismiss refused")
		}
		allowDismiss = true
		h.do(func() { h.w.setFocus("root/pop/second", false) })
		update(h, v, func() { open = false })
		if got := h.Focused(); got != "root/trigger" {
			t.Fatalf("programmatic close focus=%q, want root/trigger", got)
		}

		// Clicking trigger to open (after clearing focus so focusVisible becomes false)
		// preserves focusVisible == false on FocusOnOpen, and programmatic close
		// while focused inside keeps returnVisible (false).
		h.ClickAt(390, 290)
		must(t, h.Click("root/trigger"))
		if got := h.Focused(); got != "root/pop/first" || h.w.focusVisible {
			t.Fatalf("click-opened FocusOnOpen: focus=%q visible=%v, want root/pop/first false", got, h.w.focusVisible)
		}
		update(h, v, func() { open = false })
		if got := h.Focused(); got != "root/trigger" || h.w.focusVisible {
			t.Fatalf("programmatic close after click open: focus=%q visible=%v", got, h.w.focusVisible)
		}

		// Escape while focused inside returns focus to trigger and shows the focus ring.
		must(t, h.Click("root/trigger"))
		pressKeys(t, h, "escape")
		if got := h.Focused(); got != "root/trigger" || !h.w.focusVisible {
			t.Fatalf("Esc close focus=%q visible=%v, want root/trigger true", got, h.w.focusVisible)
		}

		// Text-only popover with FocusOnOpen(true) focuses the popover card itself.
		update(h, v, func() { hasFocusable = false })
		must(t, h.Click("root/trigger"))
		if got := h.Focused(); got != "root/pop" {
			t.Fatalf("text-only FocusOnOpen focus=%q, want root/pop", got)
		}
		pressKeys(t, h, "escape")
		if got := h.Focused(); got != "root/trigger" {
			t.Fatalf("text-only Esc return focus=%q, want root/trigger", got)
		}

		// When trigger is disabled/unfocusable, Esc returns focus to the pre-open target.
		h.Focus("root/before")
		update(h, v, func() { triggerDisabled = true; open = true })
		if got := h.Focused(); got != "root/pop" {
			t.Fatalf("open with disabled trigger: focus=%q, want root/pop", got)
		}
		pressKeys(t, h, "escape")
		if got := h.Focused(); got != "root/before" || !h.w.focusVisible {
			t.Fatalf("Esc with disabled trigger: focus=%q visible=%v, want root/before true", got, h.w.focusVisible)
		}

		// Tabbing out of the popover before Esc keeps the external focus.
		update(h, v, func() { triggerDisabled = false; hasFocusable = true })
		h.Focus("root/trigger")
		pressKeys(t, h, "enter")
		h.Focus("root/outside")
		pressKeys(t, h, "escape")
		if open || h.Focused() != "root/outside" {
			t.Fatalf("Esc while focused outside: open=%v focus=%q, want false root/outside", open, h.Focused())
		}

		// Programmatic close while focused outside keeps external focus.
		must(t, h.Click("root/trigger"))
		h.Focus("root/outside")
		update(h, v, func() { open = false })
		if h.Focused() != "root/outside" {
			t.Fatalf("programmatic close while outside: focus=%q, want root/outside", h.Focused())
		}

		// Clicking blank space outside dismisses the popover and lets focus follow the press (cleared), not return to trigger.
		must(t, h.Click("root/trigger"))
		if got := h.Focused(); got != "root/pop/first" {
			t.Fatalf("open before blank click: focus=%q, want root/pop/first", got)
		}
		h.ClickAt(390, 290)
		if open || h.Focused() != "" {
			t.Fatalf("blank outside click: open=%v focus=%q, want false \"\"", open, h.Focused())
		}

		// Clicking outside to dismiss moves focus to the pressed target.
		must(t, h.Click("root/trigger"))
		if h.Focused() != "root/pop/first" {
			t.Fatalf("reopen focus=%q", h.Focused())
		}
		must(t, h.Click("root/outside"))
		if open || h.Focused() != "root/outside" {
			t.Fatalf("click outside: open=%v focus=%q, want false root/outside", open, h.Focused())
		}
		noErrors(t, h)
	})

	// Closing one popover and opening a triggerless second popover in the same commit
	// must not capture a dead element from the closing popover as returnFocus.
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trig1 Ref
		open1, open2 := false, false
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Gap(6).Child(
				Button("t1", "Open1").Ref(&trig1).OnClick(func(*Cx) { open1 = true }),
				Button("tail", "Tail"),
			)
			if open1 {
				root.Child(Popover("p1").Label("P1").Trigger(&trig1).FocusOnOpen(true).
					OnDismiss(func(*Cx) { open1 = false }).
					Content(Button("swap", "Swap").OnClick(func(*Cx) { open1 = false; open2 = true })))
			}
			if open2 {
				root.Child(Popover("p2").Label("P2").FocusOnOpen(true).
					OnDismiss(func(*Cx) { open2 = false }).
					Content(Button("done", "Done")))
			}
			return root
		})
		h := headless(t, v)
		must(t, h.Click("root/t1"))
		if h.Focused() != "root/p1/swap" {
			t.Fatalf("p1 focus=%q, want root/p1/swap", h.Focused())
		}
		pressKeys(t, h, "enter")
		if open1 || !open2 || h.Focused() != "root/p2/done" {
			t.Fatalf("swap frame: open1=%v open2=%v focus=%q", open1, open2, h.Focused())
		}
		pressKeys(t, h, "escape")
		if open2 || h.Focused() != "root/t1" {
			t.Fatalf("escape from p2: open2=%v focus=%q, want false root/t1", open2, h.Focused())
		}
		noErrors(t, h)
	})
}

func TestPopoverNestedAndDialogFocus(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var tOuter, tInner, tInDialog Ref
		dialogOpen := false
		outerOpen := false
		innerOpen := false
		inDialogPop := false
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Gap(8).Child(
				Button("open-outer", "Outer").Ref(&tOuter).OnClick(func(*Cx) { outerOpen = true }),
				Button("open-dlg", "Dialog").OnClick(func(*Cx) { dialogOpen = true }),
				Button("main-tail", "Tail"),
			)
			if outerOpen {
				var inner Element
				if innerOpen {
					inner = Popover("inner").Label("Inner").Trigger(&tInner).FocusOnOpen(true).
						OnDismiss(func(*Cx) { innerOpen = false }).
						Content(Button("inner-btn", "Inner Button"))
				}
				root.Child(Popover("outer").Label("Outer").Trigger(&tOuter).FocusOnOpen(true).
					OnDismiss(func(*Cx) { outerOpen = false; innerOpen = false }).
					Content(Column(
						Button("open-inner", "Open Inner").Ref(&tInner).OnClick(func(*Cx) { innerOpen = true }),
						inner,
						Button("outer-after", "Outer After"),
					).Gap(4)))
			}
			if dialogOpen {
				var pop Element
				if inDialogPop {
					pop = Popover("dpop").Label("Dialog Popover").Trigger(&tInDialog).FocusOnOpen(true).
						OnDismiss(func(*Cx) { inDialogPop = false }).
						Content(Button("dpop-btn", "In Popover"))
				}
				root.Child(Dialog("dlg").Title("Settings").
					Content(Column(
						Button("dlg-trig", "More").Ref(&tInDialog).OnClick(func(*Cx) { inDialogPop = true }),
						pop,
					).Gap(4)).
					Cancel("Close", func(*Cx) { inDialogPop = false; dialogOpen = false }).
					OnDismiss(func(*Cx) { inDialogPop = false; dialogOpen = false }))
			}
			return root
		})
		h := headless(t, v)

		// Nested popovers: Tab flows from outer trigger -> inner popover -> outer-after -> open-dlg.
		h.Focus("root/open-outer")
		pressKeys(t, h, "enter")
		if h.Focused() != "root/outer/open-inner" {
			t.Fatalf("outer focus = %q", h.Focused())
		}
		pressKeys(t, h, "enter")
		if h.Focused() != "root/outer/inner/inner-btn" {
			t.Fatalf("inner focus = %q", h.Focused())
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/outer/outer-after" {
			t.Fatalf("Tab out of inner = %q, want outer-after", h.Focused())
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/open-dlg" {
			t.Fatalf("Tab out of outer = %q, want open-dlg", h.Focused())
		}

		// Esc inside nested closes inner first and returns focus to open-inner, then outer -> open-outer.
		h.Focus("root/outer/inner/inner-btn")
		pressKeys(t, h, "escape")
		if innerOpen || !outerOpen || h.Focused() != "root/outer/open-inner" {
			t.Fatalf("first Esc: inner=%v outer=%v focus=%q", innerOpen, outerOpen, h.Focused())
		}
		pressKeys(t, h, "escape")
		if outerOpen || h.Focused() != "root/open-outer" {
			t.Fatalf("second Esc: outer=%v focus=%q", outerOpen, h.Focused())
		}

		// Simultaneous close of outer while focus is inside inner returns focus to outer's trigger.
		h.Focus("root/open-outer")
		pressKeys(t, h, "enter")
		pressKeys(t, h, "enter")
		if h.Focused() != "root/outer/inner/inner-btn" {
			t.Fatalf("reopen nested focus = %q", h.Focused())
		}
		update(h, v, func() { outerOpen = false; innerOpen = false })
		if h.Focused() != "root/open-outer" {
			t.Fatalf("simultaneous nested close focus = %q, want root/open-outer", h.Focused())
		}

		// Dialog with a Popover inside it (while an outer popover also exists behind the modal).
		h.Focus("root/open-dlg")
		pressKeys(t, h, "enter")
		if !dialogOpen || h.Focused() != "root/dlg/body/dlg-trig" {
			t.Fatalf("dialog open: open=%v focus=%q", dialogOpen, h.Focused())
		}
		pressKeys(t, h, "enter")
		if !inDialogPop || h.Focused() != "root/dlg/body/dpop/dpop-btn" {
			t.Fatalf("dialog popover open: open=%v focus=%q", inDialogPop, h.Focused())
		}
		update(h, v, func() { outerOpen = true })
		h.Focus("root/dlg/body/dpop/dpop-btn")

		// Tab stays trapped in the Dialog modal while traversing through its Popover.
		pressKeys(t, h, "tab")
		if h.Focused() != "root/dlg/cancel" {
			t.Fatalf("Tab from dialog popover = %q, want root/dlg/cancel", h.Focused())
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/dlg/body/dlg-trig" {
			t.Fatalf("Tab wrap inside dialog = %q, want root/dlg/body/dlg-trig", h.Focused())
		}

		// First Esc closes only the Popover inside the dialog and returns focus to dlg-trig (not modal's behind popover).
		h.Focus("root/dlg/body/dpop/dpop-btn")
		pressKeys(t, h, "escape")
		if inDialogPop || !dialogOpen || !outerOpen || h.Focused() != "root/dlg/body/dlg-trig" {
			t.Fatalf("first Esc in dialog: inDialogPop=%v dialogOpen=%v outerOpen=%v focus=%q",
				inDialogPop, dialogOpen, outerOpen, h.Focused())
		}

		// Second Esc closes the Dialog and returns focus to root/open-dlg.
		pressKeys(t, h, "escape")
		if dialogOpen || h.Focused() != "root/open-dlg" {
			t.Fatalf("second Esc closing dialog: dialogOpen=%v focus=%q", dialogOpen, h.Focused())
		}
		noErrors(t, h)
	})
}

func TestPopoverSteadyZeroAllocs(t *testing.T) {
	var trigger Ref
	open := true
	check := false
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Column().Gap(8).Child(
			Button("trigger", "Toggle").Ref(&trigger),
			Button("other", "Other"),
		)
		if open {
			root.Child(Popover("pop").Label("Steady").Trigger(&trigger).FocusOnOpen(true).
				OnDismiss(func(*Cx) { open = false }).
				Content(Checkbox("opt", check).Text("Option").OnToggle(func(_ *Cx, b bool) { check = b })))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, ManualClock: true})
	defer h.Close()

	// Settle enter motion so the open popover reaches idle steady state.
	h.Advance(500 * time.Millisecond)
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		pop := f.byID.get("root/pop")
		other := f.byID.get("root/other")
		if pop == nil || other == nil {
			t.Fatal("missing steady nodes")
		}
		if allocs := testing.AllocsPerRun(100, func() {
			if h.w.needsFrame {
				t.Fatal("steady open popover unexpectedly needs frame")
			}
			h.w.commitPopoverFocus(f, f, focusState{focus: h.w.focus, visible: h.w.focusVisible})
			h.w.commitPopoverWarnings(f)
			h.w.dismissFromFocus(other)
			_ = hasFocusableDescendant(pop)
			_ = firstPopoverFocus(f, pop)
		}); allocs != 0 {
			t.Fatalf("steady open popover allocated %.2f times per run, want 0", allocs)
		}
	})
}

func TestPopoverRenderedPixels(t *testing.T) {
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
			var trig Ref
			open := false
			beside := false
			rtl := false
			v := newView(func(*Cx) Element {
				dir := LayoutDirectionLeftToRight
				if rtl {
					dir = LayoutDirectionRightToLeft
				}
				root := Div().ID("root").SizeFull().LayoutDirection(dir).Background(th.Background).
					Padding(24).Column().Gap(8).
					Child(Div().ID("bar").LayoutDirection(LayoutDirectionLeftToRight).Row().AlignItems(Center).PaddingLeft(240).
						Child(Button("trig", "Filter").LayoutDirection(dir).Ref(&trig)))
				if open {
					p := Popover("pop").Label("Filter options").Trigger(&trig).Gap(6).
						LayoutDirection(dir).
						OnDismiss(func(*Cx) { open = false }).
						Content(Column(
							Checkbox("chk", false).Text("Active only"),
							Text("Popover details").ID("note"),
						).Gap(6).Width(170))
					if beside {
						p.Beside()
					}
					root.Child(p)
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 320, Scale: scale, ManualClock: true, verifyIncremental: true})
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
			halfInkAgainst := func(atPhys func(int, int) [3]uint8, ref [3]uint8, b Rect) (left, right int) {
				x0, y0 := int(math.Floor(float64(b.X)*scale)), int(math.Floor(float64(b.Y)*scale))
				x1, y1 := int(math.Ceil(float64(b.X+b.Width)*scale)), int(math.Ceil(float64(b.Y+b.Height)*scale))
				midX := (x0 + x1) / 2
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						if maxDiff(atPhys(x, y), ref) >= 30 {
							if x < midX {
								left++
							} else {
								right++
							}
						}
					}
				}
				return left, right
			}

			bgWant := toRGB(th.Background)
			surfWant := toRGB(th.Surface)
			closedPhys := snap()

			// 1. Open below trigger in LTR: check surface, border, 12px padding, shadow, and alignment.
			update(h, v, func() { open = true; beside = false; rtl = false })
			h.Advance(time.Second)
			noErrors(t, h)
			openPhys := snap()

			trigNode := presentedNode(h, "root/bar/trig")
			popNode := presentedNode(h, "root/pop")
			noteNode := presentedNode(h, "root/pop/note")
			chkNode := presentedNode(h, "root/pop/chk")

			if math.Abs(float64(popNode.bounds.X-trigNode.bounds.X)) > 1.5 ||
				popNode.bounds.Y < trigNode.bounds.Y+trigNode.bounds.Height+5 {
				t.Fatalf("LTR below placement: trig=%v pop=%v", trigNode.bounds, popNode.bounds)
			}
			if noteNode.bounds.X-popNode.bounds.X < 11.5 || noteNode.bounds.Y-popNode.bounds.Y < 11.5 {
				t.Fatalf("LTR content did not respect 12px padding: pop=%v note=%v", popNode.bounds, noteNode.bounds)
			}
			// Sample center of top 12px padding band: must match Surface and have no text ink.
			padSample := openPhys(toPhys(popNode.bounds.X+popNode.bounds.Width/2), toPhys(popNode.bounds.Y+5))
			if d := maxDiff(padSample, surfWant); d > 8 {
				t.Errorf("popover top padding RGB=%v, want Surface %v (diff=%d)", padSample, surfWant, d)
			}
			// Border pixel along top edge center should differ from Surface (when theme border differs).
			if maxDiff(toRGB(th.Border), surfWant) > 10 {
				topEdgeHits := countDiff(openPhys, surfWant, Rect{
					X: popNode.bounds.X + popNode.bounds.Width/2 - 10, Y: popNode.bounds.Y,
					Width: 20, Height: 1.5,
				}, 6)
				if topEdgeHits < 8 {
					t.Errorf("popover border along top edge barely visible: hits=%d", topEdgeHits)
				}
			}
			// Content ink exists inside note and checkbox.
			if noteHits := countDiff(openPhys, surfWant, noteNode.bounds, 30); noteHits < 25 {
				t.Errorf("popover note text ink hits=%d, want >= 25", noteHits)
			}
			if l, r := halfInkAgainst(openPhys, surfWant, chkNode.bounds); l == 0 || l <= r*2 {
				t.Errorf("LTR checkbox ink left=%d right=%d, want left > right*2", l, r)
			}
			// Under LightTheme, shadow pixels directly below the card differ noticeably from closed background.
			if !tc.darkMode {
				shadowBand := Rect{
					X: popNode.bounds.X + 12, Y: popNode.bounds.Y + popNode.bounds.Height + 1.5,
					Width: popNode.bounds.Width - 24, Height: 4,
				}
				shadowDiffs := 0
				x0, y0 := int(math.Floor(float64(shadowBand.X)*scale)), int(math.Floor(float64(shadowBand.Y)*scale))
				x1, y1 := int(math.Ceil(float64(shadowBand.X+shadowBand.Width)*scale)), int(math.Ceil(float64(shadowBand.Y+shadowBand.Height)*scale))
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						if maxDiff(openPhys(x, y), closedPhys(x, y)) >= 4 {
							shadowDiffs++
						}
					}
				}
				if shadowDiffs < 20 {
					t.Errorf("light theme shadow below card barely visible: changed pixels=%d", shadowDiffs)
				}
			}
			ltrBelowBounds := popNode.bounds

			// 2. Open below trigger in RTL: right edges align and checkbox/text align right.
			update(h, v, func() { rtl = true })
			h.Advance(time.Second)
			noErrors(t, h)
			rtlPhys := snap()
			trigNode = presentedNode(h, "root/bar/trig")
			popNode = presentedNode(h, "root/pop")
			chkNode = presentedNode(h, "root/pop/chk")
			if math.Abs(float64((popNode.bounds.X+popNode.bounds.Width)-(trigNode.bounds.X+trigNode.bounds.Width))) > 1.5 {
				t.Fatalf("RTL below right-edge alignment: trig=%v pop=%v", trigNode.bounds, popNode.bounds)
			}
			if l, r := halfInkAgainst(rtlPhys, surfWant, chkNode.bounds); r == 0 || r <= l*2 {
				t.Errorf("RTL checkbox ink left=%d right=%d, want right > left*2", l, r)
			}

			// 3. Beside() in LTR (end/right) and RTL (end/left).
			update(h, v, func() { beside = true; rtl = false })
			h.Advance(time.Second)
			noErrors(t, h)
			besideLTRPhys := snap()
			trigNode = presentedNode(h, "root/bar/trig")
			popNode = presentedNode(h, "root/pop")
			noteNode = presentedNode(h, "root/pop/note")
			if popNode.bounds.X < trigNode.bounds.X+trigNode.bounds.Width+5 {
				t.Fatalf("LTR Beside() not placed to the right: trig=%v pop=%v", trigNode.bounds, popNode.bounds)
			}
			if hits := countDiff(besideLTRPhys, surfWant, noteNode.bounds, 30); hits < 25 {
				t.Errorf("LTR Beside() note ink hits=%d", hits)
			}

			update(h, v, func() { rtl = true })
			h.Advance(time.Second)
			noErrors(t, h)
			besideRTLPhys := snap()
			trigNode = presentedNode(h, "root/bar/trig")
			popNode = presentedNode(h, "root/pop")
			noteNode = presentedNode(h, "root/pop/note")
			if popNode.bounds.X+popNode.bounds.Width > trigNode.bounds.X-5 {
				t.Fatalf("RTL Beside() not placed to the left: trig=%v pop=%v", trigNode.bounds, popNode.bounds)
			}
			if hits := countDiff(besideRTLPhys, surfWant, noteNode.bounds, 30); hits < 25 {
				t.Errorf("RTL Beside() note ink hits=%d", hits)
			}

			// 4. Close popover and settle exit motion: verify no surface or shadow ghost remains.
			update(h, v, func() { open = false; beside = false; rtl = false })
			h.Advance(time.Second)
			noErrors(t, h)
			reclosedPhys := snap()
			checkZone := Rect{
				X: ltrBelowBounds.X - 4, Y: ltrBelowBounds.Y - 4,
				Width: ltrBelowBounds.Width + 8, Height: ltrBelowBounds.Height + 14,
			}
			if ghost := countDiff(reclosedPhys, bgWant, checkZone, 3); ghost != 0 {
				t.Errorf("closed popover left %d non-background pixels in %v", ghost, checkZone)
			}
		})
	}
}

func TestPopoverTriggerNotResolvedAcrossClosedLayerBoundary(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, tc := range []struct {
			name      string
			refOnRoot bool
		}{
			{"DescendantOfClosedLayer", false},
			{"RootOfClosedLayer", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var innerTrig Ref
				outerOpen := true
				followerOpen := true

				outerView := newView(func(*Cx) Element {
					if !outerOpen {
						return nil
					}
					btn := Button("inner-trig", "Inner")
					if !tc.refOnRoot {
						btn.Ref(&innerTrig)
					}
					pop := Popover("outer").Label("Outer").
						AnchorRect(Rect{X: 260, Y: 20, Width: 80, Height: 24}).
						OnDismiss(func(*Cx) { outerOpen = false }).
						Content(btn)
					if tc.refOnRoot {
						pop.Ref(&innerTrig)
					}
					return pop
				})

				followerLabel := "before"
				followerView := newView(func(*Cx) Element {
					box := Div().ID("anchorBox").PaddingLeft(12).Column().Child(
						Text(followerLabel).ID("lbl"),
					)
					if followerOpen {
						box.Child(Popover("follower").Label("Follower").
							Trigger(&innerTrig).
							OnDismiss(func(*Cx) { followerOpen = false }).
							Content(Text("FollowBody").ID("body")))
					}
					return box
				})

				keptView := newView(func(*Cx) Element {
					return Div().ID("keptSibling").Child(Text("static"))
				})

				rootView := newView(func(*Cx) Element {
					return Div().ID("wrap").Column().Child(
						Embed(keptView),
						Embed(outerView),
						Embed(followerView),
					)
				})

				h := headless(t, rootView)
				noErrors(t, h)

				// Initially outer is open at X=260, so follower anchors to innerTrig inside outer.
				initPop := presentedNode(h, "wrap/anchorBox/follower")
				if initPop == nil || initPop.bounds.X < 200 {
					t.Fatalf("initial follower did not anchor to outer trigger: %+v", initPop)
				}

				// Close outer while keeping keptView reused (len(b.kept) > 0) so
				// resolveTriggerForLayer enters its presented-frame ancestor walk and
				// must stop at x.layer != nil.
				h.do(func() {
					outerOpen = false
					followerLabel = "after"
					h.w.invalidate(rootView)
					h.w.invalidate(outerView)
					h.w.invalidate(followerView)
				})
				noErrors(t, h)

				anchorBox := presentedNode(h, "wrap/anchorBox")
				afterPop := presentedNode(h, "wrap/anchorBox/follower")
				if anchorBox == nil || afterPop == nil {
					t.Fatalf("missing anchorBox or follower after outer close: anchor=%v pop=%v", anchorBox, afterPop)
				}
				if math.Abs(float64(afterPop.bounds.X-anchorBox.bounds.X)) > 1.5 {
					t.Fatalf("follower stayed anchored to closed layer trigger: pop.X=%v anchorBox.X=%v",
						afterPop.bounds.X, anchorBox.bounds.X)
				}
			})
		}

		// Direct guard verification: when a closed overlay's layer root points
		// via x.up.cur to an outer kept ancestor (slot.seen == pass && slot.alt == nil),
		// resolveTriggerForLayer must stop at x.layer != nil and return nil rather
		// than walking onto the kept ancestor and returning the stale layer node.
		t.Run("StopsAtLayerRootEvenWhenAnchorIsKept", func(t *testing.T) {
			var innerTrig Ref
			v := newView(func(*Cx) Element {
				return Div().ID("wrap").Column().Child(
					Popover("outer").Label("Outer").
						AnchorRect(Rect{X: 200, Y: 20, Width: 80, Height: 24}).
						OnDismiss(func(*Cx) {}).
						Content(Button("inner-trig", "Inner").Ref(&innerTrig)),
				)
			})
			h := headless(t, v)
			noErrors(t, h)

			h.do(func() {
				w := h.w
				f := w.presented
				wrap := f.byID.get("wrap")
				outer := f.byID.get("wrap/outer")
				trig := f.refs[&innerTrig]
				if wrap == nil || outer == nil || outer.layer == nil || trig == nil {
					t.Fatalf("missing test nodes: wrap=%v outer=%v trig=%v", wrap, outer, trig)
				}
				// Simulate a next build pass where wrap is kept (slot.seen==pass, alt==nil)
				// while the overlay node trig was NOT rebuilt into b.f.refs.
				savedPass := w.passSeq
				savedSeen, savedAlt := wrap.slot.seen, wrap.slot.alt
				defer func() {
					w.passSeq = savedPass
					wrap.slot.seen, wrap.slot.alt = savedSeen, savedAlt
				}()
				w.passSeq++
				wrap.slot.seen = w.passSeq
				wrap.slot.alt = nil
				b := &builder{
					w:    w,
					f:    &frame{refs: map[*Ref]*node{}},
					kept: []*viewBuildCache{{root: wrap}},
				}
				if got := b.resolveTriggerForLayer(&innerTrig); got != nil {
					t.Fatalf("resolveTriggerForLayer crossed x.layer != nil onto kept anchor and returned %q", got.id)
				}
			})
		})
	})
}

func TestPopoverTriggerResolvedInKeptAndPathRebuiltSubtrees(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var trig Ref
		showTrig := true
		siblingLabel := "sib-0"
		popLabel := "pop-0"

		triggerView := newView(func(*Cx) Element {
			box := Div().ID("trigWrap").PaddingLeft(220).Column()
			if showTrig {
				box.Child(Button("trig", "Trigger").Ref(&trig))
			} else {
				box.Child(Text("removed").ID("gone"))
			}
			return box
		})
		siblingView := newView(func(*Cx) Element {
			return Div().ID("sib").Child(Text(siblingLabel).ID("sibLbl"))
		})
		wrapView := newView(func(*Cx) Element {
			return Div().ID("pathWrap").Column().Child(
				Embed(triggerView),
				Embed(siblingView),
			)
		})
		popoverView := newView(func(*Cx) Element {
			return Div().ID("popHost").Column().Child(
				Text(popLabel).ID("popLbl"),
				Popover("pop").Label("KeptTrigger").Trigger(&trig).
					OnDismiss(func(*Cx) {}).
					Content(Text("Card").ID("card")),
			)
		})
		rootView := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Embed(wrapView),
				Embed(popoverView),
			)
		})

		h := headless(t, rootView)
		noErrors(t, h)

		trigNode := presentedNode(h, "root/pathWrap/trigWrap/trig")
		popNode := presentedNode(h, "root/popHost/pop")
		if trigNode == nil || popNode == nil || math.Abs(float64(popNode.bounds.X-trigNode.bounds.X)) > 1.5 {
			t.Fatalf("initial trigger placement mismatch: trig=%v pop=%v", trigNode, popNode)
		}

		// 1) Keep wrapView/triggerView completely untouched (s.alt == nil in resolveTriggerForLayer)
		// while rebuilding popoverView and rootView.
		var reusedBefore int
		h.do(func() {
			reusedBefore = h.w.reusedViews
			popLabel = "pop-1"
			h.w.invalidate(rootView)
			h.w.invalidate(popoverView)
		})
		noErrors(t, h)
		var reusedAfter int
		h.do(func() { reusedAfter = h.w.reusedViews })
		if reusedAfter <= reusedBefore {
			t.Fatalf("expected kept wrapView/triggerView reuse (%d -> %d)", reusedBefore, reusedAfter)
		}
		trigNode = presentedNode(h, "root/pathWrap/trigWrap/trig")
		popNode = presentedNode(h, "root/popHost/pop")
		if trigNode == nil || popNode == nil || math.Abs(float64(popNode.bounds.X-trigNode.bounds.X)) > 1.5 {
			t.Fatalf("kept-subtree trigger resolution failed: trig=%v pop=%v", trigNode, popNode)
		}

		// 2) Rebuild siblingView so wrapView takes rebuildPath (b.pathCopies[pathWrap] == s.alt
		// while triggerView is NOT in b.pathOut), resolving trig through the path-copy branch.
		var pathBefore int
		h.do(func() {
			pathBefore = h.w.pathViews
			siblingLabel = "sib-1"
			popLabel = "pop-2"
			h.w.invalidate(rootView)
			h.w.invalidate(siblingView)
			h.w.invalidate(popoverView)
		})
		noErrors(t, h)
		var pathAfter int
		h.do(func() { pathAfter = h.w.pathViews })
		if pathAfter <= pathBefore {
			t.Fatalf("expected wrapView rebuildPath (%d -> %d)", pathBefore, pathAfter)
		}
		trigNode = presentedNode(h, "root/pathWrap/trigWrap/trig")
		popNode = presentedNode(h, "root/popHost/pop")
		if trigNode == nil || popNode == nil || math.Abs(float64(popNode.bounds.X-trigNode.bounds.X)) > 1.5 {
			t.Fatalf("path-rebuilt trigger resolution failed: trig=%v pop=%v", trigNode, popNode)
		}

		// 3) Rebuild triggerView removing the trigger button (triggerView enters b.pathOut):
		// resolveTriggerForLayer must return nil and fall back to popHost.
		h.do(func() {
			showTrig = false
			popLabel = "pop-3"
			h.w.invalidate(rootView)
			h.w.invalidate(triggerView)
			h.w.invalidate(popoverView)
		})
		noErrors(t, h)
		popHost := presentedNode(h, "root/popHost")
		popNode = presentedNode(h, "root/popHost/pop")
		if popHost == nil || popNode == nil || math.Abs(float64(popNode.bounds.X-popHost.bounds.X)) > 1.5 {
			t.Fatalf("removed pathOut trigger did not fall back to popHost: host=%v pop=%v", popHost, popNode)
		}
	})
}
