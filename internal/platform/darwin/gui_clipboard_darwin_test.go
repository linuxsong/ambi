//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDarwinClipboardHTMLByteLimit(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	// An in-memory item implements the HTML read selectors without using the system pasteboard.
	raw := make([]byte, platform.MaxDataPackageBytes*2+2+1)
	copy(raw, []byte{0xff, 0xfe, 'a', 0})
	onAnyMain(t, func() {
		withPool(func() {
			for _, n := range []int{len(raw) - 1, len(raw)} {
				item := send(class("NSPasteboardItem"), "new")
				defer send(item, "release")
				if !sendBool(item, "setData:forType:", nsData(raw[:n]), nsPasteboardTypeHTML) {
					t.Errorf("could not set %d bytes of HTML", n)
					continue
				}
				got, err := readPasteboardData(item, platform.ClipboardHTML)
				if n == len(raw) {
					if !errors.Is(err, platform.ErrDataTooLarge) {
						t.Errorf("raw HTML cap+1: %v", err)
					}
				} else if err != nil || got.HTML != "a" {
					t.Errorf("raw HTML at cap: %d decoded bytes, %v", len(got.HTML), err)
				}
			}
		})
	})
}

// usePrivatePasteboard makes the clipboard methods use an empty private
// named pasteboard until the test ends, keeping the user's clipboard.
func usePrivatePasteboard(t *testing.T) objc.ID {
	t.Helper()
	var pb objc.ID
	onMain(t, func() {
		name := fmt.Sprintf("dev.ambi.test.%d.%s", os.Getpid(), t.Name())
		pb = send(class("NSPasteboard"), "pasteboardWithName:", nsString(name))
		send(pb, "retain")
		send(pb, "clearContents")
		gui.pasteboard = func() objc.ID { return pb }
	})
	t.Cleanup(func() {
		onMain(t, func() {
			gui.ClearClipboard()
			gui.pasteboard = func() objc.ID { return send(class("NSPasteboard"), "generalPasteboard") }
			send(pb, "releaseGlobally")
			send(pb, "release")
		})
	})
	return pb
}

// fakeImage is a platform.PendingImage whose encoding ends when the test
// calls finish (or Cancel).
type fakeImage struct {
	done     chan struct{}
	once     sync.Once
	png      []byte
	canceled atomic.Bool
}

func newFakeImage() *fakeImage { return &fakeImage{done: make(chan struct{})} }

func (f *fakeImage) finish(png []byte) {
	f.once.Do(func() {
		f.png = png
		close(f.done)
	})
}

func (f *fakeImage) Done() <-chan struct{} { return f.done }
func (f *fakeImage) PNG() []byte           { <-f.done; return f.png }
func (f *fakeImage) Image() image.Image    { return nil } // darwin writes only the PNG
func (f *fakeImage) Cancel()               { f.canceled.Store(true); f.finish(nil) }

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.Set(1, 1, color.NRGBA{R: 200, G: 10, B: 30, A: 128})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// readClipboardData calls ReadClipboardData on the UI thread and returns
// what done received.
func readClipboardData(t *testing.T, want platform.ClipboardFormat) platform.ClipboardData {
	t.Helper()
	got := make(chan platform.ClipboardData, 1)
	onMain(t, func() {
		gui.ReadClipboardData(want, func(d platform.ClipboardData, err error) {
			if err != nil {
				t.Errorf("ReadClipboardData: %v", err)
			}
			if !isMainThread() {
				t.Error("ReadClipboardData called done off the UI thread")
			}
			got <- d
		})
	})
	select {
	case d := <-got:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("ReadClipboardData did not call done")
		return platform.ClipboardData{}
	}
}

// pasteboardTypes lists the types of pb (UI thread).
func pasteboardTypes(pb objc.ID) []string {
	var out []string
	for _, typ := range axArray(send(pb, "types")) {
		out = append(out, goString(typ))
	}
	return out
}

const (
	clipText  = platform.ClipboardText
	clipImage = platform.ClipboardImage
)

