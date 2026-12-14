package ui

import (
	"context"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

//go:embed testdata/image-source/alpha.png
var embeddedTestImage embed.FS

type imageTestRead struct {
	image []byte
	err   error
}

type imageTestCall struct {
	name   string
	result chan imageTestRead
}

func imageTestReader(t *testing.T, h *Headless) <-chan imageTestCall {
	t.Helper()
	calls, stop := make(chan imageTestCall, 8), make(chan struct{})
	t.Cleanup(func() { close(stop) })
	h.Run(func(a *App) {
		a.imageLoader().read = func(_ context.Context, source ImageSource) ([]byte, error) {
			call := imageTestCall{name: filepath.Base(source.key.name), result: make(chan imageTestRead, 1)}
			calls <- call
			select {
			case result := <-call.result:
				return result.image, result.err
			case <-stop:
				return nil, fs.ErrClosed
			}
		}
	})
	return calls
}

func nextImageTestCall(t *testing.T, calls <-chan imageTestCall, expected string) imageTestCall {
	t.Helper()
	select {
	case call := <-calls:
		if call.name != expected {
			t.Fatalf("image read = %q, want %q", call.name, expected)
		}
		return call
	case <-time.After(5 * time.Second):
		t.Fatalf("no image read for %s", expected)
		return imageTestCall{}
	}
}

func waitImageTest(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("image condition did not become true")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestImageSourceLoading(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	var source ImageSource
	var shown, broken, twin bool
	var loaded ImageLoad
	var calls, latest int
	handlerVersion := 1
	view := newView(func(cx *Cx) Element {
		current := handlerVersion
		root := Div().Column().AlignItems(Start)
		if shown {
			root.Child(ImageFromSource(source).ID("img").Label("Photo").OnLoad(func(cx *Cx, info ImageLoad) {
				calls++
				loaded, latest = info, current
				if n := cx.w.presented.byID.get("img"); n == nil || n.img == nil || n.bounds.Width != 3 {
					t.Error("callback ran before its image frame was published")
				}
			}))
		}
		if twin {
			root.Child(ImageFromSource(source).ID("copy"))
		}
		if broken {
			root.Child(Div().ID("duplicate"), Div().ID("duplicate"))
		}
		return root
	})
	h := NewHeadless(view, HeadlessOptions{verifyIncremental: true, verifyNotify: true})
	t.Cleanup(h.Close)
	reader := imageTestReader(t, h)
	h.Run(func(a *App) {
		source, shown = ImageFile("photo.png"), true
		h.w.invalidate(view)
	})
	call := nextImageTestCall(t, reader, "photo.png")
	h.Run(func(a *App) {
		if h.w.busyTasks() != 1 || !h.w.stable() || h.w.idle() {
			t.Error("stable cold frame should still be busy")
		}
		broken = true // Result invalidation will cause the failed build.
	})
	oldFrame := h.w.presented
	call.result <- imageTestRead{image: png}
	h.Settle()
	h.Run(func(a *App) {
		if h.w.presented != oldFrame || calls != 0 || h.w.busyTasks() != 0 {
			t.Error("failed result frame changed the old frame, ran a callback or retained its wait")
		}
		broken, twin, handlerVersion = false, true, 2
		h.w.invalidate(view)
	})
	h.Settle()
	h.Run(func(a *App) {
		f := h.w.presented
		first, copy := f.byID.get("img"), f.byID.get("copy")
		if first == nil || first.img == nil || copy == nil || copy.img != first.img {
			t.Error("ready pixels not reused")
		}
		if calls != 1 || loaded != (ImageLoad{PixelWidth: 3, PixelHeight: 2}) || latest != handlerVersion {
			t.Errorf("callback: count %d, size %+v, render %d/%d", calls, loaded, latest, handlerVersion)
		}
		h.w.invalidate(view)
	})
	h.Settle()
	if calls != 1 || len(reader) != 0 || len(h.Errors()) != 1 {
		t.Fatalf("callbacks=%d unread=%d build errors=%v", calls, len(reader), h.Errors())
	}
}

func TestImageSourceWindowClosedDuringCommit(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return Div() }))
	imageTestReader(t, h)
	var child *windowRuntime
	h.Run(func(a *App) {
		win := a.OpenWindow(WindowOptions{}, newView(func(*Cx) Element {
			return Div().ID("s").Height(20).OverflowYScroll().
				OnScroll(func(cx *Cx, _ ScrollInfo) { cx.Window().Close() }).
				Child(ImageFromSource(ImageFile("A")).Width(10).Height(60))
		}))
		child = win.rt
	})
	waitImageTest(t, func() bool {
		var closed bool
		h.Run(func(*App) { closed = child.closed })
		return closed
	})
	h.Run(func(a *App) {
		if child.sourceSubscriptions != nil || child.imageBusy.Load() != 0 {
			t.Errorf("closed window kept image state: subscriptions=%v busy=%d",
				child.sourceSubscriptions != nil, child.imageBusy.Load())
		}
		for key, job := range a.images.jobs {
			if len(job.listeners) != 0 {
				t.Errorf("job %s still has %d listeners after its window closed", key.name, len(job.listeners))
			}
		}
	})
}

