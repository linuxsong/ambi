//go:build linux && !android && (amd64 || arm64)

package wgpunative

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Check the native call ABI with a C caller/callee. Calling a Go callback
// through a purego binding alone could hide a matching pair of ABI errors.
func TestNativeByValueABI(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("cc unavailable")
	}
	path := filepath.Join(t.TempDir(), "native_abi.so")
	if output, err := exec.CommandContext(t.Context(), cc, "-shared", "-fPIC", "-o", path, "testdata/native_abi.c").CombinedOutput(); err != nil {
		t.Fatalf("compile C ABI fixture: %v: %s", err, output)
	}
	library, err := purego.Dlopen(path, purego.RTLD_LOCAL|purego.RTLD_NOW)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(library)

	var getMarkers func() *[4]uint32
	purego.RegisterLibFunc(&getMarkers, library, "ambi_abi_markers")
	markers := getMarkers()

	t.Run("StringView", func(t *testing.T) {
		var check func(nativeStringView) uint32
		purego.RegisterLibFunc(&check, library, "ambi_abi_check_string_view")
		view := nativeStringView{data: uintptr(unsafe.Pointer(&markers[0])), length: 0x123456789abcdef0}
		if check(view) != 1 {
			t.Fatalf("C misread StringView %+v", view)
		}
	})

	t.Run("BufferMap", func(t *testing.T) {
		var bindings procs
		purego.RegisterLibFunc(&bindings.bufferMapAsync, library, "ambi_abi_buffer_map_async")
		initCallbacks()
		token := newToken()
		result := &asyncResult{}
		receivers.Store(token, result)
		defer receivers.Delete(token)

		info := callbackInfo{
			nextInChain: unsafe.Pointer(&markers[1]),
			mode:        callbackModeAllowProcessEvents,
			callback:    callbacks.bufferMap,
			userdata1:   token,
			userdata2:   uintptr(unsafe.Pointer(&markers[2])),
		}
		const wantFuture uint64 = 0xfedcba9876543210
		if got := bindings.bufferMapAsync(uintptr(unsafe.Pointer(&markers[0])), mapModeRead, 23, 41, info); got != wantFuture {
			t.Errorf("buffer map returned WGPUFuture %#x, want %#x", got, wantFuture)
		}
		if want := (asyncResult{done: true, status: 7, msg: "message from C"}); *result != want {
			t.Errorf("C callback delivered %+v, want %+v", *result, want)
		}
	})

	t.Run("AdapterInfo", func(t *testing.T) {
		var copyInfo func(adapterInfo, *adapterInfo)
		purego.RegisterLibFunc(&copyInfo, library, "ambi_abi_copy_adapter_info")
		want := adapterInfo{
			nextInChain:  unsafe.Pointer(&markers[3]),
			vendor:       nativeStringView{data: uintptr(unsafe.Pointer(&markers[0])), length: 7},
			architecture: nativeStringView{data: uintptr(unsafe.Pointer(&markers[1])), length: 8},
			device:       nativeStringView{data: uintptr(unsafe.Pointer(&markers[2])), length: 9},
			description:  nativeStringView{data: uintptr(unsafe.Pointer(&markers[3])), length: 10},
			backendType:  11, adapterType: 12, vendorID: 13, deviceID: 14, subgroupMinSize: 15, subgroupMaxSize: 16,
		}
		var got adapterInfo
		copyInfo(want, &got)
		if got != want {
			t.Errorf("C read AdapterInfo %+v, want %+v", got, want)
		}
	})

	t.Run("SurfaceCapabilities", func(t *testing.T) {
		var copyCaps func(surfaceCapabilities, *surfaceCapabilities)
		purego.RegisterLibFunc(&copyCaps, library, "ambi_abi_copy_surface_caps")
		want := surfaceCapabilities{
			nextInChain: unsafe.Pointer(&markers[0]), usages: 0x13579abcdef02468,
			formatCount: 5, formats: uintptr(unsafe.Pointer(&markers[1])),
			presentModeCount: 7, presentModes: uintptr(unsafe.Pointer(&markers[2])),
			alphaModeCount: 9, alphaModes: uintptr(unsafe.Pointer(&markers[3])),
		}
		var got surfaceCapabilities
		copyCaps(want, &got)
		if got != want {
			t.Errorf("C read SurfaceCapabilities %+v, want %+v", got, want)
		}
	})

	t.Run("LogCallback", func(t *testing.T) {
		var invoke func(cb, userdata uintptr) uint32
		purego.RegisterLibFunc(&invoke, library, "ambi_abi_invoke_log_callback")
		initCallbacks()
		var buf bytes.Buffer
		wgpuLog.writeMu.Lock()
		prev := wgpuLog.writer
		wgpuLog.writer = &buf
		wgpuLog.writeMu.Unlock()
		t.Cleanup(func() {
			wgpuLog.writeMu.Lock()
			wgpuLog.writer = prev
			wgpuLog.writeMu.Unlock()
		})
		if got := invoke(callbacks.log, uintptr(unsafe.Pointer(&markers[2]))); got != 1 {
			t.Fatalf("ambi_abi_invoke_log_callback = %d, want 1", got)
		}
		if got := buf.String(); got != "[wgpu warn] log from C\n" {
			t.Fatalf("C log callback delivered %q, want %q", got, "[wgpu warn] log from C\n")
		}
	})
}
