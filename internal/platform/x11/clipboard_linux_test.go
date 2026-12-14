//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"bytes"
	"errors"
	"image"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

// testImage is a platform.PendingImage whose encoding ends with finish.
type testImage struct {
	done     chan struct{}
	png      []byte
	canceled atomic.Bool
}

func newTestImage(png []byte) *testImage { return &testImage{done: make(chan struct{}), png: png} }

func (i *testImage) Done() <-chan struct{} { return i.done }
func (i *testImage) Image() image.Image    { return nil } // X11 offers only the PNG
func (i *testImage) Cancel()               { i.canceled.Store(true) }
func (i *testImage) finish()               { close(i.done) }

func (i *testImage) PNG() []byte {
	<-i.done
	if i.canceled.Load() {
		return nil
	}
	return i.png
}

// selectionReader is another X client converting CLIPBOARD, like a program
// pasting.
type selectionReader struct {
	x    *xlibAPI
	a    *atoms
	dpy  uintptr
	win  uint64
	prop uint64
}

func newSelectionReader(h *harness) *selectionReader {
	x := h.p.x
	r := &selectionReader{x: x, a: &h.p.atoms}
	if r.dpy = x.openDisplay(0); r.dpy == 0 {
		h.fatalf("reader: cannot open display")
	}
	root := x.rootWindow(r.dpy, x.defaultScreen(r.dpy))
	attrs := xSetWindowAttributes{EventMask: maskPropertyChange}
	r.win = x.createWindow(r.dpy, root, 0, 0, 1, 1, 0, 0, classInputOnly, 0, cwEventMask, &attrs)
	r.prop = x.internAtom(r.dpy, "_AMBI_TEST_PASTE", 0)
	h.t.Cleanup(func() { x.closeDisplay(r.dpy) })
	return r
}

// request asks for target without waiting for the reply.
func (r *selectionReader) request(target uint64) {
	r.x.deleteProperty(r.dpy, r.win, r.prop)
	r.x.convertSelection(r.dpy, r.a.clipboard, target, r.prop, r.win, 0)
	r.x.flush(r.dpy)
}

// read converts CLIPBOARD to target and returns the data and its type,
// receiving INCR transfers (incr). ok is false when refused or timed out.
func (r *selectionReader) read(target uint64, timeout time.Duration) (data []byte, typ uint64, incr, ok bool) {
	r.request(target)
	deadline := time.Now().Add(timeout)
	var ev xEvent
	next := func(typ int32) bool {
		for r.x.checkTypedWindowEvent(r.dpy, r.win, typ, &ev) == 0 {
			if time.Now().After(deadline) {
				return false
			}
			time.Sleep(time.Millisecond)
		}
		return true
	}
	if !next(evSelectionNotify) || eventAs[xSelectionEvent](&ev).Property == 0 {
		return nil, 0, false, false
	}
	if data, typ = r.take(); typ != r.a.incr {
		return data, typ, false, true
	}
	var buf []byte
	for next(evPropertyNotify) {
		if e := eventAs[xPropertyEvent](&ev); e.Atom != r.prop || e.State != propertyNewVal {
			continue
		}
		chunk, ctyp := r.take()
		if ctyp == 0 {
			continue // a value already taken
		}
		if len(chunk) == 0 {
			return buf, ctyp, true, true
		}
		buf, typ = append(buf, chunk...), ctyp
	}
	return nil, 0, true, false
}

// take reads and deletes the property; typ is 0 when it does not exist.
func (r *selectionReader) take() ([]byte, uint64) {
	var typ, nitems, after uint64
	var format int32
	var ptr *byte
	r.x.getWindowProperty(r.dpy, r.win, r.prop, 0, 0x1fffffff, 1, anyPropertyType, &typ, &format, &nitems, &after, &ptr)
	if ptr == nil {
		return nil, typ
	}
	defer r.x.free(unsafe.Pointer(ptr))
	size := int(nitems)
	if format == 32 {
		size *= 8
	}
	return append([]byte(nil), unsafe.Slice(ptr, size)...), typ
}

