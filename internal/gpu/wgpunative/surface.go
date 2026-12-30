//go:build !wasm && !android && !ios

package wgpunative

import (
	"fmt"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

var surfaceFormats = [...]webgpu.TextureFormat{
	formatR8Unorm:    webgpu.TextureFormatR8Unorm,
	formatRGBA8Unorm: webgpu.TextureFormatRGBA8Unorm,
	formatBGRA8Unorm: webgpu.TextureFormatBGRA8Unorm,
}
var alphaModes = [...]uint32{webgpu.AlphaModeAuto: alphaModeAuto, webgpu.AlphaModeOpaque: alphaModeOpaque}

const maxNativeU32SliceLen = 1 << 16

// nativeU32Slice returns a borrowed slice over count uint32 values at ptr.
// Empty or oversized counts are never converted to a Go pointer so dangling
// sentinel addresses (such as 0x4 for an empty Rust Vec) and bogus counts are
// never dereferenced or observed by the garbage collector.
func nativeU32Slice(ptr, count uintptr) []uint32 {
	if ptr == 0 || count == 0 || count > maxNativeU32SliceLen {
		return nil
	}
	base := *(*unsafe.Pointer)(unsafe.Pointer(&ptr))
	return unsafe.Slice((*uint32)(base), count)
}

func (d *Device) SurfaceCapabilities(surface webgpu.Surface) webgpu.SurfaceCapabilities {
	var caps surfaceCapabilities
	if d.fn.surfaceGetCapabilities(uintptr(surface), d.adapter, &caps) != statusSuccess {
		return webgpu.SurfaceCapabilities{}
	}
	defer d.fn.surfaceCapsFreeMembers(caps)
	formats := nativeU32Slice(caps.formats, caps.formatCount)
	var result webgpu.SurfaceCapabilities
	if len(formats) > 0 {
		result.Formats = make([]webgpu.TextureFormat, len(formats))
		for i, f := range formats {
			if f < uint32(len(surfaceFormats)) {
				result.Formats[i] = surfaceFormats[f]
			}
		}
	}
	for _, mode := range nativeU32Slice(caps.alphaModes, caps.alphaModeCount) {
		switch mode {
		case alphaModeAuto:
			result.AlphaModes = append(result.AlphaModes, webgpu.AlphaModeAuto)
		case alphaModeOpaque:
			result.AlphaModes = append(result.AlphaModes, webgpu.AlphaModeOpaque)
		}
	}
	if len(result.Formats) > 0 {
		result.ColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}
	}
	return result
}

func (d *Device) ConfigureSurface(surface webgpu.Surface, config webgpu.SurfaceConfiguration) {
	if config.ColorSpace != webgpu.SurfaceColorSpaceSRGB {
		if d.faults != nil {
			d.faults.record(webgpu.WrapStage(webgpu.StageSurface, fmt.Errorf("wgpunative: unsupported surface color space %v", config.ColorSpace)), false)
		}
		return
	}
	d.fn.surfaceConfigure(uintptr(surface), &surfaceConfiguration{device: d.device, format: textureFormats[config.Format],
		usage: uint64(config.Usage), width: config.Width, height: config.Height, alphaMode: alphaModes[config.AlphaMode], presentMode: presentModeFifo})
}

func (d *Device) UnconfigureSurface(surface webgpu.Surface) {
	d.fn.surfaceUnconfigure(uintptr(surface))
}

var surfaceStatuses = [...]webgpu.SurfaceStatus{
	surfaceStatusOptimal: webgpu.SurfaceStatusOptimal, surfaceStatusSuboptimal: webgpu.SurfaceStatusSuboptimal,
	surfaceStatusTimeout: webgpu.SurfaceStatusTimeout, surfaceStatusOutdated: webgpu.SurfaceStatusOutdated,
	surfaceStatusLost: webgpu.SurfaceStatusLost, surfaceStatusError: webgpu.SurfaceStatusError,
}

func (d *Device) CurrentTexture(surface webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	// wgpu-native v29.0.1.1 routes DeviceLost in surface_get_current_texture
	// through handle_error_fatal (process abort), so avoid entering native
	// when a device failure/loss has already been observed.
	if d.faults != nil && d.faults.get() != nil && d.DeviceLost() {
		return 0, webgpu.SurfaceStatusError
	}
	var current surfaceTexture
	d.fn.surfaceGetCurrentTex(uintptr(surface), &current)
	status := webgpu.SurfaceStatusError
	if current.status == surfaceStatusOccluded {
		status = webgpu.SurfaceStatusOccluded
	} else if current.status > 0 && current.status < uint32(len(surfaceStatuses)) {
		status = surfaceStatuses[current.status]
	}
	return webgpu.Texture(current.texture), status
}

func (d *Device) Present(surface webgpu.Surface) webgpu.SurfaceStatus {
	if d.fn.surfacePresent(uintptr(surface)) == statusSuccess {
		return webgpu.SurfaceStatusOptimal
	}
	return webgpu.SurfaceStatusError
}

func (d *Device) ReleaseSurface(surface webgpu.Surface) { d.fn.surfaceRelease(uintptr(surface)) }