func TestImageSourceSharedRequests(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	jpeg := readImageSourceFixture(t, "progressive.jpg")
	var source ImageSource
	var shown bool
	var mainCalls, childCalls int
	view := newView(func(cx *Cx) Element {
		if !shown {
			return Div()
		}
		return ImageFromSource(source).ID("img").OnLoad(func(*Cx, ImageLoad) { mainCalls++ })
	})
	h := headless(t, view)
	reader := imageTestReader(t, h)
	h.Run(func(a *App) {
		source, shown = ImageFile("A"), true
		h.w.invalidate(view)
		a.OpenWindow(WindowOptions{}, newView(func(*Cx) Element {
			return ImageFromSource(source).OnLoad(func(*Cx, ImageLoad) { childCalls++ })
		}))
	})
	old := nextImageTestCall(t, reader, "A")
	windows := h.Windows()
	if len(windows) != 2 {
		t.Fatalf("windows: %d", len(windows))
	}
	h.Run(func(a *App) {
		child := windows[1].w
		if h.w.busyTasks() != 1 || child.busyTasks() != 1 || a.images.local.active != 1 {
			t.Error("same key was not coalesced across windows")
		}
		windows[1].Window().Close()
		if child.busyTasks() != 0 || h.w.busyTasks() != 1 {
			t.Error("closing one subscriber changed the wrong window's wait")
		}
		source = ImageFile("B")
		h.w.invalidate(view)
	})
	middle := nextImageTestCall(t, reader, "B")
	h.Run(func(a *App) {
		source = ImageFile("A")
		h.w.invalidate(view)
	})
	old.result <- imageTestRead{image: jpeg}
	fresh := nextImageTestCall(t, reader, "A")
	h.Run(func(a *App) {
		if h.w.presented.byID.get("img").img != nil || mainCalls != 0 {
			t.Error("old A filled its replacement")
		}
	})
	middle.result <- imageTestRead{image: jpeg}
	fresh.result <- imageTestRead{image: png}
	h.Settle()
	if mainCalls != 1 || childCalls != 0 {
		t.Fatalf("load callbacks main=%d child=%d", mainCalls, childCalls)
	}
	h.Run(func(a *App) {
		source = ImageFile("A").WithVersion("late")
		h.w.invalidate(view)
	})
	late := nextImageTestCall(t, reader, "A")
	var mailbox *imageMailbox
	h.Run(func(a *App) { mailbox = a.images.mailbox })
	h.Close()
	waitImageTest(t, func() bool {
		mailbox.mu.Lock()
		defer mailbox.mu.Unlock()
		return mailbox.wake == nil && len(mailbox.results) == 0 && h.w.imageBusy.Load() == 0
	})
	late.result <- imageTestRead{image: png}
	if mainCalls != 1 || childCalls != 0 || h.w.imageBusy.Load() != 0 {
		t.Fatalf("headless close did not clear subscriptions: callbacks=%d/%d busy=%d", mainCalls, childCalls, h.w.imageBusy.Load())
	}
}

