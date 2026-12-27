package dev_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestOverlayModalBlackBoxWorkflows(t *testing.T) {
	t.Parallel()

	t.Run("modal_active_centering_scrim_blocking_q3a_and_nested_tab_restore", func(t *testing.T) {
		t.Parallel()
		modalOpen := core.NewState(false)
		popoverOpen := core.NewState(false)
		bgClicks := 0
		modalDismiss := 0
		popoverDismiss := 0

		openBtnRef := core.NewRef()
		modalBtn1Ref := core.NewRef()
		modalBtn2Ref := core.NewRef()
		popBtnRef := core.NewRef()

		root := core.Func(func(cx *core.Cx) core.Element {
			mOpen := modalOpen.Get(cx)
			pOpen := popoverOpen.Get(cx)
			var modalEl core.Element
			if mOpen {
				var popEl core.Element
				if pOpen {
					popEl = core.Overlay(core.OverlaySpec{
						AnchorRef:             modalBtn2Ref,
						TriggerRef:            modalBtn2Ref,
						Placement:             core.OverlayBelow,
						Gap:                   4,
						DismissOnOutsideClick: true,
						DismissOnEscape:       true,
						FocusOnOpen:           true,
						RestoreFocus:          true,
						OnDismiss: func(*core.Cx) {
							popoverDismiss++
							popoverOpen.Set(false)
						},
						Content: func(*core.Cx) core.Element {
							return core.Div().Ref(popBtnRef).Focusable(true).ID("modal-pop-item").
								Style(core.NewStyle().Width(80).Height(28).Build())
						},
					})
				}
				modalEl = core.Overlay(core.OverlaySpec{
					Modal:                 true,
					Scrim:                 true,
					DismissOnOutsideClick: true,
					DismissOnEscape:       true,
					FocusOnOpen:           true,
					RestoreFocus:          true,
					TriggerRef:            openBtnRef,
					OnDismiss: func(*core.Cx) {
						modalDismiss++
						modalOpen.Set(false)
					},
					Content: func(*core.Cx) core.Element {
						return core.Column(
							core.Div().Ref(modalBtn1Ref).Focusable(true).ID("modal-btn-1").
								Style(core.NewStyle().Width(120).Height(30).Build()),
							core.Div().Ref(modalBtn2Ref).Focusable(true).ID("modal-btn-2").
								Style(core.NewStyle().Width(120).Height(30).Build()).
								OnClick(func(*core.Cx) { popoverOpen.Set(true) }),
							popEl,
						).ID("modal-panel").Style(core.NewStyle().Width(160).Height(80).Build())
					},
				})
			}
			return core.Div().Style(core.NewStyle().Width(400).Height(300).Build()).Children(
				core.Div().Ref(openBtnRef).Focusable(true).ID("bg-open").
					Style(core.NewStyle().Absolute().Left(10).Top(10).Width(80).Height(28).Build()).
					OnClick(func(*core.Cx) {
						bgClicks++
						modalOpen.Set(true)
					}),
				modalEl,
			)
		})

		h := dev.NewHeadless(root, dev.WithSize(400, 300), dev.WithVerifyIncremental(true))
		defer h.Close()

		var nilHeadless *dev.Headless
		if nilHeadless.ModalActive() {
			t.Fatal("nil Headless.ModalActive() must be false")
		}
		if h.ModalActive() {
			t.Fatal("ModalActive() must be false before opening modal")
		}

		// Open modal via keyboard so FocusVisible is true.
		h.Focus(openBtnRef.NodeID())
		h.Settle()
		h.Press(core.KeyEnter)
		if !h.ModalActive() {
			t.Fatal("ModalActive() must be true after opening modal")
		}
		if h.FocusedNode() != modalBtn1Ref.NodeID() {
			t.Fatalf("FocusedNode = %d, want modal-btn-1 (%d)", h.FocusedNode(), modalBtn1Ref.NodeID())
		}

		// Verify viewport centering (2c-Q1=A): 400x300 with 160x80 panel -> (120, 110).
		panel, err := dev.Inspect(h, "modal-panel")
		if err != nil {
			t.Fatalf("Inspect(modal-panel): %v", err)
		}
		if panel.Bounds.X != 120 || panel.Bounds.Y != 110 {
			t.Fatalf("centered modal bounds = %+v, want X=120 Y=110", panel.Bounds)
		}

		// Background button is blocked from hit-test and click.
		if id, ok := h.HitTest(core.Point{X: 30, Y: 20}); ok || id != 0 {
			t.Fatalf("background HitTest while modal active = (%d, %v), want (0, false)", id, ok)
		}

		// Open attached popover inside modal -> Tab order is strictly trapped inside modal + popover.
		if err := h.Click("modal-btn-2"); err != nil {
			t.Fatalf("Click(modal-btn-2): %v", err)
		}
		wantOrder := []core.NodeID{modalBtn1Ref.NodeID(), modalBtn2Ref.NodeID(), popBtnRef.NodeID()}
		if got := h.FocusOrder(); !slices.Equal(got, wantOrder) {
			t.Fatalf("modal FocusOrder = %v, want %v", got, wantOrder)
		}

		// 2c-Q3=A: first scrim click dismisses attached popover only, NOT the modal, and never hits bg button.
		h.ClickAt(core.Point{X: 30, Y: 20})
		if popoverOpen.Peek() || popoverDismiss != 1 {
			t.Fatalf("popover should close on 1st scrim click: open=%v dismiss=%d", popoverOpen.Peek(), popoverDismiss)
		}
		if !modalOpen.Peek() || modalDismiss != 0 || !h.ModalActive() {
			t.Fatalf("modal must stay open after attached popover absorbs 1st scrim click: open=%v dismiss=%d", modalOpen.Peek(), modalDismiss)
		}
		if bgClicks != 1 {
			t.Fatalf("background button clicked through scrim: bgClicks=%d want 1", bgClicks)
		}

		// Second scrim click dismisses the modal and restores focus to openBtnRef.
		h.ClickAt(core.Point{X: 30, Y: 20})
		if modalOpen.Peek() || modalDismiss != 1 || h.ModalActive() {
			t.Fatalf("modal should close on 2nd scrim click: open=%v dismiss=%d active=%v", modalOpen.Peek(), modalDismiss, h.ModalActive())
		}
		if h.FocusedNode() != openBtnRef.NodeID() {
			t.Fatalf("FocusedNode after modal close = %d, want bg-open (%d)", h.FocusedNode(), openBtnRef.NodeID())
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
		h.Close()
		if h.ModalActive() {
			t.Fatal("closed Headless.ModalActive() must be false")
		}
	})

	t.Run("topology_a_disabled_ancestor_fullscreen_attached_escape_and_reopen", func(t *testing.T) {
		t.Parallel()
		showModal := core.NewState(true)
		contentNil := core.NewState(false)
		shouldPanic := core.NewState(true)
		bgRef := core.NewRef()
		fbAnchorRef := core.NewRef()

		root := core.Func(func(cx *core.Cx) core.Element {
			open := showModal.Get(cx)
			empty := contentNil.Get(cx)
			crash := shouldPanic.Get(cx)

			var modalEl core.Element
			if open {
				var contentFn func(*core.Cx) core.Element
				if !empty {
					contentFn = func(cx2 *core.Cx) core.Element {
						return core.Div().Disabled(true).Style(core.NewStyle().Width(140).Height(60).Build()).Child(
							core.ErrorBoundary(
								func(*core.Cx) core.Element {
									if crash {
										panic("topology-a-boom")
									}
									return core.Div().Focusable(true).ID("healthy-a").Style(core.NewStyle().Width(100).Height(30).Build())
								},
								func(error, func()) core.Element {
									return core.Div().Ref(fbAnchorRef).Style(core.NewStyle().Width(120).Height(40).Build()).Children(
										core.Text("Error inside disabled ancestor"),
										// Full-viewport attached child overlay attempting to occlude and consume outside clicks.
										core.Overlay(core.OverlaySpec{
											Position:              &core.Point{X: 0, Y: 0},
											DismissOnOutsideClick: true,
											ConsumeOutsideClick:   true,
											OnDismiss:             func(*core.Cx) {},
											Content: func(*core.Cx) core.Element {
												return core.Div().ID("fullscreen-attached").Style(core.NewStyle().Width(320).Height(240).Build())
											},
										}),
									)
								},
							),
						)
					}
				}
				modalEl = core.Overlay(core.OverlaySpec{
					Modal:        true,
					Scrim:        true,
					FocusOnOpen:  true,
					RestoreFocus: true,
					TriggerRef:   bgRef,
					Content:      contentFn,
				})
			}

			return core.Div().Style(core.NewStyle().Width(320).Height(240).Build()).Children(
				core.Div().Ref(bgRef).Focusable(true).ID("bg-btn").Style(core.NewStyle().Width(80).Height(24).Build()),
				modalEl,
			)
		})

		h := dev.NewHeadless(root, dev.WithSize(320, 240), dev.WithVerifyIncremental(true))
		defer h.Close()

		if !h.ModalActive() {
			t.Fatal("fault modal must remain active before escape")
		}
		// Focus order must contain the shell-managed closeBtn (even though ancestor is Disabled and fullscreen attached layer covers viewport).
		stops := h.FocusOrder()
		if len(stops) != 1 {
			t.Fatalf("expected shell-managed closeBtn as sole focus stop, got %v", stops)
		}
		// HitTest at closeBtn center must hit closeBtn, NOT the fullscreen attached overlay.
		closeID := stops[0]
		h.Focus(closeID)
		h.Settle()
		// Activate via keyboard Enter -> escapes fault modal even with OnDismiss==nil.
		h.Press(core.KeyEnter)
		if h.ModalActive() {
			t.Fatal("fault modal must force-dismiss after activating shell closeBtn")
		}
		// Clear Content -> nil resets forced lock, then restore healthy content -> reopens cleanly.
		contentNil.Set(true)
		h.Settle()
		shouldPanic.Set(false)
		contentNil.Set(false)
		h.Settle()
		if !h.ModalActive() {
			t.Fatal("modal must reopen cleanly after Content->nil reset")
		}
		if _, err := dev.Inspect(h, "healthy-a"); err != nil {
			t.Fatalf("Inspect(healthy-a): %v", err)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
	})

	t.Run("topology_b_nil_fallback_root_sibling_suppression_and_reset_key_revive", func(t *testing.T) {
		t.Parallel()
		resetKey := core.NewState(1)
		crash := core.NewState(true)
		showFallbackBody := core.NewState(true)
		fbRef := core.NewRef()
		sibPos := core.Point{X: 10, Y: 10}

		root := core.Func(func(cx *core.Cx) core.Element {
			rk := resetKey.Get(cx)
			doCrash := crash.Get(cx)
			withBody := showFallbackBody.Get(cx)
			return core.Column(
				core.ErrorBoundary(
					func(*core.Cx) core.Element {
						return core.Overlay(core.OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(*core.Cx) core.Element {
								if doCrash {
									panic("topology-b-boom")
								}
								return core.Div().Focusable(true).ID("healthy-b").Style(core.NewStyle().Width(100).Height(40).Build())
							},
						})
					},
					func(error, func()) core.Element {
						if !withBody {
							return nil
						}
						return core.Div().Ref(fbRef).Style(core.NewStyle().Width(120).Height(40).Build())
					},
				).ResetKey(rk),
				// Root-level sibling modal pointing TriggerRef into fallback content must be suppressed, never stealing modal control.
				core.Overlay(core.OverlaySpec{
					TriggerRef: fbRef,
					Modal:      true,
					Scrim:      true,
					Position:   &sibPos,
					Content: func(*core.Cx) core.Element {
						if !withBody {
							return nil
						}
						return core.Div().ID("sib-trigger-modal").Style(core.NewStyle().Width(40).Height(20).Build())
					},
				}),
			)
		})

		h := dev.NewHeadless(root, dev.WithSize(320, 240), dev.WithVerifyIncremental(true))
		defer h.Close()

		if !h.ModalActive() {
			t.Fatal("topology B synthetic fault modal must stay active")
		}
		// One Escape dismisses the fault modal (root sibling modal was suppressed as attached child, never hijacking activeModal).
		showFallbackBody.Set(false)
		h.Settle()
		if !h.ModalActive() {
			t.Fatal("nil-fallback topology B synthetic fault modal must stay active with centered closeBtn")
		}
		if len(h.FocusOrder()) != 1 {
			t.Fatalf("nil-fallback synthetic fault modal FocusOrder len = %d, want 1", len(h.FocusOrder()))
		}
		h.Press(core.KeyEscape)
		if h.ModalActive() {
			t.Fatal("topology B fault modal must close on Escape")
		}
		// Changing ResetKey revives healthy modal.
		crash.Set(false)
		resetKey.Set(2)
		h.Settle()
		if !h.ModalActive() {
			t.Fatal("modal must revive after ResetKey change")
		}
		if _, err := dev.Inspect(h, "healthy-b"); err != nil {
			t.Fatalf("Inspect(healthy-b): %v", err)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
	})

	t.Run("max_active_overlays_64_and_65_slow_path", func(t *testing.T) {
		t.Parallel()
		count := core.NewState(64)
		root := core.Func(func(cx *core.Cx) core.Element {
			n := count.Get(cx)
			children := make([]core.Element, 0, n)
			for i := range n {
				pt := core.Point{X: float32(i % 10), Y: float32(i / 10)}
				children = append(children, core.Overlay(core.OverlaySpec{
					Modal:    i == n-1,
					Position: &pt,
					Content: func(*core.Cx) core.Element {
						return core.Div().Style(core.NewStyle().Width(10).Height(10).Build())
					},
				}))
			}
			return core.Column(children...)
		})

		h := dev.NewHeadless(root, dev.WithSize(200, 200), dev.WithVerifyIncremental(true))
		defer h.Close()

		if !h.ModalActive() {
			t.Fatal("64th layer modal must activate within maxActiveOverlays cap")
		}
		if len(h.Errors()) != 0 {
			t.Fatalf("expected 0 errors at 64 overlays, got %v", h.Errors())
		}
		// Exceeding cap (65th overlay) rejects fail-closed with diagnostic error, Oracle stays clean.
		count.Set(65)
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected max-layers diagnostic error at 65 overlays")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental at 65 overlays failed: %v", err)
		}
	})
}
