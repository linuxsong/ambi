//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openLavapipeOrSkip(t *testing.T, opts OpenOptions) (*Device, *OpenReport) {
	t.Helper()
	requireVulkanLoaderForTest(t, os.Getenv(validationEnv) == "1")
	dev, rep, err := OpenWithOptions(opts)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, os.Getenv(validationEnv) == "1")
	}
	if err != nil {
		t.Fatalf("OpenWithOptions(%+v) failed: %v", opts, err)
	}
	return dev, rep
}

func TestOpenWithOptionsAndAdapterSelectionLavapipe(t *testing.T) {
	t.Setenv(AdapterEnv, "")
	t.Setenv(InfoEnv, "")
	requireVulkanLoaderForTest(t, false)

	dev, rep := openLavapipeOrSkip(t, OpenOptions{SuppressDiagnosticPrint: true, MaxInFlight: 3})
	if dev == nil || rep == nil {
		t.Fatalf("unexpected nil dev/rep: dev=%v rep=%v", dev, rep)
	}
	if dev.OpenReport() != rep || rep.Backend != webgpu.BackendVulkan || rep.MaxInFlight != 3 || dev.MaxInFlight() != 3 || dev.Epoch() == 0 {
		t.Fatalf("unexpected report/tracker: rep=%+v maxInFlight=%d epoch=%d", rep, dev.MaxInFlight(), dev.Epoch())
	}
	info := dev.AdapterInfo()
	if info.Backend != webgpu.BackendVulkan || info.Name == "" || rep.DeviceUUID == "" || rep.ChannelBFeatures == nil {
		t.Fatalf("incomplete adapter/report metadata: info=%+v rep=%+v", info, rep)
	}
	if dev.Fault() != nil || dev.DeviceLost() {
		t.Fatalf("fresh device unhealthy: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
	}
	dev.WaitIdle()
	dev.Close()
	dev.Close() // idempotent
	dev.WaitIdle()

	// Check whether all enumerated compatible adapters are software; only then
	// assert that hardware filtering fails at StageAdapter with ErrNoAdapter.
	allSoftware := true
	for _, c := range rep.Candidates {
		if c.Status != "rejected" && !c.Info.Software {
			allSoftware = false
			break
		}
	}
	if allSoftware {
		_, _, err := OpenWithOptions(OpenOptions{AdapterOverride: "hardware", SuppressDiagnosticPrint: true})
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter || !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("hardware filter on software-only host = (%v, ok=%v, err=%v), want StageAdapter+ErrNoAdapter", st, ok, err)
		}
	}

	// Verify software, vendor:device, substring filtering, and AMBI_GPU_INFO=1 output.
	vendorDevFilter := fmt.Sprintf("0x%x:%x", info.VendorID, info.DeviceID)
	nameToken := strings.ToLower(info.Name)
	if len(nameToken) > 4 {
		nameToken = nameToken[:4]
	}
	for _, filter := range []string{"software", vendorDevFilter, nameToken} {
		t.Run("filter_"+filter, func(t *testing.T) {
			t.Setenv(InfoEnv, "1")
			var diagBuf bytes.Buffer
			d, r, err := openWithOptionsWith(
				func() (vkProbeAPI, error) {
					loader, lerr := defaultVulkanLoader()
					if lerr != nil {
						return nil, lerr
					}
					return realVKProbeAPI{loader: loader}, nil
				},
				func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
				OpenOptions{AdapterOverride: filter},
				&diagBuf,
				false,
			)
			if err != nil {
				t.Fatalf("filter %q failed: %v", filter, err)
			}
			defer d.Close()
			if r.Selected == nil || !strings.Contains(diagBuf.String(), "selected_adapter: "+r.Selected.Name) {
				t.Fatalf("diagnostic report missing selected adapter for %q:\n%s", filter, diagBuf.String())
			}
		})
	}
}

