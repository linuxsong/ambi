//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
	"golang.org/x/sys/unix"
)

type fakeOpenURIRequest struct {
	closed atomic.Bool
}

func (r *fakeOpenURIRequest) Close() *dbus.Error {
	r.closed.Store(true)
	return nil
}

type fakeOpenURIPortal struct {
	mu           sync.Mutex
	conn         *dbus.Conn
	senderUnique string
	responseCode uint32
	holdReply    chan struct{}

	lastMethod  string
	lastParent  string
	lastURI     string
	lastFDBytes string
	lastToken   string
	lastRequest *fakeOpenURIRequest
	called      chan struct{}
}

func (f *fakeOpenURIPortal) respond(sender dbus.Sender, options map[string]dbus.Variant, req *fakeOpenURIRequest) (dbus.ObjectPath, *dbus.Error) {
	token := ""
	if v, ok := options["handle_token"]; ok {
		if s, ok := v.Value().(string); ok {
			token = s
		}
	}
	reqPath := dbus.ObjectPath(portalRequestPath(string(sender), sanitizeToken(token)))
	_ = f.conn.Export(req, reqPath, portalRequestInterface)

	f.mu.Lock()
	f.lastRequest = req
	hold := f.holdReply
	code := f.responseCode
	called := f.called
	f.mu.Unlock()

	if called != nil {
		select {
		case called <- struct{}{}:
		default:
		}
	}

	go func() {
		if hold != nil {
			<-hold
		}
		_ = f.conn.Emit(reqPath, portalRequestInterface+".Response", code, map[string]dbus.Variant{})
	}()
	return reqPath, nil
}

func (f *fakeOpenURIPortal) OpenURI(sender dbus.Sender, parentWindow, uri string, options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	f.mu.Lock()
	f.lastMethod = "OpenURI"
	f.lastParent = parentWindow
	f.lastURI = uri
	f.lastFDBytes = ""
	f.lastToken, _ = options["activation_token"].Value().(string)
	f.mu.Unlock()
	return f.respond(sender, options, &fakeOpenURIRequest{})
}

func (f *fakeOpenURIPortal) OpenFile(sender dbus.Sender, parentWindow string, fd dbus.UnixFD, options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	rawFD := int(fd)
	file := os.NewFile(uintptr(rawFD), "portal-fd")
	data, _ := io.ReadAll(file)
	_ = file.Close()

	f.mu.Lock()
	f.lastMethod = "OpenFile"
	f.lastParent = parentWindow
	f.lastURI = ""
	f.lastFDBytes = string(data)
	f.lastToken, _ = options["activation_token"].Value().(string)
	f.mu.Unlock()
	return f.respond(sender, options, &fakeOpenURIRequest{})
}

