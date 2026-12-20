package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func testImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{uint8(x * 40), uint8(y * 40), 200, 255})
		}
	}
	return img
}

func sameImage(t *testing.T, got, want image.Image) {
	t.Helper()
	if got == nil || got.Bounds() != want.Bounds() {
		t.Fatalf("image %v, want bounds %v", got, want.Bounds())
	}
	b := want.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if g, w := color.NRGBAModel.Convert(got.At(x, y)), color.NRGBAModel.Convert(want.At(x, y)); g != w {
				t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, g, w)
			}
		}
	}
}

// gatedImage blocks its encoder until open is closed.
type gatedImage struct {
	image.Image
	open chan struct{}
}

func (g gatedImage) At(x, y int) color.Color { <-g.open; return g.Image.At(x, y) }

type brokenPackageImage struct {
	image.Image
	badBounds bool
}

func (img brokenPackageImage) Bounds() image.Rectangle {
	if img.badBounds {
		panic("broken Bounds")
	}
	return img.Image.Bounds()
}

func (brokenPackageImage) At(int, int) color.Color { panic("broken At") }

func TestDataPackageRejectsInvalidImageBeforeWriteAndShare(t *testing.T) {
	h := headless(t, emptyView())
	if err := h.SetClipboardData(TextPackage("previous")); err != nil {
		t.Fatal(err)
	}
	for _, img := range []image.Image{(*image.RGBA)(nil), brokenPackageImage{badBounds: true}} {
		pkg := ImagePackage(img)
		if err := h.SetClipboardData(pkg); err == nil {
			t.Errorf("SetClipboardData accepted %T", img)
		}
		var replies []error
		h.Run(func(a *App) {
			if err := a.WriteClipboard(pkg); err == nil {
				t.Errorf("WriteClipboard accepted %T", img)
			}
			h.Window().Share(nil, pkg, Rect{}, func(err error) { replies = append(replies, err) })
		})
		if len(replies) != 1 || replies[0] == nil || len(h.OpenedTargets()) != 0 {
			t.Errorf("Share %T: replies %v", img, replies)
		}
	}
	if got, err := h.ClipboardData(); err != nil || got.Text != "previous" || h.app.clipWork.Load() != 0 {
		t.Fatalf("invalid image changed clipboard: %+v, %v", got, err)
	}
	noErrors(t, h)
}

func TestClipboardImageEncoderPanic(t *testing.T) {
	h := headless(t, emptyView())
	pkg := ImagePackage(brokenPackageImage{Image: testImage(2, 2)})
	if err := h.SetClipboardData(pkg); err == nil || !strings.Contains(err.Error(), "broken At") {
		t.Fatalf("external clipboard encoder error = %v", err)
	}
	h.Run(func(a *App) {
		if err := a.WriteClipboard(pkg); err != nil {
			t.Error(err)
		}
	})
	img := ownImage(h)
	select {
	case <-img.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("encoder did not signal completion")
	}
	h.Settle()
	if img.PNG() != nil || h.app.clipWork.Load() != 0 {
		t.Fatalf("failed encoder published data or retained work: %d", h.app.clipWork.Load())
	}
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "broken At") {
		t.Fatalf("encoder errors = %v", errs)
	}
}

// readData reads the clipboard as a paste handler would and waits for
// the result. Own reads finish within Run. Foreign images finish on the UI
// goroutine after decoding, so the result is passed over a channel.
func readData(t *testing.T, h *Headless, want DataFormat) (DataPackage, error) {
	t.Helper()
	type result struct {
		pkg DataPackage
		err error
	}
	results := make(chan result, 1)
	h.Run(func(a *App) {
		a.ReadClipboard(context.Background(), want, func(pkg DataPackage, err error) { results <- result{pkg, err} })
	})
	select {
	case r := <-results:
		return r.pkg, r.err
	default:
	}
	h.Settle() // decoding
	select {
	case r := <-results:
		return r.pkg, r.err
	default:
		t.Fatal("ReadClipboard: done not called after Settle")
		return DataPackage{}, nil
	}
}

func ownImage(h *Headless) *clipboardImage {
	var c *clipboardImage
	h.do(func() { c, _ = h.app.memClipboard().image.(*clipboardImage) })
	return c
}

