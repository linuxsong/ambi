//go:build !wasm && !android && !ios

// Package wgpunative implements ambi's desktop WebGPU device using wgpu-native.
package wgpunative

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

// adapterSnapshot holds Go-owned copies of WGPUAdapterInfo fields read before
// wgpuAdapterInfoFreeMembers frees the native strings.
type adapterSnapshot struct {
	deviceName  string
	driverName  string
	description string
	backendType uint32
	adapterType uint32
	vendorID    uint32
	deviceID    uint32
}

// Device owns the native instance, adapter, device, queue and callback receiver.
type Device struct {
	lib                              *Library
	fn                               *procs
	instance, adapter, device, queue uintptr
	info                             webgpu.AdapterInfo
	report                           *OpenReport
	waylandDriver                    *WaylandDriverInfo
	token                            uintptr
	faults                           *faultSink
	// Calls are serial. Native descriptors only borrow this storage during a call.
	entries    [4]bindGroupEntry
	group      bindGroupDescriptor
	attachment renderPassColorAttachment
	pass       renderPassDescriptor
	command    uintptr
	reading    *mappedRead
	closing    bool
}

var _ webgpu.Device = (*Device)(nil)

// Open selects a low-power adapter on the platform backend compatible with the
// optional surface target, trying up to four ranked candidates on failure.
func Open(lib *Library, compatible *platform.SurfaceTarget) (*Device, error) {
	dev, _, err := OpenWithOptions(lib, compatible, OpenOptions{})
	return dev, err
}

