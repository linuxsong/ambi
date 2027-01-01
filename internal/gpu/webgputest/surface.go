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
	colorSpaces := d.SurfaceColorSpaces
	if len(colorSpaces) == 0 {
		colorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}
	}
	formats := d.SurfaceFormats
	if len(formats) == 0 {
		formats = []webgpu.TextureFormat{webgpu.TextureFormatUndefined, webgpu.TextureFormatBGRA8Unorm}
	}
	return webgpu.SurfaceCapabilities{
		Formats:     formats,
		AlphaModes:  []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
		ColorSpaces: colorSpaces,
	}
}

func (d *Device) ConfigureSurfaceColor(surface webgpu.Surface, config webgpu.SurfaceConfiguration) error {
	if d.ConfigureSurfaceColorHook != nil {
		d.record("ConfigureSurfaceColor", uint64(surface))
		if !d.DiscardCalls {
			d.Calls[len(d.Calls)-1].Descriptor = config
		}
		if err := d.ConfigureSurfaceColorHook(surface, config); err != nil {
			return err
		}
	}
	d.ConfigureSurface(surface, config)
	return d.fault
}

var _ webgpu.SurfaceColorConfigurator = (*Device)(nil)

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
	r := d.idleSurface(surface, "ConfigureSurface")
	if r == nil {
		return
	}
	if d.Strict && (config.Width == 0 || config.Height == 0 || config.Format == webgpu.TextureFormatUndefined || config.Usage&webgpu.TextureUsageRenderAttachment == 0) {
		d.violation("ConfigureSurface invalid config %+v", config)
		return
	}
	r.configured = true
	r.surfCfg = config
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
		tr := d.live[uint64(texture)]
		tr.surface = surface
		tr.texFormat = r.surfCfg.Format
		tr.texUsage = r.surfCfg.Usage
		tr.texWidth = r.surfCfg.Width
		tr.texHeight = r.surfCfg.Height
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
	if tr := d.live[uint64(r.current)]; tr != nil {
		tr.texRetired = true
	}
	switch d.PresentStatus {
	case 0, webgpu.SurfaceStatusOptimal, webgpu.SurfaceStatusSuboptimal,
		webgpu.SurfaceStatusOccluded, webgpu.SurfaceStatusTimeout, webgpu.SurfaceStatusOutdated:
		r.current = 0
		if d.PresentStatus == 0 {
			return webgpu.SurfaceStatusOptimal
		}
		return d.PresentStatus
	default:
		d.abandon(surface, r)
		return d.PresentStatus
	}
}

func (d *Device) ReleaseSurface(surface webgpu.Surface) {
	d.record("ReleaseSurface", uint64(surface))
	if d.idleSurface(surface, "ReleaseSurface") != nil {
		delete(d.live, uint64(surface))
	}
}