// targetOwner is another X client owning CLIPBOARD with data per target;
// it lists every target in TARGETS but refuses those with nil data.
type targetOwner struct {
	x    *xlibAPI
	dpy  uintptr
	stop atomic.Bool
	done chan struct{}
}

func newTargetOwner(h *harness, data map[uint64][]byte) *targetOwner {
	x, a := h.p.x, &h.p.atoms
	o := &targetOwner{x: x, done: make(chan struct{})}
	if o.dpy = x.openDisplay(0); o.dpy == 0 {
		h.fatalf("owner: cannot open display")
	}
	root := x.rootWindow(o.dpy, x.defaultScreen(o.dpy))
	var attrs xSetWindowAttributes
	win := x.createWindow(o.dpy, root, 0, 0, 1, 1, 0, 0, classInputOnly, 0, 0, &attrs)
	x.setSelectionOwner(o.dpy, a.clipboard, win, 0)
	x.sync(o.dpy, 0)
	targets := []uint64{a.targets}
	for t := range data {
		targets = append(targets, t)
	}
	go func() {
		defer close(o.done)
		var ev xEvent
		for !o.stop.Load() {
			if x.pending(o.dpy) == 0 {
				time.Sleep(time.Millisecond)
				continue
			}
			x.nextEvent(o.dpy, &ev)
			if ev.any().Type != evSelectionRequest {
				continue
			}
			req := eventAs[xSelectionRequestEvent](&ev)
			prop := req.Property
			if d := data[req.Target]; req.Target == a.targets {
				x.changeProperty(o.dpy, req.Requestor, prop, xaAtom, 32, propModeReplace,
					(*byte)(unsafe.Pointer(&targets[0])), int32(len(targets)))
			} else if d != nil {
				x.changeProperty(o.dpy, req.Requestor, prop, req.Target, 8, propModeReplace, bytePtr(d), int32(len(d)))
			} else {
				prop = 0
			}
			var reply xEvent
			n := eventAs[xSelectionEvent](&reply)
			n.Type, n.Window, n.Selection, n.Target, n.Property, n.Time = evSelectionNotify, req.Requestor, req.Selection, req.Target, prop, req.Time
			x.sendEvent(o.dpy, req.Requestor, 0, 0, &reply)
			x.flush(o.dpy)
		}
	}()
	return o
}

func (o *targetOwner) close() {
	o.stop.Store(true)
	<-o.done
	o.x.closeDisplay(o.dpy)
}