func TestImageSourceIdentity(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	jpeg := jpegWithOrientation(readImageSourceFixture(t, "progressive.jpg"), binary.LittleEndian, 6, nil)
	oriented := ImageBytes(jpeg)
	input := append([]byte(nil), png...)
	owned := ImageBytes(input)
	input[0] = 0
	uncomparable := fstest.MapFS{"img": &fstest.MapFile{Data: png}}
	if ImageResource(uncomparable, "img").key == ImageResource(uncomparable, "img").key || owned.key == ImageBytes(png).key {
		t.Fatal("distinct constructed sources alias")
	}
	var notified ImageLoad
	count := 0
	dir := filepath.Join("testdata", "image-source")
	view := newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			ImageFromSource(ImageResource(embeddedTestImage, "testdata/image-source/alpha.png")).ID("embedded"),
			ImageFromSource(ImageResource(os.DirFS(dir), "alpha.png")).ID("directory"),
			ImageFromSource(owned).ID("bytes").OnLoad(func(*Cx, ImageLoad) { count++ }),
			ImageFromSource(oriented).ID("default"),
			ImageFromSource(oriented.WithEmbeddedOrientation(true).WithScale(2)).ID("two").
				OnLoad(func(_ *Cx, load ImageLoad) { notified = load }),
			ImageFromSource(oriented.WithEmbeddedOrientation(false)).ID("raw"),
		)
	})
	h := NewHeadless(view, HeadlessOptions{verifyIncremental: true, verifyNotify: true, Scale: 2})
	t.Cleanup(h.Close)
	h.Settle()
	h.Run(func(a *App) {
		f := h.w.presented
		if f.byID.get("embedded").img == nil || f.byID.get("directory").img == nil || f.byID.get("bytes").img == nil {
			t.Error("resource or owned bytes did not load")
		}
		x, y, raw := f.byID.get("default"), f.byID.get("two"), f.byID.get("raw")
		if x.img == nil || x.img != y.img || x.img == raw.img || notified != (ImageLoad{PixelWidth: 2, PixelHeight: 3}) {
			t.Error("EXIF or density reused the wrong result")
		}
		if x.localSize(h.w.scale) != (Size{Width: 2, Height: 3}) || y.localSize(h.w.scale) != (Size{Width: 1, Height: 1.5}) ||
			raw.localSize(h.w.scale) != (Size{Width: 3, Height: 2}) {
			t.Errorf("natural sizes: %v, %v, %v", x.localSize(h.w.scale), y.localSize(h.w.scale), raw.localSize(h.w.scale))
		}
		h.w.invalidate(view)
	})
	h.Settle()
	if count != 1 {
		t.Errorf("callback repeated for stable bytes: %d", count)
	}
	noErrors(t, h)
}

func TestImageSourceUnstableIdentity(t *testing.T) {
	// Exercise the runtime warning without the independent Notify diagnostic.
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	png := readImageSourceFixture(t, "alpha.png")
	shown := false
	var reads atomic.Int32
	view := newView(func(*Cx) Element {
		if !shown {
			return Div()
		}
		return ImageFromSource(ImageBytes(png)).ID("unstable")
	})
	h := headless(t, view)
	var alerts []string
	h.Run(func(a *App) {
		h.w.imageSubscriptions().warn = func(s string) {
			alerts = append(alerts, s)
			if len(alerts) == 1 {
				shown = false
				h.w.invalidate(view)
			}
		}
		loader := a.imageLoader()
		loader.decode = func(ctx context.Context, data []byte, raw bool, scale float32) (*image.RGBA, error) {
			reads.Add(1)
			return decodeSourceImage(ctx, data, raw, scale)
		}
		shown = true
		h.w.invalidate(view)
	})
	h.Settle()
	if len(alerts) != 1 || !strings.Contains(alerts[0], "unstable") ||
		!strings.Contains(alerts[0], "docs/GUIDE.md#image-sources") || reads.Load() < 3 {
		t.Fatalf("unstable identity: alerts=%v decode attempts=%d", alerts, reads.Load())
	}
	noErrors(t, h)
}

