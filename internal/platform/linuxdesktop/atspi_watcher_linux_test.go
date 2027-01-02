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
		{[]string{"*:*"}, true},
		{[]string{"*:announcement"}, true},
		{[]string{"*:state-changed"}, false},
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

func TestRPCRetrySlotContract(t *testing.T) {
	var slot rpcRetrySlot
	if !slot.canStart() || slot.inFlight() || slot.retryPending() || slot.doneCh() != nil || slot.retryCh() != nil {
		t.Fatalf("zero slot unexpected state: %+v", slot)
	}

	// nil issue and issue returning nil must keep cancel clean and preserve retryStep.
	slot.retryStep = 2
	slot.start(t.Context(), time.Second, nil)
	if slot.inFlight() || slot.cancel != nil || slot.retryStep != 2 {
		t.Fatalf("nil issue broke invariants: inFlight=%v cancel=%v step=%d", slot.inFlight(), slot.cancel != nil, slot.retryStep)
	}
	var capturedDone <-chan struct{}
	slot.start(t.Context(), time.Second, func(ctx context.Context) *dbus.Call {
		capturedDone = ctx.Done()
		return nil
	})
	if capturedDone == nil || slot.inFlight() || slot.cancel != nil || slot.retryStep != 2 {
		t.Fatalf("nil call did not cancel ctx or preserve step: doneNil=%v inFlight=%v step=%d", capturedDone == nil, slot.inFlight(), slot.retryStep)
	}
	select {
	case <-capturedDone:
	default:
		t.Fatal("nil call did not cancel reqCtx")
	}

	// Active call satisfies invariants and start preserves retryStep while stopping prior call/timer.
	c1 := &dbus.Call{Done: make(chan *dbus.Call, 1)}
	var done1 <-chan struct{}
	slot.start(t.Context(), time.Second, func(ctx context.Context) *dbus.Call {
		done1 = ctx.Done()
		return c1
	})
	if !slot.inFlight() || slot.canStart() || slot.retryPending() || slot.doneCh() == nil {
		t.Fatalf("started slot unexpected state: %+v", slot)
	}

	// clearRetry stops timer and resets step while preserving an in-flight call.
	slot.retryStep = 3
	slot.clearRetry()
	if !slot.inFlight() || slot.retryStep != 0 {
		t.Fatalf("clearRetry dropped call or kept step: inFlight=%v step=%d", slot.inFlight(), slot.retryStep)
	}

	// scheduleRetry cancels in-flight call and is idempotent while already retrying.
	calls := 0
	delayFn := func(step int) time.Duration {
		calls++
		return time.Duration(step+1) * time.Second
	}
	slot.scheduleRetry(delayFn)
	slot.scheduleRetry(delayFn)
	select {
	case <-done1:
	default:
		t.Fatal("scheduleRetry did not cancel prior in-flight call")
	}
	if slot.inFlight() || !slot.retryPending() || calls != 1 || slot.retryStep != 1 {
		t.Fatalf("scheduleRetry violated idempotency: inFlight=%v retry=%v calls=%d step=%d", slot.inFlight(), slot.retryPending(), calls, slot.retryStep)
	}

	// start during active retry stops timer without clearing retryStep.
	c2 := &dbus.Call{Done: make(chan *dbus.Call, 1)}
	slot.start(t.Context(), time.Second, func(context.Context) *dbus.Call { return c2 })
	if !slot.inFlight() || slot.retryPending() || slot.retryStep != 1 {
		t.Fatalf("start did not preserve retryStep: inFlight=%v retry=%v step=%d", slot.inFlight(), slot.retryPending(), slot.retryStep)
	}

	// reset clears call, timer, and step.
	slot.scheduleRetry(delayFn)
	slot.reset()
	if slot.inFlight() || slot.cancel != nil || slot.retryPending() || slot.retryStep != 0 || !slot.canStart() {
		t.Fatalf("reset did not clear all state: %+v", slot)
	}
}

