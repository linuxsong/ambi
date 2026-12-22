//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

var _ platform.ModalWindow = (*window)(nil)

const xdgForeignExportTimeout = 150 * time.Millisecond

type xdgForeignState struct {
	xdgExporter    uintptr
	xdgExporterID  uint32
	pendingExports map[*xdgForeignExportRequest]struct{}
	activeExports  map[uintptr]*window
}

type xdgForeignExportRequest struct {
	p        *Platform
	w        *window
	exported uintptr
	timer    *time.Timer
	stopCh   chan struct{}
	claimed  atomic.Bool
	onDone   func(linuxdesktop.ParentWindowResult, error)
}

func validateWindowCreationOptions(p *Platform, opts platform.WindowOptions) (*window, error) {
	if opts.Kind > platform.WindowKindUtility {
		return nil, errors.New("wayland: invalid window kind")
	}
	if opts.Modal > platform.WindowModalityApplication {
		return nil, errors.New("wayland: invalid window modality")
	}
	var parent *window
	if opts.Parent != nil {
		pw, ok := opts.Parent.(*window)
		if !ok || pw == nil || pw.p != p || pw.closed || pw.destroyed || pw.surface == 0 || pw.panel != nil {
			return nil, errors.New("wayland: invalid or closed parent window")
		}
		parent = pw
	}
	if opts.Modal == platform.WindowModalityWindow && parent == nil {
		return nil, errors.New("wayland: WindowModalityWindow requires a non-nil Parent")
	}
	return parent, nil
}

func (w *window) attachToParentModel(parent *window) {
	w.parent = parent
	if parent != nil && !slices.Contains(parent.children, w) {
		parent.children = append(parent.children, w)
	}
}

func (w *window) canSendProtocol() bool {
	return w.p != nil && !w.p.skipNativeCleanup() && w.p.client != nil && w.p.client.marshal != nil
}

func (w *window) detachTreeOnClose() {
	if w.parent != nil {
		w.parent.children = slices.DeleteFunc(w.parent.children, func(c *window) bool { return c == w })
		w.parent = nil
	}
	if len(w.children) == 0 {
		return
	}
	skipNative := w.p == nil || w.p.skipNativeCleanup()
	for _, child := range w.children {
		if child == nil {
			continue
		}
		child.parent = nil
		if skipNative {
			child.appliedParent = 0
			continue
		}
		if !child.closed && !child.hidden && child.top != 0 && child.inFlightPresents == 0 {
			child.reconcileParent(true)
		}
	}
	w.children = nil
}

func (w *window) desiredParentToplevel() uintptr {
	if w.closed || w.hidden || w.panel != nil || w.top == 0 {
		return 0
	}
	p := w.parent
	if p == nil || p.closed || p.destroyed || p.hidden || p.panel != nil || p.top == 0 || !p.initialSent {
		return 0
	}
	return p.top
}

func (w *window) reconcileParent(commit bool) {
	if w.closed || w.panel != nil || w.top == 0 || w.inFlightPresents != 0 || !w.canSendProtocol() {
		return
	}
	want := w.desiredParentToplevel()
	if want == w.appliedParent {
		return
	}
	w.p.send(w.top, 1, want) // xdg_toplevel.set_parent
	w.appliedParent = want
	if commit && w.canPureCommitIdle() {
		w.p.send(w.surface, 6)
		w.committedLimits = w.sentLimits
	}
}

func (w *window) reattachVisibleChildren() {
	if len(w.children) == 0 || w.closed || w.hidden || w.top == 0 || !w.initialSent || !w.canSendProtocol() {
		return
	}
	for _, child := range w.children {
		if child == nil || child.closed || child.hidden || child.top == 0 || !child.initialSent {
			continue
		}
		// Reset appliedParent so a freshly mapped parent forces a new set_parent.
		child.appliedParent = 0
		if child.inFlightPresents == 0 {
			child.reconcileParent(true)
		}
	}
}

func (w *window) detachChildrenParentOnUnmap() {
	if len(w.children) == 0 {
		return
	}
	for _, child := range w.children {
		if child == nil || child.closed || child.top == 0 || child.appliedParent == 0 {
			continue
		}
		if child.inFlightPresents != 0 || child.hidden || !child.canSendProtocol() {
			continue
		}
		child.p.send(child.top, 1, 0) // clear before parent toplevel is destroyed
		child.appliedParent = 0
	}
}

// SetModalBlocked implements platform.ModalWindow.
func (w *window) SetModalBlocked(blocked bool) {
	if w.closed || w.panel != nil || w.modalBlocked == blocked {
		return
	}
	syncCursor := w.p != nil && w.p.input != nil && !w.p.skipNativeCleanup()
	if syncCursor {
		w.p.input.flushWindowMotion(w, false)
		if w.closed || w.modalBlocked == blocked || w.p.ffiTripped() {
			return
		}
	}
	w.modalBlocked = blocked
	if blocked {
		w.pressSeat = 0
		w.pressSerial = 0
	}
	if syncCursor {
		for _, s := range w.p.input.seats {
			if s != nil && s.pointed == w {
				s.applyCursor()
			}
		}
	}
}

// ModalAttention implements platform.ModalWindow. Core Wayland has no display
// bell; modality bounce activation is handled via xdg_activation_v1 on the
// blocking child window.
func (w *window) ModalAttention() {}

