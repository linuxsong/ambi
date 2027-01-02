//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform/dbusconn"
)

func startSilentUnixBus(t *testing.T) (addr string, accepted <-chan struct{}) {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "silent.sock")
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

	t.Cleanup(func() {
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
	})
	return "unix:path=" + sockPath, accCh
}

// startStallingAfterHelloBus finishes Auth and Hello, then stops reading so
// subsequent synchronous setup RPCs (AddMatchSignalContext / GetNameOwner) stall.
func startStallingAfterHelloBus(t *testing.T) (addr string, helloServed <-chan struct{}) {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "post-hello-stall.sock")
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
				serveHelloThenStall(c, markServed, stopCh)
			})
		}
	})

	t.Cleanup(func() {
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
	})
	return "unix:path=" + sockPath, served
}

func serveHelloThenStall(c *net.UnixConn, markServed func(), stopCh chan struct{}) {
	rd := bufio.NewReader(c)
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
			var head [16]byte
			if _, err := io.ReadFull(rd, head[:]); err != nil {
				return
			}
			var order binary.ByteOrder = binary.LittleEndian
			if head[0] == 'B' {
				order = binary.BigEndian
			}
			bodyLen := order.Uint32(head[4:8])
			serial := order.Uint32(head[8:12])
			headerLen := order.Uint32(head[12:16])
			padded := (headerLen + 7) &^ 7
			if _, err := io.CopyN(io.Discard, rd, int64(padded)+int64(bodyLen)); err != nil {
				return
			}
			if err := writeTestHelloReply(c, serial); err != nil {
				return
			}
			markServed()
			<-stopCh
			return
		}
	}
}

