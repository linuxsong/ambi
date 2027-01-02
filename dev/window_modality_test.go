package dev_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestDevHeadlessModalBlackBox(t *testing.T) {
	t.Run("with_parent_nil_and_modality_blocking_bounce", func(t *testing.T) {
		// WithParent(nil) must clear parent cleanly without typed-nil panic.
		rootClicks := 0
		root := dev.NewHeadless(
			core.Div().Style(core.NewStyle().Width(200).Height(120).Build()).OnClick(func(*core.Cx) {
				rootClicks++
			}),
			dev.WithParent(nil),
			dev.WithWindowKind(core.WindowKindRegular),
			dev.WithWindowModality(core.WindowModalityNone),
			dev.WithSize(200, 120),
		)
		defer root.Close()
		app := root.App()

		if root.Blocked() || root.Window().Parent() != nil || root.Window().Kind() != core.WindowKindRegular || root.Window().Modal() != core.WindowModalityNone {
			t.Fatalf("root initial state mismatch: blocked=%v parent=%v kind=%v modal=%v",
				root.Blocked(), root.Window().Parent(), root.Window().Kind(), root.Window().Modal())
		}

		modal := dev.NewHeadlessApp(app,
			dev.WithParent(root.Window()),
			dev.WithWindowKind(core.WindowKindDialog),
			dev.WithWindowModality(core.WindowModalityWindow),
			dev.WithSize(160, 100),
			dev.WithRoot(core.Div()),
		)
		defer modal.Close()

		if !root.Blocked() || modal.Blocked() {
			t.Fatalf("blocked mismatch: root=%v modal=%v", root.Blocked(), modal.Blocked())
		}
		if root.Window().Active() {
			t.Fatal("root must deactivate while blocked by modal child")
		}
		if !slices.Equal(root.Window().Children(), []*core.Window{modal.Window()}) {
			t.Fatalf("root.Children() = %v", root.Window().Children())
		}

		// Deactivate modal, then click blocked root: click must not fire root's OnClick
		// and must bounce focus back to modal.
		modal.SetWindowActive(false)
		if modal.Window().Active() {
			t.Fatal("modal failed to deactivate")
		}
		root.SendPointer(core.PointerEvent{
			Phase:     core.PointerDown,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Primary:   true,
			Button:    core.PointerButtonPrimary,
			Position:  core.Point{X: 20, Y: 20},
		})
		if rootClicks != 0 {
			t.Fatalf("blocked root click leaked: count=%d", rootClicks)
		}
		if !modal.Window().Active() {
			t.Fatal("clicking blocked root must reactivate modal blocker")
		}

		// RequestClose on blocked root is intercepted.
		root.RequestClose()
		if root.Window().Closed() {
			t.Fatal("blocked root must refuse RequestClose")
		}

		// Closing modal restores focus to root.
		modal.Close()
		if root.Blocked() || !root.Window().Active() {
			t.Fatalf("closing modal must unblock and reactivate root: blocked=%v active=%v",
				root.Blocked(), root.Window().Active())
		}
	})

	t.Run("three_level_hide_cutoff_and_cascade_request_close", func(t *testing.T) {
		winA := dev.NewHeadless(core.Div())
		defer winA.Close()
		app := winA.App()
		winP := dev.NewHeadlessApp(app, dev.WithParent(winA.Window()), dev.WithRoot(core.Div()))
		defer winP.Close()
		winC := dev.NewHeadlessApp(app, dev.WithParent(winP.Window()), dev.WithRoot(core.Div()))
		defer winC.Close()

		// Hide A cascades to P and C; Activate A restores P and C.
		winA.Window().Hide()
		if winA.Window().Visible() || winP.Window().Visible() || winC.Window().Visible() {
			t.Fatalf("hide cascade failed: A=%v P=%v C=%v", winA.Window().Visible(), winP.Window().Visible(), winC.Window().Visible())
		}
		winA.Window().Activate()
		if !winA.Window().Visible() || !winP.Window().Visible() || !winC.Window().Visible() {
			t.Fatalf("show cascade failed: A=%v P=%v C=%v", winA.Window().Visible(), winP.Window().Visible(), winC.Window().Visible())
		}

		// Explicitly hiding P while A is hidden clears P's parent-hidden mark and cuts off C on A.Activate().
		winA.Window().Hide()
		winP.Window().Hide()
		winA.Window().Activate()
		if !winA.Window().Visible() || winP.Window().Visible() || winC.Window().Visible() {
			t.Fatalf("explicitly hidden intermediate P must cut off restoration: A=%v P=%v C=%v",
				winA.Window().Visible(), winP.Window().Visible(), winC.Window().Visible())
		}

		// RequestClose cascades post-order and closes children then parent.
		winA.RequestClose()
		if !winA.Window().Closed() || !winP.Window().Closed() || !winC.Window().Closed() {
			t.Fatalf("RequestClose cascade failed: A=%v P=%v C=%v",
				winA.Window().Closed(), winP.Window().Closed(), winC.Window().Closed())
		}
	})

	t.Run("owns_app_request_close_destroys_app", func(t *testing.T) {
		h := dev.NewHeadless(core.Div(), dev.WithVerifyIncremental(true))
		app := h.App()
		h.RequestClose()
		if !h.Window().Closed() {
			t.Fatal("RequestClose on ownsApp headless window did not close window")
		}
		if app.Post(func() {}) {
			t.Fatal("owned app should reject Post after RequestClose")
		}
	})
}
