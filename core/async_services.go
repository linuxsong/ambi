package core

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
)

// CapabilitySupport describes how an optional host OS capability behaves in the
// active runtime environment (ADR-077, ADR-083).
type CapabilitySupport uint8

const (
	// CapabilitySupported indicates the capability is supported natively.
	CapabilitySupported CapabilitySupport = iota
	// CapabilityUnsupported indicates the capability is not supported on this platform.
	CapabilityUnsupported
	// CapabilityRequiresPackage indicates the capability requires a packaged
	// application identity (such as a macOS .app bundle or Windows AUMID).
	CapabilityRequiresPackage
)

func fromPlatformCapabilitySupport(c platform.CapabilitySupport) CapabilitySupport {
	switch c {
	case platform.CapabilitySupported:
		return CapabilitySupported
	case platform.CapabilityRequiresPackage:
		return CapabilityRequiresPackage
	default:
		return CapabilityUnsupported
	}
}

type openedTargetFile struct {
	path     string
	name     string
	mimeType string
	data     []byte
}

type openedTargetRecord struct {
	kind    string
	url     string
	path    string
	text    string
	hasText bool
	html    string
	image   image.Image
	urls    []string
	files   []openedTargetFile
}

type headlessAsyncStub struct {
	shareSupport   CapabilitySupport
	openedTargets  []openedTargetRecord
	activeNotifs   []notificationRecord
	permStatus     map[PermissionKind]PermissionStatus
	permRequest    map[PermissionKind]PermissionStatus
	settingsOpened []PermissionKind
}

func (h *headlessAsyncStub) recordOpenedTarget(rec openedTargetRecord) {
	h.openedTargets = append(h.openedTargets, rec)
}

func (h *headlessAsyncStub) clearOpenedTargets() {
	h.openedTargets = nil
}

func (h *headlessAsyncStub) hasNotification(id string) bool {
	for i := range h.activeNotifs {
		if h.activeNotifs[i].id == id {
			return true
		}
	}
	return false
}

func (h *headlessAsyncStub) upsertNotification(rec notificationRecord) {
	for i := range h.activeNotifs {
		if h.activeNotifs[i].id == rec.id {
			h.activeNotifs[i] = rec
			return
		}
	}
	h.activeNotifs = append(h.activeNotifs, rec)
}

func (h *headlessAsyncStub) removeNotification(id string) {
	h.activeNotifs = slices.DeleteFunc(h.activeNotifs, func(r notificationRecord) bool {
		return r.id == id
	})
}

func (h *headlessAsyncStub) clearNotifications() {
	h.activeNotifs = nil
}

func (h *headlessAsyncStub) permissionStatus(kind PermissionKind) PermissionStatus {
	if st, ok := h.permStatus[kind]; ok {
		return st
	}
	return PermissionUnsupported
}

func (h *headlessAsyncStub) permissionRequestResult(kind PermissionKind) PermissionStatus {
	if st, ok := h.permRequest[kind]; ok {
		return st
	}
	return PermissionUnsupported
}

func (h *headlessAsyncStub) setPermissionStatus(kind PermissionKind, status PermissionStatus) {
	h.permStatus[kind] = status
}

func (h *headlessAsyncStub) setPermissionRequestResult(kind PermissionKind, status PermissionStatus) {
	h.permRequest[kind] = status
}

func (h *headlessAsyncStub) recordPermissionSettingsOpened(kind PermissionKind) {
	h.settingsOpened = append(h.settingsOpened, kind)
}

type appSystemOps struct {
	identity      AppIdentity
	lastInputWin  *Window
	pendingOps    atomic.Int64
	inflight      map[*sysAsyncOp]struct{}
	act           appActivationState
	notif         appNotificationState
	headlessAsync *headlessAsyncStub
}