func TestDeviceMemoryAllocatorOnLavapipe(t *testing.T) {
	requireVulkanLoaderForTest(t, true)
	beforeCollectors := activeDebugCollectorCount()
	var diagBuf bytes.Buffer
	dev, rep, err := openWithOptionsWith(
		func() (vkProbeAPI, error) {
			loader, lerr := defaultVulkanLoader()
			if lerr != nil {
				return nil, lerr
			}
			return realVKProbeAPI{loader: loader}, nil
		},
		func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
		OpenOptions{SuppressDiagnosticPrint: true},
		&diagBuf,
		true,
	)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, true)
	}
	if errors.Is(err, errValidationLayerUnavailable) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" || os.Getenv("AMBI_VK_VALIDATION") == "1" {
			t.Fatalf("VK_LAYER_KHRONOS_validation required but missing: %v", err)
		}
		t.Skipf("VK_LAYER_KHRONOS_validation not installed")
	}
	if err != nil {
		t.Fatalf("open with validation failed: %v", err)
	}
	if rep.MaxMemoryAllocationCount == 0 {
		t.Fatalf("expected non-zero maxMemoryAllocationCount: %+v", rep)
	}

	// Sub-allocation reuse across DeviceLocal, HostUpload, and HostReadback buckets.
	dlBuf1 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 256})
	dlBuf2 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 256})
	if dlBuf1 == 0 || dlBuf2 == 0 {
		t.Fatalf("create DeviceLocal buffers failed: %v", dev.Fault())
	}
	b1 := dev.handles[uint64(dlBuf1)].(*bufferRes)
	b2 := dev.handles[uint64(dlBuf2)].(*bufferRes)
	if b1.block.mem != b2.block.mem {
		t.Fatalf("expected sub-allocation reuse in same DeviceLocal slab: %d != %d", b1.block.mem, b2.block.mem)
	}
	uploadBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageUniform | webgpu.BufferUsageVertex, Size: 512})
	if uploadBuf == 0 {
		t.Fatalf("create HostUpload buffer failed: %v", dev.Fault())
	}
	uBuf := dev.handles[uint64(uploadBuf)].(*bufferRes)
	if len(uBuf.block.mapped) < 512 {
		t.Fatalf("expected mapped HostUpload buffer, got len=%d", len(uBuf.block.mapped))
	}
	dev.WriteBuffer(uploadBuf, 0, []byte{0x5a})

	readBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 512})
	if readBuf == 0 {
		t.Fatalf("create HostReadback buffer failed: %v", dev.Fault())
	}
	var readErr error
	dev.MapRead(readBuf, 0, 512, func(_ []byte, err error) { readErr = err })
	if readErr != nil {
		t.Fatalf("MapRead failed: %v", readErr)
	}

	// Optimal image creation and binding (separate memKindOptimalImage bucket).
	img := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 64, Height: 64, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if img == 0 {
		t.Fatalf("create optimal RGBA8 image failed: %v", dev.Fault())
	}
	imgRes := dev.handles[uint64(img)].(*imageRes)
	if imgRes.block.mem == b1.block.mem {
		t.Fatalf("expected optimal image in separate bucket from buffer")
	}
	r8Img := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 32, Height: 32, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	if r8Img == 0 {
		t.Fatalf("create optimal R8 image failed: %v", dev.Fault())
	}

	// Dedicated allocation (> slabSize/2 for HostUpload 8 MiB slab -> 5 MiB).
	dedBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageVertex, Size: 5 << 20})
	if dedBuf == 0 {
		t.Fatalf("create dedicated buffer failed: %v", dev.Fault())
	}
	if dev.handles[uint64(dedBuf)].(*bufferRes).block.dedicated == nil {
		t.Fatalf("expected dedicated allocation for 5 MiB HostUpload buffer, got slab")
	}

	// Destroy buffers/images and verify allocator coalescing & zero leak on Close().
	dev.ReleaseBuffer(dlBuf1)
	dev.ReleaseBuffer(dlBuf2)
	dev.ReleaseBuffer(uploadBuf)
	dev.ReleaseBuffer(readBuf)
	dev.ReleaseTexture(img)
	dev.ReleaseTexture(r8Img)
	dev.ReleaseBuffer(dedBuf)

	dev.Close()
	if dev.memAlloc.allocCount != 0 {
		t.Fatalf("allocCount after Close = %d, want 0", dev.memAlloc.allocCount)
	}
	if activeDebugCollectorCount() != beforeCollectors {
		t.Fatalf("debug collector leaked: before=%d after=%d", beforeCollectors, activeDebugCollectorCount())
	}
	if dev.Fault() != nil || dev.DeviceLost() {
		t.Fatalf("unexpected device fault after clean Close: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
	}
	enabled, syncValEnabled, errs, warns, text := dev.ValidationSummary()
	if !enabled || !syncValEnabled || errs != 0 || warns != 0 {
		t.Fatalf("validation summary = (enabled=%v syncVal=%v errs=%d warns=%d): %s", enabled, syncValEnabled, errs, warns, text)
	}
}

