//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func platformTarget(hwnd uintptr) platform.SurfaceTarget {
	return platform.SurfaceTarget{Kind: platform.SurfaceWin32, Win32Window: hwnd}
}

const (
	fakeSC1Base      uintptr = 0x5C10_0000
	fakeSC2Base      uintptr = 0x5C20_0000
	fakeTexBase      uintptr = 0x57E0_0000
	fakeWaitableBase uintptr = 0x5A10_0000
	fakeHWND1        uintptr = 0x0001_1001
	fakeHWND2        uintptr = 0x0001_1002
	hrEInvalidArg    uint32  = 0x80070057
	hrDXGIInvalid    uint32  = 0x887A0001
)

type fakeReleaseEvent struct {
	kind string
	ptr  uintptr
}

type fakeSurfaceRig struct {
	mu sync.Mutex

	nextID atomic.Uintptr

	sc1s      map[uintptr]int
	sc2s      map[uintptr]int
	waitables map[windows.Handle]int
	fakeTexs  map[uintptr]int
	realTexs  map[uintptr]bool

	releaseOrder       []fakeReleaseEvent
	createCalls        int
	mwaCalls           int
	resizeCalls        int
	presentCalls       int
	testCalls          int
	getBufCalls        int
	waitCalls          int
	lastUsage          uint32
	lastCreateBufCount uint32
	lastResizeBufCount uint32
	lastResizeW        uint32
	lastResizeH        uint32
	lastResizeFmt      uint32

	useRealBackbuf   bool
	d3dDev           uintptr
	unlockedCheckDev *Device
	strictUnlocked   bool

	onCreate     func(factory, dev, hwnd uintptr, desc *dxgiSwapChainDesc1, out *uintptr) uint32
	onMWA        func(factory, hwnd uintptr, flags uint32) uint32
	onQISC2      func(sc1 uintptr, iid *windows.GUID, out *uintptr) uint32
	onSetLat     func(sc2 uintptr, maxLatency uint32) uint32
	onGetWait    func(sc2 uintptr) uintptr
	onResize     func(sc uintptr, count, w, h, fmt, flags uint32) uint32
	onPresent    func(sc1 uintptr, syncInterval, flags uint32, params *dxgiPresentParameters) uint32
	onGetBuf     func(sc uintptr, idx uint32, iid *windows.GUID, out *uintptr) uint32
	onWait       func(handles []windows.Handle, timeoutMS uint32) (uint32, error)
	onReleaseCOM func(kind string, ptr uintptr)
	onWaitErr    atomic.Value
}

func (r *fakeSurfaceRig) attachDevice(dev *Device) {
	r.mu.Lock()
	r.d3dDev = dev.d3dDev
	r.unlockedCheckDev = dev
	r.mu.Unlock()
}

func (r *fakeSurfaceRig) hasAnyRelease() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.releaseOrder) > 0
}

func newFakeSurfaceRig() *fakeSurfaceRig {
	return &fakeSurfaceRig{
		sc1s:      make(map[uintptr]int),
		sc2s:      make(map[uintptr]int),
		waitables: make(map[windows.Handle]int),
		fakeTexs:  make(map[uintptr]int),
		realTexs:  make(map[uintptr]bool),
	}
}

func (r *fakeSurfaceRig) allocSC1() uintptr {
	id := r.nextID.Add(1)
	p := fakeSC1Base + id
	r.mu.Lock()
	r.sc1s[p]++
	r.mu.Unlock()
	return p
}

func (r *fakeSurfaceRig) allocSC2() uintptr {
	id := r.nextID.Add(1)
	p := fakeSC2Base + id
	r.mu.Lock()
	r.sc2s[p]++
	r.mu.Unlock()
	return p
}

func (r *fakeSurfaceRig) allocWaitable() windows.Handle {
	id := r.nextID.Add(1)
	h := windows.Handle(fakeWaitableBase + id)
	r.mu.Lock()
	r.waitables[h]++
	r.mu.Unlock()
	return h
}

func (r *fakeSurfaceRig) allocBackbuf() (uintptr, uint32) {
	if r.useRealBackbuf && r.d3dDev != 0 {
		td := d3d11Texture2DDesc{
			Width: 64, Height: 64, MipLevels: 1, ArraySize: 1,
			Format: dxgiFormatB8G8R8A8Unorm, SampleDesc: dxgiSampleDesc{Count: 1},
			Usage: d3d11UsageDefault, BindFlags: d3d11BindRenderTarget | d3d11BindShaderRes,
		}
		var tex uintptr
		hr := devCreateTexture2D(r.d3dDev, &td, nil, &tex)
		if int32(hr) < 0 || tex == 0 {
			return 0, hr
		}
		r.mu.Lock()
		r.realTexs[tex] = true
		r.mu.Unlock()
		return tex, 0
	}
	id := r.nextID.Add(1)
	p := fakeTexBase + id
	r.mu.Lock()
	r.fakeTexs[p]++
	r.mu.Unlock()
	return p, 0
}

func (r *fakeSurfaceRig) isFakeWaitable(h windows.Handle) bool {
	r.mu.Lock()
	_, ok := r.waitables[h]
	r.mu.Unlock()
	return ok
}

func (r *fakeSurfaceRig) hooks(extra *testRuntimeHooks) *testRuntimeHooks {
	h := &testRuntimeHooks{}
	if extra != nil {
		*h = *extra
	}
	baseWait := h.waitForMultiple
	h.createSwapChainHwnd = func(factory, dev, hwnd uintptr, desc *dxgiSwapChainDesc1, out *uintptr) uint32 {
		r.mu.Lock()
		r.createCalls++
		r.lastUsage = desc.BufferUsage
		r.lastCreateBufCount = desc.BufferCount
		if desc.BufferCount != 3 {
			r.onWaitErr.Store("CreateSwapChainForHwnd BufferCount must be 3")
		}
		cb := r.onCreate
		r.mu.Unlock()
		if cb != nil {
			return cb(factory, dev, hwnd, desc, out)
		}
		*out = r.allocSC1()
		return 0
	}
	h.makeWindowAssociation = func(factory, hwnd uintptr, flags uint32) uint32 {
		r.mu.Lock()
		r.mwaCalls++
		cb := r.onMWA
		r.mu.Unlock()
		if cb != nil {
			return cb(factory, hwnd, flags)
		}
		return 0
	}
	h.qiSwapChain2 = func(sc1 uintptr, iid *windows.GUID, out *uintptr) uint32 {
		r.mu.Lock()
		cb := r.onQISC2
		r.mu.Unlock()
		if cb != nil {
			return cb(sc1, iid, out)
		}
		*out = r.allocSC2()
		return 0
	}
	if h.qiSwapChain3 == nil {
		// Legacy SDR fixtures use a fake swapchain without IDXGISwapChain3.
		h.qiSwapChain3 = func(uintptr, *windows.GUID, *uintptr) uint32 { return 0x80004002 } // E_NOINTERFACE
	}
	h.setMaxFrameLatency = func(sc2 uintptr, maxLatency uint32) uint32 {
		r.mu.Lock()
		cb := r.onSetLat
		r.mu.Unlock()
		if cb != nil {
			return cb(sc2, maxLatency)
		}
		return 0
	}
	h.getWaitableObj = func(sc2 uintptr) uintptr {
		r.mu.Lock()
		cb := r.onGetWait
		r.mu.Unlock()
		if cb != nil {
			return cb(sc2)
		}
		return uintptr(r.allocWaitable())
	}
	h.resizeBuffers = func(sc uintptr, count, w, ht, fmt, flags uint32) uint32 {
		r.mu.Lock()
		r.resizeCalls++
		r.lastResizeBufCount = count
		r.lastResizeW, r.lastResizeH, r.lastResizeFmt = w, ht, fmt
		if count != 3 {
			r.onWaitErr.Store("ResizeBuffers bufferCount must be 3")
		}
		cb := r.onResize
		r.mu.Unlock()
		if cb != nil {
			return cb(sc, count, w, ht, fmt, flags)
		}
		return 0
	}
	h.present1 = func(sc1 uintptr, syncInterval, flags uint32, params *dxgiPresentParameters) uint32 {
		r.mu.Lock()
		if flags&dxgiPresentTest != 0 {
			r.testCalls++
		} else {
			r.presentCalls++
		}
		cb := r.onPresent
		r.mu.Unlock()
		if cb != nil {
			return cb(sc1, syncInterval, flags, params)
		}
		return 0
	}
	h.getBuffer = func(sc uintptr, idx uint32, iid *windows.GUID, out *uintptr) uint32 {
		r.mu.Lock()
		r.getBufCalls++
		cb := r.onGetBuf
		r.mu.Unlock()
		if cb != nil {
			return cb(sc, idx, iid, out)
		}
		p, hr := r.allocBackbuf()
		*out = p
		return hr
	}
	h.waitForMultiple = func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
		if len(handles) == 3 && r.isFakeWaitable(handles[2]) {
			r.mu.Lock()
			r.waitCalls++
			cb := r.onWait
			dev := r.unlockedCheckDev
			r.mu.Unlock()
			if dev != nil && (handles[0] != dev.waiter.stopEvent || handles[1] != dev.waiter.removedEvent) {
				r.onWaitErr.Store("surface wait handles must be [stopEvent, removedEvent, waitableObj]")
			}
			if cb != nil {
				return cb(handles, timeoutMS)
			}
			return waitObject0 + 2, nil
		}
		if baseWait != nil {
			return baseWait(handles, timeoutMS)
		}
		return windows.WaitForMultipleObjects(handles, false, timeoutMS)
	}
	assertUnlocked := func(dev *Device, strict bool, kind string) {
		if dev == nil || !strict {
			return
		}
		if !dev.mu.TryLock() {
			panic("d3d11native: swapchain-owned COM released while holding d.mu: " + kind)
		}
		dev.mu.Unlock()
	}
	h.releaseCOM = func(ptr uintptr) {
		r.mu.Lock()
		dev := r.unlockedCheckDev
		strict := r.strictUnlocked
		cb := r.onReleaseCOM
		if _, ok := r.sc1s[ptr]; ok {
			r.sc1s[ptr]--
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "sc1", ptr: ptr})
			r.mu.Unlock()
			assertUnlocked(dev, strict, "sc1")
			if cb != nil {
				cb("sc1", ptr)
			}
			return
		}
		if _, ok := r.sc2s[ptr]; ok {
			r.sc2s[ptr]--
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "sc2", ptr: ptr})
			r.mu.Unlock()
			assertUnlocked(dev, strict, "sc2")
			if cb != nil {
				cb("sc2", ptr)
			}
			return
		}
		if _, ok := r.fakeTexs[ptr]; ok {
			r.fakeTexs[ptr]--
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "tex", ptr: ptr})
			r.mu.Unlock()
			assertUnlocked(dev, strict, "tex")
			if cb != nil {
				cb("tex", ptr)
			}
			return
		}
		if r.realTexs[ptr] {
			delete(r.realTexs, ptr)
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "real_tex", ptr: ptr})
			r.mu.Unlock()
			assertUnlocked(dev, strict, "real_tex")
			if cb != nil {
				cb("real_tex", ptr)
			}
			comRelease(ptr)
			return
		}
		r.mu.Unlock()
		comRelease(ptr)
	}
	h.closeHandle = func(handle windows.Handle) error {
		r.mu.Lock()
		if _, ok := r.waitables[handle]; ok {
			r.waitables[handle]--
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "waitable", ptr: uintptr(handle)})
			r.mu.Unlock()
			return nil
		}
		r.mu.Unlock()
		return windows.CloseHandle(handle)
	}
	return h
}

func (r *fakeSurfaceRig) assertZeroLeaks(t *testing.T) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for p, c := range r.sc1s {
		if c != 0 {
			t.Fatalf("sc1 %#x leaked/double-released: remaining=%d", p, c)
		}
	}
	for p, c := range r.sc2s {
		if c != 0 {
			t.Fatalf("sc2 %#x leaked/double-released: remaining=%d", p, c)
		}
	}
	for h, c := range r.waitables {
		if c != 0 {
			t.Fatalf("waitable %#x leaked/double-released: remaining=%d", h, c)
		}
	}
	for p, c := range r.fakeTexs {
		if c != 0 {
			t.Fatalf("fakeTex %#x leaked/double-released: remaining=%d", p, c)
		}
	}
	if len(r.realTexs) != 0 {
		t.Fatalf("realTexs leaked: %d remaining", len(r.realTexs))
	}
	if msg, ok := r.onWaitErr.Load().(string); ok && msg != "" {
		t.Fatal(msg)
	}
}

func defaultSurfaceCfg(w, h uint32) webgpu.SurfaceConfiguration {
	return webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatBGRA8Unorm,
		Usage:     webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Width:     w,
		Height:    h,
		AlphaMode: webgpu.AlphaModeOpaque,
	}
}

