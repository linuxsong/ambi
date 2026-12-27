//go:build linux && !android && (amd64 || arm64)

// Package dbusconn provides a minimal, cycle-free Unix-socket D-Bus transport
// with bounded write timeouts, credential passing, and lock-inversion-safe
// cancellation and teardown.
package dbusconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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
	WriteTimeout        time.Duration
	OnWriteFail         func()
}

// guardedUnixRWC wraps a *net.UnixConn with bounded write deadlines, Unix
// credential passing on the leading NUL byte, and fail-fast socket teardown.
// Errors and short writes only close the underlying socket and notify
// OnWriteFail asynchronously; dbus.Conn.Close must never be called inside Write
// because godbus holds outputHandler.closed.lck RLock during SendMessage.
type guardedUnixRWC struct {
	uconn        *net.UnixConn
	deadlineMu   sync.Mutex
	closed       bool
	failed       bool
	committed    bool
	terminated   bool
	writeTimeout time.Duration
	credSent     bool
	onWriteFail  func()
	failOnce     sync.Once
}

func newGuardedUnixRWC(uconn *net.UnixConn, writeTimeout time.Duration, onWriteFail func()) *guardedUnixRWC {
	return &guardedUnixRWC{
		uconn:        uconn,
		writeTimeout: writeTimeout,
		onWriteFail:  onWriteFail,
	}
}

func (r *guardedUnixRWC) Read(p []byte) (int, error) {
	return r.uconn.Read(p)
}

