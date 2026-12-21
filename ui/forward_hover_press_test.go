package ui

import (
	"slices"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestForwardHoverPressNodeSizesAndZeroGrowth(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("size guard targets 64-bit builds")
	}
	if got := unsafe.Sizeof(nodeBuild{}); got != 872 {
		t.Fatalf("unsafe.Sizeof(nodeBuild{}) = %d, want 872", got)
	}
	if got := unsafe.Sizeof(DivElement{}); got != 992 {
		t.Fatalf("unsafe.Sizeof(DivElement{}) = %d, want 992", got)
	}
	if frameMetricsEnabled {
		return
	}
	if got := unsafe.Sizeof(node{}); got != 232 {
		t.Fatalf("unsafe.Sizeof(node{}) = %d, want 232", got)
	}
	if got := unsafe.Sizeof(elemState{}); got != 160 {
		t.Fatalf("unsafe.Sizeof(elemState{}) = %d, want 160", got)
	}
}

func TestForwardHoverPressStaticZeroFrames(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var paintAlpha Value[float32]
		paintAlpha.Set(1)
		baseBg := RGB(0x223344)
		hoverBg := RGB(0x446688)

		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(320).Child(
				Text("static text").ID("txt").Height(24).Shrink(0),
				Div().ID("div").Size(40).Shrink(0).Background(baseBg),
				Div().ID("cur").Size(40).Shrink(0).Background(baseBg).Cursor(CursorPointer),
				Text("cursor text").ID("curtxt").Height(24).Shrink(0).Cursor(CursorPointer),
				Div().ID("paintOnly").Size(40).Shrink(0).Background(baseBg).PaintStyle(func(at FrameClock, s *Style) {
					s.Opacity(paintAlpha.Get(at))
				}),
				Text("paint text").ID("paintText").Height(24).Shrink(0).PaintStyle(func(at FrameClock, s *Style) {
					s.Opacity(paintAlpha.Get(at))
				}),
				Div().ID("paintHover").Size(40).Shrink(0).Background(baseBg).
					PaintStyle(func(at FrameClock, s *Style) { s.Opacity(paintAlpha.Get(at)) }).
					HoverStyle(func(s *Style) { s.Background(hoverBg).Cursor(CursorPointer) }),
				Div().ID("disabledDiv").Size(40).Shrink(0).Disabled(true).Background(baseBg).
					HoverStyle(func(s *Style) { s.Background(hoverBg) }).
					ActiveStyle(func(s *Style) { s.Background(RGB(0x6688aa)) }),
				Div().ID("disabledWrap").Disabled(true).Child(
					Text("disabled txt").ID("disabledTxt").Height(24).Shrink(0).
						HoverStyle(func(s *Style) { s.TextColor(hoverBg) }).
						ActiveStyle(func(s *Style) { s.TextColor(RGB(0x6688aa)) }),
				),
				Button("disabledBtn", "Disabled").Disabled(true),
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 480, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		staticIDs := []string{
			"root/txt",
			"root/div",
			"root/cur",
			"root/curtxt",
			"root/paintOnly",
			"root/paintText",
			"root/disabledDiv",
			"root/disabledWrap/disabledTxt",
			"root/disabledBtn",
		}
		h.do(func() {
			if h.w.states["root/txt"] != nil {
				t.Fatal("cold static Text allocated elemState during build")
			}
			for _, id := range staticIDs {
				n := h.w.presentedNode(id)
				if n == nil {
					t.Fatalf("missing node %q", id)
				}
				if n.hoverStyle() || n.hoverFullFrame() || n.pressStyle() {
					t.Fatalf("node %q unexpectedly marked: hover=%v full=%v press=%v",
						id, n.hoverStyle(), n.hoverFullFrame(), n.pressStyle())
				}
			}
			n := h.w.presentedNode("root/paintHover")
			if n == nil || !n.hoverStyle() || n.hoverFullFrame() || n.pressStyle() {
				t.Fatalf("paintHover flags invalid: n=%v", n)
			}
		})

		for _, id := range staticIDs {
			var genBefore uint64
			var statesBefore int
			h.do(func() {
				genBefore = h.w.gen
				statesBefore = len(h.w.states)
			})
			if err := h.Hover(id); err != nil {
				t.Fatalf("hover %s: %v", id, err)
			}
			h.do(func() {
				if !slices.Contains(h.w.interact.hover.chain, id) {
					t.Fatalf("hoverChain %v missing %q", h.w.interact.hover.chain, id)
				}
				if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Fatalf("hovering %q emitted frame or dirtied state: gen %d->%d needsFrame=%v styleDirty=%v",
						id, genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
				}
				if id == "root/txt" && h.w.states["root/txt"] != nil {
					t.Fatal("hovering cold static Text lazily allocated elemState")
				}
				if len(h.w.states) != statesBefore {
					t.Fatalf("hovering static node %q lazily allocated elemState (%d -> %d)", id, statesBefore, len(h.w.states))
				}
				// Press and release on static node must also allocate nothing and emit zero frames.
				p := h.w.presentedNode(id).bounds.Center()
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
				if h.w.paintOnly || len(h.w.paintIDs) != 0 || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Fatalf("pressing static %q marked paint/dirty state", id)
				}
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y})
				if h.w.paintOnly || len(h.w.paintIDs) != 0 || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Fatalf("releasing static %q marked paint/dirty state", id)
				}
			})
		}

		// Leaving static nodes produces zero frames too.
		var leaveGen uint64
		h.do(func() { leaveGen = h.w.gen })
		movePointer(h, Point{X: 315, Y: 475})
		h.do(func() {
			if h.w.gen != leaveGen || h.w.needsFrame || len(h.w.styleDirty) != 0 {
				t.Fatalf("leaving static nodes produced frame: gen %d->%d needsFrame=%v", leaveGen, h.w.gen, h.w.needsFrame)
			}
		})

		// Subscribing PaintStyle+HoverStyle (with Cursor inside HoverStyle) resolves via paintOverrides.
		if err := h.Hover("root/paintHover"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "root/paintHover", hoverBg)
		h.do(func() {
			n := h.w.presentedNode("root/paintHover")
			if s, ok := h.w.presented.paintOverrides[n]; !ok || s.cursor != CursorPointer {
				t.Fatalf("paintHover cursor override missing after Hover: ok=%v style=%+v", ok, s)
			}
		})
	})
}