func TestD3D11SurfaceUnitSkipPresentReleaseAndTokenPreservation(t *testing.T) {
	rig := newFakeSurfaceRig()
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
	rig.d3dDev = dev.d3dDev
	rig.useRealBackbuf = true

	surf, err := dev.CreateSurface(platformTarget(fakeHWND1))
	if err != nil {
		t.Fatalf("CreateSurface: %v", err)
	}
	dev.ConfigureSurface(surf, defaultSurfaceCfg(64, 64))
	if ferr := dev.Fault(); ferr != nil {
		t.Fatalf("ConfigureSurface fault: %v", ferr)
	}

	tex1, st := dev.CurrentTexture(surf)
	if st != webgpu.SurfaceStatusOptimal || tex1 == 0 {
		t.Fatalf("first CurrentTexture = (%d, %v)", tex1, st)
	}
	// Verify immediate WriteTexture on an active swapchain texture advances bundle.lastSubmitSeq.
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex1}, []byte{1, 2, 3, 4}, webgpu.TextureDataLayout{BytesPerRow: 4}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	dev.mu.Lock()
	txRes := dev.handles[uint64(tex1)].(*textureRes)
	bSeq := txRes.swapchain.lastSubmitSeq
	dev.mu.Unlock()
	if bSeq == 0 {
		t.Fatal("WriteTexture on active swapchain texture did not advance bundle.lastSubmitSeq")
	}
	view1 := dev.CreateTextureView(tex1)
	if view1 == 0 {
		t.Fatalf("CreateTextureView failed: %v", dev.Fault())
	}
	// Skip Present and release the swapchain texture directly; token must stay held
	// and tex.refs must not double-decrement when view1 is released afterward.
	dev.ReleaseTexture(tex1)
	dev.ReleaseTexture(tex1) // stale second release must be a no-op
	dev.ReleaseTextureView(view1)

	rig.mu.Lock()
	waitsBefore := rig.waitCalls
	rig.mu.Unlock()

	tex2, st := dev.CurrentTexture(surf)
	if st != webgpu.SurfaceStatusOptimal || tex2 == 0 {
		t.Fatalf("second CurrentTexture after skipped Present = (%d, %v)", tex2, st)
	}
	rig.mu.Lock()
	waitsAfter := rig.waitCalls
	rig.mu.Unlock()
	if waitsAfter != waitsBefore {
		t.Fatalf("expected waitableTokenHeld=true to skip wait; waits %d -> %d", waitsBefore, waitsAfter)
	}
	if st := dev.Present(surf); st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present = %v, want Optimal", st)
	}
	// After Present S_OK, token is released so next CurrentTexture waits again.
	tex3, st := dev.CurrentTexture(surf)
	if st != webgpu.SurfaceStatusOptimal || tex3 == 0 {
		t.Fatalf("third CurrentTexture = (%d, %v)", tex3, st)
	}
	rig.mu.Lock()
	waitsThird := rig.waitCalls
	rig.mu.Unlock()
	if waitsThird != waitsAfter+1 {
		t.Fatalf("expected wait after Present S_OK; waits %d -> %d", waitsAfter, waitsThird)
	}
	dev.ReleaseTexture(tex3)
	dev.ReleaseSurface(surf)
	dev.Close()
	rig.assertZeroLeaks(t)
}

func TestD3D11SurfaceUnitViewReleaseOrdersZeroDoubleRelease(t *testing.T) {
	for _, mode := range []string{"present_then_release_view", "release_view_then_present", "release_tex_then_release_view"} {
		t.Run(mode, func(t *testing.T) {
			rig := newFakeSurfaceRig()
			dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
			rig.d3dDev = dev.d3dDev
			rig.useRealBackbuf = true

			surf, err := dev.CreateSurface(platformTarget(fakeHWND1))
			if err != nil {
				t.Fatalf("CreateSurface: %v", err)
			}
			dev.ConfigureSurface(surf, defaultSurfaceCfg(64, 64))
			tex, st := dev.CurrentTexture(surf)
			if st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("CurrentTexture: %v", st)
			}
			view := dev.CreateTextureView(tex)
			if view == 0 {
				t.Fatalf("CreateTextureView: %v", dev.Fault())
			}
			switch mode {
			case "present_then_release_view":
				if got := dev.Present(surf); got != webgpu.SurfaceStatusOptimal {
					t.Fatalf("Present: %v", got)
				}
				dev.ReleaseTextureView(view)
			case "release_view_then_present":
				dev.ReleaseTextureView(view)
				if got := dev.Present(surf); got != webgpu.SurfaceStatusOptimal {
					t.Fatalf("Present: %v", got)
				}
			case "release_tex_then_release_view":
				dev.ReleaseTexture(tex)
				dev.ReleaseTextureView(view)
			}
			if ferr := dev.Fault(); ferr != nil {
				t.Fatalf("unexpected fault: %v", ferr)
			}
			dev.ReleaseSurface(surf)
			dev.Close()
			rig.assertZeroLeaks(t)
		})
	}
}

func TestD3D11SurfaceUnitTombstoneAllPathsAndCrossSurfaceReject(t *testing.T) {
	rig := newFakeSurfaceRig()
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
	rig.d3dDev = dev.d3dDev
	rig.useRealBackbuf = true

	s1, _ := dev.CreateSurface(platformTarget(fakeHWND1))
	s2, _ := dev.CreateSurface(platformTarget(fakeHWND2))
	dev.ConfigureSurface(s1, defaultSurfaceCfg(64, 64))
	dev.ConfigureSurface(s2, defaultSurfaceCfg(64, 64))

	t1, st := dev.CurrentTexture(s1)
	if st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture(s1): %v", st)
	}
	t2, st := dev.CurrentTexture(s2)
	if st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture(s2): %v", st)
	}
	v1 := dev.CreateTextureView(t1)
	v2 := dev.CreateTextureView(t2)
	bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat}},
	})
	bg1 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: v1}},
	})
	if bg1 == 0 {
		t.Fatalf("CreateBindGroup(v1) failed: %v", dev.Fault())
	}

	// Cross-surface Submit must fail cleanly before detaching.
	encCross := dev.CreateCommandEncoder()
	p1 := dev.BeginRenderPass(encCross, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: v1, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.EndRenderPass(p1)
	p2 := dev.BeginRenderPass(encCross, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: v2, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.EndRenderPass(p2)
	cmdCross := dev.Finish(encCross)
	dev.Submit(cmdCross)
	if dev.Fault() == nil {
		t.Fatal("expected Fault on cross-surface Submit")
	}

	// Fresh device for detached tombstone checks across every recording/write/bind entry.
	dev2, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
	rig.d3dDev = dev2.d3dDev
	sa, _ := dev2.CreateSurface(platformTarget(fakeHWND1))
	dev2.ConfigureSurface(sa, defaultSurfaceCfg(64, 64))
	ta, _ := dev2.CurrentTexture(sa)
	va := dev2.CreateTextureView(ta)
	bgl2 := dev2.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat}},
	})
	bga := dev2.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl2, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: va}},
	})
	offscreen := dev2.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 64, Height: 64, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatBGRA8Unorm,
	})
	offView := dev2.CreateTextureView(offscreen)
	rb := dev2.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 64 * 4})

	// Record a command buffer using va, then detach ta via Present so Submit rejects tombstone.
	encLate := dev2.CreateCommandEncoder()
	pLate := dev2.BeginRenderPass(encLate, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: va, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev2.EndRenderPass(pLate)
	cmdLate := dev2.Finish(encLate)

	if st := dev2.Present(sa); st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present(sa): %v", st)
	}

	// Verify SetBindGroup rejects detached view inside a live bind group (even before fault latches).
	encBG := dev2.CreateCommandEncoder()
	pBG := dev2.BeginRenderPass(encBG, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: offView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev2.SetBindGroup(pBG, 0, bga)
	if dev2.Fault() == nil {
		t.Fatal("expected SetBindGroup to reject detached swapchain view")
	}
	dev2.EndRenderPass(pBG)
	dev2.ReleaseCommandEncoder(encBG)

	// Verify other tombstone entry points on separate fresh devices so each branch executes.
	tombCases := []struct {
		name   string
		wantOp string
	}{
		{"CreateBindGroup", "invalid SRV texture view"},
		{"WriteTexture", "WriteTexture"},
		{"CreateTextureView", "CreateTextureView"},
		{"BeginRenderPass", "BeginRenderPass"},
		{"SetPipeline", "SetPipeline"},
		{"Draw", "Draw"},
		{"CopyTexToTex", "CopyTextureToTexture"},
		{"CopyTexToBuf", "CopyTextureToBuffer"},
		{"Submit", "Submit"},
	}
	for _, tc := range tombCases {
		name := tc.name
		t.Run("tombstone_"+name, func(t *testing.T) {
			localRig := newFakeSurfaceRig()
			localRig.useRealBackbuf = true
			localRig.strictUnlocked = true
			d, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, localRig.hooks(nil))
			localRig.attachDevice(d)
			s, _ := d.CreateSurface(platformTarget(fakeHWND1))
			d.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
			tx, _ := d.CurrentTexture(s)
			vw := d.CreateTextureView(tx)
			bgLayout := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
				EntryCount: 1,
				Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat}},
			})
			off := d.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
				Size:   webgpu.Extent3D{Width: 64, Height: 64, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatBGRA8Unorm,
			})
			buf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 64 * 4})

			var preCmd webgpu.CommandBuffer
			if name == "Submit" {
				enc := d.CreateCommandEncoder()
				p := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				d.EndRenderPass(p)
				preCmd = d.Finish(enc)
			}
			if name == "CreateBindGroup" {
				d.mu.Lock()
				v, ok := d.lookupTextureViewLocked(vw)
				hasSRV := ok && v.srv != 0
				d.mu.Unlock()
				if !hasSRV {
					t.Fatal("expected valid SRV before Present for tombstone_CreateBindGroup")
				}
			}
			// Keep handle in table for WriteTexture/CreateTextureView/Copy* by simulating detach directly.
			// SetPipeline and Draw must create a valid render pass BEFORE Present detaches vw.
			switch name {
			case "WriteTexture", "CreateTextureView", "CopyTexToTex", "CopyTexToBuf":
				d.mu.Lock()
				if res, ok := d.lookupTextureLocked(tx); ok {
					res.detached = true
				}
				d.mu.Unlock()
			case "SetPipeline", "Draw":
				// Handled inside switch after creating valid pass.
			default:
				_ = d.Present(s)
			}

			switch name {
			case "CreateBindGroup":
				d.mu.Lock()
				if v, ok := d.lookupTextureViewLocked(vw); !ok || !v.detached {
					d.mu.Unlock()
					t.Fatalf("expected detached view before CreateBindGroup: ok=%v", ok)
				}
				d.mu.Unlock()
				if h := d.CreateBindGroup(webgpu.BindGroupDescriptor{
					Layout: bgLayout, EntryCount: 1,
					Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: vw}},
				}); h != 0 {
					t.Fatal("CreateBindGroup accepted detached view")
				}
			case "WriteTexture":
				d.WriteTexture(webgpu.TextureCopy{Texture: tx}, []byte{1, 2, 3, 4}, webgpu.TextureDataLayout{BytesPerRow: 4}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			case "CreateTextureView":
				if h := d.CreateTextureView(tx); h != 0 {
					t.Fatal("CreateTextureView accepted detached texture")
				}
			case "BeginRenderPass":
				enc := d.CreateCommandEncoder()
				if p := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				}); p != 0 {
					t.Fatal("BeginRenderPass accepted detached view")
				}
				d.ReleaseCommandEncoder(enc)
			case "SetPipeline":
				d.mu.Lock()
				pipe := webgpu.RenderPipeline(d.insertHandleLocked(&renderPipelineRes{format: webgpu.TextureFormatBGRA8Unorm, refs: 1}))
				d.mu.Unlock()
				enc := d.CreateCommandEncoder()
				p := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				if p == 0 || d.Fault() != nil {
					t.Fatalf("BeginRenderPass before Present failed: p=%d fault=%v", p, d.Fault())
				}
				if st := d.Present(s); st != webgpu.SurfaceStatusOptimal {
					t.Fatalf("Present before SetPipeline = %v", st)
				}
				d.SetPipeline(p, pipe)
				d.EndRenderPass(p)
				d.ReleaseCommandEncoder(enc)
				d.ReleaseRenderPipeline(pipe)
			case "Draw":
				d.mu.Lock()
				pipe := webgpu.RenderPipeline(d.insertHandleLocked(&renderPipelineRes{format: webgpu.TextureFormatBGRA8Unorm, refs: 1}))
				d.mu.Unlock()
				enc := d.CreateCommandEncoder()
				p := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				if p == 0 || d.Fault() != nil {
					t.Fatalf("BeginRenderPass before Draw failed: p=%d fault=%v", p, d.Fault())
				}
				d.SetPipeline(p, pipe)
				if d.Fault() != nil {
					t.Fatalf("SetPipeline before Present failed: %v", d.Fault())
				}
				if st := d.Present(s); st != webgpu.SurfaceStatusOptimal {
					t.Fatalf("Present before Draw = %v", st)
				}
				d.Draw(p, 6, 1, 0, 0)
				d.EndRenderPass(p)
				d.ReleaseCommandEncoder(enc)
				d.ReleaseRenderPipeline(pipe)
			case "CopyTexToTex":
				enc := d.CreateCommandEncoder()
				d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: tx}, webgpu.TextureCopy{Texture: off}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
				d.ReleaseCommandEncoder(enc)
			case "CopyTexToBuf":
				enc := d.CreateCommandEncoder()
				d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tx}, webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
				d.ReleaseCommandEncoder(enc)
			case "Submit":
				d.Submit(preCmd)
			}
			if d.Fault() == nil || !strings.Contains(d.Fault().Error(), tc.wantOp) {
				t.Fatalf("expected Fault() containing %q for tombstone path %s, got %v", tc.wantOp, name, d.Fault())
			}
			d.ReleaseTextureView(vw)
			d.ReleaseCommandBuffer(preCmd)
			d.Close()
			localRig.assertZeroLeaks(t)
		})
	}

	dev2.ReleaseCommandBuffer(cmdLate)
	dev2.ReleaseBindGroup(bga)
	dev2.ReleaseBindGroupLayout(bgl2)
	dev2.ReleaseTextureView(va)
	dev2.ReleaseTextureView(offView)
	dev2.ReleaseTexture(offscreen)
	dev2.ReleaseBuffer(rb)
	dev2.Close()

	dev.ReleaseCommandBuffer(cmdCross)
	dev.ReleaseBindGroup(bg1)
	dev.ReleaseBindGroupLayout(bgl)
	dev.ReleaseTextureView(v1)
	dev.ReleaseTextureView(v2)
	dev.Close()
	rig.assertZeroLeaks(t)
}

