//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"errors"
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

	releaseOrder  []fakeReleaseEvent
	createCalls   int
	mwaCalls      int
	resizeCalls   int
	presentCalls  int
	testCalls     int
	getBufCalls   int
	waitCalls     int
	lastUsage     uint32
	lastResizeW   uint32
	lastResizeH   uint32
	lastResizeFmt uint32

	useRealBackbuf bool
	d3dDev         uintptr

	onCreate  func(factory, dev, hwnd uintptr, desc *dxgiSwapChainDesc1, out *uintptr) uint32
	onMWA     func(factory, hwnd uintptr, flags uint32) uint32
	onQISC2   func(sc1 uintptr, iid *windows.GUID, out *uintptr) uint32
	onSetLat  func(sc2 uintptr, maxLatency uint32) uint32
	onGetWait func(sc2 uintptr) uintptr
	onResize  func(sc uintptr, count, w, h, fmt, flags uint32) uint32
	onPresent func(sc1 uintptr, syncInterval, flags uint32, params *dxgiPresentParameters) uint32
	onGetBuf  func(sc uintptr, idx uint32, iid *windows.GUID, out *uintptr) uint32
	onWait    func(handles []windows.Handle, timeoutMS uint32) (uint32, error)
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
		r.lastResizeW, r.lastResizeH, r.lastResizeFmt = w, ht, fmt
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
			r.mu.Unlock()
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
	h.releaseCOM = func(ptr uintptr) {
		r.mu.Lock()
		if _, ok := r.sc1s[ptr]; ok {
			r.sc1s[ptr]--
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "sc1", ptr: ptr})
			r.mu.Unlock()
			return
		}
		if _, ok := r.sc2s[ptr]; ok {
			r.sc2s[ptr]--
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "sc2", ptr: ptr})
			r.mu.Unlock()
			return
		}
		if _, ok := r.fakeTexs[ptr]; ok {
			r.fakeTexs[ptr]--
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "tex", ptr: ptr})
			r.mu.Unlock()
			return
		}
		if r.realTexs[ptr] {
			delete(r.realTexs, ptr)
			r.releaseOrder = append(r.releaseOrder, fakeReleaseEvent{kind: "real_tex", ptr: ptr})
			r.mu.Unlock()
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
	for _, name := range []string{"CreateBindGroup", "WriteTexture", "CreateTextureView", "BeginRenderPass", "SetPipeline", "CopyTexToTex", "CopyTexToBuf", "Submit"} {
		t.Run("tombstone_"+name, func(t *testing.T) {
			d, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, rig.hooks(nil))
			rig.mu.Lock()
			rig.d3dDev = d.d3dDev
			rig.mu.Unlock()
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
			// Keep handle in table for WriteTexture/CreateTextureView/Copy* by simulating detach directly.
			if name == "WriteTexture" || name == "CreateTextureView" || name == "CopyTexToTex" || name == "CopyTexToBuf" {
				d.mu.Lock()
				if res, ok := d.lookupTextureLocked(tx); ok {
					res.detached = true
				}
				d.mu.Unlock()
			} else {
				_ = d.Present(s)
			}

			switch name {
			case "CreateBindGroup":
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
				d.mu.Lock()
				if vr, ok := d.lookupTextureViewLocked(vw); ok {
					vr.detached = true
				}
				d.mu.Unlock()
				d.SetPipeline(p, pipe)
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
			if d.Fault() == nil {
				t.Fatalf("expected Fault() for tombstone path %s", name)
			}
			d.ReleaseTextureView(vw)
			d.ReleaseCommandBuffer(preCmd)
			d.Close()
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
		gate.Store(false)
		close(release)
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

		relDone := make(chan struct{})
		go func() {
			dev.ReleaseSurface(s)
			close(relDone)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			dev.mu.Lock()
			res := dev.handles[uint64(s)].(*surfaceRes)
			retiring := res.retiringBundles > 0
			dev.mu.Unlock()
			if retiring {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("ReleaseSurface did not enter retireBundleInlineLocked")
			}
			time.Sleep(time.Millisecond)
		}
		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		// ReleaseSurface must observe closeState != deviceOpen and return before Close frees bundle.
		<-relDone
		gate.Store(false)
		close(release)
		<-closeDone
		dev.ReleaseTextureView(vw)
		dev.ReleaseCommandBuffer(cmd)
		rig.assertZeroLeaks(t)
	})
}
