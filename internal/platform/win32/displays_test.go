package win32

import (
	"encoding/binary"
	"math"
	"slices"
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

func TestWin32AdvancedColor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		resolve func(uint32) (bool, platform.ColorGamut)
		input   uint32
		hdr     bool
		gamut   platform.ColorGamut
	}{
		{"24H2 SDR", resolveWin32AdvancedColorV2, displayConfigModeSDR, false, platform.ColorGamutSRGB},
		{"24H2 WCG", resolveWin32AdvancedColorV2, 1, false, platform.ColorGamutDisplayP3},
		{"24H2 HDR", resolveWin32AdvancedColorV2, 2, true, platform.ColorGamutRec2020},
		{"unknown mode", resolveWin32AdvancedColorV2, 3, false, platform.ColorGamutSRGB},
		{"disabled", resolveWin32AdvancedColorV1, 1, false, platform.ColorGamutSRGB},
		{"unsupported", resolveWin32AdvancedColorV1, 2, false, platform.ColorGamutSRGB},
		{"HDR", resolveWin32AdvancedColorV1, 3, true, platform.ColorGamutRec2020},
		{"22H2 ACM", resolveWin32AdvancedColorV1, 7, false, platform.ColorGamutDisplayP3},
		{"force disabled", resolveWin32AdvancedColorV1, 0xb, false, platform.ColorGamutSRGB},
	} {
		if hdr, gamut := tc.resolve(tc.input); hdr != tc.hdr || gamut != tc.gamut {
			t.Errorf("%s: got HDR=%v gamut=%v, want %v/%v", tc.name, hdr, gamut, tc.hdr, tc.gamut)
		}
	}
}

func TestWin32SDRWhiteNits(t *testing.T) {
	for raw, want := range map[uint32]float32{0: 0, 1000: 80, 2500: 200, 3000: 240} {
		if got := resolveWin32SDRWhiteNits(raw); got != want {
			t.Errorf("SDR white %d = %g nits, want %g", raw, got, want)
		}
	}
}

func TestWin32HDRHeadroom(t *testing.T) {
	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	for _, tc := range []struct {
		hdr               bool
		space             uint32
		peak, white, want float32
	}{
		{true, 12, 1000, 200, 5},
		{true, 12, 100, 200, 1},
		{false, 12, 1000, 200, 1},
		{true, 1, 1000, 200, 1},
		{true, 12, 0, 200, 1},
		{true, 12, 1000, 0, 1},
		{true, 12, -100, 200, 1},
		{true, 12, 1000, -1, 1},
		{true, 12, nan, 200, 1},
		{true, 12, inf, 200, 1},
		{true, 12, 1000, nan, 1},
		{true, 12, 1000, inf, 1},
	} {
		got := resolveWin32HDRHeadroom(tc.hdr, dxgiOutputColorInfo{tc.space, tc.peak}, tc.white)
		if got != tc.want {
			t.Errorf("headroom for %+v = %g", tc, got)
		}
	}
}

func TestWin32DisplayConfigQueries(t *testing.T) {
	var path displayConfigPath
	path[0], path[11], path[20], path[31] = 1, 2, 3, 4
	for _, tc := range []struct {
		name          string
		source        string
		v2, v1, white int
		requests      []uint32
		hdr           bool
		gamut         platform.ColorGamut
		nits          float32
	}{
		{"missing", "", 0, 0, 0, []uint32{1}, false, platform.ColorGamutSRGB, 0},
		{"unmatched", "B", 0, 0, 0, []uint32{1}, false, platform.ColorGamutSRGB, 0},
		{"SDR", "A", 0, 3, 2500, []uint32{1, 2, 15}, false, platform.ColorGamutSRGB, 0},
		{"WCG", "A", 1, 3, 1000, []uint32{1, 2, 15, 11}, false, platform.ColorGamutDisplayP3, 80},
		{"HDR", "A", 2, 7, 2500, []uint32{1, 2, 15, 11}, true, platform.ColorGamutRec2020, 200},
		{"legacy ACM", "A", -1, 7, 3000, []uint32{1, 2, 15, 9, 11}, false, platform.ColorGamutDisplayP3, 240},
		{"legacy HDR unknown white", "A", -1, 3, -1, []uint32{1, 2, 15, 9, 11}, true, platform.ColorGamutRec2020, 0},
		{"unavailable", "A", -1, -1, 0, []uint32{1, 2, 15, 9}, false, platform.ColorGamutSRGB, 0},
	} {
		meta := map[string]win32DisplayMeta{"A": {}}
		var requests []uint32
		mergeDisplayConfigPath(meta, path, func(buf []byte) bool {
			kind := binary.LittleEndian.Uint32(buf)
			requests = append(requests, kind)
			sizes := map[uint32]int{1: 84, 2: 420, 15: 36, 9: 32, 11: 24}
			if len(buf) != sizes[kind] || binary.LittleEndian.Uint32(buf[4:]) != uint32(len(buf)) {
				t.Fatalf("bad request header %v", buf[:20])
			}
			device := path[20:32]
			if kind == 1 {
				device = path[:12]
			}
			if !slices.Equal(buf[8:20], device) {
				t.Fatalf("request %d: LUID and ID = %v, want %v", kind, buf[8:20], device)
			}
			switch kind {
			case 1:
				return copy(buf[20:], tc.source) > 0
			case 2:
				buf[36] = 'N'
				return true
			case 15:
				binary.LittleEndian.PutUint32(buf[32:], uint32(tc.v2))
				return tc.v2 >= 0
			case 9:
				binary.LittleEndian.PutUint32(buf[20:], uint32(tc.v1))
				return tc.v1 >= 0
			default:
				binary.LittleEndian.PutUint32(buf[20:], uint32(tc.white))
				return tc.white >= 0
			}
		})
		if !slices.Equal(requests, tc.requests) {
			t.Errorf("%s: requests = %v, want %v", tc.name, requests, tc.requests)
		}
		m := meta["A"]
		if m.hdr != tc.hdr || m.colorGamut != tc.gamut || m.sdrWhiteNits != tc.nits {
			t.Errorf("%s: got %+v, want HDR=%v gamut=%v white=%g", tc.name, m, tc.hdr, tc.gamut, tc.nits)
		}
		if tc.source == "A" && m.friendlyName != "N" {
			t.Errorf("%s: friendly name = %q", tc.name, m.friendlyName)
		}
	}
	for _, tc := range []struct {
		name   string
		modes  []uint32
		whites []uint32
		nits   float32
	}{
		{"HDR then SDR", []uint32{2, 0}, []uint32{2500, 0}, 200},
		{"SDR then HDR", []uint32{0, 2}, []uint32{0, 2500}, 200},
		{"same gamut white", []uint32{2, 2, 2, 2}, []uint32{0, 0, 2500, 0}, 200},
	} {
		t.Run("cloned "+tc.name, func(t *testing.T) {
			meta := map[string]win32DisplayMeta{"A": {}}
			for i, mode := range tc.modes {
				mergeDisplayConfigPath(meta, path, func(buf []byte) bool {
					switch binary.LittleEndian.Uint32(buf) {
					case 1:
						return copy(buf[20:], "A") > 0
					case 2:
						return true
					case 15:
						binary.LittleEndian.PutUint32(buf[32:], mode)
						return true
					case 11:
						binary.LittleEndian.PutUint32(buf[20:], tc.whites[i])
						return true
					}
					return false
				})
			}
			got := meta["A"]
			if !got.hdr || got.colorGamut != platform.ColorGamutRec2020 || got.sdrWhiteNits != tc.nits {
				t.Fatalf("cloned targets = %+v, want HDR Rec2020 white=%g", got, tc.nits)
			}
		})
	}
}

