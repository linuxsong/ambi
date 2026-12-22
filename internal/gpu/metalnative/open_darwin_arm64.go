//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"os"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	maxTextureDimension2DFallback = 8192
	maxTextureDimension2DApple3   = 16384
)

// Available reports whether the native Metal backend is usable on this host.
func Available() bool {
	rt, err := loadMetalRuntime()
	if err != nil {
		return false
	}
	var available bool
	rt.withAutoreleasePool(func() {
		if devs := rt.copyAllDevices(); devs != 0 {
			available = rt.msgU64(devs, rt.selCount) > 0
			rt.release(devs)
		}
		if !available {
			if defDev := rt.createSystemDefaultDevice(); defDev != 0 {
				available = true
				rt.release(defDev)
			}
		}
	})
	return available
}

// Open selects a compatible Metal adapter and creates a single-slot offscreen Device.
func Open() (*Device, error) {
	dev, _, err := OpenWithOptions(OpenOptions{})
	return dev, err
}

func probeMetalCandidate(rt *mtlRuntime, mtlDev uintptr) metalCandidate {
	name := rt.nsStringToGo(rt.msgID(mtlDev, rt.selName))
	adType, isVirtual := classifyMetalAdapter(name, rt.msgBool(mtlDev, rt.selHasUnifiedMemory))
	headless := rt.respondsAndBool(mtlDev, rt.selIsHeadless)
	maxDim := uint32(maxTextureDimension2DFallback)
	if rt.respondsAndBoolU64(mtlDev, rt.selSupportsFamily, mtlGPUFamilyApple3) {
		maxDim = maxTextureDimension2DApple3
	}
	return metalCandidate{
		handle:     mtlDev,
		registryID: rt.respondsAndU64(mtlDev, rt.selRegistryID),
		info: webgpu.AdapterInfo{
			Name:                  name,
			Driver:                "Metal",
			Description:           "Apple Metal",
			Backend:               webgpu.BackendMetal,
			Type:                  adType,
			Virtual:               isVirtual,
			VendorID:              appleVendorID,
			DeviceID:              0, // Metal exposes no PCI DeviceID; never spoof registryID.
			MaxTextureDimension2D: maxDim,
		},
		maxBufLen: rt.msgU64(mtlDev, rt.selMaxBufferLength),
		headless:  headless,
	}
}

// OpenWithOptions enumerates macOS Metal adapters (falling back to
// MTLCreateSystemDefaultDevice when enumeration is unavailable, empty, or all
// tried candidates fail within the retry budget), applies AMBI_GPU_ADAPTER and
// opts filtering, creates a command queue on the first matching device, and
// returns a diagnostic OpenReport alongside any error.
func OpenWithOptions(opts OpenOptions) (*Device, *OpenReport, error) {
	filter := resolveAdapterFilter(opts)
	maxInFlight := normalizeMaxInFlight(opts.MaxInFlight)
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendMetal,
		AdapterFilter: filter.raw,
		MaxInFlight:   maxInFlight,
	}
	finishErr := func(stage webgpu.Stage, err error) (*Device, *OpenReport, error) {
		tagged := webgpu.WrapStage(stage, err)
		rep.ErrorStage = stage
		rep.Error = tagged.Error()
		emitDiagnosticReportTo(os.Stderr, rep, opts.SuppressDiagnosticPrint)
		return nil, rep, tagged
	}

	if webgpu.ConsumeFault(webgpu.FaultInstance) {
		return finishErr(webgpu.StageLibrary, errors.New("gpu: Metal runtime init failed (injected fault)"))
	}
	rt, err := loadMetalRuntime()
	if err != nil {
		return finishErr(webgpu.StageLibrary, err)
	}
	if webgpu.ConsumeFault(webgpu.FaultAdapter) {
		return finishErr(webgpu.StageAdapter, fmt.Errorf("%w: Metal adapter enumeration failed (injected fault)", webgpu.ErrNoAdapter))
	}

	ops := metalAdapterOps{
		enumerate: func() []metalCandidate {
			var list []metalCandidate
			rt.withAutoreleasePool(func() {
				devs := rt.copyAllDevices()
				if devs == 0 {
					return
				}
				defer rt.release(devs)

				count := rt.msgU64(devs, rt.selCount)
				list = make([]metalCandidate, 0, count)
				for i := range count {
					mtlDev := rt.msgIDU64(devs, rt.selObjectAtIndex, i)
					if mtlDev == 0 {
						continue
					}
					rt.retain(mtlDev)
					list = append(list, probeMetalCandidate(rt, mtlDev))
				}
			})
			return list
		},
		systemDefault: func() (metalCandidate, bool) {
			var c metalCandidate
			var ok bool
			rt.withAutoreleasePool(func() {
				// MTLCreateSystemDefaultDevice returns an owned (+1) reference.
				defDev := rt.createSystemDefaultDevice()
				if defDev == 0 {
					return
				}
				c = probeMetalCandidate(rt, defDev)
				ok = true
			})
			return c, ok
		},
		createQueue: func(c metalCandidate) (uintptr, string, error) {
			if webgpu.ConsumeFault(webgpu.FaultDevice) {
				return 0, "injected device creation fault", errors.New("gpu: Metal command queue creation failed (injected fault)")
			}
			var queue uintptr
			rt.withAutoreleasePool(func() {
				queue = rt.msgID(c.handle, rt.selNewCommandQueue)
			})
			if queue == 0 {
				return 0, "newCommandQueue returned nil", errors.New("gpu: Metal newCommandQueue failed")
			}
			return queue, "", nil
		},
		releaseDevice: rt.release,
	}

	sel, stage, selErr := selectMetalAdapter(filter, opts, ops)
	rep.Candidates = sel.diags
	if selErr != nil {
		return finishErr(stage, selErr)
	}
	scratch, scratchErr := rt.allocABIScratch()
	if scratchErr != nil {
		rt.release(sel.queue)
		rt.release(sel.candidate.handle)
		return finishErr(webgpu.StageDevice, scratchErr)
	}
	selInfo := sel.candidate.info
	rep.Selected = &selInfo
	dev := newMetalDevice(rt, sel.candidate.handle, sel.queue, scratch, selInfo, sel.candidate.maxBufLen, maxInFlight, rep)
	emitDiagnosticReportTo(os.Stderr, rep, opts.SuppressDiagnosticPrint)
	return dev, rep, nil
}

func (rt *mtlRuntime) respondsAndBool(obj, sel uintptr) bool {
	return obj != 0 && sel != 0 && rt.msgBoolPtr(obj, rt.selRespondsToSelector, sel) && rt.msgBool(obj, sel)
}

func (rt *mtlRuntime) respondsAndBoolU64(obj, sel uintptr, arg uint64) bool {
	return obj != 0 && sel != 0 && rt.msgBoolPtr(obj, rt.selRespondsToSelector, sel) && rt.msgBoolU64(obj, sel, arg)
}

func (rt *mtlRuntime) respondsAndU64(obj, sel uintptr) uint64 {
	if obj == 0 || sel == 0 || !rt.msgBoolPtr(obj, rt.selRespondsToSelector, sel) {
		return 0
	}
	return rt.msgU64(obj, sel)
}