func TestOpenURIFallbackAndValidation(t *testing.T) {
	testexcl.Exclusive(t)
	posted := make(chan func(), 16)
	svc := New("x11", func(fn func()) { posted <- fn })
	drainOne := func() {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for posted callback")
		}
	}

	// Empty or NUL targets fail before touching Portal or xdg-open.
	var gotErr error
	svc.OpenExternalURL(context.Background(), "   ", "", "", func(err error) { gotErr = err })
	drainOne()
	if gotErr == nil {
		t.Fatal("OpenExternalURL accepted empty string")
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	gotErr = nil
	svc.OpenExternalFile(canceled, "/tmp/x", "", "", func(err error) { gotErr = err })
	drainOne()
	if !errors.Is(gotErr, platform.ErrCanceled) {
		t.Fatalf("pre-canceled OpenExternalFile = %v, want ErrCanceled", gotErr)
	}

	// Point DBUS_SESSION_BUS_ADDRESS at an unavailable socket to exercise xdg-open fallback.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent-ambi-portal-bus")
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatalf("locate sleep: %v", err)
	}
	mvBin, err := exec.LookPath("mv")
	if err != nil {
		t.Fatalf("locate mv: %v", err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)

	// No xdg-open on PATH -> ErrUnsupported.
	gotErr = errors.New("unset")
	svc.OpenExternalURL(context.Background(), "https://example.com", "", "", func(err error) { gotErr = err })
	drainOne()
	if !errors.Is(gotErr, platform.ErrUnsupported) {
		t.Fatalf("missing xdg-open = %v, want ErrUnsupported", gotErr)
	}

	// Installed fake xdg-open captures target and XDG_ACTIVATION_TOKEN.
	logFile := filepath.Join(dir, "args.log")
	tmpLog := logFile + ".tmp"
	script := filepath.Join(dir, "xdg-open")
	body := fmt.Sprintf("#!/bin/sh\nprintf '%%s|%%s\\n' \"$1\" \"$XDG_ACTIVATION_TOKEN\" > %q && %q -f %q %q\n", tmpLog, mvBin, tmpLog, logFile)
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	waitLog := func(label string) string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			raw, err := os.ReadFile(logFile)
			if err == nil {
				return strings.TrimSpace(string(raw))
			}
			if !os.IsNotExist(err) || time.Now().After(deadline) {
				t.Fatalf("%s xdg-open log = (%q, %v)", label, string(raw), err)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	_ = os.Remove(logFile)
	gotErr = errors.New("unset")
	svc.OpenExternalURL(context.Background(), "https://example.com/a?b=1", "x11:2a", "tok-99", func(err error) { gotErr = err })
	drainOne()
	if gotErr != nil {
		t.Fatalf("xdg-open success err = %v", gotErr)
	}
	if got := waitLog("OpenExternalURL"); got != "https://example.com/a?b=1|tok-99" {
		t.Fatalf("xdg-open log = %q", got)
	}

	// A relative file name must not be interpreted as an xdg-open option.
	t.Chdir(dir)
	writeTestFile(t, "-report.pdf", "report")
	_ = os.Remove(logFile)
	svc.OpenExternalFile(context.Background(), "-report.pdf", "", "tok-file", func(err error) { gotErr = err })
	drainOne()
	if gotErr != nil {
		t.Fatal(gotErr)
	}
	if got := waitLog("OpenExternalFile"); got != filepath.Join(dir, "-report.pdf")+"|tok-file" {
		t.Fatalf("xdg-open file log = %q", got)
	}

	// Non-zero exit from xdg-open reports an error.
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	gotErr = nil
	svc.OpenExternalURL(context.Background(), "https://example.com/fail", "", "", func(err error) { gotErr = err })
	drainOne()
	if gotErr == nil {
		t.Fatal("xdg-open exit 3 unexpectedly succeeded")
	}

	// Long-lived xdg-open returns cleanly after confirmation window without blocking.
	if err := os.WriteFile(script, []byte(fmt.Sprintf("#!/bin/sh\nexec %q 0.4\n", sleepBin)), 0700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	gotErr = errors.New("unset")
	svc.OpenExternalURL(context.Background(), "https://example.com/stay", "", "", func(err error) { gotErr = err })
	drainOne()
	if gotErr != nil || time.Since(start) > 350*time.Millisecond {
		t.Fatalf("long-lived xdg-open = (%v, elapsed=%v)", gotErr, time.Since(start))
	}
}

func TestOpenPortalFileDescriptorFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		fd, err := openPortalFileDescriptor(path)
		if err == nil {
			_ = unix.Close(fd)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("opening a Portal descriptor blocked on a FIFO without a writer")
	}
}

func TestOpenURIPortalDBus(t *testing.T) {
	startTestSessionBus(t)
	conn, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.Auth(nil); err != nil {
		t.Fatal(err)
	}
	if err := conn.Hello(); err != nil {
		t.Fatal(err)
	}

	portal := &fakeOpenURIPortal{conn: conn, called: make(chan struct{}, 4)}
	if err := conn.Export(portal, portalPath, openURIInterface); err != nil {
		t.Fatal(err)
	}
	props, err := prop.Export(conn, portalPath, prop.Map{
		openURIInterface: {
			"version": {Value: uint32(4), Writable: false, Emit: prop.EmitTrue},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = props
	reply, err := conn.RequestName(portalName, dbus.NameFlagAllowReplacement|dbus.NameFlagReplaceExisting|dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName(%s) = (%v, %v)", portalName, reply, err)
	}

	// Ensure PATH contains no xdg-open so any unintentional fallback fails immediately.
	t.Setenv("PATH", t.TempDir())
	posted := make(chan func(), 16)
	svc := New("wayland", func(fn func()) { posted <- fn })
	waitDone := func() {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for portal callback")
		}
	}

	snapshotPortal := func() (method, parent, uri, fdBytes, token string) {
		portal.mu.Lock()
		defer portal.mu.Unlock()
		return portal.lastMethod, portal.lastParent, portal.lastURI, portal.lastFDBytes, portal.lastToken
	}

	var gotErr error
	svc.OpenExternalURL(context.Background(), "https://example.com/docs", "x11:1f", "act-tok-1", func(err error) { gotErr = err })
	waitDone()
	if method, parent, uri, _, token := snapshotPortal(); gotErr != nil || method != "OpenURI" || uri != "https://example.com/docs" ||
		parent != "x11:1f" || token != "act-tok-1" {
		t.Fatalf("OpenURI result=(%v) method=%q parent=%q uri=%q token=%q", gotErr, method, parent, uri, token)
	}

	sample := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(sample, []byte("hello portal fd"), 0644); err != nil {
		t.Fatal(err)
	}
	svc.OpenExternalFile(context.Background(), sample, "", "act-tok-2", func(err error) { gotErr = err })
	waitDone()
	if method, _, _, fdBytes, token := snapshotPortal(); gotErr != nil || method != "OpenFile" || fdBytes != "hello portal fd" || token != "act-tok-2" {
		t.Fatalf("OpenFile result=(%v) method=%q fdBytes=%q token=%q", gotErr, method, fdBytes, token)
	}

	link := sample + ".link"
	if err := os.Symlink(sample, link); err != nil {
		t.Fatal(err)
	}
	svc.OpenExternalFile(context.Background(), link, "", "link", func(err error) { gotErr = err })
	waitDone()
	if _, _, _, data, token := snapshotPortal(); gotErr != nil || data != "hello portal fd" || token != "link" {
		t.Fatalf("OpenFile symlink: data=%q token=%q err=%v", data, token, gotErr)
	}

	// Non-existent file must return an open error without falling back.
	svc.OpenExternalFile(context.Background(), filepath.Join(t.TempDir(), "missing.txt"), "", "", func(err error) { gotErr = err })
	waitDone()
	if !errors.Is(gotErr, unix.ENOENT) {
		t.Fatalf("missing OpenFile err = %v, want ENOENT", gotErr)
	}

	// Response code 1 maps to ErrCanceled.
	portal.mu.Lock()
	portal.responseCode = 1
	portal.mu.Unlock()
	svc.OpenExternalURL(context.Background(), "https://example.com/cancel", "", "", func(err error) { gotErr = err })
	waitDone()
	if !errors.Is(gotErr, platform.ErrCanceled) {
		t.Fatalf("portal response 1 = %v, want ErrCanceled", gotErr)
	}

	// In-flight ctx cancel invokes Request.Close() and delivers ErrCanceled.
	hold := make(chan struct{})
	portal.mu.Lock()
	portal.responseCode = 0
	portal.holdReply = hold
	portal.called = make(chan struct{}, 2)
	portal.mu.Unlock()

	ctx, cancelReq := context.WithCancel(context.Background())
	svc.OpenExternalURL(ctx, "https://example.com/inflight", "", "", func(err error) { gotErr = err })
	<-portal.called
	cancelReq()
	waitDone()
	if !errors.Is(gotErr, platform.ErrCanceled) {
		t.Fatalf("in-flight cancel = %v, want ErrCanceled", gotErr)
	}
	// Allow Request.Close RPC to arrive cleanly before releasing holdReply.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		portal.mu.Lock()
		req := portal.lastRequest
		portal.mu.Unlock()
		if req != nil && req.closed.Load() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(hold)
	portal.mu.Lock()
	req := portal.lastRequest
	portal.mu.Unlock()
	if req == nil || !req.closed.Load() {
		t.Fatal("in-flight cancel did not invoke portal Request.Close")
	}
}

type flipCancelCtx struct {
	context.Context
	checks atomic.Int32
	flipAt int32
	cancel context.CancelFunc
}

func (c *flipCancelCtx) Err() error {
	if c.checks.Add(1) >= c.flipAt {
		c.cancel()
	}
	return c.Context.Err()
}

func TestOpenURICancelMappingsNoFallbackAndFireAndForget(t *testing.T) {
	testexcl.Exclusive(t)

	// PostFunc nil-receiver safety.
	var nilSvc *Services
	if nilSvc.PostFunc() != nil {
		t.Fatal("nil Services.PostFunc() != nil")
	}

	// Empty and NUL targets rejected by RunExternalURL / RunExternalFile.
	var svc Services
	for _, bad := range []string{"", "   ", "https://example.com/\x00bad"} {
		if err := svc.RunExternalURL(context.Background(), bad, "", ""); err == nil {
			t.Fatalf("RunExternalURL(%q) unexpectedly succeeded", bad)
		}
		if err := svc.RunExternalFile(context.Background(), bad, "", ""); err == nil {
			t.Fatalf("RunExternalFile(%q) unexpectedly succeeded", bad)
		}
	}

	// Fire-and-forget and irreversible-point checks run with a fake xdg-open on PATH.
	t.Run("fire-and-forget-and-no-overwrite-after-start", func(t *testing.T) {
		touchBin, err := exec.LookPath("touch")
		if err != nil {
			t.Fatalf("locate touch: %v", err)
		}
		sleepBin, err := exec.LookPath("sleep")
		if err != nil {
			t.Fatalf("locate sleep: %v", err)
		}
		dir := t.TempDir()
		logFile := filepath.Join(dir, "ff.log")
		xdgOpen := filepath.Join(dir, "xdg-open")
		if err := os.WriteFile(xdgOpen, []byte("#!/bin/sh\nprintf '%s\\n' \"$1\" > "+logFile+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "no-bus"))

		ffSvc := New("x11", func(fn func()) { go fn() })
		ffSvc.OpenExternalURL(context.Background(), "https://example.com/ff", "", "", nil)
		deadline := time.Now().Add(3 * time.Second)
		for {
			raw, err := os.ReadFile(logFile)
			if err == nil && strings.TrimSpace(string(raw)) == "https://example.com/ff" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("fire-and-forget OpenExternalURL did not invoke xdg-open: %q (%v)", string(raw), err)
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Once xdg-open has started (irreversible point), later ctx cancellation must NOT overwrite nil result.
		started := filepath.Join(dir, "started")
		if err := os.WriteFile(xdgOpen, []byte(fmt.Sprintf("#!/bin/sh\n%q %q\nexec %q 0.3\n", touchBin, started, sleepBin)), 0o700); err != nil {
			t.Fatal(err)
		}
		launchCtx, cancelLaunch := context.WithCancel(context.Background())
		posted := make(chan func(), 4)
		postSvc := New("x11", func(fn func()) { posted <- fn })
		var launchErr error
		postSvc.OpenExternalURL(launchCtx, "https://example.com/started", "", "", func(err error) { launchErr = err })
		deadline = time.Now().Add(3 * time.Second)
		for _, err := os.Stat(started); err != nil; _, err = os.Stat(started) {
			if time.Now().After(deadline) {
				t.Fatalf("xdg-open did not start: %v", err)
			}
			time.Sleep(2 * time.Millisecond)
		}
		cancelLaunch()
		(<-posted)()
		if launchErr != nil {
			t.Fatalf("result overwritten after irreversible point: got %v, want nil", launchErr)
		}

		// Portal session failure with ctx canceled returns ErrCanceled without falling back to xdg-open.
		_ = os.Remove(logFile)
		if err := os.WriteFile(xdgOpen, []byte("#!/bin/sh\necho \"$1\" >> "+logFile+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		sampleFile := filepath.Join(dir, "sample.txt")
		if err := os.WriteFile(sampleFile, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		var runSvc Services
		for _, tc := range []struct {
			name string
			fn   func(context.Context) error
		}{
			{"RunExternalURL session cancel", func(ctx context.Context) error { return runSvc.RunExternalURL(ctx, "https://example.com/s", "", "") }},
			{"RunExternalFile session cancel", func(ctx context.Context) error { return runSvc.RunExternalFile(ctx, sampleFile, "", "") }},
		} {
			hit := false
			for flipAt := int32(3); flipAt <= 6; flipAt++ {
				_ = os.Remove(logFile)
				base, cancel := context.WithCancel(context.Background())
				fc := &flipCancelCtx{Context: base, flipAt: flipAt, cancel: cancel}
				err := tc.fn(fc)
				canceled := base.Err() != nil
				cancel()
				if !canceled {
					break
				}
				if !errors.Is(err, platform.ErrCanceled) {
					t.Fatalf("%s flipAt=%d canceled but returned %v, want ErrCanceled", tc.name, flipAt, err)
				}
				if raw, _ := os.ReadFile(logFile); len(raw) != 0 {
					t.Fatalf("%s flipAt=%d fell back to xdg-open after cancel: %q", tc.name, flipAt, raw)
				}
				hit = true
			}
			if !hit {
				t.Fatalf("%s never mapped cancellation to ErrCanceled", tc.name)
			}
		}

		// Canceling during lookPath right before cmd.Start() aborts launchXDGOpen without starting xdg-open.
		cancelBeforeStartCtx, cancelBeforeStart := context.WithCancel(context.Background())
		if err := launchXDGOpen(cancelBeforeStartCtx, "https://example.com/before-start", "", func(string) (string, error) {
			cancelBeforeStart()
			return xdgOpen, nil
		}); !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("launchXDGOpen canceled before cmd.Start() = %v, want ErrCanceled", err)
		}
		if raw, _ := os.ReadFile(logFile); len(raw) != 0 {
			t.Fatalf("canceled portal/launchXDGOpen request invoked xdg-open: %q", raw)
		}
	})

	// Real session bus without portal owner: flipping cancel during portalInterfaceVersion
	// and callPortalRequest.AddMatchSignalContext must map to ErrCanceled without fallback.
	startTestSessionBus(t)
	logFile := filepath.Join(t.TempDir(), "fallback.log")
	dir := t.TempDir()
	xdgOpen := filepath.Join(dir, "xdg-open")
	if err := os.WriteFile(xdgOpen, []byte("#!/bin/sh\necho \"$1\" >> "+logFile+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	sampleFile := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(sampleFile, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var runSvc Services
	for _, tc := range []struct {
		name string
		fn   func(context.Context) error
	}{
		{"RunExternalURL version cancel", func(ctx context.Context) error { return runSvc.RunExternalURL(ctx, "https://example.com/v", "", "") }},
		{"RunExternalFile version cancel", func(ctx context.Context) error { return runSvc.RunExternalFile(ctx, sampleFile, "", "") }},
	} {
		// Sweep across openPortalSession and portalInterfaceVersion (flipAt=4..14).
		// Stop once flipAt exceeds the number of Err() polls so uncanceled runs are
		// not conflated with canceled fallback violations.
		hit := false
		for flipAt := int32(4); flipAt <= 14; flipAt++ {
			_ = os.Remove(logFile)
			base, cancel := context.WithCancel(context.Background())
			fc := &flipCancelCtx{Context: base, flipAt: flipAt, cancel: cancel}
			err := tc.fn(fc)
			canceled := base.Err() != nil
			cancel()
			if !canceled {
				break
			}
			if !errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("%s flipAt=%d canceled but returned %v, want ErrCanceled", tc.name, flipAt, err)
			}
			if raw, _ := os.ReadFile(logFile); len(raw) != 0 {
				t.Fatalf("%s flipAt=%d fell back to xdg-open after cancel: %q", tc.name, flipAt, raw)
			}
			hit = true
		}
		if !hit {
			t.Fatalf("%s never mapped cancellation to ErrCanceled", tc.name)
		}
	}

	// portal_linux.go AddMatchSignalContext failure with ctx canceled returns ErrCanceled.
	_ = os.Remove(logFile)
	conn := testBusConn(t)
	_ = conn.Close()
	base, cancel := context.WithCancel(context.Background())
	fc := &flipCancelCtx{Context: base, flipAt: 2, cancel: cancel}
	_, _, err := callPortalRequest(fc, conn, openURIInterface+".OpenURI", nil, func(string, map[string]dbus.Variant) []any {
		return nil
	})
	cancel()
	if !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("callPortalRequest AddMatch cancel = %v, want ErrCanceled", err)
	}
	if raw, _ := os.ReadFile(logFile); len(raw) != 0 {
		t.Fatalf("canceled portal request fell back to xdg-open: %q", raw)
	}
}

func TestServicesBindOutboundBarrier(t *testing.T) {
	// Nil receiver is a safe no-op.
	var nilSvc *Services
	nilSvc.BindOutboundBarrier(nil)

	// Shared barrier: Close() calls BeginShutdown() without draining or marking dead.
	var shared platform.OutboundBarrier
	var drained bool
	shared.Begin(context.Background(), nil, func(error) { drained = true })

	posted := make(chan func(), 4)
	svc := New("wayland", func(fn func()) { posted <- fn })
	svc.BindOutboundBarrier(&shared)
	svc.Close()
	if !shared.IsShuttingDown() || shared.PendingCount() != 1 || drained {
		t.Fatalf("shared Close overstepped host authority: shutting=%v pending=%d drained=%v",
			shared.IsShuttingDown(), shared.PendingCount(), drained)
	}
	// Host drains with its own authority afterwards.
	shared.DrainOnShutdown(nil)
	if !drained || shared.PendingCount() != 0 {
		t.Fatalf("host DrainOnShutdown did not drain shared barrier: drained=%v pending=%d",
			drained, shared.PendingCount())
	}

	// Standalone Services (unbound): Close() drains and marks its own barrier dead.
	standalone := New("x11", func(fn func()) { posted <- fn })
	var standaloneErr error
	standalone.ownOutbound.Begin(context.Background(), nil, func(err error) { standaloneErr = err })
	standalone.Close()
	if !standalone.ownOutbound.IsShuttingDown() || standalone.ownOutbound.PendingCount() != 0 || !errors.Is(standaloneErr, platform.ErrCanceled) {
		t.Fatalf("standalone Close did not drain own barrier: shutting=%v pending=%d err=%v",
			standalone.ownOutbound.IsShuttingDown(), standalone.ownOutbound.PendingCount(), standaloneErr)
	}
}