func (s *appSystemOps) ensureHeadlessAsync() *headlessAsyncStub {
	if s.headlessAsync == nil {
		s.headlessAsync = &headlessAsyncStub{
			permStatus:  map[PermissionKind]PermissionStatus{PermissionNotifications: PermissionGranted},
			permRequest: map[PermissionKind]PermissionStatus{PermissionNotifications: PermissionGranted},
		}
	}
	return s.headlessAsync
}

func (a *App) ensureSysOps() *appSystemOps {
	if s := a.sysOps.Load(); s != nil {
		return s
	}
	a.postMu.Lock()
	defer a.postMu.Unlock()
	s := a.sysOps.Load()
	if s == nil {
		s = &appSystemOps{}
		a.sysOps.Store(s)
	}
	return s
}

func normalizeCallerCtx(ctx, fallback context.Context) context.Context {
	if ctx == nil {
		return fallback
	}
	return ctx
}

func combineContext(winCtx, callerCtx context.Context) (context.Context, context.CancelFunc) {
	if callerCtx == winCtx {
		return context.WithCancel(winCtx)
	}
	reqCtx, cancel := context.WithCancel(callerCtx)
	stop := context.AfterFunc(winCtx, cancel)
	return reqCtx, func() {
		stop()
		cancel()
	}
}

type cxAsyncScope struct {
	app         *App
	win         *Window
	slot        *componentSlot
	ownerNodeID NodeID
	ctx         context.Context
}

func isLiveAsyncCx(cx *Cx, app *App) bool {
	return cx != nil && cx.offline == nil && app != nil && !app.isVerifyReadOnly() && app.canAcceptWindow()
}

// resolveLiveAsyncCx centralizes the live-component async entry guard across all
// Cx.* async methods, preventing duplicated compound bare guards.
func resolveLiveAsyncCx(cx *Cx, ctx context.Context, opName string) (cxAsyncScope, bool) {
	if cx.guardExpired(opName) {
		return cxAsyncScope{}, false
	}
	app, p := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, p, opName)
	if !isLiveAsyncCx(cx, app) || cx.win == nil || cx.win.isAsyncUnavailable() {
		return cxAsyncScope{}, false
	}
	ownerNodeID, slot, ok := resolveAsyncOwner(cx, cx.win)
	if !ok {
		return cxAsyncScope{}, false
	}
	return cxAsyncScope{
		app:         app,
		win:         cx.win,
		slot:        slot,
		ownerNodeID: ownerNodeID,
		ctx:         normalizeCallerCtx(ctx, cx.WindowContext()),
	}, true
}

type opLease struct {
	sys      *appSystemOps
	app      *App
	released atomic.Bool
}

func (l *opLease) init(s *appSystemOps, a *App) {
	l.sys = s
	l.app = a
	l.released.Store(false)
	s.pendingOps.Add(1)
}

func (s *appSystemOps) acquireLease(a *App) *opLease {
	l := &opLease{}
	l.init(s, a)
	return l
}

func (l *opLease) release() {
	if l.released.CompareAndSwap(false, true) {
		l.sys.pendingOps.Add(-1)
		l.app.signalExtWake()
	}
}

// postWithLease is used ONLY for op-less validation failures (failValidationAsync),
// which have no sysAsyncOp state. requestCancelOnUI uses postExternalIfAliveAndCondWithDrop
// directly to merge CAS(Active -> CancelQueued) and enqueue under one postMu lock.
func (a *App) postWithLease(s *appSystemOps, win *Window, fn func()) {
	wl := s.acquireLease(a)
	if !a.postExternalIfAliveAndCondWithDrop(win, nil, func() {
		defer wl.release()
		fn()
	}, wl.release) {
		wl.release()
	}
}

