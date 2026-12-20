package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32LogicalDisplayProjection(t *testing.T) {
	// Uniform 150% DPI keeps global desktop bounds and work areas in logical pixels.
	uniform := []win32Display{
		{
			device:  `\\.\DISPLAY1`,
			primary: true,
			bounds:  rect{left: 0, top: 0, right: 2880, bottom: 1620},
			work:    rect{left: 0, top: 0, right: 2880, bottom: 1560},
			dpi:     144,
		},
		{
			device: `\\.\DISPLAY2`,
			bounds: rect{left: 2880, top: 0, right: 4800, bottom: 1620},
			work:   rect{left: 2880, top: 0, right: 4800, bottom: 1560},
			dpi:    144,
		},
	}
	meta := map[string]win32DisplayMeta{
		`\\.\DISPLAY1`: {friendlyName: "Studio Display", refreshRateHz: 120, hdr: true},
		`\\.\DISPLAY2`: {refreshRateHz: 60},
	}
	gotUniform := win32LogicalDisplays(uniform, meta)
	if len(gotUniform) != 2 {
		t.Fatalf("len(uniform) = %d, want 2", len(gotUniform))
	}
	if !gotUniform[0].HasBounds || !gotUniform[0].HasWorkArea || gotUniform[0].Name != "Studio Display" ||
		gotUniform[0].Bounds != (platform.Rect{W: 1920, H: 1080}) ||
		gotUniform[0].WorkArea != (platform.Rect{W: 1920, H: 1040}) ||
		gotUniform[0].RefreshRateHz != 120 || !gotUniform[0].HDR {
		t.Fatalf("uniform[0] = %+v", gotUniform[0])
	}
	if !gotUniform[1].HasBounds || gotUniform[1].Name != `\\.\DISPLAY2` ||
		gotUniform[1].Bounds != (platform.Rect{X: 1920, Y: 0, W: 1280, H: 1080}) ||
		gotUniform[1].HDR {
		t.Fatalf("uniform[1] = %+v", gotUniform[1])
	}

	// Mixed DPI drops global origins/work areas to avoid fabricating overlapping rectangles.
	mixed := []win32Display{
		{
			device:  `\\.\DISPLAY1`,
			primary: true,
			bounds:  rect{left: 0, top: 0, right: 3840, bottom: 2160},
			work:    rect{left: 0, top: 0, right: 3840, bottom: 2080},
			dpi:     192, // 2.0x -> 1920x1080 logical
		},
		{
			device: `\\.\DISPLAY2`,
			bounds: rect{left: 3840, top: 0, right: 5760, bottom: 1080},
			work:   rect{left: 3840, top: 0, right: 5760, bottom: 1040},
			dpi:    96, // 1.0x -> 1920x1080 logical
		},
	}
	gotMixed := win32LogicalDisplays(mixed, meta)
	if len(gotMixed) != 2 {
		t.Fatalf("len(mixed) = %d, want 2", len(gotMixed))
	}
	for i, d := range gotMixed {
		if d.HasBounds || d.HasWorkArea {
			t.Fatalf("mixed[%d] must omit global coordinates: %+v", i, d)
		}
		if d.Bounds != (platform.Rect{W: 1920, H: 1080}) || d.WorkArea != d.Bounds {
			t.Fatalf("mixed[%d] bounds/work = %+v / %+v, want {0,0,1920,1080}", i, d.Bounds, d.WorkArea)
		}
	}

	// Physical clamping projection must stay untouched in physical pixels.
	phys := win32DisplayInfoList(mixed)
	if !phys[1].HasBounds || phys[1].Bounds != (platform.Rect{X: 3840, Y: 0, W: 1920, H: 1080}) || phys[1].WorkArea.H != 1040 {
		t.Fatalf("physical clamping projection altered: %+v", phys[1])
	}

	// Duplicate/empty device names are filtered cleanly.
	dedup := win32LogicalDisplays([]win32Display{
		{device: "", bounds: rect{right: 800, bottom: 600}, dpi: 96},
		{device: `\\.\DISPLAY1`, primary: true, bounds: rect{right: 1920, bottom: 1080}, work: rect{right: 1920, bottom: 1080}, dpi: 96},
		{device: `\\.\DISPLAY1`, primary: true, bounds: rect{right: 1024, bottom: 768}, work: rect{right: 1024, bottom: 768}, dpi: 96},
	}, nil)
	if len(dedup) != 1 || dedup[0].ID != `\\.\DISPLAY1` || dedup[0].Bounds.W != 1920 {
		t.Fatalf("dedup = %+v", dedup)
	}

	// Hidden/minimized retention keeps valid IDs and clears unplugged ones.
	if id := win32KeepOrClearHiddenDisplay(`\\.\DISPLAY2`, mixed); id != `\\.\DISPLAY2` {
		t.Fatalf("retained hidden ID = %q, want DISPLAY2", id)
	}
	if id := win32KeepOrClearHiddenDisplay(`\\.\DISPLAY9`, mixed); id != "" {
		t.Fatalf("unplugged hidden ID = %q, want empty", id)
	}
}
