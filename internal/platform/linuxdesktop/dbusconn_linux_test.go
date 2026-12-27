//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"net"
	"path/filepath"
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
			select {
			case <-accCh:
			default:
				close(accCh)
			}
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

	waitDark := func(want PortalSettings, desc string) {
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
	waitDark(wantDark, "initial dark portal setting")

	// Simulate a write timeout failure on connection 1; watchPortalBus must return
	// true so watchPreferenceBus clears stale state and reconnects cleanly.
	mu.Lock()
	fail1 := failFns[0]
	mu.Unlock()
	fail1()

	waitDark(PortalSettings{}, "cleared state after writeFailCh")
	select {
	case n := <-dialCount:
		if n != 2 {
			t.Fatalf("second dial count = %d, want 2", n)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for reconnect dial after writeFailCh")
	}
	waitDark(wantDark, "reconnected dark portal setting")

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
	t.Run("session_write_fail", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		sessMC, err := dbusconn.DialManagedUnix(t.Context(), sessAddr, dbusconn.DialOptions{WriteTimeout: dbusWriteTimeout})
		if err != nil {
			t.Fatal(err)
		}

		backoffCalled := make(chan struct{}, 2)
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return "" }
		w.backoffDelay = func(int) time.Duration {
			backoffCalled <- struct{}{}
			return time.Hour
		}
		w.subs[1] = &atspiSub{ctx: t.Context(), wake: make(chan struct{}, 1)}

		sessFail := make(chan struct{}, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		l := &watcherLoop{w: w, genCtx: ctx, myGen: 1}
		l.sess.conn = newManagedDBusConn(ctx, sessMC, sessFail)
		l.sess.owner = ":1.99"
		l.sess.ready = true
		l.sess.isEnabled = false
		defer l.sess.resetFull()

		done := make(chan struct{})
		go func() {
			defer close(done)
			l.run()
		}()

		sessFail <- struct{}{}
		waitChan(t, sessMC.Conn().Context().Done(), "session conn closed by writeFailCh")
		waitChan(t, backoffCalled, "session writeFailCh backoff")

		cancel()
		waitChan(t, done, "watcherLoop exit after session writeFailCh")
		if l.sess.conn != nil || l.sess.backoffStep != 1 {
			t.Fatalf("session state = (conn=%v backoffStep=%d), want (nil, 1)", l.sess.conn, l.sess.backoffStep)
		}
	})

	t.Run("registry_write_fail", func(t *testing.T) {
		regAddr := startIsolatedBus(t, "")
		regMC, err := dbusconn.DialManagedUnix(t.Context(), regAddr, dbusconn.DialOptions{WriteTimeout: dbusWriteTimeout})
		if err != nil {
			t.Fatal(err)
		}

		backoffCalled := make(chan struct{}, 2)
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		w.backoffDelay = func(int) time.Duration {
			backoffCalled <- struct{}{}
			return time.Hour
		}
		w.subs[1] = &atspiSub{ctx: t.Context(), compatRegistryOnly: true, wake: make(chan struct{}, 1)}

		regFail := make(chan struct{}, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		l := &watcherLoop{w: w, genCtx: ctx, myGen: 1}
		l.reg.conn = newManagedDBusConn(ctx, regMC, regFail)
		l.reg.owner = ":1.88"
		l.reg.addr = regAddr
		defer l.reg.resetFull()

		done := make(chan struct{})
		go func() {
			defer close(done)
			l.run()
		}()

		regFail <- struct{}{}
		waitChan(t, regMC.Conn().Context().Done(), "registry conn closed by writeFailCh")
		waitChan(t, backoffCalled, "registry writeFailCh backoff")

		cancel()
		waitChan(t, done, "watcherLoop exit after registry writeFailCh")
		if l.reg.conn != nil || l.reg.backoffStep != 1 {
			t.Fatalf("registry state = (conn=%v backoffStep=%d), want (nil, 1)", l.reg.conn, l.reg.backoffStep)
		}
	})
}
