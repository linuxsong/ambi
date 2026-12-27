package core

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
)

type ownershipState uint8

const (
	ownershipFrameworkOwned ownershipState = iota // caller holds release responsibility
	ownershipQueued                               // external post queue holds exclusive release responsibility
	ownershipUserOwned                            // handed off to user code; framework MUST NEVER close
	ownershipClosed                               // released / consumed; all further transitions are no-ops
)

// inboundOwnership holds a single-candidate inbound resource token with a
// strictly monotonic 4-state lifecycle protected by mu:
//
//	frameworkOwned -> queued | userOwned | closed
//	queued         -> userOwned | closed
//
// All state transitions and reads/clears of val occur under mu; closeFn is
// always invoked AFTER unlocking mu to prevent lock-order inversions and
// guarantee zero data races under concurrent peekCopy / handOff / releaseWith.
type inboundOwnership[T any] struct {
	mu    sync.Mutex
	state ownershipState
	val   T
}

func newInboundOwnership[T any](val T) *inboundOwnership[T] {
	return &inboundOwnership[T]{
		state: ownershipFrameworkOwned,
		val:   val,
	}
}

// markQueued atomically transitions frameworkOwned -> queued, consuming the
// caller goroutine's release responsibility so caller-side defer releaseWith
// becomes a guaranteed no-op. Used exclusively by postWithOwnership.
func (o *inboundOwnership[T]) markQueued() bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	if o.state != ownershipFrameworkOwned {
		o.mu.Unlock()
		return false
	}
	o.state = ownershipQueued
	o.mu.Unlock()
	return true
}

// peekCopy acquires mu, verifies state is frameworkOwned or queued, clones val
// via cloneFn (pure memory shallow copy, never I/O) while holding mu, unlocks,
// and returns (cloned, true). Returns (zero, false) once userOwned or closed.
func (o *inboundOwnership[T]) peekCopy(cloneFn func(T) T) (T, bool) {
	var zero T
	if o == nil {
		return zero, false
	}
	o.mu.Lock()
	if o.state != ownershipFrameworkOwned && o.state != ownershipQueued {
		o.mu.Unlock()
		return zero, false
	}
	v := o.val
	if cloneFn != nil {
		v = cloneFn(v)
	}
	o.mu.Unlock()
	return v, true
}

// commitUserOwned atomically transitions (frameworkOwned | queued) -> userOwned
// and zeroes o.val. Subsequent releaseWith / releaseQueuedWith are no-ops.
func (o *inboundOwnership[T]) commitUserOwned() bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	if o.state != ownershipFrameworkOwned && o.state != ownershipQueued {
		o.mu.Unlock()
		return false
	}
	var zero T
	o.val = zero
	o.state = ownershipUserOwned
	o.mu.Unlock()
	return true
}

// handOff atomically transitions (frameworkOwned | queued) -> userOwned,
// detaches and zeroes o.val under mu, unlocks, and returns cloneFn(v) (or v
// when cloneFn == nil).
func (o *inboundOwnership[T]) handOff(cloneFn func(T) T) (T, bool) {
	var zero T
	if o == nil {
		return zero, false
	}
	o.mu.Lock()
	if o.state != ownershipFrameworkOwned && o.state != ownershipQueued {
		o.mu.Unlock()
		return zero, false
	}
	v := o.val
	o.val = zero
	o.state = ownershipUserOwned
	o.mu.Unlock()
	if cloneFn != nil {
		v = cloneFn(v)
	}
	return v, true
}

func (o *inboundOwnership[T]) releaseExpected(expected ownershipState, closeFn func(T)) bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	if o.state != expected {
		o.mu.Unlock()
		return false
	}
	v := o.val
	var zero T
	o.val = zero
	o.state = ownershipClosed
	o.mu.Unlock()
	if closeFn != nil {
		closeFn(v)
	}
	return true
}

// releaseWith atomically transitions frameworkOwned -> closed, detaches and
// zeroes o.val under mu, unlocks, and invokes closeFn(v) once. Calling
// releaseWith on a queued, userOwned, or closed token is a guaranteed no-op.
func (o *inboundOwnership[T]) releaseWith(closeFn func(T)) bool {
	return o.releaseExpected(ownershipFrameworkOwned, closeFn)
}

// releaseQueuedWith atomically transitions queued -> closed, detaches and
// zeroes o.val under mu, unlocks, and invokes closeFn(v) once.
func (o *inboundOwnership[T]) releaseQueuedWith(closeFn func(T)) bool {
	return o.releaseExpected(ownershipQueued, closeFn)
}

func (o *inboundOwnership[T]) consumeActive() (T, bool) {
	var zero T
	if o == nil {
		return zero, false
	}
	o.mu.Lock()
	if o.state != ownershipFrameworkOwned && o.state != ownershipQueued {
		o.mu.Unlock()
		return zero, false
	}
	v := o.val
	o.val = zero
	o.state = ownershipClosed
	o.mu.Unlock()
	return v, true
}

