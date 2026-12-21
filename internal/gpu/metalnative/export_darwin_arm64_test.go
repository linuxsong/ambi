//go:build darwin && arm64 && !ios

package metalnative

import (
	"crypto/sha256"
	"reflect"
	"runtime"
	"structs"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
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
	closedFlag    bool
	closing       bool
}

func (d *Device) snapshot() deviceSnapshot {
	d.mu.Lock()
	live := len(d.handles)
	leaked := d.leakedOnClose
	nextSeq := d.nextSeq
	cs := d.closeStateValue()
	closed := cs != deviceOpen
	closing := cs == deviceClosingDraining || cs == deviceClosingAwaitingReads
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
		closedFlag:    d.Closed(),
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
	if got := unsafe.Sizeof(cgSize{}); got != 16 {
		t.Fatalf("sizeof(cgSize) = %d, want 16", got)
	}
	if off := unsafe.Offsetof(mtlRegion{}.Size); off != 24 {
		t.Fatalf("offsetof(mtlRegion.Size) = %d, want 24", off)
	}
	if off := unsafe.Offsetof(mtlScissorRect{}.Height); off != 24 {
		t.Fatalf("offsetof(mtlScissorRect.Height) = %d, want 24", off)
	}
	if off := unsafe.Offsetof(mtlClearColor{}.Alpha); off != 24 {
		t.Fatalf("offsetof(mtlClearColor.Alpha) = %d, want 24", off)
	}
	if off := unsafe.Offsetof(cgSize{}.Width); off != 0 {
		t.Fatalf("offsetof(cgSize.Width) = %d, want 0", off)
	}
	if off := unsafe.Offsetof(cgSize{}.Height); off != 8 {
		t.Fatalf("offsetof(cgSize.Height) = %d, want 8", off)
	}

	hostLayoutType := reflect.TypeFor[structs.HostLayout]()
	for _, ty := range []reflect.Type{
		reflect.TypeFor[completionBlockDescriptor](),
		reflect.TypeFor[completionBlockLiteral](),
		reflect.TypeFor[mtlOrigin](),
		reflect.TypeFor[mtlSize](),
		reflect.TypeFor[mtlRegion](),
		reflect.TypeFor[mtlScissorRect](),
		reflect.TypeFor[mtlClearColor](),
		reflect.TypeFor[cgSize](),
		reflect.TypeFor[metalABIScratch](),
	} {
		hasHostLayout := false
		for f := range ty.Fields() {
			if f.Type == hostLayoutType {
				hasHostLayout = true
				break
			}
		}
		if !hasHostLayout {
			t.Fatalf("C ABI struct %s is missing structs.HostLayout", ty.Name())
		}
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

	// Verify ObjC block descriptor (32 B) and literal layout plus libSystem runtime inspection.
	if got := unsafe.Sizeof(completionBlockDescriptor{}); got != 32 {
		t.Fatalf("sizeof(completionBlockDescriptor) = %d, want 32", got)
	}
	if off := unsafe.Offsetof(completionBlockDescriptor{}.reserved); off != 0 {
		t.Fatalf("offsetof(descriptor.reserved) = %d, want 0", off)
	}
	if off := unsafe.Offsetof(completionBlockDescriptor{}.size); off != 8 {
		t.Fatalf("offsetof(descriptor.size) = %d, want 8", off)
	}
	if off := unsafe.Offsetof(completionBlockDescriptor{}.signature); off != 16 {
		t.Fatalf("offsetof(descriptor.signature) = %d, want 16", off)
	}
	if off := unsafe.Offsetof(completionBlockDescriptor{}.layout); off != 24 {
		t.Fatalf("offsetof(descriptor.layout) = %d, want 24", off)
	}
	if got := unsafe.Sizeof(completionBlockLiteral{}); got != 56 {
		t.Fatalf("sizeof(completionBlockLiteral) = %d, want 56", got)
	}
	if off := unsafe.Offsetof(completionBlockLiteral{}.isa); off != 0 {
		t.Fatalf("offsetof(literal.isa) = %d, want 0", off)
	}
	if off := unsafe.Offsetof(completionBlockLiteral{}.flags); off != 8 {
		t.Fatalf("offsetof(literal.flags) = %d, want 8", off)
	}
	if off := unsafe.Offsetof(completionBlockLiteral{}.invoke); off != 16 {
		t.Fatalf("offsetof(literal.invoke) = %d, want 16", off)
	}
	if off := unsafe.Offsetof(completionBlockLiteral{}.descriptor); off != 24 {
		t.Fatalf("offsetof(literal.descriptor) = %d, want 24", off)
	}
	if off := unsafe.Offsetof(completionBlockLiteral{}.devID); off != 32 {
		t.Fatalf("offsetof(literal.devID) = %d, want 32", off)
	}

	rt, err := loadMetalRuntime()
	if err != nil {
		t.Fatalf("loadMetalRuntime: %v", err)
	}
	libSystem, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("Dlopen libSystem: %v", err)
	}
	var blockCopy func(unsafe.Pointer) uintptr
	var blockRelease func(uintptr)
	var blockSignature func(uintptr) unsafe.Pointer
	var blockLayout func(uintptr) uintptr
	var blockExtLayout func(uintptr) unsafe.Pointer
	for _, s := range []struct {
		dst any
		nm  string
	}{
		{&blockCopy, "_Block_copy"},
		{&blockRelease, "_Block_release"},
		{&blockSignature, "_Block_signature"},
		{&blockLayout, "_Block_layout"},
		{&blockExtLayout, "_Block_extended_layout"},
	} {
		sym, derr := purego.Dlsym(libSystem, s.nm)
		if derr != nil {
			t.Fatalf("Dlsym %s: %v", s.nm, derr)
		}
		purego.RegisterFunc(s.dst, sym)
	}

	lit := completionBlockLiteral{
		isa:        rt.blockStackISA,
		flags:      objcBlockHasSignature | objcBlockHasExtendedLayout,
		invoke:     rt.completionInvoke,
		descriptor: rt.completionDescPtr,
		devID:      1,
		epoch:      1,
		seq:        1,
	}
	copied := blockCopy(unsafe.Pointer(&lit))
	runtime.KeepAlive(&lit)
	if copied == 0 {
		t.Fatal("_Block_copy returned 0")
	}
	defer blockRelease(copied)

	sigPtr := blockSignature(copied)
	if sigPtr == nil {
		t.Fatal("_Block_signature returned nil")
	}
	sigBytes := unsafe.Slice((*byte)(sigPtr), 32)
	var sigEnd int
	for sigEnd < len(sigBytes) && sigBytes[sigEnd] != 0 {
		sigEnd++
	}
	if gotSig := string(sigBytes[:sigEnd]); gotSig != "v16@?0@8" {
		t.Fatalf("_Block_signature = %q, want %q", gotSig, "v16@?0@8")
	}
	if gotLayout := blockLayout(copied); gotLayout != 0 {
		t.Fatalf("_Block_layout = %#x, want 0", gotLayout)
	}
	// Apple libclosure returns a non-nil pointer to an empty C string "" for extended layout when zero.
	extPtr := blockExtLayout(copied)
	if extPtr == nil {
		t.Fatal("_Block_extended_layout returned nil, want non-nil pointer to empty C string")
	}
	if first := *(*byte)(extPtr); first != 0 {
		t.Fatalf("_Block_extended_layout[0] = %#x, want 0", first)
	}

	scratch, err := rt.allocABIScratch()
	if err != nil {
		t.Fatalf("allocABIScratch failed: %v", err)
	}
	if scratch.addr == 0 || scratch.ptr == nil {
		t.Fatalf("allocABIScratch returned zero block: %+v", scratch)
	}
	if got := uintptr(unsafe.Pointer(&scratch.ptr.completionBlock)) - scratch.addr; got != unsafe.Offsetof(scratch.ptr.completionBlock) {
		rt.freeABIScratch(&scratch)
		t.Fatalf("completionBlock offset mismatch: got %d, want %d", got, unsafe.Offsetof(scratch.ptr.completionBlock))
	}
	rt.freeABIScratch(&scratch)
	if scratch != (abiScratchBlock{}) {
		t.Fatalf("freeABIScratch did not zero block: %+v", scratch)
	}
	// Double-free on a zeroed block must be a safe no-op.
	rt.freeABIScratch(&scratch)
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

func TestSlotCompletionFaultDeviceLostMapping(t *testing.T) {
	cases := []struct {
		name      string
		slot      inFlightSlot
		wantFail  bool
		wantStage webgpu.Stage
	}{
		{
			name:     "CompletedHealthy",
			slot:     inFlightSlot{status: mtlCommandBufferStatusCompleted},
			wantFail: false,
		},
		{
			name:      "AccessRevokedNative",
			slot:      inFlightSlot{status: mtlCommandBufferStatusError, errCode: int64(mtlCommandBufferErrorAccessRevoked), errDesc: "access revoked"},
			wantFail:  true,
			wantStage: webgpu.StageDeviceLost,
		},
		{
			name:      "AccessRevokedInjected",
			slot:      inFlightSlot{status: mtlCommandBufferStatusCompleted, hasTestErr: true, errCode: int64(mtlCommandBufferErrorAccessRevoked)},
			wantFail:  true,
			wantStage: webgpu.StageDeviceLost,
		},
		{
			name:      "DeviceRemovedNative",
			slot:      inFlightSlot{status: mtlCommandBufferStatusError, errCode: int64(mtlCommandBufferErrorDeviceRemoved), errDesc: "device removed"},
			wantFail:  true,
			wantStage: webgpu.StageDeviceLost,
		},
		{
			name:      "DeviceRemovedInjected",
			slot:      inFlightSlot{status: mtlCommandBufferStatusCompleted, hasTestErr: true, errCode: int64(mtlCommandBufferErrorDeviceRemoved)},
			wantFail:  true,
			wantStage: webgpu.StageDeviceLost,
		},
		{
			name:      "InternalNativeEmptyDescFallback",
			slot:      inFlightSlot{status: mtlCommandBufferStatusError, errCode: 1},
			wantFail:  true,
			wantStage: webgpu.StageDevice,
		},
		{
			name:      "TimeoutNative",
			slot:      inFlightSlot{status: mtlCommandBufferStatusError, errCode: 2, errDesc: "timeout"},
			wantFail:  true,
			wantStage: webgpu.StageDevice,
		},
		{
			name:      "PageFaultNative",
			slot:      inFlightSlot{status: mtlCommandBufferStatusError, errCode: 3, errDesc: "page fault"},
			wantFail:  true,
			wantStage: webgpu.StageDevice,
		},
		{
			name:      "NotPermittedNative",
			slot:      inFlightSlot{status: mtlCommandBufferStatusError, errCode: 7, errDesc: "not permitted"},
			wantFail:  true,
			wantStage: webgpu.StageDevice,
		},
		{
			name:      "OutOfMemoryInjected",
			slot:      inFlightSlot{status: mtlCommandBufferStatusCompleted, hasTestErr: true, errCode: 8},
			wantFail:  true,
			wantStage: webgpu.StageDevice,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.slot
			cf, failed := slotCompletionFault(&s)
			if failed != tc.wantFail {
				t.Fatalf("slotCompletionFault(%+v) failed=%v, want %v", tc.slot, failed, tc.wantFail)
			}
			if !tc.wantFail {
				return
			}
			if cf.stage != tc.wantStage {
				t.Fatalf("slotCompletionFault(%+v) stage=%v, want %v", tc.slot, cf.stage, tc.wantStage)
			}
			if cf.errCode != tc.slot.errCode || cf.errDesc == "" {
				t.Fatalf("slotCompletionFault(%+v) = %+v, want code=%d non-empty desc", tc.slot, cf, tc.slot.errCode)
			}
		})
	}
}