func TestX11ClipboardImage(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, a := h.p, &h.p.atoms
		r := newSelectionReader(h)
		first, second := []byte("\x89PNG first"), []byte("\x89PNG second")
		img := newTestImage(first)
		h.do(func() {
			p.WriteClipboardData(platform.ClipboardData{Text: "alt", Image: img, Sensitive: true})
			if f := p.ClipboardFormats(); f != platform.ClipboardText|platform.ClipboardImage || !p.OwnsClipboard() {
				t.Errorf("after write: formats %v, owns %v", f, p.OwnsClipboard())
			}
		})
		// Everything is offered before encoding ends.
		data, _, _, _ := r.read(a.targets, 5*time.Second)
		targets := atomList(data)
		for _, want := range []uint64{a.imagePNG, a.utf8String, a.passwordHint} {
			if !slices.Contains(targets, want) {
				t.Errorf("TARGETS %v lack %d", targets, want)
			}
		}
		if data, typ, _, ok := r.read(a.passwordHint, 5*time.Second); !ok || string(data) != "secret" || typ != a.passwordHint {
			t.Errorf("password hint = %q, %v", data, ok)
		}
		// A request before encoding ends is answered when it ends, with the
		// image of its time even if the user copied again meanwhile.
		got := make(chan []byte, 1)
		readImage := func() {
			go func() {
				data, typ, _, ok := r.read(a.imagePNG, 10*time.Second)
				if !ok || typ != a.imagePNG {
					data = nil
				}
				got <- data
			}()
			h.waitFor("a waiting request", func() bool { return len(p.clipWaits) == 1 })
		}
		readImage()
		next := newTestImage(second)
		h.do(func() { p.WriteClipboardData(platform.ClipboardData{Image: next}) })
		if img.canceled.Load() {
			t.Error("image canceled while a request waits for it")
		}
		img.finish()
		if data := <-got; !bytes.Equal(data, first) {
			t.Errorf("waiting request got %q, want the first image", data)
		}
		readImage()
		next.finish()
		if data := <-got; !bytes.Equal(data, second) {
			t.Errorf("later request got %q, want the second image", data)
		}
		// An image nobody waits for is canceled when replaced.
		third := newTestImage(nil)
		h.do(func() {
			p.WriteClipboardData(platform.ClipboardData{Image: third})
			p.WriteClipboard("text")
		})
		if !third.canceled.Load() {
			t.Error("replaced image not canceled")
		}
		third.finish()
		if _, _, _, ok := r.read(a.imagePNG, 5*time.Second); ok {
			t.Error("text-only clipboard gave an image")
		}
		read := make(chan platform.ClipboardData, 1)
		h.do(func() {
			p.ReadClipboardData(platform.ClipboardText|platform.ClipboardImage, func(d platform.ClipboardData, err error) { read <- d })
		})
		if d := <-read; d.Text != "text" || d.ImageBytes != nil {
			t.Errorf("own read = %+v", d)
		}
		h.do(func() {
			p.ClearClipboard()
			if owner := p.x.getSelectionOwner(p.dpy, a.clipboard); owner != 0 || p.OwnsClipboard() || p.ClipboardFormats() != 0 {
				t.Errorf("after clear: owner %d, owns %v, formats %v", owner, p.OwnsClipboard(), p.ClipboardFormats())
			}
		})
	})
}

func TestX11ClipboardIncr(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, a := h.p, &h.p.atoms
		r := newSelectionReader(h)
		big := bytes.Repeat([]byte("0123456789"), 1000)
		text := strings.Repeat("ü", 1500)
		img := newTestImage(big)
		img.finish()
		h.do(func() {
			p.maxPropBytes = 1000
			p.WriteClipboardData(platform.ClipboardData{Text: text, Image: img})
		})
		if data, typ, incr, ok := r.read(a.imagePNG, 5*time.Second); !ok || !incr || typ != a.imagePNG || !bytes.Equal(data, big) {
			t.Errorf("INCR image: %d bytes, type %d, incr %v, ok %v", len(data), typ, incr, ok)
		}
		if data, _, incr, ok := r.read(a.utf8String, 5*time.Second); !ok || !incr || string(data) != text {
			t.Errorf("INCR text: %d bytes, incr %v, ok %v", len(data), incr, ok)
		}
		h.do(func() {
			if len(p.clipSends) != 0 {
				t.Errorf("%d transfers left", len(p.clipSends))
			}
			// To ourselves, through the server.
			if data, st := p.convertSelection(a.imagePNG, time.Now().Add(5*time.Second)); st != convOK || !bytes.Equal(data, big) {
				t.Errorf("INCR to ourselves: %d bytes, %v", len(data), st)
			}
		})
		// A requestor that stops reading is dropped.
		r.request(a.imagePNG)
		h.waitFor("a transfer", func() bool { return len(p.clipSends) == 1 })
		h.do(func() {
			p.expireIncr(time.Now().Add(2 * incrTimeout))
			if len(p.clipSends) != 0 {
				t.Error("stalled transfer not dropped")
			}
		})
	})
}