func TestImageSourceLimits(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	emptyBytes := make([]byte, maxImageEncodedBytes+1)
	missingErr := fs.ErrNotExist
	dirErr := fs.ErrInvalid
	if imageFileUnsupported() {
		missingErr = ErrUnsupported
		dirErr = ErrUnsupported
	}
	for _, tc := range []struct {
		name   string
		source ImageSource
		err    error
	}{
		{"missing", ImageFile(filepath.Join(t.TempDir(), "missing")), missingErr},
		{"directory", ImageFile(t.TempDir()), dirErr},
		{"name", ImageResource(embeddedTestImage, "../alpha.png"), fs.ErrInvalid},
		{"zero-source", ImageSource{}, fs.ErrInvalid},
		{"zero-scale", ImageBytes(png).WithScale(0), fs.ErrInvalid},
		{"negative-scale", ImageBytes(png).WithScale(-1), fs.ErrInvalid},
		{"nan-scale", ImageBytes(png).WithScale(float32(math.NaN())), fs.ErrInvalid},
		{"inf-scale", ImageBytes(png).WithScale(float32(math.Inf(1))), fs.ErrInvalid},
		{"encoded-bound", ImageBytes(emptyBytes[:maxImageEncodedBytes]), image.ErrFormat},
		{"encoded-over", ImageBytes(emptyBytes), ErrImageTooLarge},
		{"side-over", ImageBytes(pngHeader(maxSourceImageSide+1, 1)), ErrImageTooLarge},
		{"pixels-over", ImageBytes(pngHeader(8000, 4001)), ErrImageTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			view := newView(func(*Cx) Element {
				return ImageFromSource(tc.source).OnError(func(_ *Cx, cause error) { err = cause })
			})
			h := headless(t, view)
			if !errors.Is(err, tc.err) {
				t.Errorf("got %v, want %v", err, tc.err)
			}
			noErrors(t, h)
		})
	}
}

func TestImageSourceFormatFrames(t *testing.T) {
	names := []string{"alpha.png", "progressive.jpg", "offset.gif", "lossy.webp", "lossless.webp", "palette.bmp", "alpha.bmp", "first.tiff", "pages.tiff"}
	want := make(map[string]*image.RGBA, len(names))
	for _, name := range names {
		pixels, err := decodeSourceImage(context.Background(), readImageSourceFixture(t, name), false, 1)
		if err != nil {
			t.Fatal(err)
		}
		want[name] = pixels
	}
	dir := os.DirFS(filepath.Join("testdata", "image-source"))
	view := newView(func(*Cx) Element {
		root := Div().Column().AlignItems(Start)
		for _, name := range names {
			root.Child(ImageFromSource(ImageResource(dir, name)).ID(name).Label(name))
		}
		return root
	})
	h := headless(t, view)
	h.Run(func(a *App) {
		for _, name := range names {
			n := h.w.presented.byID.get(name)
			if n == nil || n.img == nil {
				t.Errorf("%s did not load", name)
				continue
			}
			sameImage(t, n.img.rgba, want[name])
		}
	})
	noErrors(t, h)
}