func TestClipboardWriteImage(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div() }))
	gate := gatedImage{testImage(4, 3), make(chan struct{})}
	var err error
	var formats DataFormat
	var owns bool
	var busy int32
	h.Run(func(a *App) {
		err = a.WriteClipboard(DataPackage{Text: "alt", Image: gate, Sensitive: true})
		// The clipboard holds the new content before encoding ends.
		formats, owns, busy = a.ClipboardFormats(), a.OwnsClipboard(), h.w.busyTasks()
	})
	if err != nil || formats != DataFormatText|DataFormatImage || !owns || busy != 1 {
		t.Fatalf("after write: err %v formats %v owns %v busy %d", err, formats, owns, busy)
	}
	// Own reads return what was written, without waiting or decoding.
	got, err := readData(t, h, DataFormatImage)
	if err != nil || got.Image != image.Image(gate) || got.Text != "" || got.Sensitive {
		t.Fatalf("own read: %+v, %v", got, err)
	}
	// Another program pasting waits for the PNG.
	close(gate.open)
	ext, err := h.ClipboardData()
	if err != nil || ext.Text != "alt" || !ext.Sensitive {
		t.Fatalf("external paste: %+v, %v", ext, err)
	}
	sameImage(t, ext.Image, gate.Image)
	h.Settle()
	h.do(func() { busy = h.w.busyTasks() })
	if busy != 0 {
		t.Fatalf("busy after encoding: %d", busy)
	}
	noErrors(t, h)
}

func TestClipboardReadForeign(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div() }))
	src := testImage(5, 2)
	if err := h.SetClipboardData(DataPackage{Text: "t", Image: src, Sensitive: true}); err != nil {
		t.Fatal(err)
	}
	var formats DataFormat
	var owns bool
	h.Run(func(a *App) { formats, owns = a.ClipboardFormats(), a.OwnsClipboard() })
	if formats != DataFormatText|DataFormatImage || owns {
		t.Fatalf("formats %v owns %v", formats, owns)
	}
	got, err := readData(t, h, DataFormatText|DataFormatImage)
	if err != nil || got.Text != "t" || got.Sensitive {
		t.Fatalf("read: %+v, %v", got, err)
	}
	sameImage(t, got.Image, src)
	if got, err := readData(t, h, DataFormatText); err != nil || got.Image != nil || got.Text != "t" {
		t.Fatalf("text-only read: %+v, %v", got, err)
	}
	// Updates that done posts (Handle.Update) run while the window is
	// still busy, so an Agent waiting for idle sees them.
	var busyInDone, busyAfter int32
	h.Run(func(a *App) {
		a.ReadClipboard(context.Background(), DataFormatText, func(DataPackage, error) { busyInDone = h.w.busyTasks() })
	})
	h.Settle()
	h.do(func() { busyAfter = h.w.busyTasks() })
	if busyInDone != 1 || busyAfter != 0 {
		t.Fatalf("busy tasks in done %d, after %d", busyInDone, busyAfter)
	}
}

func TestClipboardCancelBeforeQueuedDelivery(t *testing.T) {
	h := headless(t, emptyView())
	for _, owned := range []bool{false, true} {
		if err := h.SetClipboardData(TextPackage("foreign")); err != nil {
			t.Fatal(err)
		}
		calls := 0
		h.Run(func(a *App) {
			if owned {
				if err := a.WriteClipboard(TextPackage("local")); err != nil {
					t.Error(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			a.ReadClipboard(ctx, DataFormatText, func(pkg DataPackage, err error) {
				calls++
				if !errors.Is(err, ErrCanceled) || !pkg.IsEmpty() || a.clipWork.Load() != 1 {
					t.Errorf("owned=%t: got %+v, %v, work=%d", owned, pkg, err, a.clipWork.Load())
				}
			})
			cancel()
		})
		h.Settle()
		if calls != 1 || h.app.clipWork.Load() != 0 {
			t.Fatalf("owned=%t: calls=%d work=%d", owned, calls, h.app.clipWork.Load())
		}
	}
}

func TestClipboardDecoderPanic(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div() }))
	if err := h.SetClipboardData(DataPackage{Text: "copied", Image: testImage(3, 2)}); err != nil {
		t.Fatal(err)
	}
	original := clipboardPNGDecode
	clipboardPNGDecode = func(io.Reader) (image.Image, error) { panic("injected decoder failure") }
	t.Cleanup(func() { clipboardPNGDecode = original })

	check := func(img image.Image, err error) {
		t.Helper()
		if img != nil || err == nil || !strings.Contains(err.Error(), "injected decoder failure") {
			t.Fatalf("got image %v and error %v from panicking decoder", img, err)
		}
	}
	check(decodeClipboardImage(pngHeader(3, 2), "image/png"))
	c, err := readData(t, h, DataFormatText|DataFormatImage)
	check(c.Image, err)
	if c.Text != "copied" {
		t.Errorf("asynchronous read lost text: %q", c.Text)
	}
	c, err = h.ClipboardData()
	check(c.Image, err)
	if c.Text != "copied" {
		t.Errorf("synchronous read lost text: %q", c.Text)
	}
}