func TestWatcherProbedInvariant(t *testing.T) {
	// 1) sweepAndModesLocked clears fullProbed/compatProbed immediately when cancelled subs drop a mode to zero.
	w := newATSPIWatcher()
	w.state = watcherRunning
	w.runGen = 1
	fullCtx, cancelFull := context.WithCancel(context.Background())
	compatCtx, cancelCompat := context.WithCancel(context.Background())
	defer cancelCompat()
	w.subs[1] = &atspiSub{ctx: fullCtx, compatRegistryOnly: false, wake: make(chan struct{}, 1)}
	w.subs[2] = &atspiSub{ctx: compatCtx, compatRegistryOnly: true, wake: make(chan struct{}, 1)}
	w.fullProbed, w.compatProbed = true, true
	cancelFull()
	w.mu.Lock()
	hasFull, hasCompat := w.sweepAndModesLocked()
	w.mu.Unlock()
	if hasFull || !hasCompat || w.fullProbed || !w.compatProbed {
		t.Fatalf("sweep failed to clear fullProbed: hasFull=%v hasCompat=%v fullProbed=%v compatProbed=%v", hasFull, hasCompat, w.fullProbed, w.compatProbed)
	}

	// 2) After full drops to zero while compat stays active, a late publish(true, true) must not
	//    re-enable fullProbed or seed a stale snapshot into a rejoining full subscriber.
	stale := ATSPIStatus{SessionReady: true, IsEnabled: true, RegistryReady: true, RegistryOwner: ":1.1", ListenerCount: 1, BusAddress: "unix:path=/a"}
	w.publish(1, stale, true, true)
	if w.fullProbed || !w.compatProbed {
		t.Fatalf("late publish restored fullProbed: fullProbed=%v compatProbed=%v", w.fullProbed, w.compatProbed)
	}
	rejoinCtx, cancelRejoin := context.WithCancel(context.Background())
	defer cancelRejoin()
	rejoinID, rejoinSub := w.registerSub(rejoinCtx, false)
	if rejoinSub.hasLatest || rejoinSub.delivered {
		t.Fatalf("rejoining full sub received stale seed: hasLatest=%v delivered=%v latest=%+v", rejoinSub.hasLatest, rejoinSub.delivered, rejoinSub.latest)
	}
	w.unregisterSub(rejoinID)

	// 3) Symmetric check when compat drops to zero and a late publish arrives while both modes are gone.
	cancelCompat()
	w.mu.Lock()
	hasFull, hasCompat = w.sweepAndModesLocked()
	w.mu.Unlock()
	if hasFull || hasCompat || w.fullProbed || w.compatProbed {
		t.Fatalf("sweep failed to clear both modes: hasFull=%v hasCompat=%v fullProbed=%v compatProbed=%v", hasFull, hasCompat, w.fullProbed, w.compatProbed)
	}
	prevStatus := w.status
	prevHasStatus := w.hasStatus
	w.publish(1, ATSPIStatus{SessionReady: true, IsEnabled: false, ListenerCount: 9}, true, true)
	if w.fullProbed || w.compatProbed || w.hasStatus != prevHasStatus || w.status != prevStatus {
		t.Fatalf("empty-mode publish mutated watcher state: fullProbed=%v compatProbed=%v hasStatus=%v status=%+v", w.fullProbed, w.compatProbed, w.hasStatus, w.status)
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

func waitChan(t *testing.T, ch <-chan struct{}, desc string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for %s", desc)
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
			select {
			case ch <- s:
			case <-ctx.Done():
			}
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
	stop         <-chan struct{}
	onGetAddress func(call int32) (string, *dbus.Error)
}

func (f *fakeA11yBus) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	if iface != a11yStatusInterface || prop != "IsEnabled" {
		return dbus.Variant{}, dbus.NewError(dbusName+".Error.InvalidArgs", nil)
	}
	f.propCalls.Add(1)
	f.mu.Lock()
	block := f.blockProp
	var entered chan struct{}
	if block {
		entered = f.propEntered
		f.propEntered = nil
	}
	release := f.propRelease
	stop := f.stop
	err := f.propErr
	enabled := f.enabled
	f.mu.Unlock()
	if block {
		if entered != nil {
			close(entered)
		}
		select {
		case <-release:
		case <-stop:
			return dbus.Variant{}, dbus.NewError(dbusName+".Error.NoReply", nil)
		}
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
	f.mu.Lock()
	if f.stop == nil {
		f.stop = t.Context().Done()
	}
	f.mu.Unlock()
	if err := conn.ExportMethodTable(map[string]any{"Get": f.Get}, a11yBusPath, propsInterface); err != nil {
		t.Fatal(err)
	}
	if err := conn.ExportMethodTable(map[string]any{"GetAddress": f.GetAddress}, a11yBusPath, a11yBusName); err != nil {
		t.Fatal(err)
	}
	requestPreferenceName(t, conn, a11yBusName)
}

type fakeRegistry struct {
	mu      sync.Mutex
	events  []registryListener
	onQuery func() ([]registryListener, *dbus.Error)
}

func (r *fakeRegistry) GetRegisteredEvents() ([]registryListener, *dbus.Error) {
	r.mu.Lock()
	cb := r.onQuery
	out := make([]registryListener, len(r.events))
	copy(out, r.events)
	r.mu.Unlock()
	if cb != nil {
		return cb()
	}
	return out, nil
}

func exportFakeRegistry(t *testing.T, conn *dbus.Conn, r *fakeRegistry) {
	t.Helper()
	if err := conn.ExportMethodTable(map[string]any{"GetRegisteredEvents": r.GetRegisteredEvents}, registryPath, registryName); err != nil {
		t.Fatal(err)
	}
	requestPreferenceName(t, conn, registryName)
}

func newFailedCall(err error) *dbus.Call {
	ch := make(chan *dbus.Call, 1)
	c := &dbus.Call{Err: err, Done: ch, ResponseSequence: 1}
	ch <- c
	return c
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
		waitChan(t, entered, "initial blocked Properties.Get")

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
		waitChan(t, entered2, "invalidated Properties.Get")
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
		waitChan(t, firstAddrDone, "first GetAddress call")
		waitChan(t, retryScheduled, "GetAddress retry backoff scheduled")
		if bus.addrCalls.Load() != 1 {
			t.Fatalf("addrCalls=%d, want 1", bus.addrCalls.Load())
		}

		// PropertiesChanged(IsEnabled=true) during GetAddress backoff must clear addr retry and retry immediately.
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

	t.Run("addr_owner_missing_clears_owner_and_slots", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		bus := &fakeA11yBus{
			enabled: true,
			onGetAddress: func(int32) (string, *dbus.Error) {
				return "", dbus.NewError(dbusName+".Error.NameHasNoOwner", nil)
			},
		}
		exportFakeA11yBus(t, sessSrvConn, bus)

		retryCalled := atomic.Int32{}
		w := newBusWatcher(sessAddr)
		w.reqRetryDelay = func(int) time.Duration {
			retryCalled.Add(1)
			return time.Second
		}
		ch, cancel, done := startSub(t, w, false)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.SessionReady && s.IsEnabled && s.BusAddress == ""
		}, "enabled before GetAddress ownerMissing")
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return !s.SessionReady && !s.IsEnabled && s.BusAddress == "" && !s.RegistryReady
		}, "cleared after GetAddress ownerMissing")
		time.Sleep(80 * time.Millisecond)
		if got := bus.addrCalls.Load(); got != 1 {
			t.Fatalf("GetAddress retried after ownerMissing: addrCalls=%d", got)
		}
		if got := retryCalled.Load(); got != 0 {
			t.Fatalf("reqRetryDelay called %d times on ownerMissing", got)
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
				select {
				case <-releaseExit:
				case <-t.Context().Done():
				}
			}
			activeRunners.Add(-1)
		}

		ch1, cancel1, done1 := startSub(t, w, false)
		waitStatus(t, ch1, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "gen1 enabled")
		cancel1()
		<-done1
		waitChan(t, exiting, "gen1 exiting")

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
		waitChan(t, doneSelf, "self-cancelled subscriber exit")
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
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && !s.IsEnabled }, "owner1 disabled after connect retry")
		if _, err := owner1Conn.ReleaseName(a11yBusName); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "cleared on owner1 release")

		requestPreferenceName(t, owner2Conn, a11yBusName)
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.SessionReady && s.IsEnabled }, "owner2 enabled after handoff")
		emitPropsChanged(t, owner1Conn, a11yStatusInterface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)}, nil)
		select {
		case got := <-ch:
			t.Fatalf("former owner signal leaked: %+v", got)
		case <-time.After(60 * time.Millisecond):
		}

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
		busB := &fakeA11yBus{enabled: true, blockProp: true, propEntered: enteredB, propRelease: releaseB, stop: t.Context().Done()}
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
		waitChan(t, enteredB, "ownerB blocked Properties.Get")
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
		lReg.reg = registryWatcher{conn: &managedDBusConn{conn: regConn}, queue: regQueue, owner: ":1.1", ownerSeq: 5, readCall: staleRegCall, ready: true, count: 1, dirty: true}
		regQueue.DeliverSignal("", "", &dbus.Signal{Sequence: 10, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{registryName, ":1.1", ""}})
		lReg.onRegReply(staleRegCall)
		if lReg.reg.owner != "" || lReg.reg.ownerSeq != 10 || lReg.reg.eventsSeq != 0 || lReg.reg.ready || lReg.reg.count != 0 || lReg.reg.readCall != nil || lReg.reg.dirty {
			t.Fatalf("onRegReply did not drain NameOwnerChanged first: %+v", lReg.reg)
		}

		// Properties.Get reply must consume a queued invalidated signal first, drop the stale call, and mark propDirty.
		sessQueue := &portalSignals{wake: make(chan struct{}, 1)}
		sessConn := dialPrivateBus(t, sessAddr)
		oldPropCall := &dbus.Call{ResponseSequence: 21}
		lProp := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1}
		lProp.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, queue: sessQueue, owner: ":1.5", ownerSeq: 10, propSeq: 15, prop: rpcRetrySlot{call: oldPropCall}}
		sessQueue.DeliverSignal("", "", &dbus.Signal{
			Sequence: 20, Sender: ":1.5", Path: a11yBusPath, Name: propsChangedSignal,
			Body: []any{a11yStatusInterface, map[string]dbus.Variant{}, []string{"IsEnabled"}},
		})
		lProp.onPropReply(oldPropCall)
		if lProp.sess.propSeq != 20 || lProp.sess.ready || !lProp.sess.propDirty || lProp.sess.prop.inFlight() {
			t.Fatalf("onPropReply did not drain invalidated signal first: seq=%d ready=%v dirty=%v inFlight=%v", lProp.sess.propSeq, lProp.sess.ready, lProp.sess.propDirty, lProp.sess.prop.inFlight())
		}
		lProp.reconcileSessionProp()
		if !lProp.sess.prop.inFlight() {
			t.Fatal("reconcileSessionProp did not start a fresh read after invalidated")
		}
		lProp.sess.prop.reset()

		// GetAddress reply must consume a queued NameOwnerChanged(empty) first and discard the stale address.
		addrQueue := &portalSignals{wake: make(chan struct{}, 1)}
		oldAddrCall := &dbus.Call{ResponseSequence: 31}
		lAddr := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1}
		lAddr.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, queue: addrQueue, owner: ":1.5", ownerSeq: 10, addr: rpcRetrySlot{call: oldAddrCall}}
		addrQueue.DeliverSignal("", "", &dbus.Signal{
			Sequence: 30, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{a11yBusName, ":1.5", ""},
		})
		lAddr.onAddrReply(oldAddrCall)
		if lAddr.sess.owner != "" || lAddr.sess.busAddr != "" || lAddr.sess.addr.inFlight() {
			t.Fatalf("onAddrReply did not drain NameOwnerChanged first: owner=%q addr=%q", lAddr.sess.owner, lAddr.sess.busAddr)
		}
	})

	t.Run("registry_owner_invariant_and_unique_name_query", func(t *testing.T) {
		got := normalizeATSPIStatus(ATSPIStatus{
			SessionReady:        true,
			IsEnabled:           true,
			BusAddress:          "unix:path=/a",
			RegistryReady:       true,
			RegistryOwner:       "",
			ListenerCount:       3,
			HasAnnounceListener: true,
		})
		if got.RegistryReady || got.RegistryOwner != "" || got.ListenerCount != 0 || got.HasAnnounceListener {
			t.Fatalf("normalizeATSPIStatus failed invariant: %+v", got)
		}

		// Synchronous white-box test verifies w.publish enforces RegistryReady <=> RegistryOwner != ""
		// without racing the background watcher loop.
		w := newATSPIWatcher()
		sub := &atspiSub{ctx: t.Context(), compatRegistryOnly: true, wake: make(chan struct{}, 1)}
		w.mu.Lock()
		w.state = watcherRunning
		w.runGen = 1
		w.subs[1] = sub
		w.mu.Unlock()
		w.publish(1, ATSPIStatus{
			SessionReady:        true,
			IsEnabled:           true,
			BusAddress:          "unix:path=/a",
			RegistryReady:       true,
			ListenerCount:       2,
			HasAnnounceListener: true,
		}, false, true)
		snap, ok := w.takeSubSnapshot(sub)
		if !ok || snap.BusAddress != "unix:path=/a" || !snap.SessionReady || !snap.IsEnabled ||
			snap.RegistryReady || snap.RegistryOwner != "" || snap.ListenerCount != 0 || snap.HasAnnounceListener {
			t.Fatalf("publish did not enforce RegistryReady <=> RegistryOwner != \"\": ok=%v snap=%+v", ok, snap)
		}
	})

	t.Run("registry_owner_missing_and_reply_seq", func(t *testing.T) {
		regAddr := startIsolatedBus(t, "")
		regSrvConn := dialPrivateBus(t, regAddr)
		regOwner := regSrvConn.Names()[0]
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object:announcement"}}})

		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		ch, cancel, done := startSub(t, w, true)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.RegistryReady && s.RegistryOwner == regOwner && s.ListenerCount == 1 && s.HasAnnounceListener
		}, "RegistryOwner matches unique name")
		cancel()
		<-done

		// onRegReply ownerMissing clears owner, eventsSeq, ready, counts, and dirty.
		regConn := dialPrivateBus(t, regAddr)
		defer regConn.Close()
		missingCall := regConn.Object(":1.999999", registryPath).Go(registryName+".GetRegisteredEvents", dbus.FlagNoAutoStart, nil)
		<-missingCall.Done
		l := &watcherLoop{
			w:      w,
			genCtx: t.Context(),
			myGen:  1,
			reg: registryWatcher{
				conn:        &managedDBusConn{conn: regConn},
				queue:       &portalSignals{wake: make(chan struct{}, 1)},
				owner:       ":1.999999",
				ownerSeq:    12,
				eventsSeq:   15,
				readCall:    missingCall,
				ready:       true,
				count:       2,
				hasAnnounce: true,
				dirty:       true,
			},
		}
		l.onRegReply(missingCall)
		if l.reg.owner != "" || l.reg.ownerSeq != 12 || l.reg.eventsSeq != 0 || l.reg.ready || l.reg.count != 0 || l.reg.hasAnnounce || l.reg.dirty {
			t.Fatalf("ownerMissing reply did not clear registry state: %+v", l.reg)
		}

		// Successful reply updates eventsSeq without overwriting ownerSeq; stale seq is ignored.
		okCall := regConn.Object(regOwner, registryPath).Go(registryName+".GetRegisteredEvents", dbus.FlagNoAutoStart, nil)
		<-okCall.Done
		l.reg.owner = regOwner
		l.reg.ownerSeq = 500
		l.reg.eventsSeq = 0
		l.reg.readCall = okCall
		l.reg.dirty = true
		l.onRegReply(okCall)
		if l.reg.ownerSeq != 500 || l.reg.eventsSeq != okCall.ResponseSequence || !l.reg.ready || l.reg.count != 1 || l.reg.dirty {
			t.Fatalf("ok reply corrupted seq/state: %+v (respSeq=%d)", l.reg, okCall.ResponseSequence)
		}
		// Replay with older eventsSeq must not overwrite newer state.
		l.reg.eventsSeq = okCall.ResponseSequence + 10
		l.reg.count = 9
		l.reg.readCall = okCall
		l.reg.dirty = true
		l.onRegReply(okCall)
		if l.reg.count != 9 || l.reg.dirty {
			t.Fatalf("stale reply overwrote newer count or left dirty: %+v", l.reg)
		}
	})

	t.Run("registry_absent_waits_for_owner_without_error", func(t *testing.T) {
		regAddr := startIsolatedBus(t, "")
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		ch, cancel, done := startSub(t, w, true)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.BusAddress == regAddr && !s.RegistryReady && s.RegistryOwner == "" && s.ListenerCount == 0
		}, "absent registry stays unready with empty owner")

		// Late registry appearance triggers NameOwnerChanged -> unique-name query.
		regSrvConn := dialPrivateBus(t, regAddr)
		regOwner := regSrvConn.Names()[0]
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.RegistryReady && s.RegistryOwner == regOwner && s.ListenerCount == 1
		}, "late registry becomes ready")
		cancel()
		<-done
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

		// 4) With an active compat subscriber and env set, session loss keeps registry conn alive;
		//    exiting compat afterwards closes reg4 while full still has no session.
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
		waitRegClosed(reg4, "compat exit after session loss")
		waitStatus(t, ch, func(s ATSPIStatus) bool { return !s.SessionReady && !s.RegistryReady && s.BusAddress == "" }, "cleared after compat exit")
		cancel()
		<-done
	})

	t.Run("orthogonal_prop_and_addr_retry_slots", func(t *testing.T) {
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
		waitChan(t, retryScheduled, "prop 5s backoff scheduled")
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		waitChan(t, addrHit, "first GetAddress not blocked by prop backoff")
		waitChan(t, retryScheduled, "addr 5s backoff scheduled")
		waitStatus(t, compatCh, func(s ATSPIStatus) bool { return !s.SessionReady && !s.RegistryReady }, "addr failed while compat active")

		// Leaving compat clears addr retry and stops its timer independently of prop.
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
		waitChan(t, addrHit, "compat re-subscribe issued fresh GetAddress")
		waitStatus(t, compatCh2, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 1 }, "compat recovered immediately")
		cancelCompat2()
		<-compatDone2
		cancelFull()
		<-fullDone

		// White-box check with an active compat subscriber: handleAddrReply with
		// reg.backoffTimer active and empty addr must not arm addr.retry.
		compatCtx, cancelWB := context.WithCancel(t.Context())
		wWB := newATSPIWatcher()
		wWB.readEnvAddr = func() string { return "" }
		var wbRetryCalls atomic.Int32
		wWB.reqRetryDelay = func(int) time.Duration {
			wbRetryCalls.Add(1)
			return time.Second
		}
		wWB.subs[1] = &atspiSub{ctx: compatCtx, compatRegistryOnly: true, wake: make(chan struct{}, 1)}
		sessConn := dialPrivateBus(t, sessAddr)
		emptyCall := newFailedCall(nil)
		l := &watcherLoop{w: wWB, genCtx: t.Context(), myGen: 1}
		l.reg.backoffTimer.start(time.Second)
		defer l.reg.backoffTimer.stop()
		l.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, owner: ":1.1", addr: rpcRetrySlot{call: emptyCall}}
		l.onAddrReply(emptyCall)
		if !l.needAddr() || l.sess.addr.retryPending() || wbRetryCalls.Load() != 0 {
			t.Fatalf("empty addr reply armed retry while reg backing off: needAddr=%v retry=%v calls=%d", l.needAddr(), l.sess.addr.retryPending(), wbRetryCalls.Load())
		}
		cancelWB()
	})

	t.Run("invalidated_during_prop_backoff_resets_prop_only_and_keeps_addr_backoff", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		addrHit := make(chan struct{}, 8)
		bus := &fakeA11yBus{
			enabled: false,
			propErr: dbus.NewError(dbusName+".Error.NoReply", nil),
			onGetAddress: func(int32) (string, *dbus.Error) {
				addrHit <- struct{}{}
				return "", dbus.NewError(dbusName+".Error.NoReply", nil)
			},
		}
		exportFakeA11yBus(t, sessSrvConn, bus)

		retryScheduled := make(chan struct{}, 8)
		w := newBusWatcher(sessAddr)
		w.reqRetryDelay = func(int) time.Duration {
			retryScheduled <- struct{}{}
			return 5 * time.Second
		}
		fullCh, cancelFull, fullDone := startSub(t, w, false)
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		waitChan(t, addrHit, "initial addr call")
		waitChan(t, retryScheduled, "first retry scheduled")
		waitChan(t, retryScheduled, "second retry scheduled")

		bus.mu.Lock()
		bus.propErr = nil
		bus.enabled = false
		bus.mu.Unlock()
		emitPropsChanged(t, sessSrvConn, a11yStatusInterface, map[string]dbus.Variant{}, []string{"IsEnabled"})
		waitStatus(t, fullCh, func(s ATSPIStatus) bool { return s.SessionReady && !s.IsEnabled }, "prop recovered on invalidated")
		time.Sleep(80 * time.Millisecond)
		if got := bus.addrCalls.Load(); got != 1 {
			t.Fatalf("invalidated disrupted addr 5s backoff: addrCalls=%d, want 1", got)
		}
		_ = compatCh
		cancelCompat()
		<-compatDone
		cancelFull()
		<-fullDone
	})

	t.Run("prop_and_addr_independent_backoff_steps", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn := dialPrivateBus(t, regAddr)
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.8", Event: "object"}}})

		var failAddr atomic.Bool
		failAddr.Store(true)
		propRetrySteps := make(chan int, 8)
		bus := &fakeA11yBus{
			enabled: false,
			propErr: dbus.NewError(dbusName+".Error.NoReply", nil),
			onGetAddress: func(int32) (string, *dbus.Error) {
				if failAddr.Load() {
					failAddr.Store(false)
					return "", dbus.NewError(dbusName+".Error.NoReply", nil)
				}
				return regAddr, nil
			},
		}
		exportFakeA11yBus(t, sessSrvConn, bus)

		w := newBusWatcher(sessAddr)
		w.reqRetryDelay = func(step int) time.Duration {
			propRetrySteps <- step
			if step == 0 {
				return 40 * time.Millisecond
			}
			return 5 * time.Second
		}
		fullCh, cancelFull, fullDone := startSub(t, w, false)
		waitStatus(t, fullCh, func(s ATSPIStatus) bool { return !s.SessionReady && !s.IsEnabled }, "prop initial fail")
		// Wait until prop has advanced to step >= 1 (5s backoff).
		for {
			select {
			case step := <-propRetrySteps:
				if step >= 1 {
					goto propBackedOff
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for prop step >= 1")
			}
		}
	propBackedOff:
		// First addr failure must start at step 0 (40ms) and recover well before prop's 5s timer.
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		waitStatus(t, compatCh, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 1 }, "addr recovered on its own step 0")
		if got := bus.addrCalls.Load(); got != 2 {
			t.Fatalf("addrCalls=%d, want 2", got)
		}
		cancelCompat()
		<-compatDone
		cancelFull()
		<-fullDone
	})

	t.Run("no_half_baked_snapshot_on_mode_and_addr_switch", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr1 := startIsolatedBus(t, "")
		regAddr2 := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn1 := dialPrivateBus(t, regAddr1)
		regSrvConn2 := dialPrivateBus(t, regAddr2)
		exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{enabled: true, addr: regAddr1})
		exportFakeRegistry(t, regSrvConn1, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})
		exportFakeRegistry(t, regSrvConn2, &fakeRegistry{events: []registryListener{{Sender: ":1.2", Event: "object"}, {Sender: ":1.2", Event: "window"}}})

		var curEnv atomic.Value
		curEnv.Store(regAddr1)
		w := newBusWatcher(sessAddr)
		w.readEnvAddr = func() string { return curEnv.Load().(string) }
		compatCh, cancelCompat, compatDone := startSub(t, w, true)
		waitStatus(t, compatCh, func(s ATSPIStatus) bool { return s.RegistryReady && s.BusAddress == regAddr1 && s.ListenerCount == 1 }, "initial reg1")

		// Switch envAddr to regAddr2 and toggle full mode simultaneously.
		curEnv.Store(regAddr2)
		fullCh, cancelFull, fullDone := startSub(t, w, false)
		check := func(s ATSPIStatus) {
			t.Helper()
			if !s.SessionReady && s.IsEnabled {
				t.Fatalf("invalid snapshot SessionReady=false && IsEnabled=true: %+v", s)
			}
			if s.BusAddress == regAddr2 && s.RegistryReady && s.ListenerCount != 2 {
				t.Fatalf("half-baked snapshot mixed regAddr2 with old reg1 state: %+v", s)
			}
			if s.BusAddress == regAddr1 && s.RegistryReady && s.ListenerCount != 1 {
				t.Fatalf("half-baked snapshot mixed regAddr1 with new reg2 state: %+v", s)
			}
		}
		deadline := time.After(4 * time.Second)
		for {
			select {
			case s := <-compatCh:
				check(s)
				if s.RegistryReady && s.BusAddress == regAddr2 && s.ListenerCount == 2 {
					goto switched
				}
			case s := <-fullCh:
				check(s)
			case <-deadline:
				t.Fatal("timed out waiting for clean switch to reg2")
			}
		}
	switched:
		cancelFull()
		<-fullDone
		cancelCompat()
		<-compatDone
	})

	t.Run("exit_guards_prevent_spurious_retry_on_addr_and_prop", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		sessConn := dialPrivateBus(t, sessAddr)
		noReply := dbus.NewError(dbusName+".Error.NoReply", nil)

		// 1) addr failure after compat exit (full only, IsEnabled=false -> needAddr() == false).
		fullCtx, cancelFull := context.WithCancel(t.Context())
		defer cancelFull()
		wAddr := newATSPIWatcher()
		wAddr.readEnvAddr = func() string { return "" }
		var addrRetryCalls atomic.Int32
		wAddr.reqRetryDelay = func(int) time.Duration { addrRetryCalls.Add(1); return time.Second }
		wAddr.subs[1] = &atspiSub{ctx: fullCtx, compatRegistryOnly: false, wake: make(chan struct{}, 1)}
		cAddr := newFailedCall(noReply)
		lAddr := &watcherLoop{w: wAddr, genCtx: t.Context(), myGen: 1}
		lAddr.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, owner: ":1.1", ready: true, isEnabled: false, addr: rpcRetrySlot{call: cAddr}}
		lAddr.onAddrReply(cAddr)
		if lAddr.sess.addr.retryPending() || addrRetryCalls.Load() != 0 {
			t.Fatalf("addr failure after compat exit armed retry: pending=%v calls=%d", lAddr.sess.addr.retryPending(), addrRetryCalls.Load())
		}

		// Paired genCtx.Err() != nil guard while compat is still active.
		compatCtx, cancelCompat := context.WithCancel(t.Context())
		defer cancelCompat()
		wAddr.subs[2] = &atspiSub{ctx: compatCtx, compatRegistryOnly: true, wake: make(chan struct{}, 1)}
		cancelledGen, cancelGen := context.WithCancel(context.Background())
		cancelGen()
		cAddr2 := newFailedCall(noReply)
		lAddrCancelled := &watcherLoop{w: wAddr, genCtx: cancelledGen, myGen: 1}
		lAddrCancelled.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, owner: ":1.1", addr: rpcRetrySlot{call: cAddr2}}
		lAddrCancelled.onAddrReply(cAddr2)
		if lAddrCancelled.sess.addr.retryPending() || addrRetryCalls.Load() != 0 {
			t.Fatalf("cancelled genCtx armed addr retry: pending=%v calls=%d", lAddrCancelled.sess.addr.retryPending(), addrRetryCalls.Load())
		}

		// 2) prop failure after full exit with envAddr != "" and compat alive (needSession() == false).
		wProp := newATSPIWatcher()
		wProp.readEnvAddr = func() string { return "unix:path=/tmp/fake-atspi" }
		var propRetryCalls atomic.Int32
		wProp.reqRetryDelay = func(int) time.Duration { propRetryCalls.Add(1); return time.Second }
		wProp.subs[1] = &atspiSub{ctx: compatCtx, compatRegistryOnly: true, wake: make(chan struct{}, 1)}
		cProp := newFailedCall(noReply)
		lProp := &watcherLoop{w: wProp, genCtx: t.Context(), myGen: 1}
		lProp.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, owner: ":1.1", prop: rpcRetrySlot{call: cProp}}
		lProp.onPropReply(cProp)
		if lProp.needSession() || lProp.sess.prop.retryPending() || propRetryCalls.Load() != 0 {
			t.Fatalf("prop failure after full exit armed retry: needSession=%v pending=%v calls=%d", lProp.needSession(), lProp.sess.prop.retryPending(), propRetryCalls.Load())
		}

		// Paired last-subscriber genCtx.Err() != nil guard on onPropReply.
		wProp.subs[2] = &atspiSub{ctx: fullCtx, compatRegistryOnly: false, wake: make(chan struct{}, 1)}
		cProp2 := newFailedCall(noReply)
		lPropCancelled := &watcherLoop{w: wProp, genCtx: cancelledGen, myGen: 1}
		lPropCancelled.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, owner: ":1.1", prop: rpcRetrySlot{call: cProp2}}
		lPropCancelled.onPropReply(cProp2)
		if lPropCancelled.sess.prop.retryPending() || propRetryCalls.Load() != 0 {
			t.Fatalf("cancelled genCtx armed prop retry: pending=%v calls=%d", lPropCancelled.sess.prop.retryPending(), propRetryCalls.Load())
		}
	})

	t.Run("compat_reg_ready_publishes_even_while_initial_prop_blocked", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		regAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		regSrvConn := dialPrivateBus(t, regAddr)
		exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})

		entered := make(chan struct{})
		release := make(chan struct{})
		exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{
			enabled: false, addr: regAddr, blockProp: true, propEntered: entered, propRelease: release,
		})

		w := newBusWatcher(sessAddr)
		ch, cancel, done := startSub(t, w, true)
		waitChan(t, entered, "initial blocked Properties.Get")
		select {
		case first := <-ch:
			if !first.RegistryReady || first.ListenerCount != 1 {
				t.Fatalf("expected immediate RegistryReady=true && ListenerCount=1 without spurious zero, got %+v", first)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for compat registry ready while prop blocked")
		}
		close(release)
		cancel()
		<-done
	})

	t.Run("registry_signal_during_inflight_query_discards_stale_reply", func(t *testing.T) {
		regAddr := startIsolatedBus(t, "")
		regSrvConn := dialPrivateBus(t, regAddr)
		entered := make(chan struct{})
		release := make(chan struct{})
		var queryNum atomic.Int32
		reg := &fakeRegistry{
			onQuery: func() ([]registryListener, *dbus.Error) {
				if queryNum.Add(1) == 1 {
					close(entered)
					select {
					case <-release:
					case <-t.Context().Done():
						return nil, dbus.NewError(dbusName+".Error.NoReply", nil)
					}
					return []registryListener{{Sender: ":1.1", Event: "stale"}}, nil
				}
				return []registryListener{{Sender: ":1.1", Event: "a"}, {Sender: ":1.1", Event: "b"}}, nil
			},
		}
		exportFakeRegistry(t, regSrvConn, reg)

		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		ch, cancel, done := startSub(t, w, true)
		waitChan(t, entered, "first in-flight GetRegisteredEvents")
		if err := regSrvConn.Emit(registryPath, registryName+".EventListenerRegistered"); err != nil {
			t.Fatal(err)
		}
		// Fresh query must complete with 2 listeners before releasing the stalled first query.
		waitStatus(t, ch, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 2 }, "fresh query result")
		close(release)
		select {
		case got := <-ch:
			if got.ListenerCount == 1 {
				t.Fatalf("stale query reply overwrote fresh state: %+v", got)
			}
		case <-time.After(80 * time.Millisecond):
		}
		cancel()
		<-done
	})

	t.Run("registry_env_addr_switch_during_backoff_connects_immediately", func(t *testing.T) {
		regAddr2 := startIsolatedBus(t, "")
		regSrvConn2 := dialPrivateBus(t, regAddr2)
		exportFakeRegistry(t, regSrvConn2, &fakeRegistry{events: []registryListener{{Sender: ":1.2", Event: "object"}}})

		deadAddr := "unix:path=" + filepath.Join(t.TempDir(), "dead.sock")
		var curEnv atomic.Value
		curEnv.Store(deadAddr)
		backoffStarted := make(chan struct{}, 2)

		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return curEnv.Load().(string) }
		w.backoffDelay = func(int) time.Duration {
			select {
			case backoffStarted <- struct{}{}:
			default:
			}
			return 10 * time.Second
		}
		ch, cancel, done := startSub(t, w, true)
		waitChan(t, backoffStarted, "dead registry 10s backoff")
		curEnv.Store(regAddr2)
		// Trigger reconcile via a second compat subscriber (modeWake).
		_, cancel2, done2 := startSub(t, w, true)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.RegistryReady && s.BusAddress == regAddr2 && s.ListenerCount == 1
		}, "immediate switch to regAddr2 during long backoff")
		cancel2()
		<-done2
		cancel()
		<-done
	})

	t.Run("session_connect_owner_missing_drains_queued_owner_without_zero", func(t *testing.T) {
		sessAddr := startIsolatedBus(t, "")
		sessSrvConn := dialPrivateBus(t, sessAddr)
		exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{enabled: true})

		// Verify directly at connectSession boundary: GetNameOwner returns NameHasNoOwner
		// while a NameOwnerChanged(newOwner) signal is already queued before drain.
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return "" }
		sessConn := dialPrivateBus(t, sessAddr)
		queue := &portalSignals{wake: make(chan struct{}, 1)}
		l := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1, hasFull: true}
		l.sess = sessionWatcher{conn: &managedDBusConn{conn: sessConn}, queue: queue, ownerSeq: 5}
		queue.DeliverSignal("", "", &dbus.Signal{
			Sequence: 6, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{a11yBusName, "", ":1.99"},
		})
		l.drainSessionSignals()
		if l.sess.owner != ":1.99" || l.sess.ownerSeq != 6 {
			t.Fatalf("queued owner change not drained: owner=%q seq=%d", l.sess.owner, l.sess.ownerSeq)
		}

		// End-to-end check on connectSession() returning ownerMissing with a pre-queued owner change.
		realConn := dialPrivateBus(t, sessAddr)
		l2 := &watcherLoop{w: w, genCtx: t.Context(), myGen: 1, hasFull: true}
		w.dialSession = func(ctx context.Context, q *portalSignals) (*dbus.Conn, error) {
			q.DeliverSignal("", "", &dbus.Signal{
				Sequence: ^dbus.Sequence(0) - 1, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{a11yBusName, "", ":1.88"},
			})
			return realConn, nil
		}
		if _, err := sessSrvConn.ReleaseName(a11yBusName); err != nil {
			t.Fatal(err)
		}
		l2.connectSession()
		if l2.sess.owner != ":1.88" {
			t.Fatalf("connectSession did not drain queued owner on ownerMissing: owner=%q", l2.sess.owner)
		}
		l2.reconcileSession()
		if !l2.fullProbePending() {
			t.Fatal("fullProbePending must stay true while fresh owner Properties.Get is in flight")
		}
		l2.sess.prop.reset()
		l2.sess.queue = nil
		l2.sess.conn = nil
	})

	t.Run("registry_no_autostart_with_activatable_service", func(t *testing.T) {
		svcDir := t.TempDir()
		marker := filepath.Join(t.TempDir(), "reg-activated")
		execScript := filepath.Join(svcDir, "fake-registry.sh")
		script := fmt.Sprintf("#!/bin/sh\necho ok > %q\nexit 1\n", marker)
		if err := os.WriteFile(execScript, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		serviceFile := fmt.Sprintf("[D-BUS Service]\nName=%s\nExec=%s\n", registryName, execScript)
		if err := os.WriteFile(filepath.Join(svcDir, registryName+".service"), []byte(serviceFile), 0o600); err != nil {
			t.Fatal(err)
		}

		// Positive control: active call without FlagNoAutoStart triggers activation.
		controlAddr := startIsolatedBus(t, svcDir)
		controlConn := dialPrivateBus(t, controlAddr)
		_ = controlConn.Object(registryName, registryPath).Call(registryName+".GetRegisteredEvents", 0).Err
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("positive control did not activate Registry .service: %v", err)
		}
		_ = os.Remove(marker)

		// Negative test: shared watcher passes FlagNoAutoStart and must never activate Registry.
		regAddr := startIsolatedBus(t, svcDir)
		w := newATSPIWatcher()
		w.readEnvAddr = func() string { return regAddr }
		ch, cancel, done := startSub(t, w, true)
		waitStatus(t, ch, func(s ATSPIStatus) bool {
			return s.BusAddress == regAddr && !s.RegistryReady && s.ListenerCount == 0
		}, "unactivated registry status")
		time.Sleep(150 * time.Millisecond)
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("watcher unexpectedly activated %s: err=%v", registryName, err)
		}
		cancel()
		<-done
	})

	t.Run("dual_axis_first_probe_gating_no_spurious_zero", func(t *testing.T) {
		t.Run("full_then_compat_with_listener_first_is_1", func(t *testing.T) {
			sessAddr := startIsolatedBus(t, "")
			regAddr := startIsolatedBus(t, "")
			sessSrvConn := dialPrivateBus(t, sessAddr)
			regSrvConn := dialPrivateBus(t, regAddr)
			exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})
			exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{enabled: false, addr: regAddr})

			w := newBusWatcher(sessAddr)
			fullCh, cancelFull, fullDone := startSub(t, w, false)
			waitStatus(t, fullCh, func(s ATSPIStatus) bool {
				return s.SessionReady && !s.IsEnabled && s.BusAddress == "" && !s.RegistryReady
			}, "initial full disabled")

			counts := make(chan int, 8)
			compatCtx, cancelCompat := context.WithCancel(context.Background())
			compatDone := make(chan struct{})
			go func() {
				defer close(compatDone)
				observeATSPIListeners(w, compatCtx, func(n int) {
					select {
					case counts <- n:
					case <-compatCtx.Done():
					}
				})
			}()
			t.Cleanup(func() {
				cancelCompat()
				<-compatDone
			})

			select {
			case first := <-counts:
				if first != 1 {
					t.Fatalf("first compat callback = %d, want 1 (no spurious 0 -> 1 pulse)", first)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("timed out waiting for first compat callback")
			}
			cancelCompat()
			<-compatDone
			cancelFull()
			<-fullDone
		})

		t.Run("full_then_compat_equal_zero_still_delivers_first_0", func(t *testing.T) {
			sessAddr := startIsolatedBus(t, "")
			sessSrvConn := dialPrivateBus(t, sessAddr)
			exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{
				enabled: false,
				addrErr: dbus.NewError(dbusName+".Error.NoReply", nil),
			})

			w := newBusWatcher(sessAddr)
			w.reqRetryDelay = func(int) time.Duration { return 5 * time.Second }
			fullCh, cancelFull, fullDone := startSub(t, w, false)
			waitStatus(t, fullCh, func(s ATSPIStatus) bool {
				return s.SessionReady && !s.IsEnabled && s.BusAddress == "" && !s.RegistryReady
			}, "initial full disabled")

			counts := make(chan int, 8)
			compatCtx, cancelCompat := context.WithCancel(context.Background())
			compatDone := make(chan struct{})
			go func() {
				defer close(compatDone)
				observeATSPIListeners(w, compatCtx, func(n int) {
					select {
					case counts <- n:
					case <-compatCtx.Done():
					}
				})
			}()
			t.Cleanup(func() {
				cancelCompat()
				<-compatDone
			})

			select {
			case first := <-counts:
				if first != 0 {
					t.Fatalf("first compat callback = %d, want 0", first)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("timed out waiting for first compat 0 when snapshot equals prior w.status")
			}
			cancelCompat()
			<-compatDone
			cancelFull()
			<-fullDone
		})

		t.Run("compat_then_full_and_full_rejoin_first_is_session_ready", func(t *testing.T) {
			sessAddr := startIsolatedBus(t, "")
			regAddr := startIsolatedBus(t, "")
			sessSrvConn := dialPrivateBus(t, sessAddr)
			regSrvConn := dialPrivateBus(t, regAddr)
			exportFakeRegistry(t, regSrvConn, &fakeRegistry{events: []registryListener{{Sender: ":1.1", Event: "object"}}})
			exportFakeA11yBus(t, sessSrvConn, &fakeA11yBus{enabled: false, addr: regAddr})

			var lastSessConn atomic.Pointer[dbus.Conn]
			w := newATSPIWatcher()
			w.readEnvAddr = func() string { return regAddr }
			w.dialSession = func(ctx context.Context, queue *portalSignals) (*dbus.Conn, error) {
				c, err := dbus.Connect(sessAddr, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
				if err == nil {
					lastSessConn.Store(c)
				}
				return c, err
			}

			compatCh, cancelCompat, compatDone := startSub(t, w, true)
			waitStatus(t, compatCh, func(s ATSPIStatus) bool { return s.RegistryReady && s.ListenerCount == 1 }, "initial compat ready")

			// First hot-added full must receive SessionReady=true as its very first callback.
			fullCh1, cancelFull1, fullDone1 := startSub(t, w, false)
			select {
			case first := <-fullCh1:
				if !first.SessionReady {
					t.Fatalf("first full callback had SessionReady=false: %+v", first)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("timed out waiting for first full callback")
			}

			// Exit full while compat stays alive, wait for session connection close, then rejoin full.
			sessConn1 := lastSessConn.Load()
			if sessConn1 == nil {
				t.Fatal("expected live session conn")
			}
			cancelFull1()
			<-fullDone1
			select {
			case <-sessConn1.Context().Done():
			case <-time.After(2 * time.Second):
				t.Fatal("session conn was not closed after full exit")
			}

			fullCh2, cancelFull2, fullDone2 := startSub(t, w, false)
			select {
			case first := <-fullCh2:
				if !first.SessionReady {
					t.Fatalf("rejoined full callback had SessionReady=false: %+v", first)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("timed out waiting for rejoined full callback")
			}
			cancelFull2()
			<-fullDone2
			cancelCompat()
			<-compatDone
		})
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
