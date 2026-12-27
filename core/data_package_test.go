package core

import (
	"errors"
	"image"
	"image/color"
	"io"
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

func TestDataPackageValidationBoundaries(t *testing.T) {
	// Empty package fails with ErrInvalidInput.
	if _, err := validateAndCloneDataPackage(DataPackage{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty validateAndCloneDataPackage = %v, want ErrInvalidInput", err)
	}

	// Nil and typed-nil image, empty bounds, panicking Bounds(), oversized dims/pixels.
	if _, err := validateAndClonePackageImage(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil image = %v, want ErrInvalidInput", err)
	}
	var typedNilImg *image.RGBA
	if _, err := validateAndCloneDataPackage(ImagePackage(typedNilImg)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("typed-nil image = %v, want ErrInvalidInput", err)
	}
	if _, err := validateAndCloneDataPackage(ImagePackage(image.NewRGBA(image.Rect(0, 0, 0, 10)))); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty-bounds image = %v, want ErrInvalidInput", err)
	}
	if _, err := validateAndCloneDataPackage(ImagePackage(panicBoundsImage{})); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("panic Bounds image = %v, want ErrInvalidInput", err)
	}
	if _, err := validateAndCloneDataPackage(ImagePackage(oversizedImage{w: maxPackageImageDim + 1, h: 1})); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversized dim image = %v, want ErrDataTooLarge", err)
	}
	if _, err := validateAndCloneDataPackage(ImagePackage(oversizedImage{w: 8000, h: 4001})); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversized pixels image = %v, want ErrDataTooLarge", err)
	}
	if cloned, err := validateAndCloneDataPackage(ImagePackage(oversizedImage{w: 4, h: 4})); err != nil || cloned == nil || cloned.Bounds() != image.Rect(0, 0, 4, 4) {
		t.Fatalf("valid small image = (%v, %v)", cloned, err)
	}

	// R3 TOCTOU Bounds() defense: 1st call returns 2x2, subsequent calls return 20000x20000 ->
	// allocation is locked to 2x2 with zero OOM; 1st call returning 9000x1 is deterministically rejected.
	toctouGrow := &toctouBoundsImage{
		first:  image.Rect(0, 0, 2, 2),
		later:  image.Rect(0, 0, 20000, 20000),
		pixelC: color.RGBA{R: 12, G: 34, B: 56, A: 255},
	}
	clonedGrow, err := validateAndClonePackageImage(toctouGrow)
	if err != nil || clonedGrow == nil || clonedGrow.Bounds() != image.Rect(0, 0, 2, 2) {
		t.Fatalf("TOCTOU grow image = (%v, %v), want 2x2", clonedGrow, err)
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
	if _, err := validateAndCloneDataPackage(overFiles); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("over-limit file paths = %v, want ErrDataTooLarge", err)
	}
	if _, err := validateAndCloneDataPackage(FilesPackage(&testFileHandle{path: "/tmp/ok.txt"})); err != nil {
		t.Fatalf("valid file path = %v", err)
	}

	// Custom validation: empty value -> ErrInvalidInput; >16 MiB -> ErrDataTooLarge.
	if _, err := validateAndCloneDataPackage(DataPackage{Custom: map[string][]byte{"application/x-empty": {}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty custom = %v, want ErrInvalidInput", err)
	}
	if _, err := validateAndCloneDataPackage(DataPackage{Text: strings.Repeat("x", platform.MaxDataPackageBytes+1)}); !errors.Is(err, ErrDataTooLarge) {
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