func TestClipboardReplaceCancelsEncoding(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div() }))
	for _, replace := range []func(a *App){
		func(a *App) { _ = a.WriteClipboard(TextPackage("next")) },
		func(a *App) { _ = a.WriteClipboard(ImagePackage(testImage(1, 1))) },
		func(a *App) { _ = a.ClearClipboard() },
	} {
		gate := gatedImage{testImage(2, 2), make(chan struct{})}
		h.Run(func(a *App) { _ = a.WriteClipboard(ImagePackage(gate)) })
		old := ownImage(h)
		h.Run(replace)
		close(gate.open)
		if old.PNG() != nil {
			t.Fatal("replaced image still encoded")
		}
		h.Settle()
		if busy := h.app.clipWork.Load(); busy != 0 {
			t.Fatalf("work after replacement: %d", busy)
		}
		noErrors(t, h)
	}
	var formats DataFormat
	var owns bool
	h.Run(func(a *App) { formats, owns = a.ClipboardFormats(), a.OwnsClipboard() })
	if formats != 0 || owns {
		t.Fatalf("after clear: formats %v owns %v", formats, owns)
	}
	// Clearing empties the clipboard whoever wrote it.
	_ = h.SetClipboardData(TextPackage("theirs"))
	h.Run(func(a *App) { _ = a.ClearClipboard() })
	if c, _ := h.ClipboardData(); c.Text != "" {
		t.Fatalf("clear left %q", c.Text)
	}
}

func TestClipboardContentEdges(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div() }))
	var err error
	h.Run(func(a *App) {
		err = a.WriteClipboard(DataPackage{Image: image.NewRGBA(image.Rect(0, 0, 0, 5))})
	})
	if !errors.Is(err, errEmptyClipboardImage) {
		t.Fatalf("empty image: %v", err)
	}
	h.Run(func(a *App) {
		_ = a.WriteClipboard(TextPackage("x"))
		err = a.WriteClipboard(DataPackage{})
	})
	if c, _ := h.ClipboardData(); err != nil || c.Text != "" {
		t.Fatalf("empty content did not clear: %v %+v", err, c)
	}
	if _, err := decodeClipboardImage(pngHeader(1<<15, 1<<15), "image/png"); !errors.Is(err, errClipboardImageSize) {
		t.Fatalf("huge image: %v", err)
	}
}

