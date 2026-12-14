package images

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func prepareHotList(tb testing.TB, predecoded bool) (*imageList, *ui.Headless) {
	tb.Helper()
	v, err := newImageList(1, hotImages, predecoded)
	if err != nil {
		tb.Fatal(err)
	}
	warmed := false
	v.fail = func(err error) { tb.Error(err) }
	v.start = func(cx *ui.Cx) { v.beginWarmup(cx, func() { warmed = true }) }
	h := ui.NewHeadless(v, ui.HeadlessOptions{Width: width, Height: height, ManualClock: true})
	tb.Cleanup(h.Close)
	h.Run(func(*ui.App) {
		if !warmed || v.y != 0 {
			tb.Error("warmup did not return the list to its start")
		}
	})
	if err := h.Errors(); len(err) != 0 {
		tb.Fatal(err)
	}
	// Files can be re-opened during the sweep if their last subscription
	// disappeared before the first decode. Only measured reads must be zero.
	if n := v.corpus.files.opens.Load(); n < hotImages {
		tb.Fatalf("warmup opened %d resources, want at least %d", n, hotImages)
	}
	return v, h
}

type blockedFS struct {
	fs.FS
	started chan struct{}
	release chan struct{}
}

func (f *blockedFS) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	return &blockedFile{file, f}, nil
}

type blockedFile struct {
	fs.File
	source *blockedFS
}

func (f *blockedFile) Read([]byte) (int, error) {
	select {
	case f.source.started <- struct{}{}:
	default:
	}
	<-f.source.release
	return 0, io.EOF
}

func testWarmupFailure(t *testing.T, files fs.FS, timeout time.Duration) error {
	t.Helper()
	list := &imageList{corpus: &corpus{files: &countedFS{FS: files}, names: []string{"bad.png"}}}
	h := ui.NewHeadless(&largePair{}, ui.HeadlessOptions{ManualClock: true})
	defer h.Close()
	done := make(chan error, 1)
	h.Run(func(app *ui.App) {
		stop, err := run(app, Options{Hot: true}, list, timeout)
		if err != nil {
			done <- err
			return
		}
		app.OnQuit(func() {
			summary, err := stop()
			reads := list.corpus.files.opens.Load()
			want := fmt.Sprintf("warmup reads=%d, measured reads=0,", reads)
			if reads == 0 || !strings.Contains(summary, want) || list.requests != 0 {
				t.Errorf("expected warmup reads only, got %q", summary)
			}
			done <- err
		})
	})
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "phase=warmup") {
			t.Fatalf("expected warmup failure, got %v", err)
		}
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("image warmup did not quit")
		return nil
	}
}

func TestCorruptImageEndsWarmup(t *testing.T) {
	files := fstest.MapFS{"bad.png": {Data: []byte("invalid image")}}
	err := testWarmupFailure(t, files, 30*time.Second)
	if !errors.Is(err, image.ErrFormat) || !strings.Contains(err.Error(), "bad.png") {
		t.Fatalf("lost image name or decode error: %v", err)
	}
}

func TestBlockedReadEndsWarmup(t *testing.T) {
	files := &blockedFS{
		FS:      fstest.MapFS{"bad.png": {Data: []byte("blocked")}},
		started: make(chan struct{}, 1), release: make(chan struct{}),
	}
	defer close(files.release)
	err := testWarmupFailure(t, files, 500*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || len(files.started) == 0 {
		t.Fatalf("expected timeout during blocked read, got %v (reads=%d)", err, len(files.started))
	}
}

// TestHotListReplay checks the scripted warm-up, fixed geometry and reuse
// of already decoded sources after rows leave and enter the viewport.
func TestHotListReplay(t *testing.T) {
	for _, variant := range []struct {
		name       string
		predecoded bool
	}{{"resource", false}, {"predecoded", true}} {
		t.Run(variant.name, func(t *testing.T) {
			v, h := prepareHotList(t, variant.predecoded)
			reads := v.corpus.files.opens.Load()
			for i := range 20 {
				if err := h.Scroll("images", scrollDistance); err != nil {
					t.Fatal(err)
				}
				h.Run(func(*ui.App) {
					if want := float32(i+1) * scrollDistance; v.y != want {
						t.Errorf("step %d offset %g, want %g", i, v.y, want)
					}
				})
			}
			h.Settle()
			if actual := v.corpus.files.opens.Load(); actual != reads {
				t.Fatalf("warm list caused %d reads during replay", actual-reads)
			}
		})
	}
}

// BenchmarkImageSourceHotList compares the resource and predecoded paths
// using the same 1000 rows, 32 warm images, and two-row wheel step.
func BenchmarkImageSourceHotList(b *testing.B) {
	for _, manual := range []bool{false, true} {
		name := "resource"
		if manual {
			name = "predecoded"
		}
		b.Run(name, func(b *testing.B) {
			v, h := prepareHotList(b, manual)
			reads := v.corpus.files.opens.Load()
			delta := float32(scrollDistance)
			// Each direction has more than enough room before reaching
			// the end of the 1000-row list.
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if i%300 == 0 && i != 0 {
					delta = -delta
				}
				if err := h.Scroll("images", delta); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			h.Settle()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			actual := v.corpus.files.opens.Load() - reads
			b.ReportMetric(float64(actual)/float64(b.N), "reads/op")
			if actual != 0 {
				b.Fatalf("hot replay opened %d resources", actual)
			}
		})
	}
}

type coldDecodeView struct {
	files   *countedFS
	name    string
	version string
	handle  *ui.Handle
	done    chan error
}

func (v *coldDecodeView) Render(cx *ui.Cx) ui.Element {
	if v.handle == nil {
		v.handle = cx.Handle()
	}
	if v.version == "" {
		return ui.Div()
	}
	return ui.ImageFromSource(ui.ImageResource(v.files, v.name).WithVersion(v.version)).
		Width(64).Height(64).
		OnLoad(func(*ui.Cx, ui.ImageLoad) { v.done <- nil }).
		OnError(func(_ *ui.Cx, err error) { v.done <- err })
}

// BenchmarkImageSourceColdDecode measures one cold 256×256 PNG from source
// lookup through background decode and result-frame publication. Each new
// version forces a cache miss, and the previous callback gates the next trial.
func BenchmarkImageSourceColdDecode(b *testing.B) {
	c, err := newCorpus(1, 1)
	if err != nil {
		b.Fatal(err)
	}
	v := &coldDecodeView{files: c.files, name: c.names[0], done: make(chan error, 1)}
	h := ui.NewHeadless(v, ui.HeadlessOptions{Width: width, Height: height, ManualClock: true})
	defer h.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		version := strconv.Itoa(i)
		v.handle.Update(func(*ui.Cx) { v.version = version })
		if err := <-v.done; err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if reads := v.files.opens.Load(); reads != uint64(b.N) {
		b.Fatalf("opened %d resources, want %d", reads, b.N)
	}
}