func TestX11ClipboardReadImage(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, a := h.p, &h.p.atoms
		read := func() (platform.ClipboardData, error) {
			type result struct {
				d   platform.ClipboardData
				err error
			}
			ch := make(chan result, 1)
			h.do(func() {
				p.ReadClipboardData(platform.ClipboardText|platform.ClipboardImage, func(d platform.ClipboardData, err error) {
					ch <- result{d, err}
				})
			})
			res := <-ch
			return res.d, res.err
		}
		bmp, png := []byte("BM fake"), []byte("\x89PNG fake")
		owner := newTargetOwner(h, map[uint64][]byte{a.imageBMP: bmp, a.utf8String: []byte("caption")})
		h.do(func() {
			if f := p.ClipboardFormats(); f != platform.ClipboardText|platform.ClipboardImage || p.OwnsClipboard() {
				t.Errorf("foreign formats %v, owns %v", f, p.OwnsClipboard())
			}
		})
		if d, err := read(); err != nil || d.Text != "caption" || d.ImageType != "image/bmp" || !bytes.Equal(d.ImageBytes, bmp) {
			t.Errorf("BMP read = %+v, %v", d, err)
		}
		owner.close()
		owner = newTargetOwner(h, map[uint64][]byte{a.imageBMP: bmp, a.imagePNG: png})
		if d, err := read(); err != nil || d.Text != "" || d.ImageType != "image/png" || !bytes.Equal(d.ImageBytes, png) {
			t.Errorf("PNG preferred: %+v, %v", d, err)
		}
		owner.close()
		owner = newTargetOwner(h, map[uint64][]byte{a.imagePNG: nil})
		if d, err := read(); !errors.Is(err, errImageNotProvided) || d.ImageBytes != nil {
			t.Errorf("refused image: %+v, %v", d, err)
		}
		// Clearing empties the clipboard whoever owns it.
		h.do(func() {
			p.ClearClipboard()
			if owner := p.x.getSelectionOwner(p.dpy, a.clipboard); owner != 0 {
				t.Errorf("owner after clear: %d", owner)
			}
		})
		owner.close()
	})
}