// adaptFileHandles converts []platform.FileHandle to []FileHandle so callers
// such as file dialogs and external drag-and-drop can pass platform slices
// directly into ownership primitives without slice-invariance boilerplate.
func adaptFileHandles(files []platform.FileHandle) []FileHandle {
	if len(files) == 0 {
		return nil
	}
	out := make([]FileHandle, len(files))
	for i, h := range files {
		out[i] = h
	}
	return out
}

// fileHandleIdentity uniquely identifies a live non-nil FileHandle without
// reflect.DeepEqual and without panicking on dynamically incomparable structs.
type fileHandleIdentity struct {
	typ reflect.Type
	ptr uintptr
	val any
}

func isNilFileHandle(h FileHandle) bool {
	if h == nil {
		return true
	}
	rv := reflect.ValueOf(h)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

const (
	canonicalNaN32Bits uint32 = 0x7fc00001
	canonicalNaN64Bits uint64 = 0x7ff8000000000001
)

func writeCanonicalFloat32(buf *bytes.Buffer, f float32) {
	var bits uint32
	switch {
	case math.IsNaN(float64(f)):
		bits = canonicalNaN32Bits
	case f == 0:
		bits = 0
	default:
		bits = math.Float32bits(f)
	}
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], bits)
	buf.Write(b[:])
}

func writeCanonicalFloat64(buf *bytes.Buffer, f float64) {
	var bits uint64
	switch {
	case math.IsNaN(f):
		bits = canonicalNaN64Bits
	case f == 0:
		bits = 0
	default:
		bits = math.Float64bits(f)
	}
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], bits)
	buf.Write(b[:])
}

func writeCanonicalComparable(buf *bytes.Buffer, rv reflect.Value) {
	switch rv.Kind() {
	case reflect.Float32:
		writeCanonicalFloat32(buf, float32(rv.Float()))
	case reflect.Float64:
		writeCanonicalFloat64(buf, rv.Float())
	case reflect.Complex64:
		c := rv.Complex()
		writeCanonicalFloat32(buf, float32(real(c)))
		writeCanonicalFloat32(buf, float32(imag(c)))
	case reflect.Complex128:
		c := rv.Complex()
		writeCanonicalFloat64(buf, real(c))
		writeCanonicalFloat64(buf, imag(c))
	case reflect.String:
		s := rv.String()
		_, _ = fmt.Fprintf(buf, "%d:%s;", len(s), s)
	case reflect.Array:
		for i := range rv.Len() {
			writeCanonicalComparable(buf, rv.Index(i))
		}
	case reflect.Struct:
		for sf, fv := range rv.Fields() {
			if sf.Name == "_" {
				continue
			}
			writeCanonicalComparable(buf, fv)
		}
	case reflect.Interface:
		if rv.IsNil() {
			buf.WriteByte(0)
			return
		}
		elem := rv.Elem()
		buf.WriteByte(1)
		elemTyp := elem.Type().String()
		_, _ = fmt.Fprintf(buf, "%d:%s;", len(elemTyp), elemTyp)
		writeCanonicalComparable(buf, elem)
	default:
		_, _ = fmt.Fprintf(buf, "%v;", rv)
	}
}

func fileHandleIdentityKey(h FileHandle) (fileHandleIdentity, bool) {
	if isNilFileHandle(h) {
		return fileHandleIdentity{}, false
	}
	rv := reflect.ValueOf(h)
	if rv.Kind() == reflect.Pointer {
		// Zero-sized pointers share runtime.zerobase and must remain distinct per slot.
		if rv.Elem().Type().Size() == 0 {
			return fileHandleIdentity{}, false
		}
		return fileHandleIdentity{typ: rv.Type(), ptr: rv.Pointer()}, true
	}
	if rv.Comparable() {
		if valueContainsNaN(rv) {
			var buf bytes.Buffer
			writeCanonicalComparable(&buf, rv)
			return fileHandleIdentity{typ: rv.Type(), val: buf.String()}, true
		}
		return fileHandleIdentity{typ: rv.Type(), val: h}, true
	}
	return fileHandleIdentity{}, false
}

