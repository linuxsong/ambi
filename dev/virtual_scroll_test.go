package dev_test

import (
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestDevVirtualScrollEndToEnd(t *testing.T) {
	t.Parallel()
	ctrl := core.NewScrollController()
	var lastScroll core.ScrollInfo
	onScrollCalls := 0
	ready := false
	settled := false

	root := core.Column(
		core.VirtualScroll(core.VirtualScrollSpec{
			Axis:        core.ScrollAxisVertical,
			Controller:  ctrl,
			ItemCount:   500,
			ItemExtent:  40,
			DataVersion: 1,
			Overscan:    1,
			ItemKey: func(index int) string {
				return "k" + strconv.Itoa(index)
			},
			BuildItem: func(_ *core.VirtualScrollContext, index int) core.Element {
				return core.Div(core.Text("item-" + strconv.Itoa(index))).ID("row")
			},
			OnScroll: func(_ *core.Cx, info core.ScrollInfo) {
				onScrollCalls++
				lastScroll = info
			},
		}).ID("vs").Style(
			core.NewStyle().Width(200).Height(120).ScrollbarVisibilityY(core.ScrollbarVisibilityVisible).Build(),
		),
		core.Div(core.Text("jump")).ID("jump").
			Style(core.NewStyle().Width(80).Height(30).Build()).
			OnClick(func(cx *core.Cx) {
				ctrl.ScrollToIndex(cx, 250, core.ScrollOptions{
					OnSettled: func(_ *core.Cx, ok bool) {
						settled = true
						ready = ok
					},
				})
			}),
	)

	h := dev.NewHeadless(root, dev.WithSize(320, 240), dev.WithVerifyIncremental(true))
	defer h.Close()

	info, err := dev.Inspect(h, "vs")
	if err != nil {
		t.Fatalf("Inspect(vs) failed: %v", err)
	}
	if info.Scroll == nil {
		t.Fatal("expected non-nil InspectScroll on VirtualScroll")
	}
	if info.Scroll.Viewport.Height != 120 || info.Scroll.ContentSize.Height != 20000 || info.Scroll.Max.Y != 19880 {
		t.Fatalf("unexpected VirtualScroll metrics: %+v", *info.Scroll)
	}
	if info.Style.OverflowY != dev.OverflowScroll || info.Style.OverflowX != dev.OverflowHidden {
		t.Fatalf("unexpected VirtualScroll overflow style: X=%v Y=%v", info.Style.OverflowX, info.Style.OverflowY)
	}
	row0, err := dev.InspectPath(h, "%kk0/row")
	if err != nil || row0.Bounds != (core.Rect{X: 0, Y: 0, Width: 200, Height: 40}) {
		t.Fatalf("InspectPath(%%kk0/row) = (%+v, %v), want (0,0,200,40)", row0.Bounds, err)
	}
	if _, err := dev.InspectPath(h, "%kk50/row"); err == nil {
		t.Fatal("expected off-screen row 50 not to be mounted initially")
	}

	// Wheel scroll mounts further rows and updates OnScroll.
	h.SendWheel(core.WheelEvent{
		Position: core.Point{X: 80, Y: 60},
		Delta:    core.Point{Y: 200},
	})
	h.Settle()
	info, err = dev.Inspect(h, "vs")
	if err != nil || info.Scroll.Offset.Y != 200 {
		t.Fatalf("Offset.Y after wheel = (%v, %v), want 200", info.Scroll.Offset.Y, err)
	}
	if onScrollCalls == 0 || lastScroll.Offset.Y != 200 {
		t.Fatalf("OnScroll not updated: calls=%d last=%+v", onScrollCalls, lastScroll)
	}
	if _, err := dev.InspectPath(h, "%kk5/row"); err != nil {
		t.Fatalf("expected row 5 mounted after scrolling to 200px: %v", err)
	}

	// ScrollToIndex jumps to row 250 and settles ready=true.
	if err := h.Click("jump"); err != nil {
		t.Fatalf("Click(jump) failed: %v", err)
	}
	h.Settle()
	if !settled || !ready {
		t.Fatalf("ScrollToIndex(250) settled=%v ready=%v, want true/true", settled, ready)
	}
	row250, err := dev.InspectPath(h, "%kk250/row")
	if err != nil {
		t.Fatalf("expected row 250 mounted after ScrollToIndex: %v", err)
	}
	info, err = dev.Inspect(h, "vs")
	if err != nil || info.Scroll.Offset.Y != 9920 {
		t.Fatalf("Offset.Y after ScrollToIndex(250) = (%v, %v), want 9920", info.Scroll.Offset.Y, err)
	}
	if row250.Bounds != (core.Rect{X: 0, Y: 80, Width: 200, Height: 40}) {
		t.Fatalf("row 250 bounds = %+v, want {X:0 Y:80 Width:200 Height:40}", row250.Bounds)
	}

	// M1.4c scrollbar track click near bottom advances offset and preserves Oracle parity.
	info, _ = dev.Inspect(h, "vs")
	beforeClickY := info.Scroll.Offset.Y
	h.ClickAt(core.Point{X: 195, Y: 110})
	info, err = dev.Inspect(h, "vs")
	if err != nil {
		t.Fatalf("Inspect after scrollbar track click failed: %v", err)
	}
	if info.Scroll.Offset.Y <= beforeClickY {
		t.Fatalf("scrollbar track click did not advance offset: before=%v after=%v", beforeClickY, info.Scroll.Offset.Y)
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}
