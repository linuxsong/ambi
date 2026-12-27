//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

const portalRequestInterface = "org.freedesktop.portal.Request"

var portalTokenSeq atomic.Uint64

// testPortalBeforeWait is an optional test synchronization hook invoked by
// callPortalRequest right after the method RPC and match setup finish and
// right before entering the Response wait loop. Nil in production.
var testPortalBeforeWait atomic.Pointer[func()]

func nextPortalToken() string {
	return fmt.Sprintf("ambi_%d", portalTokenSeq.Add(1))
}

func openPortalSession(ctx context.Context) (*dbus.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Do not bind the connection lifetime with dbus.WithContext(ctx): godbus
	// closes the connection immediately when ctx is canceled, which prevents
	// callPortalRequest from sending org.freedesktop.portal.Request.Close.
	// Callers close conn via defer and bound individual RPCs with CallWithContext.
	conn, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	if err := conn.Auth(nil); err != nil {
		if !stop() {
			_ = conn.Close()
			return nil, ctx.Err()
		}
		_ = conn.Close()
		return nil, err
	}
	if err := conn.Hello(); err != nil {
		if !stop() {
			_ = conn.Close()
			return nil, ctx.Err()
		}
		_ = conn.Close()
		return nil, err
	}
	if !stop() {
		_ = conn.Close()
		return nil, ctx.Err()
	}
	return conn, nil
}

func portalInterfaceVersion(ctx context.Context, conn *dbus.Conn, iface string) (uint32, bool) {
	return portalObjectVersion(ctx, conn, portalName, portalPath, iface)
}

func portalObjectVersion(ctx context.Context, conn *dbus.Conn, busName string, path dbus.ObjectPath, iface string) (uint32, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var v dbus.Variant
	err := conn.Object(busName, path).
		CallWithContext(callCtx, "org.freedesktop.DBus.Properties.Get", 0, iface, "version").
		Store(&v)
	if err != nil {
		return 0, false
	}
	ver, ok := v.Value().(uint32)
	return ver, ok
}

func isPortalUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, platform.ErrUnsupported) || errors.Is(err, platform.ErrUnavailable) {
		return true
	}
	var derr dbus.Error
	if errors.As(err, &derr) {
		switch derr.Name {
		case "org.freedesktop.DBus.Error.ServiceUnknown",
			"org.freedesktop.DBus.Error.NameHasNoOwner",
			"org.freedesktop.DBus.Error.UnknownObject",
			"org.freedesktop.DBus.Error.UnknownInterface",
			"org.freedesktop.DBus.Error.UnknownMethod":
			return true
		}
	}
	return false
}

// callPortalRequest invokes a portal method that returns an object path for an
// org.freedesktop.portal.Request, subscribing to Request.Response before the
// call so fast replies cannot race. Canceling ctx sends Request.Close() and
// returns platform.ErrCanceled.
func callPortalRequest(
	ctx context.Context,
	conn *dbus.Conn,
	method string,
	options map[string]dbus.Variant,
	buildArgs func(token string, opts map[string]dbus.Variant) []any,
) (uint32, map[string]dbus.Variant, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0, nil, platform.ErrCanceled
	}
	names := conn.Names()
	if len(names) == 0 {
		return 0, nil, errors.New("linuxdesktop: D-Bus connection has no unique name")
	}
	token := sanitizeToken(nextPortalToken())
	expectedPath := dbus.ObjectPath(portalRequestPath(names[0], token))

	sigCh := make(chan *dbus.Signal, 4)
	conn.Signal(sigCh)
	defer conn.RemoveSignal(sigCh)

	matchOpts := []dbus.MatchOption{
		dbus.WithMatchSender(portalName),
		dbus.WithMatchInterface(portalRequestInterface),
		dbus.WithMatchMember("Response"),
		dbus.WithMatchObjectPath(expectedPath),
	}
	if err := conn.AddMatchSignalContext(ctx, matchOpts...); err != nil {
		if ctx.Err() != nil {
			return 0, nil, platform.ErrCanceled
		}
		return 0, nil, err
	}
	defer func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = conn.RemoveMatchSignalContext(rmCtx, matchOpts...)
		cancel()
	}()

	opts := make(map[string]dbus.Variant, len(options)+1)
	for k, v := range options {
		opts[k] = v
	}
	opts["handle_token"] = dbus.MakeVariant(token)

	closeRequest := func(path dbus.ObjectPath) {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), time.Second)
		_ = conn.Object(portalName, path).CallWithContext(closeCtx, portalRequestInterface+".Close", 0)
		cancelClose()
	}

	var actualPath dbus.ObjectPath
	args := buildArgs(token, opts)
	callCtx, cancelCall := context.WithTimeout(ctx, 10*time.Second)
	err := conn.Object(portalName, portalPath).CallWithContext(callCtx, method, 0, args...).Store(&actualPath)
	cancelCall()
	if err != nil {
		if ctx.Err() != nil {
			closeRequest(expectedPath)
			return 0, nil, platform.ErrCanceled
		}
		return 0, nil, err
	}
	if actualPath != "" && actualPath != expectedPath {
		// Re-subscribe if an older portal ignores handle_token.
		altOpts := []dbus.MatchOption{
			dbus.WithMatchSender(portalName),
			dbus.WithMatchInterface(portalRequestInterface),
			dbus.WithMatchMember("Response"),
			dbus.WithMatchObjectPath(actualPath),
		}
		if err := conn.AddMatchSignalContext(ctx, altOpts...); err == nil {
			defer func() {
				rmCtx, cancel := context.WithTimeout(context.Background(), time.Second)
				_ = conn.RemoveMatchSignalContext(rmCtx, altOpts...)
				cancel()
			}()
		}
		expectedPath = actualPath
	}

	if fn := testPortalBeforeWait.Load(); fn != nil {
		(*fn)()
	}

	for {
		select {
		case <-ctx.Done():
			closeRequest(expectedPath)
			return 0, nil, platform.ErrCanceled
		case sig, ok := <-sigCh:
			if !ok {
				if ctx.Err() != nil {
					return 0, nil, platform.ErrCanceled
				}
				return 0, nil, dbus.ErrClosed
			}
			if sig == nil || sig.Path != expectedPath || sig.Name != portalRequestInterface+".Response" {
				continue
			}
			var response uint32
			var results map[string]dbus.Variant
			if err := dbus.Store(sig.Body, &response, &results); err != nil {
				return 0, nil, err
			}
			return response, results, nil
		}
	}
}
