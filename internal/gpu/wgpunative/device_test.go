//go:build !wasm && !android && !ios

package wgpunative

import (
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestRequestDeviceFailureReleasesReturnedHandle(t *testing.T) {
	defer lateDeviceRelease.Store(lateDeviceRelease.Load())
	var released []uintptr
	var sink uintptr
	lib := &Library{fn: procs{
		createInstance:  func(unsafe.Pointer) uintptr { return 1 },
		instanceRelease: func(uintptr) {},
		instanceEnumerateAdapters: func(_ uintptr, _ *instanceEnumerateAdapterOptions, out *uintptr) uintptr {
			if out != nil {
				copy(unsafe.Slice(out, 2), []uintptr{2, 3})
			}
			return 2
		},
		adapterGetInfo: func(uintptr, *adapterInfo) uint32 { return 0 },
		adapterRelease: func(uintptr) {},
		adapterRequestDevice: func(adapter uintptr, desc *deviceDescriptor, cb callbackInfo) uint64 {
			sink = desc.deviceLostCallbackInfo.userdata1
			if adapter == 2 {
				completeDevice(cb.userdata1, 3, 42, nativeStringView{})
			} else {
				if !slices.Equal(released, []uintptr{42}) {
					t.Errorf("releases before retry = %v, want [42]", released)
				}
				completeDevice(cb.userdata1, 3, 0, nativeStringView{})
			}
			return 0
		},
		deviceRelease: func(handle uintptr) {
			if _, live := loadSink(sink); live {
				t.Error("device fault receiver still live during release")
			}
			released = append(released, handle)
		},
	}}
	_, report, err := OpenWithOptions(lib, nil, OpenOptions{AdapterOverride: "auto"})
	if err == nil || report.ErrorStage != webgpu.StageDevice || !slices.Equal(released, []uintptr{42}) {
		t.Fatalf("open error = %v, stage = %v, released = %v", err, report.ErrorStage, released)
	}
}

func TestOpenReportsDeviceMaxTextureDimension2D(t *testing.T) {
	openWithLimits := func(t *testing.T, adapterMax, deviceMax uint32, deviceStatus uint32, hasGetLimits bool) (*Device, *OpenReport) {
		t.Helper()
		var getLimits func(uintptr, *wgpuLimits) uint32
		if hasGetLimits {
			getLimits = func(dev uintptr, out *wgpuLimits) uint32 {
				if dev != 77 {
					t.Errorf("deviceGetLimits handle = %d, want 77", dev)
				}
				if out != nil {
					out.maxTextureDimension2D = deviceMax
				}
				return deviceStatus
			}
		}
		lib := &Library{
			deviceGetLimits: getLimits,
			fn: procs{
				createInstance:  func(unsafe.Pointer) uintptr { return 1 },
				instanceRelease: func(uintptr) {},
				instanceEnumerateAdapters: func(_ uintptr, _ *instanceEnumerateAdapterOptions, out *uintptr) uintptr {
					if out != nil {
						*out = 2
					}
					return 1
				},
				adapterGetInfo: func(_ uintptr, info *adapterInfo) uint32 {
					name := "mock-gpu"
					info.device = nativeStringView{data: uintptr(unsafe.Pointer(unsafe.StringData(name))), length: uintptr(len(name))}
					info.backendType = backendMetal
					info.adapterType = adapterTypeIntegratedGPU
					return statusSuccess
				},
				adapterInfoFreeMembers: func(adapterInfo) {},
				adapterGetLimits: func(_ uintptr, out *wgpuLimits) uint32 {
					out.maxTextureDimension2D = adapterMax
					return statusSuccess
				},
				adapterRequestDevice: func(_ uintptr, _ *deviceDescriptor, cb callbackInfo) uint64 {
					completeDevice(cb.userdata1, requestStatusSuccess, 77, nativeStringView{})
					return 0
				},
				deviceGetQueue:        func(uintptr) uintptr { return 88 },
				instanceProcessEvents: func(uintptr) {},
				queueRelease:          func(uintptr) {},
				deviceRelease:         func(uintptr) {},
				adapterRelease:        func(uintptr) {},
			},
		}
		dev, report, err := OpenWithOptions(lib, nil, OpenOptions{AdapterOverride: "auto"})
		if err != nil {
			t.Fatalf("OpenWithOptions failed: %v", err)
		}
		t.Cleanup(dev.Close)
		return dev, report
	}

	cases := []struct {
		name         string
		adapterMax   uint32
		deviceMax    uint32
		deviceStatus uint32
		hasGetLimits bool
		want         uint32
	}{
		{name: "adapter_16384_clamped_to_device_8192", adapterMax: 16384, deviceMax: 8192, deviceStatus: statusSuccess, hasGetLimits: true, want: 8192},
		{name: "device_4096_wins", adapterMax: 16384, deviceMax: 4096, deviceStatus: statusSuccess, hasGetLimits: true, want: 4096},
		{name: "device_get_limits_failure_caps_at_8192", adapterMax: 16384, deviceMax: 0, deviceStatus: 0, hasGetLimits: true, want: 8192},
		{name: "nil_get_limits_caps_adapter_16384", adapterMax: 16384, hasGetLimits: false, want: 8192},
		{name: "nil_get_limits_keeps_smaller_adapter_4096", adapterMax: 4096, hasGetLimits: false, want: 4096},
		{name: "zero_adapter_and_failed_device_defaults_8192", adapterMax: 0, deviceStatus: 0, hasGetLimits: true, want: 8192},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev, rep := openWithLimits(t, tc.adapterMax, tc.deviceMax, tc.deviceStatus, tc.hasGetLimits)
			if got := dev.AdapterInfo().MaxTextureDimension2D; got != tc.want {
				t.Fatalf("AdapterInfo().MaxTextureDimension2D = %d, want %d", got, tc.want)
			}
			if rep.Selected == nil || rep.Selected.MaxTextureDimension2D != tc.want {
				t.Fatalf("report.Selected.MaxTextureDimension2D = %+v, want %d", rep.Selected, tc.want)
			}
		})
	}
}