func TestGUIClipboardImage(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)
	data := testPNG(t)
	img := newFakeImage()
	img.finish(data)
	var err error
	var formats platform.ClipboardFormat
	var owns bool
	var raw []byte
	var types []string
	onMain(t, func() {
		err = gui.WriteClipboardData(platform.ClipboardData{Text: "chart", Image: img})
		formats = gui.ClipboardFormats()
		owns = gui.OwnsClipboard()
		types = pasteboardTypes(pb)
		raw = goBytes(send(pb, "dataForType:", nsPasteboardTypePNG))
	})
	if err != nil {
		t.Fatalf("WriteClipboardData: %v", err)
	}
	if formats != clipText|clipImage || !owns {
		t.Errorf("after writing: formats %b owns %v, want text and image, owned", formats, owns)
	}
	if !bytes.Equal(raw, data) {
		t.Errorf("public.png holds %d bytes, want the %d written", len(raw), len(data))
	}
	if slices.Contains(types, pasteboardTypeConcealed) || slices.Contains(types, pasteboardTypeTransient) {
		t.Errorf("content not marked sensitive carries the markers: %v", types)
	}
	d := readClipboardData(t, clipText|clipImage)
	if d.Text != "chart" || d.ImageType != "image/png" || !bytes.Equal(d.ImageBytes, data) {
		t.Errorf("read back %q, %q, %d bytes", d.Text, d.ImageType, len(d.ImageBytes))
	}
	if d = readClipboardData(t, clipText); d.Text != "chart" || d.ImageBytes != nil {
		t.Errorf("reading text only got %q and %d image bytes", d.Text, len(d.ImageBytes))
	}

	var n uint64
	onMain(t, func() {
		gui.ClearClipboard()
		formats = gui.ClipboardFormats()
		owns = gui.OwnsClipboard()
		n = uint64(send(send(pb, "types"), "count"))
	})
	if formats != 0 || owns || n != 0 {
		t.Errorf("after ClearClipboard: formats %b owns %v types %d, want empty", formats, owns, n)
	}
}

// An image still encoding is declared at once; a read waits for it, and
// encoding ending without a read writes it too.
func TestGUIClipboardPendingImage(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)
	data := testPNG(t)
	img := newFakeImage()
	var formats platform.ClipboardFormat
	var types []string
	onMain(t, func() {
		gui.WriteClipboardData(platform.ClipboardData{Image: img})
		formats = gui.ClipboardFormats()
		types = pasteboardTypes(pb)
	})
	if formats != clipImage || !slices.Contains(types, goStringOnMain(t, nsPasteboardTypePNG)) {
		t.Fatalf("pending image: formats %b, types %v", formats, types)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		img.finish(data)
	}()
	start := time.Now()
	d := readClipboardData(t, clipImage)
	if !bytes.Equal(d.ImageBytes, data) || d.ImageType != "image/png" {
		t.Fatalf("read during encoding got %q, %d bytes; want the new image", d.ImageType, len(d.ImageBytes))
	}
	if waited := time.Since(start); waited < 150*time.Millisecond {
		t.Errorf("read returned after %v, before encoding ended", waited)
	}
	var owns bool
	onMain(t, func() { owns = gui.OwnsClipboard() })
	if !owns {
		t.Error("not owned after providing the promised image")
	}

	img2 := newFakeImage()
	onMain(t, func() { gui.WriteClipboardData(platform.ClipboardData{Text: "two", Image: img2}) })
	img2.finish(data)
	waitFor(t, "the PNG written after encoding", 5*time.Second, func() bool {
		var written bool
		onMain(t, func() { written = gui.clip.image == nil })
		return written
	})
	var raw []byte
	onMain(t, func() {
		raw = goBytes(send(pb, "dataForType:", nsPasteboardTypePNG))
		owns = gui.OwnsClipboard()
	})
	if !bytes.Equal(raw, data) || !owns {
		t.Errorf("after encoding ended: %d PNG bytes, owned %v", len(raw), owns)
	}
}

func goStringOnMain(t *testing.T, s objc.ID) string {
	t.Helper()
	var out string
	onMain(t, func() { out = goString(s) })
	return out
}

// A newer write replaces an image still encoding: it is canceled and never
// written.
func TestGUIClipboardReplacedImage(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)
	img := newFakeImage()
	onMain(t, func() {
		gui.WriteClipboardData(platform.ClipboardData{Image: img})
		gui.WriteClipboard("newer")
	})
	if !img.canceled.Load() {
		t.Error("replaced image not canceled")
	}
	time.Sleep(100 * time.Millisecond) // let its completion reach the UI thread
	var formats platform.ClipboardFormat
	var types []string
	var owns bool
	onMain(t, func() {
		formats = gui.ClipboardFormats()
		types = pasteboardTypes(pb)
		owns = gui.OwnsClipboard()
	})
	png := goStringOnMain(t, nsPasteboardTypePNG)
	if formats != clipText || slices.Contains(types, png) || !owns {
		t.Errorf("after replacing the image: formats %b types %v owns %v", formats, types, owns)
	}
	if d := readClipboardData(t, clipText|clipImage); d.Text != "newer" || d.ImageBytes != nil {
		t.Errorf("read %q and %d image bytes, want only the newer text", d.Text, len(d.ImageBytes))
	}
}

