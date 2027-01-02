//go:build linux && !android && (amd64 || arm64)

package dbusconn

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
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

func TestResolveSessionBusAddress(t *testing.T) {
	t.Run("env_address_wins_without_mutation", func(t *testing.T) {
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/custom/bus")
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		got, err := ResolveSessionBusAddress()
		if err != nil || got != "unix:path=/custom/bus" {
			t.Fatalf("ResolveSessionBusAddress() = (%q, %v), want (unix:path=/custom/bus, nil)", got, err)
		}
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "unix:path=/custom/bus" {
			t.Fatalf("unexpected env mutation: %q", os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
		}
	})

	t.Run("non_unix_env_address_preserved_for_fail_closed_parser", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "bus"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "tcp:host=127.0.0.1,port=5555")
		t.Setenv("XDG_RUNTIME_DIR", dir)
		got, err := ResolveSessionBusAddress()
		if err != nil || got != "tcp:host=127.0.0.1,port=5555" {
			t.Fatalf("ResolveSessionBusAddress() = (%q, %v), want tcp address", got, err)
		}
		if _, err := DialManagedSessionBus(context.Background(), DialOptions{}); err == nil {
			t.Fatal("DialManagedSessionBus unexpectedly accepted non-unix address")
		}
	})

	t.Run("mixed_autolaunch_env_filters_autolaunch_segments", func(t *testing.T) {
		for _, tc := range []struct {
			raw  string
			want string
		}{
			{"autolaunch:;unix:path=/tmp/foo", "unix:path=/tmp/foo"},
			{"unix:path=/tmp/foo;autolaunch:scope=install-path", "unix:path=/tmp/foo"},
			{"autolaunch:;unix:path=/tmp/a;;unix:path=/tmp/b;autolaunch:", "unix:path=/tmp/a;unix:path=/tmp/b"},
		} {
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", tc.raw)
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			got, err := ResolveSessionBusAddress()
			if err != nil || got != tc.want {
				t.Fatalf("ResolveSessionBusAddress(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
			if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != tc.raw {
				t.Fatalf("unexpected env mutation: %q", os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
			}
		}
	})

	t.Run("ignores_autolaunch_and_escapes_xdg_bus_socket", func(t *testing.T) {
		// Cover space, %, comma, and non-ASCII bytes while keeping sun_path < 108 bytes.
		dir := filepath.Join(t.TempDir(), "rt %dir,中文")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		busSock := filepath.Join(dir, "bus")
		served, _, stop := startStallingDBusServer(t, busSock)
		defer stop()

		for _, envVal := range []string{"", "autolaunch:", "autolaunch:;autolaunch:scope=install-path"} {
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", envVal)
			t.Setenv("XDG_RUNTIME_DIR", dir)
			got, err := ResolveSessionBusAddress()
			want := "unix:path=" + dbus.EscapeBusAddressValue(busSock)
			if err != nil || got != want {
				t.Fatalf("env=%q: ResolveSessionBusAddress() = (%q, %v), want (%q, nil)", envVal, got, err, want)
			}
			eps, err := ParseUnixBusAddress(got)
			if err != nil || len(eps) != 1 || eps[0].DialAddr != busSock {
				t.Fatalf("ParseUnixBusAddress(%q) = (%+v, %v), want DialAddr=%q", got, eps, err, busSock)
			}
			if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != envVal {
				t.Fatalf("ResolveSessionBusAddress mutated DBUS_SESSION_BUS_ADDRESS from %q to %q", envVal, os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
			}
		}

		// Verify the escaped socket address actually connects via DialManagedSessionBus.
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "autolaunch:")
		t.Setenv("XDG_RUNTIME_DIR", dir)
		mc, err := DialManagedSessionBus(context.Background(), DialOptions{WriteTimeout: 500 * time.Millisecond})
		if err != nil {
			t.Fatalf("DialManagedSessionBus on escaped XDG socket failed: %v", err)
		}
		<-served
		if err := mc.Close(); err != nil {
			t.Fatalf("mc.Close() = %v, want nil", err)
		}
	})

	t.Run("skips_regular_file_bus_and_falls_back_to_dbus_session", func(t *testing.T) {
		dir := t.TempDir()
		// A regular file named "bus" must be skipped because ModeSocket is unset.
		if err := os.WriteFile(filepath.Join(dir, "bus"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		content := "DBUS_SESSION_BUS_ADDRESS=autolaunch:\r\n" +
			"DBUS_SESSION_BUS_ADDRESS=\r\n" +
			"DBUS_SESSION_BUS_ADDRESS=autolaunch:;unix:abstract=/tmp/dbus-legacy\r\n" +
			"DBUS_SESSION_BUS_PID=42\n"
		if err := os.WriteFile(filepath.Join(dir, "dbus-session"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		t.Setenv("XDG_RUNTIME_DIR", dir)
		got, err := ResolveSessionBusAddress()
		if err != nil || got != "unix:abstract=/tmp/dbus-legacy" {
			t.Fatalf("ResolveSessionBusAddress() = (%q, %v), want unix:abstract=/tmp/dbus-legacy", got, err)
		}
	})

	t.Run("empty_or_relative_xdg_uses_uid_fallback_and_missing_errors", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			xdg  string
			uid  int
		}{
			{"empty", "", 65534},
			{"relative", "relative/runtime", 65533},
		} {
			t.Run(tc.name, func(t *testing.T) {
				gotUID := -1
				_, err := resolveSessionBusAddress(func(key string) string {
					if key == "XDG_RUNTIME_DIR" {
						return tc.xdg
					}
					return ""
				}, func() int {
					gotUID = tc.uid
					return gotUID
				})
				if gotUID != tc.uid {
					t.Fatalf("getuid not invoked for XDG_RUNTIME_DIR=%q: got %d, want %d", tc.xdg, gotUID, tc.uid)
				}
				if err == nil {
					t.Logf("host unexpectedly had /run/user/%d bus", tc.uid)
				}
			})
		}

		dir := t.TempDir()
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "autolaunch:")
		t.Setenv("XDG_RUNTIME_DIR", dir)
		if _, err := ResolveSessionBusAddress(); err == nil {
			t.Fatal("expected error when no session bus address source exists")
		}
		if _, err := DialManagedSessionBus(context.Background(), DialOptions{}); err == nil {
			t.Fatal("expected DialManagedSessionBus error when session bus address is missing")
		}
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "autolaunch:" {
			t.Fatalf("unexpected env mutation: %q", os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
		}
	})

	t.Run("dial_session_bus_cancelled_and_nil_ctx", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := DialManagedSessionBus(ctx, DialOptions{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("DialManagedSessionBus(cancelled) err = %v, want context.Canceled", err)
		}

		sockPath := filepath.Join(t.TempDir(), "session.sock")
		served, _, stop := startStallingDBusServer(t, sockPath)
		defer stop()
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+sockPath)
		mc, err := DialManagedSessionBus(nil, DialOptions{}) //nolint:staticcheck // Intentionally verifies nil handshakeCtx normalization.
		if err != nil {
			t.Fatalf("DialManagedSessionBus(nil) failed: %v", err)
		}
		<-served
		if err := mc.Close(); err != nil {
			t.Fatalf("mc.Close() = %v, want nil", err)
		}
	})
}

func startSilentAcceptServer(t *testing.T, sockPath string) (accepted <-chan struct{}, stop func()) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	accCh := make(chan struct{})
	stopCh := make(chan struct{})
	var accOnce sync.Once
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
			accOnce.Do(func() {
				close(accCh)
			})
			wg.Go(func() {
				<-stopCh
				_ = c.Close()
			})
		}
	})

	stop = func() {
		stopOnce.Do(func() {
			close(stopCh)
			_ = ln.Close()
			mu.Lock()
			for _, c := range conns {
				_ = c.Close()
			}
			mu.Unlock()
		})
		wg.Wait()
	}
	t.Cleanup(stop)
	return accCh, stop
}

