//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"net"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestParseUnixBusAddress(t *testing.T) {
	valid := []struct {
		name string
		raw  string
		want []UnixEndpoint
	}{
		{
			name: "single_path_with_guid",
			raw:  "unix:path=/tmp/atspi%20bus/sock,guid=0123456789abcdef",
			want: []UnixEndpoint{{DialAddr: "/tmp/atspi bus/sock", IsAbstract: false}},
		},
		{
			name: "single_abstract",
			raw:  "unix:abstract=/tmp/dbus-abc,guid=deadbeef",
			want: []UnixEndpoint{{DialAddr: "@/tmp/dbus-abc", IsAbstract: true}},
		},
		{
			name: "skip_non_unix_keep_multiple",
			raw:  "tcp:host=127.0.0.1,port=1234;unix:path=/run/user/1000/at-spi/bus;;unix:abstract=a11y",
			want: []UnixEndpoint{
				{DialAddr: "/run/user/1000/at-spi/bus", IsAbstract: false},
				{DialAddr: "@a11y", IsAbstract: true},
			},
		},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseUnixBusAddress(tc.raw)
			if err != nil {
				t.Fatalf("ParseUnixBusAddress(%q) error: %v", tc.raw, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseUnixBusAddress(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"only_non_unix", "tcp:host=127.0.0.1,port=5555"},
		{"empty_unix_params", "unix:"},
		{"missing_equals", "unix:path"},
		{"empty_key", "unix:=foo"},
		{"bad_percent_escape", "unix:path=/tmp/%zz"},
		{"nul_byte_in_path", "unix:path=/tmp/a%00b"},
		{"nul_byte_in_guid", "unix:path=/tmp/a,guid=1%002"},
		{"empty_path", "unix:path="},
		{"relative_path", "unix:path=tmp/sock"},
		{"at_prefixed_path", "unix:path=@abstract"},
		{"duplicate_path", "unix:path=/a,path=/b"},
		{"empty_abstract", "unix:abstract="},
		{"duplicate_abstract", "unix:abstract=a,abstract=b"},
		{"both_path_and_abstract", "unix:path=/a,abstract=b"},
		{"neither_path_nor_abstract", "unix:guid=1234"},
		{"bad_second_unix_candidate", "unix:path=/ok;unix:path=relative"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseUnixBusAddress(tc.raw); err == nil {
				t.Fatalf("ParseUnixBusAddress(%q) = %+v, want error", tc.raw, got)
			}
		})
	}
}

func startStallingDBusServer(t *testing.T, sockPath string) (helloServed <-chan struct{}, closePeers, stop func()) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	stopCh := make(chan struct{})
	var stopOnce sync.Once
	var wg sync.WaitGroup
	var mu sync.Mutex
	var conns []*net.UnixConn

	wg.Go(func() {
		for {
			c, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			wg.Go(func() {
				serveStallingDBusConn(c, served, stopCh)
			})
		}
	})

	closePeers = func() {
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	}
	stop = func() {
		stopOnce.Do(func() {
			close(stopCh)
			_ = ln.Close()
			closePeers()
		})
		wg.Wait()
	}
	t.Cleanup(stop)
	return served, closePeers, stop
}

func serveStallingDBusConn(c *net.UnixConn, served, stopCh chan struct{}) {
	_ = c.SetReadBuffer(4096)
	rd := bufio.NewReader(c)
	// Consume leading NUL credentials byte used by D-Bus EXTERNAL auth.
	if b, err := rd.ReadByte(); err != nil || b != 0 {
		return
	}
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimRight(line, "\r\n")
		switch {
		case cmd == "AUTH":
			if _, err := io.WriteString(c, "REJECTED EXTERNAL\r\n"); err != nil {
				return
			}
		case strings.HasPrefix(cmd, "AUTH "):
			if _, err := io.WriteString(c, "OK 0123456789abcdef0123456789abcdef\r\n"); err != nil {
				return
			}
		case cmd == "NEGOTIATE_UNIX_FD":
			if _, err := io.WriteString(c, "AGREE_UNIX_FD\r\n"); err != nil {
				return
			}
		case cmd == "BEGIN":
			if serial, err := readDBusCallSerial(rd); err != nil {
				return
			} else if err := writeHelloReply(c, serial); err != nil {
				return
			}
			select {
			case <-served:
			default:
				close(served)
			}
			// Intentionally stop reading until stopCh closes so the client send buffer fills.
			<-stopCh
			return
		}
	}
}