func TestClipboardImageLimits(t *testing.T) {
	original := clipboardPNGDecode
	t.Cleanup(func() { clipboardPNGDecode = original })
	reachedDecode := errors.New("reached full decode")
	clipboardPNGDecode = func(io.Reader) (image.Image, error) { return nil, reachedDecode }

	raw := make([]byte, platform.MaxClipboardImageBytes+1)
	copy(raw, pngHeader(1, 1))
	for _, tc := range []struct {
		data []byte
		want error
	}{
		{raw[:len(raw)-1], reachedDecode},
		{raw, platform.ErrDataTooLarge},
		{pngHeader(8192, 1), reachedDecode},
		{pngHeader(8193, 1), platform.ErrDataTooLarge},
		{pngHeader(1, 8192), reachedDecode},
		{pngHeader(1, 8193), platform.ErrDataTooLarge},
		{pngHeader(8000, 4000), reachedDecode},
		{pngHeader(8001, 4000), platform.ErrDataTooLarge},
	} {
		if _, err := decodeClipboardImage(tc.data, "image/png"); !errors.Is(err, tc.want) {
			t.Errorf("%d bytes, %dx%d: %v, want %v", len(tc.data), binary.BigEndian.Uint32(tc.data[16:]), binary.BigEndian.Uint32(tc.data[20:]), err, tc.want)
		}
	}
	clipboardPNGDecode = func(io.Reader) (image.Image, error) { return testImage(2, 1), nil }
	if img, err := decodeClipboardImage(pngHeader(1, 1), "image/png"); err == nil || img != nil {
		t.Error("accepted image dimensions different from the header")
	}
}

// pngHeader returns a PNG signature and IHDR claiming the given size.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 6, 0, 0, 0)
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(binary.BigEndian.AppendUint32(nil, uint32(len(ihdr))))
	b.Write(chunk)
	b.Write(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(chunk)))
	return b.Bytes()
}

func TestClipboardOnPaste(t *testing.T) {
	for _, kind := range []string{"field", "area", "editor"} {
		t.Run(kind, func(t *testing.T) {
			value := ""
			var pasted image.Image
			var seen DataFormat
			onPaste := func(cx *Cx, formats DataFormat) bool {
				seen = formats
				if formats&DataFormatImage == 0 {
					return false
				}
				cx.App().ReadClipboard(cx.WindowContext(), DataFormatImage, func(c DataPackage, err error) { pasted = c.Image })
				return true
			}
			v := newView(func(cx *Cx) Element {
				switch kind {
				case "field":
					return TextField("in", value).OnChange(func(_ *Cx, s string) { value = s }).OnPaste(onPaste)
				case "area":
					return TextArea("in", value).OnChange(func(_ *Cx, s string) { value = s }).OnPaste(onPaste)
				}
				return Editor("in", value).OnChange(func(_ *Cx, s string) { value = s }).OnPaste(onPaste)
			})
			h := headless(t, v)
			h.Click("in")
			src := testImage(2, 2)
			_ = h.SetClipboardData(DataPackage{Text: "caption", Image: src})
			h.Press("mod-v")
			h.Settle()
			if value != "" || seen != DataFormatText|DataFormatImage {
				t.Fatalf("handled paste inserted %q, formats %v", value, seen)
			}
			sameImage(t, pasted, src)
			_ = h.SetClipboardData(TextPackage("words"))
			h.Press("mod-v")
			if value != "words" || seen != DataFormatText {
				t.Fatalf("unhandled paste: %q, formats %v", value, seen)
			}
			noErrors(t, h)
		})
	}
}

// textOnlyPlatform exchanges only text.
type textOnlyPlatform struct {
	platform.Platform
	mu     sync.Mutex
	posted []func()
	text   string
}

func (p *textOnlyPlatform) Post(fn func()) {
	p.mu.Lock()
	p.posted = append(p.posted, fn)
	p.mu.Unlock()
}
func (p *textOnlyPlatform) ReadClipboard() (string, bool) { return p.text, true }
func (p *textOnlyPlatform) WriteClipboard(s string)       { p.text = s }

func TestClipboardTextOnlyPlatform(t *testing.T) {
	p := &textOnlyPlatform{}
	a := &App{plat: p}
	if err := a.WriteClipboard(ImagePackage(testImage(1, 1))); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("image write: %v", err)
	}
	if err := a.WriteClipboard(DataPackage{Text: "pw", Sensitive: true}); err != nil || p.text != "pw" {
		t.Fatalf("text write: %v, %q", err, p.text)
	}
	if f, owns := a.ClipboardFormats(), a.OwnsClipboard(); f != DataFormatText || owns {
		t.Fatalf("formats %v owns %v", f, owns)
	}
	var got DataPackage
	var err error
	a.ReadClipboard(context.Background(), DataFormatText|DataFormatImage, func(c DataPackage, e error) { got, err = c, e })
	for len(p.posted) > 0 {
		fn := p.posted[0]
		p.posted = p.posted[1:]
		fn()
	}
	if got.Text != "pw" || !errors.Is(err, ErrUnsupported) || a.clipWork.Load() != 0 {
		t.Fatalf("read: %+v, %v, work %d", got, err, a.clipWork.Load())
	}
	_ = a.ClearClipboard()
	if p.text != "" {
		t.Fatalf("clear left %q", p.text)
	}
}

