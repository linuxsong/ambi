//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const maxTextureDimension2DFallback = 8192
const maxTextureDimension2DApple3 = 16384

// Available reports whether the native Metal backend is usable on this host.
func Available() bool {
	rt, err := loadMetalRuntime()
	if err != nil {
		return false
	}
	var count uint64
	rt.withAutoreleasePool(func() {
		devs := rt.mtlCopyAllDevices()
		if devs != 0 {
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
	rawFilter := opts.AdapterOverride
	if rawFilter == "" {
		rawFilter = os.Getenv(AdapterEnv)
	}
	filter := parseAdapterFilter(rawFilter)
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendMetal,
		AdapterFilter: filter.raw,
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
		mtlDev          uintptr
		info            webgpu.AdapterInfo
		maxBufLen       uint64
		lowPower        bool
		headless        bool
		adapterRankBase int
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

			name := rt.nsStringToGo(rt.msgID(mtlDev, rt.selName))
			unified := rt.msgBool(mtlDev, rt.selHasUnifiedMemory)
			lowPower := rt.respondsAndBool(mtlDev, rt.selIsLowPower)
			headless := rt.respondsAndBool(mtlDev, rt.selIsHeadless)
			maxDim := uint32(maxTextureDimension2DFallback)
			if rt.respondsAndBoolU64(mtlDev, rt.selSupportsFamily, mtlGPUFamilyApple3) {
				maxDim = maxTextureDimension2DApple3
			}
			maxBufLen := rt.msgU64(mtlDev, rt.selMaxBufferLength)

			adType := webgpu.AdapterTypeDiscrete
			if unified {
				adType = webgpu.AdapterTypeIntegrated
			}
			rank := 1
			if adType == webgpu.AdapterTypeIntegrated {
				rank = 0
			}
			if headless {
				rank += 10
			}

			candidates = append(candidates, candidate{
				mtlDev: mtlDev,
				info: webgpu.AdapterInfo{
					Name:                  name,
					Driver:                "Metal",
					Description:           "Apple Metal",
					Backend:               webgpu.BackendMetal,
					Type:                  adType,
					VendorID:              appleVendorID,
					DeviceID:              0, // Metal devices expose no PCI DeviceID; never spoof registryID.
					MaxTextureDimension2D: maxDim,
				},
				maxBufLen:       maxBufLen,
				lowPower:        lowPower,
				headless:        headless,
				adapterRankBase: rank,
			})
		}
	})

	releaseUnused := func(keepIdx int) {
		for i, c := range candidates {
			if i != keepIdx && c.mtlDev != 0 {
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
			diags[i].Status = "skipped"
			diags[i].Reason = reason
			diags[i].Stage = webgpu.StageAdapter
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
		if candidates[a].adapterRankBase != candidates[b].adapterRankBase {
			return candidates[a].adapterRankBase - candidates[b].adapterRankBase
		}
		return a - b
	})

	var selected *candidate
	var selectedIdx = -1
	var deepestErr error
	for _, idx := range eligible {
		if webgpu.ConsumeFault(webgpu.FaultDevice) {
			diags[idx].Status = "failed"
			diags[idx].Reason = "injected device creation fault"
			diags[idx].Stage = webgpu.StageDevice
			deepestErr = errors.New("gpu: Metal command queue creation failed (injected fault)")
			continue
		}
		var queue uintptr
		rt.withAutoreleasePool(func() {
			queue = rt.msgID(candidates[idx].mtlDev, rt.selNewCommandQueue)
		})
		if queue == 0 {
			diags[idx].Status = "failed"
			diags[idx].Reason = "newCommandQueue returned nil"
			diags[idx].Stage = webgpu.StageDevice
			deepestErr = errors.New("gpu: Metal newCommandQueue failed")
			continue
		}
		diags[idx].Status = "selected"
		selectedIdx = idx
		selected = &candidates[idx]
		selInfo := selected.info
		rep.Selected = &selInfo

		releaseUnused(selectedIdx)
		dev := newMetalDevice(rt, selected.mtlDev, queue, selected.info, selected.maxBufLen, rep)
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
	if obj == 0 || sel == 0 || !rt.msgBoolPtr(obj, rt.selRespondsToSelector, sel) {
		return false
	}
	return rt.msgBool(obj, sel)
}

func (rt *mtlRuntime) respondsAndBoolU64(obj, sel uintptr, arg uint64) bool {
	if obj == 0 || sel == 0 || !rt.msgBoolPtr(obj, rt.selRespondsToSelector, sel) {
		return false
	}
	return rt.msgBoolU64(obj, sel, arg)
}
