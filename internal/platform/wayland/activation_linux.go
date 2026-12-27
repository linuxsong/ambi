//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

var startupActivationToken atomic.Pointer[string]

// PeekStartupActivationToken lets single-instance negotiation prepare a
// secondary payload without consuming the primary's first-present token.
func PeekStartupActivationToken() string {
	if token := startupActivationToken.Load(); token != nil {
		return *token
	}
	return ""
}

// TakeStartupActivationToken returns and clears the startup XDG activation
// token captured at package initialization.
func TakeStartupActivationToken() string {
	if token := startupActivationToken.Swap(nil); token != nil {
		return *token
	}
	return ""
}

func init() {
	// Consume the environment before app code can launch a child process.
	if token, ok := os.LookupEnv("XDG_ACTIVATION_TOKEN"); ok {
		_ = os.Unsetenv("XDG_ACTIVATION_TOKEN")
		if token != "" {
			startupActivationToken.Store(&token)
		}
	}
}

type activationState struct {
	activationManager uintptr
	trayToken         string
	externalToken     string
	pendingExternal   map[*externalActivationRequest]struct{}
}

type externalActivationRequest struct {
	p       *Platform
	ctx     context.Context
	req     uintptr
	timer   *time.Timer
	stopCh  chan struct{}
	claimed atomic.Bool
	onDone  func(token string, canceled bool)
}

func (r *externalActivationRequest) finish(token string, canceled bool) {
	if !r.claimed.CompareAndSwap(false, true) {
		return
	}
	if (r.p != nil && r.p.isQuitting()) || (r.ctx != nil && r.ctx.Err() != nil) {
		token = ""
		canceled = true
	}
	if r.timer != nil {
		r.timer.Stop()
	}
	close(r.stopCh)
	if r.p != nil && r.req != 0 {
		r.p.release(r.req, 4)
		r.req = 0
	}
	if r.onDone != nil {
		r.onDone(token, canceled)
	}
	if r.p != nil && r.p.pendingExternal != nil {
		delete(r.p.pendingExternal, r)
	}
}

type windowActivation struct {
	activationRequest uintptr
	pendingActivation string
}

func (w *window) requestActivation() {
	p := w.p
	if p.activationManager == 0 || w.closed {
		return
	}
	w.cancelActivation()
	if p.trayToken != "" {
		token := p.trayToken
		p.trayToken = ""
		w.offerActivation(token)
		return
	}
	if p.externalToken != "" {
		token := p.externalToken
		p.externalToken = ""
		w.offerActivation(token)
		return
	}
	req := p.create(p.activationManager, 1, "xdg_activation_token_v1", 0)
	if req == 0 {
		return
	}
	w.activationRequest = req
	p.listen(req, func(_ uint32, a []uintptr) {
		token := nativeString(a[0])
		w.cancelActivation()
		w.offerActivation(token)
	})
	var recent, focused *inputSeat
	for _, seat := range p.input.seats {
		if seat.serial.order != 0 && (recent == nil || seat.serial.order > recent.serial.order) {
			recent = seat
		}
		if seat.focused != nil && !seat.focused.hidden && !seat.focused.closed &&
			(focused == nil || seat.serial.order > focused.serial.order) {
			focused = seat
		}
	}
	if recent != nil {
		p.send(req, 0, uintptr(recent.serial.value), recent.proxy)
	}
	if focused != nil {
		p.send(req, 2, focused.focused.surface)
	} else if recent != nil && recent.serial.window != nil && !recent.serial.window.hidden && !recent.serial.window.closed && recent.serial.window.surface != 0 {
		p.send(req, 2, recent.serial.window.surface)
	}
	p.send(req, 3)
}

func (w *window) offerActivation(token string) {
	if token == "" || strings.IndexByte(token, 0) >= 0 || w.closed || w.hidden {
		return
	}
	if !w.hasBuffer {
		w.pendingActivation = token
		return
	}
	w.p.sendString(w.p.activationManager, 2, token, w.surface)
}

func (w *window) afterInitialPresent() {
	p := w.p
	if p.activationManager == 0 || (w.pendingActivation == "" && startupActivationToken.Load() == nil) {
		return
	}
	p.Post(func() {
		if w.closed || w.hidden || !w.hasBuffer {
			return
		}
		w.offerActivation(TakeStartupActivationToken())
		token := w.pendingActivation
		w.pendingActivation = ""
		w.offerActivation(token)
	})
}

func (w *window) cancelActivation() {
	if w.activationRequest != 0 {
		w.p.release(w.activationRequest, 4)
	}
	w.activationRequest = 0
	w.pendingActivation = ""
}

const externalActivationTokenTimeout = 150 * time.Millisecond