func writeTestHelloReply(w io.Writer, replySerial uint32) error {
	name := ":1.1"
	var body bytes.Buffer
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

func TestATSPIWatcherStalledSessionAuthUnblockedOnCancel(t *testing.T) {
	sessAddr, accepted := startSilentUnixBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", sessAddr)

	exited := make(chan struct{}, 1)
	w := newATSPIWatcher()
	w.readEnvAddr = func() string { return "" }
	w.onWatcherExit = func(uint64) {
		select {
		case exited <- struct{}{}:
		default:
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		w.subscribe(ctx, false, func(ATSPIStatus) {})
	}()

	waitChan(t, accepted, "session silent socket accept")
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	cancel()
	waitChanShort := func(ch <-chan struct{}, desc string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(200 * time.Millisecond):
			t.Fatalf("%s took > 200ms after cancel", desc)
		}
	}
	waitChanShort(subDone, "subscriber exit")
	waitChanShort(exited, "watcher exit")
	if elapsed := time.Since(start); elapsed >= 200*time.Millisecond {
		t.Fatalf("stalled session auth cancel took %v, want < 200ms", elapsed)
	}
}

func TestATSPIWatcherStalledRegistryAuthUnblockedOnCancel(t *testing.T) {
	regAddr, accepted := startSilentUnixBus(t)

	exited := make(chan struct{}, 1)
	w := newATSPIWatcher()
	w.readEnvAddr = func() string { return regAddr }
	w.onWatcherExit = func(uint64) {
		select {
		case exited <- struct{}{}:
		default:
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		w.subscribe(ctx, true, func(ATSPIStatus) {})
	}()

	waitChan(t, accepted, "registry silent socket accept")
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	cancel()
	select {
	case <-subDone:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("registry subscriber did not exit within 200ms")
	}
	select {
	case <-exited:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("registry watcher did not exit within 200ms")
	}
	if elapsed := time.Since(start); elapsed >= 200*time.Millisecond {
		t.Fatalf("stalled registry auth cancel took %v, want < 200ms", elapsed)
	}
}

func TestATSPIWatcherStalledSyncRPCAfterHandshakeUnblockedOnCancel(t *testing.T) {
	sessAddr, helloServed := startStallingAfterHelloBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", sessAddr)

	exited := make(chan struct{}, 1)
	w := newATSPIWatcher()
	w.readEnvAddr = func() string { return "" }
	w.onWatcherExit = func(uint64) {
		select {
		case exited <- struct{}{}:
		default:
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		w.subscribe(ctx, false, func(ATSPIStatus) {})
	}()

	waitChan(t, helloServed, "session Hello completed before stalled setup RPC")
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	cancel()
	select {
	case <-subDone:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("subscriber did not exit within 200ms during stalled setup RPC")
	}
	select {
	case <-exited:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("watcher did not exit within 200ms during stalled setup RPC")
	}
	if elapsed := time.Since(start); elapsed >= 200*time.Millisecond {
		t.Fatalf("stalled setup RPC cancel took %v, want < 200ms", elapsed)
	}
}

func TestSettingsWatchPortalBusStalledAuthUnblockedOnCancel(t *testing.T) {
	sessAddr, accepted := startSilentUnixBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", sessAddr)

	ctx, cancel := context.WithCancel(context.Background())
	var published atomic.Int32
	done := make(chan bool, 1)
	go func() {
		done <- watchPortalBus(ctx, []string{appearanceGroup}, func(portalValues) {
			published.Add(1)
		})
	}()

	waitChan(t, accepted, "portal silent socket accept")
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	cancel()
	select {
	case connected := <-done:
		if connected {
			t.Fatal("watchPortalBus returned true on stalled handshake cancel, want false")
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("watchPortalBus stalled handshake did not unblock within 200ms")
	}
	if elapsed := time.Since(start); elapsed >= 200*time.Millisecond {
		t.Fatalf("watchPortalBus cancel took %v, want < 200ms", elapsed)
	}
	if published.Load() != 0 {
		t.Fatalf("publish called %d times on stalled auth cancel", published.Load())
	}
}

func TestSettingsWatchPortalBusStalledSyncRPCAfterHandshakeUnblockedOnCancel(t *testing.T) {
	sessAddr, helloServed := startStallingAfterHelloBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", sessAddr)

	ctx, cancel := context.WithCancel(context.Background())
	var published atomic.Int32
	done := make(chan bool, 1)
	go func() {
		done <- watchPortalBus(ctx, []string{appearanceGroup}, func(portalValues) {
			published.Add(1)
		})
	}()

	waitChan(t, helloServed, "portal Hello completed before stalled AddMatchSignal")
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	cancel()
	select {
	case connected := <-done:
		if connected {
			t.Fatal("watchPortalBus returned true on stalled post-handshake RPC cancel, want false")
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("watchPortalBus stalled post-handshake RPC did not unblock within 200ms")
	}
	if elapsed := time.Since(start); elapsed >= 200*time.Millisecond {
		t.Fatalf("watchPortalBus post-handshake cancel took %v, want < 200ms", elapsed)
	}
	if published.Load() != 0 {
		t.Fatalf("publish called %d times on stalled post-handshake RPC cancel", published.Load())
	}
}

func TestSettingsWatchPortalBusWriteFailTriggersReconnect(t *testing.T) {
	sessAddr := startIsolatedBus(t, "")
	srvConn := dialPrivateBus(t, sessAddr)
	values := portalValues{appearanceGroup: {"color-scheme": dbus.MakeVariant(uint32(1))}}
	exportTestService(t, srvConn, portalName, portalPath, settingsInterface, &mockPortalSettingsServer{vals: values}, 0)

	origDial := dialPortalBus
	t.Cleanup(func() { dialPortalBus = origDial })

	var mu sync.Mutex
	var failFns []func()
	dialCount := make(chan int, 8)
	dialPortalBus = func(ctx context.Context, opts dbusconn.DialOptions) (*dbusconn.ManagedConn, error) {
		if opts.WriteTimeout != dbusWriteTimeout {
			t.Errorf("WriteTimeout = %v, want %v", opts.WriteTimeout, dbusWriteTimeout)
		}
		if opts.SignalHandler == nil || opts.OnWriteFail == nil {
			t.Errorf("expected SignalHandler and OnWriteFail to be set")
		}
		mu.Lock()
		failFns = append(failFns, opts.OnWriteFail)
		n := len(failFns)
		mu.Unlock()
		dialCount <- n
		return dbusconn.DialManagedUnix(ctx, sessAddr, opts)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan PortalSettings, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPortal(ctx, []string{appearanceGroup}, func(v portalValues) {
			updates <- v.desktopSettings()
		})
	}()

	waitSetting := func(want PortalSettings, desc string) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			select {
			case got := <-updates:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s", desc)
			}
		}
	}

	if n := <-dialCount; n != 1 {
		t.Fatalf("first dial count = %d, want 1", n)
	}
	wantDark := PortalSettings{HasColorScheme: true, Dark: true}
	waitSetting(wantDark, "initial dark portal setting")

	// Simulate a write timeout failure on connection 1; watchPortalBus must return
	// true so watchPreferenceBus clears stale state and reconnects cleanly.
	mu.Lock()
	fail1 := failFns[0]
	mu.Unlock()
	fail1()

	waitSetting(PortalSettings{}, "cleared state after writeFailCh")
	select {
	case n := <-dialCount:
		if n != 2 {
			t.Fatalf("second dial count = %d, want 2", n)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for reconnect dial after writeFailCh")
	}
	waitSetting(wantDark, "reconnected dark portal setting")

	// Firing the stale connection 1 callback after reconnecting must not kill connection 2.
	fail1()
	if err := srvConn.Emit(portalPath, settingsInterface+".SettingChanged", appearanceGroup, "color-scheme", dbus.MakeVariant(uint32(2))); err != nil {
		t.Fatal(err)
	}
	wantLight := PortalSettings{HasColorScheme: true, Dark: false}
	waitSetting(wantLight, "light update on live connection 2 after stale fail1")
	select {
	case n := <-dialCount:
		t.Fatalf("stale fail1 triggered unexpected reconnect dial %d", n)
	default:
	}

	// Cancelling ctx during the active loop must return promptly without clearing state.
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("watchPortal did not exit within 200ms after cancel")
	}
	if elapsed := time.Since(start); elapsed >= 200*time.Millisecond {
		t.Fatalf("watchPortal cancel took %v, want < 200ms", elapsed)
	}
	select {
	case got := <-updates:
		t.Fatalf("unexpected publish on ctx cancel: %+v", got)
	default:
	}
}

func TestATSPIWatcherWriteFailTriggersReconnect(t *testing.T) {
	t.Run("session_write_fail_and_stale_callback_isolation", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var fail1 func()
		h1, err := dialManagedConn(ctx, &portalSignals{wake: make(chan struct{}, 1)}, func(handshakeCtx context.Context, opts dbusconn.DialOptions) (*dbusconn.ManagedConn, error) {
			fail1 = opts.OnWriteFail
			return dbusconn.DialManagedUnix(handshakeCtx, sessAddr, opts)
		})
		if err != nil {
			t.Fatal(err)
		}
		if fail1 == nil {
			t.Fatal("dialManagedConn did not install OnWriteFail")
		}

		backoffCalled := make(chan struct{}, 2)
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return "" }
		w.backoffDelay = func(int) time.Duration {
			backoffCalled <- struct{}{}
			return time.Hour
		}
		w.subs[1] = &atspiSub{ctx: t.Context(), wake: make(chan struct{}, 1)}

		l := &watcherLoop{w: w, genCtx: ctx, myGen: 1}
		l.sess.conn = h1
		l.sess.owner = ":1.99"
		l.sess.ready = true
		l.sess.isEnabled = false
		defer l.sess.resetFull()

		h1Done := h1.connDone()
		done := make(chan struct{})
		go func() {
			defer close(done)
			l.run()
		}()

		// Invoke the real OnWriteFail closure created by dialManagedConn.
		fail1()
		waitChan(t, h1Done, "session conn closed by dialManagedConn OnWriteFail")
		waitChan(t, backoffCalled, "session writeFailCh backoff")

		// A delayed stale callback from h1 must not affect a newly connected h2 running in l2.
		cancel()
		waitChan(t, done, "watcherLoop exit after session writeFailCh")
		if l.sess.conn != nil || l.sess.backoffStep != 1 {
			t.Fatalf("session state = (conn=%v backoffStep=%d), want (nil, 1)", l.sess.conn, l.sess.backoffStep)
		}

		ctx2, cancel2 := context.WithCancel(context.Background())
		defer cancel2()
		h2, err := dialManagedConn(ctx2, &portalSignals{wake: make(chan struct{}, 1)}, func(handshakeCtx context.Context, opts dbusconn.DialOptions) (*dbusconn.ManagedConn, error) {
			return dbusconn.DialManagedUnix(handshakeCtx, sessAddr, opts)
		})
		if err != nil {
			t.Fatal(err)
		}
		l2 := &watcherLoop{w: w, genCtx: ctx2, myGen: 2}
		l2.sess.conn = h2
		l2.sess.owner = ":1.100"
		l2.sess.ready = true
		l2.sess.isEnabled = false
		defer l2.sess.resetFull()
		h2Done := h2.connDone()
		done2 := make(chan struct{})
		go func() {
			defer close(done2)
			l2.run()
		}()
		fail1()
		select {
		case <-h2Done:
			t.Fatal("stale session OnWriteFail closed new connection h2")
		case <-backoffCalled:
			t.Fatal("stale session OnWriteFail triggered backoff on h2")
		case <-time.After(30 * time.Millisecond):
		}
		cancel2()
		waitChan(t, done2, "watcherLoop l2 exit")
		if l2.sess.backoffStep != 0 {
			t.Fatalf("l2 session backoffStep = %d, want 0", l2.sess.backoffStep)
		}
	})

	t.Run("registry_write_fail_and_stale_callback_isolation", func(t *testing.T) {
		regAddr := startIsolatedBus(t, "")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var fail1 func()
		h1, err := dialManagedConn(ctx, &portalSignals{wake: make(chan struct{}, 1)}, func(handshakeCtx context.Context, opts dbusconn.DialOptions) (*dbusconn.ManagedConn, error) {
			fail1 = opts.OnWriteFail
			return dbusconn.DialManagedUnix(handshakeCtx, regAddr, opts)
		})
		if err != nil {
			t.Fatal(err)
		}
		if fail1 == nil {
			t.Fatal("dialManagedConn did not install OnWriteFail")
		}

		backoffCalled := make(chan struct{}, 2)
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		w.backoffDelay = func(int) time.Duration {
			backoffCalled <- struct{}{}
			return time.Hour
		}
		w.subs[1] = &atspiSub{ctx: t.Context(), compatRegistryOnly: true, wake: make(chan struct{}, 1)}

		l := &watcherLoop{w: w, genCtx: ctx, myGen: 1}
		l.reg.conn = h1
		l.reg.owner = ":1.88"
		l.reg.addr = regAddr
		defer l.reg.resetFull()

		h1Done := h1.connDone()
		done := make(chan struct{})
		go func() {
			defer close(done)
			l.run()
		}()

		// Invoke the real OnWriteFail closure created by dialManagedConn.
		fail1()
		waitChan(t, h1Done, "registry conn closed by dialManagedConn OnWriteFail")
		waitChan(t, backoffCalled, "registry writeFailCh backoff")

		// A delayed stale callback from h1 must not affect a newly connected h2 running in l2.
		cancel()
		waitChan(t, done, "watcherLoop exit after registry writeFailCh")
		if l.reg.conn != nil || l.reg.backoffStep != 1 {
			t.Fatalf("registry state = (conn=%v backoffStep=%d), want (nil, 1)", l.reg.conn, l.reg.backoffStep)
		}

		ctx2, cancel2 := context.WithCancel(context.Background())
		defer cancel2()
		h2, err := dialManagedConn(ctx2, &portalSignals{wake: make(chan struct{}, 1)}, func(handshakeCtx context.Context, opts dbusconn.DialOptions) (*dbusconn.ManagedConn, error) {
			return dbusconn.DialManagedUnix(handshakeCtx, regAddr, opts)
		})
		if err != nil {
			t.Fatal(err)
		}
		l2 := &watcherLoop{w: w, genCtx: ctx2, myGen: 2}
		l2.reg.conn = h2
		l2.reg.owner = ":1.89"
		l2.reg.addr = regAddr
		defer l2.reg.resetFull()
		h2Done := h2.connDone()
		done2 := make(chan struct{})
		go func() {
			defer close(done2)
			l2.run()
		}()
		fail1()
		select {
		case <-h2Done:
			t.Fatal("stale registry OnWriteFail closed new connection h2")
		case <-backoffCalled:
			t.Fatal("stale registry OnWriteFail triggered backoff on h2")
		case <-time.After(30 * time.Millisecond):
		}
		cancel2()
		waitChan(t, done2, "watcherLoop l2 exit")
		if l2.reg.backoffStep != 0 {
			t.Fatalf("l2 registry backoffStep = %d, want 0", l2.reg.backoffStep)
		}
	})
}