// Quitting answers a request still waiting for its image.
func TestX11ClipboardQuitAnswersWaiting(t *testing.T) {
	png := []byte("\x89PNG at quit")
	got := make(chan []byte, 1)
	runHarness(t, func(h *harness) {
		p, a := h.p, &h.p.atoms
		r := newSelectionReader(h)
		img := newTestImage(png)
		h.do(func() { p.WriteClipboardData(platform.ClipboardData{Image: img}) })
		go func() {
			data, _, _, _ := r.read(a.imagePNG, 15*time.Second)
			got <- data
		}()
		h.waitFor("a waiting request", func() bool { return len(p.clipWaits) == 1 })
		time.AfterFunc(200*time.Millisecond, img.finish)
	})
	select {
	case data := <-got:
		if !bytes.Equal(data, png) {
			t.Errorf("request answered with %q", data)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("request not answered")
	}
}

func TestX11ClipboardRichFormatsAndLimits(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, a := h.p, &h.p.atoms
		r := newSelectionReader(h)

		customKey := "application/x-ambi-x11"
		customVal := []byte{10, 20, 30, 40}
		wantURLs := []string{"https://example.com/x11"}
		wantFiles := []string{"/tmp/x11 alpha.txt"}
		wantHTML := `<p>X11 <b>HTML</b></p>`

		h.do(func() {
			err := p.WriteClipboardData(platform.ClipboardData{
				Text:      "plain",
				HTML:      wantHTML,
				URLs:      wantURLs,
				Files:     wantFiles,
				Custom:    map[string][]byte{customKey: customVal},
				Sensitive: true,
			})
			if err != nil {
				t.Fatalf("WriteClipboardData rich: %v", err)
			}
			wantMask := platform.ClipboardText | platform.ClipboardHTML |
				platform.ClipboardURLs | platform.ClipboardFiles | platform.ClipboardCustom
			if f := p.ClipboardFormats(); f != wantMask {
				t.Errorf("ClipboardFormats = %b, want %b", f, wantMask)
			}
		})

		customAtom := uint64(0)
		h.do(func() { customAtom = p.x.internAtom(p.dpy, customKey, 0) })
		if data, _, _, ok := r.read(a.textHTML, 3*time.Second); !ok || string(data) != wantHTML {
			t.Errorf("text/html read by peer = (%q, %v)", data, ok)
		}
		if data, _, _, ok := r.read(customAtom, 3*time.Second); !ok || !bytes.Equal(data, customVal) {
			t.Errorf("custom read by peer = (%x, %v)", data, ok)
		}

		// Invalid custom key / oversized payload fails without losing ownership.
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
		})

		// Foreign target owner offering HTML + Custom + URIList + PasswordHint (filtered from Custom).
		foreignCustomKey := "com.ambi.foreign.node"
		var foreignCustomAtom uint64
		h.do(func() { foreignCustomAtom = p.x.internAtom(p.dpy, foreignCustomKey, 0) })
		owner := newTargetOwner(h, map[uint64][]byte{
			a.utf8String:       []byte("foreign text"),
			a.textHTML:         []byte("<span>foreign</span>"),
			a.xdnd.textURIList: []byte("https://example.org/f\r\nfile:///tmp/foreign.dat\r\n"),
			foreignCustomAtom:  []byte{99, 100},
			a.passwordHint:     []byte("secret"),
		})
		defer owner.close()

		h.do(func() {
			wantForeign := platform.ClipboardText | platform.ClipboardHTML |
				platform.ClipboardFiles | platform.ClipboardURLs | platform.ClipboardCustom
			if f := p.ClipboardFormats(); f != wantForeign {
				t.Errorf("foreign ClipboardFormats = %b, want %b", f, wantForeign)
			}
		})

		type readRes struct {
			d   platform.ClipboardData
			err error
		}
		ch := make(chan readRes, 1)
		h.do(func() {
			all := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardFiles | platform.ClipboardURLs | platform.ClipboardCustom
			p.ReadClipboardData(all, func(d platform.ClipboardData, err error) {
				ch <- readRes{d, err}
			})
		})
		res := <-ch
		if res.err != nil {
			t.Fatalf("foreign ReadClipboardData: %v", res.err)
		}
		if res.d.Text != "foreign text" || res.d.HTML != "<span>foreign</span>" ||
			!reflect.DeepEqual(res.d.URLs, []string{"https://example.org/f"}) ||
			!reflect.DeepEqual(res.d.Files, []string{"/tmp/foreign.dat"}) ||
			len(res.d.Custom) != 1 || !bytes.Equal(res.d.Custom[foreignCustomKey], []byte{99, 100}) {
			t.Errorf("foreign rich read = %+v", res.d)
		}

		// Empty custom payload and oversized WriteClipboardText are rejected cleanly; MY_APP_NODE & text/html;charset=utf-8 work.
		h.do(func() {
			if err := p.WriteClipboardData(platform.ClipboardData{
				Custom: map[string][]byte{"application/x-ambi-empty": {}},
			}); err == nil {
				t.Errorf("expected empty custom payload write error")
			}
			if err := p.WriteClipboardText(strings.Repeat("x", platform.MaxDataPackageBytes+1)); !errors.Is(err, platform.ErrDataTooLarge) {
				t.Errorf("oversized WriteClipboardText = %v, want ErrDataTooLarge", err)
			}
			if err := p.WriteClipboardData(platform.ClipboardData{
				HTML:   "<p>charset</p>",
				Custom: map[string][]byte{"MY_APP_NODE": []byte("ok")},
			}); err != nil {
				t.Fatalf("WriteClipboardData(MY_APP_NODE): %v", err)
			}
			if f := p.ClipboardFormats(); f != (platform.ClipboardHTML | platform.ClipboardCustom) {
				t.Errorf("ClipboardFormats = %b, want HTML|Custom", f)
			}
		})
		if a.textHTMLUTF8 != 0 {
			if data, _, _, ok := r.read(a.textHTMLUTF8, 3*time.Second); !ok || string(data) != "<p>charset</p>" {
				t.Errorf("text/html;charset=utf-8 read = (%q, %v)", data, ok)
			}
		}
		h.do(func() {
			firstProp := p.currentSelectionProp()
			p.rotateSelectionProp()
			if secondProp := p.currentSelectionProp(); secondProp == 0 || secondProp == firstProp {
				t.Errorf("rotateSelectionProp did not advance: first=%d second=%d", firstProp, secondProp)
			}
		})

		// text/plain target only must classify as ClipboardText (never ClipboardCustom) and read cleanly;
		// external 0-byte custom alongside text/plain must be skipped without breaking text read.
		ownerPlain := newTargetOwner(h, map[uint64][]byte{
			a.xdnd.textPlain:  []byte("plain-only"),
			foreignCustomAtom: {},
		})
		defer ownerPlain.close()
		h.do(func() {
			if f := p.ClipboardFormats(); f != (platform.ClipboardText | platform.ClipboardCustom) {
				t.Errorf("text/plain + custom ClipboardFormats = %b", f)
			}
			info := p.analyzeTargets([]uint64{a.xdnd.textPlain})
			if info.formats != platform.ClipboardText || info.textTarget != a.xdnd.textPlain {
				t.Errorf("analyzeTargets(text/plain) = %+v", info)
			}
		})
		h.do(func() {
			p.ReadClipboardData(platform.ClipboardText|platform.ClipboardCustom, func(d platform.ClipboardData, err error) {
				ch <- readRes{d, err}
			})
		})
		resPlain := <-ch
		if resPlain.err != nil || resPlain.d.Text != "plain-only" || len(resPlain.d.Custom) != 0 {
			t.Errorf("text/plain + 0-byte custom = (%+v, %v)", resPlain.d, resPlain.err)
		}

		// Stale SelectionNotify for an earlier rotated slot property must be ignored without deleting it.
		var slot0, slot1 uint64
		ownerSlot := newTargetOwner(h, map[uint64][]byte{a.utf8String: []byte("fresh-slot1")})
		defer ownerSlot.close()
		h.do(func() {
			slot0 = p.currentSelectionProp()
			stale := []byte("stale-slot0")
			p.x.changeProperty(p.dpy, p.helper, slot0, a.utf8String, 8, propModeReplace, &stale[0], int32(len(stale)))
			p.rotateSelectionProp()
			slot1 = p.currentSelectionProp()

			var staleEv xEvent
			sn := eventAs[xSelectionEvent](&staleEv)
			sn.Type = evSelectionNotify
			sn.Display = p.dpy
			sn.Window = p.helper
			sn.Selection = a.clipboard
			sn.Target = a.utf8String
			sn.Property = slot0
			p.x.sendEvent(p.dpy, p.helper, 0, 0, &staleEv)
			p.x.flush(p.dpy)

			gotSlot1, _, _, st := p.convertSelectionWithTypeForMax(a.clipboard, a.utf8String, slot1, 0, platform.MaxDataPackageBytes, time.Now().Add(2*time.Second))
			if st != convOK || string(gotSlot1) != "fresh-slot1" {
				t.Errorf("convertSelection slot1 = (%q, %v), want fresh-slot1", gotSlot1, st)
			}
			keptSlot0, _, ok0 := p.getProperty(p.helper, slot0, true)
			if !ok0 || string(keptSlot0) != "stale-slot0" {
				t.Errorf("stale slot0 property was unexpectedly altered: (%q, %v)", keptSlot0, ok0)
			}
		})
	})
}
