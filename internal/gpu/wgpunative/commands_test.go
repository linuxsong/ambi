//go:build !wasm && !android && !ios

package wgpunative

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestMapReadErrorStageWithoutFault(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status uint32
		unmaps int
	}{
		{"map failed", 2, 0},
		{"nil address", requestStatusSuccess, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls, unmaps int
			d := &Device{faults: &faultSink{}, fn: &procs{
				bufferMapAsync: func(_ uintptr, _ uint64, _, _ uintptr, info callbackInfo) uint64 {
					complete(info.userdata1, tc.status, 0, nativeStringView{})
					return 0
				},
				bufferGetConstMapped: func(uintptr, uintptr, uintptr) unsafe.Pointer { return nil },
				bufferUnmap:          func(uintptr) { unmaps++ },
			}}
			d.MapRead(1, 0, 4, func(data []byte, err error) {
				calls++
				if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDevice || data != nil {
					t.Fatalf("MapRead = (%v, %v), stage %v, want nil data and device error", data, err, stage)
				}
			})
			if calls != 1 || d.Fault() != nil || unmaps != tc.unmaps {
				t.Fatalf("callbacks=%d, fault=%v, unmaps=%d", calls, d.Fault(), unmaps)
			}
		})
	}
}