func TestForwardHoverSubscriptionSpecialContexts(t *testing.T) {
	t.Run("unsafe parent and safe child plus transition", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			base, hov := RGB(0x203040), RGB(0x506070)
			childView := newView(func(cx *Cx) Element {
				return Div().ID("child").Column().Child(
					Div().ID("safeBox").Size(40).Background(base).HoverStyle(func(s *Style) { s.Background(hov) }),
					Div().ID("transBox").Size(40).Background(base).Transition(120*time.Millisecond).HoverStyle(func(s *Style) { s.Background(hov) }),
					Div().ID("hiddenWrap").Hidden(true).Child(
						Div().ID("hidChild").Size(20).Background(base).HoverStyle(func(s *Style) { s.Background(hov) }),
					),
				)
			})
			parent := newView(func(cx *Cx) Element {
				return Div().ID("parent").Column().Child(
					TextField("tf", ""), // forces !c.safe on parent view
					Div().ID("unsafeBox").Size(40).Background(base).HoverStyle(func(s *Style) { s.Background(hov) }),
					Embed(childView),
				)
			})
			h := NewHeadless(parent, HeadlessOptions{Width: 300, Height: 300, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				if c := h.w.views[parent].build; c == nil || c.safe {
					t.Fatalf("expected !c.safe parent view, got %+v", c)
				}
				if c := h.w.views[childView].build; c == nil || !c.safe {
					t.Fatalf("expected c.safe child view, got %+v", c)
				}
				for _, id := range []string{"parent/unsafeBox", "parent/child/safeBox", "parent/child/transBox", "parent/child/hiddenWrap/hidChild"} {
					if n := h.w.presentedNode(id); !n.hoverStyle() {
						t.Fatalf("node %q missing nodeHoverStyle", id)
					}
				}
				if n := h.w.presentedNode("parent/child/transBox"); n.styleReads != 0 {
					t.Fatalf("transition node should not register styleReads, got %d", n.styleReads)
				}
			})

			if err := h.Hover("parent/unsafeBox"); err != nil {
				t.Fatal(err)
			}
			expectBg(t, h, "parent/unsafeBox", hov)

			if err := h.Hover("parent/child/safeBox"); err != nil {
				t.Fatal(err)
			}
			expectBg(t, h, "parent/child/safeBox", hov)

			if err := h.Hover("parent/child/transBox"); err != nil {
				t.Fatal(err)
			}
			h.Advance(200 * time.Millisecond)
			expectBg(t, h, "parent/child/transBox", hov)
			noErrors(t, h)
		})
	})

	t.Run("framework layers viewBuilds zero toast and titlebar", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("body").SizeFull().MovesWindow().Column().Child(
				Button("toast", "Show Toast").OnClick(func(cx *Cx) {
					cx.Toast(Toast{Text: "Saved", Action: "Undo", OnAction: func(*Cx) {}, Duration: 500 * time.Millisecond})
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{
			Width: 360, Height: 240, ManualClock: true,
			TitleBar: TitleBarOverlay, verifyIncremental: true,
		})
		defer h.Close()
		h.do(func() {
			h.w.setTitleBar(&standardTitleBarProbe{height: platform.LinuxTitleBarStandardHeight, headlessTitleBar: headlessTitleBar{
				controlStyle: platform.WindowControlStyleGNOME,
				right:        []platform.WindowControl{platform.WindowControlClose},
			}})
		})
		noErrors(t, h)

		// Titlebar close button is built with len(b.viewBuilds)==0 and consumes hover+press.
		const closeID = "window-controls/window-controls-right/close"
		var closeCenter Point
		h.do(func() {
			closeBtn := h.w.presentedNode(closeID)
			if closeBtn == nil || !closeBtn.hoverStyle() || !closeBtn.pressStyle() {
				t.Errorf("titlebar close button flags invalid: %v", closeBtn)
				return
			}
			closeCenter = closeBtn.bounds.Center()
		})
		if t.Failed() {
			return
		}
		if err := h.Hover(closeID); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: closeCenter.X, Y: closeCenter.Y, Clicks: 1})
			if !h.w.isPressed(closeID) {
				t.Error("titlebar close button did not capture press")
			}
			h.w.cancelTitleBarPress()
			if h.w.isPressed(closeID) {
				t.Error("cancelTitleBarPress did not clear capture")
			}
		})

		// Trigger Toast: action/close buttons subscribe to hover, while toast card uses isHovered for keepalive with 0 elemState alloc.
		if err := h.Click("body/toast"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			card := h.w.presentedNode("toasts/t1")
			act := h.w.presentedNode("toasts/t1/action")
			cls := h.w.presentedNode("toasts/t1/close")
			if card == nil || act == nil || cls == nil {
				t.Errorf("toast nodes missing: card=%v act=%v cls=%v", card, act, cls)
				return
			}
			if card.hoverStyle() || card.hoverFullFrame() || card.pressStyle() {
				t.Error("toast card should not subscribe visual hover/press")
			}
			if !act.hoverStyle() || !cls.hoverStyle() {
				t.Errorf("toast action/close missing hoverStyle: act=%v cls=%v", act.hoverStyle(), cls.hoverStyle())
			}
		})
		// Wait for Enter motion to settle so no animation build runs, then clear card
		// elemState and verify setHoverChain + expireToast keep toast alive via
		// isHovered(id) with zero lazy elemState allocation and zero redraw.
		movePointer(h, Point{X: 10, Y: 10})
		h.Advance(300 * time.Millisecond)
		var toastGen uint64
		h.do(func() {
			delete(h.w.states, "toasts/t1")
			toastGen = h.w.gen
		})
		if err := h.Hover("toasts/t1"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if !h.w.isHovered("toasts/t1") {
				t.Errorf("hoverChain %v does not include toasts/t1", h.w.interact.hover.chain)
			}
			if h.w.states["toasts/t1"] != nil {
				t.Error("hovering toast card lazily allocated elemState")
			}
			if h.w.gen != toastGen || h.w.needsFrame {
				t.Errorf("hovering toast card emitted frame: %d->%d needsFrame=%v", toastGen, h.w.gen, h.w.needsFrame)
			}
		})
		h.Advance(400 * time.Millisecond)
		if h.Find("toasts/t1") == nil {
			t.Fatal("hovered toast expired despite live hoverChain keepalive")
		}
		h.do(func() {
			if h.w.states["toasts/t1"] != nil {
				t.Error("expireToast check allocated elemState")
			}
			if h.w.gen != toastGen || h.w.needsFrame {
				t.Errorf("expireToast keepalive triggered redraw: %d->%d needsFrame=%v", toastGen, h.w.gen, h.w.needsFrame)
			}
		})
		if err := h.Hover("toasts/t1/action"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "toasts/t1/action", h.w.app.theme.SurfaceHover)
		movePointer(h, Point{X: 10, Y: 10})
		h.Advance(1500 * time.Millisecond)
		if h.Find("toasts/t1") != nil {
			t.Fatal("toast did not expire after pointer left")
		}
		noErrors(t, h)
	})
}

