//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

const maxInitialColorRoundtrips = 2

// outputColorQuery owns the per-output wp_color_management_v1 protocol objects
// and monotonic query generation for one wl_output.
//
// Ownership invariant (ADR-137 Stage 3C): internal/platform/wayland binds
// wp_color_manager_v1 strictly for get_output(wl_output) metadata queries and
// never calls get_surface(wl_surface), which is owned exclusively by Mesa
// Vulkan WSI.
type outputColorQuery struct {
	outputProxy uintptr // wp_color_management_output_v1
	descProxy   uintptr // in-flight wp_image_description_v1
	infoProxy   uintptr // in-flight wp_image_description_info_v1
	queryGen    uint64
	staged      wlImageDescriptionInfo
}

func (p *Platform) bindColorManagerGlobal(id, version uint32) {
	if p.colorManager != 0 {
		p.removeColorManagerGlobal(p.colorManagerID)
	}
	mgr := p.bind(id, "wp_color_manager_v1", version)
	if mgr == 0 {
		return
	}
	p.colorManager = mgr
	p.colorManagerID = id
	for proxy, o := range p.outputs {
		p.bindColorOutput(proxy, o)
	}
}

func (p *Platform) removeColorManagerGlobal(id uint32) {
	if p.colorManagerID != id {
		return
	}
	for _, o := range p.outputs {
		p.cleanupOutputColor(o)
		p.applyOutputColorState(o, defaultWLOutputColorState())
	}
	if p.colorManager != 0 {
		p.release(p.colorManager, 0)
		p.colorManager = 0
	}
	p.colorManagerID = 0
}

func (p *Platform) releaseColorManagementResources() {
	for _, o := range p.outputs {
		p.cleanupOutputColor(o)
	}
	if p.colorManager != 0 {
		p.release(p.colorManager, 0)
		p.colorManager = 0
	}
	p.colorManagerID = 0
}

func (p *Platform) bindColorOutput(proxy uintptr, o *output) {
	if p.colorManager == 0 || o == nil || o.color.outputProxy != 0 {
		return
	}
	outGen := o.entry.gen
	// wp_color_manager_v1 opcode 1 = get_output(new_id, wl_output).
	co := p.create(p.colorManager, 1, "wp_color_management_output_v1", 0, proxy)
	if co == 0 {
		return
	}
	o.color.outputProxy = co
	p.listen(co, func(op uint32, _ []uintptr) {
		p.handleColorOutputEvent(proxy, o, outGen, op)
	})
	p.startOutputColorQuery(proxy, o)
}

func (p *Platform) handleColorOutputEvent(proxy uintptr, o *output, outGen uint64, op uint32) {
	cur := p.outputs[proxy]
	if cur != o || cur.entry.gen != outGen || op != 0 {
		return
	}
	// wp_color_management_output_v1 opcode 0 = image_description_changed.
	p.startOutputColorQuery(proxy, o)
}

func (p *Platform) cancelOutputColorQuery(o *output) {
	if o == nil {
		return
	}
	o.color.queryGen++
	if o.color.infoProxy != 0 {
		// wp_image_description_info_v1 has no client requests; destroy proxy only.
		p.destroy(o.color.infoProxy)
		o.color.infoProxy = 0
	}
	if o.color.descProxy != 0 {
		p.release(o.color.descProxy, 0)
		o.color.descProxy = 0
	}
	o.color.staged = wlImageDescriptionInfo{}
}

func (p *Platform) cleanupOutputColor(o *output) {
	if o == nil {
		return
	}
	p.cancelOutputColorQuery(o)
	if o.color.outputProxy != 0 {
		p.release(o.color.outputProxy, 0)
		o.color.outputProxy = 0
	}
}

func (p *Platform) startOutputColorQuery(proxy uintptr, o *output) {
	if o == nil || o.color.outputProxy == 0 {
		return
	}
	p.cancelOutputColorQuery(o)
	outGen := o.entry.gen
	qGen := o.color.queryGen
	// wp_color_management_output_v1 opcode 1 = get_image_description(new_id).
	desc := p.create(o.color.outputProxy, 1, "wp_image_description_v1", 0)
	if desc == 0 {
		return
	}
	o.color.descProxy = desc
	p.listen(desc, func(op uint32, a []uintptr) {
		p.handleImageDescriptionEvent(proxy, o, outGen, qGen, desc, op, a)
	})
}