// OpenWithOptions enumerates adapters on the platform backend, filters and
// ranks them according to AMBI_GPU_ADAPTER and opts, and tries up to four
// candidates compatible with the optional probe surface. It always returns a
// diagnostic OpenReport, even on failure.
func OpenWithOptions(lib *Library, compatible *platform.SurfaceTarget, opts OpenOptions) (*Device, *OpenReport, error) {
	rawFilter := opts.AdapterOverride
	if rawFilter == "" {
		rawFilter = os.Getenv(AdapterEnv)
	}
	filter := parseAdapterFilter(rawFilter)
	backend := preferredBackend()
	var webgpuBackend webgpu.Backend
	if backend < uint32(len(adapterBackends)) {
		webgpuBackend = adapterBackends[backend]
	}
	report := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpuBackend,
		AdapterFilter: filter.raw,
		PresentMode:   "FIFO",
	}
	if lib == nil {
		err := webgpu.WrapStage(webgpu.StageLibrary, errors.New("gpu: nil Library"))
		report.ErrorStage = webgpu.StageLibrary
		report.Error = err.Error()
		return nil, report, err
	}
	report.WGPUVersion = lib.VersionString()
	report.LibraryPath = lib.Path()

	initCallbacks()
	setLateDeviceRelease(lib.fn.deviceRelease)
	c := &Device{lib: lib, fn: &lib.fn, faults: &faultSink{}}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()

	if webgpu.ConsumeFault(webgpu.FaultInstance) {
		err := webgpu.WrapStage(webgpu.StageLibrary, errors.New("gpu: wgpuCreateInstance failed (injected fault)"))
		report.ErrorStage = webgpu.StageLibrary
		report.Error = err.Error()
		return nil, report, err
	}
	c.instance = c.fn.createInstance(nil)
	if c.instance == 0 {
		err := webgpu.WrapStage(webgpu.StageLibrary, errors.New("gpu: wgpuCreateInstance failed"))
		report.ErrorStage = webgpu.StageLibrary
		report.Error = err.Error()
		return nil, report, err
	}

	var probe uintptr
	if compatible != nil && compatible.Kind != platform.SurfaceNone {
		var err error
		if probe, err = c.createSurface(*compatible); err != nil {
			err = webgpu.WrapStage(webgpu.StageSurface, err)
			report.ErrorStage = webgpu.StageSurface
			report.Error = err.Error()
			return nil, report, err
		}
		defer c.fn.surfaceRelease(probe)
	}

	var handles []uintptr
	if !webgpu.ConsumeFault(webgpu.FaultAdapter) {
		enumOpts := instanceEnumerateAdapterOptions{backends: preferredInstanceBackend()}
		handles = enumerateAdapterHandles(func(out *uintptr) uintptr {
			return c.fn.instanceEnumerateAdapters(c.instance, &enumOpts, out)
		})
	}
	var selectedHandle uintptr
	defer func() {
		releaseUnselectedAdapters(handles, selectedHandle, c.fn.adapterRelease)
	}()

	if len(handles) == 0 {
		err := webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: no %s adapters found", webgpu.ErrNoAdapter, webgpuBackend))
		report.ErrorStage = webgpu.StageAdapter
		report.Error = err.Error()
		return nil, report, err
	}

	vkDrivers := loadVulkanDrivers(backend)
	snapshots := make([]adapterSnapshot, len(handles))
	candidates := make([]adapterCandidate, len(handles))
	for i, h := range handles {
		snap, info := readAdapterMetadata(c.fn, h, lib.VersionString(), vkDrivers)
		snapshots[i] = snap
		cand := adapterCandidate{
			index:     i,
			info:      info,
			surfaceOK: true,
		}
		if probe != 0 {
			fmtChosen, alphaChosen, surfErr := probeSurfaceCompatibility(c.fn, probe, h)
			if surfErr != nil {
				cand.surfaceOK = false
				cand.surfaceErr = surfErr.Error()
			} else {
				cand.surfaceFmt = fmtChosen
				cand.surfaceAlpha = alphaChosen
			}
		}
		candidates[i] = cand
	}

	planned, diags := planAdapterCandidates(candidates, filter, opts)
	deepestStage := webgpu.StageAdapter
	if len(planned) == 0 {
		// Only blame this window when the probe excluded every policy match.
		for _, d := range diags {
			if d.Stage == webgpu.StageSurface {
				deepestStage = webgpu.StageSurface
				break
			}
		}
	}

	var lastWaylandErr error

	for _, idx := range planned {
		h := handles[idx]
		snap := snapshots[idx]
		cand := candidates[idx]

		var waylandInfo WaylandDriverInfo
		if compatible != nil && compatible.Kind == platform.SurfaceWayland {
			wi, err := checkWaylandDriverForAdapter(c.fn, h, probe, snap, vkDrivers)
			if err != nil {
				diags[idx].Status = "rejected"
				diags[idx].Reason = fmt.Sprintf("Wayland check: %v", err)
				diags[idx].Stage = webgpu.StageAdapter
				lastWaylandErr = err
				continue
			}
			waylandInfo = wi
		}

		if webgpu.ConsumeFault(webgpu.FaultDevice) {
			diags[idx].Status = "failed"
			diags[idx].Reason = "request device: injected fault"
			diags[idx].Stage = webgpu.StageDevice
			if stageRank(webgpu.StageDevice) > stageRank(deepestStage) {
				deepestStage = webgpu.StageDevice
			}
			continue
		}

		sink := &faultSink{}
		tok := newToken()
		receivers.Store(tok, sink)
		desc := deviceDescriptor{
			label:        goString("ambi"),
			defaultQueue: queueDescriptor{label: goString("ambi")},
			deviceLostCallbackInfo: callbackInfo{
				mode: callbackModeAllowSpontaneous, callback: callbacks.deviceLost, userdata1: tok,
			},
			uncapturedErrorCallbackInfo: uncapturedErrorCallbackInfo{
				callback: callbacks.uncapturedErrorEvent, userdata1: tok,
			},
		}
		r := await(func(token uintptr) {
			c.fn.adapterRequestDevice(h, &desc, callbackInfo{
				mode: callbackModeAllowProcessEvents, callback: callbacks.requestDevice, userdata1: token,
			})
		}, func() { c.fn.instanceProcessEvents(c.instance) }, 1000)
		runtime.KeepAlive(&desc)
		if !r.done || r.status != requestStatusSuccess || r.handle == 0 {
			receivers.Delete(tok)
			if r.handle != 0 {
				c.fn.deviceRelease(r.handle)
			}
			diags[idx].Status = "failed"
			diags[idx].Reason = fmt.Sprintf("request device status %d: %s", r.status, r.msg)
			diags[idx].Stage = webgpu.StageDevice
			if stageRank(webgpu.StageDevice) > stageRank(deepestStage) {
				deepestStage = webgpu.StageDevice
			}
			continue
		}
		devHandle := r.handle
		queueHandle := c.fn.deviceGetQueue(devHandle)
		if queueHandle == 0 {
			receivers.Delete(tok)
			c.fn.deviceRelease(devHandle)
			diags[idx].Status = "failed"
			diags[idx].Reason = "get queue failed"
			diags[idx].Stage = webgpu.StageDevice
			if stageRank(webgpu.StageDevice) > stageRank(deepestStage) {
				deepestStage = webgpu.StageDevice
			}
			continue
		}

		// Candidate succeeded. Do NOT call wgpuSurfaceConfigure on the probe
		// surface here: wgpu-native v29.0.1.1 aborts the process on configure
		// error, and configuring a live native target outside the platform's
		// CATransaction / Wayland role contract corrupts presentation state.
		//
		// Because requiredLimits is left nil, WGPUDevice applies WebGPU default
		// limits (e.g. maxTextureDimension2D=8192) even when the adapter reports
		// more. Record the created device's true limit as the single source of truth.
		cand.info.MaxTextureDimension2D = queryDeviceMaxTextureDimension2D(lib.deviceGetLimits, devHandle, cand.info.MaxTextureDimension2D)
		selectedHandle = h
		c.adapter = h
		c.device = devHandle
		c.queue = queueHandle
		c.token = tok
		c.faults = sink
		c.info = cand.info
		diags[idx].Status = "selected"
		diags[idx].Reason = ""
		for _, remIdx := range planned {
			if diags[remIdx].Status == "" {
				diags[remIdx].Status = "not_tried"
			}
		}
		selectedCopy := cand.info
		report.Selected = &selectedCopy
		report.SurfaceFormat = cand.surfaceFmt
		if waylandInfo.Present {
			wiCopy := waylandInfo
			report.WaylandDriver = &wiCopy
			c.waylandDriver = &wiCopy
		}
		report.Candidates = diags
		c.report = report
		ok = true
		return c, report, nil
	}

	report.Candidates = diags
	summary := FormatCandidateSummary(diags)
	var err error
	switch deepestStage {
	case webgpu.StageSurface:
		err = webgpu.WrapStage(webgpu.StageSurface, fmt.Errorf("gpu: surface compatibility probe failed: %s", summary))
	case webgpu.StageDevice:
		err = webgpu.WrapStage(webgpu.StageDevice, fmt.Errorf("gpu: device creation failed: %s", summary))
	default:
		deepestStage = webgpu.StageAdapter
		if lastWaylandErr != nil {
			err = webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: %s (%w)", webgpu.ErrNoAdapter, summary, lastWaylandErr))
		} else {
			err = webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: %s", webgpu.ErrNoAdapter, summary))
		}
	}
	report.ErrorStage = deepestStage
	report.Error = err.Error()
	return nil, report, err
}