// postOpCompletionWithExistingLease is the single op-aware completion posting
// pipeline for all background workers and platform callbacks. Under a.postMu,
// it atomically verifies lifeState == appAlive, window liveness (for op.isCx),
// and op.state == sysOpActive before enqueuing; otherwise it rejects without
// enqueueing and synchronously releases wl.
// For op.isCx == true, win = op.win is attached to extPostItem so
// closeWindowExternalPosts(w) automatically extracts any pre-close queued
// completion and triggers onDrop = wl.release().
// For op.isCx == false (e.g. Window.Share needing post-close async ErrCanceled),
// win = nil is passed.
func (a *App) postOpCompletionWithExistingLease(wl *opLease, op *sysAsyncOp, fn func()) {
	var win *Window
	if op.isCx {
		win = op.win
	}
	if !a.postExternalIfAliveAndCondWithDrop(win, func() bool {
		return sysOpState(op.state.Load()) == sysOpActive
	}, func() {
		defer wl.release()
		fn()
	}, wl.release) {
		wl.release()
	}
}

func (a *App) postOpCompletionWithLease(s *appSystemOps, op *sysAsyncOp, fn func()) {
	a.postOpCompletionWithExistingLease(s.acquireLease(a), op, fn)
}

func wrapAppErrDone(done func(error)) func(*Cx, error) {
	if done == nil {
		return nil
	}
	return func(_ *Cx, err error) {
		done(err)
	}
}

type failValidationSpec struct {
	win         *Window
	slot        *componentSlot
	ownerNodeID NodeID
	isCx        bool
	err         error
	deliverUI   func(cx *Cx, err error)
}

func (a *App) failValidationAsync(s *appSystemOps, spec failValidationSpec) {
	var win *Window
	if spec.isCx {
		win = spec.win
	}
	a.postWithLease(s, win, func() {
		if !a.canAcceptWindow() {
			return
		}
		var cbCx *Cx
		if spec.isCx {
			var ok bool
			cbCx, ok = spec.win.buildAsyncCallbackCx(spec.slot, spec.ownerNodeID)
			if !ok {
				return
			}
		}
		if spec.deliverUI != nil {
			spec.deliverUI(cbCx, spec.err)
			return
		}
		if !errors.Is(spec.err, ErrCanceled) {
			a.recordAsyncServiceError(spec.err)
		}
	})
}

type sysOpState uint32

const (
	sysOpActive       sysOpState = iota // in-flight; neither cancel-queued nor settled
	sysOpCancelQueued                   // exactly one ErrCanceled settlement has been claimed & posted
	sysOpSettled                        // terminal; settled on UI thread (monotonic)
)

type sysCancelReason uint8

const (
	sysCancelReasonContext sysCancelReason = iota
	sysCancelReasonWindowClosed
	sysCancelReasonSuperseded
	sysCancelReasonNotificationDismissed
)

type sysAsyncOpSpec struct {
	app              *App
	win              *Window
	slot             *componentSlot
	ownerNodeID      NodeID
	isCx             bool
	allowEarlyCancel bool
	callerCtx        context.Context
	onSettledUI      func()
	deliverUI        func(cx *Cx, err error)
}

type sysAsyncOp struct {
	app               *App
	win               *Window
	slot              *componentSlot
	ownerNodeID       NodeID
	isCx              bool
	allowEarlyCancel  bool
	ctx               context.Context
	cancel            context.CancelFunc
	stopWatchMu       sync.Mutex
	stopWatch         func() bool
	state             atomic.Uint32
	lease             opLease
	onSettledUI       func()
	commitOnSuccessUI func()
	deliverUI         func(cx *Cx, err error)
}

func (op *sysAsyncOp) isSettled() bool {
	return sysOpState(op.state.Load()) == sysOpSettled
}