func (p *Platform) handleImageDescriptionEvent(proxy uintptr, o *output, outGen, qGen uint64, desc uintptr, op uint32, _ []uintptr) {
	cur := p.outputs[proxy]
	if cur != o || cur.entry.gen != outGen || o.color.queryGen != qGen || o.color.descProxy != desc {
		return
	}
	switch op {
	case 0: // failed(cause, msg)
		o.color.descProxy = 0
		p.release(desc, 0)
		p.applyOutputColorState(o, defaultWLOutputColorState())
	case 1, 2: // ready(identity) in v1; ready2(identity_hi, identity_lo) in v2/v3
		// wp_image_description_v1 opcode 1 = get_information(new_id).
		info := p.create(desc, 1, "wp_image_description_info_v1", 0)
		o.color.descProxy = 0
		p.release(desc, 0)
		if info == 0 {
			p.applyOutputColorState(o, defaultWLOutputColorState())
			return
		}
		o.color.infoProxy = info
		o.color.staged = wlImageDescriptionInfo{}
		p.listen(info, func(iop uint32, ia []uintptr) {
			p.handleImageDescriptionInfoEvent(proxy, o, outGen, qGen, info, iop, ia)
		})
	}
}

func (p *Platform) handleImageDescriptionInfoEvent(proxy uintptr, o *output, outGen, qGen uint64, info uintptr, op uint32, a []uintptr) {
	// Always close the compositor-provided ICC file descriptor before any
	// stale-query check so FDs can never leak.
	if op == 1 && len(a) > 0 {
		if fd := int(int32(a[0])); fd >= 0 {
			_ = unix.Close(fd)
		}
	}
	cur := p.outputs[proxy]
	if cur != o || cur.entry.gen != outGen || o.color.queryGen != qGen || o.color.infoProxy != info {
		return
	}
	switch op {
	case 0: // done (server-side destructor; no client request exists)
		o.color.infoProxy = 0
		p.destroy(info)
		state := deriveOutputColorState(o.color.staged)
		o.color.staged = wlImageDescriptionInfo{}
		p.applyOutputColorState(o, state)
	case 1: // icc_file(fd, icc_size): FD already closed above; ICC parsing is not performed here.
	case 2: // primaries(r_x, r_y, g_x, g_y, b_x, b_y, w_x, w_y)
		if len(a) >= 8 {
			o.color.staged.primaries = decodeWLPrimaries(a)
		}
	case 3: // primaries_named(primaries)
		if len(a) >= 1 {
			o.color.staged.primariesNamed = uint32(a[0])
			o.color.staged.hasPrimariesName = true
		}
	case 6: // luminances(min_lum, max_lum, reference_lum)
		if len(a) >= 3 {
			o.color.staged.maxLum = uint32(a[1])
			o.color.staged.referenceLum = uint32(a[2])
			o.color.staged.hasLuminances = true
		}
	case 7: // target_primaries(r_x, r_y, g_x, g_y, b_x, b_y, w_x, w_y)
		if len(a) >= 8 {
			o.color.staged.targetPrimaries = decodeWLPrimaries(a)
		}
	case 8: // target_luminance(min_lum, max_lum)
		if len(a) >= 2 {
			o.color.staged.targetMaxLum = uint32(a[1])
			o.color.staged.hasTargetLum = true
		}
	}
}

func decodeWLPrimaries(a []uintptr) wlColorPrimaries {
	return wlColorPrimaries{
		rx:    int32(a[0]),
		ry:    int32(a[1]),
		gx:    int32(a[2]),
		gy:    int32(a[3]),
		bx:    int32(a[4]),
		by:    int32(a[5]),
		valid: true,
	}
}

func (p *Platform) applyOutputColorState(o *output, next wlOutputColorState) {
	if o == nil || !o.entry.commitColor(next) {
		return
	}
	p.displayDirty = true
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
}

func (p *Platform) hasPendingColorQueries() bool {
	for _, o := range p.outputs {
		if o.color.descProxy != 0 || o.color.infoProxy != 0 {
			return true
		}
	}
	return false
}