func (p *Platform) resolvePortalParentWindow(ctx context.Context, parent platform.Window, done func(linuxdesktop.ParentWindowResult, error)) {
	if done == nil {
		return
	}
	if parent == nil {
		done(linuxdesktop.ParentWindowResult{}, nil)
		return
	}
	w, ok := parent.(*window)
	if !ok || w == nil || w.p != p || w.closed || w.destroyed || w.surface == 0 || w.panel != nil {
		done(linuxdesktop.ParentWindowResult{}, errors.New("wayland: invalid or closed parent window"))
		return
	}
	if p.shuttingDown || p.dead || p.quit.Load() || (ctx != nil && ctx.Err() != nil) {
		done(linuxdesktop.ParentWindowResult{}, platform.ErrCanceled)
		return
	}
	if w.hidden || w.top == 0 || !w.initialSent || p.xdgExporter == 0 || p.client == nil || p.client.marshal == nil {
		done(linuxdesktop.ParentWindowResult{}, nil)
		return
	}
	exported := p.create(p.xdgExporter, 1, "zxdg_exported_v2", 0, w.surface)
	if exported == 0 {
		done(linuxdesktop.ParentWindowResult{}, nil)
		return
	}
	entry := &xdgForeignExportRequest{
		p:        p,
		w:        w,
		exported: exported,
		stopCh:   make(chan struct{}),
		onDone:   done,
	}
	if p.pendingExports == nil {
		p.pendingExports = make(map[*xdgForeignExportRequest]struct{})
	}
	p.pendingExports[entry] = struct{}{}
	p.listen(exported, func(op uint32, a []uintptr) {
		if op == 0 {
			entry.finish(nativeString(a[0]), false)
		}
	})
	entry.timer = time.AfterFunc(xdgForeignExportTimeout, func() {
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
	if p.display != 0 && p.client.flush != nil {
		p.client.flush(p.display)
	}
}

func (r *xdgForeignExportRequest) finish(handle string, canceled bool) {
	if !r.claimed.CompareAndSwap(false, true) {
		return
	}
	if r.timer != nil {
		r.timer.Stop()
	}
	close(r.stopCh)
	p := r.p
	if p != nil && p.pendingExports != nil {
		delete(p.pendingExports, r)
	}
	shuttingDown := p != nil && (p.shuttingDown || p.dead || p.quit.Load())
	winGone := r.w == nil || r.w.closed || r.w.destroyed
	if canceled || shuttingDown || winGone {
		r.destroyExported()
		if r.onDone != nil {
			r.onDone(linuxdesktop.ParentWindowResult{}, platform.ErrCanceled)
		}
		return
	}
	portalID := ""
	if !r.w.hidden && r.w.surface != 0 && handle != "" {
		portalID = linuxdesktop.FormatWaylandParentWindow(handle)
	}
	if portalID == "" || p == nil {
		r.destroyExported()
		if r.onDone != nil {
			r.onDone(linuxdesktop.ParentWindowResult{}, nil)
		}
		return
	}
	exported := r.exported
	r.exported = 0
	if p.activeExports == nil {
		p.activeExports = make(map[uintptr]*window)
	}
	p.activeExports[exported] = r.w
	if r.onDone != nil {
		r.onDone(linuxdesktop.ParentWindowResult{
			PortalID: portalID,
			Release: func() {
				// Release runs on the UI thread via linuxdesktop.Services.
				p.releaseExportedHandle(exported)
			},
		}, nil)
	}
}

func (r *xdgForeignExportRequest) destroyExported() {
	if r.p != nil && r.exported != 0 {
		if r.p.skipNativeCleanup() {
			r.p.forget(r.exported)
		} else if r.p.client != nil && r.p.client.marshal != nil {
			r.p.release(r.exported, 0)
			if r.p.display != 0 && r.p.client.flush != nil {
				r.p.client.flush(r.p.display)
			}
		} else {
			r.p.forget(r.exported)
		}
		r.exported = 0
	}
}

func (p *Platform) releaseExportedHandle(exported uintptr) {
	if p == nil || exported == 0 || p.activeExports == nil {
		return
	}
	if _, ok := p.activeExports[exported]; !ok {
		return
	}
	delete(p.activeExports, exported)
	if p.dead || p.skipNativeCleanup() {
		p.forget(exported)
		return
	}
	if p.client != nil && p.client.marshal != nil {
		p.release(exported, 0)
		if p.display != 0 && p.client.flush != nil {
			p.client.flush(p.display)
		}
		return
	}
	p.forget(exported)
}

func (p *Platform) cancelPendingExports() {
	p.cancelWindowExports(nil, true)
}

func (p *Platform) cancelWindowExports(target *window, canceled bool) {
	if p == nil || len(p.pendingExports) == 0 {
		return
	}
	var matching []*xdgForeignExportRequest
	for entry := range p.pendingExports {
		if target == nil || entry.w == target {
			matching = append(matching, entry)
		}
	}
	for _, entry := range matching {
		entry.finish("", canceled)
	}
}

func (p *Platform) releaseWindowActiveExports(target *window) {
	if p == nil || len(p.activeExports) == 0 {
		return
	}
	var matching []uintptr
	for exported, win := range p.activeExports {
		if target == nil || win == target {
			matching = append(matching, exported)
		}
	}
	for _, exported := range matching {
		p.releaseExportedHandle(exported)
	}
}

func (p *Platform) releaseAllActiveExports() {
	p.releaseWindowActiveExports(nil)
}