func dedupFileHandles(files []FileHandle) []FileHandle {
	if len(files) == 0 {
		return nil
	}
	var seen map[fileHandleIdentity]struct{}
	out := make([]FileHandle, 0, len(files))
	for _, h := range files {
		if isNilFileHandle(h) {
			continue
		}
		if key, ok := fileHandleIdentityKey(h); ok {
			if seen == nil {
				seen = make(map[fileHandleIdentity]struct{}, len(files))
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func closeOneFileIsolated(h FileHandle) (panicVal any, panicked bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
			panicked = true
		}
	}()
	return nil, false, h.Close()
}

func closeFilesWithPanicIsolation(files []FileHandle) error {
	unique := dedupFileHandles(files)
	var (
		errs       []error
		firstPanic any
		hasPanic   bool
	)
	for _, h := range unique {
		pv, panicked, err := closeOneFileIsolated(h)
		if panicked {
			if !hasPanic {
				firstPanic = pv
				hasPanic = true
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if hasPanic {
		panic(firstPanic)
	}
	return errors.Join(errs...)
}

func closeDataPackageWithPanicIsolation(pkg DataPackage) error {
	return closeFilesWithPanicIsolation(pkg.Files)
}

func closeDataPackageIgnoredErr(pkg DataPackage) {
	_ = closeDataPackageWithPanicIsolation(pkg)
}

func closeFilesIgnoredErr(files []FileHandle) {
	_ = closeFilesWithPanicIsolation(files)
}

func cloneFileSliceShallow(files []FileHandle) []FileHandle {
	return slices.Clone(files)
}

func cloneDataPackageShell(pkg DataPackage) DataPackage {
	out := pkg
	out.URLs = slices.Clone(pkg.URLs)
	out.Files = slices.Clone(pkg.Files)
	out.Custom = platform.CloneCustomMap(pkg.Custom)
	return out
}

func splitUniqueFiles(unique []FileHandle, keep func(FileHandle) bool) (kept, pruned []FileHandle) {
	if keep == nil {
		return unique, nil
	}
	completed := false
	defer func() {
		if !completed {
			_ = closeFilesWithPanicIsolation(unique)
		}
	}()
	for _, h := range unique {
		if keep(h) {
			kept = append(kept, h)
		} else {
			pruned = append(pruned, h)
		}
	}
	completed = true
	return kept, pruned
}

// partitionFileHandles atomically consumes src (frameworkOwned|queued -> closed),
// deduplicates non-nil handles into unique, and splits unique into mutually
// exclusive (delivered, pruned). keep == nil retains all unique handles.
// If keep panics mid-loop, all unique handles are closed before re-panicking.
func partitionFileHandles(
	src *inboundOwnership[[]FileHandle],
	keep func(FileHandle) bool,
) (delivered *inboundOwnership[[]FileHandle], pruned []FileHandle, ok bool) {
	raw, active := src.consumeActive()
	if !active {
		return nil, nil, false
	}
	unique := dedupFileHandles(raw)
	kept, dropped := splitUniqueFiles(unique, keep)
	return newInboundOwnership(kept), dropped, true
}

// partitionDataPackage atomically consumes src (frameworkOwned|queued -> closed),
// filters formats by accept and files by keepFile (nil retains all unique files
// when accept includes DataFormatFiles), with defer-close panic safety on
// keepFile, returning a fresh frameworkOwned DataPackage token and mutually
// exclusive pruned handles.
func partitionDataPackage(
	src *inboundOwnership[DataPackage],
	accept DataFormat,
	keepFile func(FileHandle) bool,
) (delivered *inboundOwnership[DataPackage], pruned []FileHandle, ok bool) {
	raw, active := src.consumeActive()
	if !active {
		return nil, nil, false
	}
	unique := dedupFileHandles(raw.Files)
	var out DataPackage
	out.Sensitive = raw.Sensitive
	if accept&DataFormatText != 0 && (raw.hasText || raw.Text != "") {
		out.Text = raw.Text
		out.hasText = true
	}
	if accept&DataFormatHTML != 0 {
		out.HTML = raw.HTML
	}
	if accept&DataFormatImage != 0 {
		out.Image = raw.Image
	}
	if accept&DataFormatURLs != 0 && len(raw.URLs) > 0 {
		out.URLs = slices.Clone(raw.URLs)
	}
	if accept&DataFormatCustom != 0 && len(raw.Custom) > 0 {
		out.Custom = platform.CloneCustomMap(raw.Custom)
	}
	if accept&DataFormatFiles == 0 {
		return newInboundOwnership(out), unique, true
	}
	kept, dropped := splitUniqueFiles(unique, keepFile)
	out.Files = kept
	return newInboundOwnership(out), dropped, true
}

// postWithOwnership transfers ownership of tok from the caller goroutine to the
// App/Window external post queue via tok.markQueued() (frameworkOwned -> queued)
// BEFORE enqueuing. onDropExtra MUST NOT touch UI-thread-only state.
func postWithOwnership[T any](
	a *App,
	w *Window,
	tok *inboundOwnership[T],
	closeFn func(T),
	onUI func(tok *inboundOwnership[T]),
	onDropExtra func(),
) bool {
	if tok == nil || onUI == nil || !tok.markQueued() {
		return false
	}
	dropFn := func() {
		if onDropExtra != nil {
			defer onDropExtra()
		}
		tok.releaseQueuedWith(closeFn)
	}
	runUI := func() {
		defer tok.releaseQueuedWith(closeFn)
		onUI(tok)
	}
	var posted bool
	if w != nil {
		posted = a.postExternalForWindow(w, runUI, dropFn)
	} else {
		posted = a.postExternalWithDrop(runUI, dropFn)
	}
	if !posted {
		dropFn()
		return false
	}
	return true
}