func readDBusCallSerial(rd *bufio.Reader) (uint32, error) {
	var head [16]byte
	if _, err := io.ReadFull(rd, head[:]); err != nil {
		return 0, err
	}
	var order binary.ByteOrder = binary.LittleEndian
	if head[0] == 'B' {
		order = binary.BigEndian
	}
	bodyLen := order.Uint32(head[4:8])
	serial := order.Uint32(head[8:12])
	headerLen := order.Uint32(head[12:16])
	padded := headerLen
	if padded%8 != 0 {
		padded += 8 - padded%8
	}
	if _, err := io.CopyN(io.Discard, rd, int64(padded)+int64(bodyLen)); err != nil {
		return 0, err
	}
	return serial, nil
}

func writeHelloReply(w io.Writer, replySerial uint32) error {
	// Little-endian METHOD_RETURN replying to Hello with unique name ":1.1".
	var body bytes.Buffer
	name := ":1.1"
	_ = binary.Write(&body, binary.LittleEndian, uint32(len(name)))
	body.WriteString(name)
	body.WriteByte(0)

	var fields bytes.Buffer
	// Field 5: REPLY_SERIAL (uint32)
	fields.Write([]byte{5, 1, 'u', 0})
	_ = binary.Write(&fields, binary.LittleEndian, replySerial)
	// Field 8: SIGNATURE ("s")
	fields.Write([]byte{8, 1, 'g', 0, 1, 's', 0, 0})
	// Field 6: DESTINATION (":1.1")
	fields.Write([]byte{6, 1, 's', 0})
	_ = binary.Write(&fields, binary.LittleEndian, uint32(len(name)))
	fields.WriteString(name)
	fields.WriteByte(0)
	// Field 7: SENDER ("org.freedesktop.DBus")
	for fields.Len()%8 != 0 {
		fields.WriteByte(0)
	}
	sender := "org.freedesktop.DBus"
	fields.Write([]byte{7, 1, 's', 0})
	_ = binary.Write(&fields, binary.LittleEndian, uint32(len(sender)))
	fields.WriteString(sender)
	fields.WriteByte(0)

	headerLen := uint32(fields.Len())
	for fields.Len()%8 != 0 {
		fields.WriteByte(0)
	}

	var pkt bytes.Buffer
	pkt.Write([]byte{'l', 2, 1, 1}) // METHOD_RETURN, NO_REPLY_EXPECTED, proto 1
	_ = binary.Write(&pkt, binary.LittleEndian, uint32(body.Len()))
	_ = binary.Write(&pkt, binary.LittleEndian, uint32(1))
	_ = binary.Write(&pkt, binary.LittleEndian, headerLen)
	pkt.Write(fields.Bytes())
	pkt.Write(body.Bytes())
	_, err := w.Write(pkt.Bytes())
	return err
}