type rejectingClipboardPlatform struct {
	textOnlyPlatform
	platform.Clipboard
	reject error
}

func (p *rejectingClipboardPlatform) WriteClipboardText(text string) error {
	if p.reject != nil {
		return p.reject
	}
	return p.Clipboard.WriteClipboardText(text)
}

func (p *rejectingClipboardPlatform) WriteClipboardData(data platform.ClipboardData) error {
	if p.reject != nil {
		return p.reject
	}
	return p.Clipboard.WriteClipboardData(data)
}

func (p *rejectingClipboardPlatform) ClearClipboard() error {
	if p.reject != nil {
		return p.reject
	}
	return p.Clipboard.ClearClipboard()
}

func TestCutRejectedClipboardPreservesSelection(t *testing.T) {
	for _, route := range []string{"keyboard", "context menu", "edit menu"} {
		t.Run(route, func(t *testing.T) {
			changes := 0
			h := headless(t, newView(func(*Cx) Element {
				return TextField("in", "keep me").OnChange(func(*Cx, string) { changes++ })
			}))
			h.Click("in")
			h.Press("mod-a")
			rejected := errors.New("clipboard busy")
			h.Run(func(a *App) {
				n := h.w.focusedTextNode()
				ed := h.w.fieldEdit(n)
				a.plat = &rejectingClipboardPlatform{Clipboard: a.memClipboard(), reject: rejected}
				defer func() { a.plat = nil }()
				switch route {
				case "keyboard":
					if !h.w.editKey(n, KeyEvent{Key: "x", Mods: modKey()}, platform.EditCommandNone) {
						t.Error("cut was not consumed")
					}
				case "context menu":
					h.w.fieldMenuCommand("in", "x")
				case "edit menu":
					h.w.runEditMenuRole(MenuItemRoleCut)
				}
				if ed.text != "keep me" || ed.selected() != ed.text || len(ed.undo) != 0 || changes != 0 {
					t.Errorf("text=%q selection=%q undo=%d changes=%d", ed.text, ed.selected(), len(ed.undo), changes)
				}
			})
			if errs := h.Errors(); len(errs) != 1 || !errors.Is(errs[0], rejected) {
				t.Fatalf("cut errors = %v", errs)
			}
		})
	}
}

func TestClipboardRejectedOperationPreservesOwnedContent(t *testing.T) {
	p := &rejectingClipboardPlatform{}
	m := &memClipboard{post: p.Post}
	p.Clipboard = m
	a := &App{plat: p}
	a.writeClipboardText("previous")
	rejected := errors.New("test clipboard is busy")
	p.reject = rejected

	tests := []struct {
		name string
		run  func(*testing.T)
	}{
		{"write text", func(*testing.T) { a.writeClipboardText("rejected") }},
		{"write empty text", func(*testing.T) { a.writeClipboardText("") }},
		{"clear", func(*testing.T) { _ = a.ClearClipboard() }},
		{"write content", func(t *testing.T) {
			if err := a.WriteClipboard(TextPackage("rejected")); !errors.Is(err, rejected) {
				t.Fatalf("write content: %v", err)
			}
		}},
		{"write empty content", func(t *testing.T) {
			if err := a.WriteClipboard(DataPackage{}); !errors.Is(err, rejected) {
				t.Fatalf("write empty content: %v", err)
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.run(t)
			if !a.OwnsClipboard() || m.text != "previous" {
				t.Fatalf("platform ownership = %v, text = %q", a.OwnsClipboard(), m.text)
			}
			called := false
			a.ReadClipboard(context.Background(), DataFormatText, func(got DataPackage, err error) {
				called = true
				if err != nil || got.Text != "previous" {
					t.Errorf("read after rejection: %q (%v)", got.Text, err)
				}
			})
			for len(p.posted) != 0 {
				fn := p.posted[0]
				p.posted = p.posted[1:]
				fn()
			}
			if !called {
				t.Fatal("read callback not delivered")
			}
		})
	}

	p.reject = nil
	a.writeClipboardText("")
	if m.text != "" || a.ClipboardFormats() != DataFormatText || !a.OwnsClipboard() {
		t.Fatal("writing empty text must leave an owned text representation")
	}
	if err := a.WriteClipboard(DataPackage{}); err != nil {
		t.Fatal(err)
	}
	if a.ClipboardFormats() != 0 || a.OwnsClipboard() {
		t.Fatal("writing empty content must clear the selection")
	}
}

type spyClipboardPlatform struct {
	textOnlyPlatform
	platform.Clipboard
	writeDataCalls int
	clearCalls     int
	readDataCalls  int
	writeErr       error
}

func (p *spyClipboardPlatform) WriteClipboardData(d platform.ClipboardData) error {
	p.writeDataCalls++
	if p.writeErr != nil {
		return p.writeErr
	}
	return p.Clipboard.WriteClipboardData(d)
}

func (p *spyClipboardPlatform) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	p.readDataCalls++
	p.Clipboard.ReadClipboardData(want, done)
}