func TestD3D11SurfaceUnitReentryAndStaleCreateRelease(t *testing.T) {
	t.Run("present_reentry_configure_keeps_outdated", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		_, _ = dev.CurrentTexture(s)

		rig.onPresent = func(_ uintptr, _, _ uint32, _ *dxgiPresentParameters) uint32 {
			dev.ConfigureSurface(s, defaultSurfaceCfg(128, 96))
			return 0
		}
		if st := dev.Present(s); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present = %v, want Optimal", st)
		}
		// Reentrant ConfigureSurface during Present must leave outdated=true and avoid ResizeBuffers.
		if rig.resizeCalls != 0 {
			t.Fatalf("reentrant ConfigureSurface unexpectedly invoked ResizeBuffers (%d)", rig.resizeCalls)
		}
		if _, st := dev.CurrentTexture(s); st != webgpu.SurfaceStatusOutdated {
			t.Fatalf("CurrentTexture after reentrant ConfigureSurface = %v, want Outdated", st)
		}
		rig.onPresent = nil
		dev.ConfigureSurface(s, defaultSurfaceCfg(128, 96))
		if rig.resizeCalls != 1 {
			t.Fatalf("expected 1 ResizeBuffers call after unwind, got %d", rig.resizeCalls)
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("present_double_reentry_unconfigure_then_configure", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		_, _ = dev.CurrentTexture(s)

		rig.onPresent = func(_ uintptr, _, _ uint32, _ *dxgiPresentParameters) uint32 {
			dev.UnconfigureSurface(s)
			dev.ConfigureSurface(s, defaultSurfaceCfg(80, 80))
			return 0
		}
		if st := dev.Present(s); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present = %v, want Optimal", st)
		}
		dev.mu.Lock()
		res := dev.handles[uint64(s)].(*surfaceRes)
		retiring := res.retiringBundles
		outdated := res.outdated
		hasBundle := res.bundle != nil
		dev.mu.Unlock()
		if retiring != 0 || !outdated || hasBundle {
			t.Fatalf("unexpected post-double-reentry state: retiring=%d outdated=%v hasBundle=%v", retiring, outdated, hasBundle)
		}
		rig.onPresent = nil
		dev.ConfigureSurface(s, defaultSurfaceCfg(80, 80))
		if rig.createCalls != 2 {
			t.Fatalf("expected fresh swapchain creation after double reentry, createCalls=%d", rig.createCalls)
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("present_reentry_release_surface", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		_, _ = dev.CurrentTexture(s)

		rig.onPresent = func(_ uintptr, _, _ uint32, _ *dxgiPresentParameters) uint32 {
			dev.ReleaseSurface(s)
			return 0
		}
		_ = dev.Present(s)
		dev.mu.Lock()
		_, stillPresent := dev.handles[uint64(s)]
		dev.mu.Unlock()
		if stillPresent {
			t.Fatal("released surface still present in d.handles")
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("create_swapchain_reentry_discards_stale_bundle", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		rig.onCreate = func(_, _, _ uintptr, _ *dxgiSwapChainDesc1, out *uintptr) uint32 {
			*out = rig.allocSC1()
			dev.ReleaseSurface(s)
			return 0
		}
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		// Newly created stale bundle must already be released before ConfigureSurface returned.
		rig.assertZeroLeaks(t)
		dev.Close()
	})
}

func TestD3D11SurfaceUnitUsageRebuildResizeDrainFaultedAndIsolation(t *testing.T) {
	t.Run("usage_change_rebuilds_instead_of_resize", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		cfg := defaultSurfaceCfg(64, 64)
		dev.ConfigureSurface(s, cfg)
		cfg.Usage = webgpu.TextureUsageRenderAttachment
		dev.ConfigureSurface(s, cfg)
		if rig.resizeCalls != 0 || rig.createCalls != 2 {
			t.Fatalf("expected rebuild on Usage change: create=%d resize=%d", rig.createCalls, rig.resizeCalls)
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("resize_closes_admission_before_drain", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var gate atomic.Bool
		var relOnce sync.Once
		openGate := func() {
			relOnce.Do(func() {
				gate.Store(false)
				close(release)
			})
		}
		defer openGate()
		var fenceEv atomic.Uintptr
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(&testRuntimeHooks{
			fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
				fenceEv.Store(ev)
				return fenceSetEventOnCompletion(fence, val, ev)
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && gate.Load() {
					select {
					case entered <- struct{}{}:
					default:
					}
					<-release
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		}))
		rig.d3dDev = dev.d3dDev
		rig.useRealBackbuf = true
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		tx, _ := dev.CurrentTexture(s)
		vw := dev.CreateTextureView(tx)

		gate.Store(true)
		enc := dev.CreateCommandEncoder()
		p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.EndRenderPass(p)
		cmd := dev.Finish(enc)
		dev.Submit(cmd)
		<-entered

		resizeDone := make(chan struct{})
		go func() {
			dev.ConfigureSurface(s, defaultSurfaceCfg(128, 128))
			close(resizeDone)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			dev.mu.Lock()
			res := dev.handles[uint64(s)].(*surfaceRes)
			retiring := res.bundle != nil && res.bundle.retiring
			dev.mu.Unlock()
			if retiring {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("resize did not mark bundle.retiring before drain")
			}
			time.Sleep(time.Millisecond)
		}
		// Concurrent WriteTexture while resize waits must be rejected (no higher seq published).
		dev.WriteTexture(webgpu.TextureCopy{Texture: tx}, []byte{1, 2, 3, 4}, webgpu.TextureDataLayout{BytesPerRow: 4}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		if dev.Fault() == nil {
			t.Fatal("expected WriteTexture rejection while bundle is retiring for resize")
		}
		openGate()
		<-resizeDone
		dev.ReleaseTextureView(vw)
		dev.ReleaseCommandBuffer(cmd)
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("health_faulted_immediate_pending_release_drains", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 16})
		dev.WriteBuffer(vb, 0, []byte{1, 2, 3, 4})
		dev.recordFault(errors.New("synthetic non-fatal fault"))
		if dev.DeviceLost() || !dev.immediatePending {
			t.Fatalf("expected healthFaulted with immediatePending=true, lost=%v imm=%v", dev.DeviceLost(), dev.immediatePending)
		}
		dev.ReleaseSurface(s)
		if dev.immediatePending {
			t.Fatal("ReleaseSurface on healthFaulted device did not drain immediatePending")
		}
		dev.ReleaseBuffer(vb)
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("destroyed_hwnd_isolates_to_single_surface_lost_monotonic", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		sBad, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		sGood, _ := dev.CreateSurface(platformTarget(fakeHWND2))
		dev.ConfigureSurface(sBad, defaultSurfaceCfg(64, 64))
		dev.ConfigureSurface(sGood, defaultSurfaceCfg(64, 64))

		_, _ = dev.CurrentTexture(sBad)
		rig.onPresent = func(_ uintptr, _, _ uint32, _ *dxgiPresentParameters) uint32 {
			return hrDXGIInvalid
		}
		if st := dev.Present(sBad); st != webgpu.SurfaceStatusOutdated {
			t.Fatalf("Present on destroyed HWND = %v, want Outdated", st)
		}
		if dev.Fault() != nil {
			t.Fatalf("single-window Present failure poisoned Device.Fault: %v", dev.Fault())
		}
		rig.onResize = func(_ uintptr, _, _, _, _, _ uint32) uint32 {
			return hrEInvalidArg
		}
		dev.ConfigureSurface(sBad, defaultSurfaceCfg(96, 96))
		if dev.Fault() != nil || dev.DeviceLost() {
			t.Fatalf("single-window ResizeBuffers failure poisoned Device: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}
		if caps := dev.SurfaceCapabilities(sBad); caps.Formats != nil {
			t.Fatalf("lost surface returned non-nil capabilities: %+v", caps)
		}
		// Terminal monotonic short-circuit: subsequent ConfigureSurface must not invoke DXGI.
		prevCreate, prevResize := rig.createCalls, rig.resizeCalls
		dev.ConfigureSurface(sBad, defaultSurfaceCfg(64, 64))
		if rig.createCalls != prevCreate || rig.resizeCalls != prevResize {
			t.Fatal("lost surface did not short-circuit ConfigureSurface")
		}
		if _, st := dev.CurrentTexture(sBad); st != webgpu.SurfaceStatusLost {
			t.Fatalf("CurrentTexture(sBad) = %v, want Lost", st)
		}

		// Healthy second window on the same Device continues presenting cleanly.
		rig.onPresent = nil
		rig.onResize = nil
		tx, st := dev.CurrentTexture(sGood)
		if st != webgpu.SurfaceStatusOptimal || tx == 0 {
			t.Fatalf("CurrentTexture(sGood) = (%d, %v)", tx, st)
		}
		if st := dev.Present(sGood); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present(sGood) = %v, want Optimal", st)
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})
}

func TestD3D11SurfaceUnitOcclusionWaitableZeroAndCloseOrdering(t *testing.T) {
	t.Run("occluded_and_present_test_transitions", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		_, _ = dev.CurrentTexture(s)

		rig.onPresent = func(_ uintptr, _, flags uint32, _ *dxgiPresentParameters) uint32 {
			return dxgiStatusOccluded
		}
		if st := dev.Present(s); st != webgpu.SurfaceStatusOccluded {
			t.Fatalf("Present = %v, want Occluded", st)
		}
		if _, st := dev.CurrentTexture(s); st != webgpu.SurfaceStatusOccluded {
			t.Fatalf("CurrentTexture while occluded = %v, want Occluded", st)
		}
		if rig.testCalls != 1 {
			t.Fatalf("expected 1 DXGI_PRESENT_TEST probe, got %d", rig.testCalls)
		}
		// Recover on S_OK from DXGI_PRESENT_TEST.
		rig.onPresent = func(_ uintptr, _, flags uint32, _ *dxgiPresentParameters) uint32 {
			if flags&dxgiPresentTest != 0 {
				return 0
			}
			return dxgiStatusOccluded
		}
		tx, st := dev.CurrentTexture(s)
		if st != webgpu.SurfaceStatusOptimal || tx == 0 {
			t.Fatalf("CurrentTexture after occlusion cleared = (%d, %v)", tx, st)
		}
		// Non-device-lost error on DXGI_PRESENT_TEST marks Outdated without faulting device.
		_ = dev.Present(s)
		rig.onPresent = func(_ uintptr, _, flags uint32, _ *dxgiPresentParameters) uint32 {
			return hrDXGIInvalid
		}
		if _, st := dev.CurrentTexture(s); st != webgpu.SurfaceStatusOutdated || dev.Fault() != nil {
			t.Fatalf("DXGI_PRESENT_TEST error = (%v, fault=%v), want (Outdated, nil)", st, dev.Fault())
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("waitable_zero_rejected_without_poisoning_device", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		rig.onGetWait = func(_ uintptr) uintptr { return 0 }
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		if dev.Fault() != nil || dev.DeviceLost() {
			t.Fatalf("waitable==0 poisoned shared device: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}
		if _, st := dev.CurrentTexture(s); st != webgpu.SurfaceStatusLost {
			t.Fatalf("CurrentTexture after waitable==0 = %v, want Lost", st)
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("close_awaiting_reads_and_backbuf_before_swapchain_order", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		_, _ = dev.CurrentTexture(s)

		rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 16})
		closeDone := make(chan struct{})
		var callbackState deviceCloseState
		dev.MapRead(rb, 0, 16, func(_ []byte, err error) {
			if err != nil {
				t.Errorf("MapRead callback err = %v", err)
			}
			go func() {
				dev.Close()
				close(closeDone)
			}()
			deadline := time.Now().Add(2 * time.Second)
			for {
				callbackState = deviceCloseState(dev.closeState.Load())
				if callbackState == deviceClosingAwaitingReads {
					break
				}
				if time.Now().After(deadline) {
					t.Errorf("Close did not enter deviceClosingAwaitingReads; last=%d", callbackState)
					break
				}
				time.Sleep(time.Millisecond)
			}
		})
		<-closeDone
		if callbackState != deviceClosingAwaitingReads {
			t.Fatalf("expected deviceClosingAwaitingReads during active MapRead, got %d", callbackState)
		}
		// Verify release ordering: tex before waitable/sc2/sc1.
		rig.mu.Lock()
		texIdx, scIdx := -1, -1
		for i, ev := range rig.releaseOrder {
			if ev.kind == "tex" && texIdx == -1 {
				texIdx = i
			}
			if (ev.kind == "waitable" || ev.kind == "sc2" || ev.kind == "sc1") && scIdx == -1 {
				scIdx = i
			}
		}
		rig.mu.Unlock()
		if texIdx == -1 || scIdx == -1 || texIdx >= scIdx {
			t.Fatalf("expected backbuffer release before swapchain release: texIdx=%d scIdx=%d order=%v", texIdx, scIdx, rig.releaseOrder)
		}
		rig.assertZeroLeaks(t)
	})

	t.Run("close_waits_for_inflight_surface_wait_and_preserves_token_on_gen_change", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))

		rig.onWait = func(_ []windows.Handle, _ uint32) (uint32, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			return waitObject0 + 2, nil
		}
		resCh := make(chan webgpu.SurfaceStatus, 1)
		go func() {
			_, st := dev.CurrentTexture(s)
			resCh <- st
		}()
		<-entered
		// Mutate configGen while wait is in flight; returned token must remain held.
		dev.ConfigureSurface(s, defaultSurfaceCfg(128, 128))
		close(release)
		if st := <-resCh; st != webgpu.SurfaceStatusOutdated {
			t.Fatalf("CurrentTexture after gen change during wait = %v, want Outdated", st)
		}
		dev.mu.Lock()
		res := dev.handles[uint64(s)].(*surfaceRes)
		held := res.bundle != nil && res.bundle.waitableTokenHeld
		dev.mu.Unlock()
		if !held {
			t.Fatal("expected waitableTokenHeld=true after WAIT_OBJECT_0+2 even on configGen change")
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("validation_errors_and_wait_removed_event", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		if _, err := dev.CreateSurface(platformTarget(0)); err == nil {
			t.Fatal("expected error for zero HWND")
		}
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		bad := defaultSurfaceCfg(0, 64)
		dev.ConfigureSurface(s, bad)
		if dev.Fault() == nil {
			t.Fatal("expected Fault on zero-width ConfigureSurface")
		}
		dev.Close()

		dev2, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s2, _ := dev2.CreateSurface(platformTarget(fakeHWND1))
		dev2.ConfigureSurface(s2, defaultSurfaceCfg(64, 64))
		rig.onWait = func(_ []windows.Handle, _ uint32) (uint32, error) {
			return waitObject0 + 1, nil
		}
		if _, st := dev2.CurrentTexture(s2); st != webgpu.SurfaceStatusLost || !dev2.DeviceLost() {
			t.Fatalf("expected Lost on removedEvent, got st=%v lost=%v", st, dev2.DeviceLost())
		}
		dev2.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("invalid_config_matrix_and_dxgi_lost_errors", func(t *testing.T) {
		badCfgs := []webgpu.SurfaceConfiguration{
			{Format: webgpu.TextureFormatR8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 64, AlphaMode: webgpu.AlphaModeOpaque},
			{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageTextureBinding, Width: 64, Height: 64, AlphaMode: webgpu.AlphaModeOpaque},
			{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 64, AlphaMode: webgpu.AlphaMode(99)},
			{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: d3d11MaxTextureDim2D + 1, Height: 64, AlphaMode: webgpu.AlphaModeOpaque},
		}
		for i, cfg := range badCfgs {
			rig := newFakeSurfaceRig()
			dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
			s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
			dev.ConfigureSurface(s, cfg)
			if dev.Fault() == nil {
				t.Fatalf("badCfgs[%d] did not record Fault", i)
			}
			dev.Close()
		}

		rig := newFakeSurfaceRig()
		rig.onCreate = func(_, _, _ uintptr, _ *dxgiSwapChainDesc1, out *uintptr) uint32 {
			return dxgiErrorDeviceRemoved
		}
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		if !dev.DeviceLost() {
			t.Fatal("expected DeviceLost on CreateSwapChainForHwnd DEVICE_REMOVED")
		}
		if _, st := dev.CurrentTexture(s); st != webgpu.SurfaceStatusLost {
			t.Fatalf("CurrentTexture on lost device = %v, want Lost", st)
		}
		if st := dev.Present(s); st != webgpu.SurfaceStatusLost {
			t.Fatalf("Present on lost device = %v, want Lost", st)
		}
		dev.Close()
		if _, st := dev.CurrentTexture(s); st != webgpu.SurfaceStatusLost {
			t.Fatalf("CurrentTexture on lost+closed device = %v, want Lost", st)
		}
		if st := dev.Present(s); st != webgpu.SurfaceStatusLost {
			t.Fatalf("Present on lost+closed device = %v, want Lost", st)
		}
		healthy, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		hs, _ := healthy.CreateSurface(platformTarget(fakeHWND1))
		healthy.Close()
		if _, st := healthy.CurrentTexture(hs); st != webgpu.SurfaceStatusError {
			t.Fatalf("CurrentTexture on healthy closed device = %v, want Error", st)
		}
		if st := healthy.Present(hs); st != webgpu.SurfaceStatusError {
			t.Fatalf("Present on healthy closed device = %v, want Error", st)
		}
		rig.assertZeroLeaks(t)
	})

	t.Run("close_wakes_release_surface_drain_cleanly", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var gate atomic.Bool
		var relOnce sync.Once
		openGate := func() {
			relOnce.Do(func() {
				gate.Store(false)
				close(release)
			})
		}
		defer openGate()
		var fenceEv atomic.Uintptr
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(&testRuntimeHooks{
			fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
				fenceEv.Store(ev)
				return fenceSetEventOnCompletion(fence, val, ev)
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && gate.Load() {
					select {
					case entered <- struct{}{}:
					default:
					}
					<-release
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		}))
		rig.attachDevice(dev)
		rig.useRealBackbuf = true
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		tx, _ := dev.CurrentTexture(s)
		vw := dev.CreateTextureView(tx)

		gate.Store(true)
		enc := dev.CreateCommandEncoder()
		p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.EndRenderPass(p)
		cmd := dev.Finish(enc)
		dev.Submit(cmd)
		<-entered

		relDone := make(chan struct{})
		go func() {
			dev.ReleaseSurface(s)
			close(relDone)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			dev.mu.Lock()
			_, exists := dev.handles[uint64(s)]
			dev.mu.Unlock()
			if !exists {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("ReleaseSurface did not detach handle before drain")
			}
			time.Sleep(time.Millisecond)
		}
		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		// Neither ReleaseSurface nor Close may release in-flight backbuffers/swapchain
		// before the GPU fence advances (P0-3).
		waitForCloseDraining(t, dev)
		select {
		case <-relDone:
			t.Fatal("ReleaseSurface returned before in-flight GPU work drained")
		case <-closeDone:
			t.Fatal("Close returned before in-flight GPU work drained")
		default:
		}
		if rig.hasAnyRelease() {
			t.Fatalf("premature swapchain/backbuffer release while GPU work in flight: %v", rig.releaseOrder)
		}
		openGate()
		select {
		case <-relDone:
		case <-time.After(2 * time.Second):
			t.Fatal("ReleaseSurface hung after fence released")
		}
		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("Close hung after fence released")
		}
		dev.ReleaseTextureView(vw)
		dev.ReleaseCommandBuffer(cmd)
		rig.assertZeroLeaks(t)
	})
}

func makeInFlightFenceGate(extra *testRuntimeHooks) (entered <-chan struct{}, release chan struct{}, gate *atomic.Bool, hooks *testRuntimeHooks) {
	ent := make(chan struct{}, 1)
	rel := make(chan struct{})
	g := &atomic.Bool{}
	var fenceEv atomic.Uintptr
	h := &testRuntimeHooks{}
	if extra != nil {
		*h = *extra
	}
	h.fenceSetEvent = func(fence uintptr, val uint64, ev uintptr) uint32 {
		fenceEv.Store(ev)
		return fenceSetEventOnCompletion(fence, val, ev)
	}
	h.waitForMultiple = func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
		if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && g.Load() {
			select {
			case ent <- struct{}{}:
			default:
			}
			<-rel
		}
		return windows.WaitForMultipleObjects(handles, false, timeoutMS)
	}
	return ent, rel, g, h
}

func TestD3D11SurfaceR1ConcurrencyClampAndDXGIInFlight(t *testing.T) {
	t.Run("signal_oom_after_write_texture_clamps_drain_no_deadlock", func(t *testing.T) {
		for _, op := range []string{"resize", "release"} {
			t.Run(op, func(t *testing.T) {
				rig := newFakeSurfaceRig()
				var failSig atomic.Bool
				dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(&testRuntimeHooks{
					fenceSignal: func(ctx4, fence uintptr, val uint64) uint32 {
						if failSig.Load() {
							return hrOutOfMemory
						}
						return ctx4Signal(ctx4, fence, val)
					},
				}))
				rig.attachDevice(dev)
				rig.useRealBackbuf = true
				s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
				dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
				tx, _ := dev.CurrentTexture(s)
				dev.WriteTexture(webgpu.TextureCopy{Texture: tx}, []byte{1, 2, 3, 4}, webgpu.TextureDataLayout{BytesPerRow: 4}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
				failSig.Store(true)

				done := make(chan struct{})
				go func() {
					if op == "resize" {
						dev.ConfigureSurface(s, defaultSurfaceCfg(96, 96))
					} else {
						dev.ReleaseSurface(s)
					}
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatalf("%s deadlocked after failed fenceSignal following WriteTexture", op)
				}
				dev.Close()
				rig.assertZeroLeaks(t)
			})
		}
	})

	t.Run("concurrent_double_unconfigure_usage_rebuild_and_close", func(t *testing.T) {
		for _, mode := range []string{"double_unconfigure", "unconfigure_plus_usage", "double_unconfigure_plus_close"} {
			t.Run(mode, func(t *testing.T) {
				rig := newFakeSurfaceRig()
				entered, release, gate, gateHooks := makeInFlightFenceGate(nil)
				var relOnce sync.Once
				openGate := func() {
					relOnce.Do(func() {
						gate.Store(false)
						close(release)
					})
				}
				defer openGate()
				dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(gateHooks))
				rig.attachDevice(dev)
				rig.useRealBackbuf = true
				s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
				dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
				tx, _ := dev.CurrentTexture(s)
				vw := dev.CreateTextureView(tx)

				gate.Store(true)
				enc := dev.CreateCommandEncoder()
				p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				dev.EndRenderPass(p)
				cmd := dev.Finish(enc)
				dev.Submit(cmd)
				<-entered

				done1, done2, doneClose := make(chan struct{}), make(chan struct{}), make(chan struct{})
				go func() { dev.UnconfigureSurface(s); close(done1) }()
				go func() {
					if mode == "unconfigure_plus_usage" {
						cfg := defaultSurfaceCfg(96, 96)
						cfg.Usage = webgpu.TextureUsageRenderAttachment
						dev.ConfigureSurface(s, cfg)
					} else {
						dev.UnconfigureSurface(s)
					}
					close(done2)
				}()
				deadline := time.Now().Add(2 * time.Second)
				for {
					dev.mu.Lock()
					res := dev.handles[uint64(s)].(*surfaceRes)
					retiring := res.retiringBundles
					dev.mu.Unlock()
					if retiring == 1 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("expected retiringBundles==1, got %d", retiring)
					}
					time.Sleep(time.Millisecond)
				}
				if mode == "double_unconfigure_plus_close" {
					go func() { dev.Close(); close(doneClose) }()
					waitForCloseDraining(t, dev)
					if rig.hasAnyRelease() {
						t.Fatalf("premature release before fence completed: %v", rig.releaseOrder)
					}
				}
				openGate()
				<-done1
				<-done2
				if mode == "double_unconfigure_plus_close" {
					<-doneClose
				} else {
					dev.mu.Lock()
					res := dev.handles[uint64(s)].(*surfaceRes)
					retiring := res.retiringBundles
					dev.mu.Unlock()
					if retiring != 0 {
						t.Fatalf("retiringBundles stuck at %d after concurrent teardown", retiring)
					}
					dev.ConfigureSurface(s, defaultSurfaceCfg(80, 80))
					if _, st := dev.CurrentTexture(s); st != webgpu.SurfaceStatusOptimal {
						t.Fatalf("rebuild after concurrent teardown = %v, want Optimal", st)
					}
					dev.Close()
				}
				dev.ReleaseTextureView(vw)
				dev.ReleaseCommandBuffer(cmd)
				rig.assertZeroLeaks(t)
			})
		}
	})

	t.Run("present_reentry_unconfigure_and_close_both_orders", func(t *testing.T) {
		for _, closeFirst := range []bool{true, false} {
			name := "present_unwinds_first"
			if closeFirst {
				name = "close_enters_first"
			}
			t.Run(name, func(t *testing.T) {
				rig := newFakeSurfaceRig()
				entered, release, gate, gateHooks := makeInFlightFenceGate(nil)
				var relOnce sync.Once
				openGate := func() {
					relOnce.Do(func() {
						gate.Store(false)
						close(release)
					})
				}
				defer openGate()
				dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(gateHooks))
				rig.attachDevice(dev)
				rig.useRealBackbuf = true
				s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
				dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
				tx, _ := dev.CurrentTexture(s)
				vw := dev.CreateTextureView(tx)

				gate.Store(true)
				enc := dev.CreateCommandEncoder()
				p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				dev.EndRenderPass(p)
				cmd := dev.Finish(enc)
				dev.Submit(cmd)
				<-entered

				inPresent := make(chan struct{})
				unblockPresent := make(chan struct{})
				rig.onPresent = func(_ uintptr, _, _ uint32, _ *dxgiPresentParameters) uint32 {
					dev.UnconfigureSurface(s)
					close(inPresent)
					<-unblockPresent
					return 0
				}
				presDone := make(chan struct{})
				go func() {
					_ = dev.Present(s)
					close(presDone)
				}()
				<-inPresent
				closeDone := make(chan struct{})
				if closeFirst {
					go func() { dev.Close(); close(closeDone) }()
					waitForCloseDraining(t, dev)
					close(unblockPresent)
				} else {
					close(unblockPresent)
					deadline := time.Now().Add(2 * time.Second)
					for {
						dev.mu.Lock()
						res := dev.handles[uint64(s)].(*surfaceRes)
						inFlight := res.dxgiInFlight
						dev.mu.Unlock()
						if !inFlight {
							break
						}
						if time.Now().After(deadline) {
							t.Fatal("Present did not unwind dxgiInFlight")
						}
						time.Sleep(time.Millisecond)
					}
					go func() { dev.Close(); close(closeDone) }()
					waitForCloseDraining(t, dev)
				}
				if rig.hasAnyRelease() {
					t.Fatalf("premature release while GPU fence still blocked: %v", rig.releaseOrder)
				}
				openGate()
				<-presDone
				<-closeDone
				dev.ReleaseTextureView(vw)
				dev.ReleaseCommandBuffer(cmd)
				rig.assertZeroLeaks(t)
			})
		}
	})

	t.Run("dxgi_inflight_held_during_unlocked_stale_and_orphan_release", func(t *testing.T) {
		for _, mode := range []string{"stale_sc1", "orphan_backbuf"} {
			t.Run(mode, func(t *testing.T) {
				rig := newFakeSurfaceRig()
				dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
				rig.attachDevice(dev)
				s, _ := dev.CreateSurface(platformTarget(fakeHWND1))

				relEntered := make(chan struct{}, 1)
				relUnblock := make(chan struct{})
				if mode == "stale_sc1" {
					rig.onCreate = func(_, _, _ uintptr, _ *dxgiSwapChainDesc1, out *uintptr) uint32 {
						*out = rig.allocSC1()
						dev.ConfigureSurface(s, defaultSurfaceCfg(80, 80)) // bumps configGen -> stale
						return 0
					}
					rig.onReleaseCOM = func(kind string, _ uintptr) {
						if kind == "sc1" {
							select {
							case relEntered <- struct{}{}:
							default:
							}
							<-relUnblock
						}
					}
					done := make(chan struct{})
					go func() {
						dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
						close(done)
					}()
					<-relEntered
					dev.ConfigureSurface(s, defaultSurfaceCfg(96, 96))
					dev.mu.Lock()
					res := dev.handles[uint64(s)].(*surfaceRes)
					inFlight, outdated, lost := res.dxgiInFlight, res.outdated, res.lost
					dev.mu.Unlock()
					if !inFlight || !outdated || lost {
						t.Fatalf("expected dxgiInFlight=true outdated=true lost=false during stale sc1 release, got %v %v %v", inFlight, outdated, lost)
					}
					close(relUnblock)
					<-done
				} else {
					dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
					rig.onGetBuf = func(_ uintptr, _ uint32, _ *windows.GUID, out *uintptr) uint32 {
						p, hr := rig.allocBackbuf()
						*out = p
						dev.ConfigureSurface(s, defaultSurfaceCfg(80, 80)) // bumps configGen -> orphan backbuf
						return hr
					}
					rig.onReleaseCOM = func(kind string, _ uintptr) {
						if kind == "tex" {
							select {
							case relEntered <- struct{}{}:
							default:
							}
							<-relUnblock
						}
					}
					done := make(chan struct{})
					go func() {
						_, st := dev.CurrentTexture(s)
						if st != webgpu.SurfaceStatusOutdated {
							t.Errorf("CurrentTexture orphan = %v, want Outdated", st)
						}
						close(done)
					}()
					<-relEntered
					dev.ConfigureSurface(s, defaultSurfaceCfg(96, 96))
					dev.mu.Lock()
					res := dev.handles[uint64(s)].(*surfaceRes)
					inFlight, outdated, lost := res.dxgiInFlight, res.outdated, res.lost
					dev.mu.Unlock()
					if !inFlight || !outdated || lost {
						t.Fatalf("expected dxgiInFlight=true outdated=true lost=false during orphan backbuf release, got %v %v %v", inFlight, outdated, lost)
					}
					close(relUnblock)
					<-done
				}
				rig.onReleaseCOM = nil
				rig.onCreate = nil
				rig.onGetBuf = nil
				dev.Close()
				rig.assertZeroLeaks(t)
			})
		}
	})

	t.Run("retiring_bundle_rejects_prerecorded_submit_and_stop_event_wakes_wait", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		rig.attachDevice(dev)
		rig.useRealBackbuf = true
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		tx, _ := dev.CurrentTexture(s)
		vw := dev.CreateTextureView(tx)
		enc := dev.CreateCommandEncoder()
		p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: vw, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.EndRenderPass(p)
		cmd := dev.Finish(enc)

		dev.mu.Lock()
		res := dev.handles[uint64(s)].(*surfaceRes)
		res.bundle.retiring = true
		dev.mu.Unlock()
		dev.Submit(cmd)
		if dev.Fault() == nil || !strings.Contains(dev.Fault().Error(), "Submit") {
			t.Fatalf("expected Submit rejection while bundle retiring, got %v", dev.Fault())
		}
		dev.mu.Lock()
		res.bundle.retiring = false
		dev.mu.Unlock()
		dev.ReleaseTextureView(vw)
		dev.ReleaseCommandBuffer(cmd)
		dev.Close()
		rig.assertZeroLeaks(t)

		// Real blocking WaitForMultipleObjects on unsignaled event woken by Close()'s stopEvent (waitObject0).
		unsig, err := windows.CreateEventEx(nil, nil, windows.CREATE_EVENT_MANUAL_RESET, eventModifyStateAndSync)
		if err != nil {
			t.Fatalf("CreateEventEx(unsig): %v", err)
		}
		defer windows.CloseHandle(unsig)
		rig2 := newFakeSurfaceRig()
		baseHooks := rig2.hooks(nil)
		baseClose := baseHooks.closeHandle
		var sawStop atomic.Bool
		var enteredOnce sync.Once
		enteredWait := make(chan struct{})
		baseHooks.getWaitableObj = func(_ uintptr) uintptr { return uintptr(unsig) }
		baseHooks.closeHandle = func(h windows.Handle) error {
			if h == unsig {
				return nil
			}
			return baseClose(h)
		}
		var dev2Ptr atomic.Pointer[Device]
		baseHooks.waitForMultiple = func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
			if len(handles) == 3 && handles[2] == unsig {
				if d := dev2Ptr.Load(); d != nil && (handles[0] != d.waiter.stopEvent || handles[1] != d.waiter.removedEvent) {
					rig2.onWaitErr.Store("stopEvent wait handles must be [stopEvent, removedEvent, unsig]")
				}
				enteredOnce.Do(func() { close(enteredWait) })
			}
			r, werr := windows.WaitForMultipleObjects(handles, false, timeoutMS)
			if len(handles) == 3 && handles[2] == unsig && r == waitObject0 {
				sawStop.Store(true)
			}
			return r, werr
		}
		dev2, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, baseHooks)
		dev2Ptr.Store(dev2)
		rig2.attachDevice(dev2)
		s2, _ := dev2.CreateSurface(platformTarget(fakeHWND1))
		dev2.ConfigureSurface(s2, defaultSurfaceCfg(64, 64))
		resCh := make(chan webgpu.SurfaceStatus, 1)
		go func() {
			_, st := dev2.CurrentTexture(s2)
			resCh <- st
		}()
		select {
		case <-enteredWait:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for CurrentTexture to enter waitForMultiple")
		}
		time.Sleep(15 * time.Millisecond)
		dev2.Close()
		select {
		case st := <-resCh:
			if st != webgpu.SurfaceStatusError || !sawStop.Load() {
				t.Fatalf("expected stopEvent wake returning Error, got st=%v sawStop=%v", st, sawStop.Load())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for CurrentTexture stopEvent wake")
		}
		rig2.assertZeroLeaks(t)
	})

	t.Run("repeated_skip_present_reaps_in_current_texture_without_stealing", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		rig.strictUnlocked = true
		rig.useRealBackbuf = true
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		rig.attachDevice(dev)
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		for i := range 20 {
			tx, st := dev.CurrentTexture(s)
			if st != webgpu.SurfaceStatusOptimal || tx == 0 {
				t.Fatalf("iter %d CurrentTexture = (%d, %v), want Optimal", i, tx, st)
			}
			vw := dev.CreateTextureView(tx)
			if vw == 0 || dev.Fault() != nil {
				t.Fatalf("iter %d CreateTextureView failed: vw=%d fault=%v", i, vw, dev.Fault())
			}
			dev.ReleaseTexture(tx)
			dev.ReleaseTextureView(vw)
			dev.mu.Lock()
			deferred := len(dev.inFlight.deferred)
			dev.mu.Unlock()
			// At most one detached frame (d3dTex + rtv + srv) stays queued until the next CurrentTexture reaps it.
			if deferred != 3 {
				t.Fatalf("iter %d deferred swapchain COMs = %d, want steady-state 3", i, deferred)
			}
		}
		dev.ReleaseSurface(s)
		dev.mu.Lock()
		deferred := len(dev.inFlight.deferred)
		dev.mu.Unlock()
		if deferred != 0 {
			t.Fatalf("deferred after ReleaseSurface = %d, want 0", deferred)
		}
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("current_texture_reap_reentry_returns_outdated_not_lost", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
		rig.attachDevice(dev)
		s, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
		tx, st := dev.CurrentTexture(s)
		if st != webgpu.SurfaceStatusOptimal || tx == 0 {
			t.Fatalf("initial CurrentTexture = (%d, %v)", tx, st)
		}
		dev.ReleaseTexture(tx)

		relEntered := make(chan struct{}, 1)
		relUnblock := make(chan struct{})
		rig.onReleaseCOM = func(kind string, _ uintptr) {
			if kind == "tex" {
				select {
				case relEntered <- struct{}{}:
				default:
				}
				<-relUnblock
			}
		}
		done := make(chan struct{})
		go func() {
			_, got := dev.CurrentTexture(s)
			if got != webgpu.SurfaceStatusOutdated {
				t.Errorf("CurrentTexture during reap reentry = %v, want Outdated", got)
			}
			close(done)
		}()
		select {
		case <-relEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for CurrentTexture to release completedCOMs")
		}
		dev.ConfigureSurface(s, defaultSurfaceCfg(96, 96))
		dev.mu.Lock()
		res := dev.handles[uint64(s)].(*surfaceRes)
		inFlight, outdated, lost := res.dxgiInFlight, res.outdated, res.lost
		dev.mu.Unlock()
		if !inFlight || !outdated || lost {
			t.Fatalf("expected dxgiInFlight=true outdated=true lost=false during CurrentTexture reap, got %v %v %v", inFlight, outdated, lost)
		}
		close(relUnblock)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for CurrentTexture to finish")
		}
		rig.onReleaseCOM = nil
		dev.Close()
		rig.assertZeroLeaks(t)
	})

	t.Run("skip_present_concurrent_resize_usage_and_other_surface_no_steal", func(t *testing.T) {
		rig := newFakeSurfaceRig()
		entered, release, gate, gateHooks := makeInFlightFenceGate(nil)
		var relOnce sync.Once
		openGate := func() {
			relOnce.Do(func() {
				gate.Store(false)
				close(release)
			})
		}
		defer openGate()
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(gateHooks))
		rig.attachDevice(dev)
		rig.useRealBackbuf = true
		s1, _ := dev.CreateSurface(platformTarget(fakeHWND1))
		s2, _ := dev.CreateSurface(platformTarget(fakeHWND2))
		dev.ConfigureSurface(s1, defaultSurfaceCfg(64, 64))
		dev.ConfigureSurface(s2, defaultSurfaceCfg(64, 64))

		tx1, _ := dev.CurrentTexture(s1)
		vw1 := dev.CreateTextureView(tx1)
		tx2, _ := dev.CurrentTexture(s2)
		vw2 := dev.CreateTextureView(tx2)
		dev.mu.Lock()
		b1 := dev.handles[uint64(s1)].(*surfaceRes).bundle
		s1SC1, s1SC2, s1Wait := b1.swapChain1, b1.swapChain2, uintptr(b1.waitableObj)
		s1Tex := dev.handles[uint64(tx1)].(*textureRes).d3dTex
		dev.mu.Unlock()

		gate.Store(true)
		enc := dev.CreateCommandEncoder()
		p1 := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: vw1, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.EndRenderPass(p1)
		cmd1 := dev.Finish(enc)
		dev.Submit(cmd1)
		<-entered

		// Release s2's texture while s1 work is in flight; s2 has no submitted work on its
		// own, but ReleaseTexture must only detach (never unlock-reap cross-surface COMs).
		dev.ReleaseTexture(tx2)
		dev.mu.Lock()
		deferredAfterS2Skip := len(dev.inFlight.deferred)
		dev.mu.Unlock()
		if deferredAfterS2Skip != 3 {
			t.Fatalf("expected ReleaseTexture to defer s2 backbuffer+views (3), got %d", deferredAfterS2Skip)
		}
		if rig.hasAnyRelease() {
			t.Fatalf("unexpected release during ReleaseTexture: %v", rig.releaseOrder)
		}

		doneS1 := make(chan struct{})
		doneS2 := make(chan struct{})
		go func() { dev.ReleaseSurface(s1); close(doneS1) }()
		go func() {
			cfg := defaultSurfaceCfg(96, 96)
			cfg.Usage = webgpu.TextureUsageRenderAttachment
			dev.ConfigureSurface(s2, cfg)
			close(doneS2)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			dev.mu.Lock()
			_, s1Alive := dev.handles[uint64(s1)]
			dev.mu.Unlock()
			if !s1Alive {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("s1 ReleaseSurface did not detach handle")
			}
			time.Sleep(time.Millisecond)
		}
		// s2 has no in-flight GPU submissions so its usage rebuild may retire b2,
		// while none of s1's in-flight resources may be released before the fence advances.
		select {
		case <-doneS2:
		case <-time.After(2 * time.Second):
			t.Fatal("s2 usage rebuild blocked on unrelated s1 fence")
		}
		rig.mu.Lock()
		for _, ev := range rig.releaseOrder {
			if ev.ptr == s1SC1 || ev.ptr == s1SC2 || ev.ptr == s1Wait || ev.ptr == s1Tex {
				rig.mu.Unlock()
				t.Fatalf("premature cross-surface release of s1 resource while fence blocked: %+v", ev)
			}
		}
		rig.mu.Unlock()
		openGate()
		<-doneS1
		dev.ReleaseTextureView(vw1)
		dev.ReleaseTextureView(vw2)
		dev.ReleaseCommandBuffer(cmd1)
		dev.Close()
		rig.assertZeroLeaks(t)
	})
}

func waitForCloseDraining(t *testing.T, dev *Device) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for dev.closeState.Load() != uint32(deviceClosingDraining) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for closeState=deviceClosingDraining (got %d)", dev.closeState.Load())
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForCompletedSeq(t *testing.T, dev *Device, want uint64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for dev.CompletedSeq() < want {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for CompletedSeq >= %d (got %d)", want, dev.CompletedSeq())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestD3D11SurfaceR3WriteTextureFenceAndBufferCount(t *testing.T) {
	for _, skipPresent := range []bool{false, true} {
		name := "present_loop"
		if skipPresent {
			name = "skip_present_loop"
		}
		t.Run(name, func(t *testing.T) {
			rig := newFakeSurfaceRig()
			rig.strictUnlocked = true
			rig.useRealBackbuf = true
			dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
			rig.attachDevice(dev)
			s, err := dev.CreateSurface(platformTarget(fakeHWND1))
			if err != nil {
				t.Fatalf("CreateSurface: %v", err)
			}
			dev.ConfigureSurface(s, defaultSurfaceCfg(64, 64))
			dev.ConfigureSurface(s, defaultSurfaceCfg(96, 64))
			rig.mu.Lock()
			createBC, resizeBC := rig.lastCreateBufCount, rig.lastResizeBufCount
			rig.mu.Unlock()
			if createBC != 3 || resizeBC != 3 {
				t.Fatalf("expected BufferCount=3 for create and resize, got create=%d resize=%d", createBC, resizeBC)
			}

			pixel := []byte{0x11, 0x22, 0x33, 0xFF}
			const frames = 12
			startSeq := dev.waiter.lastSubmittedSeq.Load()
			for i := range frames {
				tx, st := dev.CurrentTexture(s)
				if st != webgpu.SurfaceStatusOptimal || tx == 0 {
					t.Fatalf("frame %d CurrentTexture = (%d, %v), want Optimal", i, tx, st)
				}
				vw := dev.CreateTextureView(tx)
				if vw == 0 || dev.Fault() != nil {
					t.Fatalf("frame %d CreateTextureView failed: vw=%d fault=%v", i, vw, dev.Fault())
				}
				prevSeq := dev.waiter.lastSubmittedSeq.Load()
				dev.WriteTexture(
					webgpu.TextureCopy{Texture: tx},
					pixel,
					webgpu.TextureDataLayout{BytesPerRow: 4},
					webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
				)
				if skipPresent {
					dev.ReleaseTexture(tx)
					dev.ReleaseTextureView(vw)
				} else {
					if pst := dev.Present(s); pst != webgpu.SurfaceStatusOptimal {
						t.Fatalf("frame %d Present = %v, want Optimal", i, pst)
					}
					dev.ReleaseTextureView(vw)
				}
				dev.mu.Lock()
				pubSeq := dev.waiter.lastSubmittedSeq.Load()
				imm := dev.immediatePending
				dev.mu.Unlock()
				if pubSeq != prevSeq+1 || imm {
					t.Fatalf("frame %d expected immediate fence publish seq=%d immediatePending=false, got seq=%d imm=%v", i, prevSeq+1, pubSeq, imm)
				}
				waitForCompletedSeq(t, dev, pubSeq)
				dev.mu.Lock()
				deferred := len(dev.inFlight.deferred)
				dev.mu.Unlock()
				if deferred > 3 {
					t.Fatalf("frame %d deferred swapchain COMs grew to %d, want <= 3", i, deferred)
				}
			}
			// Burst loop without intermediate waits: verify sequences still advance via waiter.
			burstStart := dev.waiter.lastSubmittedSeq.Load()
			for i := range frames {
				tx, st := dev.CurrentTexture(s)
				if st != webgpu.SurfaceStatusOptimal || tx == 0 {
					t.Fatalf("burst %d CurrentTexture = (%d, %v), want Optimal", i, tx, st)
				}
				dev.WriteTexture(
					webgpu.TextureCopy{Texture: tx},
					pixel,
					webgpu.TextureDataLayout{BytesPerRow: 4},
					webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
				)
				if skipPresent {
					dev.ReleaseTexture(tx)
				} else if pst := dev.Present(s); pst != webgpu.SurfaceStatusOptimal {
					t.Fatalf("burst %d Present = %v, want Optimal", i, pst)
				}
			}
			waitForCompletedSeq(t, dev, burstStart+frames)
			if dev.CompletedSeq() < startSeq+2*frames {
				t.Fatalf("CompletedSeq = %d, want >= %d", dev.CompletedSeq(), startSeq+2*frames)
			}
			// Acquiring one more frame reaps all prior completed deferred backbuffers.
			tx, st := dev.CurrentTexture(s)
			if st != webgpu.SurfaceStatusOptimal || tx == 0 {
				t.Fatalf("drain CurrentTexture = (%d, %v), want Optimal", tx, st)
			}
			dev.mu.Lock()
			afterReap := len(dev.inFlight.deferred)
			dev.mu.Unlock()
			if afterReap != 0 {
				t.Fatalf("expected all completed deferred COMs reaped, got %d", afterReap)
			}
			dev.ReleaseTexture(tx)
			dev.ReleaseSurface(s)
			dev.mu.Lock()
			afterRelease := len(dev.inFlight.deferred)
			dev.mu.Unlock()
			if afterRelease != 0 {
				t.Fatalf("deferred after ReleaseSurface = %d, want 0", afterRelease)
			}
			dev.Close()
			rig.assertZeroLeaks(t)
		})
	}
}

// colorSurfaceRig runs without a real GPU or fence waiter. Each DXGI callback
// can therefore check the lock and record its position in the transition.
type colorSurfaceRig struct {
	*fakeSurfaceRig
	dev    *Device
	h      webgpu.Surface
	s      *surfaceRes
	calls  []string
	fail   []string
	failHR map[string]uint32
}

func (r *colorSurfaceRig) failureHR(op string) uint32 {
	if hr := r.failHR[op]; hr != 0 {
		return hr
	}
	return hrDXGIInvalid
}

func newColorSurfaceRig(t *testing.T) *colorSurfaceRig {
	t.Helper()
	r := &colorSurfaceRig{fakeSurfaceRig: newFakeSurfaceRig()}
	hooks := r.hooks(nil)
	d := &Device{handles: make(map[uint64]any), hooks: hooks, supportsRGBA16Float: true, supportsRGBA16FloatDisplay: true}
	r.attachDevice(d)
	r.strictUnlocked = true
	h, err := d.CreateSurface(platformTarget(fakeHWND1))
	if err != nil {
		t.Fatal(err)
	}
	r.dev, r.h, r.s = d, h, d.handles[uint64(h)].(*surfaceRes)

	record := func(op string) bool {
		if !d.mu.TryLock() {
			t.Errorf("%s called under Device.mu", op)
		} else {
			d.mu.Unlock()
		}
		r.calls = append(r.calls, op)
		return slices.Contains(r.fail, op)
	}
	formats := map[uint32]string{dxgiFormatB8G8R8A8Unorm: "BGRA", dxgiFormatR16G16B16A16Float: "16F"}
	spaces := map[uint32]string{dxgiColorSpaceRGBFullG22NoneP709: "G22", dxgiColorSpaceRGBFullG10NoneP709: "G10"}
	r.onCreate = func(_, _, _ uintptr, desc *dxgiSwapChainDesc1, out *uintptr) uint32 {
		op := "create " + formats[desc.Format]
		if record(op) {
			return r.failureHR(op)
		}
		*out = r.allocSC1()
		return 0
	}
	r.onResize = func(_ uintptr, _, _, _, format, _ uint32) uint32 {
		op := "resize " + formats[format]
		if record(op) {
			return r.failureHR(op)
		}
		return 0
	}
	const sc3 = 0x5C30_0001
	refs := 0
	hooks.qiSwapChain3 = func(sc1 uintptr, iid *windows.GUID, out *uintptr) uint32 {
		if r.sc1s[sc1] != 1 || *iid != iidIDXGISwapChain3 {
			t.Errorf("QI(sc1=%#x, iid=%v)", sc1, iid)
		}
		if record("QI") {
			if hr := r.failHR["QI"]; hr != 0 {
				return hr
			}
			return 0x80004002 // E_NOINTERFACE
		}
		*out = sc3
		refs++
		return 0
	}
	hooks.checkColorSpaceSupport = func(sc uintptr, cs uint32, out *uint32) uint32 {
		op := "check " + spaces[cs]
		if record(op) || sc != sc3 {
			return r.failureHR(op)
		}
		*out = 2 // OVERLAY_PRESENT alone does not permit presentation.
		if !slices.Contains(r.fail, "PRESENT") {
			*out |= dxgiSwapChainColorSpaceSupportFlagPresent
		}
		return 0
	}
	hooks.setColorSpace1 = func(sc uintptr, cs uint32) uint32 {
		op := "set " + spaces[cs]
		if record(op) || sc != sc3 {
			return r.failureHR(op)
		}
		return 0
	}
	release := hooks.releaseCOM
	hooks.releaseCOM = func(ptr uintptr) {
		if ptr != sc3 {
			release(ptr)
			return
		}
		record("release sc3")
		r.mu.Lock()
		r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "sc3", ptr: ptr})
		cb := r.onReleaseCOM
		r.mu.Unlock()
		refs--
		if cb != nil {
			cb("sc3", ptr)
		}
	}
	t.Cleanup(func() {
		d.ReleaseSurface(h)
		if refs != 0 {
			t.Errorf("IDXGISwapChain3 references remaining: %d", refs)
		}
		r.assertZeroLeaks(t)
	})
	return r
}

