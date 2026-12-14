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
