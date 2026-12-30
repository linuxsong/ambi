//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// Input method lifecycle.
//
// When the input method server goes away (crash, `ibus restart`, ...), Xlib
// notices the DestroyNotify of the server window inside XFilterEvent and
// frees the XIM and every XIC created from it on its own. The platform hears
// about that only through XNDestroyCallback, and must never use those
// handles again. It then falls back to whatever input method opens (usually
// Xlib's built-in compose method) and waits for the configured server
// (XMODIFIERS) through an instantiate callback, which also covers a server
// that starts after the application. When it appears, the input method and
// the input contexts of all windows are reopened.

// imTraceOn enables imTrace (AMBI_X11_IME_TRACE=1).
var imTraceOn = os.Getenv("AMBI_X11_IME_TRACE") == "1"

// imTrace logs input method activity (styles, contexts, spot, preedit,
// commits, resets) to stderr when AMBI_X11_IME_TRACE=1. It is for
// diagnosing input methods in the field and is what the real input method
// tests (e2e/ime) read, since the composition is not part of the Agent
// tree.
func imTrace(format string, args ...any) {
	if imTraceOn {
		fmt.Fprintf(os.Stderr, "ambi-x11-ime: "+format+"\n", args...)
	}
}

// imStallAfter is how long a request waiting for the input method server
// may take before imCall wakes the server.
const imStallAfter = 300 * time.Millisecond

// imWaker holds the X connection that wakes stalled input method servers.
var imWaker struct {
	sync.Mutex
	dpy  uintptr
	atom uint64
	root uint64
}

// imCall runs fn, which waits for the input method server's reply
// (XOpenIM, XCreateIC, XSetICValues, XmbResetIC, XSetICFocus, ...), on the
// UI thread. fcitx5 5.1 was seen leaving such a request unread until some
// other X event reached it, so the UI thread froze inside Xlib until the
// user happened to cause one. While fn takes longer than imStallAfter, a
// goroutine changes a property on the root window from its own connection,
// every imStallAfter: the PropertyNotify wakes the server, which then
// answers. Servers that are just slow get harmless notifications.
func (p *plat) imCall(what string, fn func()) {
	done := make(chan struct{})
	go p.imStallWatch(what, done)
	fn()
	close(done)
}

func (p *plat) imStallWatch(what string, done chan struct{}) {
	t := time.NewTimer(imStallAfter)
	defer t.Stop()
	start := time.Now()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		imTrace("stall: %s waiting %v, waking the input method", what, time.Since(start).Round(time.Millisecond))
		p.wakeIM(done)
		t.Reset(imStallAfter)
	}
}

// wakeIM changes the _AMBI_XIM_WAKE property of the root window.
func (p *plat) wakeIM(done <-chan struct{}) {
	w := &imWaker
	w.Lock()
	defer w.Unlock()
	// The timer may have fired before stopIM closed the waking connection.
	select {
	case <-done:
		return
	default:
	}
	x := p.x
	if w.dpy == 0 {
		if w.dpy = x.openDisplay(0); w.dpy == 0 {
			return
		}
		w.atom = x.internAtom(w.dpy, "_AMBI_XIM_WAKE", 0)
		w.root = x.rootWindow(w.dpy, x.defaultScreen(w.dpy))
	}
	b := byte('1')
	x.changeProperty(w.dpy, w.root, w.atom, xaString, 8, propModeReplace, &b, 1)
	x.flush(w.dpy)
}

// closeIMWaker closes the waking connection (after the input method).
func (p *plat) closeIMWaker() {
	w := &imWaker
	w.Lock()
	defer w.Unlock()
	if w.dpy != 0 {
		p.x.closeDisplay(w.dpy)
		w.dpy = 0
	}
}

// ximCallback is XIMCallback.
type ximCallback struct{ clientData, callback uintptr }

var (
	imCallbacksOnce sync.Once
	imDestroyed     ximCallback // XNDestroyCallback value; package-level so it stays put
	imInstantiateCB uintptr

	// imPlats maps Display* to its platform for the callbacks, which run on
	// that platform's UI thread from inside Xlib calls.
	imPlatsMu sync.Mutex
	imPlats   = map[uintptr]*plat{}
)

// imCallbacks creates the two C callbacks once per process (purego
// callbacks are never freed).
func imCallbacks() {
	imCallbacksOnce.Do(func() {
		imDestroyed.callback = purego.NewCallback(func(im, _, _ uintptr) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			if p := imPlatform(func(p *plat) bool { return p.im == im }); p != nil {
				p.imLost()
			}
		})
		imInstantiateCB = purego.NewCallback(func(dpy, _, _ uintptr) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			if p := imPlatform(func(p *plat) bool { return p.dpy == dpy }); p != nil && (p.im == 0 || !p.imPreferred) {
				p.imReopen = true
			}
		})
	})
}

func imPlatform(match func(*plat) bool) *plat {
	imPlatsMu.Lock()
	defer imPlatsMu.Unlock()
	for _, p := range imPlats {
		if match(p) {
			return p
		}
	}
	return nil
}