func scRGBConfig() webgpu.SurfaceConfiguration {
	cfg := defaultSurfaceCfg(96, 80)
	cfg.Format, cfg.ColorSpace = webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB
	return cfg
}

func (r *colorSurfaceRig) configure(t *testing.T, cfg webgpu.SurfaceConfiguration, want error) {
	t.Helper()
	err := r.dev.ConfigureSurfaceColor(r.h, cfg)
	if !errors.Is(err, want) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) != errors.Is(want, webgpu.ErrSurfaceConfigRecoveryFailed) {
		t.Fatalf("configure %+v: got %v, want %v (calls %v)", cfg, err, want, r.calls)
	}
	if r.dev.Fault() != nil || r.s.lost || r.s.dxgiInFlight || r.s.retiringBundles != 0 {
		t.Fatalf("configure left fault=%v surface=%+v", r.dev.Fault(), r.s)
	}
}

func (r *colorSurfaceRig) checkCapabilities(t *testing.T, scRGB bool) {
	t.Helper()
	formats := []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm}
	spaces := []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}
	if scRGB {
		formats = append(formats, webgpu.TextureFormatRGBA16Float)
		spaces = append(spaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
	}
	caps := r.dev.SurfaceCapabilities(r.h)
	if !slices.Equal(caps.Formats, formats) || !slices.Equal(caps.ColorSpaces, spaces) {
		t.Fatalf("scRGB=%v, got capabilities %+v", scRGB, caps)
	}
}

