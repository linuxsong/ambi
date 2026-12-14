//go:build windows

package win32

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/image/bmp"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	hwndMessage         = ^uintptr(2) // HWND_MESSAGE (-3)
	wmClipboardUpdate   = 0x031d
	wmStopListening     = wmApp + 100
	listenerClassName   = "AmbiClipboardListener"
	clipboardHistoryKey = `Software\Microsoft\Clipboard`
)

var (
	procAddClipboardFormatListener    = user32.NewProc("AddClipboardFormatListener")
	procRemoveClipboardFormatListener = user32.NewProc("RemoveClipboardFormatListener")
	procGetClipboardSequenceNumber    = user32.NewProc("GetClipboardSequenceNumber")

	clipboardUpdates atomic.Int32
	registerListener = sync.OnceValue(func() bool {
		proc := windows.NewCallback(func(hwnd, m, wParam, lParam uintptr) uintptr {
			switch m {
			case wmClipboardUpdate:
				clipboardUpdates.Add(1)
				return 0
			case wmStopListening:
				call(procRemoveClipboardFormatListener, hwnd)
				call(procDestroyWindow, hwnd)
				call(procPostQuitMessage, 0)
				return 0
			}
			return defWindowProc(hwnd, m, wParam, lParam)
		})
		wc := wndClassEx{wndProc: proc, instance: call(procGetModuleHandleW, 0), className: utf16Ptr(listenerClassName)}
		wc.size = uint32(unsafe.Sizeof(wc))
		return call(procRegisterClassExW, uintptr(unsafe.Pointer(&wc))) != 0
	})
)

// listenClipboard counts WM_CLIPBOARDUPDATE in clipboardUpdates, as
// clipboard history and other listeners see it, until stop is called.
func listenClipboard(t *testing.T) (stop func()) {
	t.Helper()
	if !registerListener() {
		t.Fatalf("RegisterClassExW failed")
	}
	ready := make(chan uintptr)
	done := otherThread(func() {
		hwnd := call(procCreateWindowExW, 0, uintptr(unsafe.Pointer(utf16Ptr(listenerClassName))), 0, 0, 0, 0, 0, 0,
			hwndMessage, 0, call(procGetModuleHandleW, 0), 0)
		if hwnd == 0 || call(procAddClipboardFormatListener, hwnd) == 0 {
			ready <- 0
			return
		}
		ready <- hwnd
		var m msg
		for int32(call(procGetMessageW, uintptr(unsafe.Pointer(&m)), 0, 0, 0)) > 0 {
			call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
		}
	})
	hwnd := <-ready
	if hwnd == 0 {
		t.Fatalf("no clipboard listener")
	}
	return func() {
		call(procPostMessageW, hwnd, wmStopListening, 0, 0)
		<-done
	}
}

// clipImage is a platform.PendingImage whose encoding ends when the test
// calls finish (or Cancel).
type clipImage struct {
	img      image.Image
	done     chan struct{}
	once     sync.Once
	png      []byte
	canceled atomic.Bool
}

func newClipImage(img image.Image) *clipImage {
	return &clipImage{img: img, done: make(chan struct{})}
}

func (f *clipImage) finish(png []byte) {
	f.once.Do(func() {
		f.png = png
		close(f.done)
	})
}

func (f *clipImage) Done() <-chan struct{} { return f.done }
func (f *clipImage) PNG() []byte           { <-f.done; return f.png }
func (f *clipImage) Image() image.Image    { return f.img }
func (f *clipImage) Cancel()               { f.canceled.Store(true); f.finish(nil) }

// clipTestImage returns a small image with a translucent pixel and its
// PNG encoding.
func clipTestImage(t *testing.T) (*image.NRGBA, []byte) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 1, color.NRGBA{R: 200, G: 10, B: 30, A: 128})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return img, buf.Bytes()
}

func utf16Bytes(s string) []byte {
	u, _ := windows.UTF16FromString(s)
	return unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), len(u)*2)
}

// otherThread runs fn on a new OS thread, as another program uses the
// clipboard, and returns a channel closed when fn returns. The thread
// ends with fn.
func otherThread(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		fn()
	}()
	return done
}

