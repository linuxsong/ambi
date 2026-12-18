//go:build darwin && arm64 && !ios

package metalnative

import (
	"crypto/sha256"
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
	inFlight      int
	maxInFlight   int
	hasPending    bool
	closed        bool
	closing       bool
}

func (d *Device) snapshot() deviceSnapshot {
	d.mu.Lock()
	live := len(d.handles)
	leaked := d.leakedOnClose
	nextSeq := d.nextSeq
	closed := d.closed
	closing := d.closing
	d.mu.Unlock()

	d.inFlight.mu.Lock()
	defCount := len(d.inFlight.deferred)
	compSeq := d.inFlight.completedSeq
	inFlight := d.inFlight.count
	maxInFlight := d.inFlight.cap
	d.inFlight.mu.Unlock()

	return deviceSnapshot{
		liveHandles:   live,
		deferred:      defCount,
		leakedOnClose: leaked,
		completedSeq:  compSeq,
		nextSeq:       nextSeq,
		inFlight:      inFlight,
		maxInFlight:   maxInFlight,
		hasPending:    inFlight > 0,
		closed:        closed,
		closing:       closing,
	}
}

func (d *Device) injectNextCmdBufferError(code int64) {
	d.mu.Lock()
	d.testCmdErrCode = code
	d.mu.Unlock()
}

func (d *Device) injectDropNextCompletion() {
	d.mu.Lock()
	d.testDropNextCompletion = true
	d.mu.Unlock()
}

func setCompletionGateForTest(t *testing.T, fn func(devID, epoch, seq uint64, abort <-chan struct{})) {
	t.Helper()
	if fn == nil {
		testCompletionGate.Store(nil)
		return
	}
	testCompletionGate.Store(&fn)
	t.Cleanup(func() { testCompletionGate.Store(nil) })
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

	if got := EmbeddedMSLSHA256(); got != ExpectedMSLSHA256 {
		t.Fatalf("embedded MSL sha256 = %s, want %s", got, ExpectedMSLSHA256)
	}
}

func TestEncoderTouchInlineCapAndSlowPath(t *testing.T) {
	var enc encoderRes
	enc.touched = enc.inlineTouched[:0]
	enc.touch(nil)
	if len(enc.touched) != 0 || enc.touchedSet != nil {
		t.Fatalf("touch(nil) mutated state: len=%d set=%v", len(enc.touched), enc.touchedSet != nil)
	}

	const inlineCap = len(enc.inlineTouched)
	seqs := make([]uint64, inlineCap+4)
	// Fill up to exact inline capacity (cap).
	for i := 0; i < inlineCap; i++ {
		enc.touch(&seqs[i])
	}
	// Duplicate touch inside inline fast path must not allocate touchedSet or grow touched.
	enc.touch(&seqs[0])
	enc.touch(&seqs[inlineCap-1])
	if len(enc.touched) != inlineCap || enc.touchedSet != nil {
		t.Fatalf("at inline cap: len=%d set=%v, want len=%d set=false", len(enc.touched), enc.touchedSet != nil, inlineCap)
	}

	// Touch cap+1 to spill into touchedSet slow path.
	enc.touch(&seqs[inlineCap])
	if len(enc.touched) != inlineCap+1 || len(enc.touchedSet) != inlineCap+1 {
		t.Fatalf("at cap+1: len=%d setLen=%d, want %d", len(enc.touched), len(enc.touchedSet), inlineCap+1)
	}
	// Duplicate touch on slow path must deduplicate; additional unique touches must append.
	enc.touch(&seqs[0])
	enc.touch(&seqs[inlineCap])
	enc.touch(&seqs[inlineCap+1])
	if len(enc.touched) != inlineCap+2 || len(enc.touchedSet) != inlineCap+2 {
		t.Fatalf("after slow-path dedup+append: len=%d setLen=%d, want %d", len(enc.touched), len(enc.touchedSet), inlineCap+2)
	}
}
