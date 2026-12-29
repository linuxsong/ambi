package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func BenchmarkExternalDragOver(b *testing.B) {
	app := NewApp()
	root := Div().ID("zone").
		Style(NewStyle().Width(200).Height(200).
			Background(ColorSurface).
			DragOver(NewStyle().Background(ColorAccent).Cursor(CursorGrab).Build()).Build()).
		OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
			return DropCopy
		}).
		OnExternalDrop(DataFormatFiles|DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
			return true
		})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Root:   root,
		Width:  300,
		Height: 300,
	})
	hc.ownsApp = true
	defer hc.Close()
	hc.Frame()

	// Prime steady-state hover over target so flagHasDragOver is already settled.
	ev := platform.ExternalDragEvent{
		Kind:       platform.ExternalDragMove,
		X:          50,
		Y:          50,
		Formats:    platform.ClipboardFiles,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
	}
	if op := hc.win.deliverExternalDrag(ev); op != platform.DragCopy {
		b.Fatalf("prime op = %v, want DragCopy", op)
	}
	hc.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ev.X = float32(50 + (i & 31))
		if op := hc.win.deliverExternalDrag(ev); op != platform.DragCopy {
			b.Fatalf("steady-state op = %v, want DragCopy", op)
		}
	}
}