func (p *spyClipboardPlatform) ClearClipboard() error {
	p.clearCalls++
	return p.Clipboard.ClearClipboard()
}

func TestClipboardReadTextLimits(t *testing.T) {
	h := headless(t, emptyView())
	raw := strings.Repeat("x", platform.MaxDataPackageBytes+1)
	for _, text := range []string{raw[:len(raw)-1], raw} {
		over := len(text) > platform.MaxDataPackageBytes
		check := func(got DataPackage, err error) {
			t.Helper()
			if over {
				if !errors.Is(err, platform.ErrDataTooLarge) || !got.IsEmpty() {
					t.Errorf("oversized read: %d bytes, %v", len(got.Text), err)
				}
			} else if err != nil || got.Text != text {
				t.Errorf("read at cap: %d bytes, %v", len(got.Text), err)
			}
		}
		h.do(func() { h.app.memClipboard().text = text })
		check(readData(t, h, DataFormatText))

		p := &spyClipboardPlatform{}
		p.text = text
		p.Clipboard = &memClipboard{post: p.Post, text: text}
		for _, plat := range []platform.Platform{p, &p.textOnlyPlatform} {
			a := &App{plat: plat}
			if got, ok := a.readClipboard(); ok == over || (over && got != "") || (!over && got != text) {
				t.Errorf("sync read of %d bytes: %d bytes, ok=%v", len(text), len(got), ok)
			}
			called := false
			a.ReadClipboard(nil, DataFormatText, func(got DataPackage, err error) {
				called = true
				check(got, err)
			})
			for len(p.posted) > 0 {
				fn := p.posted[0]
				p.posted = p.posted[1:]
				fn()
			}
			if !called {
				t.Error("read callback was not delivered")
			}
		}
	}
}