func stageRank(s webgpu.Stage) int {
	switch s {
	case webgpu.StageAdapter:
		return 1
	case webgpu.StageDevice:
		return 2
	case webgpu.StageSurface:
		return 3
	default:
		return 0
	}
}

const (
	adapterEnumHeadroom = 8
	minAdapterEnumAlloc = 16
)

func adapterEnumAllocCount(initial uintptr) int {
	if initial == 0 {
		return 0
	}
	const maxInt = int(^uint(0) >> 1)
	if initial > uintptr(maxInt)-adapterEnumHeadroom {
		return maxInt
	}
	alloc := int(initial) + adapterEnumHeadroom
	if alloc < minAdapterEnumAlloc {
		alloc = minAdapterEnumAlloc
	}
	return alloc
}

// enumerateAdapterHandles runs the two-phase wgpuInstanceEnumerateAdapters
// query with hotplug headroom.
//
// Upstream wgpu-native v29.0.1.1 ABI limitation: wgpuInstanceEnumerateAdapters
// does not accept an output buffer capacity, and Vulkan re-enumerates physical
// devices on the second call. Preallocating headroom above the first count
// absorbs hotplug growth between calls, and clamping to min(got, len(buf))
// prevents out-of-bounds slicing while dropping unused zero slots.
func enumerateAdapterHandles(enumFn func(out *uintptr) uintptr) []uintptr {
	count := enumFn(nil)
	if count == 0 {
		return nil
	}
	allocCount := adapterEnumAllocCount(count)
	buf := make([]uintptr, allocCount)
	got := enumFn(&buf[0])
	if got > uintptr(len(buf)) {
		slog.Warn("wgpu: adapter count grew beyond enumerate headroom during hotplug",
			"initialCount", count,
			"allocated", len(buf),
			"reported", got)
		got = uintptr(len(buf))
	}
	handles := buf[:int(got)]
	valid := handles[:0]
	for _, h := range handles {
		if h != 0 {
			valid = append(valid, h)
		}
	}
	return valid
}