func waitGoroutines(t *testing.T, base int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= base {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutines leaked: got %d, base %d", runtime.NumGoroutine(), base)
}

func TestManagedConnCloseUnblocksStalledEmit(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "bus.sock")
	missingPath := filepath.Join(dir, "missing.sock")
	served, _, stopServer := startStallingDBusServer(t, sockPath)

	// Verify nil receiver safety and fallback across multiple candidates.
	var nilMC *ManagedConn
	if nilMC.Conn() != nil || nilMC.Close() != nil {
		t.Fatal("nil ManagedConn methods should be safe no-ops")
	}

	rawAddr := "unix:path=" + missingPath + ";unix:path=" + sockPath
	mc, err := DialManagedUnix(nil, rawAddr, DialOptions{}) //nolint:staticcheck // Intentionally verifies nil handshakeCtx normalization.
	if err != nil {
		t.Fatalf("DialManagedUnix fallback failed: %v", err)
	}
	if mc.Conn() == nil {
		t.Fatal("ManagedConn.Conn() returned nil")
	}
	<-served

	// Shrink client SO_SNDBUF so Emit reliably blocks against the stalled peer.
	if raw, err := mc.uconn.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 4096)
		})
	}

	// First send a tiny probe signal to prove the connection is writable, then stall with large payloads.
	if err := mc.Conn().Emit("/org/test", "org.test.Probe", "hi"); err != nil {
		t.Fatalf("probe Emit failed: %v", err)
	}

	payload := strings.Repeat("X", 64*1024)
	emitErr := make(chan error, 1)
	var emitAttempts atomic.Int64
	var lastProgress atomic.Int64
	lastProgress.Store(time.Now().UnixNano())
	go func() {
		for range 4096 {
			emitAttempts.Add(1)
			if err := mc.Conn().Emit("/org/test", "org.test.Stall", payload); err != nil {
				emitErr <- err
				return
			}
			lastProgress.Store(time.Now().UnixNano())
		}
		emitErr <- errors.New("emit loop unexpectedly never blocked")
	}()

	// Wait deterministically until an entered Emit stops returning (>80ms stalled inside socket write).
	stallDeadline := time.Now().Add(3 * time.Second)
	for {
		select {
		case err := <-emitErr:
			t.Fatalf("Emit failed before Close (attempts=%d): %v", emitAttempts.Load(), err)
		default:
		}
		if emitAttempts.Load() > 0 && time.Since(time.Unix(0, lastProgress.Load())) >= 80*time.Millisecond {
			break
		}
		if time.Now().After(stallDeadline) {
			t.Fatalf("Emit did not stall within 3s (attempts=%d)", emitAttempts.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}

	closeStart := time.Now()
	closeErr := mc.Close()
	closeElapsed := time.Since(closeStart)
	if closeErr != nil {
		t.Fatalf("ManagedConn.Close() = %v, want nil", closeErr)
	}
	if closeElapsed >= 500*time.Millisecond {
		t.Fatalf("ManagedConn.Close() took %v, want < 500ms", closeElapsed)
	}

	select {
	case err := <-emitErr:
		if err == nil {
			t.Fatal("stalled Emit returned nil after Close")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stalled Emit did not unblock within 500ms after Close")
	}
	if err := mc.Close(); err != nil {
		t.Fatalf("second Close() = %v, want nil", err)
	}
	stopServer()
	waitGoroutines(t, baseGoroutines)

	t.Run("peer_closed_first_ignores_net_err_closed", func(t *testing.T) {
		sock2 := filepath.Join(t.TempDir(), "bus2.sock")
		served2, closePeers2, stop2 := startStallingDBusServer(t, sock2)
		mc2, err := DialManagedUnix(context.Background(), "unix:path="+sock2, DialOptions{})
		if err != nil {
			t.Fatal(err)
		}
		<-served2
		closePeers2()
		select {
		case <-mc2.Conn().Context().Done():
		case <-time.After(2 * time.Second):
			t.Fatal("client did not observe peer EOF")
		}
		if err := mc2.Close(); err != nil {
			t.Fatalf("Close after peer EOF = %v, want nil", err)
		}
		stop2()
	})

	t.Run("connect_hook_error_cleans_socket_and_goroutines", func(t *testing.T) {
		base := runtime.NumGoroutine()
		sockErr := filepath.Join(t.TempDir(), "bus-err.sock")
		_, _, stopErr := startStallingDBusServer(t, sockErr)
		origConnect := connectUnixHook
		defer func() { connectUnixHook = origConnect }()
		wantErr := errors.New("simulated handshake failure")
		var captured *net.UnixConn
		connectUnixHook = func(rwc *guardedUnixRWC, opts ...dbus.ConnOption) (*dbus.Conn, error) {
			captured = rwc.uconn
			return nil, wantErr
		}
		mcErr, err := DialManagedUnix(context.Background(), "unix:path="+sockErr, DialOptions{})
		if !errors.Is(err, wantErr) || mcErr != nil {
			t.Fatalf("DialManagedUnix = (%v, %v), want (nil, %v)", mcErr, err, wantErr)
		}
		if captured == nil {
			t.Fatal("expected captured unix conn")
		}
		if _, err := captured.Write([]byte{0}); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("captured uconn write err = %v, want net.ErrClosed", err)
		}
		stopErr()
		waitGoroutines(t, base)
	})

	t.Run("post_handshake_cancel_stop_false_branch", func(t *testing.T) {
		sock3 := filepath.Join(t.TempDir(), "bus3.sock")
		_, _, stop3 := startStallingDBusServer(t, sock3)
		defer stop3()
		origConnect := connectUnixHook
		defer func() { connectUnixHook = origConnect }()

		ctx, cancel := context.WithCancel(context.Background())
		var captured *net.UnixConn
		connectUnixHook = func(rwc *guardedUnixRWC, opts ...dbus.ConnOption) (*dbus.Conn, error) {
			captured = rwc.uconn
			conn, err := origConnect(rwc, opts...)
			// Cancel after defaultConnectUnix succeeds so context.AfterFunc runs and stop() returns false.
			cancel()
			time.Sleep(20 * time.Millisecond)
			return conn, err
		}
		mc3, err := DialManagedUnix(ctx, "unix:path="+sock3, DialOptions{})
		if !errors.Is(err, context.Canceled) || mc3 != nil {
			t.Fatalf("DialManagedUnix = (%v, %v), want (nil, context.Canceled)", mc3, err)
		}
		if captured == nil {
			t.Fatal("expected captured unix conn")
		}
		if _, err := captured.Write([]byte{0}); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("captured uconn write err = %v, want net.ErrClosed", err)
		}
	})

	t.Run("cancelled_ctx_short_circuits_candidates", func(t *testing.T) {
		origDial := dialUnixHook
		defer func() { dialUnixHook = origDial }()
		calls := 0
		dialUnixHook = func(ctx context.Context, addr string) (net.Conn, error) {
			calls++
			return nil, errors.New("unreachable")
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := DialManagedUnix(ctx, "unix:path=/a;unix:path=/b", DialOptions{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("DialManagedUnix cancelled err = %v, want context.Canceled", err)
		}
		if calls != 0 {
			t.Fatalf("dial attempts = %d, want 0", calls)
		}
	})
}

func TestGuardedUnixRWC(t *testing.T) {
	newPair := func(t *testing.T) (client, server *net.UnixConn) {
		t.Helper()
		sock := filepath.Join(t.TempDir(), "rwc.sock")
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		accepted := make(chan *net.UnixConn, 1)
		go func() {
			c, err := ln.AcceptUnix()
			if err == nil {
				accepted <- c
			}
		}()
		c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		s := <-accepted
		t.Cleanup(func() { _ = c.Close(); _ = s.Close() })
		return c, s
	}

	t.Run("first_nul_sends_ucred_and_accumulates_tail", func(t *testing.T) {
		client, server := newPair(t)
		// Linux requires SO_PASSCRED on the receiving stream socket to observe SCM_CREDENTIALS.
		if raw, err := server.SyscallConn(); err == nil {
			_ = raw.Control(func(fd uintptr) {
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_PASSCRED, 1)
			})
		}
		rwc := newGuardedUnixRWC(client, 500*time.Millisecond, nil)
		payload := []byte{0, 'A', 'U', 'T', 'H'}
		gotCh := make(chan struct {
			data   []byte
			hasOOB bool
			err    error
		}, 1)
		go func() {
			buf := make([]byte, 32)
			oob := make([]byte, 128)
			n, oobn, _, _, err := server.ReadMsgUnix(buf, oob)
			if err != nil {
				gotCh <- struct {
					data   []byte
					hasOOB bool
					err    error
				}{err: err}
				return
			}
			scms, err := syscall.ParseSocketControlMessage(oob[:oobn])
			hasCred := false
			if err == nil {
				for _, m := range scms {
					if _, err := syscall.ParseUnixCredentials(&m); err == nil {
						hasCred = true
					}
				}
			}
			data := append([]byte(nil), buf[:n]...)
			if len(data) < len(payload) {
				rest := make([]byte, len(payload)-len(data))
				if _, err := io.ReadFull(server, rest); err == nil {
					data = append(data, rest...)
				}
			}
			gotCh <- struct {
				data   []byte
				hasOOB bool
				err    error
			}{data: data, hasOOB: hasCred}
		}()
		n, err := rwc.Write(payload)
		if err != nil || n != len(payload) {
			t.Fatalf("Write(payload) = (%d, %v), want (%d, nil)", n, err, len(payload))
		}
		if !rwc.credSent {
			t.Fatal("credSent was not set after initial NUL write")
		}
		got := <-gotCh
		if got.err != nil || !got.hasOOB || !bytes.Equal(got.data, payload) {
			t.Fatalf("server read = (data=%q hasOOB=%v err=%v)", got.data, got.hasOOB, got.err)
		}
		// Subsequent write takes normal uconn.Write path and Close is idempotent.
		if n, err := rwc.Write([]byte("OK")); err != nil || n != 2 {
			t.Fatalf("second Write = (%d, %v), want (2, nil)", n, err)
		}
		if err := rwc.Close(); err != nil {
			t.Fatalf("first Close = %v, want nil", err)
		}
		if err := rwc.Close(); err != nil {
			t.Fatalf("second Close = %v, want nil", err)
		}
		if _, err := rwc.Write([]byte("X")); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Write after Close = %v, want net.ErrClosed", err)
		}
	})

	t.Run("write_timeout_closes_socket_and_notifies_once_without_deadlock", func(t *testing.T) {
		client, server := newPair(t)
		_ = server.SetReadBuffer(4096)
		if raw, err := client.SyscallConn(); err == nil {
			_ = raw.Control(func(fd uintptr) {
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 4096)
			})
		}
		var failCalls atomic.Int32
		failCh := make(chan struct{}, 2)
		rwc := newGuardedUnixRWC(client, 40*time.Millisecond, func() {
			failCalls.Add(1)
			select {
			case failCh <- struct{}{}:
			default:
			}
		})
		// Mark credentials already sent so we stall directly on normal writes.
		rwc.credSent = true
		chunk := bytes.Repeat([]byte{'Z'}, 64*1024)
		var writeErr error
		for range 128 {
			if _, err := rwc.Write(chunk); err != nil {
				writeErr = err
				break
			}
		}
		if writeErr == nil {
			t.Fatal("expected write timeout error on stalled socket")
		}
		select {
		case <-failCh:
		case <-time.After(time.Second):
			t.Fatal("onWriteFail was not invoked")
		}
		// Concurrent Close after failure must stay idempotent and not notify again.
		if err := rwc.Close(); err != nil {
			t.Fatalf("Close after timeout = %v, want nil", err)
		}
		if _, err := rwc.Write([]byte("late")); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Write after timeout = %v, want net.ErrClosed", err)
		}
		if got := failCalls.Load(); got != 1 {
			t.Fatalf("onWriteFail count = %d, want 1", got)
		}
	})

	t.Run("set_write_deadline_error_branch", func(t *testing.T) {
		client, _ := newPair(t)
		var failCalls atomic.Int32
		failCh := make(chan struct{}, 1)
		rwc := newGuardedUnixRWC(client, 50*time.Millisecond, func() {
			failCalls.Add(1)
			failCh <- struct{}{}
		})
		// Close the underlying UnixConn behind guardedUnixRWC to hit SetWriteDeadline error.
		_ = client.Close()
		if _, err := rwc.Write([]byte("boom")); err == nil {
			t.Fatal("expected SetWriteDeadline error on closed underlying socket")
		}
		select {
		case <-failCh:
		case <-time.After(time.Second):
			t.Fatal("async onWriteFail was not invoked")
		}
		if failCalls.Load() != 1 {
			t.Fatalf("onWriteFail count = %d, want 1", failCalls.Load())
		}
	})

	t.Run("commit_candidate_rejects_failed_or_terminated", func(t *testing.T) {
		client, _ := newPair(t)
		rwc := newGuardedUnixRWC(client, 50*time.Millisecond, nil)
		_ = client.Close()
		if _, err := rwc.Write([]byte("fail")); err == nil {
			t.Fatal("expected Write error")
		}
		called := false
		if rwc.commitCandidate(func() { called = true }) {
			t.Fatal("commitCandidate unexpectedly succeeded after failure")
		}
		if called {
			t.Fatal("commitCandidate must not invoke callback on rejected commit")
		}

		client2, _ := newPair(t)
		rwc2 := newGuardedUnixRWC(client2, 50*time.Millisecond, nil)
		if rwc2.recordTerminate() {
			t.Fatal("uncommitted recordTerminate must not forward")
		}
		if rwc2.commitCandidate(func() { called = true }) {
			t.Fatal("commitCandidate unexpectedly succeeded after terminate")
		}
		if called {
			t.Fatal("commitCandidate must not invoke callback after terminate")
		}
	})
}