// Another writer ends ownership; the image still encoding is canceled and
// not written over its content. While the image is promised, AppKit tells
// the owner from inside the other writer's clearContents.
func TestGUIClipboardOtherWriter(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)
	img := newFakeImage()
	var owns, ownsAfter bool
	onMain(t, func() {
		gui.WriteClipboardData(platform.ClipboardData{Text: "mine", Image: img})
		owns = gui.OwnsClipboard()
		send(pb, "clearContents")
		send(pb, "setString:forType:", nsString("theirs"), nsPasteboardTypeString)
		ownsAfter = gui.OwnsClipboard()
	})
	if !owns || ownsAfter {
		t.Fatalf("owned %v before and %v after another writer", owns, ownsAfter)
	}
	waitFor(t, "the image canceled", 5*time.Second, img.canceled.Load)
	var handled bool
	onMain(t, func() { handled = gui.clip.image == nil && !gui.clip.owned })
	if !handled {
		t.Error("the canceled image is still promised")
	}
	var formats platform.ClipboardFormat
	onMain(t, func() { formats = gui.ClipboardFormats() })
	if formats != clipText {
		t.Errorf("formats %b after another writer, want text only", formats)
	}
	if d := readClipboardData(t, clipText|clipImage); d.Text != "theirs" || d.ImageBytes != nil {
		t.Errorf("read %q and %d image bytes, want the other writer's text", d.Text, len(d.ImageBytes))
	}
}

// Copied files come with their icon as an image, which is not reported;
// TIFF images are read when there is no PNG.
func TestGUIClipboardFileURLAndTIFF(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)
	data := testPNG(t)
	var formats platform.ClipboardFormat
	onMain(t, func() {
		types := send(class("NSMutableArray"), "array")
		for _, typ := range []objc.ID{nsPasteboardTypeFileURL, nsPasteboardTypeTIFF, nsPasteboardTypeString} {
			send(types, "addObject:", typ)
		}
		send(pb, "declareTypes:owner:", types, objc.ID(0))
		send(pb, "setString:forType:", nsString("file:///Users/ambi/a.png"), nsPasteboardTypeFileURL)
		send(pb, "setData:forType:", nsData(data), nsPasteboardTypeTIFF)
		send(pb, "setString:forType:", nsString("a.png"), nsPasteboardTypeString)
		formats = gui.ClipboardFormats()
	})
	if formats != clipText|platform.ClipboardFiles {
		t.Errorf("copied file: formats %b, want text and files", formats)
	}
	if d := readClipboardData(t, clipText|clipImage); d.Text != "a.png" || d.ImageBytes != nil || d.ImageType != "" {
		t.Errorf("copied file read %q, %q, %d bytes; want the name without the icon", d.Text, d.ImageType, len(d.ImageBytes))
	}

	// Explicit PNG accompanying a file URL must still be exposed and readable.
	onMain(t, func() {
		types := send(class("NSMutableArray"), "array")
		for _, typ := range []objc.ID{nsPasteboardTypeFileURL, nsPasteboardTypePNG} {
			send(types, "addObject:", typ)
		}
		send(pb, "declareTypes:owner:", types, objc.ID(0))
		send(pb, "setString:forType:", nsString("file:///Users/ambi/a.png"), nsPasteboardTypeFileURL)
		send(pb, "setData:forType:", nsData(data), nsPasteboardTypePNG)
		formats = gui.ClipboardFormats()
	})
	if formats != platform.ClipboardFiles|clipImage {
		t.Errorf("explicit file+PNG formats %b, want files and image", formats)
	}
	if d := readClipboardData(t, platform.ClipboardFiles|clipImage); d.ImageType != "image/png" || !bytes.Equal(d.ImageBytes, data) || len(d.Files) != 1 {
		t.Errorf("explicit file+PNG read = %+v", d)
	}

	// The platform passes the bytes through; the ui decodes them.
	tiff := []byte("II*\x00not decoded here")
	var owns bool
	onMain(t, func() {
		send(pb, "clearContents")
		send(pb, "setData:forType:", nsData(tiff), nsPasteboardTypeTIFF)
		formats = gui.ClipboardFormats()
		owns = gui.OwnsClipboard()
	})
	if formats != clipImage || owns {
		t.Errorf("TIFF: formats %b owned %v, want image, not owned", formats, owns)
	}
	if d := readClipboardData(t, clipImage); d.ImageType != "image/tiff" || !bytes.Equal(d.ImageBytes, tiff) {
		t.Errorf("TIFF read %q, %d bytes", d.ImageType, len(d.ImageBytes))
	}
}