func releaseUnselectedAdapters(handles []uintptr, selected uintptr, release func(uintptr)) {
	for _, h := range handles {
		if h != 0 && h != selected {
			release(h)
		}
	}
}

const defaultMaxTextureDimension2D uint32 = 8192

func queryDeviceMaxTextureDimension2D(getLimits func(uintptr, *wgpuLimits) uint32, devHandle uintptr, adapterMax uint32) uint32 {
	if getLimits != nil {
		var limits wgpuLimits
		if getLimits(devHandle, &limits) == statusSuccess && limits.maxTextureDimension2D > 0 {
			return limits.maxTextureDimension2D
		}
	}
	if adapterMax > 0 && adapterMax < defaultMaxTextureDimension2D {
		return adapterMax
	}
	return defaultMaxTextureDimension2D
}

func readAdapterMetadata(fn *procs, adapter uintptr, wgpuVersion string, vkDrivers vulkanDriverTable) (adapterSnapshot, webgpu.AdapterInfo) {
	var native adapterInfo
	if fn.adapterGetInfo(adapter, &native) != statusSuccess {
		return adapterSnapshot{}, webgpu.AdapterInfo{WGPUVersion: wgpuVersion}
	}
	snap := adapterSnapshot{
		deviceName:  native.device.String(),
		driverName:  native.vendor.String(),
		description: native.description.String(),
		backendType: native.backendType,
		adapterType: native.adapterType,
		vendorID:    native.vendorID,
		deviceID:    native.deviceID,
	}
	fn.adapterInfoFreeMembers(native)

	vkDriverID, hasVK := vkDrivers.lookupDriverID(snap)
	typ, software, virtual := classifyAdapter(snap.backendType, snap.adapterType, snap.deviceName, snap.driverName, vkDriverID, hasVK)
	out := webgpu.AdapterInfo{
		Name:        snap.deviceName,
		Driver:      snap.driverName,
		Description: snap.description,
		Type:        typ,
		Software:    software,
		Virtual:     virtual,
		VendorID:    snap.vendorID,
		DeviceID:    snap.deviceID,
		WGPUVersion: wgpuVersion,
	}
	if snap.backendType < uint32(len(adapterBackends)) {
		out.Backend = adapterBackends[snap.backendType]
	}
	if fn.adapterGetLimits != nil {
		var limits wgpuLimits
		if fn.adapterGetLimits(adapter, &limits) == statusSuccess {
			out.MaxTextureDimension2D = limits.maxTextureDimension2D
		}
	}
	return snap, out
}