func TestForwardHoverFailedCandidateFrameIsolation(t *testing.T) {
	base, hov := RGB(0x112233), RGB(0x446688)

	t.Run("static to failing hover candidate stays zero-frame until recovery", func(t *testing.T) {
		addHover, breakBuild := false, false
		v := newView(func(cx *Cx) Element {
			box := Div().ID("box").Size(60).Background(base)
			txt := Text("static").ID("txt").Height(24).Shrink(0)
			if addHover {
				box.HoverStyle(func(s *Style) { s.Background(hov) })
				txt.HoverStyle(func(s *Style) { s.TextColor(hov) })
			}
			root := Div().ID("root").Column().Child(box, txt)
			if breakBuild {
				root.Child(Div().ID("box")) // duplicate ID causes candidate frame failure
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 240, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Candidate frame adds HoverStyle AND fails.
		h.do(func() {
			addHover, breakBuild = true, true
			h.w.invalidate(v)
		})
		errs := len(h.Errors())
		if errs == 0 {
			t.Fatal("expected duplicate ID candidate build failure")
		}

		// Old presented frame remains active: hovering box or txt must emit zero frames and oracle must match.
		var beforeGen uint64
		h.do(func() {
			beforeGen = h.w.gen
			if n := h.w.presentedNode("root/box"); n.hoverStyle() {
				t.Fatal("failed candidate mutated presented box hoverStyle")
			}
			if n := h.w.presentedNode("root/txt"); n.hoverStyle() {
				t.Fatal("failed candidate mutated presented txt hoverStyle")
			}
		})
		if err := h.Hover("root/box"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if h.w.gen != beforeGen || h.w.needsFrame || len(h.w.styleDirty) != 0 {
				t.Fatalf("hovering old static box after failed candidate emitted frame %d->%d", beforeGen, h.w.gen)
			}
		})
		if err := h.Hover("root/txt"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if h.w.gen != beforeGen || h.w.needsFrame || len(h.w.styleDirty) != 0 {
				t.Fatalf("hovering old static txt after failed candidate emitted frame %d->%d", beforeGen, h.w.gen)
			}
		})

		// Move off, clear breakBuild, and recover.
		movePointer(h, Point{X: 280, Y: 220})
		update(h, v, func() { breakBuild = false })
		if len(h.Errors()) != errs {
			t.Fatalf("unexpected recovery errors: %v", h.Errors()[errs:])
		}
		if err := h.Hover("root/box"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "root/box", hov)
		if err := h.Hover("root/txt"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "root/box", base)
		if len(h.Errors()) != errs {
			t.Fatalf("unexpected post-recovery errors: %v", h.Errors()[errs:])
		}
	})
}

func TestForwardHoverUnsubscribeAndStationaryPointer(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		base, hov := RGB(0x223344), RGB(0x557799)

		// Part A: focus + scroll node unsubscribes while hovered, leaves with 0 frames, resubscribes cleanly.
		hasHover := true
		vScroll := newView(func(cx *Cx) Element {
			box := Div().ID("scroll").Column().Focusable().Width(120).Height(80).OverflowYScroll().Background(base)
			if hasHover {
				box.HoverStyle(func(s *Style) { s.Background(hov) })
			}
			for range 6 {
				box.Child(Div().Height(40).Shrink(0))
			}
			return Div().ID("root").Column().Child(box)
		})
		h := NewHeadless(vScroll, HeadlessOptions{Width: 240, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		h.Focus("root/scroll")
		if err := h.Scroll("root/scroll", 40); err != nil {
			t.Fatal(err)
		}
		if err := h.Hover("root/scroll"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "root/scroll", hov)
		var savedScroll float32
		h.do(func() { savedScroll = h.w.states["root/scroll"].scroll.Y })
		if savedScroll <= 0 {
			t.Fatalf("expected non-zero scroll offset, got %v", savedScroll)
		}

		// Remove HoverStyle while pointer hovers, focused & scrolled.
		update(h, vScroll, func() { hasHover = false })
		expectBg(t, h, "root/scroll", base)
		if h.Focused() != "root/scroll" {
			t.Fatalf("lost focus across unsubscribe: %q", h.Focused())
		}

		// Leave pointer: 0 frames, surviving st.hovered mirrors false!
		var leaveGen uint64
		h.do(func() { leaveGen = h.w.gen })
		movePointer(h, Point{X: 220, Y: 180})
		h.do(func() {
			if h.w.gen != leaveGen || h.w.needsFrame || len(h.w.styleDirty) != 0 {
				t.Fatalf("leaving unsubscribed focus/scroll box emitted frame %d->%d", leaveGen, h.w.gen)
			}
			st := h.w.states["root/scroll"]
			if st == nil || st.hovered || st.scroll.Y != savedScroll {
				t.Fatalf("surviving state failed mirror or scroll check: st=%+v", st)
			}
		})

		// Resubscribe HoverStyle while pointer is outside: must stay base, NOT stuck hovered.
		update(h, vScroll, func() { hasHover = true })
		expectBg(t, h, "root/scroll", base)
		if err := h.Hover("root/scroll"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "root/scroll", hov)

		// Part B: Stationary pointer resting on cold static Text & static Div gains HoverStyle immediately on rebuild.
		stationarySub := false
		vStat := newView(func(cx *Cx) Element {
			box := Div().ID("box").Size(80).Background(base)
			txt := Text("stationary").ID("txt").Height(24).Shrink(0).TextColor(base)
			if stationarySub {
				box.HoverStyle(func(s *Style) { s.Background(hov) })
				txt.HoverStyle(func(s *Style) { s.TextColor(hov) })
			}
			return Div().ID("root").Column().Child(box, txt)
		})
		hs := NewHeadless(vStat, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: verify})
		defer hs.Close()
		noErrors(t, hs)

		var statGen uint64
		hs.do(func() { statGen = hs.w.gen })
		if err := hs.Hover("root/txt"); err != nil {
			t.Fatal(err)
		}
		hs.do(func() {
			if hs.w.gen != statGen || hs.w.states["root/txt"] != nil {
				t.Fatalf("cold stationary hover unexpectedly mutated state/gen: %d->%d st=%v", statGen, hs.w.gen, hs.w.states["root/txt"])
			}
		})
		// Pointer stays stationary on root/txt; rebuild adding HoverStyle.
		update(hs, vStat, func() { stationarySub = true })
		var txtHoverStyle bool
		hs.do(func() {
			txtHoverStyle = hs.w.presentedNode("root/txt").hoverStyle()
		})
		if painted, _ := paintedStyle(t, hs, "root/txt"); painted.textColor != hov || !txtHoverStyle {
			t.Fatalf("stationary txt rebuild did not activate hover style immediately: color=%v want %v hoverStyle=%v",
				painted.textColor, hov, txtHoverStyle)
		}
		// Leave txt -> returns to base color cleanly.
		movePointer(hs, Point{X: 190, Y: 190})
		if painted, _ := paintedStyle(t, hs, "root/txt"); painted.textColor != base {
			t.Fatalf("leaving stationary txt did not clear hover style: %v", painted.textColor)
		}
	})
}

