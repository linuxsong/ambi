package win32

import (
	"encoding/binary"
	"unicode/utf16"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	displayConfigDeviceInfoGetSourceName     = 1
	displayConfigDeviceInfoGetTargetName     = 2
	displayConfigDeviceInfoGetAdvancedColor  = 9
	displayConfigDeviceInfoGetSDRWhiteLevel  = 11
	displayConfigDeviceInfoGetAdvancedColor2 = 15

	displayConfigAdvancedColorSize     = 32
	displayConfigAdvancedColor2Size    = 36
	displayConfigSDRWhiteLevelSize     = 24
	displayConfigValueOffset           = 20 // Immediately after DISPLAYCONFIG_DEVICE_INFO_HEADER.
	displayConfigActiveColorModeOffset = 32

	displayConfigModeSDR                = 0
	displayConfigModeWCG                = 1
	displayConfigModeHDR                = 2
	dxgiColorSpaceRGBFullG2084NoneP2020 = 12
)

type displayConfigPath [72]byte

// Each CCD request identifies a source or target by its LUID and device ID,
// which are contiguous in both DISPLAYCONFIG_PATH_INFO and the request header.
type displayConfigQuery func([]byte) bool

func (query displayConfigQuery) get(buf []byte, infoType uint32, device []byte) bool {
	binary.LittleEndian.PutUint32(buf[:4], infoType)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(buf)))
	copy(buf[8:20], device)
	return query(buf)
}

func mergeDisplayConfigPath(meta map[string]win32DisplayMeta, path displayConfigPath, query displayConfigQuery) {
	var source [84]byte // DISPLAYCONFIG_SOURCE_DEVICE_NAME
	if !query.get(source[:], displayConfigDeviceInfoGetSourceName, path[:12]) {
		return
	}
	gdi := utf16SliceToString(source[20:])
	entry, ok := meta[gdi]
	if !ok {
		return
	}
	target := path[20:32]
	var name [420]byte // DISPLAYCONFIG_TARGET_DEVICE_NAME
	if entry.friendlyName == "" && query.get(name[:], displayConfigDeviceInfoGetTargetName, target) {
		entry.friendlyName = utf16SliceToString(name[36:164])
	}
	hdr, gamut := query.advancedColor(target)
	var nits float32
	var white [displayConfigSDRWhiteLevelSize]byte
	if gamut != platform.ColorGamutSRGB && query.get(white[:], displayConfigDeviceInfoGetSDRWhiteLevel, target) {
		nits = resolveWin32SDRWhiteNits(binary.LittleEndian.Uint32(white[displayConfigValueOffset:]))
	}
	// Multiple cloned targets can share one GDI source. Keep the widest active mode.
	if gamut > entry.colorGamut || (gamut == entry.colorGamut && entry.sdrWhiteNits == 0 && nits > 0) {
		entry.hdr, entry.colorGamut, entry.sdrWhiteNits = hdr, gamut, nits
	}
	meta[gdi] = entry
}

func (query displayConfigQuery) advancedColor(target []byte) (bool, platform.ColorGamut) {
	var v2 [displayConfigAdvancedColor2Size]byte
	if query.get(v2[:], displayConfigDeviceInfoGetAdvancedColor2, target) {
		return resolveWin32AdvancedColorV2(binary.LittleEndian.Uint32(v2[displayConfigActiveColorModeOffset:]))
	}
	var v1 [displayConfigAdvancedColorSize]byte
	if query.get(v1[:], displayConfigDeviceInfoGetAdvancedColor, target) {
		return resolveWin32AdvancedColorV1(binary.LittleEndian.Uint32(v1[displayConfigValueOffset:]))
	}
	return false, platform.ColorGamutSRGB
}

// On Windows 11 24H2 and later, activeColorMode describes actual output.
// The capability and user preference bits can differ from this mode.
func resolveWin32AdvancedColorV2(mode uint32) (bool, platform.ColorGamut) {
	switch mode {
	case displayConfigModeHDR:
		return true, platform.ColorGamutRec2020
	case displayConfigModeWCG:
		return false, platform.ColorGamutDisplayP3
	default:
		return false, platform.ColorGamutSRGB
	}
}

func resolveWin32AdvancedColorV1(flags uint32) (bool, platform.ColorGamut) {
	const (
		supported = 1 << iota
		enabled
		wideColorEnforced
		forceDisabled
	)
	if flags&(supported|enabled) != supported|enabled || flags&forceDisabled != 0 {
		return false, platform.ColorGamutSRGB
	}
	if flags&wideColorEnforced != 0 {
		// Windows 11 22H2/23H2 ACM manages wide-gamut SDR content.
		return false, platform.ColorGamutDisplayP3
	}
	return true, platform.ColorGamutRec2020
}

func resolveWin32SDRWhiteNits(raw uint32) float32 {
	return float32(raw) * 80 / 1000
}

type dxgiOutputColorInfo struct {
	colorSpace   uint32
	maxLuminance float32
}

func mergeDXGIOutputColor(prev dxgiOutputColorInfo, hasPrev bool, next dxgiOutputColorInfo) dxgiOutputColorInfo {
	if !hasPrev {
		return next
	}
	prevG2084 := prev.colorSpace == dxgiColorSpaceRGBFullG2084NoneP2020
	nextG2084 := next.colorSpace == dxgiColorSpaceRGBFullG2084NoneP2020
	if prevG2084 != nextG2084 {
		if nextG2084 {
			return next
		}
		return prev
	}
	if isFinitePos32(next.maxLuminance) && (!isFinitePos32(prev.maxLuminance) || next.maxLuminance > prev.maxLuminance) {
		return next
	}
	return prev
}

func resolveWin32HDRHeadroom(ccdHDR bool, output dxgiOutputColorInfo, sdrWhiteNits float32) float32 {
	if !ccdHDR || output.colorSpace != dxgiColorSpaceRGBFullG2084NoneP2020 {
		return 1
	}
	if !isFinitePos32(output.maxLuminance) || !isFinitePos32(sdrWhiteNits) {
		return 1
	}
	return max(1, output.maxLuminance/sdrWhiteNits)
}

func mergeWin32HDRHeadroom(displays []win32Display, meta map[string]win32DisplayMeta, query func() map[uintptr]dxgiOutputColorInfo) {
	var outputs map[uintptr]dxgiOutputColorInfo
	queried := false
	for _, d := range displays {
		entry := meta[d.device]
		if !entry.hdr {
			continue
		}
		if !queried {
			outputs = query()
			queried = true
		}
		entry.hdrHeadroom = resolveWin32HDRHeadroom(entry.hdr, outputs[d.hmon], entry.sdrWhiteNits)
		meta[d.device] = entry
	}
}

func utf16SliceToString(raw []byte) string {
	u := make([]uint16, 0, len(raw)/2)
	for i := range len(raw) / 2 {
		v := binary.LittleEndian.Uint16(raw[i*2:])
		if v == 0 {
			break
		}
		u = append(u, v)
	}
	return string(utf16.Decode(u))
}