// openOther opens the clipboard for hwnd on another thread, waiting while
// the platform has it open.
func openOther(t *testing.T, hwnd uintptr) bool {
	for range 400 {
		if call(procOpenClipboard, hwnd) != 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Errorf("another thread could not open the clipboard")
	return false
}

// readOther returns format as another program reads it: a delayed format
// is waited for.
func readOther(t *testing.T, format uint32) []byte {
	var b []byte
	<-otherThread(func() {
		if openOther(t, 0) {
			b = clipboardBytes(format)
			call(procCloseClipboard)
		}
	})
	return b
}

type clipFormat struct {
	id   uint32
	data []byte
}

// writeOther puts formats on the clipboard as another program does, from
// a message-only window it then destroys, leaving no owner to answer
// messages.
func writeOther(t *testing.T, formats ...clipFormat) {
	<-otherThread(func() {
		hwnd := call(procCreateWindowExW, 0, uintptr(unsafe.Pointer(utf16Ptr("STATIC"))), 0, 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
		if hwnd == 0 {
			t.Errorf("CreateWindowEx failed")
			return
		}
		defer call(procDestroyWindow, hwnd)
		if !openOther(t, hwnd) {
			return
		}
		defer call(procCloseClipboard)
		call(procEmptyClipboard)
		for _, f := range formats {
			if !setClipboardBytes(f.id, f.data) {
				t.Errorf("SetClipboardData(%d) failed", f.id)
			}
		}
	})
}

// readData calls ReadClipboardData on the UI thread and returns what done
// received.
func readData(h *harness, want platform.ClipboardFormat) (platform.ClipboardData, error) {
	h.t.Helper()
	type result struct {
		d   platform.ClipboardData
		err error
	}
	got := make(chan result, 1)
	h.do(func() {
		h.p.ReadClipboardData(want, func(d platform.ClipboardData, err error) { got <- result{d, err} })
	})
	select {
	case r := <-got:
		return r.d, r.err
	case <-time.After(20 * time.Second):
		h.fatalf("ReadClipboardData did not call done")
		return platform.ClipboardData{}, nil
	}
}

// An image is declared at once and set when a program asks for it; a
// program asking while it is encoded waits for it.
func TestWin32ClipboardImage(t *testing.T) {
	img, encoded := clipTestImage(t)
	runHarness(t, func(h *harness) {
		p := h.p
		src := newClipImage(img)
		var formatPNG uint32
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "caption", Image: src}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
			if f := p.ClipboardFormats(); f != platform.ClipboardText|platform.ClipboardImage {
				t.Errorf("ClipboardFormats = %b while encoding", f)
			}
			if !p.OwnsClipboard() {
				t.Errorf("OwnsClipboard = false after writing")
			}
			formatPNG = p.clip.formatPNG
		})
		got := make(chan []byte, 1)
		go func() { got <- readOther(t, formatPNG) }()
		select {
		case b := <-got:
			h.fatalf("another program read %d bytes before encoding ended", len(b))
		case <-time.After(200 * time.Millisecond):
		}
		src.finish(encoded)
		if b := <-got; !bytes.HasPrefix(b, encoded) {
			t.Errorf("another program read %d bytes, want the PNG of %d", len(b), len(encoded))
		}

		// The bitmap nobody asked for stays declared after encoding.
		h.do(func() {
			if p.clip.image == nil {
				t.Errorf("CF_DIBV5 was set before a program asked for it")
			}
		})
		if b := readOther(t, cfDIBV5); !bytes.HasPrefix(b, dibV5(img)) {
			t.Errorf("CF_DIBV5 is not the image")
		}
		h.do(func() {
			if p.clip.image != nil {
				t.Errorf("the image is pending after both formats were read")
			}
			if call(procIsClipboardFormatAvailable, cfDIB) == 0 {
				t.Errorf("no CF_DIB synthesized from CF_DIBV5")
			}
			if !p.OwnsClipboard() {
				t.Errorf("OwnsClipboard = false after the image was set")
			}
		})
		d, err := readData(h, platform.ClipboardText|platform.ClipboardImage)
		if err != nil || d.Text != "caption" || d.ImageType != "image/png" || !bytes.HasPrefix(d.ImageBytes, encoded) {
			t.Errorf("ReadClipboardData = %q, %q, %d bytes, %v", d.Text, d.ImageType, len(d.ImageBytes), err)
		}
	})
}

