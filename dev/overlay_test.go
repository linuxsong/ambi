package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestOverlayBlackBoxGeometryCutoffAndReject(t *testing.T) {
	t.Parallel()

	t.Run("anchor_ref_hit_test_and_spatial_cutoff", func(t *testing.T) {
		t.Parallel()
		btnRef := core.NewRef()
		bgClicks := 0
		panelClicks := 0
		h := dev.NewHeadless(
			core.Div().Style(core.NewStyle().Width(200).Height(200).Build()).OnClick(func(*core.Cx) {
				bgClicks++
			}).Children(
				core.Div().Ref(btnRef).Style(core.NewStyle().Width(80).Height(24).Build()).ID("trigger"),
				core.Overlay(core.OverlaySpec{
					AnchorRef: btnRef,
					Placement: core.OverlayBelow,
					Gap:       4,
					Content: func(*core.Cx) core.Element {
						return core.Div().Style(core.NewStyle().Width(100).Height(40).Build()).
							Focusable(true).
							OnClick(func(*core.Cx) { panelClicks++ }).
							ID("menu-panel")
					},
				}),
			),
			dev.WithSize(400, 300),
		)
		defer h.Close()

		panel, err := dev.Inspect(h, "menu-panel")
		if err != nil {
			t.Fatalf("Inspect(menu-panel): %v", err)
		}
		if panel.Bounds.X != 0 || panel.Bounds.Y != 28 {
			t.Fatalf("panel bounds = %+v, want (0,28)", panel.Bounds)
		}
		hitID, ok := h.HitTest(core.Point{X: 20, Y: 40})
		if !ok || hitID != panel.NodeID {
			t.Fatalf("HitTest = (%d,%v), want (%d,true)", hitID, ok, panel.NodeID)
		}
		h.ClickAt(core.Point{X: 20, Y: 40})
		if panelClicks != 1 || bgClicks != 0 {
			t.Fatalf("panelClicks=%d bgClicks=%d, want 1 and 0", panelClicks, bgClicks)
		}
		if got := h.FocusOrder(); len(got) != 1 || got[0] != panel.NodeID {
			t.Fatalf("FocusOrder = %v, want [%d]", got, panel.NodeID)
		}
	})

	t.Run("deferred_fields_rejected_fail_closed", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Overlay(core.OverlaySpec{
				Modal: true,
				Content: func(*core.Cx) core.Element {
					return core.Div().Style(core.NewStyle().Width(40).Height(20).Build()).ID("must-not-exist")
				},
			}),
			dev.WithSize(200, 120),
		)
		defer h.Close()
		if _, err := dev.Inspect(h, "must-not-exist"); err == nil {
			t.Fatal("rejected overlay must not expose content node")
		}
		if len(h.Errors()) == 0 {
			t.Fatal("expected diagnostic error for rejected modal overlay")
		}
	})
}