func TestD3D11SurfaceConfigureSurfaceColorParity(t *testing.T) {
	r := newColorSurfaceRig(t)
	hdr := scRGBConfig()
	r.dev.ConfigureSurface(r.h, hdr)
	b := r.s.bundle
	if r.dev.Fault() != nil || b == nil || b.format != hdr.Format || b.colorSpace != hdr.ColorSpace {
		t.Fatalf("ConfigureSurface scRGB: fault=%v bundle=%+v", r.dev.Fault(), b)
	}
	unsupported := defaultSurfaceCfg(64, 64)
	unsupported.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
	r.dev.ConfigureSurface(r.h, unsupported)
	if r.s.bundle != b || b.format != hdr.Format || b.colorSpace != hdr.ColorSpace {
		t.Fatalf("DisplayP3 changed the live surface: %+v", b)
	}
	sdr := defaultSurfaceCfg(64, 64)
	r.dev.ConfigureSurface(r.h, sdr)
	if r.dev.Fault() != nil || r.s.bundle != b || b.format != sdr.Format || b.colorSpace != webgpu.SurfaceColorSpaceSRGB {
		t.Fatalf("zero-value color space: fault=%v bundle=%+v", r.dev.Fault(), b)
	}
}

func TestD3D11SurfaceColorPrecheck(t *testing.T) {
	r := newColorSurfaceRig(t)
	r.checkCapabilities(t, true)
	cfg := defaultSurfaceCfg(64, 64)
	r.configure(t, cfg, nil)
	if _, st := r.dev.CurrentTexture(r.h); st != webgpu.SurfaceStatusOptimal {
		t.Fatal(st)
	}
	b, tex, gen := r.s.bundle, r.s.currentTex, r.s.configGen
	r.calls = nil
	for _, cs := range []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceDisplayP3, webgpu.SurfaceColorSpaceExtendedLinearSRGB, 99} {
		cfg.ColorSpace = cs
		r.configure(t, cfg, webgpu.ErrSurfaceConfigRejected)
	}
	cfg.Format, cfg.ColorSpace = webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceSRGB
	r.configure(t, cfg, webgpu.ErrSurfaceConfigRejected)
	r.dev.supportsRGBA16FloatDisplay = false
	r.checkCapabilities(t, false)
	r.configure(t, scRGBConfig(), webgpu.ErrSurfaceConfigRejected)
	if len(r.calls) != 0 || r.s.bundle != b || r.s.currentTex != tex || r.s.configGen != gen || tex.detached {
		t.Fatalf("precheck disturbed the live surface, calls=%v", r.calls)
	}
}