// Listeners see each write once: an image is not set when its encoding
// ends, which would be another update and could add a second clipboard
// history entry (ADR-024 §5.5). Updates when a program asks for the image
// are logged.
func TestWin32ClipboardUpdates(t *testing.T) {
	img, encoded := clipTestImage(t)
	history := "unset"
	if k, err := registry.OpenKey(registry.CURRENT_USER, clipboardHistoryKey, registry.QUERY_VALUE); err == nil {
		if v, _, err := k.GetIntegerValue("EnableClipboardHistory"); err == nil {
			history = fmt.Sprint(v)
		}
		k.Close()
	}
	runHarness(t, func(h *harness) {
		p := h.p
		stop := listenClipboard(t)
		defer stop()
		settle := func() int32 {
			time.Sleep(300 * time.Millisecond)
			return clipboardUpdates.Swap(0)
		}
		settle()

		seq := func() uintptr { return call(procGetClipboardSequenceNumber) }
		before := seq()
		h.do(func() { p.WriteClipboard("text") })
		text, textSeq := settle(), seq()-before
		if text != 1 {
			t.Errorf("%d WM_CLIPBOARDUPDATE for a text write, want 1", text)
		}

		src := newClipImage(img)
		var formatPNG uint32
		before = seq()
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "caption", Image: src}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
			formatPNG = p.clip.formatPNG
		})
		declared, declaredSeq := settle(), seq()-before
		if declared != 1 {
			t.Errorf("%d WM_CLIPBOARDUPDATE for an image write, want 1", declared)
		}

		before = seq()
		src.finish(encoded)
		h.waitFor("encoding to end", func() bool {
			img := p.clip.image
			if img == nil {
				return true // clipboard history read both formats
			}
			select {
			case <-img.ready:
				return true
			default:
				return false
			}
		})
		encodedUpdates, encodedSeq := settle(), seq()-before
		if encodedUpdates != 0 {
			t.Errorf("%d WM_CLIPBOARDUPDATE when encoding ended, want 0", encodedUpdates)
		}

		before = seq()
		if b := readOther(t, formatPNG); !bytes.HasPrefix(b, encoded) {
			t.Errorf("another program read %d bytes, want the PNG of %d", len(b), len(encoded))
		}
		if b := readOther(t, cfDIBV5); !bytes.HasPrefix(b, dibV5(img)) {
			t.Errorf("CF_DIBV5 is not the image")
		}
		read, readSeq := settle(), seq()-before

		t.Logf("clipboard history %s; WM_CLIPBOARDUPDATE (sequence steps): text %d (%d), image declared %d (%d), "+
			"encoding ended %d (%d), image read %d (%d)",
			history, text, textSeq, declared, declaredSeq, encodedUpdates, encodedSeq, read, readSeq)
		keepTrace() // shows WM_RENDERFORMAT if clipboard history asked for the image at once
	})
}

