//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"slices"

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
	var count uint64
	rt.withAutoreleasePool(func() {
		if devs := rt.mtlCopyAllDevices(); devs != 0 {
			count = rt.msgU64(devs, rt.selCount)
			rt.release(devs)
		}
	})
	return count > 0
}

// Open selects a compatible Metal adapter and creates a single-slot offscreen Device.
func Open() (*Device, error) {
	dev, _, err := OpenWithOptions(OpenOptions{})
	return dev, err
}

// OpenWithOptions enumerates macOS Metal adapters, applies AMBI_GPU_ADAPTER and
// opts filtering, creates a command queue on the first matching hardware device,
// and returns a diagnostic OpenReport alongside any error.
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
		emitDiagnosticReport(rep)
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

	type candidate struct {
		mtlDev    uintptr
		info      webgpu.AdapterInfo
		maxBufLen uint64
		rank      int
	}
	var candidates []candidate
	rt.withAutoreleasePool(func() {
		devs := rt.mtlCopyAllDevices()
		if devs == 0 {
			return
		}
		defer rt.release(devs)

		count := rt.msgU64(devs, rt.selCount)
		candidates = make([]candidate, 0, count)
		for i := uint64(0); i < count; i++ {
			mtlDev := rt.msgIDU64(devs, rt.selObjectAtIndex, i)
			if mtlDev == 0 {
				continue
			}
			rt.retain(mtlDev)

			adType, rank := webgpu.AdapterTypeDiscrete, 1
			if rt.msgBool(mtlDev, rt.selHasUnifiedMemory) {
				adType, rank = webgpu.AdapterTypeIntegrated, 0
			}
			if rt.respondsAndBool(mtlDev, rt.selIsHeadless) {
				rank += 10
			}
			maxDim := uint32(maxTextureDimension2DFallback)
			if rt.respondsAndBoolU64(mtlDev, rt.selSupportsFamily, mtlGPUFamilyApple3) {
				maxDim = maxTextureDimension2DApple3
			}
			candidates = append(candidates, candidate{
				mtlDev: mtlDev,
				info: webgpu.AdapterInfo{
					Name:                  rt.nsStringToGo(rt.msgID(mtlDev, rt.selName)),
					Driver:                "Metal",
					Description:           "Apple Metal",
					Backend:               webgpu.BackendMetal,
					Type:                  adType,
					VendorID:              appleVendorID,
					DeviceID:              0, // Metal exposes no PCI DeviceID; never spoof registryID.
					MaxTextureDimension2D: maxDim,
				},
				maxBufLen: rt.msgU64(mtlDev, rt.selMaxBufferLength),
				rank:      rank,
			})
		}
	})

	releaseUnused := func(keepIdx int) {
		for i, c := range candidates {
			if i != keepIdx {
				rt.release(c.mtlDev)
			}
		}
	}

	if len(candidates) == 0 {
		return finishErr(webgpu.StageAdapter, fmt.Errorf("%w: no Metal devices found", webgpu.ErrNoAdapter))
	}

	diags := make([]CandidateDiagnostic, len(candidates))
	var eligible []int
	for i, c := range candidates {
		diags[i] = CandidateDiagnostic{Info: c.info}
		if reason := filterRejectReason(c.info, filter, opts); reason != "" {
			diags[i].Status, diags[i].Reason, diags[i].Stage = "skipped", reason, webgpu.StageAdapter
			continue
		}
		eligible = append(eligible, i)
	}
	rep.Candidates = diags
	if len(eligible) == 0 {
		releaseUnused(-1)
		return finishErr(webgpu.StageAdapter, fmt.Errorf("%w: %s", webgpu.ErrNoAdapter, FormatCandidateSummary(diags)))
	}

	slices.SortStableFunc(eligible, func(a, b int) int {
		if candidates[a].rank != candidates[b].rank {
			return candidates[a].rank - candidates[b].rank
		}
		return a - b
	})

	var deepestErr error
	for _, idx := range eligible {
		if webgpu.ConsumeFault(webgpu.FaultDevice) {
			diags[idx].Status, diags[idx].Reason, diags[idx].Stage = "failed", "injected device creation fault", webgpu.StageDevice
			deepestErr = errors.New("gpu: Metal command queue creation failed (injected fault)")
			continue
		}
		var queue uintptr
		rt.withAutoreleasePool(func() {
			queue = rt.msgID(candidates[idx].mtlDev, rt.selNewCommandQueue)
		})
		if queue == 0 {
			diags[idx].Status, diags[idx].Reason, diags[idx].Stage = "failed", "newCommandQueue returned nil", webgpu.StageDevice
			deepestErr = errors.New("gpu: Metal newCommandQueue failed")
			continue
		}
		diags[idx].Status = "selected"
		markUntriedCandidates(diags)
		selInfo := candidates[idx].info
		rep.Selected = &selInfo
		releaseUnused(idx)
		dev := newMetalDevice(rt, candidates[idx].mtlDev, queue, selInfo, candidates[idx].maxBufLen, maxInFlight, rep)
		emitDiagnosticReport(rep)
		return dev, rep, nil
	}

	releaseUnused(-1)
	if deepestErr == nil {
		deepestErr = errors.New("gpu: Metal device initialization failed")
	}
	return finishErr(webgpu.StageDevice, fmt.Errorf("%w: %s", deepestErr, FormatCandidateSummary(diags)))
}

func (rt *mtlRuntime) respondsAndBool(obj, sel uintptr) bool {
	return obj != 0 && sel != 0 && rt.msgBoolPtr(obj, rt.selRespondsToSelector, sel) && rt.msgBool(obj, sel)
}

func (rt *mtlRuntime) respondsAndBoolU64(obj, sel uintptr, arg uint64) bool {
	return obj != 0 && sel != 0 && rt.msgBoolPtr(obj, rt.selRespondsToSelector, sel) && rt.msgBoolU64(obj, sel, arg)
}