func newSysAsyncOp(s *appSystemOps, spec sysAsyncOpSpec) *sysAsyncOp {
	var opCtx context.Context
	var opCancel context.CancelFunc
	if spec.win != nil {
		opCtx, opCancel = combineContext(spec.win.Context(), spec.callerCtx)
	} else {
		opCtx, opCancel = context.WithCancel(spec.callerCtx)
	}
	op := &sysAsyncOp{
		app:              spec.app,
		win:              spec.win,
		slot:             spec.slot,
		ownerNodeID:      spec.ownerNodeID,
		isCx:             spec.isCx,
		allowEarlyCancel: spec.allowEarlyCancel,
		ctx:              opCtx,
		cancel:           opCancel,
		onSettledUI:      spec.onSettledUI,
		deliverUI:        spec.deliverUI,
	}
	op.lease.init(s, spec.app)
	if s.inflight == nil {
		s.inflight = make(map[*sysAsyncOp]struct{})
	}
	s.inflight[op] = struct{}{}
	op.armCtxWatch()
	return op
}

// requestCancelOnUI is the single cancellation pipeline shared by all triggers.
// It reuses postExternalIfAliveAndCondWithDrop so app/window liveness check,
// CAS(sysOpActive -> sysOpCancelQueued), and enqueue happen atomically under a
// single op.app.postMu critical section.
func (op *sysAsyncOp) requestCancelOnUI(reason sysCancelReason) {
	if reason != sysCancelReasonContext {
		op.stopCtxWatch()
		op.cancel()
	}
	s := op.app.sysOps.Load()
	wl := s.acquireLease(op.app)
	var win *Window
	if op.isCx {
		win = op.win
	}
	if !op.app.postExternalIfAliveAndCondWithDrop(win, func() bool {
		return op.state.CompareAndSwap(uint32(sysOpActive), uint32(sysOpCancelQueued))
	}, func() {
		defer wl.release()
		op.finishOnUI(ErrCanceled)
	}, wl.release) {
		wl.release()
	}
}

// armCtxWatch holds op.stopWatchMu symmetrically with stopCtxWatch.
// context.AfterFunc runs its callback in a new goroutine and never invokes it
// synchronously, so holding stopWatchMu here cannot deadlock.
func (op *sysAsyncOp) armCtxWatch() {
	if !op.allowEarlyCancel {
		return
	}
	op.stopWatchMu.Lock()
	op.stopWatch = context.AfterFunc(op.ctx, func() {
		op.requestCancelOnUI(sysCancelReasonContext)
	})
	op.stopWatchMu.Unlock()
}

func (op *sysAsyncOp) stopCtxWatch() {
	op.stopWatchMu.Lock()
	stop := op.stopWatch
	op.stopWatch = nil
	op.stopWatchMu.Unlock()
	if stop != nil {
		stop()
	}
}

func (op *sysAsyncOp) settleOnUI(deliver bool, err error) {
	op.app.postMu.Lock()
	prev := sysOpState(op.state.Swap(uint32(sysOpSettled)))
	op.app.postMu.Unlock()
	if prev == sysOpSettled {
		return
	}
	defer op.lease.release()

	finalErr := err
	if deliver && op.allowEarlyCancel && op.ctx.Err() != nil {
		finalErr = ErrCanceled
	}
	delete(op.app.sysOps.Load().inflight, op)
	op.stopCtxWatch()
	op.cancel()
	if op.onSettledUI != nil {
		op.onSettledUI()
	}
	if !deliver || !op.app.canAcceptWindow() {
		return
	}
	var cbCx *Cx
	if op.isCx {
		var ok bool
		cbCx, ok = op.win.buildAsyncCallbackCx(op.slot, op.ownerNodeID)
		if !ok {
			return
		}
	}
	if finalErr == nil && op.commitOnSuccessUI != nil {
		op.commitOnSuccessUI()
	}
	if op.deliverUI != nil {
		op.deliverUI(cbCx, finalErr)
		return
	}
	if finalErr != nil && !errors.Is(finalErr, ErrCanceled) {
		op.app.recordAsyncServiceError(finalErr)
	}
}

func (op *sysAsyncOp) finishOnUI(err error) { op.settleOnUI(true, err) }
func (op *sysAsyncOp) abortLifecycle()      { op.settleOnUI(false, nil) }