func TestForwardHoverFocusOnlyDoesNotDirtyOrBlockRepaint(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		base, foc := RGB(0x223344), RGB(0x884422)
		animC := RGB(0x114466)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("focusBox").Focusable().Size(60).Background(base).FocusStyle(func(s *Style) { s.Background(foc) }),
				Div().ID("animBox").Size(40).Background(animC).Transition(160*time.Millisecond),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		// Start light transition animation on animBox.
		update(h, v, func() { animC = RGB(0x2288aa) })
		h.Advance(16 * time.Millisecond)
		noErrors(t, h)

		// Hover and leave focus-only focusBox: must NEVER add focusBox to styleDirty or block w.repaint.
		var beforeGen uint64
		h.do(func() { beforeGen = h.w.gen })
		if err := h.Hover("root/focusBox"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if h.w.gen != beforeGen || len(h.w.styleDirty) != 0 {
				t.Fatalf("hovering focus-only box dirtied styleDirty=%v or emitted frame %d->%d", h.w.styleDirty, beforeGen, h.w.gen)
			}
		})
		// Advance animation frame: must stay on light repaint path (repainted == true).
		h.Advance(16 * time.Millisecond)
		h.do(func() {
			if !h.w.presented.repainted {
				t.Fatal("hovering focus-only box blocked w.repaint on active transition")
			}
			if len(h.w.styleDirty) != 0 {
				t.Fatalf("unexpected styleDirty after animation tick: %v", h.w.styleDirty)
			}
		})

		// Leave focusBox and confirm focus change still styles focusBox cleanly.
		movePointer(h, Point{X: 220, Y: 180})
		h.Focus("root/focusBox")
		expectBg(t, h, "root/focusBox", foc)
	})
}

func TestForwardHoverMenuWebViewAndRichConsumers(t *testing.T) {
	t.Run("menuList keyboard and mouse switching plus disabled item", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(300).Child(
				Button("btn", "Menu").Menu(
					MenuItem{ID: "first", Title: "First"},
					MenuItem{ID: "disabled", Title: "Disabled", Disabled: true},
					MenuItem{ID: "sub", Title: "Submenu", Items: []MenuItem{{ID: "leaf", Title: "Leaf"}}},
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 280, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		if err := h.Click("root/btn"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if n := h.w.presentedNode("root/btn/menu/first"); n == nil || !n.hoverFullFrame() {
				t.Fatalf("choosable menu row missing hoverFullFrame: %v", n)
			}
			if n := h.w.presentedNode("root/btn/menu/disabled"); n == nil || n.hoverFullFrame() || n.hoverStyle() {
				t.Fatalf("disabled menu row unexpectedly subscribed hover: %v", n)
			}
		})
		if err := h.Press("down"); err != nil {
			t.Fatal(err)
		}
		if err := h.Hover("root/btn/menu/sub"); err != nil {
			t.Fatal(err)
		}
		if h.Find("root/btn/menu/sub/menu/leaf") != nil {
			t.Fatal("hovering submenu item opened submenu before delay")
		}
		h.Advance(menuSubOpenDelay)
		if h.Find("root/btn/menu/sub/menu/leaf") == nil {
			t.Fatal("hovering submenu item via isHovered did not open submenu")
		}
		h.do(func() {
			if !h.w.isHovered("root/btn/menu/sub") {
				t.Fatal("isHovered lost menu sub state")
			}
		})
		// Switching back to keyboard moves selection without error.
		if err := h.Press("right"); err != nil {
			t.Fatal(err)
		}
		if err := h.Hover("root/btn/menu/first"); err != nil {
			t.Fatal(err)
		}
		if err := h.Press("down"); err != nil {
			t.Fatal(err)
		}
		var firstCenter, disabledCenter Point
		h.do(func() {
			if st := h.w.states["root/btn"]; st == nil || st.menu == nil || st.menu.keyAt == nil {
				t.Fatalf("Down did not latch menu.keyAt before PointerDown: %+v", st)
			}
			firstCenter = h.w.presented.windowBounds(h.w.presentedNode("root/btn/menu/first")).Center()
			disabledCenter = h.w.presented.windowBounds(h.w.presentedNode("root/btn/menu/disabled")).Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: disabledCenter.X, Y: disabledCenter.Y, Clicks: 1})
			if st := h.w.states["root/btn"]; st != nil && st.menu != nil && st.menu.keyAt != nil {
				t.Errorf("PointerDown on disabled menu item left stale menu.keyAt=%v", *st.menu.keyAt)
			}
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: disabledCenter.X, Y: disabledCenter.Y, Clicks: 1})
		})
		movePointer(h, firstCenter)
		h.do(func() {
			if st := h.w.states["root/btn"]; st == nil || st.menu == nil || st.menu.rootActive() != 0 {
				t.Errorf("returning pointer after PointerDown did not restore active item, state=%+v", st)
			}
		})
		noErrors(t, h)
	})

	t.Run("WebView static hover and active", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			base, hov, act := RGB(0x111111), RGB(0x224466), RGB(0x664422)
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					WebView("static").Width(100).Height(40).Background(base),
					WebView("hoverOnly").Width(100).Height(40).Background(base).HoverStyle(func(s *Style) { s.Background(hov) }),
					WebView("activeWV").Width(100).Height(40).Background(base).
						HoverStyle(func(s *Style) { s.Background(hov) }).
						ActiveStyle(func(s *Style) { s.Background(act) }),
					WebView("disWV").Width(100).Height(40).Disabled(true).Background(base).
						HoverStyle(func(s *Style) { s.Background(hov) }).
						ActiveStyle(func(s *Style) { s.Background(act) }),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 260, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				if n := h.w.presentedNode("root/static"); n.hoverFullFrame() || n.hoverStyle() || n.pressStyle() {
					t.Fatalf("static WebView should have no hover/press flags")
				}
				if n := h.w.presentedNode("root/hoverOnly"); !n.hoverFullFrame() || n.pressStyle() {
					t.Fatalf("hoverOnly WebView flags wrong: full=%v press=%v", n.hoverFullFrame(), n.pressStyle())
				}
				if n := h.w.presentedNode("root/activeWV"); !n.hoverFullFrame() || !n.pressStyle() {
					t.Fatalf("activeWV WebView flags wrong: full=%v press=%v", n.hoverFullFrame(), n.pressStyle())
				}
				if n := h.w.presentedNode("root/disWV"); n.hoverFullFrame() || n.hoverStyle() || n.pressStyle() {
					t.Fatalf("disabled WebView unexpectedly marked")
				}
			})

			var staticGen uint64
			h.do(func() { staticGen = h.w.gen })
			if err := h.Hover("root/static"); err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				if h.w.gen != staticGen || h.w.needsFrame {
					t.Fatalf("hovering static WebView produced frame %d->%d", staticGen, h.w.gen)
				}
			})

			if err := h.Hover("root/hoverOnly"); err != nil {
				t.Fatal(err)
			}
			expectBg(t, h, "root/hoverOnly", hov)

			if err := h.Hover("root/activeWV"); err != nil {
				t.Fatal(err)
			}
			expectBg(t, h, "root/activeWV", hov)
			// WebView has no pointerPressTarget click capture by default (real pointer
			// down forwards via hostCapture and skips capturePress — historical routing
			// outside D3569), so verify capturePress/releasePress symmetry directly.
			h.do(func() {
				h.w.capturePress(h.w.presentedNode("root/activeWV"))
			})
			expectBg(t, h, "root/activeWV", act)
			h.do(func() {
				if id := h.w.releasePress(true); id != "root/activeWV" {
					t.Errorf("releasePress = %q, want root/activeWV", id)
				}
			})
			expectBg(t, h, "root/activeWV", hov)
		})
	})

	t.Run("Rich synthetic links hover color underline and disabled zero frames", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Rich(Span("Read "), Span("guide").Link(func(*Cx) {})).ID("live"),
					Div().ID("dis").Disabled(true).Child(
						Rich(Span("Read "), Span("locked").Link(func(*Cx) {})).ID("rich"),
					),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				ln := h.w.presentedNode("root/live/link0")
				dis := h.w.presentedNode("root/dis/rich/link0")
				if ln == nil || !ln.hoverFullFrame() || ln.hoverStyle() {
					t.Fatalf("live Rich link flags invalid: %v", ln)
				}
				if dis == nil || dis.hoverFullFrame() || dis.hoverStyle() {
					t.Fatalf("disabled Rich link flags invalid: %v", dis)
				}
				if h.w.states["root/live/link0"] != nil {
					t.Fatal("Rich link allocated elemState during build")
				}
			})

			quadCount := func() int {
				var q int
				h.do(func() {
					accent := toSceneColor(linkHoverColor(h.w.app.theme), 1)
					for _, quad := range h.w.presented.scene.Quads {
						if quad.Fill == accent {
							q++
						}
					}
				})
				return q
			}
			hoverColor := linkHoverColor(h.w.app.theme)
			if glyphsColored(h, hoverColor) != 0 || quadCount() != 0 {
				t.Fatal("unhovered Rich link rendered link hover glyph or underline")
			}

			if err := h.Hover("root/live/link0"); err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				if h.w.states["root/live/link0"] != nil {
					t.Fatal("hovering Rich link lazily allocated elemState")
				}
			})
			if glyphsColored(h, hoverColor) == 0 || quadCount() == 0 {
				t.Fatal("hovered Rich link did not paint linkHoverColor text and underline quad")
			}

			// Hovering disabled Rich link from a clean position produces zero frames.
			movePointer(h, Point{X: 290, Y: 190})
			var disGen uint64
			h.do(func() { disGen = h.w.gen })
			if err := h.Hover("root/dis/rich/link0"); err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				if h.w.gen != disGen || h.w.needsFrame {
					t.Fatalf("hovering disabled Rich link emitted frame %d->%d", disGen, h.w.gen)
				}
			})
		})
	})
}

