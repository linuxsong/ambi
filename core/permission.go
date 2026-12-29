package core

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
)

// PermissionKind identifies an OS permission managed through App permission APIs.
type PermissionKind uint8

const (
	PermissionNotifications PermissionKind = iota
)

// PermissionStatus describes the authorization state of a PermissionKind.
type PermissionStatus uint8

const (
	PermissionUnknown PermissionStatus = iota
	PermissionNotDetermined
	PermissionGranted
	PermissionDenied
	PermissionUnsupported
)

func fromPlatformPermissionStatus(s platform.PermissionStatus) PermissionStatus {
	switch s {
	case platform.PermissionNotDetermined:
		return PermissionNotDetermined
	case platform.PermissionGranted:
		return PermissionGranted
	case platform.PermissionDenied:
		return PermissionDenied
	case platform.PermissionUnsupported:
		return PermissionUnsupported
	default:
		return PermissionUnknown
	}
}

func isValidPermissionKind(kind PermissionKind) bool {
	return kind == PermissionNotifications
}

type permAsyncResult struct {
	status PermissionStatus
}

type permDispatchSpec struct {
	win         *Window
	slot        *componentSlot
	ownerNodeID NodeID
	isCx        bool
	request     bool
	callerCtx   context.Context
	kind        PermissionKind
	deliver     func(cx *Cx, status PermissionStatus, err error)
}

func wrapPlatformPermDone(
	a *App,
	s *appSystemOps,
	op *sysAsyncOp,
	res *permAsyncResult,
) func(platform.PermissionStatus, error) {
	var once atomic.Bool
	return func(st platform.PermissionStatus, err error) {
		if !once.CompareAndSwap(false, true) || op.isSettled() {
			return
		}
		mapped := fromPlatformPermissionStatus(st)
		a.postOpCompletionWithLease(s, op, func() {
			if op.isSettled() || !a.canAcceptWindow() {
				return
			}
			if op.ctx.Err() != nil {
				op.finishOnUI(ErrCanceled)
				return
			}
			res.status = mapped
			op.finishOnUI(err)
		})
	}
}

// PermissionStatus queries the current status of kind and invokes done
// asynchronously on the UI thread (never re-entrant). Passing nil done is a
// zero-side-effect no-op.
func (a *App) PermissionStatus(ctx context.Context, kind PermissionKind, done func(status PermissionStatus, err error)) {
	if done == nil || a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.PermissionStatus")
	if !a.canAcceptWindow() {
		return
	}
	a.dispatchPermission(permDispatchSpec{
		request:   false,
		callerCtx: normalizeCallerCtx(ctx, context.Background()),
		kind:      kind,
		deliver:   func(_ *Cx, st PermissionStatus, err error) { done(st, err) },
	})
}

// RequestPermission prompts the user for kind and invokes done asynchronously
// on the UI thread (never re-entrant). Passing nil done is a zero-side-effect
// no-op.
func (a *App) RequestPermission(ctx context.Context, kind PermissionKind, done func(status PermissionStatus, err error)) {
	if done == nil || a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.RequestPermission")
	if !a.canAcceptWindow() {
		return
	}
	a.dispatchPermission(permDispatchSpec{
		request:   true,
		callerCtx: normalizeCallerCtx(ctx, context.Background()),
		kind:      kind,
		deliver:   func(_ *Cx, st PermissionStatus, err error) { done(st, err) },
	})
}

// PermissionStatus queries the current status of kind scoped to cx's owning
// component/window. Passing nil done is a zero-side-effect no-op.
func (cx *Cx) PermissionStatus(ctx context.Context, kind PermissionKind, done func(cx *Cx, status PermissionStatus, err error)) {
	if done == nil {
		return
	}
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.PermissionStatus")
	if !ok {
		return
	}
	sc.app.dispatchPermission(permDispatchSpec{
		win:         sc.win,
		slot:        sc.slot,
		ownerNodeID: sc.ownerNodeID,
		isCx:        true,
		request:     false,
		callerCtx:   sc.ctx,
		kind:        kind,
		deliver:     done,
	})
}

// RequestPermission prompts for kind scoped to cx's owning component/window.
// Passing nil done is a zero-side-effect no-op.
func (cx *Cx) RequestPermission(ctx context.Context, kind PermissionKind, done func(cx *Cx, status PermissionStatus, err error)) {
	if done == nil {
		return
	}
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.RequestPermission")
	if !ok {
		return
	}
	sc.app.dispatchPermission(permDispatchSpec{
		win:         sc.win,
		slot:        sc.slot,
		ownerNodeID: sc.ownerNodeID,
		isCx:        true,
		request:     true,
		callerCtx:   sc.ctx,
		kind:        kind,
		deliver:     done,
	})
}