// An image is canceled when this app or another program replaces it, and
// withdrawn when its encoding is canceled.
func TestWin32ClipboardImageReplaced(t *testing.T) {
	img, encoded := clipTestImage(t)
	runHarness(t, func(h *harness) {
		p := h.p
		first := newClipImage(img)
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Image: first}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
			p.WriteClipboard("next")
			if !first.canceled.Load() {
				t.Errorf("the replaced image was not canceled")
			}
			if f := p.ClipboardFormats(); f != platform.ClipboardText {
				t.Errorf("ClipboardFormats = %b after text replaced the image", f)
			}
		})

		withdrawn := newClipImage(img)
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "caption", Image: withdrawn}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
		})
		withdrawn.finish(nil)
		h.waitFor("the image to be withdrawn", func() bool { return p.clip.image == nil })
		h.do(func() {
			if f := p.ClipboardFormats(); f != platform.ClipboardText {
				t.Errorf("ClipboardFormats = %b after encoding failed", f)
			}
			if s, ok := p.ReadClipboard(); s != "caption" || !ok {
				t.Errorf("ReadClipboard = %q, %v after encoding failed", s, ok)
			}
			if !p.OwnsClipboard() {
				t.Errorf("OwnsClipboard = false after the image was withdrawn")
			}
		})

		withdrawnRich := newClipImage(img)
		richCustom := []byte{7, 8, 9}
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{
				Text:   "rich caption",
				HTML:   "<p>Hello <b>世界</b></p>",
				Image:  withdrawnRich,
				Custom: map[string][]byte{"application/x-ambi-withdrawn": richCustom},
			}); err != nil {
				t.Errorf("WriteClipboardData rich: %v", err)
			}
		})
		withdrawnRich.finish(nil)
		h.waitFor("the rich image to be withdrawn", func() bool { return p.clip.image == nil })
		var richFormats platform.ClipboardFormat
		var richOwned bool
		h.do(func() {
			richFormats = p.ClipboardFormats()
			richOwned = p.OwnsClipboard()
		})
		if wantF := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardCustom; richFormats != wantF || !richOwned {
			t.Errorf("after rich image withdrawn: formats=%b owned=%v, want %b, true", richFormats, richOwned, wantF)
		}
		gotRich, err := readData(h, platform.ClipboardText|platform.ClipboardHTML|platform.ClipboardCustom|platform.ClipboardImage)
		if err != nil {
			t.Errorf("readData after rich image withdrawn: %v", err)
		}
		if gotRich.Text != "rich caption" || !strings.Contains(gotRich.HTML, "<b>世界</b>") ||
			!bytes.Equal(gotRich.Custom["application/x-ambi-withdrawn"], richCustom) || len(gotRich.ImageBytes) != 0 {
			t.Errorf("ReadClipboardData after rich image withdrawn = %+v", gotRich)
		}

		other := newClipImage(img)
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Image: other}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
		})
		writeOther(t, clipFormat{cfUnicodeText, utf16Bytes("other")})
		h.waitFor("ownership to end", func() bool { return !p.OwnsClipboard() })
		if !other.canceled.Load() {
			t.Errorf("the image replaced by another program was not canceled")
		}
		other.finish(encoded)
		h.do(func() {
			if s, ok := p.ReadClipboard(); s != "other" || !ok {
				t.Errorf("ReadClipboard = %q, %v after another program wrote", s, ok)
			}
		})

		cleared := newClipImage(img)
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "x", Image: cleared}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
			p.ClearClipboard()
			if !cleared.canceled.Load() {
				t.Errorf("ClearClipboard did not cancel the image")
			}
			if f := p.ClipboardFormats(); f != 0 || p.OwnsClipboard() || call(procGetClipboardOwner) != 0 {
				t.Errorf("after ClearClipboard: formats %b, OwnsClipboard %v, owner %#x",
					f, p.OwnsClipboard(), call(procGetClipboardOwner))
			}
		})
	})
}

// Sensitive content carries the markers that keep it out of clipboard
// history and cloud sync.
func TestWin32ClipboardSensitive(t *testing.T) {
	runHarness(t, func(h *harness) {
		p := h.p
		markers := func() []bool {
			var got []bool
			for _, f := range []uint32{p.clip.formatExclude, p.clip.formatHistory, p.clip.formatCloud} {
				got = append(got, call(procIsClipboardFormatAvailable, uintptr(f)) != 0)
			}
			return got
		}
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "secret", Sensitive: true}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
			if got := markers(); fmt.Sprint(got) != "[true true true]" {
				t.Errorf("sensitive markers %v", got)
			}
			if !p.openClipboard() {
				t.Errorf("OpenClipboard failed")
				return
			}
			if b := clipboardBytes(p.clip.formatHistory); len(b) < 4 || !bytes.Equal(b[:4], []byte{0, 0, 0, 0}) {
				t.Errorf("CanIncludeInClipboardHistory = %v, want DWORD 0", b)
			}
			call(procCloseClipboard)
			if s, ok := p.ReadClipboard(); s != "secret" || !ok {
				t.Errorf("ReadClipboard = %q, %v", s, ok)
			}
			p.WriteClipboard("plain")
			if got := markers(); fmt.Sprint(got) != "[false false false]" {
				t.Errorf("markers %v after plain text", got)
			}
		})
	})
}