func TestGUIClipboardSensitive(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)
	var types []string
	onMain(t, func() {
		gui.WriteClipboardData(platform.ClipboardData{Text: "s3cret", Sensitive: true})
		types = pasteboardTypes(pb)
	})
	for _, want := range []string{pasteboardTypeConcealed, pasteboardTypeTransient} {
		if !slices.Contains(types, want) {
			t.Errorf("sensitive content lacks %s: %v", want, types)
		}
	}
	if d := readClipboardData(t, clipText); d.Text != "s3cret" {
		t.Errorf("read %q", d.Text)
	}
}

// Before the process may exit (applicationWillTerminate:, or Run
// returning), an image still encoding is waited for and written.
func TestGUIClipboardQuitFlush(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)
	data := testPNG(t)
	img := newFakeImage()
	onMain(t, func() { gui.WriteClipboardData(platform.ClipboardData{Text: "kept", Image: img}) })
	go func() {
		time.Sleep(200 * time.Millisecond)
		img.finish(data)
	}()
	var raw []byte
	var owns bool
	onMain(t, func() {
		gui.flushClipboard()
		owns = gui.OwnsClipboard()
		// Read without the owner: the data must already be there.
		raw = goBytes(send(pb, "dataForType:", nsPasteboardTypePNG))
	})
	if !bytes.Equal(raw, data) || !owns {
		t.Errorf("after flushing: %d PNG bytes, owned %v", len(raw), owns)
	}

	// An image whose encoding ended without a PNG is withdrawn, keeping
	// the text.
	img2 := newFakeImage()
	onMain(t, func() { gui.WriteClipboardData(platform.ClipboardData{Text: "kept", Image: img2}) })
	img2.finish(nil)
	var types []string
	onMain(t, func() {
		send(gui.delegate, "applicationWillTerminate:", objc.ID(0))
		types = pasteboardTypes(pb)
		owns = gui.OwnsClipboard()
	})
	if slices.Contains(types, goStringOnMain(t, nsPasteboardTypePNG)) || !owns {
		t.Errorf("withdrawn image: types %v owned %v", types, owns)
	}
	if d := readClipboardData(t, clipText); d.Text != "kept" {
		t.Errorf("text after withdrawing the image: %q", d.Text)
	}
}

// A pasteboard read may run a nested event loop (the paste privacy alert)
// inside the ui callback that reads. Posted functions and frames, which
// that loop would run, wait until the read returns.
func TestGUIClipboardReadHoldsCallbacks(t *testing.T) {
	requireGUI(t)
	usePrivatePasteboard(t)
	rec := &recorder{}
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi read", Width: 200, Height: 120, Hidden: true}, rec)
		if err != nil {
			panic(err)
		}
		w = pw.(*window)
	})
	t.Cleanup(func() { onMain(t, w.Close) })
	settleFrames(t, rec)
	var posted atomic.Bool
	var postedInside, framedInside bool
	onMain(t, func() {
		gui.readPasteboard(func() {
			gui.Post(func() { posted.Store(true) })
			w.RequestFrame()
			// What the run loop source and the display link do in a
			// nested loop.
			gui.drainPosted()
			w.tick(platform.FrameInfo{})
			postedInside = posted.Load()
			rec.get(func() { framedInside = rec.frames != 0 })
		})
	})
	if postedInside || framedInside {
		t.Fatalf("during the read: posted function ran %v, frame ran %v; want neither", postedInside, framedInside)
	}
	waitFor(t, "the posted function after the read", 5*time.Second, posted.Load)
	waitFor(t, "the requested frame after the read", 5*time.Second, func() (b bool) {
		rec.get(func() { b = rec.frames > 0 })
		return b
	})
}

func readClipboardDataErr(t *testing.T, want platform.ClipboardFormat) (platform.ClipboardData, error) {
	t.Helper()
	type res struct {
		d   platform.ClipboardData
		err error
	}
	ch := make(chan res, 1)
	onMain(t, func() {
		gui.ReadClipboardData(want, func(d platform.ClipboardData, err error) {
			ch <- res{d: d, err: err}
		})
	})
	select {
	case r := <-ch:
		return r.d, r.err
	case <-time.After(10 * time.Second):
		t.Fatal("ReadClipboardData timed out")
		return platform.ClipboardData{}, nil
	}
}

