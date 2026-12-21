//go:build !wasm && !android && !ios

package wgpunative

import (
	"reflect"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestSurfaceCapabilitiesLayoutAndTypes(t *testing.T) {
	var caps surfaceCapabilities
	if got := unsafe.Sizeof(caps); got != 64 {
		t.Fatalf("sizeof(surfaceCapabilities) = %d, want 64", got)
	}
	for _, tc := range []struct {
		name    string
		offset  uintptr
		wantOff uintptr
		field   string
	}{
		{"formats", unsafe.Offsetof(caps.formats), 24, "formats"},
		{"presentModes", unsafe.Offsetof(caps.presentModes), 40, "presentModes"},
		{"alphaModes", unsafe.Offsetof(caps.alphaModes), 56, "alphaModes"},
	} {
		if tc.offset != tc.wantOff {
			t.Errorf("offsetof(%s) = %d, want %d", tc.name, tc.offset, tc.wantOff)
		}
		f, ok := reflect.TypeFor[surfaceCapabilities]().FieldByName(tc.field)
		if !ok || f.Type.Kind() != reflect.Uintptr {
			t.Errorf("field %s kind = %v, want uintptr", tc.field, f.Type)
		}
	}
}

func TestNativeU32Slice(t *testing.T) {
	vals := []uint32{formatBGRA8Unorm, alphaModeOpaque}
	atCap := make([]uint32, maxNativeU32SliceLen)
	atCap[0] = formatBGRA8Unorm
	atCap[maxNativeU32SliceLen-1] = alphaModeOpaque
	for _, tc := range []struct {
		name       string
		ptr, count uintptr
		want       []uint32
	}{
		{"zero ptr and count", 0, 0, nil},
		{"dangling sentinel zero count", 0x4, 0, nil},
		{"zero ptr nonzero count", 0, 3, nil},
		{"valid ptr zero count", uintptr(unsafe.Pointer(&vals[0])), 0, nil},
		{"valid slice", uintptr(unsafe.Pointer(&vals[0])), uintptr(len(vals)), vals},
		{"at cap", uintptr(unsafe.Pointer(&atCap[0])), maxNativeU32SliceLen, atCap},
		{"over cap", uintptr(unsafe.Pointer(&atCap[0])), maxNativeU32SliceLen + 1, nil},
		{"max uintptr count", uintptr(unsafe.Pointer(&vals[0])), ^uintptr(0), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := nativeU32Slice(tc.ptr, tc.count)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("nativeU32Slice(%#x, %d) len = %d, want len %d", tc.ptr, tc.count, len(got), len(tc.want))
			}
		})
	}
	runtime.KeepAlive(vals)
	runtime.KeepAlive(atCap)
}

func TestSurfaceCapabilitiesDanglingEmptyPtrGCStress(t *testing.T) {
	const danglingPtr uintptr = 0x4 // Rust's NonNull::dangling() alignment for uint32
	fn := &procs{
		surfaceGetCapabilities: func(_ uintptr, _ uintptr, caps *surfaceCapabilities) uint32 {
			*caps = surfaceCapabilities{
				formatCount:      0,
				formats:          danglingPtr,
				presentModeCount: 0,
				presentModes:     danglingPtr,
				alphaModeCount:   0,
				alphaModes:       danglingPtr,
			}
			return statusSuccess
		},
		surfaceCapsFreeMembers: func(surfaceCapabilities) {},
	}
	dev := &Device{fn: fn}

	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Go(func() {
		for !stop.Load() {
			runtime.GC()
		}
	})
	defer func() {
		stop.Store(true)
		wg.Wait()
	}()

	// Deepen the stack while keeping dangling uintptr values live in locals so
	// runtime stack copying and GC scanning inspect surfaceCapabilities frames.
	var recurse func(depth int)
	recurse = func(depth int) {
		var pad [64]uintptr
		pad[0] = danglingPtr
		if depth == 0 {
			caps := dev.SurfaceCapabilities(1)
			if len(caps.Formats) != 0 || len(caps.AlphaModes) != 0 {
				t.Errorf("unexpected capabilities for dangling empty lists: %+v", caps)
			}
			if _, _, err := probeSurfaceCompatibility(fn, 1, 1); err == nil {
				t.Error("probeSurfaceCompatibility accepted empty formats")
			}
			return
		}
		caps := surfaceCapabilities{
			formats:      danglingPtr,
			presentModes: danglingPtr,
			alphaModes:   danglingPtr,
		}
		recurse(depth - 1)
		runtime.KeepAlive(&caps)
		runtime.KeepAlive(&pad)
	}
	for range 16 {
		recurse(48)
	}
}

func TestSurfaceCapabilitiesZeroPtrWithNonZeroCount(t *testing.T) {
	dev := &Device{fn: &procs{
		surfaceGetCapabilities: func(_ uintptr, _ uintptr, caps *surfaceCapabilities) uint32 {
			*caps = surfaceCapabilities{
				formatCount:    2,
				formats:        0,
				alphaModeCount: 2,
				alphaModes:     0,
			}
			return statusSuccess
		},
		surfaceCapsFreeMembers: func(surfaceCapabilities) {},
	}}
	got := dev.SurfaceCapabilities(1)
	if len(got.Formats) != 0 || len(got.AlphaModes) != 0 {
		t.Fatalf("got %+v, want empty slices for nil native pointers", got)
	}

	formats := []uint32{formatBGRA8Unorm}
	modes := []uint32{alphaModeOpaque}
	dev.fn.surfaceGetCapabilities = func(_ uintptr, _ uintptr, caps *surfaceCapabilities) uint32 {
		*caps = surfaceCapabilities{
			formatCount:    uintptr(len(formats)),
			formats:        uintptr(unsafe.Pointer(&formats[0])),
			alphaModeCount: uintptr(len(modes)),
			alphaModes:     uintptr(unsafe.Pointer(&modes[0])),
		}
		return statusSuccess
	}
	got = dev.SurfaceCapabilities(1)
	runtime.KeepAlive(formats)
	runtime.KeepAlive(modes)
	if !slices.Equal(got.Formats, []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm}) ||
		!slices.Equal(got.AlphaModes, []webgpu.AlphaMode{webgpu.AlphaModeOpaque}) {
		t.Fatalf("got %+v, want BGRA8Unorm + Opaque", got)
	}

	// Valid non-empty formats paired with a dangling empty alphaModes sentinel
	// exercises the alphaModes loop in probeSurfaceCompatibility.
	const danglingPtr uintptr = 0x4
	probeFn := &procs{
		surfaceGetCapabilities: func(_ uintptr, _ uintptr, caps *surfaceCapabilities) uint32 {
			*caps = surfaceCapabilities{
				formatCount:    uintptr(len(formats)),
				formats:        uintptr(unsafe.Pointer(&formats[0])),
				alphaModeCount: 0,
				alphaModes:     danglingPtr,
			}
			return statusSuccess
		},
		surfaceCapsFreeMembers: func(surfaceCapabilities) {},
	}
	fmtChosen, alphaChosen, err := probeSurfaceCompatibility(probeFn, 1, 1)
	runtime.KeepAlive(formats)
	if err != nil || fmtChosen != webgpu.TextureFormatBGRA8Unorm || alphaChosen != webgpu.AlphaModeAuto {
		t.Fatalf("probeSurfaceCompatibility = (%v, %v, %v), want (BGRA8Unorm, AlphaModeAuto, nil)", fmtChosen, alphaChosen, err)
	}
}