// Images other programs write are read as PNG or as the DIB they wrote.
func TestWin32ClipboardReadImage(t *testing.T) {
	var (
		red   = color.NRGBA{R: 255, A: 255}
		green = color.NRGBA{G: 255, A: 255}
		blue  = color.NRGBA{B: 255, A: 255}
		white = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	)
	withRows := func(dib []byte, rows ...byte) []byte {
		copy(dib[len(dib)-len(rows):], rows)
		return dib
	}
	translucent := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	translucent.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 10, B: 30, A: 128})
	translucent.SetNRGBA(1, 0, blue)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, translucent); err != nil {
		t.Fatal(err)
	}
	runHarness(t, func(h *harness) {
		p := h.p
		var formatPNG uint32
		h.do(func() {
			p.clip.registerFormats()
			formatPNG = p.clip.formatPNG
		})
		for _, c := range []struct {
			name     string
			formats  []clipFormat
			wantType string
			width    int
			want     []color.NRGBA // rows top to bottom
		}{
			{
				name: "32-bit with alpha",
				formats: []clipFormat{{cfDIB, withRows(testDIB(2, 1, 32, biRGB, 0, 0, 8),
					0, 0, 255, 128, 255, 0, 0, 255)}},
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{{R: 255, A: 128}, blue},
			},
			{
				name: "32-bit without alpha",
				formats: []clipFormat{{cfDIB, withRows(testDIB(2, 1, 32, biRGB, 0, 0, 8),
					0, 0, 255, 0, 255, 0, 0, 0)}},
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{red, blue},
			},
			{
				name: "24-bit bottom-up",
				formats: []clipFormat{{cfDIB, withRows(testDIB(2, 2, 24, biRGB, 0, 0, 16),
					0, 255, 0, 255, 0, 0, 0, 0, // bottom row: green, blue
					0, 0, 255, 255, 255, 255, 0, 0)}}, // top row: red, white
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{red, white, green, blue},
			},
			{
				name: "24-bit top-down",
				formats: []clipFormat{{cfDIB, withRows(testDIB(2, -2, 24, biRGB, 0, 0, 16),
					0, 0, 255, 255, 255, 255, 0, 0,
					0, 255, 0, 255, 0, 0, 0, 0)}},
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{red, white, green, blue},
			},
			{
				name: "8-bit color table",
				formats: []clipFormat{{cfDIB, withRows(testDIB(2, 1, 8, biRGB, 0, 2, 12),
					0, 0, 255, 0, 0, 255, 0, 0, // red, green
					1, 0, 0, 0)}},
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{green, red},
			},
			{
				// The written CF_DIBV5 is read, not the CF_DIB the system
				// synthesizes from it.
				name:     "CF_DIBV5",
				formats:  []clipFormat{{cfDIBV5, dibV5(translucent)}},
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{{R: 200, G: 10, B: 30, A: 128}, blue},
			},
			{
				// Qt 6 repeats the masks after the header.
				name: "CF_DIBV5 from Qt",
				formats: []clipFormat{{cfDIBV5, func() []byte {
					dib := dibV5(translucent)
					return append(append(dib[:v5HeaderSize:v5HeaderSize], dib[40:52]...), dib[v5HeaderSize:]...)
				}()}},
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{{R: 200, G: 10, B: 30, A: 128}, blue},
			},
			{
				// Encoded runs: one pixel of color 1, one of color 0, end
				// of line, end of bitmap.
				name: "8-bit RLE",
				formats: []clipFormat{{cfDIB, withRows(testDIB(2, 1, 8, biRLE8, 8, 2, 16),
					0, 0, 255, 0, 0, 255, 0, 0,
					1, 1, 1, 0, 0, 0, 0, 1)}},
				wantType: "image/bmp", width: 2,
				want: []color.NRGBA{green, red},
			},
			{
				name:     "PNG before a bitmap",
				formats:  []clipFormat{{cfDIBV5, dibV5(image.NewNRGBA(image.Rect(0, 0, 1, 1)))}, {formatPNG, encoded.Bytes()}},
				wantType: "image/png", width: 2,
				want: []color.NRGBA{{R: 200, G: 10, B: 30, A: 128}, blue},
			},
		} {
			writeOther(t, c.formats...)
			h.do(func() {
				if f := p.ClipboardFormats(); f != platform.ClipboardImage {
					t.Errorf("%s: ClipboardFormats = %b", c.name, f)
				}
			})
			d, err := readData(h, platform.ClipboardImage)
			if err != nil || d.ImageType != c.wantType {
				t.Errorf("%s: ReadClipboardData = %q, %v", c.name, d.ImageType, err)
				continue
			}
			decode := png.Decode
			if d.ImageType == "image/bmp" {
				decode = bmp.Decode
			}
			img, err := decode(bytes.NewReader(d.ImageBytes))
			if err != nil {
				t.Errorf("%s: decode: %v", c.name, err)
				continue
			}
			if b := img.Bounds(); b.Dx() != c.width || b.Dy() != len(c.want)/c.width {
				t.Errorf("%s: bounds %v", c.name, b)
				continue
			}
			for i, want := range c.want {
				if got := nrgbaAt(img, i%c.width, i/c.width); got != want {
					t.Errorf("%s: pixel %d = %v, want %v", c.name, i, got, want)
				}
			}
		}
	})
}