func TestImageSourceFileVersion(t *testing.T) {
	if imageFileUnsupported() {
		t.Skip("ImageFile is unsupported on js/wasm")
	}
	png := readImageSourceFixture(t, "alpha.png")
	jpeg := jpegWithOrientation(readImageSourceFixture(t, "progressive.jpg"), binary.LittleEndian, 6, nil)
	path := filepath.Join(t.TempDir(), "photo")
	if err := os.WriteFile(path, png, 0600); err != nil {
		t.Fatal(err)
	}
	source, showNew := ImageFile(path), false
	view := newView(func(*Cx) Element {
		root := Div().Column().AlignItems(Start).Child(ImageFromSource(source).ID("original"))
		if showNew {
			root.Child(ImageFromSource(source.WithVersion("replacement")).ID("replacement"))
		}
		return root
	})
	h := headless(t, view)
	var old *ImageData
	h.Run(func(a *App) { old = h.w.presented.byID.get("original").img })
	if old == nil {
		t.Fatal("ordinary file did not load")
	}
	if err := os.WriteFile(path, jpeg, 0600); err != nil {
		t.Fatal(err)
	}
	h.Run(func(a *App) {
		showNew = true
		h.w.invalidate(view)
	})
	h.Settle()
	h.Run(func(a *App) {
		f := h.w.presented
		if f.byID.get("original").img != old {
			t.Error("an active original version lost its pixels")
		}
		replacement := f.byID.get("replacement").img
		if width, height := replacement.Size(); width != 2 || height != 3 {
			t.Errorf("replacement size = %dx%d, want 2x3", width, height)
		}
	})
	noErrors(t, h)
}

func TestImageSourceManySubscribersNotification(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	for _, tc := range []struct {
		name     string
		count    int
		wantMany bool
	}{
		{name: "inline-2-subscribers", count: 2, wantMany: false},
		{name: "many-4-subscribers", count: 4, wantMany: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := ImageFile("shared-" + tc.name + ".png")
			shown := false
			loads := make([]int, tc.count)
			views := make([]View, tc.count)
			for i := range tc.count {
				idx := i
				views[i] = newView(func(*Cx) Element {
					if !shown {
						return Div().ID("empty")
					}
					return ImageFromSource(source).ID("img").OnLoad(func(*Cx, ImageLoad) {
						loads[idx]++
					})
				})
			}
			root := newView(func(*Cx) Element {
				col := Div().ID("root").Column().AlignItems(Start)
				for i := range tc.count {
					col.Child(Div().ID(fmt.Sprintf("v%d", i)).Child(Embed(views[i])))
				}
				return col
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			reader := imageTestReader(t, h)
			h.Run(func(*App) {
				shown = true
				for i := range tc.count {
					h.w.invalidate(views[i])
				}
			})
			call := nextImageTestCall(t, reader, filepath.Base(source.key.name))
			h.do(func() {
				subs := h.w.sourceSubscriptions
				if subs == nil {
					t.Fatal("missing sourceSubscriptions")
				}
				var set imageSlotSet
				found := false
				wantBase := filepath.Base(source.key.name)
				for k, v := range subs.byKey {
					if filepath.Base(k.name) == wantBase {
						set, found = v, true
						break
					}
				}
				if !found {
					t.Fatal("source missing from byKey before load completes")
				}
				if tc.wantMany {
					if set.many == nil || len(set.many) != tc.count || set.count != 0 {
						t.Fatalf("expected many map of %d slots, got %+v", tc.count, set)
					}
				} else {
					if set.many != nil || int(set.count) != tc.count {
						t.Fatalf("expected inline set of %d slots, got %+v", tc.count, set)
					}
				}
			})
			call.result <- imageTestRead{image: png}
			h.Settle()
			noErrors(t, h)
			for i := range tc.count {
				if loads[i] != 1 {
					t.Fatalf("subscriber %d OnLoad count = %d, want 1", i, loads[i])
				}
			}
			h.do(func() {
				for i := range tc.count {
					n := h.w.presented.byID.get(fmt.Sprintf("root/v%d/img", i))
					if n == nil || n.img == nil {
						t.Fatalf("subscriber %d rendered node missing loaded image", i)
					}
				}
			})
		})
	}
}