func TestWin32MergeDXGIOutputColor(t *testing.T) {
	g2084 := dxgiOutputColorInfo{colorSpace: dxgiColorSpaceRGBFullG2084NoneP2020, maxLuminance: 800}
	for _, tc := range []struct {
		name             string
		prev, next, want dxgiOutputColorInfo
		hasPrev          bool
	}{
		{name: "initial", next: g2084, want: g2084},
		{name: "keep G2084", prev: g2084, hasPrev: true, next: dxgiOutputColorInfo{1, 2000}, want: g2084},
		{name: "prefer G2084", prev: dxgiOutputColorInfo{1, 2000}, hasPrev: true, next: g2084, want: g2084},
		{name: "higher luminance", prev: g2084, hasPrev: true, next: dxgiOutputColorInfo{12, 1000}, want: dxgiOutputColorInfo{12, 1000}},
		{name: "keep higher luminance", prev: g2084, hasPrev: true, next: dxgiOutputColorInfo{12, 400}, want: g2084},
		{name: "replace invalid luminance", prev: dxgiOutputColorInfo{12, float32(math.Inf(1))}, hasPrev: true, next: g2084, want: g2084},
		{name: "reject invalid luminance", prev: g2084, hasPrev: true, next: dxgiOutputColorInfo{12, float32(math.NaN())}, want: g2084},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeDXGIOutputColor(tc.prev, tc.hasPrev, tc.next); got != tc.want {
				t.Fatalf("mergeDXGIOutputColor(%+v, %v, %+v) = %+v, want %+v", tc.prev, tc.hasPrev, tc.next, got, tc.want)
			}
		})
	}
}

func TestWin32LazyHDRProjection(t *testing.T) {
	displays := []win32Display{
		{device: "ACM", hmon: 1},
		{device: "SDR", hmon: 2},
		{device: "HDR", hmon: 3},
		{device: "missing", hmon: 4},
	}
	meta := map[string]win32DisplayMeta{
		"ACM": {colorGamut: platform.ColorGamutDisplayP3, sdrWhiteNits: 80},
	}
	queries := 0
	query := func() map[uintptr]dxgiOutputColorInfo {
		queries++
		return map[uintptr]dxgiOutputColorInfo{1: {12, 800}, 3: {12, 1000}}
	}
	mergeWin32HDRHeadroom(displays, meta, query)
	if queries != 0 {
		t.Fatal("SDR and ACM monitors must not load DXGI")
	}
	meta["HDR"] = win32DisplayMeta{hdr: true, colorGamut: platform.ColorGamutRec2020, sdrWhiteNits: 200}
	meta["missing"] = meta["HDR"]
	mergeWin32HDRHeadroom(displays, meta, query)
	if queries != 1 {
		t.Fatalf("DXGI queries = %d, want 1", queries)
	}
	got := win32LogicalDisplays(displays, meta)
	if len(got) != len(displays) {
		t.Fatalf("display count = %d, want %d", len(got), len(displays))
	}
	for i, d := range got {
		m := meta[d.ID]
		if d.HDR != m.hdr || d.ColorGamut != m.colorGamut || d.SDRWhiteNits != m.sdrWhiteNits {
			t.Errorf("display %s = %+v, expected color from %+v", d.ID, d, m)
		}
		if want := []float32{1, 1, 5, 1}[i]; d.HDRHeadroom != want {
			t.Errorf("display %s headroom = %g, want %g", d.ID, d.HDRHeadroom, want)
		}
	}
}