func probeSurfaceCompatibility(fn *procs, surface, adapter uintptr) (webgpu.TextureFormat, webgpu.AlphaMode, error) {
	var caps surfaceCapabilities
	if fn.surfaceGetCapabilities(surface, adapter, &caps) != statusSuccess {
		return 0, 0, errors.New("surface capabilities unavailable")
	}
	defer fn.surfaceCapsFreeMembers(caps)
	var chosen webgpu.TextureFormat
	formats := nativeU32Slice(caps.formats, caps.formatCount)
	for _, want := range []struct {
		raw uint32
		fmt webgpu.TextureFormat
	}{
		{formatBGRA8Unorm, webgpu.TextureFormatBGRA8Unorm},
		{formatRGBA8Unorm, webgpu.TextureFormatRGBA8Unorm},
	} {
		for _, f := range formats {
			if f == want.raw && chosen == 0 {
				chosen = want.fmt
			}
		}
	}
	if chosen == 0 {
		return 0, 0, fmt.Errorf("surface offers no BGRA8Unorm/RGBA8Unorm format (count %d)", caps.formatCount)
	}
	alpha := webgpu.AlphaModeAuto
	for _, m := range nativeU32Slice(caps.alphaModes, caps.alphaModeCount) {
		if m == alphaModeOpaque {
			alpha = webgpu.AlphaModeOpaque
		}
	}
	return chosen, alpha, nil
}

func preferredBackend() uint32 {
	switch runtime.GOOS {
	case "darwin":
		return backendMetal
	case "linux":
		return backendVulkan
	case "windows":
		// Every Windows 10+ system has D3D12, with the WARP software adapter
		// when there is no GPU; a Vulkan driver is not guaranteed.
		return backendD3D12
	}
	return backendUndefined
}

func preferredInstanceBackend() uint64 {
	switch runtime.GOOS {
	case "darwin":
		return instanceBackendMetal
	case "linux":
		return instanceBackendVulkan
	case "windows":
		return instanceBackendDX12
	}
	return instanceBackendAll
}

var adapterBackends = [...]webgpu.Backend{
	backendD3D12: webgpu.BackendD3D12, backendMetal: webgpu.BackendMetal, backendVulkan: webgpu.BackendVulkan,
}

// AdapterInfo describes the selected adapter.
func (c *Device) AdapterInfo() webgpu.AdapterInfo { return c.info }

// OpenReport returns the diagnostic snapshot captured when c was opened.
func (c *Device) OpenReport() *OpenReport { return c.report }

// WaylandDriver returns verified Wayland driver properties when opened for a
// Wayland surface, or nil otherwise.
func (c *Device) WaylandDriver() *WaylandDriverInfo { return c.waylandDriver }

// Fault returns the first validation error or device loss.
func (c *Device) Fault() error { return c.faults.get() }

// DeviceLost reports whether a recorded device error means the device is
// lost. wgpu-native reports a loss through the device-lost callback only for
// some operations (a failed queue write, for one, is reported as a
// validation error), so after another error it probes with one that does:
// creating a command encoder.
func (c *Device) DeviceLost() bool {
	if c.faults.get() == nil {
		return false
	}
	if !c.faults.deviceLost() {
		if enc := c.fn.deviceCreateEncoder(c.device, nil); enc != 0 {
			c.fn.encoderRelease(enc)
		}
	}
	return c.faults.deviceLost()
}