func startStallingDBusServer(t *testing.T, sockPath string) (helloServed <-chan struct{}, closePeers, stop func()) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	stopCh := make(chan struct{})
	var servedOnce sync.Once
	markServed := func() {
		servedOnce.Do(func() {
			close(served)
		})
	}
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
				serveStallingDBusConn(c, markServed, stopCh)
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

func serveStallingDBusConn(c *net.UnixConn, markServed func(), stopCh chan struct{}) {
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
			markServed()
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
	var body bytes.Buffer
	name := ":1.1"
	_ = binary.Write(&body, binary.LittleEndian, uint32(len(name)))
	body.WriteString(name)
	body.WriteByte(0)

	var fields bytes.Buffer
	fields.Write([]byte{5, 1, 'u', 0})
	_ = binary.Write(&fields, binary.LittleEndian, replySerial)
	fields.Write([]byte{8, 1, 'g', 0, 1, 's', 0, 0})
	fields.Write([]byte{6, 1, 's', 0})
	_ = binary.Write(&fields, binary.LittleEndian, uint32(len(name)))
	fields.WriteString(name)
	fields.WriteByte(0)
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
	pkt.Write([]byte{'l', 2, 1, 1})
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

func waitEmitStalled(t *testing.T, mc *ManagedConn) <-chan error {
	t.Helper()
	if raw, err := mc.uconn.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 4096)
		})
	}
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
	stallDeadline := time.Now().Add(3 * time.Second)
	for {
		select {
		case err := <-emitErr:
			t.Fatalf("Emit failed before close (attempts=%d): %v", emitAttempts.Load(), err)
		default:
		}
		if emitAttempts.Load() > 0 && time.Since(time.Unix(0, lastProgress.Load())) >= 80*time.Millisecond {
			return emitErr
		}
		if time.Now().After(stallDeadline) {
			t.Fatalf("Emit did not stall within 3s (attempts=%d)", emitAttempts.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDialManagedUnixHandshakeStallUnblockedByCancel(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	sockPath := filepath.Join(t.TempDir(), "silent.sock")
	accepted, stopServer := startSilentAcceptServer(t, sockPath)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := DialManagedUnix(ctx, "unix:path="+sockPath, DialOptions{WriteTimeout: 5 * time.Second})
		done <- err
	}()

	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("server never accepted client connection")
	}
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("DialManagedUnix err = %v, want context.Canceled", err)
		}
		if elapsed >= 200*time.Millisecond {
			t.Fatalf("handshake cancel took %v, want < 200ms", elapsed)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stalled handshake did not unblock within 500ms")
	}
	stopServer()
	waitGoroutines(t, baseGoroutines)
}

