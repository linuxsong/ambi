//go:build darwin && arm64 && !ios

package metalnative

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

type deviceSnapshot struct {
	liveHandles   int
	deferred      int
	leakedOnClose int
	completedSeq  uint64
	nextSeq       uint64
	hasPending    bool
	closed        bool
	closing       bool
}

func (d *Device) snapshot() deviceSnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return deviceSnapshot{
		liveHandles:   len(d.handles),
		deferred:      len(d.deferred),
		leakedOnClose: d.leakedOnClose,
		completedSeq:  d.completedSeq,
		nextSeq:       d.nextSeq,
		hasPending:    d.pending != 0,
		closed:        d.closed,
		closing:       d.closing,
	}
}

func (d *Device) injectNextCmdBufferError(code int64) {
	d.mu.Lock()
	d.testCmdErrCode = code
	d.mu.Unlock()
}

func registerTestShader(t *testing.T, wgsl string, spec shaderModuleSpec) {
	t.Helper()
	sum := sha256.Sum256([]byte(wgsl))
	testShaderMu.Lock()
	if testShaders == nil {
		testShaders = make(map[[32]byte]shaderModuleSpec)
	}
	testShaders[sum] = spec
	testShaderMu.Unlock()
	t.Cleanup(func() {
		testShaderMu.Lock()
		delete(testShaders, sum)
		testShaderMu.Unlock()
	})
}

func TestMetalABISizesAndConversions(t *testing.T) {
	if got := unsafe.Sizeof(mtlOrigin{}); got != 24 {
		t.Fatalf("sizeof(mtlOrigin) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(mtlSize{}); got != 24 {
		t.Fatalf("sizeof(mtlSize) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(mtlRegion{}); got != 48 {
		t.Fatalf("sizeof(mtlRegion) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(mtlScissorRect{}); got != 32 {
		t.Fatalf("sizeof(mtlScissorRect) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(mtlClearColor{}); got != 32 {
		t.Fatalf("sizeof(mtlClearColor) = %d, want 32", got)
	}

	// Verify channel write mask bit transposition between WebGPU and Metal.
	cases := []struct {
		in   webgpu.ColorWriteMask
		want uint64
	}{
		{0, 0},
		{0x01, mtlColorWriteMaskRed},
		{0x02, mtlColorWriteMaskGreen},
		{0x04, mtlColorWriteMaskBlue},
		{0x08, mtlColorWriteMaskAlpha},
		{0x05, mtlColorWriteMaskRed | mtlColorWriteMaskBlue},
		{webgpu.ColorWriteAll, mtlColorWriteMaskAll},
	}
	for _, tc := range cases {
		if got := toMetalColorWriteMask(tc.in); got != tc.want {
			t.Fatalf("toMetalColorWriteMask(%#x) = %#x, want %#x", uint64(tc.in), got, tc.want)
		}
	}

	sum := sha256.Sum256([]byte(ambiMSLSource))
	if got := hex.EncodeToString(sum[:]); got != ambiMSLSHA256 {
		t.Fatalf("embedded MSL sha256 = %s, want %s", got, ambiMSLSHA256)
	}
}
