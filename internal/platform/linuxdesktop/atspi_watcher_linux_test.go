//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestHasAnnouncementEvent(t *testing.T) {
	cases := []struct {
		events []string
		want   bool
	}{
		{[]string{"*"}, true},
		{[]string{"  *  "}, true},
		{[]string{"object"}, true},
		{[]string{"object:"}, true},
		{[]string{"object:*"}, true},
		{[]string{"Object:Announcement:"}, true},
		{[]string{"object:announcement:polite"}, true},
		{[]string{"object:state-changed", "object:announcement"}, true},
		{[]string{""}, false},
		{[]string{":::"}, false},
		{[]string{"object::foo"}, false},
		{[]string{"object:announcement-extra"}, false},
		{[]string{"object:state-changed"}, false},
		{[]string{"window:activate"}, false},
		{nil, false},
	}
	for _, tc := range cases {
		if got := HasAnnouncementEvent(tc.events); got != tc.want {
			t.Errorf("HasAnnouncementEvent(%q) = %v, want %v", tc.events, got, tc.want)
		}
	}
}

func startIsolatedBus(t *testing.T, serviceDir string) string {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon unavailable")
	}
	dir := t.TempDir()
	args := []string{"--nofork", "--print-address=1"}
	if serviceDir != "" {
		cfgPath := filepath.Join(dir, "bus.conf")
		cfg := fmt.Sprintf(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-BUS Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:tmpdir=%s</listen>
  <servicedir>%s</servicedir>
  <policy context="default">
    <allow send_destination="*"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
    <allow user="*"/>
  </policy>
</busconfig>
`, dir, serviceDir)
		if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--config-file="+cfgPath)
	} else {
		args = append(args, "--session", "--address=unix:tmpdir="+dir)
	}
	cmd := exec.Command(bin, args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(addr)
}

func dialPrivateBus(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func newBusWatcher(sessionAddr string) *atspiWatcher {
	w := newATSPIWatcher()
	w.readEnvAddr = func() string { return "" }
	w.dialSession = func(ctx context.Context, queue *portalSignals) (*dbus.Conn, error) {
		return dbus.Connect(sessionAddr, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
	}
	w.backoffDelay = func(int) time.Duration { return 30 * time.Millisecond }
	w.reqRetryDelay = func(int) time.Duration { return 25 * time.Millisecond }
	return w
}

func waitStatus(t *testing.T, ch <-chan ATSPIStatus, match func(ATSPIStatus) bool, desc string) ATSPIStatus {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		select {
		case got := <-ch:
			if match(got) {
				return got
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

func startSub(t *testing.T, w *atspiWatcher, compatOnly bool) (<-chan ATSPIStatus, context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan ATSPIStatus, 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.subscribe(ctx, compatOnly, func(s ATSPIStatus) {
			ch <- s
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return ch, cancel, done
}

func emitPropsChanged(t *testing.T, conn *dbus.Conn, iface string, changed map[string]dbus.Variant, invalidated []string) {
	t.Helper()
	if invalidated == nil {
		invalidated = []string{}
	}
	if err := conn.Emit(a11yBusPath, propsChangedSignal, iface, changed, invalidated); err != nil {
		t.Fatal(err)
	}
}

type fakeA11yBus struct {
	mu           sync.Mutex
	enabled      bool
	addr         string
	propErr      *dbus.Error
	addrErr      *dbus.Error
	propCalls    atomic.Int32
	addrCalls    atomic.Int32
	blockProp    bool
	propEntered  chan struct{}
	propRelease  chan struct{}
	onGetAddress func(call int32) (string, *dbus.Error)
}

func (f *fakeA11yBus) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	if iface != a11yStatusInterface || prop != "IsEnabled" {
		return dbus.Variant{}, dbus.NewError(dbusName+".Error.InvalidArgs", nil)
	}
	f.propCalls.Add(1)
	f.mu.Lock()
	block := f.blockProp
	entered := f.propEntered
	release := f.propRelease
	err := f.propErr
	enabled := f.enabled
	f.mu.Unlock()
	if block {
		if entered != nil {
			select {
			case <-entered:
			default:
				close(entered)
			}
		}
		<-release
	}
	if err != nil {
		return dbus.Variant{}, err
	}
	return dbus.MakeVariant(enabled), nil
}

func (f *fakeA11yBus) GetAddress() (string, *dbus.Error) {
	n := f.addrCalls.Add(1)
	f.mu.Lock()
	cb := f.onGetAddress
	err := f.addrErr
	addr := f.addr
	f.mu.Unlock()
	if cb != nil {
		return cb(n)
	}
	if err != nil {
		return "", err
	}
	return addr, nil
}

func exportFakeA11yBus(t *testing.T, conn *dbus.Conn, f *fakeA11yBus) {
	t.Helper()
	if err := conn.ExportMethodTable(map[string]any{"Get": f.Get}, a11yBusPath, propsInterface); err != nil {
		t.Fatal(err)
	}
	if err := conn.ExportMethodTable(map[string]any{"GetAddress": f.GetAddress}, a11yBusPath, a11yBusName); err != nil {
		t.Fatal(err)
	}
	requestPreferenceName(t, conn, a11yBusName)
}

type fakeRegistry struct {
	mu     sync.Mutex
	events []registryListener
}

func (r *fakeRegistry) GetRegisteredEvents() ([]registryListener, *dbus.Error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]registryListener, len(r.events))
	copy(out, r.events)
	return out, nil
}

func exportFakeRegistry(t *testing.T, conn *dbus.Conn, r *fakeRegistry) {
	t.Helper()
	if err := conn.ExportMethodTable(map[string]any{"GetRegisteredEvents": r.GetRegisteredEvents}, registryPath, registryName); err != nil {
		t.Fatal(err)
	}
	requestPreferenceName(t, conn, registryName)
}

func TestSharedATSPIWatcherNoAutoStartAndLifecycle(t *testing.T) {
	t.Run("no_autostart_with_activatable_service", func(t *testing.T) {
		svcDir := t.TempDir()
		marker := filepath.Join(t.TempDir(), "activated")
		execScript := filepath.Join(svcDir, "fake-a11y.sh")
		script := fmt.Sprintf("#!/bin/sh\necho ok > %q\nexit 1\n", marker)
		if err := os.WriteFile(execScript, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		serviceFile := fmt.Sprintf("[D-BUS Service]\nName=%s\nExec=%s\n", a11yBusName, execScript)
		if err := os.WriteFile(filepath.Join(svcDir, a11yBusName+".service"), []byte(serviceFile), 0o600); err != nil {
			t.Fatal(err)
		}

		// Positive control: confirm the .service file truly activates on StartServiceByName.
		controlAddr := startIsolatedBus(t, svcDir)
		controlConn := dialPrivateBus(t, controlAddr)
		var startReply uint32
		_ = controlConn.BusObject().Call(dbusName+".StartServiceByName", 0, a11yBusName, uint32(0)).Store(&startReply)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("positive control did not activate .service: %v", err)
		}
		_ = os.Remove(marker)

		// Negative test: shared watcher must never trigger D-Bus activation.
		busAddr := startIsolatedBus(t, svcDir)
		w := newBusWatcher(busAddr)
		ch, cancel, done := startSub(t, w, false)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s == (ATSPIStatus{}) }, "zero initial status")
		time.Sleep(150 * time.Millisecond)
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("watcher unexpectedly activated org.a11y.Bus: err=%v", err)
		}
		cancel()
		<-done
	})

	t.Run("is_enabled_false_zero_get_address_and_dual_gen_and_compat", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn := dialPrivateBus(t, regAddr)

		reg := &fakeRegistry{events: []registryListener{{Sender: ":1.9", Event: "Object:Announcement:"}}}
		exportFakeRegistry(t, regSrvConn, reg)
		bus := &fakeA11yBus{enabled: false, addr: regAddr}
		exportFakeA11yBus(t, sessSrvConn, bus)

		w := newBusWatcher(sessAddr)
		fullCh, cancelFull, fullDone := startSub(t, w, false)
		waitStatus(t, fullCh, func(s ATSPIStatus) bool {
			return s.SessionReady && !s.IsEnabled && s.BusAddress == "" && !s.RegistryReady
		}, "initial disabled status")
		time.Sleep(80 * time.Millisecond)
		if got := bus.addrCalls.Load(); got != 0 {
			t.Fatalf("GetAddress called %d times while IsEnabled=false and no compat sub", got)
		}

		// Compat sub with env unset + IsEnabled=false must still fetch address and report listeners.
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		waitStatus(t, compatCh, func(s ATSPIStatus) bool {
			return s.RegistryReady && s.ListenerCount == 1 && s.HasAnnounceListener && s.BusAddress == regAddr
		}, "compat listener count while IsEnabled=false")
		cancelCompat()
		<-compatDone

		// Enabling IsEnabled transitions to active, then disabling closes registry (2.62+ behavior).
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(true)}, nil)
		waitStatus(t, fullCh, func(s ATSPIStatus) bool {
			return s.SessionReady && s.IsEnabled && s.RegistryReady && s.ListenerCount == 1 && s.HasAnnounceListener
		}, "active status")

		// 2.52 behavior: ListenerCount drops to 0 while IsEnabled stays true -> RegistryReady stays true (PubPending).
		reg.mu.Lock()
		reg.events = nil
		reg.mu.Unlock()
		if err := regSrvConn.Emit(registryPath, registryName+".EventListenerDeregistered"); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, fullCh, func(s ATSPIStatus) bool {
			return s.IsEnabled && s.RegistryReady && s.ListenerCount == 0 && s.BusAddress == regAddr
		}, "pending status (2.52)")

		// 2.62+ behavior: IsEnabled flips back to false -> disconnects registry and clears BusAddress.
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)}, nil)
		waitStatus(t, fullCh, func(s ATSPIStatus) bool {
			return s.SessionReady && !s.IsEnabled && s.BusAddress == "" && !s.RegistryReady && s.ListenerCount == 0
		}, "disconnected status (2.62+)")

		cancelFull()
		<-fullDone
	})

	t.Run("properties_changed_filtering_invalidated_and_read_error", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		ownerConn := dialPrivateBus(t, sessAddr)
		spoofConn := dialPrivateBus(t, sessAddr)
		entered := make(chan struct{})
		release := make(chan struct{})
		bus := &fakeA11yBus{enabled: true, blockProp: true, propEntered: entered, propRelease: release}
		exportFakeA11yBus(t, ownerConn, bus)

		w := newBusWatcher(sessAddr)
		ch, cancel, done := startSub(t, w, false)
		<-entered

		// Spoofed sender, wrong interface, and unrelated property must neither update state nor cancel the in-flight read.
		emitPropsChanged(t, spoofConn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(true)}, nil)
		emitPropsChanged(t, ownerConn, "org.example.Other", map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)}, nil)
		emitPropsChanged(t, ownerConn, a11yStatusInterface, map[string]dbus.Variant{"ScreenReaderEnabled": dbus.MakeVariant(true)}, nil)
		time.Sleep(60 * time.Millisecond)
		if got := bus.propCalls.Load(); got != 1 {
			t.Fatalf("unrelated/spoofed signal triggered extra read: propCalls=%d", got)
		}
		close(release)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "initial enabled after blocked read")

		// invalidated: ["IsEnabled"] must issue a fresh Get without falsely clearing IsEnabled while in-flight.
		entered2 := make(chan struct{})
		release2 := make(chan struct{})
		bus.mu.Lock()
		bus.enabled = false
		bus.blockProp = true
		bus.propEntered = entered2
		bus.propRelease = release2
		bus.mu.Unlock()
		emitPropsChanged(t, ownerConn, a11yStatusInterface, map[string]dbus.Variant{}, []string{"IsEnabled"})
		<-entered2
		select {
		case s := <-ch:
			if !s.IsEnabled {
				t.Fatalf("invalidated prematurely flipped IsEnabled=false: %+v", s)
			}
		case <-time.After(60 * time.Millisecond):
		}
		close(release2)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && !s.IsEnabled }, "updated false after invalidated")

		// Properties.Get failure sets SessionReady=false and IsEnabled=false.
		bus.mu.Lock()
		bus.blockProp = false
		bus.propErr = dbus.NewError(dbusName+".Error.NoReply", nil)
		bus.mu.Unlock()
		emitPropsChanged(t, ownerConn, a11yStatusInterface, map[string]dbus.Variant{}, []string{"IsEnabled"})
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "SessionReady=false on Get error")

		// Transient error recovers automatically on retry.
		bus.mu.Lock()
		bus.propErr = nil
		bus.enabled = true
		bus.mu.Unlock()
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "recovered IsEnabled=true")

		cancel()
		<-done
	})

	t.Run("get_address_retry_not_killed_by_props_changed_and_owner_missing", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn := dialPrivateBus(t, regAddr)
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})

		var failFirst atomic.Bool
		failFirst.Store(true)
		firstAddrDone := make(chan struct{}, 4)
		bus := &fakeA11yBus{
			enabled: true,
			onGetAddress: func(call int32) (string, *dbus.Error) {
				if failFirst.Load() {
					firstAddrDone <- struct{}{}
					return "", dbus.NewError(dbusName+".Error.NoReply", nil)
				}
				return regAddr, nil
			},
		}
		exportFakeA11yBus(t, sessSrvConn, bus)

		retryScheduled := make(chan struct{}, 4)
		w := newBusWatcher(sessAddr)
		w.reqRetryDelay = func(int) time.Duration {
			select {
			case retryScheduled <- struct{}{}:
			default:
			}
			return 5 * time.Second
		}
		ch, cancel, done := startSub(t, w, false)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.SessionReady && s.IsEnabled && s.BusAddress == ""
		}, "enabled with failed GetAddress")
		select {
		case <-firstAddrDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first GetAddress call")
		}
		select {
		case <-retryScheduled:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for GetAddress retry backoff to be scheduled")
		}
		if bus.addrCalls.Load() != 1 {
			t.Fatalf("addrCalls=%d, want 1", bus.addrCalls.Load())
		}

		// PropertiesChanged(IsEnabled=true) during GetAddress backoff must reset and retry GetAddress immediately.
		failFirst.Store(false)
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(true)}, nil)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.SessionReady && s.IsEnabled && s.RegistryReady && s.ListenerCount == 1
		}, "GetAddress recovered after PropertiesChanged")

		// NameHasNoOwner clears owner without timed retries.
		bus.mu.Lock()
		bus.propErr = dbus.NewError(dbusName+".Error.NameHasNoOwner", nil)
		bus.mu.Unlock()
		before := bus.propCalls.Load()
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{}, []string{"IsEnabled"})
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "cleared on ownerMissing")
		time.Sleep(100 * time.Millisecond)
		if after := bus.propCalls.Load(); after != before+1 {
			t.Fatalf("ownerMissing unexpectedly retried: before=%d after=%d", before, after)
		}

		cancel()
		<-done
	})

	t.Run("registry_disconnect_throttles_get_address_before_rebind", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr2 := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn2 := dialPrivateBus(t, regAddr2)
		exportFakeRegistry(t, regSrvConn2, &fakeRegistry{events: []registryListener{{Sender: ":1.2", Event: "object"}}})

		deadAddr := "unix:path=" + filepath.Join(t.TempDir(), "dead.sock")
		var useSecond atomic.Bool
		bus := &fakeA11yBus{
			enabled: true,
			onGetAddress: func(call int32) (string, *dbus.Error) {
				if useSecond.Load() {
					return regAddr2, nil
				}
				return deadAddr, nil
			},
		}
		exportFakeA11yBus(t, sessSrvConn, bus)

		w := newBusWatcher(sessAddr)
		w.backoffDelay = func(int) time.Duration { return 180 * time.Millisecond }
		ch, cancel, done := startSub(t, w, false)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.SessionReady && s.IsEnabled && s.BusAddress == ""
		}, "enabled before dead reg backoff")
		time.Sleep(90 * time.Millisecond)
		if got := bus.addrCalls.Load(); got != 1 {
			t.Fatalf("GetAddress called %d times during reg backoff, want 1", got)
		}
		useSecond.Store(true)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.RegistryReady && s.ListenerCount == 1 && s.BusAddress == regAddr2
		}, "reconnected to second registry after backoff")

		cancel()
		<-done
	})

	t.Run("mode_switch_recycles_session_when_env_set", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		regSrvConn := dialPrivateBus(t, regAddr)
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.5", Event: "object"}}})
		sessSrvConn := dialPrivateBus(t, sessAddr)
		exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{enabled: false, addr: regAddr})

		var sessDials atomic.Int32
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		w.dialSession = func(ctx context.Context, queue *portalSignals) (*dbus.Conn, error) {
			sessDials.Add(1)
			return dbus.Connect(sessAddr, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
		}
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		waitStatus(t, compatCh, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 1 }, "compat without session")
		if got := sessDials.Load(); got != 0 {
			t.Fatalf("session dialed %d times for compat-only with env set", got)
		}
		fullCh, cancelFull, fullDone := startSub(t, w, false)
		waitStatus(t, fullCh, func(s ATSPIStatus) bool { return s.SessionReady && !s.IsEnabled && s.RegistryReady }, "full adds session")
		if got := sessDials.Load(); got != 1 {
			t.Fatalf("session dials = %d, want 1", got)
		}
		cancelFull()
		<-fullDone
		waitStatus(t, compatCh, func(s ATSPIStatus) bool { return !s.SessionReady && s.RegistryReady && s.ListenerCount == 1 }, "session recycled on return to compat")
		cancelCompat()
		<-compatDone
	})

	t.Run("stopping_handoff_and_self_cancel_no_second_callback", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{enabled: true})

		exiting := make(chan struct{})
		releaseExit := make(chan struct{})
		var activeRunners atomic.Int32
		var maxRunners atomic.Int32
		var genCount atomic.Int32

		w := newBusWatcher(sessAddr)
		w.onWatcherStart = func(uint64) {
			genCount.Add(1)
			cur := activeRunners.Add(1)
			for {
				prev := maxRunners.Load()
				if cur <= prev || maxRunners.CompareAndSwap(prev, cur) {
					break
				}
			}
		}
		w.onWatcherExit = func(gen uint64) {
			if gen == 1 {
				close(exiting)
				<-releaseExit
			}
			activeRunners.Add(-1)
		}

		ch1, cancel1, done1 := startSub(t, w, false)
		waitStatus(t, ch1, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "gen1 enabled")
		cancel1()
		<-done1
		<-exiting

		// Resubscribe while gen 1 is blocked inside watcherStopping exit.
		ch2, cancel2, done2 := startSub(t, w, false)
		select {
		case stale := <-ch2:
			t.Fatalf("gen2 subscriber received stale gen1 status: %+v", stale)
		case <-time.After(40 * time.Millisecond):
		}
		close(releaseExit)
		waitStatus(t, ch2, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "gen2 enabled after handoff")
		if genCount.Load() != 2 || maxRunners.Load() != 1 {
			t.Fatalf("genCount=%d maxRunners=%d, want 2 and 1", genCount.Load(), maxRunners.Load())
		}
		cancel2()
		<-done2

		// Self-cancel inside callback must never trigger a second callback.
		w2 := newBusWatcher(sessAddr)
		ctx, cancel := context.WithCancel(context.Background())
		var calls atomic.Int32
		doneSelf := make(chan struct{})
		go func() {
			defer close(doneSelf)
			w2.subscribe(ctx, false, func(ATSPIStatus) {
				calls.Add(1)
				cancel()
			})
		}()
		<-doneSelf
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)}, nil)
		time.Sleep(80 * time.Millisecond)
		if got := calls.Load(); got != 1 {
			t.Fatalf("self-cancelled callback invoked %d times, want 1", got)
		}

		// Cancelled SubscribeATSPIStatus returns immediately without side effects.
		cancelledCtx, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		SubscribeATSPIStatus(cancelledCtx, func(ATSPIStatus) { t.Fatal("unexpected callback on cancelled ctx") })
	})

	t.Run("session_owner_change_and_connect_disconnect_recovery", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		owner1Conn := dialPrivateBus(t, sessAddr)
		owner2Conn := dialPrivateBus(t, sessAddr)
		bus1 := &fakeA11yBus{enabled: false}
		bus2 := &fakeA11yBus{enabled: true}
		exportFakeA11yBus(t, owner1Conn, bus1)
		if err := owner2Conn.ExportMethodTable(map[string]any{"Get": bus2.Get}, a11yBusPath, propsInterface); err != nil {
			t.Fatal(err)
		}
		if err := owner2Conn.ExportMethodTable(map[string]any{"GetAddress": bus2.GetAddress}, a11yBusPath, a11yBusName); err != nil {
			t.Fatal(err)
		}

		var dialAttempts atomic.Int32
		var lastSessConn atomic.Pointer[dbus.Conn]
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return "" }
		w.backoffDelay = func(int) time.Duration { return 30 * time.Millisecond }
		w.reqRetryDelay = func(int) time.Duration { return 25 * time.Millisecond }
		w.dialSession = func(ctx context.Context, queue *portalSignals) (*dbus.Conn, error) {
			if dialAttempts.Add(1) == 1 {
				return nil, dbus.NewError(dbusName+".Error.NoReply", nil)
			}
			c, err := dbus.Connect(sessAddr, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
			if err == nil {
				lastSessConn.Store(c)
			}
			return c, err
		}

		ch, cancel, done := startSub(t, w, false)
		// First dial failure triggers handleSessionConnectFailure backoff, then second dial succeeds.
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && !s.IsEnabled }, "owner1 disabled after connect retry")
		if _, err := owner1Conn.ReleaseName(a11yBusName); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "cleared on owner1 release")

		requestPreferenceName(t, owner2Conn, a11yBusName)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "owner2 enabled after handoff")
		// Stale/wrong-sender PropertiesChanged from former owner1 must be ignored.
		emitPropsChanged(t, owner1Conn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)}, nil)
		select {
		case got := <-ch:
			t.Fatalf("former owner signal leaked: %+v", got)
		case <-time.After(60 * time.Millisecond):
		}

		// Closing the live session connection triggers handleSessionDisconnect and reconnect recovery.
		prevConn := lastSessConn.Load()
		if prevConn == nil {
			t.Fatal("expected live session connection")
		}
		_ = prevConn.Close()
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "cleared on session disconnect")
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "recovered after session disconnect")

		// Direct owner A -> B replacement while B blocks Properties.Get must immediately
		// withdraw A's snapshot so late subscribers never see stale enabled state.
		ownerAConn := dialPrivateBus(t, sessAddr)
		ownerBConn := dialPrivateBus(t, sessAddr)
		busA := &fakeA11yBus{enabled: true}
		enteredB := make(chan struct{})
		releaseB := make(chan struct{})
		busB := &fakeA11yBus{enabled: true, blockProp: true, propEntered: enteredB, propRelease: releaseB}
		if _, err := owner2Conn.ReleaseName(a11yBusName); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "cleared before ownerA")
		if err := ownerAConn.ExportMethodTable(map[string]any{"Get": busA.Get}, a11yBusPath, propsInterface); err != nil {
			t.Fatal(err)
		}
		if err := ownerAConn.ExportMethodTable(map[string]any{"GetAddress": busA.GetAddress}, a11yBusPath, a11yBusName); err != nil {
			t.Fatal(err)
		}
		if r, err := ownerAConn.RequestName(a11yBusName, dbus.NameFlagAllowReplacement|dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
			t.Fatalf("ownerA RequestName = %v, %v", r, err)
		}
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "ownerA enabled")
		if err := ownerBConn.ExportMethodTable(map[string]any{"Get": busB.Get}, a11yBusPath, propsInterface); err != nil {
			t.Fatal(err)
		}
		if err := ownerBConn.ExportMethodTable(map[string]any{"GetAddress": busB.GetAddress}, a11yBusPath, a11yBusName); err != nil {
			t.Fatal(err)
		}
		if r, err := ownerBConn.RequestName(a11yBusName, dbus.NameFlagReplaceExisting|dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
			t.Fatalf("ownerB RequestName = %v, %v", r, err)
		}
		<-enteredB
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "ownerA snapshot withdrawn on direct handoff")
		lateCh, cancelLate, lateDone := startSub(t, w, false)
		select {
		case got := <-lateCh:
			if got.SessionReady || got.IsEnabled {
				t.Fatalf("late subscriber received stale ownerA snapshot: %+v", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for late subscriber withdrawn snapshot")
		}
		close(releaseB)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "ownerB enabled after unblock")
		waitStatus(t, lateCh, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "late subscriber sees ownerB enabled")
		cancelLate()
		<-lateDone

		cancel()
		<-done
	})

	t.Run("reply_drains_queued_signals_first", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn := dialPrivateBus(t, regAddr)
		exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{enabled: true, addr: regAddr})
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})

		w := newATSPIWatcher()
		w.reqRetryDelay = func(int) time.Duration { return time.Second }

		// Registry reply must consume a queued NameOwnerChanged(empty) first and ignore the stale reply.
		regQueue := &portalSignals{wake: make(chan struct{}, 1)}
		regConn := dialPrivateBus(t, regAddr)
		staleRegCall := &dbus.Call{ResponseSequence: 11}
		lReg := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1}
		lReg.reg = registryWatcher{conn: regConn, queue: regQueue, afterSeq: 5, readCall: staleRegCall, ready: true, count: 1}
		regQueue.DeliverSignal("", "", &dbus.Signal{Sequence: 10, Name: dbusOwnerSignal, Body: []any{registryName, ":1.1", ""}})
		lReg.handleRegReply(staleRegCall)
		if lReg.reg.ready || lReg.reg.count != 0 || lReg.reg.readCall != nil {
			t.Fatalf("handleRegReply did not drain NameOwnerChanged first: %+v", lReg.reg)
		}

		// Properties.Get reply must consume a queued invalidated signal first and drop the stale call.
		sessQueue := &portalSignals{wake: make(chan struct{}, 1)}
		sessConn := dialPrivateBus(t, sessAddr)
		oldPropCall := &dbus.Call{ResponseSequence: 21}
		lProp := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1}
		lProp.sess = sessionWatcher{conn: sessConn, queue: sessQueue, owner: ":1.5", ownerSeq: 10, propSeq: 15, propCall: oldPropCall}
		sessQueue.DeliverSignal("", "", &dbus.Signal{
			Sequence: 20, Sender: ":1.5", Path: a11yBusPath, Name: propsChangedSignal,
			Body: []any{a11yStatusInterface, map[string]dbus.Variant{}, []string{"IsEnabled"}},
		})
		lProp.handlePropReply(oldPropCall)
		if lProp.sess.propSeq != 20 || lProp.sess.ready || lProp.sess.propCall == nil || lProp.sess.propCall == oldPropCall {
			t.Fatalf("handlePropReply did not drain invalidated signal first: seq=%d ready=%v sameCall=%v", lProp.sess.propSeq, lProp.sess.ready, lProp.sess.propCall == oldPropCall)
		}
		lProp.sess.stopPropCall()

		// GetAddress reply must consume a queued NameOwnerChanged(empty) first and discard the stale address.
		addrQueue := &portalSignals{wake: make(chan struct{}, 1)}
		oldAddrCall := &dbus.Call{ResponseSequence: 31}
		lAddr := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1}
		lAddr.sess = sessionWatcher{conn: sessConn, queue: addrQueue, owner: ":1.5", ownerSeq: 10, addrCall: oldAddrCall}
		addrQueue.DeliverSignal("", "", &dbus.Signal{
			Sequence: 30, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{a11yBusName, ":1.5", ""},
		})
		lAddr.handleAddrReply(oldAddrCall)
		if lAddr.sess.owner != "" || lAddr.sess.busAddr != "" || lAddr.sess.addrCall != nil {
			t.Fatalf("handleAddrReply did not drain NameOwnerChanged first: owner=%q addr=%q", lAddr.sess.owner, lAddr.sess.busAddr)
		}
	})

	t.Run("env_set_full_only_closes_registry_on_session_loss", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn := dialPrivateBus(t, regAddr)
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.3", Event: "object"}}})
		bus := &fakeA11yBus{enabled: true, addr: regAddr}
		exportFakeA11yBus(t, sessSrvConn, bus)

		var lastSessConn atomic.Pointer[dbus.Conn]
		var lastRegConn atomic.Pointer[dbus.Conn]
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		w.backoffDelay = func(int) time.Duration { return 30 * time.Millisecond }
		w.reqRetryDelay = func(int) time.Duration { return 25 * time.Millisecond }
		w.dialSession = func(ctx context.Context, queue *portalSignals) (*dbus.Conn, error) {
			c, err := dbus.Connect(sessAddr, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
			if err == nil {
				lastSessConn.Store(c)
			}
			return c, err
		}
		w.dialRegistry = func(ctx context.Context, addr string, queue *portalSignals) (*dbus.Conn, error) {
			c, err := dbus.Connect(addr, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
			if err == nil {
				lastRegConn.Store(c)
			}
			return c, err
		}

		waitRegClosed := func(c *dbus.Conn, desc string) {
			t.Helper()
			select {
			case <-c.Context().Done():
			case <-time.After(2 * time.Second):
				t.Fatalf("registry conn was not closed on %s", desc)
			}
		}

		ch, cancel, done := startSub(t, w, false)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.SessionReady && s.IsEnabled && s.RegistryReady && s.ListenerCount == 1
		}, "full active with env")
		reg1 := lastRegConn.Load()

		// 1) Owner release closes registry conn when no compat sub exists.
		if _, err := sessSrvConn.ReleaseName(a11yBusName); err != nil {
			t.Fatal(err)
		}
		waitRegClosed(reg1, "owner release")
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.RegistryReady && s.BusAddress == "" }, "cleared on owner release")

		// 2) NameHasNoOwner from Properties.Get closes registry conn.
		requestPreferenceName(t, sessSrvConn, a11yBusName)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled && s.RegistryReady }, "recovered after owner return")
		reg2 := lastRegConn.Load()
		bus.mu.Lock()
		bus.propErr = dbus.NewError(dbusName+".Error.NameHasNoOwner", nil)
		bus.mu.Unlock()
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{}, []string{"IsEnabled"})
		waitRegClosed(reg2, "NameHasNoOwner")
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.RegistryReady && s.BusAddress == "" }, "cleared on NameHasNoOwner")

		// 3) Session disconnect closes registry conn when no compat sub exists.
		bus.mu.Lock()
		bus.propErr = nil
		bus.mu.Unlock()
		_ = lastSessConn.Load().Close()
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled && s.RegistryReady }, "recovered after session reconnect")
		reg3 := lastRegConn.Load()
		_ = lastSessConn.Load().Close()
		waitRegClosed(reg3, "session disconnect")
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.RegistryReady && s.BusAddress == "" }, "cleared on session disconnect")

		// 4) With an active compat subscriber and env set, session loss keeps registry conn alive.
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled && s.RegistryReady }, "recovered before compat")
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		waitStatus(t, compatCh, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 1 }, "compat attached")
		reg4 := lastRegConn.Load()
		if _, err := sessSrvConn.ReleaseName(a11yBusName); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && s.RegistryReady && s.ListenerCount == 1 }, "compat kept registry alive")
		if reg4.Context().Err() != nil {
			t.Fatal("registry conn closed despite active compat subscriber")
		}
		cancelCompat()
		<-compatDone
		cancel()
		<-done
	})

	t.Run("req_retry_mask_orthogonal_and_stop_on_compat_exit", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn := dialPrivateBus(t, regAddr)
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.4", Event: "object"}}})

		addrHit := make(chan struct{}, 8)
		var failAddr atomic.Bool
		failAddr.Store(true)
		bus := &fakeA11yBus{
			enabled: false,
			propErr: dbus.NewError(dbusName+".Error.NoReply", nil),
			onGetAddress: func(call int32) (string, *dbus.Error) {
				addrHit <- struct{}{}
				if failAddr.Load() {
					return "", dbus.NewError(dbusName+".Error.NoReply", nil)
				}
				return regAddr, nil
			},
		}
		exportFakeA11yBus(t, sessSrvConn, bus)

		retryScheduled := make(chan struct{}, 8)
		w := newBusWatcher(sessAddr)
		w.reqRetryDelay = func(int) time.Duration {
			select {
			case retryScheduled <- struct{}{}:
			default:
			}
			return 5 * time.Second
		}

		// While Properties.Get is backed off for 5s, adding a compat sub must issue GetAddress immediately.
		fullCh, cancelFull, fullDone := startSub(t, w, false)
		waitStatus(t, fullCh, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "prop backed off")
		<-retryScheduled
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		select {
		case <-addrHit:
		case <-time.After(1 * time.Second):
			t.Fatal("first GetAddress was blocked behind Properties.Get 5s backoff")
		}
		waitStatus(t, compatCh, func(s ATSPIStatus) bool { return !s.SessionReady && !s.RegistryReady }, "addr failed while compat active")

		// Leaving compat clears reqRetryAddr and stops the 5s timer once IsEnabled succeeds.
		cancelCompat()
		<-compatDone
		bus.mu.Lock()
		bus.propErr = nil
		bus.enabled = false
		bus.mu.Unlock()
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)}, nil)
		waitStatus(t, fullCh, func(s ATSPIStatus) bool { return s.SessionReady && !s.IsEnabled }, "prop resolved after compat exit")

		// Re-adding compat now must immediately issue a fresh GetAddress rather than wait 5s.
		failAddr.Store(false)
		compatCh2, cancelCompat2, compatDone2 := startSub(t, w, true)
		select {
		case <-addrHit:
		case <-time.After(1 * time.Second):
			t.Fatal("compat re-subscribe waited on stale reqRetryTimer")
		}
		waitStatus(t, compatCh2, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 1 }, "compat recovered immediately")
		cancelCompat2()
		<-compatDone2
		cancelFull()
		<-fullDone

		// Unit check: handleAddrReply with reg.backoffActive and empty addr must not arm reqRetryTimer.
		sessConn := dialPrivateBus(t, sessAddr)
		emptyCall := &dbus.Call{ResponseSequence: 1}
		l := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1, hasCompat: true}
		l.reg.backoffActive = true
		l.sess = sessionWatcher{conn: sessConn, owner: ":1.1", addrCall: emptyCall}
		l.handleAddrReply(emptyCall)
		if l.sess.reqRetryMask != 0 || l.sess.reqRetryTimer.ch != nil {
			t.Fatalf("empty addr reply armed retry while reg.backoffActive: mask=%d", l.sess.reqRetryMask)
		}
	})

	t.Run("live_registry_disconnect_throttles_get_address_before_rebind", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regBin, err := exec.LookPath("dbus-daemon")
		if err != nil {
			t.Skip("dbus-daemon unavailable")
		}
		regCmd := exec.Command(regBin, "--session", "--nofork", "--address=unix:tmpdir="+t.TempDir(), "--print-address=1")
		regOut, err := regCmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := regCmd.Start(); err != nil {
			t.Fatal(err)
		}
		reg1Stopped := false
		t.Cleanup(func() {
			if !reg1Stopped {
				_ = regCmd.Process.Kill()
				_ = regCmd.Wait()
			}
		})
		regAddr1, err := bufio.NewReader(regOut).ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		regAddr1 = strings.TrimSpace(regAddr1)

		regAddr2 := startIsolatedBus(t, "")
		regSrvConn1 := dialPrivateBus(t, regAddr1)
		regSrvConn2 := dialPrivateBus(t, regAddr2)
		exportFakeRegistry(t, regSrvConn1, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})
		exportFakeRegistry(t, regSrvConn2, &fakeRegistry{events: []registryListener{{Sender: ":1.2", Event: "object"}, {Sender: ":1.2", Event: "window"}}})

		var useSecond atomic.Bool
		sessSrvConn := dialPrivateBus(t, sessAddr)
		bus := &fakeA11yBus{
			enabled: true,
			onGetAddress: func(call int32) (string, *dbus.Error) {
				if useSecond.Load() {
					return regAddr2, nil
				}
				return regAddr1, nil
			},
		}
		exportFakeA11yBus(t, sessSrvConn, bus)

		w := newBusWatcher(sessAddr)
		w.backoffDelay = func(int) time.Duration { return 180 * time.Millisecond }
		ch, cancel, done := startSub(t, w, false)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 1 && s.BusAddress == regAddr1 }, "connected to reg1")

		_ = regCmd.Process.Kill()
		_ = regCmd.Wait()
		reg1Stopped = true
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.RegistryReady && s.BusAddress == "" }, "cleared on live reg1 disconnect")
		time.Sleep(90 * time.Millisecond)
		if got := bus.addrCalls.Load(); got != 1 {
			t.Fatalf("GetAddress called %d times during live reg disconnect backoff, want 1", got)
		}
		useSecond.Store(true)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 2 && s.BusAddress == regAddr2 }, "reconnected to reg2 after backoff")

		cancel()
		<-done
	})
}