func TestManagedConnCloseOnContextUnblocksStalledWrite(t *testing.T) {
	var nilMC *ManagedConn
	if !nilMC.CloseOnContext(context.Background())() {
		t.Fatal("nil ManagedConn.CloseOnContext stop should return true")
	}

	baseGoroutines := runtime.NumGoroutine()
	sockPath := filepath.Join(t.TempDir(), "bus.sock")
	served, _, stopServer := startStallingDBusServer(t, sockPath)

	mc, err := DialManagedUnix(context.Background(), "unix:path="+sockPath, DialOptions{})
	if err != nil {
		t.Fatalf("DialManagedUnix failed: %v", err)
	}
	if !mc.CloseOnContext(nil)() { //nolint:staticcheck // Intentionally verifies nil ctx safety.
		t.Fatal("CloseOnContext(nil) stop should return true")
	}
	<-served

	lifeCtx, cancelLife := context.WithCancel(context.Background())
	stopLife := mc.CloseOnContext(lifeCtx)
	defer stopLife()

	emitErr := waitEmitStalled(t, mc)

	start := time.Now()
	cancelLife()
	select {
	case err := <-emitErr:
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("stalled Emit returned nil after CloseOnContext cancel")
		}
		if elapsed >= 200*time.Millisecond {
			t.Fatalf("CloseOnContext cancel took %v, want < 200ms", elapsed)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stalled Emit did not unblock within 500ms after CloseOnContext cancel")
	}
	if err := mc.Close(); err != nil {
		t.Fatalf("mc.Close() after context cancel = %v, want nil", err)
	}
	stopServer()
	waitGoroutines(t, baseGoroutines)

	t.Run("stop_before_cancel_prevents_close", func(t *testing.T) {
		sock2 := filepath.Join(t.TempDir(), "bus2.sock")
		served2, _, stop2 := startStallingDBusServer(t, sock2)
		defer stop2()
		mc2, err := DialManagedUnix(context.Background(), "unix:path="+sock2, DialOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer mc2.Close()
		<-served2
		ctx2, cancel2 := context.WithCancel(context.Background())
		stop2Ctx := mc2.CloseOnContext(ctx2)
		if !stop2Ctx() {
			t.Fatal("stop2Ctx() = false before cancel, want true")
		}
		cancel2()
		time.Sleep(20 * time.Millisecond)
		if err := mc2.Conn().Emit("/org/test", "org.test.Alive", "ok"); err != nil {
			t.Fatalf("Emit failed after detached context cancelled: %v", err)
		}
	})
}

func TestManagedConnOnWriteFailCallsCloseWithoutDeadlock(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	sockPath := filepath.Join(t.TempDir(), "writefail-close.sock")
	served, _, stopServer := startStallingDBusServer(t, sockPath)

	closedDone := make(chan error, 1)
	var failCalls atomic.Int32
	var mcPtr atomic.Pointer[ManagedConn]
	mc, err := DialManagedUnix(context.Background(), "unix:path="+sockPath, DialOptions{
		WriteTimeout: 40 * time.Millisecond,
		OnWriteFail: func() {
			failCalls.Add(1)
			closedDone <- mcPtr.Load().Close()
		},
	})
	if err != nil {
		t.Fatalf("DialManagedUnix failed: %v", err)
	}
	mcPtr.Store(mc)
	<-served

	if raw, err := mc.uconn.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 4096)
		})
	}
	payload := strings.Repeat("W", 64*1024)
	var emitErr error
	for range 256 {
		if err := mc.Conn().Emit("/org/test", "org.test.Timeout", payload); err != nil {
			emitErr = err
			break
		}
	}
	if emitErr == nil {
		t.Fatal("expected write timeout error on stalled socket")
	}
	select {
	case err := <-closedDone:
		if err != nil {
			t.Fatalf("mc.Close() inside OnWriteFail = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("OnWriteFail calling ManagedConn.Close deadlocked or did not run")
	}
	if got := failCalls.Load(); got != 1 {
		t.Fatalf("OnWriteFail count = %d, want 1", got)
	}
	stopServer()
	waitGoroutines(t, baseGoroutines)
}

func TestManagedConnCloseDoesNotTriggerOnWriteFail(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	sockPath := filepath.Join(t.TempDir(), "manual-close.sock")
	served, _, stopServer := startStallingDBusServer(t, sockPath)

	var failCalls atomic.Int32
	mc, err := DialManagedUnix(context.Background(), "unix:path="+sockPath, DialOptions{
		WriteTimeout: 5 * time.Second,
		OnWriteFail: func() {
			failCalls.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("DialManagedUnix failed: %v", err)
	}
	<-served

	emitErr := waitEmitStalled(t, mc)
	if err := mc.Close(); err != nil {
		t.Fatalf("mc.Close() = %v, want nil", err)
	}
	select {
	case err := <-emitErr:
		if err == nil {
			t.Fatal("stalled Emit returned nil after manual Close")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stalled Emit did not unblock within 500ms after manual Close")
	}
	time.Sleep(30 * time.Millisecond)
	if got := failCalls.Load(); got != 0 {
		t.Fatalf("manual Close erroneously fired OnWriteFail %d time(s)", got)
	}
	stopServer()
	waitGoroutines(t, baseGoroutines)
}

func TestManagedConnCloseUnblocksStalledEmit(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "bus.sock")
	missingPath := filepath.Join(dir, "missing.sock")
	served, _, stopServer := startStallingDBusServer(t, sockPath)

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

	emitErr := waitEmitStalled(t, mc)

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

type termHandler struct {
	terminated atomic.Int32
}

func (h *termHandler) LookupObject(dbus.ObjectPath) (dbus.ServerObject, bool) { return nil, false }
func (h *termHandler) Terminate()                                             { h.terminated.Add(1) }

type plainSignalHandler struct{}

func (h *plainSignalHandler) DeliverSignal(string, string, *dbus.Signal) {}

type termSignalHandler struct {
	terminated atomic.Int32
}

func (h *termSignalHandler) DeliverSignal(string, string, *dbus.Signal) {}
func (h *termSignalHandler) Terminate()                                 { h.terminated.Add(1) }

type termSignalRegistrar struct {
	terminated atomic.Int32
	added      atomic.Int32
	removed    atomic.Int32
	lastAdded  chan<- *dbus.Signal
	lastRem    chan<- *dbus.Signal
}

func (h *termSignalRegistrar) DeliverSignal(string, string, *dbus.Signal) {}
func (h *termSignalRegistrar) Terminate()                                 { h.terminated.Add(1) }
func (h *termSignalRegistrar) AddSignal(ch chan<- *dbus.Signal) {
	h.added.Add(1)
	h.lastAdded = ch
}
func (h *termSignalRegistrar) RemoveSignal(ch chan<- *dbus.Signal) {
	h.removed.Add(1)
	h.lastRem = ch
}

func TestGatedSignalRegistrar(t *testing.T) {
	rwc := newGuardedUnixRWC(nil, 0, nil)
	ch := make(chan *dbus.Signal, 1)

	plain := &plainSignalHandler{}
	reg := &termSignalRegistrar{}
	termOnly := &termSignalHandler{}

	opts := buildCandidateConnOptions(DialOptions{SignalHandler: plain}, rwc)
	if len(opts) != 1 {
		t.Fatalf("plain opts len = %d, want 1", len(opts))
	}

	gsh := gatedSignalHandler{SignalHandler: termOnly, rwc: rwc, term: termOnly}
	if _, ok := any(gsh).(dbus.SignalRegistrar); ok {
		t.Fatal("gatedSignalHandler must not falsely implement dbus.SignalRegistrar")
	}

	gshReg := gatedSignalHandler{SignalHandler: reg, rwc: rwc, term: reg}
	gsr := gatedSignalRegistrar{gatedSignalHandler: gshReg, reg: reg}
	gsr.AddSignal(ch)
	gsr.RemoveSignal(ch)
	if reg.added.Load() != 1 || reg.removed.Load() != 1 || reg.lastAdded != ch || reg.lastRem != ch {
		t.Fatalf("gatedSignalRegistrar did not forward AddSignal/RemoveSignal: added=%d removed=%d", reg.added.Load(), reg.removed.Load())
	}

	// Before commitCandidate, Terminate must not forward.
	gsr.Terminate()
	if reg.terminated.Load() != 0 {
		t.Fatalf("uncommitted gatedSignalRegistrar forwarded Terminate: %d", reg.terminated.Load())
	}

	// Committed gatedSignalRegistrar forwards Terminate.
	rwc2 := newGuardedUnixRWC(nil, 0, nil)
	gshReg2 := gatedSignalHandler{SignalHandler: reg, rwc: rwc2, term: reg}
	gsr2 := gatedSignalRegistrar{gatedSignalHandler: gshReg2, reg: reg}
	if !rwc2.commitCandidate(nil) {
		t.Fatal("commitCandidate unexpectedly failed")
	}
	gsr2.Terminate()
	if reg.terminated.Load() != 1 {
		t.Fatalf("committed gatedSignalRegistrar did not forward Terminate: %d", reg.terminated.Load())
	}
}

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
			buf := make([]byte, 32)
			_, _ = c.Read(buf)
			_ = c.Close()
		})
		return func() {
			_ = ln.Close()
			wg.Wait()
		}
	}

	t.Run("auth_failure_does_not_terminate_shared_handlers_and_preserves_signal_registrar", func(t *testing.T) {
		badSock := filepath.Join(t.TempDir(), "bad-auth.sock")
		stopBad := startRejectingAuthServer(t, badSock)
		defer stopBad()

		goodSock := filepath.Join(t.TempDir(), "good.sock")
		served, _, stopGood := startStallingDBusServer(t, goodSock)
		defer stopGood()

		handler := &termHandler{}
		sigReg := &termSignalRegistrar{}
		var failCalls atomic.Int32

		rawAddr := "unix:path=" + badSock + ";unix:path=" + goodSock
		mc, err := DialManagedUnix(context.Background(), rawAddr, DialOptions{
			Handler:             handler,
			SignalHandler:       sigReg,
			IncomingInterceptor: func(*dbus.Message) {},
			WriteTimeout:        300 * time.Millisecond,
			OnWriteFail:         func() { failCalls.Add(1) },
		})
		if err != nil {
			t.Fatalf("DialManagedUnix fallback failed: %v", err)
		}
		<-served
		if failCalls.Load() != 0 {
			t.Fatalf("failing candidate 1 poisoned OnWriteFail: %d", failCalls.Load())
		}
		if handler.terminated.Load() != 0 || sigReg.terminated.Load() != 0 {
			t.Fatalf("failing candidate 1 terminated shared handlers: h=%d sig=%d", handler.terminated.Load(), sigReg.terminated.Load())
		}

		ch := make(chan *dbus.Signal, 1)
		mc.Conn().Signal(ch)
		mc.Conn().RemoveSignal(ch)
		if sigReg.added.Load() != 1 || sigReg.removed.Load() != 1 {
			t.Fatalf("Signal/RemoveSignal not forwarded via gatedSignalRegistrar: added=%d removed=%d", sigReg.added.Load(), sigReg.removed.Load())
		}

		if err := mc.Close(); err != nil {
			t.Fatalf("mc.Close() err = %v", err)
		}
		if handler.terminated.Load() != 1 || sigReg.terminated.Load() != 1 {
			t.Fatalf("committed close did not forward Terminate: h=%d sig=%d", handler.terminated.Load(), sigReg.terminated.Load())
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

		handler := &termHandler{}
		sigHandler := &termSignalHandler{}
		var failCalls atomic.Int32

		mc, err := DialManagedUnix(context.Background(), "unix:path="+goodSock, DialOptions{
			Handler:       handler,
			SignalHandler: sigHandler,
			WriteTimeout:  200 * time.Millisecond,
			OnWriteFail:   func() { failCalls.Add(1) },
		})
		if err == nil || mc != nil {
			t.Fatalf("expected DialManagedUnix error when commitCandidate fails, got (%v, %v)", mc, err)
		}
		if failCalls.Load() != 0 || handler.terminated.Load() != 0 || sigHandler.terminated.Load() != 0 {
			t.Fatalf("commitCandidate failure leaked teardown: fail=%d h=%d sig=%d",
				failCalls.Load(), handler.terminated.Load(), sigHandler.terminated.Load())
		}
	})
}