func TestD3D11SurfaceColorFirstRejection(t *testing.T) {
	for _, fail := range []string{"create 16F", "QI", "check G10", "PRESENT", "set G10"} {
		t.Run(fail, func(t *testing.T) {
			r := newColorSurfaceRig(t)
			r.fail = []string{fail}
			r.configure(t, scRGBConfig(), webgpu.ErrSurfaceConfigRejected)
			if r.s.configured || r.s.bundle != nil || !r.s.scRGBUnsupported {
				t.Fatalf("first rejection: %+v", r.s)
			}
			if fail != "set G10" && slices.Contains(r.calls, "set G10") {
				t.Fatalf("set color without PRESENT support: %v", r.calls)
			}
			r.assertZeroLeaks(t)
			r.checkCapabilities(t, false)
			r.calls = nil
			r.configure(t, scRGBConfig(), webgpu.ErrSurfaceConfigRejected)
			if len(r.calls) != 0 {
				t.Fatalf("retried rejected scRGB: %v", r.calls)
			}
			if fail != "QI" {
				r.fail = nil
			}
			r.configure(t, defaultSurfaceCfg(64, 64), nil)
			if !r.s.configured {
				t.Fatal("SDR fallback failed")
			}
		})
	}
}

func TestD3D11SurfaceColorLegacySwapchain(t *testing.T) {
	r := newColorSurfaceRig(t)
	r.fail = []string{"QI"}
	sdr := defaultSurfaceCfg(64, 64)
	r.dev.ConfigureSurface(r.h, sdr)
	b := r.s.bundle
	r.configure(t, scRGBConfig(), webgpu.ErrSurfaceConfigRejected)
	r.checkCapabilities(t, false)
	if b == nil || b.swapChain3 != 0 || r.s.bundle != b || r.lastResizeFmt != dxgiFormatB8G8R8A8Unorm {
		t.Fatalf("legacy sRGB rollback failed: %v", r.calls)
	}
}