// Writing, reading and clearing fail while another program keeps the
// clipboard open.
func TestWin32ClipboardBusy(t *testing.T) {
	runHarness(t, func(h *harness) {
		p := h.p
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "secret", Sensitive: true}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
		})
		// The other program opens the clipboard for a window: Wine lets
		// two threads open it for no window at once.
		opened, release := make(chan bool), make(chan struct{})
		done := otherThread(func() {
			hwnd := call(procCreateWindowExW, 0, uintptr(unsafe.Pointer(utf16Ptr("STATIC"))), 0, 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
			if hwnd == 0 {
				t.Errorf("CreateWindowEx failed")
			}
			ok := hwnd != 0 && openOther(t, hwnd)
			opened <- ok
			if ok {
				<-release
				call(procCloseClipboard)
			}
			if hwnd != 0 {
				call(procDestroyWindow, hwnd)
			}
		})
		if !<-opened {
			return
		}
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "x"}); !errors.Is(err, errClipboardBusy) {
				t.Errorf("WriteClipboardData on a busy clipboard: %v", err)
			}
			if err := p.WriteClipboardText(""); !errors.Is(err, errClipboardBusy) {
				t.Errorf("WriteClipboardText on a busy clipboard: %v", err)
			}
			if _, err := p.readClipboardData(platform.ClipboardText); !errors.Is(err, errClipboardBusy) {
				t.Errorf("ReadClipboardData on a busy clipboard: %v", err)
			}
			if err := p.ClearClipboard(); !errors.Is(err, errClipboardBusy) {
				t.Errorf("ClearClipboard on a busy clipboard: %v", err)
			}
			if !p.OwnsClipboard() {
				t.Errorf("OwnsClipboard = false after ClearClipboard failed on a busy clipboard")
			}
		})
		close(release)
		<-done
		h.do(func() {
			if err := p.ClearClipboard(); err != nil {
				t.Errorf("ClearClipboard once the clipboard is free: %v", err)
			}
			if p.OwnsClipboard() || p.ClipboardFormats() != 0 {
				t.Errorf("after ClearClipboard: OwnsClipboard %v, formats %b", p.OwnsClipboard(), p.ClipboardFormats())
			}
			if err := p.WriteClipboardData(platform.ClipboardData{Text: "x"}); err != nil {
				t.Errorf("WriteClipboardData once the clipboard is free: %v", err)
			}
		})
	})
}

// A program reading this app's image keeps the clipboard open while it
// waits for it. A write meanwhile answers that request while it waits to
// open the clipboard, then replaces the image (ADR-024 §3.5).
func TestWin32ClipboardWriteWhileRead(t *testing.T) {
	img, encoded := clipTestImage(t)
	runHarness(t, func(h *harness) {
		p := h.p
		src := newClipImage(img)
		var formatPNG uint32
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{Image: src}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
			formatPNG = p.clip.formatPNG
		})
		opened, read := make(chan bool), make(chan struct{})
		var got []byte
		done := otherThread(func() {
			ok := openOther(t, 0)
			opened <- ok
			if ok {
				<-read
				got = clipboardBytes(formatPNG)
				call(procCloseClipboard)
			}
		})
		if !<-opened {
			return
		}
		written := make(chan error, 1)
		p.Post(func() { written <- p.WriteClipboardData(platform.ClipboardData{Text: "next"}) })
		time.Sleep(20 * time.Millisecond) // the write waits to open the clipboard
		src.finish(encoded)
		close(read)
		<-done
		if !bytes.HasPrefix(got, encoded) {
			t.Errorf("the waiting program read %d bytes, want the PNG of %d", len(got), len(encoded))
		}
		if err := <-written; err != nil {
			t.Errorf("write while a program waited for the image: %v", err)
		}
		h.do(func() {
			if s, ok := p.ReadClipboard(); s != "next" || !ok {
				t.Errorf("ReadClipboard = %q, %v", s, ok)
			}
		})
	})
}