// createSurface creates a wgpu surface for a native target.
func (c *Device) createSurface(t platform.SurfaceTarget) (uintptr, error) {
	var s uintptr
	switch t.Kind {
	case platform.SurfaceMetalLayer:
		if t.MetalLayer == 0 {
			return 0, errors.New("gpu: nil CAMetalLayer")
		}
		src := surfaceSourceMetalLayer{chain: chainedStruct{sType: sTypeSurfaceSourceMetalLayer}, layer: t.MetalLayer}
		s = c.fn.instanceCreateSurface(c.instance, &surfaceDescriptor{nextInChain: unsafe.Pointer(&src)})
		runtime.KeepAlive(&src)
	case platform.SurfaceWayland:
		if t.WaylandDisplay == 0 || t.WaylandSurface == 0 {
			return 0, errors.New("gpu: nil Wayland display or surface")
		}
		src := surfaceSourceWaylandSurface{chain: chainedStruct{sType: sTypeSurfaceSourceWaylandSurface}, display: t.WaylandDisplay, surface: t.WaylandSurface}
		s = c.fn.instanceCreateSurface(c.instance, &surfaceDescriptor{nextInChain: unsafe.Pointer(&src)})
		runtime.KeepAlive(&src)
	case platform.SurfaceXlib:
		if t.XDisplay == 0 || t.XWindow == 0 {
			return 0, errors.New("gpu: nil X display or window")
		}
		src := surfaceSourceXlibWindow{chain: chainedStruct{sType: sTypeSurfaceSourceXlibWindow}, display: t.XDisplay, window: t.XWindow}
		s = c.fn.instanceCreateSurface(c.instance, &surfaceDescriptor{nextInChain: unsafe.Pointer(&src)})
		runtime.KeepAlive(&src)
	case platform.SurfaceWin32:
		if t.Win32Window == 0 {
			return 0, errors.New("gpu: nil HWND")
		}
		src := surfaceSourceWindowsHWND{chain: chainedStruct{sType: sTypeSurfaceSourceWindowsHWND}, hinstance: t.Win32Instance, hwnd: t.Win32Window}
		s = c.fn.instanceCreateSurface(c.instance, &surfaceDescriptor{nextInChain: unsafe.Pointer(&src)})
		runtime.KeepAlive(&src)
	default:
		return 0, fmt.Errorf("gpu: unsupported surface kind %d", t.Kind)
	}
	if s == 0 {
		return 0, errors.New("gpu: wgpuInstanceCreateSurface failed")
	}
	return s, nil
}

// CreateSurface creates a native surface for the platform target.
func (c *Device) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	surface, err := c.createSurface(target)
	if err != nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, err)
	}
	return webgpu.Surface(surface), nil
}

// WaitIdle waits for all submitted commands and queue writes.
func (c *Device) WaitIdle() {
	if c.device != 0 {
		c.fn.devicePoll(c.device, 1, nil)
	}
}

// Close releases the native device and retires its fault callbacks.
func (c *Device) Close() {
	c.closing = true
	if c.reading != nil {
		return
	} // done still borrows the mapped bytes
	// Retire the fault receiver first so the "destroyed" device-lost
	// notification fired by the release below is ignored.
	if c.token != 0 {
		receivers.Delete(c.token)
	}
	if c.queue != 0 {
		c.fn.queueRelease(c.queue)
	}
	if c.device != 0 {
		c.fn.deviceRelease(c.device)
	}
	if c.adapter != 0 {
		c.fn.adapterRelease(c.adapter)
	}
	if c.instance != 0 {
		c.fn.instanceRelease(c.instance)
	}

	c.instance, c.adapter, c.device, c.queue, c.token = 0, 0, 0, 0, 0
}

// DestroyForTest simulates a device loss for native integration tests and
// ambi_gpufault fault injection.
func (c *Device) DestroyForTest() error {
	symbol, err := librarySymbol(c.lib.handle, "wgpuDeviceDestroy")
	if err != nil {
		return err
	}
	var destroy func(uintptr)
	purego.RegisterFunc(&destroy, symbol)
	destroy(c.device)
	return nil
}
