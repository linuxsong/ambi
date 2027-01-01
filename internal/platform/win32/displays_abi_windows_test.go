//go:build windows && (amd64 || arm64)

package win32

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

// Check the exact buffers and vtable indices consumed by Win32 display
// enumeration against the same MSVC snapshot as the D3D11 backend.
func TestWin32DisplayABIOracle(t *testing.T) {
	raw, err := os.ReadFile("../../gpu/d3d11native/testdata/abi_oracle_snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Status           string `json:"oracle_status"`
		IIDs             map[string]string
		Slots, Constants map[string]uintptr
		Structs          map[string]struct {
			Size    uintptr
			Offsets map[string]uintptr
		}
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Status != "msvc_verified" {
		t.Fatalf("oracle_status = %q, want msvc_verified", snap.Status)
	}
	for name, guid := range map[string]string{"IDXGIFactory1": iidDXGIFactory1.String(), "IDXGIOutput6": iidDXGIOutput6.String()} {
		if !strings.EqualFold(strings.Trim(guid, "{}"), snap.IIDs[name]) {
			t.Errorf("%s IID = %s, oracle = %s", name, guid, snap.IIDs[name])
		}
	}
	check := func(actual, oracle map[string]uintptr) {
		t.Helper()
		for name, got := range actual {
			if want, ok := oracle[name]; !ok || got != want {
				t.Errorf("%s = %d, oracle = %d (present=%t)", name, got, want, ok)
			}
		}
	}
	check(map[string]uintptr{
		"IDXGIFactory1.EnumAdapters1": dxgiFactory1EnumAdapters1,
		"IDXGIAdapter1.EnumOutputs":   dxgiAdapter1EnumOutputs,
		"IDXGIOutput6.GetDesc1":       dxgiOutput6GetDesc1,
	}, snap.Slots)
	check(map[string]uintptr{
		"DISPLAYCONFIG_DEVICE_INFO_GET_ADVANCED_COLOR_INFO_2": displayConfigDeviceInfoGetAdvancedColor2,
		"DISPLAYCONFIG_DEVICE_INFO_GET_SDR_WHITE_LEVEL":       displayConfigDeviceInfoGetSDRWhiteLevel,
		"DISPLAYCONFIG_ADVANCED_COLOR_MODE_SDR":               displayConfigModeSDR,
		"DISPLAYCONFIG_ADVANCED_COLOR_MODE_WCG":               displayConfigModeWCG,
		"DISPLAYCONFIG_ADVANCED_COLOR_MODE_HDR":               displayConfigModeHDR,
		"DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020":          dxgiColorSpaceRGBFullG2084NoneP2020,
	}, snap.Constants)
	var desc dxgiOutputDesc1
	for name, size := range map[string]uintptr{
		"DXGI_OUTPUT_DESC1":                       unsafe.Sizeof(desc),
		"DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2": displayConfigAdvancedColor2Size,
		"DISPLAYCONFIG_SDR_WHITE_LEVEL":           displayConfigSDRWhiteLevelSize,
	} {
		if size != snap.Structs[name].Size {
			t.Errorf("sizeof(%s) = %d, oracle = %d", name, size, snap.Structs[name].Size)
		}
	}
	check(map[string]uintptr{
		"Monitor":               unsafe.Offsetof(desc.monitor),
		"BitsPerColor":          unsafe.Offsetof(desc.bitsPerColor),
		"ColorSpace":            unsafe.Offsetof(desc.colorSpace),
		"MinLuminance":          unsafe.Offsetof(desc.minLuminance),
		"MaxLuminance":          unsafe.Offsetof(desc.maxLuminance),
		"MaxFullFrameLuminance": unsafe.Offsetof(desc.maxFullFrameLuminance),
	}, snap.Structs["DXGI_OUTPUT_DESC1"].Offsets)
	check(map[string]uintptr{
		"value":               displayConfigValueOffset,
		"colorEncoding":       24,
		"bitsPerColorChannel": 28,
		"activeColorMode":     displayConfigActiveColorModeOffset,
	}, snap.Structs["DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2"].Offsets)
	check(map[string]uintptr{"SDRWhiteLevel": displayConfigValueOffset}, snap.Structs["DISPLAYCONFIG_SDR_WHITE_LEVEL"].Offsets)
}

func TestWin32RealDisplaysSmoke(t *testing.T) {
	raw := queryWin32Displays()
	meta := queryWin32DisplayMeta(raw)
	displays := win32LogicalDisplays(raw, meta)
	if len(displays) < 1 {
		t.Fatal("win32LogicalDisplays returned no real displays")
	}
	for _, display := range displays {
		if display.ID == "" {
			t.Fatal("real display has an empty ID")
		}
		if !(display.Scale > 0) {
			t.Errorf("display %s Scale = %g, want > 0", display.ID, display.Scale)
		}
		if !(display.HDRHeadroom >= 1) {
			t.Errorf("display %s HDRHeadroom = %g, want >= 1", display.ID, display.HDRHeadroom)
		}
		if !(display.SDRWhiteNits >= 0) {
			t.Errorf("display %s SDRWhiteNits = %g, want >= 0", display.ID, display.SDRWhiteNits)
		}
		if display.ColorGamut > platform.ColorGamutRec2020 {
			t.Errorf("display %s ColorGamut = %d, want <= Rec2020", display.ID, display.ColorGamut)
		}
	}
}
