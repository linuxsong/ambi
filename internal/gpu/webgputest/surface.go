package webgputest

import (
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

func (d *Device) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	id := d.create("CreateSurface", "Surface", target)
	if id == 0 {
		return 0, d.fault
	}
	return webgpu.Surface(id), nil
}

func (d *Device) SurfaceCapabilities(surface webgpu.Surface) webgpu.SurfaceCapabilities {
	d.record("SurfaceCapabilities", uint64(surface))
	d.require(uint64(surface), "Surface")
	return webgpu.SurfaceCapabilities{Formats: []webgpu.TextureFormat{webgpu.TextureFormatUndefined, webgpu.TextureFormatBGRA8Unorm}, AlphaModes: []webgpu.AlphaMode{webgpu.AlphaModeOpaque}}
}

func (d *Device) idleSurface(surface webgpu.Surface, method string) *resource {
	r := d.require(uint64(surface), "Surface")
	if r != nil && d.Strict && r.current != 0 {
		d.violation("%s with outstanding texture %d", method, r.current)
		return nil
	}
	return r
}

func (d *Device) ConfigureSurface(surface webgpu.Surface, config webgpu.SurfaceConfiguration) {
	d.record("ConfigureSurface", uint64(surface))
	if !d.DiscardCalls {
		d.Calls[len(d.Calls)-1].Descriptor = config
	}
	if d.Strict && d.fault != nil {
		d.violation("ConfigureSurface after fault")
	}
	if r := d.idleSurface(surface, "ConfigureSurface"); r != nil {
		r.configured = true
	}
}

func (d *Device) UnconfigureSurface(surface webgpu.Surface) {
	d.record("UnconfigureSurface", uint64(surface))
	if r := d.idleSurface(surface, "UnconfigureSurface"); r != nil {
		r.configured = false
	}
}

func (d *Device) CurrentTexture(surface webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	r := d.idleSurface(surface, "CurrentTexture")
	step := Acquisition{Status: webgpu.SurfaceStatusOptimal}
	if len(d.Acquisitions) > 0 {
		step = d.Acquisitions[0]
		d.Acquisitions = d.Acquisitions[1:]
	}
	var texture webgpu.Texture
	switch {
	case r == nil || !r.configured:
		step.Status = webgpu.SurfaceStatusError
	case step.Status == webgpu.SurfaceStatusOptimal || step.Status == webgpu.SurfaceStatusSuboptimal:
		texture = webgpu.Texture(d.allocate("Texture"))
		r.current = texture
		d.live[uint64(texture)].surface = surface
	case step.WithTexture:
		texture = webgpu.Texture(d.allocate("Texture"))
	}
	d.record("CurrentTexture", uint64(surface), uint64(texture), uint64(step.Status))
	return texture, step.Status
}

func (d *Device) Present(surface webgpu.Surface) webgpu.SurfaceStatus {
	d.record("Present", uint64(surface))
	r := d.require(uint64(surface), "Surface")
	if r == nil {
		return webgpu.SurfaceStatusError
	}
	if d.Strict && (r.current == 0 || r.abandoned || d.fault != nil) {
		d.violation("Present without a usable acquired texture on surface %d", surface)
		return webgpu.SurfaceStatusError
	}
	if d.PresentStatus != 0 && d.PresentStatus != webgpu.SurfaceStatusOptimal {
		d.abandon(surface, r)
		return d.PresentStatus
	}
	r.current = 0
	return webgpu.SurfaceStatusOptimal
}

func (d *Device) ReleaseSurface(surface webgpu.Surface) {
	d.record("ReleaseSurface", uint64(surface))
	if d.idleSurface(surface, "ReleaseSurface") != nil {
		delete(d.live, uint64(surface))
	}
}