func TestD3D11SurfaceColorRoundTrip(t *testing.T) {
	r := newColorSurfaceRig(t)
	sdr := defaultSurfaceCfg(64, 64)
	r.configure(t, sdr, nil)
	b := r.s.bundle
	hdr := scRGBConfig()
	r.configure(t, hdr, nil)
	if r.s.bundle != b || b.format != hdr.Format || b.colorSpace != hdr.ColorSpace {
		t.Fatalf("invalid scRGB bundle: %+v", r.s.bundle)
	}
	if _, st := r.dev.CurrentTexture(r.h); st != webgpu.SurfaceStatusOptimal {
		t.Fatal(st)
	}
	tex := r.s.currentTex
	size := webgpu.Extent3D{Width: hdr.Width, Height: 1, DepthOrArrayLayers: 1}
	row, _, _, err := validateCopyTexToBuf(tex, webgpu.Origin3D{}, &bufferRes{size: uint64(hdr.Width) * 8}, webgpu.TextureDataLayout{}, size)
	if err != nil || row != 8*hdr.Width || tex.dxgiFormat != dxgiFormatR16G16B16A16Float {
		t.Fatalf("scRGB readback row=%d, format=%d, err=%v", row, tex.dxgiFormat, err)
	}
	r.onReleaseCOM = func(kind string, _ uintptr) { r.calls = append(r.calls, "release "+kind) }
	r.configure(t, sdr, nil)
	if r.s.bundle != b || b.format != sdr.Format || b.colorSpace != sdr.ColorSpace || !tex.detached {
		t.Fatalf("invalid restored sRGB bundle: %+v", r.s.bundle)
	}
	want := []string{"create BGRA", "QI", "check G22", "set G22", "resize 16F", "check G10", "set G10", "release tex", "resize BGRA", "check G22", "set G22"}
	if !slices.Equal(r.calls, want) {
		t.Fatalf("DXGI calls = %v, want %v", r.calls, want)
	}
	r.dev.UnconfigureSurface(r.h)
	var order []string
	for _, event := range r.releaseOrder {
		order = append(order, event.kind)
	}
	if !slices.Equal(order, []string{"tex", "waitable", "sc3", "sc2", "sc1"}) {
		t.Fatalf("release order = %v", order)
	}
}

func TestD3D11SurfaceColorRollback(t *testing.T) {
	for _, tc := range []struct {
		name           string
		fail           []string
		calls          string
		recoveryFailed bool
	}{
		{"resize", []string{"resize 16F"}, "resize 16F,resize BGRA,check G22,set G22", false},
		{"check", []string{"check G10"}, "resize 16F,check G10,resize BGRA,check G22,set G22", false},
		{"set", []string{"set G10"}, "resize 16F,check G10,set G10,resize BGRA,check G22,set G22", false},
		{"restore size", []string{"set G10", "resize BGRA"}, "resize 16F,check G10,set G10,resize BGRA,release sc3", true},
		{"restore color", []string{"set G10", "set G22"}, "resize 16F,check G10,set G10,resize BGRA,check G22,set G22,release sc3", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newColorSurfaceRig(t)
			sdr := defaultSurfaceCfg(64, 64)
			r.configure(t, sdr, nil)
			b := r.s.bundle
			r.calls, r.fail = nil, tc.fail
			want := webgpu.ErrSurfaceConfigRejected
			if tc.recoveryFailed {
				want = webgpu.ErrSurfaceConfigRecoveryFailed
			}
			r.configure(t, scRGBConfig(), want)
			if got := strings.Join(r.calls, ","); got != tc.calls {
				t.Fatalf("DXGI calls = %s, want %s", got, tc.calls)
			}
			r.checkCapabilities(t, false)
			if tc.recoveryFailed {
				if r.s.configured || r.s.bundle != nil {
					t.Fatal("failed rollback left broken bundle live")
				}
				r.assertZeroLeaks(t)
				r.fail = nil
				r.configure(t, sdr, nil)
			} else if r.s.bundle != b || r.lastResizeW != sdr.Width || r.lastResizeH != sdr.Height {
				t.Fatal("rollback did not restore the original swapchain and size")
			}
			if _, st := r.dev.CurrentTexture(r.h); st != webgpu.SurfaceStatusOptimal || r.s.currentTex.format != sdr.Format {
				t.Fatalf("SDR acquisition after recovery: %v", st)
			}
		})
	}
}

func TestD3D11SurfaceColorRestoreScRGB(t *testing.T) {
	r := newColorSurfaceRig(t)
	hdr := scRGBConfig()
	r.configure(t, hdr, nil)
	r.calls, r.fail = nil, []string{"set G22"}
	r.configure(t, defaultSurfaceCfg(64, 64), webgpu.ErrSurfaceConfigRejected)
	r.checkCapabilities(t, true)
	if r.s.bundle.colorSpace != hdr.ColorSpace || r.s.bundle.format != hdr.Format {
		t.Fatalf("failed to restore scRGB: %+v", r.s.bundle)
	}
	if got := strings.Join(r.calls, ","); got != "resize BGRA,check G22,set G22,resize 16F,check G10,set G10" {
		t.Fatalf("DXGI calls = %s", got)
	}
}