func TestForwardPressSymmetryAndSelectableTextZeroPaint(t *testing.T) {
	t.Run("static selectable Text press and release zero markPaintState across reset paths", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(240).Child(
				Text("Selectable words here").ID("sel").Selectable(),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Pre-focus selectable text so capture/release can be exercised cleanly.
		h.Focus("root/sel")
		pressStatic := func() Point {
			var p Point
			h.do(func() {
				n := h.w.presentedNode("root/sel")
				if n.pressStyle() || n.hoverStyle() {
					t.Error("static selectable Text unexpectedly set flags")
				}
				p = Point{X: n.bounds.X + 4, Y: n.bounds.Y + n.bounds.Height/2}
				h.w.capturePress(n)
				if h.w.captureID() != "root/sel" {
					t.Errorf("capture = %q, want root/sel", h.w.captureID())
				}
				if st := h.w.states["root/sel"]; st == nil || !st.pressed {
					t.Errorf("selectable state did not mirror pressed=true: %+v", st)
				}
				if h.w.paintOnly || len(h.w.paintIDs) != 0 || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Errorf("static selectable capturePress marked paint/frame: paintOnly=%v paintIDs=%v needsFrame=%v styleDirty=%v",
						h.w.paintOnly, h.w.paintIDs, h.w.needsFrame, h.w.styleDirty)
				}
			})
			return p
		}

		// Also verify real PointerDown/PointerUp on static selectable Text never marks paintIDs / styleDirty.
		h.do(func() {
			n := h.w.presentedNode("root/sel")
			p := Point{X: n.bounds.X + n.bounds.Width - 2, Y: n.bounds.Y + n.bounds.Height/2}
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
			if h.w.paintOnly || len(h.w.paintIDs) != 0 || len(h.w.styleDirty) != 0 {
				t.Errorf("static selectable PointerDown triggered markPaintState/styleDirty: paintOnly=%v paintIDs=%v styleDirty=%v",
					h.w.paintOnly, h.w.paintIDs, h.w.styleDirty)
			}
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y})
			if h.w.paintOnly || len(h.w.paintIDs) != 0 || len(h.w.styleDirty) != 0 {
				t.Errorf("static selectable PointerUp triggered markPaintState/styleDirty: paintOnly=%v paintIDs=%v styleDirty=%v",
					h.w.paintOnly, h.w.paintIDs, h.w.styleDirty)
			}
		})

		// 1. pointerUp
		p := pressStatic()
		h.do(func() {
			beforeGen := h.w.gen
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y})
			if h.w.captureID() != "" || h.w.states["root/sel"].pressed || h.w.paintOnly || len(h.w.paintIDs) != 0 || h.w.needsFrame || h.w.gen != beforeGen {
				t.Error("static selectable PointerUp emitted paint/frame or kept pressed")
			}
		})

		// 2. cancelTitleBarPress
		pressStatic()
		h.do(func() {
			h.w.titleBar = &titleBarState{}
			h.w.cancelTitleBarPress()
			if h.w.captureID() != "" || h.w.states["root/sel"].pressed || h.w.paintOnly || len(h.w.paintIDs) != 0 || h.w.needsFrame {
				t.Error("cancelTitleBarPress on static selectable emitted paint/frame or kept pressed")
			}
			h.w.titleBar = nil
		})

		// 3. resetForTrayPanelClose
		pressStatic()
		h.do(func() {
			beforeGen := h.w.gen
			h.w.resetForTrayPanelClose(0)
			if h.w.gen != beforeGen || h.w.captureID() != "" || h.w.states["root/sel"].pressed ||
				h.w.paintOnly || len(h.w.paintIDs) != 0 || h.w.needsFrame || len(h.w.styleDirty) != 0 {
				t.Errorf("resetForTrayPanelClose on static selectable emitted paint/frame or kept pressed: gen=%d->%d capture=%q paintOnly=%v ids=%v needsFrame=%v styleDirty=%v",
					beforeGen, h.w.gen, h.w.captureID(), h.w.paintOnly, h.w.paintIDs, h.w.needsFrame, h.w.styleDirty)
			}
		})

		// 4. interruptForModalBlock
		pressStatic()
		var modal *Window
		h.do(func() {
			modal = h.app.OpenWindow(WindowOptions{
				Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, emptyView())
			if h.w.captureID() != "" || h.w.states["root/sel"].pressed || h.w.paintOnly || len(h.w.paintIDs) != 0 || h.w.needsFrame {
				t.Error("interruptForModalBlock on static selectable emitted paint/frame or kept pressed")
			}
		})
		h.Run(func(*App) { modal.Close() })
	})

	t.Run("ActiveStyle control marks paint state symmetrically across all release paths and commit", func(t *testing.T) {
		disableBtn := false
		v := newView(func(cx *Cx) Element {
			b := Button("act", "PressMe").Transition(0).OnClick(func(*Cx) {}).ActiveStyle(func(s *Style) { s.Background(RGB(0x993355)) })
			if disableBtn {
				b.Disabled(true)
			}
			return Div().ID("root").Size(200).Child(b)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Pre-focus root/act so pressing checks markPaintState directly (without focus markDirty taking precedence).
		h.Focus("root/act")
		var modal *Window
		h.do(func() {
			btn := h.w.presentedNode("root/act")
			if !btn.pressStyle() || !btn.hoverStyle() {
				t.Errorf("ActiveStyle button missing pressStyle/hoverStyle: %v", btn)
				return
			}
			p := btn.bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
			if !h.w.paintOnly || !h.w.paintIDs["root/act"] {
				t.Errorf("ActiveStyle PointerDown did not markPaintState: paintOnly=%v ids=%v", h.w.paintOnly, h.w.paintIDs)
			}
		})
		expectBg(t, h, "root/act", RGB(0x993355))

		// Verify cancelTitleBarPress and resetForTrayPanelClose markPaintState symmetrically on ActiveStyle controls.
		h.do(func() {
			h.w.titleBar = &titleBarState{}
			h.w.cancelTitleBarPress()
			if h.w.captureID() != "" || h.w.states["root/act"].pressed || !h.w.paintIDs["root/act"] {
				t.Errorf("cancelTitleBarPress failed symmetric ActiveStyle release: capture=%q ids=%v", h.w.captureID(), h.w.paintIDs)
			}
			h.w.titleBar = nil
		})
		h.do(func() {
			p := h.w.presentedNode("root/act").bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
		})
		expectBg(t, h, "root/act", RGB(0x993355))
		h.do(func() {
			beforeGen := h.w.gen
			h.w.resetForTrayPanelClose(0)
			if h.w.captureID() != "" || h.w.states["root/act"].pressed || h.w.gen != beforeGen+1 || !h.w.presented.repainted {
				t.Errorf("resetForTrayPanelClose failed symmetric ActiveStyle release: capture=%q gen=%d->%d repainted=%v",
					h.w.captureID(), beforeGen, h.w.gen, h.w.presented.repainted)
			}
		})
		expectBg(t, h, "root/act", h.w.app.theme.Surface)

		// Commit-time capture cancellation when becoming disabled clears pressed mirror without stale capture.
		h.do(func() {
			p := h.w.presentedNode("root/act").bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
		})
		update(h, v, func() { disableBtn = true })
		h.do(func() {
			if h.w.captureID() != "" || h.w.states["root/act"].pressed {
				t.Errorf("commit cancel left pressed=%v capture=%q", h.w.states["root/act"].pressed, h.w.captureID())
			}
		})

		update(h, v, func() { disableBtn = false })
		h.Focus("root/act")
		h.do(func() {
			p := h.w.presentedNode("root/act").bounds.Center()
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
		})
		expectBg(t, h, "root/act", RGB(0x993355))
		h.do(func() {
			modal = h.app.OpenWindow(WindowOptions{
				Title: "Modal", Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, emptyView())
			if h.w.captureID() != "" || h.w.states["root/act"].pressed || !h.w.paintIDs["root/act"] {
				t.Error("modal block did not symmetrically markPaintState & release ActiveStyle button")
			}
		})
		h.Run(func(*App) { modal.Close() })
		noErrors(t, h)
	})
}

func TestForwardHoverMultiPassStyleWatchReuse(t *testing.T) {
	base, hov := RGB(0x112233), RGB(0x446688)

	t.Run("pass 1 watch then pass 2 static clears styleWatch", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			var sizerW float32 = 40
			addHoverThenDrop := false
			sawOnSizeChanged := false
			sawPass1Watch := false
			root := newView(func(cx *Cx) Element {
				sizer := Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
					if addHoverThenDrop && sz.Width == 80 {
						sawOnSizeChanged = true
						if tx := cx.w.frameTx; tx != nil {
							if nb, ok := tx.pendingStyleWatchOf("root/box"); ok && nb != nil && stateFields(nb.styleReads) == stateHover {
								sawPass1Watch = true
							}
						}
						if st := cx.w.states["root/box"]; st != nil && st.styleWatch != nil {
							t.Errorf("uncommitted pass 1 watch mutated committed st.styleWatch: %+v", st.styleWatch)
						}
						addHoverThenDrop = false
						cx.Notify()
					}
				})
				box := Div().ID("box").Size(50).Background(base)
				if addHoverThenDrop {
					box.HoverStyle(func(s *Style) { s.Background(hov) })
				}
				return Div().ID("root").Column().Child(sizer, box)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			update(h, root, func() {
				sizerW = 80
				addHoverThenDrop = true
			})
			noErrors(t, h)
			if !sawOnSizeChanged || !sawPass1Watch {
				t.Fatalf("pass 1 watch -> pass 2 static path did not trigger as expected: onSizeChanged=%v pass1Watch=%v",
					sawOnSizeChanged, sawPass1Watch)
			}
			var genBefore uint64
			h.do(func() {
				genBefore = h.w.gen
				n := h.w.presentedNode("root/box")
				if n == nil || n.hoverStyle() || n.styleReads != 0 {
					t.Fatalf("expected static committed box in pass 2, got %+v", n)
				}
				st := h.w.states["root/box"]
				if st != nil && st.styleWatch != nil {
					t.Errorf("pass 2 static box kept stale styleWatch from pass 1: %+v", st.styleWatch)
				}
			})
			if err := h.Hover("root/box"); err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				if !h.w.isHovered("root/box") {
					t.Error("hoverChain missing root/box")
				}
				if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Errorf("hovering after pass 2 static emitted frame/dirty: gen=%d->%d needsFrame=%v styleDirty=%v",
						genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
				}
			})
		})
	})
}

