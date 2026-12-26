//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// UnixEndpoint describes a parsed unix: D-Bus address candidate.
type UnixEndpoint struct {
	DialAddr   string
	IsAbstract bool
}

// DialOptions configures a ManagedConn without allowing dbus.WithContext,
// which would race ahead of ManagedConn.Close's socket shutdown sequence.
type DialOptions struct {
	Handler             dbus.Handler
	SignalHandler       dbus.SignalHandler
	IncomingInterceptor func(*dbus.Message)
}

// ManagedConn owns both the godbus connection and the underlying Unix socket so
// Close can interrupt blocked writes before calling dbus.Conn.Close.
type ManagedConn struct {
	conn      *dbus.Conn
	uconn     *net.UnixConn
	closeOnce sync.Once
	closeErr  error
}

// Conn returns the underlying godbus connection.
func (m *ManagedConn) Conn() *dbus.Conn {
	if m == nil {
		return nil
	}
	return m.conn
}

// Close interrupts the underlying Unix socket first, then closes the godbus
// connection. net.ErrClosed from either step is ignored.
func (m *ManagedConn) Close() error {
	if m == nil {
		return nil
	}
	m.closeOnce.Do(func() {
		var uerr, cerr error
		if m.uconn != nil {
			_ = m.uconn.SetDeadline(time.Now())
			uerr = m.uconn.Close()
		}
		if m.conn != nil {
			cerr = m.conn.Close()
		}
		if errors.Is(uerr, net.ErrClosed) {
			uerr = nil
		}
		if errors.Is(cerr, net.ErrClosed) {
			cerr = nil
		}
		if uerr != nil {
			m.closeErr = uerr
		} else {
			m.closeErr = cerr
		}
	})
	return m.closeErr
}

// ParseUnixBusAddress parses semicolon-separated D-Bus addresses and returns
// all valid unix: endpoints. Non-unix candidates are skipped. Any malformed
// unix: candidate returns an error rather than being silently ignored.
func ParseUnixBusAddress(raw string) ([]UnixEndpoint, error) {
	if raw == "" {
		return nil, errors.New("atspi: empty D-Bus address")
	}
	var endpoints []UnixEndpoint
	for cand := range strings.SplitSeq(raw, ";") {
		if cand == "" || !strings.HasPrefix(cand, "unix:") {
			continue
		}
		ep, err := parseUnixCandidate(strings.TrimPrefix(cand, "unix:"))
		if err != nil {
			return nil, err
		}
		endpoints = append(endpoints, ep)
	}
	if len(endpoints) == 0 {
		return nil, errors.New("atspi: no unix D-Bus endpoint found")
	}
	return endpoints, nil
}

func parseUnixCandidate(params string) (UnixEndpoint, error) {
	if params == "" {
		return UnixEndpoint{}, errors.New("atspi: empty unix D-Bus address parameters")
	}
	var pathVal, abstractVal string
	var hasPath, hasAbstract bool
	for pair := range strings.SplitSeq(params, ",") {
		key, rawVal, ok := strings.Cut(pair, "=")
		if !ok || key == "" {
			return UnixEndpoint{}, fmt.Errorf("atspi: malformed unix address parameter %q", pair)
		}
		val, err := dbus.UnescapeBusAddressValue(rawVal)
		if err != nil {
			return UnixEndpoint{}, fmt.Errorf("atspi: invalid escape in unix address parameter %q: %w", key, err)
		}
		if strings.IndexByte(val, 0) >= 0 {
			return UnixEndpoint{}, fmt.Errorf("atspi: NUL byte in unix address parameter %q", key)
		}
		switch key {
		case "path":
			if hasPath {
				return UnixEndpoint{}, errors.New("atspi: duplicate path parameter in unix address")
			}
			if val == "" || strings.HasPrefix(val, "@") || !strings.HasPrefix(val, "/") {
				return UnixEndpoint{}, fmt.Errorf("atspi: invalid unix socket path %q", val)
			}
			hasPath, pathVal = true, val
		case "abstract":
			if hasAbstract {
				return UnixEndpoint{}, errors.New("atspi: duplicate abstract parameter in unix address")
			}
			if val == "" {
				return UnixEndpoint{}, errors.New("atspi: empty abstract unix socket name")
			}
			hasAbstract, abstractVal = true, val
		}
	}
	if hasPath && hasAbstract {
		return UnixEndpoint{}, errors.New("atspi: unix address specifies both path and abstract")
	}
	if !hasPath && !hasAbstract {
		return UnixEndpoint{}, errors.New("atspi: unix address specifies neither path nor abstract")
	}
	if hasAbstract {
		return UnixEndpoint{DialAddr: "@" + abstractVal, IsAbstract: true}, nil
	}
	return UnixEndpoint{DialAddr: pathVal, IsAbstract: false}, nil
}

// Test hooks overridden only inside package tests.
var (
	dialUnixHook = func(ctx context.Context, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", addr)
	}
	connectUnixHook = dbus.ConnectUnix
)

// DialManagedUnix connects to the first reachable unix: endpoint in rawAddr
// and completes the D-Bus Auth/Hello handshake under handshakeCtx without
// binding handshakeCtx to the returned connection's post-handshake lifetime.
func DialManagedUnix(handshakeCtx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
	if handshakeCtx == nil {
		handshakeCtx = context.Background()
	}
	endpoints, err := ParseUnixBusAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	connOpts := buildConnOptions(opts)
	var lastErr error
	for _, ep := range endpoints {
		if err := handshakeCtx.Err(); err != nil {
			return nil, err
		}
		mc, err := dialManagedEndpoint(handshakeCtx, ep, connOpts)
		if err == nil {
			return mc, nil
		}
		if ctxErr := handshakeCtx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		lastErr = err
	}
	return nil, lastErr
}

func buildConnOptions(opts DialOptions) []dbus.ConnOption {
	var connOpts []dbus.ConnOption
	if opts.Handler != nil {
		connOpts = append(connOpts, dbus.WithHandler(opts.Handler))
	}
	if opts.SignalHandler != nil {
		connOpts = append(connOpts, dbus.WithSignalHandler(opts.SignalHandler))
	}
	if opts.IncomingInterceptor != nil {
		connOpts = append(connOpts, dbus.WithIncomingInterceptor(opts.IncomingInterceptor))
	}
	return connOpts
}

func dialManagedEndpoint(handshakeCtx context.Context, ep UnixEndpoint, connOpts []dbus.ConnOption) (*ManagedConn, error) {
	rawConn, err := dialUnixHook(handshakeCtx, ep.DialAddr)
	if err != nil {
		return nil, err
	}
	uconn, ok := rawConn.(*net.UnixConn)
	if !ok {
		_ = rawConn.Close()
		return nil, errors.New("atspi: dialed connection is not *net.UnixConn")
	}
	stop := context.AfterFunc(handshakeCtx, func() {
		_ = uconn.SetDeadline(time.Now())
		_ = uconn.Close()
	})
	conn, err := connectUnixHook(uconn, connOpts...)
	if err != nil {
		stop()
		_ = uconn.SetDeadline(time.Now())
		_ = uconn.Close()
		return nil, err
	}
	mc := &ManagedConn{conn: conn, uconn: uconn}
	if !stop() {
		_ = mc.Close()
		return nil, handshakeCtx.Err()
	}
	return mc, nil
}