func TestGUIClipboardRichFormatsAndLimits(t *testing.T) {
	requireGUI(t)
	pb := usePrivatePasteboard(t)

	tmpDir := t.TempDir()
	fileA := tmpDir + "/alpha.txt"
	fileB := tmpDir + "/beta 中文.md"
	wantURLs := []string{"https://example.com/one", "https://example.com/two?x=1"}
	wantFiles := []string{fileA, fileB}
	wantHTML := `<p>Hello <strong>macOS</strong></p>`
	customMIME := "application/x-ambi-rich"
	customUTI := "com.ambi.test.node"
	customMIMEVal := []byte("mime-bytes")
	customUTIVal := []byte(`{"id":42}`)

	var err error
	var formats platform.ClipboardFormat
	onMain(t, func() {
		err = gui.WriteClipboardData(platform.ClipboardData{
			Text:  "plain",
			HTML:  wantHTML,
			Files: wantFiles,
			URLs:  wantURLs,
			Custom: map[string][]byte{
				customMIME: customMIMEVal,
				customUTI:  customUTIVal,
			},
			Sensitive: true,
		})
		formats = gui.ClipboardFormats()
	})
	if err != nil {
		t.Fatalf("WriteClipboardData rich: %v", err)
	}
	wantMask := platform.ClipboardText | platform.ClipboardHTML |
		platform.ClipboardFiles | platform.ClipboardURLs | platform.ClipboardCustom
	if formats != wantMask {
		var types []string
		onMain(t, func() { types = pasteboardTypes(pb) })
		t.Errorf("ClipboardFormats = %b, want %b (types=%v)", formats, wantMask, types)
	}

	allMask := wantMask | platform.ClipboardImage
	d := readClipboardData(t, allMask)
	if d.Text != "plain" || d.HTML != wantHTML ||
		!reflect.DeepEqual(d.Files, wantFiles) ||
		!reflect.DeepEqual(d.URLs, wantURLs) ||
		!bytes.Equal(d.Custom[customMIME], customMIMEVal) ||
		!bytes.Equal(d.Custom[customUTI], customUTIVal) ||
		len(d.Custom) != 2 || d.ImageBytes != nil {
		t.Errorf("rich round-trip = %+v", d)
	}

	// Exact 16 MiB cap succeeds; +1 and invalid keys fail without wiping previous pasteboard.
	onMain(t, func() {
		if err := gui.WriteClipboardData(platform.ClipboardData{
			Custom: map[string][]byte{"bad key": {1}},
		}); err == nil {
			t.Errorf("expected invalid key error")
		}
		if err := gui.WriteClipboardData(platform.ClipboardData{
			HTML: strings.Repeat("x", platform.MaxDataPackageBytes+1),
		}); !errors.Is(err, platform.ErrDataTooLarge) {
			t.Errorf("oversized HTML write = %v, want ErrDataTooLarge", err)
		}
		if s, ok := gui.ReadClipboard(); !ok || s != "plain" {
			t.Errorf("clipboard overwritten after rejected write: %q, %v", s, ok)
		}
		if err := gui.WriteClipboardData(platform.ClipboardData{
			Custom: map[string][]byte{customUTI: make([]byte, platform.MaxDataPackageBytes)},
		}); err != nil {
			t.Errorf("exact 16 MiB Custom write failed: %v", err)
		}
	})
	dExact := readClipboardData(t, platform.ClipboardCustom)
	if len(dExact.Custom[customUTI]) != platform.MaxDataPackageBytes {
		t.Errorf("exact 16 MiB read len = %d, want %d", len(dExact.Custom[customUTI]), platform.MaxDataPackageBytes)
	}

	// External pasteboard holding oversized Custom must abort with ErrDataTooLarge.
	onMain(t, func() {
		send(pb, "clearContents")
		oversized := make([]byte, platform.MaxDataPackageBytes+1)
		send(pb, "setData:forType:", nsData(oversized), nsString(customUTI))
	})
	if _, err := readClipboardDataErr(t, platform.ClipboardCustom); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Errorf("oversized foreign read = %v, want ErrDataTooLarge", err)
	}

	// Cumulative Custom across two keys exceeding 16 MiB must abort with ErrDataTooLarge.
	onMain(t, func() {
		send(pb, "clearContents")
		partA := make([]byte, 10<<20)
		partB := make([]byte, (6<<20)+1)
		types := send(class("NSMutableArray"), "array")
		send(types, "addObject:", nsString(customUTI))
		send(types, "addObject:", nsString(customMIME))
		send(pb, "declareTypes:owner:", types, objc.ID(0))
		send(pb, "setData:forType:", nsData(partA), nsString(customUTI))
		send(pb, "setData:forType:", nsData(partB), nsString(customMIME))
	})
	if _, err := readClipboardDataErr(t, platform.ClipboardCustom); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Errorf("cumulative oversized foreign read = %v, want ErrDataTooLarge", err)
	}

	// Multi-file + failed delayed image withdraws PNG while preserving files and HTML.
	badImg := newFakeImage()
	onMain(t, func() {
		if err := gui.WriteClipboardData(platform.ClipboardData{
			HTML:  wantHTML,
			Files: wantFiles,
			Image: badImg,
		}); err != nil {
			mainFatalf("WriteClipboardData multi+pending: %v", err)
		}
	})
	badImg.finish(nil)
	waitFor(t, "multi-item image withdrawal", 5*time.Second, func() bool {
		var done bool
		onMain(t, func() { done = gui.clip.image == nil })
		return done
	})
	dAfter := readClipboardData(t, platform.ClipboardHTML|platform.ClipboardFiles|platform.ClipboardImage)
	if dAfter.HTML != wantHTML || !reflect.DeepEqual(dAfter.Files, wantFiles) || dAfter.ImageBytes != nil {
		t.Errorf("after multi-item withdrawal = %+v", dAfter)
	}

	// Empty custom payloads must be rejected on write.
	onMain(t, func() {
		if err := gui.WriteClipboardData(platform.ClipboardData{
			Custom: map[string][]byte{customMIME: {}},
		}); err == nil {
			t.Errorf("expected empty custom payload write error")
		}
	})

	// Uppercase custom key round-trip, and malformed bplist00 / file: URL filtering.
	onMain(t, func() {
		if err := gui.WriteClipboardData(platform.ClipboardData{
			Custom: map[string][]byte{"MY_APP_NODE": []byte("node-1")},
		}); err != nil {
			mainFatalf("WriteClipboardData(MY_APP_NODE): %v", err)
		}
	})
	if dUpper := readClipboardData(t, platform.ClipboardCustom); !bytes.Equal(dUpper.Custom["MY_APP_NODE"], []byte("node-1")) {
		t.Errorf("uppercase custom read = %+v", dUpper.Custom)
	}

	onMain(t, func() {
		send(pb, "clearContents")
		types := send(class("NSArray"), "arrayWithObject:", nsPasteboardTypeURL)
		send(pb, "declareTypes:owner:", types, objc.ID(0))
		send(pb, "setData:forType:", nsData([]byte("bplist00\x00\x01fakeplist")), nsPasteboardTypeURL)
	})
	if dPlist := readClipboardData(t, platform.ClipboardURLs); len(dPlist.URLs) != 0 {
		t.Errorf("bplist00 binary URL was not filtered: %+v", dPlist.URLs)
	}
	onMain(t, func() {
		send(pb, "clearContents")
		types := send(class("NSArray"), "arrayWithObject:", nsPasteboardTypeURL)
		send(pb, "declareTypes:owner:", types, objc.ID(0))
		send(pb, "setData:forType:", nsData([]byte("bplist00fakeplist")), nsPasteboardTypeURL)
	})
	if dPlist := readClipboardData(t, platform.ClipboardURLs); len(dPlist.URLs) != 0 {
		t.Errorf("bplist00 string URL was not filtered: %+v", dPlist.URLs)
	}

	// External 0-byte custom representation accompanying Text must be skipped cleanly without aborting Text.
	onMain(t, func() {
		send(pb, "clearContents")
		types := send(class("NSMutableArray"), "array")
		send(types, "addObject:", nsPasteboardTypeString)
		send(types, "addObject:", nsString(customMIME))
		send(pb, "declareTypes:owner:", types, objc.ID(0))
		send(pb, "setString:forType:", nsString("darwin keeps text"), nsPasteboardTypeString)
		send(pb, "setData:forType:", nsData(nil), nsString(customMIME))
	})
	if dZero, err := readClipboardDataErr(t, platform.ClipboardText|platform.ClipboardCustom); err != nil || dZero.Text != "darwin keeps text" || len(dZero.Custom) != 0 {
		t.Errorf("external 0-byte custom + Text = (%+v, %v)", dZero, err)
	}
}