func TestForwardHoverStaticCanvasZeroFrames(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		base, hov := RGB(0x203040), RGB(0x507090)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(240).Child(
				Canvas(func(*Painter) {}).ID("staticCanvas").Size(50).Background(base),
				Canvas(func(*Painter) {}).ID("hoverCanvas").Size(50).Background(base).
					HoverStyle(func(s *Style) { s.Background(hov) }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		var genBefore uint64
		h.do(func() {
			genBefore = h.w.gen
			if n := h.w.presentedNode("root/staticCanvas"); n.hoverStyle() || n.hoverFullFrame() || n.pressStyle() {
				t.Errorf("static Canvas unexpectedly marked: hover=%v full=%v press=%v",
					n.hoverStyle(), n.hoverFullFrame(), n.pressStyle())
			}
			if n := h.w.presentedNode("root/hoverCanvas"); !n.hoverStyle() || n.pressStyle() {
				t.Errorf("hoverCanvas flags invalid: hover=%v press=%v", n.hoverStyle(), n.pressStyle())
			}
		})
		if err := h.Hover("root/staticCanvas"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if !h.w.isHovered("root/staticCanvas") {
				t.Error("hoverChain missing root/staticCanvas")
			}
			if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
				t.Errorf("hovering static Canvas produced frame/dirty: gen %d->%d needsFrame=%v styleDirty=%v",
					genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
			}
		})
		if err := h.Hover("root/hoverCanvas"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "root/hoverCanvas", hov)
		noErrors(t, h)
	})
}