// startIM opens the input method and starts watching for the configured
// server.
func (p *plat) startIM() {
	if p.x.supportsLocale() == 0 {
		return
	}
	imCallbacks()
	imPlatsMu.Lock()
	imPlats[p.dpy] = p
	imPlatsMu.Unlock()
	p.openIM()
	// Xlib matches the callback against the locale modifiers in effect,
	// which openIM leaves at the configured ones. The callback may run
	// right away; it is a no-op while the configured method is open.
	p.imWatch = p.x.registerIMWatch(p.dpy, 0, 0, 0, imInstantiateCB, 0) != 0
}

// forgetIMPlatform removes p from the process-wide IM callback dispatch table.
func (p *plat) forgetIMPlatform() {
	if p == nil || p.dpy == 0 {
		return
	}
	imPlatsMu.Lock()
	if imPlats[p.dpy] == p {
		delete(imPlats, p.dpy)
	}
	imPlatsMu.Unlock()
}

// stopIM closes the input method; windows have released their contexts.
func (p *plat) stopIM() {
	if p.imWatch {
		p.x.setLocaleModifiers("")
		p.x.unregisterIMWatch(p.dpy, 0, 0, 0, imInstantiateCB, 0)
		p.imWatch = false
	}
	if p.im != 0 {
		p.imCall("close", func() { p.x.closeIM(p.im) })
		p.im = 0
	}
	p.closeIMWaker()
	p.forgetIMPlatform()
	if p.spot != nil {
		p.x.cfree(p.spot)
		p.spot = nil
	}
}

// openIM connects to the input method named by XMODIFIERS, falling back to
// Xlib's built-in (compose-only) method. Without an IM, keys are decoded
// with XLookupString.
func (p *plat) openIM() {
	for i, mods := range []string{"", "@im=local", "@im="} {
		p.x.setLocaleModifiers(mods)
		p.imCall("open", func() { p.im = p.x.openIM(p.dpy, 0, 0, 0) })
		if p.im != 0 {
			p.imPreferred = i == 0
			break
		}
	}
	// Restore the configured modifiers: the instantiate callback probes
	// for the server with them.
	p.x.setLocaleModifiers("")
	if p.im == 0 {
		imTrace("open: no input method")
		return
	}
	if p.spot == nil {
		p.spot = p.x.malloc(unsafe.Sizeof(xPoint{}))
	}
	p.imCall("open", func() {
		p.chooseIMStyle()
		p.x.setIMValues(p.im, cPtr(xnDestroyCallback), unsafe.Pointer(&imDestroyed), 0)
	})
	imTrace("open: preferred=%v style=%s", p.imPreferred, styleName(p.imStyle))
}

func (p *plat) captureIMResetPreedits() {
	for _, w := range p.order {
		w.captureIMResetPreedit()
	}
}

// flushIMResetPreedits queues and delivers at most one empty PreeditEvent
// per window whose active composition was cleared by imLost/reopenIM, using
// each window's post-reopen textTargetRev (D4679).
func (p *plat) flushIMResetPreedits() {
	for _, w := range p.order {
		sess := w.imResetClearSession
		w.imResetClearSession = 0
		if sess == 0 || w.textSession != sess || !w.preeditSessionActive() {
			continue
		}
		w.preedit = nil
		w.preeditCaret = 0
		w.preeditDirty = true
		w.preeditFromXIM = false
		w.preeditSession = sess
		w.preeditRev = w.textTargetRev
	}
	p.deliverPreedit()
}

// imLost runs from XNDestroyCallback: Xlib is about to free the input
// method and all of its contexts. Snapshot active compositions and forget
// the handles here; reopenIM recreates contexts and delivers one empty
// PreeditEvent barrier once done.
func (p *plat) imLost() {
	imTrace("lost")
	p.im, p.imPreferred, p.imReopen = 0, false, true
	p.captureIMResetPreedits()
	for _, w := range p.order {
		w.textTargetRev++
		w.ic, w.icFocused, w.spotValid = 0, false, false
	}
}

// reopenIM replaces the input method (after imLost, or when the configured
// server became available) and recreates the input contexts of all windows
// with their focus and spot.
func (p *plat) reopenIM() {
	if p.ffiTripped() {
		return
	}
	p.imReopen = false
	p.captureIMResetPreedits()
	for _, w := range slices.Clone(p.order) {
		if p.ffiTripped() {
			return
		}
		if !w.closed {
			w.destroyIC()
		}
		if p.ffiTripped() {
			return
		}
	}
	if p.im != 0 {
		p.imCall("close", func() { p.x.closeIM(p.im) })
		p.im = 0
		if p.ffiTripped() {
			return
		}
	}
	p.openIM()
	if p.ffiTripped() {
		return
	}
	for _, w := range slices.Clone(p.order) {
		if p.ffiTripped() {
			return
		}
		if !w.closed {
			w.createIC()
		}
		if p.ffiTripped() {
			return
		}
	}
	p.flushIMResetPreedits()
}
