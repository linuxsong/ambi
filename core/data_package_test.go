package core

import (
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type testFileHandle struct {
	name      string
	path      string
	mime      string
	size      int64
	closeErr  error
	panicMsg  string
	closedCnt atomic.Int32
}

func (f *testFileHandle) Name() string                       { return f.name }
func (f *testFileHandle) MIMEType() string                   { return f.mime }
func (f *testFileHandle) Size() int64                        { return f.size }
func (f *testFileHandle) Path() string                       { return f.path }
func (f *testFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (f *testFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *testFileHandle) Close() error {
	f.closedCnt.Add(1)
	if f.panicMsg != "" {
		panic(f.panicMsg)
	}
	return f.closeErr
}

type panicBoundsImage struct{}

func (panicBoundsImage) ColorModel() color.Model { return color.RGBAModel }
func (panicBoundsImage) Bounds() image.Rectangle { panic("bounds-boom") }
func (panicBoundsImage) At(int, int) color.Color { return color.RGBA{} }

type oversizedImage struct{ w, h int }

func (o oversizedImage) ColorModel() color.Model { return color.RGBAModel }
func (o oversizedImage) Bounds() image.Rectangle { return image.Rect(0, 0, o.w, o.h) }
func (o oversizedImage) At(int, int) color.Color { return color.RGBA{} }

type countedComparableValueHandle struct {
	id     int
	closed *atomic.Int32
}

func (h countedComparableValueHandle) Name() string                       { return "cmp" }
func (h countedComparableValueHandle) MIMEType() string                   { return "text/plain" }
func (h countedComparableValueHandle) Size() int64                        { return 0 }
func (h countedComparableValueHandle) Path() string                       { return "" }
func (h countedComparableValueHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (h countedComparableValueHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (h countedComparableValueHandle) Close() error {
	h.closed.Add(1)
	return nil
}

func TestDataPackageConstructorsFormatsAndCloseIsolation(t *testing.T) {
	// Empty DataPackage and FilesPackage(nil) are empty; TextPackage("") is NOT empty.
	if !(DataPackage{}).IsEmpty() || (DataPackage{}).Formats() != 0 {
		t.Fatal("zero DataPackage must be empty")
	}
	var typedNil *testFileHandle
	if !FilesPackage(nil, typedNil).IsEmpty() {
		t.Fatal("FilesPackage with only nil/typed-nil handles must be empty")
	}
	emptyText := TextPackage("")
	if emptyText.IsEmpty() || emptyText.Formats() != DataFormatText {
		t.Fatalf("TextPackage(\"\") empty=%t formats=%v", emptyText.IsEmpty(), emptyText.Formats())
	}

	// HTMLPackage, ImagePackage, URLsPackage, FilesPackage, Custom.
	htmlOnly := HTMLPackage("<b>hi</b>", "")
	if htmlOnly.Formats() != DataFormatHTML {
		t.Fatalf("HTMLPackage(no fallback) formats = %v", htmlOnly.Formats())
	}
	htmlBoth := HTMLPackage("<b>hi</b>", "hi")
	if htmlBoth.Formats() != DataFormatHTML|DataFormatText {
		t.Fatalf("HTMLPackage(with fallback) formats = %v", htmlBoth.Formats())
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	if ImagePackage(img).Formats() != DataFormatImage {
		t.Fatalf("ImagePackage formats = %v", ImagePackage(img).Formats())
	}
	if URLsPackage("https://example.com").Formats() != DataFormatURLs {
		t.Fatalf("URLsPackage formats = %v", URLsPackage("https://example.com").Formats())
	}

	// Close joins non-panic errors and isolates panics so every remaining handle closes.
	errA := errors.New("close-A")
	errB := errors.New("close-B")
	hA := &testFileHandle{name: "a", closeErr: errA}
	hB := &testFileHandle{name: "b", closeErr: errB}
	pkgErr := FilesPackage(nil, hA, hB)
	if pkgErr.Formats() != DataFormatFiles {
		t.Fatalf("FilesPackage formats = %v", pkgErr.Formats())
	}
	joined := pkgErr.Close()
	if !errors.Is(joined, errA) || !errors.Is(joined, errB) {
		t.Fatalf("Close joined err = %v, want both errA and errB", joined)
	}
	if hA.closedCnt.Load() != 1 || hB.closedCnt.Load() != 1 {
		t.Fatalf("close counts = (%d, %d), want 1/1", hA.closedCnt.Load(), hB.closedCnt.Load())
	}

	hP1 := &testFileHandle{name: "p1", panicMsg: "first-panic"}
	hP2 := &testFileHandle{name: "p2", panicMsg: "second-panic"}
	hTail := &testFileHandle{name: "tail"}
	pv := callRecover(func() {
		_ = FilesPackage(hP1, hP2, hTail).Close()
	})
	if pv != "first-panic" {
		t.Fatalf("re-thrown panic = %v, want first-panic", pv)
	}
	if hP1.closedCnt.Load() != 1 || hP2.closedCnt.Load() != 1 || hTail.closedCnt.Load() != 1 {
		t.Fatalf("panic isolation missed handle close: %d %d %d", hP1.closedCnt.Load(), hP2.closedCnt.Load(), hTail.closedCnt.Load())
	}

	// Duplicate handles (both pointer and comparable value identities) are deduplicated on Close (P1-6).
	hDup := &testFileHandle{name: "dup"}
	var cmpClosed atomic.Int32
	vDup := countedComparableValueHandle{id: 42, closed: &cmpClosed}
	if err := FilesPackage(hDup, hDup, vDup, vDup).Close(); err != nil {
		t.Fatalf("duplicate Close err = %v", err)
	}
	if hDup.closedCnt.Load() != 1 || cmpClosed.Load() != 1 {
		t.Fatalf("duplicate Close counts = (ptr=%d, val=%d), want 1/1", hDup.closedCnt.Load(), cmpClosed.Load())
	}
}

type toctouBoundsImage struct {
	first  image.Rectangle
	later  image.Rectangle
	calls  atomic.Int32
	pixelC color.RGBA
}

func (i *toctouBoundsImage) ColorModel() color.Model { return color.RGBAModel }
func (i *toctouBoundsImage) Bounds() image.Rectangle {
	if i.calls.Add(1) == 1 {
		return i.first
	}
	return i.later
}
func (i *toctouBoundsImage) At(int, int) color.Color { return i.pixelC }

type fixedRectImage struct {
	rect   image.Rectangle
	pixelC color.RGBA
}

func (i fixedRectImage) ColorModel() color.Model { return color.RGBAModel }
func (i fixedRectImage) Bounds() image.Rectangle { return i.rect }
func (i fixedRectImage) At(int, int) color.Color { return i.pixelC }

func TestDataPackageValidationBoundaries(t *testing.T) {
	// Empty package fails with ErrInvalidInput.
	if _, err := prepareDataPackage(DataPackage{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty prepareDataPackage = %v, want ErrInvalidInput", err)
	}

	// Nil and typed-nil image, empty bounds, non-canonical 64-bit Dx() wraparound,
	// panicking Bounds(), oversized dims/pixels.
	if _, err := validateAndClonePackageImage(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil image = %v, want ErrInvalidInput", err)
	}
	var typedNilImg *image.RGBA
	if _, err := prepareDataPackage(ImagePackage(typedNilImg)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("typed-nil image = %v, want ErrInvalidInput", err)
	}
	if _, err := prepareDataPackage(ImagePackage(image.NewRGBA(image.Rect(0, 0, 0, 10)))); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty-bounds image = %v, want ErrInvalidInput", err)
	}
	// R4 P2-1: Non-canonical rectangle whose signed Dx() wraps positive on 64-bit platforms
	// must still be rejected via b.Empty().
	wrapEmpty := image.Rectangle{
		Min: image.Point{X: math.MaxInt, Y: 0},
		Max: image.Point{X: math.MinInt + 5, Y: 2},
	}
	if !wrapEmpty.Empty() || wrapEmpty.Dx() <= 0 {
		t.Fatalf("precondition failed for non-canonical wrap rect: empty=%t dx=%d", wrapEmpty.Empty(), wrapEmpty.Dx())
	}
	if _, err := validateAndClonePackageImage(fixedRectImage{rect: wrapEmpty}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("non-canonical wrap rect image = %v, want ErrInvalidInput", err)
	}
	wrapHuge := image.Rectangle{
		Min: image.Point{X: math.MinInt, Y: 0},
		Max: image.Point{X: math.MaxInt, Y: 2},
	}
	if _, err := validateAndClonePackageImage(fixedRectImage{rect: wrapHuge}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative-dx wrap rect image = %v, want ErrInvalidInput", err)
	}
	if _, err := prepareDataPackage(ImagePackage(panicBoundsImage{})); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("panic Bounds image = %v, want ErrInvalidInput", err)
	}
	if _, err := prepareDataPackage(ImagePackage(oversizedImage{w: maxPackageImageDim + 1, h: 1})); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversized dim image = %v, want ErrDataTooLarge", err)
	}
	if _, err := prepareDataPackage(ImagePackage(oversizedImage{w: 8000, h: 4001})); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversized pixels image = %v, want ErrDataTooLarge", err)
	}
	if prep, err := prepareDataPackage(ImagePackage(oversizedImage{w: 4, h: 4})); err != nil || prep.image == nil || prep.image.Bounds() != image.Rect(0, 0, 4, 4) || prep.formats != DataFormatImage {
		t.Fatalf("valid small image = (%+v, %v)", prep, err)
	}
	// Fast paths for *image.RGBA and *image.NRGBA preserve exact pixel values.
	nrgba := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	nrgba.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	clonedNRGBA, err := validateAndClonePackageImage(nrgba)
	if err != nil {
		t.Fatalf("valid NRGBA image = %v", err)
	}
	if r, g, b, a := clonedNRGBA.At(0, 0).RGBA(); r>>8 != 200 || g>>8 != 100 || b>>8 != 50 || a>>8 != 255 {
		t.Fatalf("cloned NRGBA pixel = (%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
	}

	// R3/R4 P2-2 TOCTOU Bounds() defense: fixedBoundsImage locks draw.Draw to the single
	// Bounds() call so subsequent Bounds() shrinking to empty or shifting origin never
	// corrupts cloned pixels, and calls.Load() stays strictly 1.
	red := color.RGBA{R: 255, G: 0, B: 0, A: 255}
	for _, tc := range []struct {
		name  string
		later image.Rectangle
	}{
		{name: "grow", later: image.Rect(0, 0, 20000, 20000)},
		{name: "empty_second", later: image.Rectangle{}},
		{name: "shifted_second", later: image.Rect(100, 100, 102, 102)},
	} {
		t.Run("toctou_bounds_"+tc.name, func(t *testing.T) {
			img := &toctouBoundsImage{
				first:  image.Rect(0, 0, 2, 2),
				later:  tc.later,
				pixelC: red,
			}
			cloned, cloneErr := validateAndClonePackageImage(img)
			if cloneErr != nil || cloned == nil || cloned.Bounds() != image.Rect(0, 0, 2, 2) {
				t.Fatalf("TOCTOU %s image = (%v, %v), want 2x2", tc.name, cloned, cloneErr)
			}
			if img.calls.Load() != 1 {
				t.Fatalf("TOCTOU %s Bounds() called %d times, want 1", tc.name, img.calls.Load())
			}
			r, g, b, a := cloned.At(0, 0).RGBA()
			if r>>8 != 255 || g>>8 != 0 || b>>8 != 0 || a>>8 != 255 {
				t.Fatalf("TOCTOU %s pixel(0,0) = (%d,%d,%d,%d), want solid red", tc.name, r>>8, g>>8, b>>8, a>>8)
			}
		})
	}
	toctouShrink := &toctouBoundsImage{
		first: image.Rect(0, 0, 9000, 1),
		later: image.Rect(0, 0, 2, 2),
	}
	if _, err := validateAndClonePackageImage(toctouShrink); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("TOCTOU shrink image = %v, want ErrDataTooLarge", err)
	}

	// File path byte sum limit (16 MiB) rejected with ErrDataTooLarge.
	half := strings.Repeat("a", platform.MaxDataPackageBytes/2+1)
	overFiles := FilesPackage(
		nil,
		&testFileHandle{path: half},
		&testFileHandle{path: half},
	)
	if _, err := prepareDataPackage(overFiles); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("over-limit file paths = %v, want ErrDataTooLarge", err)
	}
	if prep, err := prepareDataPackage(FilesPackage(&testFileHandle{path: "/tmp/ok.txt"})); err != nil || prep.formats != DataFormatFiles || len(prep.files) != 1 {
		t.Fatalf("valid file path = (%+v, %v)", prep, err)
	}

	// Multi-format prepareDataPackage computes exact formats bitmask.
	multiPrep, err := prepareDataPackage(DataPackage{
		Text:   "hi",
		HTML:   "<b>hi</b>",
		URLs:   []string{"https://example.com"},
		Custom: map[string][]byte{"application/x-ok": {1}},
	})
	if err != nil || multiPrep.formats != (DataFormatText|DataFormatHTML|DataFormatURLs|DataFormatCustom) {
		t.Fatalf("multi prepareDataPackage = (%+v, %v)", multiPrep, err)
	}

	// Custom validation: empty value -> ErrInvalidInput; >16 MiB -> ErrDataTooLarge.
	if _, err := prepareDataPackage(DataPackage{Custom: map[string][]byte{"application/x-empty": {}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty custom = %v, want ErrInvalidInput", err)
	}
	if _, err := prepareDataPackage(DataPackage{Text: strings.Repeat("x", platform.MaxDataPackageBytes+1)}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversized text = %v, want ErrDataTooLarge", err)
	}

	// Readable data validation permits 0-byte custom, and cloneNonEmptyCustomMap drops empty entries.
	rd := platform.ClipboardData{
		Text: "ok",
		Custom: map[string][]byte{
			"application/x-empty": {},
			"application/x-keep":  {1, 2},
		},
	}
	if err := validateReadableDataPackage(rd); err != nil {
		t.Fatalf("validateReadableDataPackage = %v", err)
	}
	if cloneNonEmptyCustomMap(nil) != nil {
		t.Fatal("cloneNonEmptyCustomMap(nil) != nil")
	}
	if cloneNonEmptyCustomMap(map[string][]byte{"application/x-empty": {}}) != nil {
		t.Fatal("cloneNonEmptyCustomMap(all empty) != nil")
	}
	cloned := cloneNonEmptyCustomMap(rd.Custom)
	if len(cloned) != 1 || len(cloned["application/x-keep"]) != 2 {
		t.Fatalf("cloneNonEmptyCustomMap = %+v", cloned)
	}
}

func TestPrepareDataPackageIsolatesFileHandlePathPanic(t *testing.T) {
	t.Parallel()
	panicSpy := &extSpyFile{
		name: "boom.txt",
		onPath: func(int32) string {
			panic("prep-path-boom")
		},
	}
	if _, err := prepareDataPackage(FilesPackage(panicSpy)); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "prep-path-boom") {
		t.Fatalf("prepareDataPackage Path() panic err = %v, want ErrInvalidInput(prep-path-boom)", err)
	}

	// End-to-end outbound headless trigger: returns ErrInvalidInput and closes all owned handles.
	peerSpy := &extSpyFile{name: "peer.txt", path: "/tmp/peer.txt"}
	dragPanicSpy := &extSpyFile{
		name: "drag-boom.txt",
		onPath: func(int32) string {
			panic("drag-prep-boom")
		},
	}
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Files: []FileHandle{peerSpy, dragPanicSpy}}, DropCopy
		}, nil)
	hc, _, _ := newExtDragOutTestHC(t, nil, root)
	id, _ := hc.win.pipeline.tree.lookupByID("src")
	if _, _, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy)); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "drag-prep-boom") {
		t.Fatalf("TriggerExternalDragNode Path() panic err = %v, want ErrInvalidInput(drag-prep-boom)", err)
	}
	if peerSpy.closeCalls.Load() != 1 || dragPanicSpy.closeCalls.Load() != 1 {
		t.Fatalf("owned handles not closed after Path() panic: peer=%d panic=%d, want 1, 1",
			peerSpy.closeCalls.Load(), dragPanicSpy.closeCalls.Load())
	}
}

func TestPrepareDataPackageRejectsFileHandlePathWithNUL(t *testing.T) {
	t.Parallel()
	nulSpy := &extSpyFile{name: "bad.txt", path: "/tmp/bad\x00name.txt"}
	if _, err := prepareDataPackage(FilesPackage(nulSpy)); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "NUL byte") {
		t.Fatalf("prepareDataPackage NUL path err = %v, want ErrInvalidInput(NUL byte)", err)
	}
}