func TestDeviceLifecycleFakeAPIAndFaults(t *testing.T) {
	openFake := func(fake *fakeVulkanState, opts OpenOptions, enableVal bool) (*Device, *OpenReport, error) {
		return openWithOptionsWith(
			func() (vkProbeAPI, error) { return fake, nil },
			func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
			opts,
			&bytes.Buffer{},
			enableVal,
		)
	}

	t.Run("missing_debug_utils_maps_to_stage_library", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.instanceExts = nil
		_, rep, err := openFake(fake, OpenOptions{}, true)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageLibrary || rep.ErrorStage != webgpu.StageLibrary {
			t.Fatalf("missing debug_utils stage = (%v, ok=%v, rep=%v, err=%v)", st, ok, rep.ErrorStage, err)
		}
	})

	t.Run("enum_physical_devices_wraps_err_no_adapter", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.failEnumPhys = vkErrorOutOfHostMemory
		_, rep, err := openFake(fake, OpenOptions{}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter || rep.ErrorStage != webgpu.StageAdapter || !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("enum fail = (stage=%v ok=%v rep=%v err=%v), want StageAdapter+ErrNoAdapter", st, ok, rep.ErrorStage, err)
		}
	})

	t.Run("candidate_create_device_fallback_and_all_fail_stage_device", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.physDevices = append(fake.physDevices, fakePhysDevice{
			handle:            0x44,
			name:              "backup-1.2",
			apiVersion:        vkAPIVersion12,
			timelineSemaphore: true,
			queueFlags:        vkQueueGraphicsBit,
		})
		fake.failCreateDevN = 1
		fake.createDevErr = vkErrorOutOfDeviceMemory
		dev, rep, err := openFake(fake, OpenOptions{}, false)
		if err != nil {
			t.Fatalf("expected fallback to second candidate, got %v", err)
		}
		defer dev.Close()
		if rep.Candidates[0].Status != "rejected" || rep.Candidates[2].Status != "failed" || rep.Candidates[3].Status != "selected" {
			t.Fatalf("unexpected candidate statuses: %+v", rep.Candidates)
		}

		// All candidates fail device creation -> StageDevice, NOT ErrNoAdapter.
		fakeFail := newDefaultFakeVulkan()
		fakeFail.failCreateDevice = vkErrorOutOfDeviceMemory
		before := activeDebugCollectorCount()
		_, repFail, err := openFake(fakeFail, OpenOptions{}, true)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice || errors.Is(err, webgpu.ErrNoAdapter) || repFail.ErrorStage != webgpu.StageDevice {
			t.Fatalf("all-fail device stage = (%v, ok=%v, err=%v)", st, ok, err)
		}
		if activeDebugCollectorCount() != before {
			t.Fatalf("leaked collector after open failure: before=%d after=%d", before, activeDebugCollectorCount())
		}
	})

	t.Run("bind_and_scratch_failures_rollback", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		calls := 0
		_, _, err := openWithOptionsWith(
			func() (vkProbeAPI, error) { return fake, nil },
			func() (*vkABIScratch, error) {
				calls++
				if calls == 2 {
					return nil, errors.New("dev scratch oom")
				}
				return newVKABIScratch(defaultScratchCap)
			},
			OpenOptions{},
			&bytes.Buffer{},
			false,
		)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
			t.Fatalf("devScratch failure stage = (%v, ok=%v, err=%v)", st, ok, err)
		}
		if !slices.Contains(fake.events, "destroyDevice") || !slices.Contains(fake.events, "destroyInstance") {
			t.Fatalf("expected reverse cleanup on devScratch failure, events=%v", fake.events)
		}

		fake = newDefaultFakeVulkan()
		dev, _, err := openFake(fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()

		fake.failCreateBuffer = vkErrorOutOfHostMemory
		if h := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 256}); h != 0 {
			t.Fatal("expected CreateBuffer failure")
		}
		fake.failCreateBuffer = vkSuccess
		fake.failBindBuffer = vkErrorOutOfDeviceMemory
		dev.healthState.Store(uint32(deviceHealthy))
		dev.fault = nil
		if h := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 256}); h != 0 {
			t.Fatal("expected bindBufferMemory failure")
		}
		fake.failBindBuffer = vkSuccess
		if len(dev.handles) != 0 {
			t.Fatalf("leaked handles after bind failure: %d", len(dev.handles))
		}

		fake.failCreateImage = vkErrorOutOfHostMemory
		dev.healthState.Store(uint32(deviceHealthy))
		dev.fault = nil
		if h := dev.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm}); h != 0 {
			t.Fatal("expected CreateTexture failure")
		}
		fake.failCreateImage = vkSuccess
		fake.failBindImage = vkErrorOutOfDeviceMemory
		dev.healthState.Store(uint32(deviceHealthy))
		dev.fault = nil
		if h := dev.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm}); h != 0 {
			t.Fatal("expected bindImageMemory failure")
		}
		fake.failBindImage = vkSuccess
		if len(dev.handles) != 0 {
			t.Fatalf("leaked handles after image bind failure: %d", len(dev.handles))
		}
		// Test flush/invalidate error latching into deviceFaulted / deviceLost.
		fake.nonCoherentAtom = 64
		dev.memAlloc.nonCoherentAtomSize = 64
		dev.healthState.Store(uint32(deviceHealthy))
		dev.fault = nil
		blk := &memBlock{mem: 99, size: 64, allocSize: 64, allocationSize: 64, coherent: false, mapped: make([]byte, 64)}
		fake.failFlush = vkErrorOutOfDeviceMemory
		if res := dev.memAlloc.flushRange(blk, 0, 64); res == vkSuccess {
			t.Fatal("expected flush failure")
		} else {
			dev.recordVKResult("vkFlushMappedMemoryRanges", res)
		}
		if dev.Fault() == nil || dev.DeviceLost() {
			t.Fatalf("expected flush fault without lost: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}
		fake.failInvalidate = vkErrorDeviceLost
		if res := dev.memAlloc.invalidateRange(blk, 0, 64); res == vkSuccess {
			t.Fatal("expected invalidate failure")
		} else {
			dev.recordVKResult("vkInvalidateMappedMemoryRanges", res)
		}
		if !dev.DeviceLost() {
			t.Fatalf("expected invalidate DEVICE_LOST latch: lost=%v", dev.DeviceLost())
		}
	})

	t.Run("fake_host_upload_mapping_and_self_selected_dedicated_info", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		t.Cleanup(fake.freeAllMapped)
		dev, _, err := openFake(fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()

		// HostUpload mapping backed by safe C heap memory + write/read check.
		upload := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 256})
		if upload == 0 {
			t.Fatalf("HostUpload buffer create failed: %v", dev.Fault())
		}
		uBuf := dev.handles[uint64(upload)].(*bufferRes)
		if len(uBuf.block.mapped) != 256 {
			t.Fatalf("HostUpload mapping len = %d, want 256", len(uBuf.block.mapped))
		}
		uBuf.block.mapped[0] = 0x3c
		if uBuf.block.mapped[0] != 0x3c {
			t.Fatalf("unexpected mapped byte: %#x", uBuf.block.mapped[0])
		}
		dev.ReleaseBuffer(upload)

		// mapMemory failure rolls back allocCount and destroys buffer handle.
		fake.failMapMem = vkErrorMemoryMapFailed
		dev.memAlloc.close()
		if h := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 256}); h != 0 || dev.memAlloc.allocCount != 0 {
			t.Fatalf("map failure rollback mismatch: h=%d allocCount=%d", h, dev.memAlloc.allocCount)
		}
		fake.failMapMem = vkSuccess
		dev.healthState.Store(uint32(deviceHealthy))
		dev.fault = nil

		// Large buffer (> slabSize/2 for 8 MiB HostUpload slab) with prefers/requires=false
		// must still chain VkMemoryDedicatedAllocateInfo with the created buffer handle.
		fake.bufReqSize = 5 << 20
		fake.dedicatedReq = false
		dedBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageVertex, Size: 5 << 20})
		if dedBuf == 0 {
			t.Fatalf("self-selected dedicated buffer failed: %v", dev.Fault())
		}
		vkBufHandle := dev.handles[uint64(dedBuf)].(*bufferRes).vkBuf
		if !fake.lastAllocHasDed || fake.lastDedBuffer != vkBufHandle || fake.lastDedImage != 0 {
			t.Fatalf("expected dedicated info for buffer %d, got has=%v buf=%d img=%d",
				vkBufHandle, fake.lastAllocHasDed, fake.lastDedBuffer, fake.lastDedImage)
		}
		dev.ReleaseBuffer(dedBuf)
		if len(fake.mappedAddrs) != 0 {
			t.Fatalf("leaked fake mapped allocations: %d", len(fake.mappedAddrs))
		}
	})

	t.Run("close_wait_idle_device_lost_and_non_lost_oom", func(t *testing.T) {
		// Case 1: vkDeviceWaitIdle returns VK_ERROR_DEVICE_LOST on Close().
		fake := newDefaultFakeVulkan()
		before := activeDebugCollectorCount()
		dev, _, err := openFake(fake, OpenOptions{}, true)
		if err != nil {
			t.Fatal(err)
		}
		if dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 256}) == 0 {
			t.Fatal(dev.Fault())
		}
		if dev.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm}) == 0 {
			t.Fatal(dev.Fault())
		}
		fake.events = nil
		fake.recordWaitIdleEvent = true
		fake.failWaitIdle = vkErrorDeviceLost
		dev.Close()
		if !dev.DeviceLost() || dev.Fault() == nil || dev.memAlloc.allocCount != 0 || activeDebugCollectorCount() != before {
			t.Fatalf("lost Close mismatch: lost=%v fault=%v allocCount=%d collectors=%d/%d",
				dev.DeviceLost(), dev.Fault(), dev.memAlloc.allocCount, activeDebugCollectorCount(), before)
		}
		if len(fake.events) == 0 || fake.events[0] != "deviceWaitIdle" {
			t.Fatalf("expected deviceWaitIdle first on Close, got %v", fake.events)
		}
		wantTail := []string{
			"destroyRenderPass", "destroyRenderPass", "destroyRenderPass",
			"destroyRenderPass", "destroyRenderPass", "destroyRenderPass",
			"destroySemaphore", "destroySemaphore", "destroyCommandPool",
			"freeMemory", "freeMemory",
			"destroyDevice", "destroyDebugMessenger", "destroyInstance",
		}
		if len(fake.events) != 3+len(wantTail) || !slices.Equal(fake.events[3:], wantTail) {
			t.Fatalf("Close teardown order mismatch: got=%v want tail=%v", fake.events, wantTail)
		}
		if !slices.Contains(fake.events[1:3], "destroyBuffer") || !slices.Contains(fake.events[1:3], "destroyImage") {
			t.Fatalf("expected destroyBuffer and destroyImage before init object teardown, got=%v", fake.events)
		}

		// Case 2: vkDeviceWaitIdle returns non-DEVICE_LOST OOM -> latches deviceFaulted, NOT deviceLost, and still cleans up.
		for _, oom := range []int32{vkErrorOutOfHostMemory, vkErrorOutOfDeviceMemory} {
			fake2 := newDefaultFakeVulkan()
			before2 := activeDebugCollectorCount()
			dev2, _, err := openFake(fake2, OpenOptions{}, true)
			if err != nil {
				t.Fatal(err)
			}
			if dev2.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 256}) == 0 {
				t.Fatal(dev2.Fault())
			}
			fake2.failWaitIdle = oom
			dev2.Close()
			if dev2.Fault() == nil || dev2.DeviceLost() || dev2.memAlloc.allocCount != 0 || activeDebugCollectorCount() != before2 {
				t.Fatalf("OOM(%d) Close mismatch: fault=%v lost=%v allocCount=%d collectors=%d/%d",
					oom, dev2.Fault(), dev2.DeviceLost(), dev2.memAlloc.allocCount, activeDebugCollectorCount(), before2)
			}
		}

		// Case 3: already-lost device skips vkDeviceWaitIdle during Close().
		fake3 := newDefaultFakeVulkan()
		dev3, _, err := openFake(fake3, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		dev3.recordDeviceLost(errors.New("prior loss"))
		fake3.waitIdleCalls = 0
		dev3.Close()
		if fake3.waitIdleCalls != 0 {
			t.Fatalf("Close called vkDeviceWaitIdle %d times on already-lost device", fake3.waitIdleCalls)
		}
	})

	t.Run("concurrent_close_waitidle_fault_race_free", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		dev, _, err := openFake(fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(3)
			go func() {
				defer wg.Done()
				dev.WaitIdle()
			}()
			go func() {
				defer wg.Done()
				_ = dev.Fault()
				_ = dev.DeviceLost()
			}()
			go func() {
				defer wg.Done()
				dev.Close()
			}()
		}
		wg.Wait()
	})
}