func TestClipboardRichFormatsAndValidationOnPlatformClipboard(t *testing.T) {
	p := &spyClipboardPlatform{}
	m := &memClipboard{post: p.Post}
	p.Clipboard = m
	a := &App{plat: p}

	drain := func() {
		for len(p.posted) > 0 {
			fn := p.posted[0]
			p.posted = p.posted[1:]
			fn()
		}
	}

	if err := a.WriteClipboard(TextPackage("kept")); err != nil {
		t.Fatalf("WriteClipboard text: %v", err)
	}
	if p.writeDataCalls != 1 {
		t.Fatalf("writeDataCalls = %d, want 1", p.writeDataCalls)
	}

	// Invalid custom key or oversized payload is rejected before calling platform.
	if err := a.WriteClipboard(DataPackage{Custom: map[string][]byte{"bad key": []byte("v")}}); err == nil {
		t.Fatal("WriteClipboard accepted custom key with space")
	}
	if err := a.WriteClipboard(HTMLPackage(strings.Repeat("x", platform.MaxDataPackageBytes+1), "")); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("WriteClipboard oversized HTML = %v, want ErrDataTooLarge", err)
	}
	if err := a.WriteClipboard(FilesPackage(&fakeFileHandle{})); !errors.Is(err, errClipboardFilePath) {
		t.Fatalf("WriteClipboard pathless FileHandle = %v, want errClipboardFilePath", err)
	}
	if p.writeDataCalls != 1 || p.clearCalls != 0 {
		t.Fatalf("invalid writes touched platform clipboard: write=%d clear=%d", p.writeDataCalls, p.clearCalls)
	}

	// Platform write failure preserves existing owned clipLast and platform state.
	p.writeErr = ErrUnsupported
	if err := a.WriteClipboard(HTMLPackage("<b>hi</b>", "hi")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("WriteClipboard platform error = %v, want ErrUnsupported", err)
	}
	p.writeErr = nil
	if !a.OwnsClipboard() || m.text != "kept" || a.clipLast.HTML != "" {
		t.Fatalf("clipboard state corrupted on platform write error: owns=%v text=%q clipLast=%+v", a.OwnsClipboard(), m.text, a.clipLast)
	}

	// Rich DataPackage passes through to platform.Clipboard and round-trips.
	rich := DataPackage{
		Text:   "hi",
		HTML:   "<b>hi</b>",
		URLs:   []string{"https://example.com"},
		Files:  []FileHandle{LocalFile("/tmp/demo.txt")},
		Custom: map[string][]byte{"application/x-demo": []byte("v")},
	}
	if err := a.WriteClipboard(rich); err != nil {
		t.Fatalf("WriteClipboard rich: %v", err)
	}
	if a.ClipboardFormats() != DataFormatText|DataFormatHTML|DataFormatURLs|DataFormatFiles|DataFormatCustom {
		t.Fatalf("ClipboardFormats = %v", a.ClipboardFormats())
	}
	var ownGot DataPackage
	a.ReadClipboard(context.Background(), DataFormatHTML|DataFormatURLs|DataFormatFiles|DataFormatCustom, func(c DataPackage, err error) {
		if err != nil {
			t.Errorf("own ReadClipboard err = %v", err)
		}
		ownGot = c
	})
	drain()
	if ownGot.HTML != "<b>hi</b>" || len(ownGot.URLs) != 1 || len(ownGot.Files) != 1 || string(ownGot.Custom["application/x-demo"]) != "v" || p.readDataCalls != 0 {
		t.Fatalf("owned rich read = %+v (readDataCalls=%d)", ownGot, p.readDataCalls)
	}

	// Foreign rich read fetches requested formats via ReadClipboardData.
	m.owned = false
	var foreignGot DataPackage
	var foreignErr error
	a.ReadClipboard(context.Background(), DataFormatHTML|DataFormatCustom, func(c DataPackage, err error) {
		foreignGot, foreignErr = c, err
	})
	drain()
	if foreignErr != nil || foreignGot.HTML != "<b>hi</b>" || string(foreignGot.Custom["application/x-demo"]) != "v" || p.readDataCalls != 1 {
		t.Fatalf("foreign rich read = (%+v, %v, readDataCalls=%d)", foreignGot, foreignErr, p.readDataCalls)
	}

	// Text-only platform (without platform.Clipboard) continues rejecting rich formats.
	tp := &textOnlyPlatform{}
	ta := &App{plat: tp}
	for i, pkg := range []DataPackage{
		HTMLPackage("<b>hi</b>", ""),
		URLsPackage("https://example.com"),
		FilesPackage(LocalFile("/tmp/demo.txt")),
		{Custom: map[string][]byte{"application/x-demo": []byte("v")}},
	} {
		if err := ta.WriteClipboard(pkg); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("text-only case %d: WriteClipboard = %v, want ErrUnsupported", i, err)
		}
	}
}

type fakeFileHandle struct{}

func (*fakeFileHandle) Name() string                       { return "virtual.txt" }
func (*fakeFileHandle) MIMEType() string                   { return "text/plain" }
func (*fakeFileHandle) Size() int64                        { return -1 }
func (*fakeFileHandle) Path() string                       { return "" }
func (*fakeFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (*fakeFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (*fakeFileHandle) Close() error                       { return nil }
