package ui

import (
	"context"

	"github.com/linuxsong/ambi/internal/platform"
)

// PermissionStatus queries the current status of kind and invokes done
// asynchronously on the UI thread (never re-entrant). Canceling ctx reports
// ErrCanceled.
func (a *App) PermissionStatus(ctx context.Context, kind PermissionKind, done func(PermissionStatus, error)) {
	if done == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		a.post(func() { done(PermissionUnknown, ErrCanceled) })
		return
	}
	if a.plat == nil {
		st := a.headlessNotifications()
		status, ok := st.permStatus[kind]
		if !ok {
			status = PermissionUnsupported
		}
		a.post(func() { done(status, nil) })
		return
	}
	pp, ok := a.plat.(platform.PermissionPlatform)
	if !ok {
		a.post(func() { done(PermissionUnsupported, ErrUnsupported) })
		return
	}
	pp.PermissionStatus(ctx, platform.PermissionKind(kind), func(st platform.PermissionStatus, err error) {
		done(PermissionStatus(st), err)
	})
}

// RequestPermission prompts the user (if not yet determined) for kind and
// reports the resulting status asynchronously on the UI thread. Canceling ctx
// reports ErrCanceled.
func (a *App) RequestPermission(ctx context.Context, kind PermissionKind, done func(PermissionStatus, error)) {
	if done == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		a.post(func() { done(PermissionUnknown, ErrCanceled) })
		return
	}
	if a.plat == nil {
		st := a.headlessNotifications()
		status, ok := st.permRequest[kind]
		if !ok {
			status = PermissionUnsupported
		}
		st.permStatus[kind] = status
		a.post(func() { done(status, nil) })
		return
	}
	pp, ok := a.plat.(platform.PermissionPlatform)
	if !ok {
		a.post(func() { done(PermissionUnsupported, ErrUnsupported) })
		return
	}
	pp.RequestPermission(ctx, platform.PermissionKind(kind), func(st platform.PermissionStatus, err error) {
		done(PermissionStatus(st), err)
	})
}

// OpenPermissionSettings opens the operating system's permission settings page
// for kind when supported by the host desktop.
func (a *App) OpenPermissionSettings(kind PermissionKind) error {
	if a.plat == nil {
		st := a.headlessNotifications()
		st.settingsOpen = append(st.settingsOpen, kind)
		return nil
	}
	pp, ok := a.plat.(platform.PermissionPlatform)
	if !ok {
		return ErrUnsupported
	}
	return pp.OpenPermissionSettings(platform.PermissionKind(kind))
}

// Cx forwarding helpers for permissions.
func (cx *Cx) PermissionStatus(ctx context.Context, kind PermissionKind, done func(PermissionStatus, error)) {
	cx.App().PermissionStatus(ctx, kind, done)
}
func (cx *Cx) RequestPermission(ctx context.Context, kind PermissionKind, done func(PermissionStatus, error)) {
	cx.App().RequestPermission(ctx, kind, done)
}
func (cx *Cx) OpenPermissionSettings(kind PermissionKind) error {
	return cx.App().OpenPermissionSettings(kind)
}