func (r *guardedUnixRWC) closeSocketLocked() error {
	if r.closed {
		return nil
	}
	r.closed = true
	_ = r.uconn.SetDeadline(time.Now())
	err := r.uconn.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (r *guardedUnixRWC) closeSocket() error {
	r.deadlineMu.Lock()
	defer r.deadlineMu.Unlock()
	return r.closeSocketLocked()
}

// Close is idempotent and returns nil after an earlier closeSocket call so
// godbus Conn.Close's second transport.Close remains harmless.
func (r *guardedUnixRWC) Close() error {
	return r.closeSocket()
}

func (r *guardedUnixRWC) commitCandidate(onWriteFail func()) bool {
	r.deadlineMu.Lock()
	if r.failed || r.closed || r.terminated {
		_ = r.closeSocketLocked()
		r.deadlineMu.Unlock()
		return false
	}
	r.onWriteFail = onWriteFail
	r.committed = true
	r.deadlineMu.Unlock()
	return true
}

func (r *guardedUnixRWC) recordTerminate() bool {
	r.deadlineMu.Lock()
	r.terminated = true
	forward := r.committed
	r.deadlineMu.Unlock()
	return forward
}

func (r *guardedUnixRWC) notifyWriteFail(fn func()) {
	if fn != nil {
		r.failOnce.Do(func() { go fn() })
	}
}

func (r *guardedUnixRWC) Write(p []byte) (int, error) {
	r.deadlineMu.Lock()
	if r.closed {
		r.deadlineMu.Unlock()
		return 0, net.ErrClosed
	}
	sendCred := !r.credSent && len(p) > 0 && p[0] == 0
	if r.writeTimeout > 0 {
		if err := r.uconn.SetWriteDeadline(time.Now().Add(r.writeTimeout)); err != nil {
			r.failed = true
			fn := r.onWriteFail
			_ = r.closeSocketLocked()
			r.deadlineMu.Unlock()
			r.notifyWriteFail(fn)
			return 0, err
		}
	}
	r.deadlineMu.Unlock()

	n, err := r.writeRaw(p, sendCred)

	r.deadlineMu.Lock()
	if err != nil || n != len(p) {
		r.failed = true
		var fn func()
		if !r.closed {
			fn = r.onWriteFail
		}
		_ = r.closeSocketLocked()
		r.deadlineMu.Unlock()
		r.notifyWriteFail(fn)
		if err == nil {
			return n, io.ErrShortWrite
		}
		return n, err
	}
	if sendCred {
		r.credSent = true
	}
	if !r.closed && r.writeTimeout > 0 {
		_ = r.uconn.SetWriteDeadline(time.Time{})
	}
	r.deadlineMu.Unlock()
	return n, nil
}

func (r *guardedUnixRWC) writeRaw(p []byte, sendCred bool) (int, error) {
	if !sendCred {
		return r.uconn.Write(p)
	}
	oob := syscall.UnixCredentials(&syscall.Ucred{
		Pid: int32(os.Getpid()),
		Uid: uint32(os.Getuid()),
		Gid: uint32(os.Getgid()),
	})
	n1, oobn, err := r.uconn.WriteMsgUnix(p[:1], oob, nil)
	if err != nil {
		return n1, err
	}
	if n1 != 1 || oobn != len(oob) {
		return n1, io.ErrShortWrite
	}
	if len(p) == 1 {
		return 1, nil
	}
	n2, err2 := r.uconn.Write(p[1:])
	return 1 + n2, err2
}

// ManagedConn owns both the godbus connection and the underlying Unix socket so
// Close can interrupt blocked writes before calling dbus.Conn.Close.
type ManagedConn struct {
	conn      *dbus.Conn
	uconn     *net.UnixConn
	rwc       *guardedUnixRWC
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

// CloseOnContext arranges for m.Close to run when ctx is cancelled, safely
// replacing dbus.WithContext without triggering godbus's write-lock inversion.
// Call the returned stop function once the connection is no longer governed by
// ctx; a nil receiver or nil ctx returns a no-op stop function returning true.
func (m *ManagedConn) CloseOnContext(ctx context.Context) (stop func() bool) {
	if m == nil || ctx == nil {
		return func() bool { return true }
	}
	return context.AfterFunc(ctx, func() {
		_ = m.Close()
	})
}

// Close interrupts the underlying Unix socket first, then closes the godbus
// connection. net.ErrClosed from either step is ignored.
func (m *ManagedConn) Close() error {
	if m == nil {
		return nil
	}
	m.closeOnce.Do(func() {
		var uerr, cerr error
		if m.rwc != nil {
			uerr = m.rwc.closeSocket()
		} else if m.uconn != nil {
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

// ResolveSessionBusAddress returns the session D-Bus address without mutating
// process environment variables, running dbus-launch, or invoking os/user
// (which would trigger CGO). It checks DBUS_SESSION_BUS_ADDRESS (ignoring
// empty values and autolaunch: directives), then
// ${XDG_RUNTIME_DIR:-/run/user/<uid>}/bus, and finally
// ${XDG_RUNTIME_DIR:-/run/user/<uid>}/dbus-session.
func ResolveSessionBusAddress() (string, error) {
	return resolveSessionBusAddress(os.Getenv, os.Getuid)
}

func filterNonAutolaunchAddress(raw string) string {
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "autolaunch:") {
		return raw
	}
	var kept []string
	for part := range strings.SplitSeq(raw, ";") {
		if part == "" || strings.HasPrefix(part, "autolaunch:") {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, ";")
}

func resolveSessionBusAddress(getenv func(string) string, getuid func() int) (string, error) {
	if addr := filterNonAutolaunchAddress(getenv("DBUS_SESSION_BUS_ADDRESS")); addr != "" {
		return addr, nil
	}
	runtimeDir := getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" || !filepath.IsAbs(runtimeDir) {
		runtimeDir = fmt.Sprintf("/run/user/%d", getuid())
	}
	busPath := filepath.Join(runtimeDir, "bus")
	if info, err := os.Stat(busPath); err == nil && info.Mode()&os.ModeSocket != 0 {
		return "unix:path=" + dbus.EscapeBusAddressValue(busPath), nil
	}
	sessionFile := filepath.Join(runtimeDir, "dbus-session")
	if data, err := os.ReadFile(sessionFile); err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			line = strings.TrimRight(line, "\r")
			if raw, ok := strings.CutPrefix(line, "DBUS_SESSION_BUS_ADDRESS="); ok {
				if addr := filterNonAutolaunchAddress(raw); addr != "" {
					return addr, nil
				}
			}
		}
	}
	return "", errors.New("dbusconn: session bus address not found")
}

// ParseUnixBusAddress parses semicolon-separated D-Bus addresses and returns
// all valid unix: endpoints. Non-unix candidates are skipped. Any malformed
// unix: candidate returns an error rather than being silently ignored.
func ParseUnixBusAddress(raw string) ([]UnixEndpoint, error) {
	if raw == "" {
		return nil, errors.New("dbusconn: empty D-Bus address")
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
		return nil, errors.New("dbusconn: no unix D-Bus endpoint found")
	}
	return endpoints, nil
}

func parseUnixCandidate(params string) (UnixEndpoint, error) {
	if params == "" {
		return UnixEndpoint{}, errors.New("dbusconn: empty unix D-Bus address parameters")
	}
	var pathVal, abstractVal string
	var hasPath, hasAbstract bool
	for pair := range strings.SplitSeq(params, ",") {
		key, rawVal, ok := strings.Cut(pair, "=")
		if !ok || key == "" {
			return UnixEndpoint{}, fmt.Errorf("dbusconn: malformed unix address parameter %q", pair)
		}
		val, err := dbus.UnescapeBusAddressValue(rawVal)
		if err != nil {
			return UnixEndpoint{}, fmt.Errorf("dbusconn: invalid escape in unix address parameter %q: %w", key, err)
		}
		if strings.IndexByte(val, 0) >= 0 {
			return UnixEndpoint{}, fmt.Errorf("dbusconn: NUL byte in unix address parameter %q", key)
		}
		switch key {
		case "path":
			if hasPath {
				return UnixEndpoint{}, errors.New("dbusconn: duplicate path parameter in unix address")
			}
			if val == "" || strings.HasPrefix(val, "@") || !strings.HasPrefix(val, "/") {
				return UnixEndpoint{}, fmt.Errorf("dbusconn: invalid unix socket path %q", val)
			}
			hasPath, pathVal = true, val
		case "abstract":
			if hasAbstract {
				return UnixEndpoint{}, errors.New("dbusconn: duplicate abstract parameter in unix address")
			}
			if val == "" {
				return UnixEndpoint{}, errors.New("dbusconn: empty abstract unix socket name")
			}
			hasAbstract, abstractVal = true, val
		}
	}
	if hasPath && hasAbstract {
		return UnixEndpoint{}, errors.New("dbusconn: unix address specifies both path and abstract")
	}
	if !hasPath && !hasAbstract {
		return UnixEndpoint{}, errors.New("dbusconn: unix address specifies neither path nor abstract")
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
	connectUnixHook = defaultConnectUnix
)

func defaultConnectUnix(rwc *guardedUnixRWC, opts ...dbus.ConnOption) (*dbus.Conn, error) {
	conn, err := dbus.NewConn(rwc, opts...)
	if err != nil {
		return nil, err
	}
	if err := conn.Auth(nil); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.Hello(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// DialManagedSessionBus resolves the session bus address via
// ResolveSessionBusAddress and connects using DialManagedUnix so all Linux
// desktop callers share the same unix:-only fail-closed transport policy.
func DialManagedSessionBus(handshakeCtx context.Context, opts DialOptions) (*ManagedConn, error) {
	if handshakeCtx == nil {
		handshakeCtx = context.Background()
	}
	if err := handshakeCtx.Err(); err != nil {
		return nil, err
	}
	addr, err := ResolveSessionBusAddress()
	if err != nil {
		return nil, err
	}
	return DialManagedUnix(handshakeCtx, addr, opts)
}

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
	var lastErr error
	for _, ep := range endpoints {
		if err := handshakeCtx.Err(); err != nil {
			return nil, err
		}
		mc, err := dialManagedEndpoint(handshakeCtx, ep, opts)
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

type gatedHandler struct {
	dbus.Handler
	rwc  *guardedUnixRWC
	term dbus.Terminator
}

func (h gatedHandler) Terminate() {
	if h.rwc.recordTerminate() && h.term != nil {
		h.term.Terminate()
	}
}

type gatedSignalHandler struct {
	dbus.SignalHandler
	rwc  *guardedUnixRWC
	term dbus.Terminator
}

func (h gatedSignalHandler) Terminate() {
	if h.rwc.recordTerminate() && h.term != nil {
		h.term.Terminate()
	}
}

type gatedSignalRegistrar struct {
	gatedSignalHandler
	reg dbus.SignalRegistrar
}

func (h gatedSignalRegistrar) AddSignal(ch chan<- *dbus.Signal) {
	h.reg.AddSignal(ch)
}

func (h gatedSignalRegistrar) RemoveSignal(ch chan<- *dbus.Signal) {
	h.reg.RemoveSignal(ch)
}

func buildCandidateConnOptions(opts DialOptions, rwc *guardedUnixRWC) []dbus.ConnOption {
	var connOpts []dbus.ConnOption
	if opts.Handler != nil {
		h := opts.Handler
		if term, ok := h.(dbus.Terminator); ok {
			h = gatedHandler{Handler: h, rwc: rwc, term: term}
		}
		connOpts = append(connOpts, dbus.WithHandler(h))
	}
	if opts.SignalHandler != nil {
		sh := opts.SignalHandler
		if term, ok := sh.(dbus.Terminator); ok {
			gsh := gatedSignalHandler{SignalHandler: sh, rwc: rwc, term: term}
			if reg, ok := sh.(dbus.SignalRegistrar); ok {
				sh = gatedSignalRegistrar{gatedSignalHandler: gsh, reg: reg}
			} else {
				sh = gsh
			}
		}
		connOpts = append(connOpts, dbus.WithSignalHandler(sh))
	}
	if opts.IncomingInterceptor != nil {
		connOpts = append(connOpts, dbus.WithIncomingInterceptor(opts.IncomingInterceptor))
	}
	return connOpts
}

func dialManagedEndpoint(handshakeCtx context.Context, ep UnixEndpoint, opts DialOptions) (*ManagedConn, error) {
	rawConn, err := dialUnixHook(handshakeCtx, ep.DialAddr)
	if err != nil {
		return nil, err
	}
	uconn, ok := rawConn.(*net.UnixConn)
	if !ok {
		_ = rawConn.Close()
		return nil, errors.New("dbusconn: dialed connection is not *net.UnixConn")
	}
	// Gate both OnWriteFail and Terminator forwarding on commitCandidate so a
	// failing candidate never poisons shared handlers or later endpoints.
	rwc := newGuardedUnixRWC(uconn, opts.WriteTimeout, nil)
	connOpts := buildCandidateConnOptions(opts, rwc)
	stop := context.AfterFunc(handshakeCtx, func() {
		_ = rwc.closeSocket()
	})
	conn, err := connectUnixHook(rwc, connOpts...)
	if err != nil {
		stop()
		_ = rwc.closeSocket()
		return nil, err
	}
	mc := &ManagedConn{conn: conn, uconn: uconn, rwc: rwc}
	if !stop() {
		_ = mc.Close()
		return nil, handshakeCtx.Err()
	}
	if !rwc.commitCandidate(opts.OnWriteFail) {
		_ = mc.Close()
		return nil, errors.New("dbusconn: connection failed during handshake")
	}
	return mc, nil
}