// Quitting waits for an image still encoding and leaves it on the
// clipboard.
func TestWin32ClipboardQuit(t *testing.T) {
	img, encoded := clipTestImage(t)
	src := newClipImage(img)
	var formatPNG uint32
	runHarness(t, func(h *harness) {
		h.do(func() {
			if err := h.p.WriteClipboardData(platform.ClipboardData{Text: "kept", Image: src}); err != nil {
				t.Errorf("WriteClipboardData: %v", err)
			}
			formatPNG = h.p.clip.formatPNG
		})
		time.AfterFunc(300*time.Millisecond, func() { src.finish(encoded) })
	})
	if b := readOther(t, formatPNG); !bytes.HasPrefix(b, encoded) {
		t.Errorf("after quit the clipboard has %d bytes of PNG, want %d", len(b), len(encoded))
	}
	if b := readOther(t, cfDIBV5); !bytes.HasPrefix(b, dibV5(img)) {
		t.Errorf("after quit CF_DIBV5 is not the image")
	}
	if b := readOther(t, cfUnicodeText); !bytes.HasPrefix(b, utf16Bytes("kept")) {
		t.Errorf("after quit the text is %q", b)
	}
}

func TestWin32ClipboardRichMultiFormatSingleUpdate(t *testing.T) {
	img, encoded := clipTestImage(t)
	stop := listenClipboard(t)
	defer stop()

	runHarness(t, func(h *harness) {
		p := h.p
		src := newClipImage(img)
		clipboardUpdates.Store(0)

		customKey := "application/x-ambi-rich"
		customVal := []byte{1, 2, 3, 4}
		wantURLs := []string{"https://example.com/a", "https://example.com/b?q=1"}
		wantFiles := []string{`C:\temp\alpha.txt`, `C:\temp\测试.md`}
		wantHTML := `<p>Hello <b>世界</b></p>`

		h.do(func() {
			err := p.WriteClipboardData(platform.ClipboardData{
				Text:      "plain",
				HTML:      wantHTML,
				Image:     src,
				URLs:      wantURLs,
				Files:     wantFiles,
				Custom:    map[string][]byte{customKey: customVal},
				Sensitive: true,
			})
			if err != nil {
				t.Fatalf("WriteClipboardData rich: %v", err)
			}
			wantMask := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardImage |
				platform.ClipboardURLs | platform.ClipboardFiles | platform.ClipboardCustom
			if f := p.ClipboardFormats(); f != wantMask {
				t.Errorf("ClipboardFormats = %b, want %b", f, wantMask)
			}
		})

		src.finish(encoded)
		time.Sleep(80 * time.Millisecond)
		if got := clipboardUpdates.Load(); got != 1 {
			t.Errorf("WM_CLIPBOARDUPDATE count = %d, want 1", got)
		}

		allMask := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardImage |
			platform.ClipboardURLs | platform.ClipboardFiles | platform.ClipboardCustom
		d, err := readData(h, allMask)
		if err != nil {
			t.Fatalf("ReadClipboardData rich: %v", err)
		}
		if d.Text != "plain" || d.HTML != wantHTML ||
			!reflect.DeepEqual(d.URLs, wantURLs) ||
			!reflect.DeepEqual(d.Files, wantFiles) ||
			!bytes.Equal(d.Custom[customKey], customVal) ||
			len(d.Custom) != 1 ||
			d.ImageType != "image/png" || len(d.ImageBytes) == 0 {
			t.Errorf("round-trip rich data mismatch: %+v", d)
		}

		// Invalid custom key and >16 MiB payloads must fail without wiping prior clipboard content.
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{
				Custom: map[string][]byte{"bad key": {1}},
			}); err == nil {
				t.Errorf("expected invalid custom key error")
			}
			if err := p.WriteClipboardData(platform.ClipboardData{
				HTML: strings.Repeat("x", platform.MaxDataPackageBytes+1),
			}); !errors.Is(err, platform.ErrDataTooLarge) {
				t.Errorf("oversized HTML write = %v, want ErrDataTooLarge", err)
			}
			if err := p.WriteClipboardData(platform.ClipboardData{
				Custom: map[string][]byte{customKey: make([]byte, platform.MaxDataPackageBytes+1)},
			}); !errors.Is(err, platform.ErrDataTooLarge) {
				t.Errorf("oversized custom write = %v, want ErrDataTooLarge", err)
			}
			if s, ok := p.ReadClipboard(); !ok || s != "plain" {
				t.Errorf("previous clipboard was overwritten after failed writes: %q, %v", s, ok)
			}
		})

		// Foreign writer putting UniformResourceLocatorW and oversized custom must be handled cleanly.
		var fmts winClipboardFormats
		h.do(func() { fmts = p.clip.winClipboardFormats })
		urlUTF16, err := windows.UTF16FromString("https://ambi.invalid/win32")
		if err != nil {
			t.Fatal(err)
		}
		writeOther(t, clipFormat{id: fmts.urlW, data: unsafe.Slice((*byte)(unsafe.Pointer(&urlUTF16[0])), len(urlUTF16)*2)})
		if ud, err := readData(h, platform.ClipboardURLs); err != nil || !reflect.DeepEqual(ud.URLs, []string{"https://ambi.invalid/win32"}) {
			t.Errorf("foreign UniformResourceLocatorW = %+v, %v", ud.URLs, err)
		}

		var bigID uint32
		h.do(func() { bigID = registerClipboardFormat("application/x-ambi-too-big") })
		writeOther(t, clipFormat{id: bigID, data: make([]byte, platform.MaxDataPackageBytes+1)})
		if _, err := readData(h, platform.ClipboardCustom); !errors.Is(err, platform.ErrDataTooLarge) {
			t.Errorf("reading oversized foreign custom = %v, want ErrDataTooLarge", err)
		}

		// Empty custom payload must be rejected on write.
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{
				Custom: map[string][]byte{"application/x-ambi-empty": {}},
			}); err == nil {
				t.Errorf("expected empty custom payload write error")
			}
		})

		// Dual foreign custom payloads exceeding 16 MiB total must abort with ErrDataTooLarge.
		var c1ID, c2ID uint32
		h.do(func() {
			c1ID = registerClipboardFormat("MY_APP_NODE")
			c2ID = registerClipboardFormat("application/x-ambi-part2")
		})
		writeOther(t,
			clipFormat{id: c1ID, data: bytes.Repeat([]byte{'a'}, 8<<20)},
			clipFormat{id: c2ID, data: bytes.Repeat([]byte{'b'}, (8<<20)+1)},
		)
		if _, err := readData(h, platform.ClipboardCustom); !errors.Is(err, platform.ErrDataTooLarge) {
			t.Errorf("reading dual oversized foreign custom = %v, want ErrDataTooLarge", err)
		}

		// Uppercase custom format round-trip and file:// filtering in UniformResourceLocatorW.
		fileURLUTF16, _ := windows.UTF16FromString("file:///C:/temp/secret.txt")
		writeOther(t,
			clipFormat{id: fmts.urlW, data: unsafe.Slice((*byte)(unsafe.Pointer(&fileURLUTF16[0])), len(fileURLUTF16)*2)},
			clipFormat{id: c1ID, data: []byte("ok")},
		)
		if fd, err := readData(h, platform.ClipboardURLs|platform.ClipboardCustom); err != nil || len(fd.URLs) != 0 || !bytes.Equal(fd.Custom["MY_APP_NODE"], []byte("ok")) {
			t.Errorf("uppercase custom / file URL filter = (%+v, %v)", fd, err)
		}

		// 0-byte HGLOBAL handle returns empty non-error slice cleanly so callers can skip 0-byte custom formats.
		hZero := call(procGlobalAlloc, ghnd, 0)
		if hZero != 0 {
			zb, zok, zerr := readHGlobalBytesLimited(hZero, platform.MaxDataPackageBytes)
			call(procGlobalFree, hZero)
			if zerr != nil || !zok || len(zb) != 0 {
				t.Errorf("readHGlobalBytesLimited(0-byte) = (%x, %v, %v), want ([], true, nil)", zb, zok, zerr)
			}
		}
	})
}