func TestForwardHoverWebViewContextMenuClearMovedKeyAt(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Size(360).Child(WebView("wv").Width(240).Height(160))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 360, verifyIncremental: true, compositedHost: cw})
	defer h.Close()
	noErrors(t, h)

	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 91,
		ContextMenu: &platform.WebViewContextMenu{
			X: 20, Y: 20,
			Items: []platform.WebViewContextMenuItem{
				{Action: 1, Label: "Inspect"},
				{Action: 2, Label: "Locked", Disabled: true},
				{Action: 3, Label: "Reload"},
			},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/menu") == nil {
		t.Fatal("WebView context menu did not open")
	}

	// Hover first enabled item, press Down to move active highlight and latch ctxMenu.ms.keyAt,
	// move across disabled item (which emits no rebuild), then hover back to first item.
	must(t, h.Hover("root/wv/menu/item0"))
	must(t, h.Press("down"))
	h.do(func() {
		ms := h.w.hosts["root/wv"].ctxMenu.ms
		if ms.rootActive() != 2 || ms.keyAt == nil {
			t.Errorf("Down did not advance active / latch keyAt: active=%d keyAt=%v", ms.rootActive(), ms.keyAt)
		}
	})

	must(t, h.Hover("root/wv/menu/item1"))
	h.do(func() {
		if ms := h.w.hosts["root/wv"].ctxMenu.ms; ms.keyAt != nil {
			t.Errorf("moving over disabled WebView context menu item kept keyAt=%v", ms.keyAt)
		}
	})

	must(t, h.Hover("root/wv/menu/item0"))
	if got := highlighted(h, "root/wv/menu"); got != "root/wv/menu/item0" {
		t.Fatalf("re-hovering item0 after moving off disabled item highlighted %q, want item0", got)
	}
	noErrors(t, h)
}