type termSignalHandler struct {
	terminated atomic.Int32
}

func (h *termSignalHandler) DeliverSignal(string, string, *dbus.Signal) {}
func (h *termSignalHandler) Terminate()                                 { h.terminated.Add(1) }

func TestDialManagedUnixWriteFailAndTerminatorIsolation(t *testing.T) {
	startRejectingAuthServer := func(t *testing.T, sock string) func() {
		t.Helper()
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			c, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			// Drop connection right after client starts AUTH so real dbus.Conn.Auth fails and closes.
			buf := make([]byte, 32)
			_, _ = c.Read(buf)
			_ = c.Close()
		})
		return func() {
			_ = ln.Close()
			wg.Wait()
		}
	}

	t.Run("auth_failure_does_not_terminate_shared_router_or_signal_handler", func(t *testing.T) {
		badSock := filepath.Join(t.TempDir(), "bad-auth.sock")
		stopBad := startRejectingAuthServer(t, badSock)
		defer stopBad()

		goodAddr := startIsolatedBus(t)
		regConn := dialPrivateBus(t, goodAddr)
		clientConn := dialPrivateBus(t, goodAddr)

		var snapPtr atomic.Pointer[busSnapshot]
		var nextID, nextInc atomic.Uint64
		q := newEpochWriteQueue(2, 11)
		btn := &platform.AXNode{ID: "btn", Role: "button", Checked: -1, Actions: []string{"focus"}}
		win := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{btn}}
		ws, _ := buildWindowSnapshot(1, 11, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
		ws.queue = q
		snapPtr.Store(&busSnapshot{connGen: 2, windows: map[uint64]*winSnapshot{11: ws}, rootEpochs: []uint64{11}, sortedEpochs: []uint64{11}})
		var btnID uint64
		for _, n := range ws.nodes {
			if n.accessibleID == "btn" {
				btnID = n.id
			}
		}

		var axCalls atomic.Int32
		router := newConnRouter(2, &snapPtr, func(_ uint64, queue *epochWriteQueue) {
			go func() {
				if slot := queue.drainReady(); slot != nil {
					axCalls.Add(1)
					queue.settle(slot.seq, true)
				}
			}()
		}, 500*time.Millisecond, func() {})
		sigHandler := &termSignalHandler{}
		var failCalls atomic.Int32

		rawAddr := "unix:path=" + badSock + ";" + goodAddr
		mc, err := DialManagedUnix(context.Background(), rawAddr, DialOptions{
			Handler:             router,
			SignalHandler:       sigHandler,
			IncomingInterceptor: router.IncomingInterceptor,
			WriteTimeout:        300 * time.Millisecond,
			OnWriteFail:         func() { failCalls.Add(1) },
		})
		if err != nil {
			t.Fatalf("DialManagedUnix fallback failed: %v", err)
		}
		if failCalls.Load() != 0 {
			t.Fatalf("failing candidate 1 poisoned OnWriteFail: %d", failCalls.Load())
		}
		if router.terminated.Load() || sigHandler.terminated.Load() != 0 {
			t.Fatalf("failing candidate 1 terminated shared handlers: router=%v sig=%d", router.terminated.Load(), sigHandler.terminated.Load())
		}
		select {
		case <-router.done:
			t.Fatal("router.done was closed by failing candidate 1")
		default:
		}

		busName := mc.Conn().Names()[0]
		router.setBusName(busName)
		router.setExpectedRegistryOwner(regConn.Names()[0])
		if err := regConn.Object(busName, appRootPath).Call(propsIface+".Set", 0, applicationIface, "Id", dbus.MakeVariant(int32(9))).Err; err != nil {
			t.Fatalf("Properties.Set(Application.Id) failed on candidate 2: %v", err)
		}
		var focused bool
		if err := clientConn.Object(busName, formatNodePath(11, btnID)).Call(componentIface+".GrabFocus", 0).Store(&focused); err != nil || !focused || axCalls.Load() != 1 {
			t.Fatalf("GrabFocus on candidate 2 = (%v, err=%v, axCalls=%d)", focused, err, axCalls.Load())
		}

		// Closing the committed candidate 2 must forward Terminate() to both handlers.
		if err := mc.Close(); err != nil {
			t.Fatalf("mc.Close() err = %v", err)
		}
		if !router.terminated.Load() || sigHandler.terminated.Load() != 1 {
			t.Fatalf("committed close did not forward Terminate: router=%v sig=%d", router.terminated.Load(), sigHandler.terminated.Load())
		}
	})

	t.Run("commit_candidate_failure_does_not_terminate_shared_handlers", func(t *testing.T) {
		goodSock := filepath.Join(t.TempDir(), "good.sock")
		_, _, stopGood := startStallingDBusServer(t, goodSock)
		defer stopGood()

		origConnect := connectUnixHook
		defer func() { connectUnixHook = origConnect }()
		connectUnixHook = func(rwc *guardedUnixRWC, opts ...dbus.ConnOption) (*dbus.Conn, error) {
			conn, err := origConnect(rwc, opts...)
			if err != nil {
				return nil, err
			}
			rwc.deadlineMu.Lock()
			rwc.failed = true
			rwc.deadlineMu.Unlock()
			return conn, nil
		}

		var snapPtr atomic.Pointer[busSnapshot]
		router := newConnRouter(1, &snapPtr, nil, 50*time.Millisecond, func() {})
		sigHandler := &termSignalHandler{}
		var failCalls atomic.Int32

		mc, err := DialManagedUnix(context.Background(), "unix:path="+goodSock, DialOptions{
			Handler:       router,
			SignalHandler: sigHandler,
			WriteTimeout:  200 * time.Millisecond,
			OnWriteFail:   func() { failCalls.Add(1) },
		})
		if err == nil || mc != nil {
			t.Fatalf("expected DialManagedUnix error when commitCandidate fails, got (%v, %v)", mc, err)
		}
		if failCalls.Load() != 0 || router.terminated.Load() || sigHandler.terminated.Load() != 0 {
			t.Fatalf("commitCandidate failure leaked teardown: fail=%d router=%v sig=%d",
				failCalls.Load(), router.terminated.Load(), sigHandler.terminated.Load())
		}
	})
}

func TestGuardedUnixRWCWriteFailCallbackClosesManagedConnWithoutDeadlock(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "stall-cb.sock")
	served, _, stopServer := startStallingDBusServer(t, sock)
	defer stopServer()

	closedCh := make(chan error, 1)
	var mcPtr atomic.Pointer[ManagedConn]
	mc, err := DialManagedUnix(context.Background(), "unix:path="+sock, DialOptions{
		WriteTimeout: 40 * time.Millisecond,
		OnWriteFail: func() {
			if m := mcPtr.Load(); m != nil {
				closedCh <- m.Close()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mcPtr.Store(mc)
	<-served

	if raw, err := mc.uconn.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 4096)
		})
	}
	payload := strings.Repeat("Q", 64*1024)
	var emitErr error
	for range 128 {
		if err := mc.Conn().Emit("/org/test", "org.test.Stall", payload); err != nil {
			emitErr = err
			break
		}
	}
	if emitErr == nil {
		t.Fatal("expected stalled Emit to fail on write timeout")
	}
	select {
	case err := <-closedCh:
		if err != nil {
			t.Fatalf("mc.Close() inside async OnWriteFail returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("mc.Close() inside OnWriteFail deadlocked or did not run")
	}
}