func (a *App) dispatchPermission(spec permDispatchSpec) {
	s := a.ensureSysOps()
	failWithStatus := func(st PermissionStatus, err error) {
		a.failValidationAsync(s, failValidationSpec{
			win:         spec.win,
			slot:        spec.slot,
			ownerNodeID: spec.ownerNodeID,
			isCx:        spec.isCx,
			err:         err,
			deliverUI: func(cbCx *Cx, finalErr error) {
				spec.deliver(cbCx, st, finalErr)
			},
		})
	}
	if spec.callerCtx.Err() != nil {
		failWithStatus(PermissionUnknown, ErrCanceled)
		return
	}
	if !isValidPermissionKind(spec.kind) {
		failWithStatus(PermissionUnsupported, ErrUnsupported)
		return
	}
	plat, permit := a.acquirePlatformOutbound()
	if permit == outboundAborted {
		return
	}
	var nativePP platform.PermissionPlatform
	if permit == outboundNative {
		var ok bool
		nativePP, ok = plat.(platform.PermissionPlatform)
		if !ok {
			failWithStatus(PermissionUnsupported, ErrUnsupported)
			return
		}
	}

	res := &permAsyncResult{}
	op := newSysAsyncOp(s, sysAsyncOpSpec{
		app:              a,
		win:              spec.win,
		slot:             spec.slot,
		ownerNodeID:      spec.ownerNodeID,
		isCx:             spec.isCx,
		allowEarlyCancel: true,
		callerCtx:        spec.callerCtx,
		deliverUI: func(cbCx *Cx, finalErr error) {
			if errors.Is(finalErr, ErrCanceled) {
				spec.deliver(cbCx, PermissionUnknown, finalErr)
				return
			}
			spec.deliver(cbCx, res.status, finalErr)
		},
	})

	if permit == outboundNative {
		if !ffiOutboundAllowed() {
			op.abortLifecycle()
			return
		}
		invokeNativePermission(nativePP, spec.request, op.ctx, wrapPlatformPermDone(a, s, op, res))
		return
	}
	a.postOpCompletionWithLease(s, op, func() {
		a.commitHeadlessPermissionOnUI(s, op, spec, res)
	})
}

func invokeNativePermission(
	pp platform.PermissionPlatform,
	request bool,
	ctx context.Context,
	done func(platform.PermissionStatus, error),
) {
	if request {
		pp.RequestPermission(ctx, platform.PermissionNotifications, done)
		return
	}
	pp.PermissionStatus(ctx, platform.PermissionNotifications, done)
}

func (a *App) commitHeadlessPermissionOnUI(
	s *appSystemOps,
	op *sysAsyncOp,
	spec permDispatchSpec,
	res *permAsyncResult,
) {
	if op.isSettled() || !a.canAcceptWindow() {
		return
	}
	if op.ctx.Err() != nil {
		op.finishOnUI(ErrCanceled)
		return
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		op.abortLifecycle()
		return
	case outboundHeadless:
		ha := s.ensureHeadlessAsync()
		if spec.request {
			st := ha.permissionRequestResult(spec.kind)
			res.status = st
			op.commitOnSuccessUI = func() {
				s.ensureHeadlessAsync().setPermissionStatus(spec.kind, st)
			}
		} else {
			res.status = ha.permissionStatus(spec.kind)
		}
		op.finishOnUI(nil)
		return
	case outboundNative:
	}
	pp, ok := plat.(platform.PermissionPlatform)
	if !ok {
		res.status = PermissionUnsupported
		op.finishOnUI(ErrUnsupported)
		return
	}
	invokeNativePermission(pp, spec.request, op.ctx, wrapPlatformPermDone(a, s, op, res))
}

// OpenPermissionSettings opens the operating system's permission settings page
// for kind when supported by the host desktop.
func (a *App) OpenPermissionSettings(kind PermissionKind) error {
	if a == nil {
		return ErrUnavailable
	}
	checkWindowRunAllowed(a, nil, "App.OpenPermissionSettings")
	if !a.canAcceptWindow() {
		return ErrUnavailable
	}
	if !isValidPermissionKind(kind) {
		return ErrUnsupported
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return ErrUnavailable
	case outboundHeadless:
		a.ensureSysOps().ensureHeadlessAsync().recordPermissionSettingsOpened(kind)
		return nil
	case outboundNative:
	}
	pp, ok := plat.(platform.PermissionPlatform)
	if !ok {
		return ErrUnsupported
	}
	return pp.OpenPermissionSettings(platform.PermissionNotifications)
}

// OpenPermissionSettings opens the host permission settings page from a live Cx.
func (cx *Cx) OpenPermissionSettings(kind PermissionKind) error {
	app, p := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, p, "Cx.OpenPermissionSettings")
	if !isLiveClipboardCx(cx, app) {
		return ErrUnavailable
	}
	return app.OpenPermissionSettings(kind)
}