// requestExternalActivationToken asynchronously acquires a single-use
// xdg_activation_token_v1 token on the UI thread with a short timeout fallback
// so outbound launches never stall if a compositor omits or delays done().
// Every in-flight request is tracked on Platform and canceled on shutdown so
// context-watcher goroutines never leak after the Post queue clears.
func (p *Platform) requestExternalActivationToken(ctx context.Context, from platform.Window, done func(token string, canceled bool)) {
	if p.isQuitting() {
		done("", true)
		return
	}
	if ctx != nil && ctx.Err() != nil {
		done("", true)
		return
	}
	if p.activationManager == 0 || p.client == nil || p.client.marshal == nil {
		done("", false)
		return
	}
	req := p.create(p.activationManager, 1, "xdg_activation_token_v1", 0)
	if req == 0 {
		done("", false)
		return
	}
	entry := &externalActivationRequest{
		p:      p,
		ctx:    ctx,
		req:    req,
		stopCh: make(chan struct{}),
		onDone: done,
	}
	if p.pendingExternal == nil {
		p.pendingExternal = make(map[*externalActivationRequest]struct{})
	}
	p.pendingExternal[entry] = struct{}{}
	p.listen(req, func(op uint32, a []uintptr) {
		if op == 0 {
			entry.finish(nativeString(a[0]), false)
		}
	})
	entry.timer = time.AfterFunc(externalActivationTokenTimeout, func() {
		p.Post(func() { entry.finish("", false) })
	})
	if ctx != nil && ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				p.Post(func() { entry.finish("", true) })
			case <-entry.stopCh:
			}
		}()
	}

	var recent, focused *inputSeat
	if p.input != nil {
		for _, seat := range p.input.seats {
			if seat.serial.order != 0 && (recent == nil || seat.serial.order > recent.serial.order) {
				recent = seat
			}
			if seat.focused != nil && !seat.focused.hidden && !seat.focused.closed &&
				(focused == nil || seat.serial.order > focused.serial.order) {
				focused = seat
			}
		}
	}
	if recent != nil {
		p.send(req, 0, uintptr(recent.serial.value), recent.proxy)
	}
	if p.identity.ID != "" {
		p.sendString(req, 1, p.identity.ID)
	}
	if w, ok := from.(*window); ok && w != nil && !w.closed && w.surface != 0 {
		p.send(req, 2, w.surface)
	} else if focused != nil && focused.focused != nil && focused.focused.surface != 0 {
		p.send(req, 2, focused.focused.surface)
	} else if recent != nil && recent.serial.window != nil && !recent.serial.window.hidden && !recent.serial.window.closed && recent.serial.window.surface != 0 {
		p.send(req, 2, recent.serial.window.surface)
	}
	p.send(req, 3)
	p.flushDisplay()
}

func (p *Platform) cancelPendingExternalActivations() {
	if len(p.pendingExternal) == 0 {
		return
	}
	pending := make([]*externalActivationRequest, 0, len(p.pendingExternal))
	for entry := range p.pendingExternal {
		pending = append(pending, entry)
	}
	for _, entry := range pending {
		entry.finish("", true)
	}
}

type waylandTray struct {
	platform.Tray
	p                   *Platform
	panel               *trayPanel
	suppressToggleUntil time.Time
	closed              bool
}

func (t *waylandTray) Close() {
	if t.closed {
		return
	}
	t.closed = true
	relinkPanel(t, nil)
	t.Tray.Close()
}

func (t *waylandTray) livePanel() *trayPanel {
	if t == nil || t.panel == nil {
		return nil
	}
	if t.panel.owner != t {
		t.panel = nil
		return nil
	}
	return t.panel
}

func (t *waylandTray) setPanel(tp *trayPanel) {
	relinkPanel(t, tp)
}

func (t *waylandTray) clearSuppressToggle() {
	t.suppressToggleUntil = time.Time{}
}

func (t *waylandTray) armSuppressToggle(d time.Duration) {
	if d <= 0 {
		return
	}
	until := time.Now().Add(d)
	// Ensure consecutive arms on different seats produce strictly distinct
	// timestamps so an older seat's enter() cannot clear a newer dismissal.
	if !t.suppressToggleUntil.IsZero() && !until.After(t.suppressToggleUntil) {
		until = t.suppressToggleUntil.Add(time.Nanosecond)
	}
	t.suppressToggleUntil = until
}

func (t *waylandTray) shouldSuppressToggle(now time.Time) bool {
	if t.suppressToggleUntil.IsZero() {
		return false
	}
	until := t.suppressToggleUntil
	t.clearSuppressToggle()
	p := t.livePanel()
	hidden := p == nil || p.hidden
	return shouldConsumeWaylandSuppressToggle(now, until, hidden)
}

type activationTrayHandler struct {
	platform.TrayHandler
	p    *Platform
	tray *waylandTray
}

// WithXdgActivationToken scopes a host token to the activation or menu
// callback that owns it. A window can consume it once within that call.
func (h *activationTrayHandler) WithXdgActivationToken(token string, call func()) {
	h.p.trayToken = token
	defer func() { h.p.trayToken = "" }()
	call()
}

func (p *Platform) OfferActivationToken(token string) {
	if token == "" || strings.IndexByte(token, 0) >= 0 {
		return
	}
	p.externalToken = token
}

func (h *activationTrayHandler) Activated() {
	if h.tray != nil && h.tray.shouldSuppressToggle(time.Now()) {
		return
	}
	h.TrayHandler.Activated()
}

func (h *activationTrayHandler) ActivatedAtPoint(x, y int32) {
	if h.tray != nil && h.tray.shouldSuppressToggle(time.Now()) {
		return
	}
	if ah, ok := h.TrayHandler.(platform.TrayAnchorHandler); ok {
		var anchor platform.TrayAnchor
		if x != 0 || y != 0 {
			anchor = platform.TrayAnchor{HasPoint: true, X: float32(x), Y: float32(y)}
		}
		ah.ActivatedAt(anchor)
		return
	}
	h.TrayHandler.Activated()
}

func (h *activationTrayHandler) MenuOpening() {
	if h.tray != nil {
		h.tray.clearSuppressToggle()
	}
	if mo, ok := h.TrayHandler.(platform.TrayMenuOpeningHandler); ok {
		mo.MenuOpening()
	}
}

func (p *Platform) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	if p.isQuitting() {
		return nil, errors.New("wayland: NewTray called when platform stopped")
	}
	wt := &waylandTray{p: p}
	wrapped := &activationTrayHandler{TrayHandler: h, p: p, tray: wt}
	inner, err := p.Services.NewTray(spec, wrapped)
	if err != nil {
		return nil, err
	}
	wt.Tray = inner
	return wt, nil
}
