package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestDevScrollSendWheelAndInspect(t *testing.T) {
	t.Parallel()
	ctrl := core.NewScrollController()
	var rows []core.Element
	for range 20 {
		rows = append(rows, core.Div().Style(core.NewStyle().Height(30).Build()))
	}
	root := core.ScrollView(core.ScrollViewSpec{
		Axis:       core.ScrollAxisVertical,
		Controller: ctrl,
		Child:      core.Column(rows...),
	}).ID("sv").Style(core.NewStyle().Width(200).Height(100).Build())

	h := dev.NewHeadless(root, dev.WithSize(300, 200), dev.WithVerifyIncremental(true))
	defer h.Close()

	before := h.Counters()
	h.SendWheel(core.WheelEvent{
		Position: core.Point{X: 50, Y: 50},
		Delta:    core.Point{Y: 60},
	})
	afterSend := h.Counters()
	if afterSend.Renders != before.Renders || afterSend.Paints != before.Paints {
		t.Fatalf("SendWheel ran a frame eagerly: before=%+v after=%+v", before, afterSend)
	}
	h.Settle()

	info, err := dev.Inspect(h, "sv")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if info.Scroll == nil {
		t.Fatal("expected non-nil InspectScroll")
	}
	if info.Scroll.Offset.Y != 60 {
		t.Fatalf("Offset.Y = %v, want 60", info.Scroll.Offset.Y)
	}
	if info.Scroll.Max.Y != 500 {
		t.Fatalf("Max.Y = %v, want 500", info.Scroll.Max.Y)
	}
	if info.Scroll.Viewport.Height != 100 || info.Scroll.ContentSize.Height != 600 {
		t.Fatalf("unexpected Scroll metrics: %+v", *info.Scroll)
	}
	if info.Style.OverflowY != dev.OverflowScroll || info.Style.OverflowX != dev.OverflowHidden {
		t.Fatalf("unexpected Style overflow: X=%v Y=%v", info.Style.OverflowX, info.Style.OverflowY)
	}

	h.Scroll(50, 50, 0, 90)
	info, err = dev.Inspect(h, "sv")
	if err != nil {
		t.Fatalf("Inspect after Scroll failed: %v", err)
	}
	if info.Scroll.Offset.Y != 150 {
		t.Fatalf("Offset.Y after Scroll = %v, want 150", info.Scroll.Offset.Y)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestDevScrollPanicsInNonSettleableContext(t *testing.T) {
	t.Parallel()
	var h *dev.Headless
	panicked := false
	root := core.ScrollView(core.ScrollViewSpec{
		Axis: core.ScrollAxisVertical,
		OnScroll: func(*core.Cx, core.ScrollInfo) {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			h.Scroll(20, 20, 0, 10)
		},
		Child: core.Div().Style(core.NewStyle().Height(400).Build()),
	}).Style(core.NewStyle().Width(200).Height(100).Build())

	h = dev.NewHeadless(root, dev.WithSize(300, 200))
	defer h.Close()

	h.Scroll(20, 20, 0, 50)
	if !panicked {
		t.Fatal("expected h.Scroll inside OnScroll to panic")
	}
}

func TestDevScrollNilReceiverSafe(t *testing.T) {
	t.Parallel()
	var h *dev.Headless
	h.SendWheel(core.WheelEvent{Position: core.Point{X: 1, Y: 1}, Delta: core.Point{Y: 10}})
	h.Scroll(1, 1, 0, 10)
}
