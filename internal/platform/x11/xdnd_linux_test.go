//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type x11DragRecorder struct {
	*recorder
	events []platform.ExternalDragEvent
	reply  func(platform.ExternalDragEvent) platform.DragOperation
}

func (r *x11DragRecorder) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	r.events = append(r.events, e)
	if r.reply != nil {
		return r.reply(e)
	}
	return platform.DragNone
}

func openHiddenWindow(h *harness, opts platform.WindowOptions, r platform.Handler) *window {
	h.t.Helper()
	var pw platform.Window
	var err error
	h.do(func() {
		pw, err = h.p.NewWindow(opts, r)
		if err == nil {
			h.p.x.sync(h.p.dpy, 0)
		}
	})
	if err != nil {
		h.fatalf("NewWindow: %v", err)
	}
	return pw.(*window)
}

func TestX11XDNDProtocolFlow(t *testing.T) {
	runHarness(t, func(h *harness) {
		rec := &x11DragRecorder{
			recorder: &recorder{},
			reply: func(e platform.ExternalDragEvent) platform.DragOperation {
				if e.Kind == platform.ExternalDragLeave || e.Formats&platform.ClipboardFiles == 0 {
					return platform.DragNone
				}
				return platform.DragCopy
			},
		}
		w := openHiddenWindow(h, platform.WindowOptions{Title: "xdnd", Width: 320, Height: 240, Hidden: true}, rec)
		defer h.do(func() {
			if !w.closed {
				w.Close()
			}
		})

		// Verify XdndAware v5 property was published on the window.
		var awareOK bool
		h.do(func() {
			raw, typ, ok := h.p.getProperty(w.id, h.p.atoms.xdnd.xdndAware, false)
			if ok && typ == xaAtom {
				if atoms := xdndParseAtomList(raw); len(atoms) == 1 && atoms[0] == xdndProtocolVersion {
					awareOK = true
				}
			}
		})
		if !awareOK {
			t.Fatal("window missing XdndAware version 5 property")
		}

		// Create an independent source X11 client window on h.tx.
		dpy2 := h.tx.dpy
		x := h.p.x
		root2 := x.rootWindow(dpy2, x.defaultScreen(dpy2))
		attrs := xSetWindowAttributes{EventMask: maskPropertyChange}
		srcWin := x.createWindow(dpy2, root2, 0, 0, 1, 1, 0, 0, classInputOnly, 0, cwEventMask, &attrs)
		if srcWin == 0 {
			h.fatalf("failed to create source window")
		}
		defer x.destroyWindow(dpy2, srcWin)

		intern2 := func(name string) uint64 { return x.internAtom(dpy2, name, 0) }
		aXdndSel := intern2("XdndSelection")
		aEnter := intern2("XdndEnter")
		aPos := intern2("XdndPosition")
		aDrop := intern2("XdndDrop")
		aStatus := intern2("XdndStatus")
		aFinished := intern2("XdndFinished")
		aCopy := intern2("XdndActionCopy")
		aMove := intern2("XdndActionMove")
		aTypeList := intern2("XdndTypeList")
		aTextPlain := intern2("text/plain")
		aURIList := intern2("text/uri-list")

		// Put >3 types into XdndTypeList on srcWin so XdndEnter uses bit 0.
		types := [4]uint64{aTextPlain, aTextPlain, aTextPlain, aURIList}
		x.changeProperty(dpy2, srcWin, aTypeList, xaAtom, 32, propModeReplace, (*byte)(unsafe.Pointer(&types[0])), 4)
		x.setSelectionOwner(dpy2, aXdndSel, srcWin, 0)
		x.flush(dpy2)

		var targetID uint64
		var rootX, rootY int32
		h.do(func() {
			targetID = w.id
			var child uint64
			h.p.x.translateCoordinates(h.p.dpy, w.id, h.p.root, int32(physical(40, h.p.scale)), int32(physical(30, h.p.scale)), &rootX, &rootY, &child)
		})

		sendToTarget := func(msgType uint64, data [5]int64) {
			var ev xEvent
			m := eventAs[xClientMessageEvent](&ev)
			m.Type = evClientMessage
			m.Display = dpy2
			m.Window = targetID
			m.MessageType = msgType
			m.Format = 32
			m.Data = data
			x.sendEvent(dpy2, targetID, 0, 0, &ev)
			x.flush(dpy2)
		}

		waitClientMsg := func(wantType uint64) xClientMessageEvent {
			deadline := time.Now().Add(3 * time.Second)
			var ev xEvent
			for time.Now().Before(deadline) {
				if x.checkTypedWindowEvent(dpy2, srcWin, evClientMessage, &ev) != 0 {
					m := *eventAs[xClientMessageEvent](&ev)
					if m.MessageType == wantType {
						return m
					}
				}
				time.Sleep(time.Millisecond)
			}
			h.fatalf("timed out waiting for ClientMessage %d", wantType)
			return xClientMessageEvent{}
		}

		// 1. XdndEnter + XdndPosition -> expect XdndStatus accepting copy.
		sendToTarget(aEnter, [5]int64{int64(srcWin), (5 << 24) | 1, int64(aTextPlain), int64(aTextPlain), int64(aTextPlain)})
		packed := int64(uint32(uint16(int16(rootX)))<<16 | uint32(uint16(int16(rootY))))
		sendToTarget(aPos, [5]int64{int64(srcWin), 0, packed, 123, int64(aCopy)})
		status := waitClientMsg(aStatus)
		if uint64(status.Data[0]) != targetID || status.Data[1]&1 == 0 || uint64(status.Data[4]) != aCopy {
			h.fatalf("XdndStatus = %+v", status.Data)
		}

		// 2. Spawn responder for SelectionRequest before sending XdndDrop.
		payload := []byte("file:///tmp/test%20file.md\r\n")
		selDone := make(chan struct{})
		go func() {
			defer close(selDone)
			deadline := time.Now().Add(3 * time.Second)
			var ev xEvent
			for time.Now().Before(deadline) {
				if x.checkTypedWindowEvent(dpy2, srcWin, evSelectionRequest, &ev) != 0 {
					req := eventAs[xSelectionRequestEvent](&ev)
					prop := req.Property
					if prop == 0 {
						prop = req.Target
					}
					x.changeProperty(dpy2, req.Requestor, prop, req.Target, 8, propModeReplace, bytePtr(payload), int32(len(payload)))
					var notify xEvent
					n := eventAs[xSelectionEvent](&notify)
					n.Type = evSelectionNotify
					n.Display = dpy2
					n.Window = req.Requestor
					n.Selection = req.Selection
					n.Target = req.Target
					n.Property = prop
					n.Time = req.Time
					x.sendEvent(dpy2, req.Requestor, 0, 0, &notify)
					x.flush(dpy2)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()

		sendToTarget(aDrop, [5]int64{int64(srcWin), 0, 124})
		<-selDone
		finished := waitClientMsg(aFinished)
		if uint64(finished.Data[0]) != targetID || finished.Data[1]&1 == 0 || uint64(finished.Data[2]) != aCopy {
			h.fatalf("XdndFinished = %+v", finished.Data)
		}

		var evs []platform.ExternalDragEvent
		h.do(func() { evs = append([]platform.ExternalDragEvent(nil), rec.events...) })
		if len(evs) != 2 || evs[0].Kind != platform.ExternalDragMove || evs[1].Kind != platform.ExternalDragDrop {
			h.fatalf("events = %+v", evs)
		}
		if math.Abs(float64(evs[0].X-40)) > 1 || math.Abs(float64(evs[0].Y-30)) > 1 {
			h.fatalf("Move coords = (%v, %v), want ~(40, 30)", evs[0].X, evs[0].Y)
		}
		if !reflect.DeepEqual(evs[1].Data.Files, []string{"/tmp/test file.md"}) {
			h.fatalf("Drop files = %q", evs[1].Data.Files)
		}

		// 3. Move-only file offer must be rejected in XdndStatus.
		sendToTarget(aEnter, [5]int64{int64(srcWin), (5 << 24) | 1, int64(aTextPlain), int64(aTextPlain), int64(aTextPlain)})
		sendToTarget(aPos, [5]int64{int64(srcWin), 0, packed, 125, int64(aMove)})
		rejStatus := waitClientMsg(aStatus)
		if rejStatus.Data[1]&1 != 0 || rejStatus.Data[4] != 0 {
			h.fatalf("Move-only XdndStatus = %+v, want rejected", rejStatus.Data)
		}
		sendToTarget(intern2("XdndLeave"), [5]int64{int64(srcWin)})
	})
}

func TestX11LauncherOpenURLFallback(t *testing.T) {
	runHarness(t, func(h *harness) {
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent-x11-portal")
		dir := t.TempDir()
		logFile := filepath.Join(dir, "opened.txt")
		script := filepath.Join(dir, "xdg-open")
		if err := os.WriteFile(script, []byte(fmt.Sprintf("#!/bin/sh\necho \"$1\" > %q\n", logFile)), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)

		w := openHiddenWindow(h, platform.WindowOptions{Title: "launcher", Width: 200, Height: 120, Hidden: true}, &recorder{})
		defer h.do(func() {
			if !w.closed {
				w.Close()
			}
		})

		done := make(chan error, 1)
		h.do(func() {
			h.p.OpenURL(context.Background(), "https://example.com/x11", w, func(err error) {
				done <- err
			})
		})
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("OpenURL failed: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("OpenURL timed out")
		}
		raw, err := os.ReadFile(logFile)
		if err != nil || strings.TrimSpace(string(raw)) != "https://example.com/x11" {
			t.Fatalf("xdg-open log = (%q, %v)", string(raw), err)
		}

		// RevealFile falls back to xdg-open on parent directory; TrashFile uses XDG Trash;
		// ShareSupport/Share report CapabilityUnsupported / ErrUnsupported.
		sample := filepath.Join(dir, "x11-item.txt")
		if err := os.WriteFile(sample, []byte("x11 trash"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg-data"))

		revealDone := make(chan error, 1)
		h.do(func() {
			if sup := h.p.ShareSupport(w); sup != platform.CapabilityUnsupported {
				revealDone <- fmt.Errorf("ShareSupport = %v, want Unsupported", sup)
				return
			}
			h.p.RevealFile(context.Background(), sample, w, func(err error) { revealDone <- err })
		})
		if err := <-revealDone; err != nil {
			t.Fatalf("X11 RevealFile failed: %v", err)
		}
		if raw, err := os.ReadFile(logFile); err != nil || strings.TrimSpace(string(raw)) != dir {
			t.Fatalf("X11 RevealFile xdg-open log = (%q, %v), want %q", string(raw), err, dir)
		}

		trashDone := make(chan error, 1)
		h.do(func() {
			h.p.TrashFile(context.Background(), sample, w, func(err error) { trashDone <- err })
		})
		if err := <-trashDone; err != nil {
			t.Fatalf("X11 TrashFile failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "xdg-data", "Trash", "files", "x11-item.txt")); err != nil {
			t.Fatalf("X11 trashed file missing: %v", err)
		}

		shareDone := make(chan error, 1)
		h.do(func() {
			h.p.Share(context.Background(), w, platform.ShareData{Clipboard: platform.ClipboardData{Text: "hi"}}, platform.Rect{}, func(err error) {
				shareDone <- err
			})
		})
		if err := <-shareDone; !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("X11 Share err = %v, want ErrUnsupported", err)
		}
	})
}

func TestX11XDNDTransportReadDroppedDataEmptyTextSetsHasText(t *testing.T) {
	uriBytes := []byte("file:///tmp/a\r\n")
	var lastSel, lastTarget, lastProp uint64
	p := &plat{
		dpy:    1,
		helper: 77,
		atoms: atoms{
			selection: 200,
			xdnd: xdndAtoms{
				xdndSelection: 300,
				utf8String:    301,
				textURIList:   302,
			},
		},
		x: &xlibAPI{
			deleteProperty:  func(uintptr, uint64, uint64) int32 { return 0 },
			flush:           func(uintptr) int32 { return 0 },
			free:            func(unsafe.Pointer) int32 { return 0 },
			checkTypedEvent: func(uintptr, int32, *xEvent) int32 { return 0 },
			convertSelection: func(_ uintptr, sel, target, prop, _, _ uint64) int32 {
				lastSel, lastTarget, lastProp = sel, target, prop
				return 0
			},
			checkTypedWindowEvent: func(_ uintptr, _ uint64, typ int32, ev *xEvent) int32 {
				if typ != evSelectionNotify {
					return 0
				}
				n := eventAs[xSelectionEvent](ev)
				n.Type = evSelectionNotify
				n.Selection = lastSel
				n.Target = lastTarget
				n.Property = lastProp
				return 1
			},
			getWindowProperty: func(_ uintptr, _, _ uint64, _, _ int64, _ int32, _ uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32 {
				*actualFormat = 8
				*after = 0
				switch lastTarget {
				case 301:
					*actualType = 301
					*nitems = 0
					*data = nil
				case 302:
					*actualType = 302
					*nitems = uint64(len(uriBytes))
					*data = &uriBytes[0]
				default:
					*actualType = 0
					*nitems = 0
					*data = nil
				}
				return 0
			},
		},
	}
	tr := x11XDNDTransport{w: &window{p: p}}
	got, err := tr.readDroppedData(xdndDropRequest{hasURIList: true, textTarget: 301}, 42)
	if err != nil {
		t.Fatalf("readDroppedData err = %v", err)
	}
	if !got.HasText || got.Text != "" {
		t.Fatalf("readDroppedData empty text = (HasText=%v, Text=%q), want (true, %q)", got.HasText, got.Text, "")
	}
	if !reflect.DeepEqual(got.Files, []string{"/tmp/a"}) {
		t.Fatalf("readDroppedData Files = %v, want [/tmp/a]", got.Files)
	}
}