func TestForwardHoverWatchDivReplacedByStaticWebViewClearsWatch(t *testing.T) {
	t.Run("failed static WebView candidate preserves existing Div hover styleWatch", func(t *testing.T) {
		base, hov := RGB(0x223344), RGB(0x446688)
		useWebView, breakBuild := false, false
		v := newView(func(cx *Cx) Element {
			var child Element
			if useWebView {
				child = WebView("target").Width(100).Height(40).Background(base)
			} else {
				child = Div().ID("target").Width(100).Height(40).Background(base).
					HoverStyle(func(s *Style) { s.Background(hov) })
			}
			root := Div().ID("root").Size(240).Child(child)
			if breakBuild {
				root.Child(Div().ID("target"))
			}
			return root
		})
		// FOLLOWUPS #52 keeps failed candidate viewEntry.el un-rolled-back, so a
		// subsequent verifyIncremental repaint oracle on Frame 1 would replay the
		// broken candidate el; isolate from inherited AMBI_VERIFY_INCREMENTAL here.
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200})
		defer h.Close()
		noErrors(t, h)

		// Candidate replaces the Div with a static WebView and fails before commit:
		// readState must NOT strip the old presented Div's active styleWatch.
		h.do(func() {
			useWebView, breakBuild = true, true
			h.w.invalidate(v)
		})
		errs := len(h.Errors())
		if errs == 0 {
			t.Fatal("expected duplicate ID error on failed static WebView candidate")
		}
		h.do(func() {
			st := h.w.states["root/target"]
			if st == nil || st.styleWatch == nil {
				t.Errorf("failed static WebView candidate stripped presented Div styleWatch: %+v", st)
			}
			if !h.w.views[v].dirty || !h.w.repaintBlocked {
				t.Errorf("failed candidate did not preserve dirty/repaintBlocked: dirty=%v blocked=%v", h.w.views[v].dirty, h.w.repaintBlocked)
			}
		})
		// Clearing the failing candidate flags lets hover converge cleanly onto the preserved Div.
		h.do(func() { useWebView, breakBuild = false, false })
		if err := h.Hover("root/target"); err != nil {
			t.Fatal(err)
		}
		expectBg(t, h, "root/target", hov)
		movePointer(h, Point{X: 220, Y: 180})
		expectBg(t, h, "root/target", base)
		if len(h.Errors()) != errs {
			t.Fatalf("unexpected errors hovering preserved Div after failed candidate: %v", h.Errors()[errs:])
		}
	})

	t.Run("committed static WebView suppresses hover frames and styleDirty", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			base, hov := RGB(0x223344), RGB(0x446688)
			useWebView := false
			v := newView(func(cx *Cx) Element {
				var child Element
				if useWebView {
					child = WebView("target").Width(100).Height(40).Background(base)
				} else {
					child = Div().ID("target").Width(100).Height(40).Background(base).
						HoverStyle(func(s *Style) { s.Background(hov) })
				}
				return Div().ID("root").Size(240).Child(child)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				st := h.w.states["root/target"]
				if st == nil || st.styleWatch == nil {
					t.Errorf("initial watchStyle Div missing styleWatch: %+v", st)
				}
			})

			update(h, v, func() { useWebView = true })
			noErrors(t, h)

			var genBefore uint64
			h.do(func() {
				genBefore = h.w.gen
				if n := h.w.presentedNode("root/target"); n == nil || n.kind != kindWebView || n.styleReads != 0 || n.hoverStyle() {
					t.Errorf("expected static WebView node with styleReads=0, got %+v", n)
				}
			})

			if err := h.Hover("root/target"); err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				if !h.w.isHovered("root/target") {
					t.Error("hoverChain missing root/target")
				}
				if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Errorf("hovering replaced static WebView produced frame/dirty: gen %d->%d needsFrame=%v styleDirty=%v",
						genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
				}
			})
			noErrors(t, h)
		})
	})

	t.Run("repaint failure after committed static WebView keeps zero styleDirty on hover", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			base, hov := RGB(0x223344), RGB(0x446688)
			useWebView, failRepaint := false, false
			v := newView(func(cx *Cx) Element {
				var child Element
				if useWebView {
					child = WebView("target").Width(100).Height(40).Background(base)
				} else {
					child = Div().ID("target").Width(100).Height(40).Background(base).
						HoverStyle(func(s *Style) { s.Background(hov) })
				}
				return Div().ID("root").Column().Size(240).Child(
					child,
					Spinner().ID("spin").Size(16),
					Canvas(func(*Painter) {
						if failRepaint {
							panic("injected repaint boom")
						}
					}).ID("cv").Size(24),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			update(h, v, func() { useWebView = true })
			noErrors(t, h)

			// Trigger a repaint failure without changing w.passSeq: p.gen != w.gen
			// and !w.layoutStale now hold, while p.pass == w.passSeq still prevents
			// unioning the superseded Div styleWatch.nb.
			h.do(func() { failRepaint = true })
			h.Advance(100 * time.Millisecond)
			errs := len(h.Errors())
			if errs == 0 {
				t.Fatal("expected repaint panic error after Canvas fault")
			}

			var genBefore uint64
			h.do(func() {
				genBefore = h.w.gen
				p := h.w.presented
				if p == nil || p.gen == h.w.gen || h.w.layoutStale || p.pass != h.w.passSeq {
					t.Fatalf("unexpected frame state after repaint failure: p=%+v w.gen=%d passSeq=%d layoutStale=%v",
						p, h.w.gen, h.w.passSeq, h.w.layoutStale)
				}
			})
			if err := h.Hover("root/target"); err != nil {
				t.Fatal(err)
			}
			h.do(func() {
				if !h.w.isHovered("root/target") {
					t.Error("hoverChain missing root/target")
				}
				if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
					t.Errorf("hovering static WebView after repaint failure dirtied/emitted frame: gen %d->%d needsFrame=%v styleDirty=%v",
						genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
				}
			})
			if len(h.Errors()) != errs {
				t.Fatalf("unexpected errors hovering static WebView after repaint failure: %v", h.Errors()[errs:])
			}
		})
	})
}

func TestForwardFocusScrollStyleWatchKeptOnBlur(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		base, foc := RGB(0x112233), RGB(0x3377bb)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(240).Child(
				Div().ID("scroller").Size(120).Background(base).Focusable().
					FocusStyle(func(s *Style) { s.Background(foc).OverflowYScroll() }).
					Child(Div().Width(100).Height(300)),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectBg(t, h, "root/scroller", base)

		// Focus turns scroller into a scrollable watchStyle container: scrollerState (readState)
		// runs after watchStyle during build and must NOT drop st.styleWatch.
		h.Focus("root/scroller")
		expectBg(t, h, "root/scroller", foc)
		var genBefore uint64
		h.do(func() {
			genBefore = h.w.gen
			n := h.w.presentedNode("root/scroller")
			st := h.w.states["root/scroller"]
			if n == nil || !n.scrollable || n.styleReads&uint8(stateFocus) == 0 {
				t.Fatalf("expected scrollable focus styleReads on root/scroller, got %+v", n)
			}
			if st == nil || st.styleWatch == nil {
				t.Fatalf("scrollerState/readState stripped FocusStyle styleWatch: %+v", st)
			}
		})

		// Focus-only hover still emits 0 frames and 0 styleDirty.
		if err := h.Hover("root/scroller"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if h.w.gen != genBefore || len(h.w.styleDirty) != 0 {
				t.Fatalf("hovering FocusStyle+OverflowYScroll emitted frame %d->%d styleDirty=%v",
					genBefore, h.w.gen, h.w.styleDirty)
			}
		})

		// Blur must observe stateFocus via preserved styleWatch and revert Bg(base).
		h.Focus("")
		expectBg(t, h, "root/scroller", base)
		noErrors(t, h)
	})
}

func TestForwardMultiPassAddedFocusStyleOnSizeChangeFocus(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		base, foc := RGB(0x202020), RGB(0x3366aa)
		wantFocusStyle := false
		var sizerW float32 = 40
		sizerTick := 0
		boxView := newView(func(cx *Cx) Element {
			d := Div().ID("box").Size(50).Focusable().Background(base)
			if wantFocusStyle {
				d.FocusStyle(func(s *Style) { s.Background(foc) })
			}
			return d
		})
		sizerView := newView(func(cx *Cx) Element {
			return Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
				if sz.Width == 80 {
					cx.Focus("root/box")
				}
			}).Child(Text(strconv.Itoa(sizerTick)).ID("tick"))
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(Embed(sizerView), Embed(boxView))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 180, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectBg(t, h, "root/box", base)

		// Pass 0 adds FocusStyle to the previously static focusable Div, while sizer triggers
		// passRelayout and focuses root/box inside OnSizeChange before the frame commits.
		// Pass 1 must detect the focus change via st.changed against Pass 0's active styleWatch and commit foc.
		h.do(func() {
			wantFocusStyle = true
			sizerW = 80
			h.w.invalidate(boxView)
			h.w.invalidate(sizerView)
		})
		noErrors(t, h)
		if got := h.Focused(); got != "root/box" {
			t.Fatalf("focused = %q, want root/box", got)
		}
		expectBg(t, h, "root/box", foc)

		// Next full frame keeps the committed FocusStyle and styleWatch intact.
		update(h, sizerView, func() { sizerTick++ })
		noErrors(t, h)
		expectBg(t, h, "root/box", foc)
	})
}
