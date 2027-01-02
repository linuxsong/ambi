package core

import (
	"io"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type zeroSizedFileHandle struct{}

func (*zeroSizedFileHandle) Name() string                       { return "z" }
func (*zeroSizedFileHandle) MIMEType() string                   { return "" }
func (*zeroSizedFileHandle) Size() int64                        { return 0 }
func (*zeroSizedFileHandle) Path() string                       { return "" }
func (*zeroSizedFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (*zeroSizedFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (*zeroSizedFileHandle) Close() error                       { return nil }

type comparableValueFileHandle struct {
	id int
}

func (comparableValueFileHandle) Name() string                       { return "v" }
func (comparableValueFileHandle) MIMEType() string                   { return "" }
func (comparableValueFileHandle) Size() int64                        { return 0 }
func (comparableValueFileHandle) Path() string                       { return "" }
func (comparableValueFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (comparableValueFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (comparableValueFileHandle) Close() error                       { return nil }

type dynamicIncomparableFileHandle struct {
	tag   any
	count *atomic.Int32
}

func (dynamicIncomparableFileHandle) Name() string                       { return "dyn" }
func (dynamicIncomparableFileHandle) MIMEType() string                   { return "" }
func (dynamicIncomparableFileHandle) Size() int64                        { return 0 }
func (dynamicIncomparableFileHandle) Path() string                       { return "" }
func (dynamicIncomparableFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (dynamicIncomparableFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (d dynamicIncomparableFileHandle) Close() error {
	if d.count != nil {
		d.count.Add(1)
	}
	return nil
}

func TestInboundOwnershipRaceAndQueuedHandoffFourPaths(t *testing.T) {
	// 0. Nil receiver guards.
	var nilTok *inboundOwnership[[]FileHandle]
	if nilTok.markQueued() || nilTok.commitUserOwned() || nilTok.releaseWith(nil) || nilTok.releaseQueuedWith(nil) {
		t.Fatal("nil inboundOwnership should return false")
	}
	if _, ok := nilTok.peekCopy(cloneFileSliceShallow); ok {
		t.Fatal("nil peekCopy should return false")
	}
	if _, ok := nilTok.handOff(cloneFileSliceShallow); ok {
		t.Fatal("nil handOff should return false")
	}
	if _, ok := nilTok.consumeActive(); ok {
		t.Fatal("nil consumeActive should return false")
	}

	// 1. Concurrent peekCopy / handOff / releaseWith under -race:
	//    zero data races, successful peekCopy never observes zeroed value,
	//    handOff and releaseWith are mutually exclusive (exactly one wins).
	for range 200 {
		h := &spyFileHandle{name: "race"}
		tok := newInboundOwnership([]FileHandle{h})
		var (
			wg        sync.WaitGroup
			handedOff atomic.Bool
			released  atomic.Bool
		)
		wg.Go(func() {
			if cp, ok := tok.peekCopy(cloneFileSliceShallow); ok {
				if len(cp) != 1 || cp[0] != h {
					t.Errorf("peekCopy observed corrupted value: %+v", cp)
				}
			}
		})
		wg.Go(func() {
			if out, ok := tok.handOff(cloneFileSliceShallow); ok {
				handedOff.Store(true)
				if len(out) != 1 || out[0] != h {
					t.Errorf("handOff observed corrupted value: %+v", out)
				}
			}
		})
		wg.Go(func() {
			if tok.releaseWith(closeFilesIgnoredErr) {
				released.Store(true)
			}
		})
		wg.Wait()
		if handedOff.Load() == released.Load() {
			t.Fatalf("expected exactly one winner between handOff (%t) and releaseWith (%t)", handedOff.Load(), released.Load())
		}
		if handedOff.Load() && h.closeCalls.Load() != 0 {
			t.Fatalf("handed-off handle was closed: %d", h.closeCalls.Load())
		}
		if released.Load() && h.closeCalls.Load() != 1 {
			t.Fatalf("released handle close count = %d, want 1", h.closeCalls.Load())
		}
		// Subsequent operations on terminal token are no-ops.
		if tok.markQueued() || tok.commitUserOwned() || tok.releaseWith(closeFilesIgnoredErr) || tok.releaseQueuedWith(closeFilesIgnoredErr) {
			t.Fatal("terminal token accepted transition")
		}
		if _, ok := tok.peekCopy(nil); ok {
			t.Fatal("terminal token peekCopy succeeded")
		}
		if _, ok := tok.handOff(nil); ok {
			t.Fatal("terminal token handOff succeeded")
		}
	}

	// 2. commitUserOwned blocks releaseWith / releaseQueuedWith.
	hc0 := &spyFileHandle{name: "commit"}
	tokCommit := newInboundOwnership([]FileHandle{hc0})
	if !tokCommit.commitUserOwned() {
		t.Fatal("commitUserOwned failed")
	}
	if tokCommit.releaseWith(closeFilesIgnoredErr) || hc0.closeCalls.Load() != 0 {
		t.Fatalf("committed token closed handle: %d", hc0.closeCalls.Load())
	}

	// 3. postWithOwnership 4 paths (+ panic during Close in onDrop).
	// Path A: Delayed UI drain, user takes handOff -> 0 premature closes.
	{
		app := NewApp()
		defer app.closeApp()
		h := &spyFileHandle{name: "pathA"}
		tok := newInboundOwnership([]FileHandle{h})
		var got []FileHandle
		func() {
			defer tok.releaseWith(closeFilesIgnoredErr)
			if !postWithOwnership(app, nil, tok, closeFilesIgnoredErr, func(t *inboundOwnership[[]FileHandle]) {
				got, _ = t.handOff(cloneFileSliceShallow)
			}, nil) {
				t.Fatal("Path A postWithOwnership failed")
			}
		}()
		// Caller returned with defer executed; handle MUST remain open until UI drain.
		if h.closeCalls.Load() != 0 {
			t.Fatalf("Path A premature close before UI drain: %d", h.closeCalls.Load())
		}
		app.drainExternalPosts()
		if len(got) != 1 || got[0] != h || h.closeCalls.Load() != 0 {
			t.Fatalf("Path A handOff failed: got=%v closed=%d", got, h.closeCalls.Load())
		}
	}

	// Path B: UI drain rejects / does not handOff -> closed ONCE by runUI defer.
	{
		app := NewApp()
		defer app.closeApp()
		h := &spyFileHandle{name: "pathB"}
		tok := newInboundOwnership([]FileHandle{h})
		func() {
			defer tok.releaseWith(closeFilesIgnoredErr)
			if !postWithOwnership(app, nil, tok, closeFilesIgnoredErr, func(*inboundOwnership[[]FileHandle]) {
				// Intentionally reject without handOff.
			}, nil) {
				t.Fatal("Path B postWithOwnership failed")
			}
		}()
		if h.closeCalls.Load() != 0 {
			t.Fatalf("Path B premature close: %d", h.closeCalls.Load())
		}
		app.drainExternalPosts()
		if h.closeCalls.Load() != 1 {
			t.Fatalf("Path B close count = %d, want 1", h.closeCalls.Load())
		}
	}

	// Path C: Enqueue succeeds on window, window closes before drain -> onDrop closes ONCE + onDropExtra runs.
	{
		hc := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
		h := &spyFileHandle{name: "pathC"}
		tok := newInboundOwnership([]FileHandle{h})
		extraRuns := 0
		func() {
			defer tok.releaseWith(closeFilesIgnoredErr)
			if !postWithOwnership(hc.app, hc.win, tok, closeFilesIgnoredErr, func(*inboundOwnership[[]FileHandle]) {
				t.Error("Path C onUI must not run after window close")
			}, func() {
				extraRuns++
			}) {
				t.Fatal("Path C postWithOwnership failed")
			}
		}()
		hc.Close()
		if h.closeCalls.Load() != 1 || extraRuns != 1 {
			t.Fatalf("Path C closed=%d extra=%d, want 1/1", h.closeCalls.Load(), extraRuns)
		}
	}

	// Path D: Enqueue fails (app closed) -> closes ONCE immediately + onDropExtra runs even when Close panics.
	{
		app := NewApp()
		app.closeApp()
		h := &spyFileHandle{name: "pathD", panicOnClose: "close-boom"}
		tok := newInboundOwnership([]FileHandle{h})
		extraRuns := 0
		pv := callRecover(func() {
			defer tok.releaseWith(closeFilesIgnoredErr)
			if postWithOwnership(app, nil, tok, closeFilesIgnoredErr, func(*inboundOwnership[[]FileHandle]) {}, func() {
				extraRuns++
			}) {
				t.Error("Path D postWithOwnership should fail on closed app")
			}
		})
		if pv != "close-boom" || h.closeCalls.Load() != 1 || extraRuns != 1 {
			t.Fatalf("Path D panic=%v closed=%d extra=%d", pv, h.closeCalls.Load(), extraRuns)
		}
	}

	// Guard: nil tok / nil onUI returns false.
	app := NewApp()
	defer app.closeApp()
	if postWithOwnership[[]FileHandle](app, nil, nil, closeFilesIgnoredErr, func(*inboundOwnership[[]FileHandle]) {}, nil) {
		t.Fatal("nil tok should return false")
	}
	if postWithOwnership(app, nil, newInboundOwnership([]FileHandle{}), closeFilesIgnoredErr, nil, nil) {
		t.Fatal("nil onUI should return false")
	}
}

func TestOwnershipZeroSizedAndDynamicIncomparableHandles(t *testing.T) {
	// adaptFileHandles empty and non-empty.
	if adaptFileHandles(nil) != nil {
		t.Fatal("adaptFileHandles(nil) != nil")
	}
	h1 := &spyFileHandle{name: "a"}
	adapted := adaptFileHandles([]platform.FileHandle{h1})
	if len(adapted) != 1 || adapted[0] != h1 {
		t.Fatalf("adaptFileHandles = %+v", adapted)
	}

	// dedupFileHandles: empty, all-nil, pointer dedup, comparable value dedup,
	// zero-sized pointers kept distinct, dynamic incomparable values kept distinct without panic.
	if dedupFileHandles(nil) != nil {
		t.Fatal("dedupFileHandles(nil) != nil")
	}
	var typedNil *spyFileHandle
	if dedupFileHandles([]FileHandle{nil, typedNil}) != nil {
		t.Fatal("dedupFileHandles(all nil) != nil")
	}
	z1 := &zeroSizedFileHandle{}
	z2 := &zeroSizedFileHandle{}
	v1 := comparableValueFileHandle{id: 1}
	v1Dup := comparableValueFileHandle{id: 1}
	v2 := comparableValueFileHandle{id: 2}
	dyn1 := dynamicIncomparableFileHandle{tag: []int{1}}
	dyn2 := dynamicIncomparableFileHandle{tag: []int{1}}

	deduped := dedupFileHandles([]FileHandle{nil, h1, h1, z1, z2, v1, v1Dup, v2, dyn1, dyn2})
	// Expected: h1 (1), z1, z2 (2), v1, v2 (2), dyn1, dyn2 (2) -> total 7.
	if len(deduped) != 7 {
		t.Fatalf("dedupFileHandles len = %d, want 7", len(deduped))
	}
	if _, ok := fileHandleIdentityKey(nil); ok {
		t.Fatal("fileHandleIdentityKey(nil) must be false")
	}
	if _, ok := fileHandleIdentityKey(z1); ok {
		t.Fatal("zero-sized pointer identity key must be false")
	}
	if _, ok := fileHandleIdentityKey(dyn1); ok {
		t.Fatal("dynamic incomparable value identity key must be false")
	}

	// cloneDataPackageShell clones slices and custom map while keeping hasText.
	origPkg := DataPackage{
		Text:    "",
		hasText: true,
		URLs:    []string{"https://a.test"},
		Files:   []FileHandle{h1},
		Custom:  map[string][]byte{"application/x-k": {9}},
	}
	cloned := cloneDataPackageShell(origPkg)
	cloned.URLs[0] = "changed"
	cloned.Files[0] = nil
	cloned.Custom["application/x-k"][0] = 0
	if !cloned.hasText || origPkg.URLs[0] != "https://a.test" || origPkg.Files[0] != h1 || origPkg.Custom["application/x-k"][0] != 9 {
		t.Fatal("cloneDataPackageShell aliased original package fields")
	}
}

func TestPartitionNilKeepAndPredicatePanicSafety(t *testing.T) {
	// 1. partitionFileHandles with nil keep retains all unique non-nil handles.
	h1 := &spyFileHandle{name: "a"}
	h2 := &spyFileHandle{name: "b"}
	src1 := newInboundOwnership([]FileHandle{h1, h1, nil, h2})
	deliv1, pruned1, ok1 := partitionFileHandles(src1, nil)
	if !ok1 || len(pruned1) != 0 {
		t.Fatalf("partitionFileHandles(nil keep) ok=%t pruned=%d", ok1, len(pruned1))
	}
	got1, _ := deliv1.handOff(cloneFileSliceShallow)
	if len(got1) != 2 {
		t.Fatalf("partitionFileHandles(nil keep) delivered=%d, want 2", len(got1))
	}
	// Consumed src returns false on second partition.
	if _, _, ok := partitionFileHandles(src1, nil); ok {
		t.Fatal("consumed src should return ok=false")
	}

	// 2. partitionFileHandles with predicate splits mutually exclusively.
	h3 := &spyFileHandle{name: "keep"}
	h4 := &spyFileHandle{name: "drop"}
	deliv2, pruned2, ok2 := partitionFileHandles(newInboundOwnership([]FileHandle{h3, h4}), func(h FileHandle) bool {
		return h.Name() == "keep"
	})
	if !ok2 || len(pruned2) != 1 || pruned2[0] != h4 {
		t.Fatalf("partition split pruned=%+v ok=%t", pruned2, ok2)
	}
	got2, _ := deliv2.handOff(cloneFileSliceShallow)
	if len(got2) != 1 || got2[0] != h3 {
		t.Fatalf("partition split kept=%+v", got2)
	}

	// 3. Predicate panic closes ENTIRE unique set before re-panicking (zero leaks).
	hp1 := &spyFileHandle{name: "p1"}
	hp2 := &spyFileHandle{name: "p2"}
	pv := callRecover(func() {
		_, _, _ = partitionFileHandles(newInboundOwnership([]FileHandle{hp1, hp2}), func(h FileHandle) bool {
			if h == hp2 {
				panic("keep-boom")
			}
			return true
		})
	})
	if pv != "keep-boom" || hp1.closeCalls.Load() != 1 || hp2.closeCalls.Load() != 1 {
		t.Fatalf("predicate panic safety failed: pv=%v closed=(%d,%d)", pv, hp1.closeCalls.Load(), hp2.closeCalls.Load())
	}

	// 4. partitionDataPackage: accept filtering, accept without DataFormatFiles prunes all files,
	//    accept with DataFormatFiles & nil keepFile retains all unique files, consumed returns false.
	pf1 := &spyFileHandle{name: "f1"}
	pf2 := &spyFileHandle{name: "f2"}
	pkgSrc := newInboundOwnership(DataPackage{
		Text:      "",
		hasText:   true,
		HTML:      "<b>x</b>",
		Image:     oversizedImage{w: 2, h: 2},
		URLs:      []string{"https://x.test"},
		Files:     []FileHandle{pf1, pf2},
		Custom:    map[string][]byte{"application/x-c": {1}},
		Sensitive: true,
	})
	dNoFiles, prNoFiles, okNoFiles := partitionDataPackage(pkgSrc, DataFormatText|DataFormatHTML|DataFormatImage|DataFormatURLs|DataFormatCustom, nil)
	if !okNoFiles || len(prNoFiles) != 2 {
		t.Fatalf("partitionDataPackage(no files) ok=%t pruned=%d", okNoFiles, len(prNoFiles))
	}
	gotNoFiles, _ := dNoFiles.handOff(cloneDataPackageShell)
	if !gotNoFiles.hasText || gotNoFiles.HTML != "<b>x</b>" || gotNoFiles.Image == nil || len(gotNoFiles.URLs) != 1 || len(gotNoFiles.Custom) != 1 || len(gotNoFiles.Files) != 0 || !gotNoFiles.Sensitive {
		t.Fatalf("partitionDataPackage(no files) payload = %+v", gotNoFiles)
	}
	if _, _, ok := partitionDataPackage(pkgSrc, DataFormatText, nil); ok {
		t.Fatal("consumed pkgSrc should return ok=false")
	}

	pkgSrc2 := newInboundOwnership(DataPackage{
		Files: []FileHandle{pf1, pf2},
	})
	dWithFiles, prWithFiles, okWithFiles := partitionDataPackage(pkgSrc2, DataFormatFiles, func(h FileHandle) bool {
		return h == pf1
	})
	if !okWithFiles || len(prWithFiles) != 1 || prWithFiles[0] != pf2 {
		t.Fatalf("partitionDataPackage(with files) ok=%t pruned=%+v", okWithFiles, prWithFiles)
	}
	gotWithFiles, _ := dWithFiles.handOff(cloneDataPackageShell)
	if len(gotWithFiles.Files) != 1 || gotWithFiles.Files[0] != pf1 {
		t.Fatalf("partitionDataPackage(with files) delivered=%+v", gotWithFiles.Files)
	}
}

type nanComparableFileHandle struct {
	_      float64
	tag    string
	id     int
	f32    float32
	f64    float64
	c64    complex64
	c128   complex128
	arr    [2]float32
	opt    any
	nilOpt any
	closed *atomic.Int32
}

func (h nanComparableFileHandle) Name() string                       { return h.tag }
func (h nanComparableFileHandle) MIMEType() string                   { return "text/plain" }
func (h nanComparableFileHandle) Size() int64                        { return 0 }
func (h nanComparableFileHandle) Path() string                       { return "" }
func (h nanComparableFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (h nanComparableFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (h nanComparableFileHandle) Close() error {
	if h.closed != nil {
		h.closed.Add(1)
	}
	return nil
}

type sameStringerInt int

func (sameStringerInt) String() string { return "identical" }

type nanPtrFieldBox struct {
	x int
}

type nanCollisionHandle struct {
	score float64
	ptr   *nanPtrFieldBox
	tag   sameStringerInt
	extra any
}

func (nanCollisionHandle) Name() string                       { return "col" }
func (nanCollisionHandle) MIMEType() string                   { return "text/plain" }
func (nanCollisionHandle) Size() int64                        { return 0 }
func (nanCollisionHandle) Path() string                       { return "" }
func (nanCollisionHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (nanCollisionHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (nanCollisionHandle) Close() error                       { return nil }

func makeLocalNamedTypeA(v int) any {
	type localTag struct{ n int }
	return localTag{n: v}
}

func makeLocalNamedTypeB(v int) any {
	type localTag struct{ n int }
	return localTag{n: v}
}

func TestOwnershipNaNReflexiveIdentityAndResourceMutateInPlace(t *testing.T) {
	var closedA, closedB atomic.Int32
	negZero32 := float32(math.Copysign(0, -1))
	negZero64 := math.Copysign(0, -1)

	hA1 := nanComparableFileHandle{
		tag:    "alpha",
		id:     1,
		f32:    float32(math.NaN()),
		f64:    math.NaN(),
		c64:    complex(float32(math.NaN()), negZero32),
		c128:   complex(math.NaN(), negZero64),
		arr:    [2]float32{float32(math.NaN()), 1.5},
		opt:    math.NaN(),
		nilOpt: nil,
		closed: &closedA,
	}
	// Identical semantic handle with +0.0 instead of -0.0 and distinct NaN bit payload.
	hA2 := hA1
	hA2.c64 = complex(float32(math.NaN()), 0)
	hA2.c128 = complex(math.NaN(), 0)
	hA2.f64 = math.Float64frombits(0x7ff8000000000042)

	hB := hA1
	hB.tag = "beta"
	hB.f64 = 3.25
	hB.closed = &closedB

	// NaN values bypass map key and deduplicate reflexively via safeValueEqual (seenNaN slow path).
	if _, ok := fileHandleIdentityKey(hA1); ok {
		t.Fatal("fileHandleIdentityKey must return false for NaN-containing value handle")
	}
	if !sameFileHandleSlot(hA1, hA2) || sameFileHandleSlot(hA1, hB) {
		t.Fatal("sameFileHandleSlot failed NaN reflexivity/distinction")
	}
	deduped := dedupFileHandles([]FileHandle{hA1, hA2, hB})
	if len(deduped) != 2 {
		t.Fatalf("dedupFileHandles NaN len = %d, want 2", len(deduped))
	}
	if err := FilesPackage(hA1, hA2, hB).Close(); err != nil {
		t.Fatalf("Close NaN package err = %v", err)
	}
	if closedA.Load() != 1 || closedB.Load() != 1 {
		t.Fatalf("NaN duplicate Close counts = (%d,%d), want 1/1", closedA.Load(), closedB.Load())
	}

	// Anti-collision regressions on seenNaN + safeValueEqual:
	// (1) Same-value different-address pointer fields must NOT collide.
	box1 := &nanPtrFieldBox{x: 7}
	box2 := &nanPtrFieldBox{x: 7}
	hp1 := nanCollisionHandle{score: math.NaN(), ptr: box1}
	hp2 := nanCollisionHandle{score: math.NaN(), ptr: box2}
	if len(dedupFileHandles([]FileHandle{hp1, hp2})) != 2 || sameFileHandleSlot(hp1, hp2) {
		t.Fatal("NaN handles with distinct pointer addresses collided")
	}
	// (2) Named int with fmt.Stringer returning identical string must NOT collide.
	hs1 := nanCollisionHandle{score: math.NaN(), tag: sameStringerInt(1)}
	hs2 := nanCollisionHandle{score: math.NaN(), tag: sameStringerInt(2)}
	if len(dedupFileHandles([]FileHandle{hs1, hs2})) != 2 || sameFileHandleSlot(hs1, hs2) {
		t.Fatal("NaN handles with distinct fmt.Stringer values collided")
	}
	// (3) Distinct locally-declared types with identical Type().String() in any field must NOT collide.
	ht1 := nanCollisionHandle{score: math.NaN(), extra: makeLocalNamedTypeA(1)}
	ht2 := nanCollisionHandle{score: math.NaN(), extra: makeLocalNamedTypeB(1)}
	if len(dedupFileHandles([]FileHandle{ht1, ht2})) != 2 || sameFileHandleSlot(ht1, ht2) {
		t.Fatal("NaN handles with distinct local same-named types collided")
	}
	// Identical NaN collision handle still deduplicates cleanly.
	if len(dedupFileHandles([]FileHandle{hp1, hp1})) != 1 || !sameFileHandleSlot(hp1, hp1) {
		t.Fatal("identical NaN collision handle failed to deduplicate")
	}

	// Resource[DataPackage].MutateInPlace preserves unchanged NaN handle without false positive
	// and still intercepts replacing it with a distinct NaN handle!
	el, resPtr := mountResHost[int, DataPackage](
		func(ic *InitContext) *Resource[DataPackage] {
			return NewResource(
				ic,
				func(ReadContext) (int, bool) { return 0, false },
				func(ResourceContext, int) (DataPackage, error) { return DataPackage{}, nil },
			)
		},
		nil, nil, nil, false,
	)
	hc := newAsyncTestHeadless(t, el, nil)
	res := *resPtr
	res.Mutate(DataPackage{Text: "orig", Files: []FileHandle{hA1}})
	res.MutateInPlace(func(p *DataPackage) {
		p.Text = "edited"
	})
	if res.Peek().Data.Text != "edited" {
		t.Fatalf("MutateInPlace with unchanged NaN handle failed: %q", res.Peek().Data.Text)
	}
	if pv := callRecover(func() {
		res.MutateInPlace(func(p *DataPackage) {
			p.Files[0] = hB
		})
	}); !isUncatchablePanic(pv) {
		t.Fatalf("MutateInPlace replacing NaN handle must panic uncatchable, got %T (%v)", pv, pv)
	}
	hc.Close()
}