func (op *sysAsyncOp) wrapPlatformDone(s *appSystemOps) func(error) {
	var once atomic.Bool
	return func(err error) {
		if !once.CompareAndSwap(false, true) || op.isSettled() {
			return
		}
		op.app.postOpCompletionWithLease(s, op, func() {
			op.finishOnUI(err)
		})
	}
}

type boundedContextWriter struct {
	ctx   context.Context
	buf   bytes.Buffer
	limit int
}

func (w *boundedContextWriter) Write(p []byte) (int, error) {
	if w.ctx.Err() != nil {
		return 0, ErrCanceled
	}
	if w.buf.Len()+len(p) > w.limit {
		return 0, ErrDataTooLarge
	}
	return w.buf.Write(p)
}

func encodeFrozenPNGContext(ctx context.Context, img image.Image, maxBytes int) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ErrCanceled
	}
	w := boundedContextWriter{ctx: ctx, limit: maxBytes}
	if err := png.Encode(&w, img); err != nil {
		if ctx.Err() != nil {
			return nil, ErrCanceled
		}
		return nil, err
	}
	return w.buf.Bytes(), nil
}

var closedReadyCh = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

type readyPendingImage struct {
	png []byte
	img image.Image
}

var _ platform.PendingImage = (*readyPendingImage)(nil)

func (r *readyPendingImage) Done() <-chan struct{} { return closedReadyCh }
func (r *readyPendingImage) PNG() []byte           { return r.png }
func (r *readyPendingImage) Image() image.Image    { return r.img }
func (r *readyPendingImage) Cancel()               {}

func (a *App) cancelSystemOpsByOwner(w *Window, ownerNodeID NodeID) {
	if a == nil {
		return
	}
	s := a.sysOps.Load()
	if s == nil || len(s.inflight) == 0 {
		return
	}
	var matches []*sysAsyncOp
	for op := range s.inflight {
		if op.win == w && op.isCx && (op.ownerNodeID == ownerNodeID || (op.slot != nil && op.slot.ownerNodeID == ownerNodeID)) {
			matches = append(matches, op)
		}
	}
	for _, op := range matches {
		op.abortLifecycle()
	}
}

func (a *App) cancelSystemOpsByWindow(w *Window, appClosing bool) {
	if w.share != nil {
		w.share.active = nil
	}
	s := a.sysOps.Load()
	if s == nil {
		return
	}
	if s.lastInputWin == w {
		s.lastInputWin = nil
	}
	if len(s.inflight) == 0 {
		return
	}
	var matches []*sysAsyncOp
	for op := range s.inflight {
		if op.win == w {
			matches = append(matches, op)
		}
	}
	for _, op := range matches {
		if appClosing || op.isCx {
			op.abortLifecycle()
		} else {
			op.requestCancelOnUI(sysCancelReasonWindowClosed)
		}
	}
}

func (a *App) abortSystemServicesOnClose() any {
	a.actBindGen.Add(1)
	var merged any
	if env := a.sysEnv.Load(); env != nil && env.installedServices&attachSvcActivation != 0 {
		env.installedServices &^= attachSvcActivation
		if ap, ok := a.plat.(platform.ActivationPlatform); ok {
			merged = mergePanic(merged, callRecover(func() {
				ap.SetActivationHandler(nil)
			}))
		}
	}
	s := a.sysOps.Load()
	if s == nil {
		return merged
	}
	s.lastInputWin = nil
	clear(s.notif.pending)
	s.notif.pending = nil
	ops := make([]*sysAsyncOp, 0, len(s.inflight))
	for op := range s.inflight {
		ops = append(ops, op)
	}
	for _, op := range ops {
		merged = mergePanic(merged, callRecover(op.abortLifecycle))
	}
	merged = mergePanic(merged, s.closeActivationsCollectPanic())
	s.headlessAsync = nil
	return merged
}