func TestD3D11SurfaceColorResizeAbortReturnsRecoveryOrDeviceLost(t *testing.T) {
	t.Run("unconfigure", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		if _, st := r.dev.CurrentTexture(r.h); st != webgpu.SurfaceStatusOptimal {
			t.Fatal(st)
		}
		r.onReleaseCOM = func(kind string, _ uintptr) {
			if kind == "tex" {
				r.onReleaseCOM = nil
				r.dev.UnconfigureSurface(r.h)
			}
		}
		cfg := defaultSurfaceCfg(96, 64)
		err := r.dev.ConfigureSurfaceColor(r.h, cfg)
		if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || r.dev.Fault() != nil || r.s.bundle != nil {
			t.Fatalf("unconfigure abort: err=%v fault=%v surface=%+v", err, r.dev.Fault(), r.s)
		}
	})
	t.Run("device_lost", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		if _, st := r.dev.CurrentTexture(r.h); st != webgpu.SurfaceStatusOptimal {
			t.Fatal(st)
		}
		r.onReleaseCOM = func(kind string, _ uintptr) {
			if kind == "tex" {
				r.onReleaseCOM = nil
				r.dev.LoseDevice()
			}
		}
		cfg := defaultSurfaceCfg(96, 64)
		err := r.dev.ConfigureSurfaceColor(r.h, cfg)
		if r.dev.Fault() == nil || !errors.Is(err, r.dev.Fault()) {
			t.Fatalf("device-lost abort: err=%v fault=%v", err, r.dev.Fault())
		}
	})
	t.Run("reentrant_configure", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		if _, st := r.dev.CurrentTexture(r.h); st != webgpu.SurfaceStatusOptimal {
			t.Fatal(st)
		}
		b := r.s.bundle
		r.onReleaseCOM = func(kind string, _ uintptr) {
			if kind == "tex" {
				r.onReleaseCOM = nil
				_ = r.dev.ConfigureSurfaceColor(r.h, defaultSurfaceCfg(80, 64))
			}
		}
		cfg := defaultSurfaceCfg(96, 64)
		err := r.dev.ConfigureSurfaceColor(r.h, cfg)
		if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || r.dev.Fault() != nil || r.s.bundle != b || b.retiring {
			t.Fatalf("reentrant abort: err=%v fault=%v bundle=%+v surface=%+v", err, r.dev.Fault(), b, r.s)
		}
	})
	t.Run("usage_rebuild_device_lost", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		r.onReleaseCOM = func(kind string, _ uintptr) {
			if kind == "sc1" {
				r.onReleaseCOM = nil
				r.dev.LoseDevice()
			}
		}
		cfg := defaultSurfaceCfg(64, 64)
		cfg.Usage = webgpu.TextureUsageRenderAttachment
		err := r.dev.ConfigureSurfaceColor(r.h, cfg)
		if r.dev.Fault() == nil || !errors.Is(err, r.dev.Fault()) || !r.s.outdated {
			t.Fatalf("usage-rebuild abort: err=%v fault=%v surface=%+v", err, r.dev.Fault(), r.s)
		}
	})
}

func TestD3D11SurfaceColorDeviceLostPriority(t *testing.T) {
	for _, tc := range []struct {
		name          string
		fail          string
		faultOp       string
		live          bool
		usageRebuild  bool
		wantResizeNum int
	}{
		{name: "first_create", fail: "create 16F", faultOp: "CreateSwapChainForHwnd"},
		{name: "first_set_color", fail: "set G10", faultOp: "SetColorSpace1"},
		{name: "live_resize", fail: "resize 16F", faultOp: "ResizeBuffers", live: true, wantResizeNum: 1},
		{name: "live_set_color", fail: "set G10", faultOp: "SetColorSpace1", live: true, wantResizeNum: 1},
		{name: "usage_rebuild_set_color", fail: "set G10", faultOp: "SetColorSpace1", live: true, usageRebuild: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newColorSurfaceRig(t)
			if tc.live {
				r.configure(t, defaultSurfaceCfg(64, 64), nil)
				r.calls = nil
			}
			cfg := scRGBConfig()
			if tc.usageRebuild {
				cfg.Usage = webgpu.TextureUsageRenderAttachment
			}
			r.fail = []string{tc.fail}
			r.failHR = map[string]uint32{tc.fail: dxgiErrorDeviceRemoved}
			err := r.dev.ConfigureSurfaceColor(r.h, cfg)
			fault := r.dev.Fault()
			if fault == nil || !r.dev.DeviceLost() {
				t.Fatalf("device loss not recorded: err=%v fault=%v lost=%v", err, fault, r.dev.DeviceLost())
			}
			if !errors.Is(err, fault) || errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
				t.Fatalf("device loss returned the wrong error: err=%v fault=%v", err, fault)
			}
			if stage, ok := webgpu.StageOf(fault); !ok || stage != webgpu.StageDeviceLost {
				t.Fatalf("Fault stage = (%v, %v), want StageDeviceLost", stage, ok)
			}
			if !strings.Contains(fault.Error(), tc.faultOp) {
				t.Fatalf("Fault = %v, want operation %q", fault, tc.faultOp)
			}
			if r.s.scRGBUnsupported {
				t.Fatal("device loss incorrectly disabled scRGB")
			}
			if r.resizeCalls != tc.wantResizeNum || slices.Contains(r.calls, "resize BGRA") {
				t.Fatalf("rollback ResizeBuffers on lost device: calls=%v resize=%d", r.calls, r.resizeCalls)
			}
			if slices.Contains(r.calls, "create BGRA") {
				t.Fatalf("rollback CreateSwapChainForHwnd on lost device: %v", r.calls)
			}
			if r.s.dxgiInFlight || r.s.retiringBundles != 0 {
				t.Fatalf("device-loss cleanup incomplete: %+v", r.s)
			}
			r.assertZeroLeaks(t)
		})
	}

	assertLost := func(t *testing.T, r *colorSurfaceRig, err error) {
		t.Helper()
		fault := r.dev.Fault()
		if fault == nil || !errors.Is(err, fault) || !r.dev.DeviceLost() {
			t.Fatalf("device loss returned the wrong error: err=%v fault=%v", err, fault)
		}
		if stage, ok := webgpu.StageOf(fault); !ok || stage != webgpu.StageDeviceLost {
			t.Fatalf("Fault stage = (%v, %v), want StageDeviceLost", stage, ok)
		}
		if r.s.scRGBUnsupported || r.s.dxgiInFlight || r.s.retiringBundles != 0 {
			t.Fatalf("device-loss cleanup: %+v", r.s)
		}
		r.assertZeroLeaks(t)
	}
	t.Run("async_check_color_space", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		check := r.dev.hooks.checkColorSpaceSupport
		r.dev.hooks.checkColorSpaceSupport = func(sc uintptr, cs uint32, flags *uint32) uint32 {
			_ = check(sc, cs, flags)
			r.dev.LoseDevice()
			*flags = 0
			return 0
		}
		err := r.dev.ConfigureSurfaceColor(r.h, scRGBConfig())
		assertLost(t, r, err)
	})
	t.Run("async_set_color_space", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		set := r.dev.hooks.setColorSpace1
		r.dev.hooks.setColorSpace1 = func(sc uintptr, cs uint32) uint32 {
			if cs == dxgiColorSpaceRGBFullG10NoneP709 {
				r.dev.LoseDevice()
				return 0x80004005 // E_FAIL
			}
			return set(sc, cs)
		}
		err := r.dev.ConfigureSurfaceColor(r.h, scRGBConfig())
		if slices.Contains(r.calls, "resize BGRA") {
			t.Fatalf("rollback ResizeBuffers on lost device: calls=%v", r.calls)
		}
		assertLost(t, r, err)
	})
	t.Run("release_failed_create_sc3", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.fail = []string{"set G10"}
		fired := false
		r.onReleaseCOM = func(kind string, _ uintptr) {
			if kind == "sc3" {
				fired = true
				r.dev.LoseDevice()
			}
		}
		err := r.dev.ConfigureSurfaceColor(r.h, scRGBConfig())
		if !fired {
			t.Fatal("expected sc3 release callback to fire")
		}
		assertLost(t, r, err)
	})
	t.Run("release_resize_abort_bundle", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		if _, st := r.dev.CurrentTexture(r.h); st != webgpu.SurfaceStatusOptimal {
			t.Fatal(st)
		}
		lostOnRelease := false
		r.onReleaseCOM = func(kind string, _ uintptr) {
			switch kind {
			case "tex":
				r.dev.UnconfigureSurface(r.h)
			case "sc1":
				lostOnRelease = true
				r.dev.LoseDevice()
			}
		}
		err := r.dev.ConfigureSurfaceColor(r.h, defaultSurfaceCfg(96, 64))
		if !lostOnRelease {
			t.Fatal("expected sc1 release callback to fire")
		}
		assertLost(t, r, err)
	})
	for _, tc := range []struct {
		name string
		cfg  webgpu.SurfaceConfiguration
	}{{"sRGB", defaultSurfaceCfg(64, 64)}, {"scRGB", scRGBConfig()}} {
		t.Run("qi_device_removed_"+tc.name, func(t *testing.T) {
			r := newColorSurfaceRig(t)
			r.fail = []string{"QI"}
			r.failHR = map[string]uint32{"QI": dxgiErrorDeviceRemoved}
			err := r.dev.ConfigureSurfaceColor(r.h, tc.cfg)
			assertLost(t, r, err)
		})
	}
	t.Run("live_rollback_device_removed", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		r.fail = []string{"set G10", "resize BGRA"}
		r.failHR = map[string]uint32{"resize BGRA": dxgiErrorDeviceRemoved}
		err := r.dev.ConfigureSurfaceColor(r.h, scRGBConfig())
		assertLost(t, r, err)
	})
	t.Run("usage_rebuild_rollback_device_removed", func(t *testing.T) {
		r := newColorSurfaceRig(t)
		r.configure(t, defaultSurfaceCfg(64, 64), nil)
		r.fail = []string{"set G10", "create BGRA"}
		r.failHR = map[string]uint32{"create BGRA": dxgiErrorDeviceRemoved}
		cfg := scRGBConfig()
		cfg.Usage = webgpu.TextureUsageRenderAttachment
		err := r.dev.ConfigureSurfaceColor(r.h, cfg)
		assertLost(t, r, err)
	})
}

func TestD3D11SurfaceColorRebuildRollback(t *testing.T) {
	for _, fail := range [][]string{{"set G10"}, {"set G10", "create BGRA"}} {
		t.Run(strings.Join(fail, ","), func(t *testing.T) {
			r := newColorSurfaceRig(t)
			sdr, hdr := defaultSurfaceCfg(64, 64), scRGBConfig()
			hdr.Usage = webgpu.TextureUsageRenderAttachment
			r.configure(t, sdr, nil)
			r.fail = fail
			if len(fail) == 1 {
				r.configure(t, hdr, webgpu.ErrSurfaceConfigRejected)
				b := r.s.bundle
				if !r.s.configured || b.usage != sdr.Usage || b.format != sdr.Format || b.colorSpace != sdr.ColorSpace {
					t.Fatalf("did not recreate original SDR config: %+v", b)
				}
			} else {
				r.configure(t, hdr, webgpu.ErrSurfaceConfigRecoveryFailed)
				if r.s.configured || r.s.bundle != nil {
					t.Fatal("rollback failure left a live swapchain")
				}
				r.assertZeroLeaks(t)
			}
			if r.createCalls != 3 || r.resizeCalls != 0 {
				t.Fatalf("usage change should rebuild, calls=%v", r.calls)
			}
			r.checkCapabilities(t, false)
		})
	}
}

func TestD3D11SurfaceColorSamePairResizeFailure(t *testing.T) {
	r := newColorSurfaceRig(t)
	cfg := scRGBConfig()
	r.configure(t, cfg, nil)
	r.fail = []string{"resize 16F"}
	cfg.Width++
	err := r.dev.ConfigureSurfaceColor(r.h, cfg)
	if err == nil || errors.Is(err, webgpu.ErrSurfaceConfigRejected) || !r.s.lost || r.dev.Fault() != nil {
		t.Fatalf("same-pair resize: err=%v lost=%v fault=%v", err, r.s.lost, r.dev.Fault())
	}
	r.assertZeroLeaks(t)
}

func TestD3D11SurfaceColorInvalidFormatFault(t *testing.T) {
	r := newColorSurfaceRig(t)
	cfg := defaultSurfaceCfg(64, 64)
	cfg.Format = webgpu.TextureFormatR8Unorm
	err := r.dev.ConfigureSurfaceColor(r.h, cfg)
	if r.dev.Fault() == nil || !errors.Is(err, r.dev.Fault()) || len(r.calls) != 0 {
		t.Fatalf("invalid format: err=%v fault=%v calls=%v", err, r.dev.Fault(), r.calls)
	}
}
