//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func findRegistrydBinary(t *testing.T) string {
	t.Helper()
	candidates := []string{
		"/usr/libexec/at-spi2-registryd",
		"/usr/lib/at-spi2-core/at-spi2-registryd",
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("at-spi2-registryd"); err == nil {
		return p
	}
	if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
		t.Fatal("at-spi2-registryd required when AMBI_REQUIRE_ATSPI_CONSTANTS=1")
	}
	t.Skip("at-spi2-registryd unavailable")
	return ""
}

func startRealRegistryd(t *testing.T, addr string) string {
	t.Helper()
	bin := findRegistrydBinary(t)
	var regLog strings.Builder
	cmd := exec.Command(bin)
	cmd.Stderr = &regLog
	cmd.Env = []string{
		"AT_SPI_BUS_ADDRESS=" + addr,
		"DBUS_SESSION_BUS_ADDRESS=" + addr,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + t.TempDir(),
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() && regLog.Len() > 0 {
			t.Logf("at-spi2-registryd stderr:\n%s", regLog.String())
		}
	})
	probe := dialPrivateBus(t, addr)
	var owner string
	waitUntil(t, "real at-spi2-registryd acquires bus name", func() bool {
		err := probe.BusObject().Call("org.freedesktop.DBus.GetNameOwner", dbus.FlagNoAutoStart, "org.a11y.atspi.Registry").Store(&owner)
		return err == nil && owner != ""
	})
	return owner
}

type focusRecorder struct {
	platform.Handler
	mu    sync.Mutex
	calls []string
}

func (f *focusRecorder) AXAction(id, action string) {
	f.mu.Lock()
	f.calls = append(f.calls, id+":"+action)
	f.mu.Unlock()
}

func (f *focusRecorder) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func TestRealRegistrydAndLibatspiE2E(t *testing.T) {
	addr := startIsolatedBus(t)
	regOwner := startRealRegistryd(t, addr)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatalf("python3 required when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v", err)
		}
		t.Skip("python3 unavailable")
	}

	var busNamePtr atomic.Pointer[string]
	var regSetIDObserved atomic.Bool
	statusBus := &fakeStatusBus{}
	var extEvents atomic.Int64
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() { extEvents.Add(1) },
		dialFn: func(ctx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
			orig := opts.IncomingInterceptor
			opts.IncomingInterceptor = func(msg *dbus.Message) {
				if msg != nil && msg.Type == dbus.TypeMethodCall &&
					msg.Headers[dbus.FieldSender].Value() == regOwner &&
					msg.Headers[dbus.FieldInterface].Value() == propsIface &&
					msg.Headers[dbus.FieldMember].Value() == "Set" &&
					len(msg.Body) == 3 &&
					msg.Body[0] == applicationIface &&
					msg.Body[1] == "Id" {
					regSetIDObserved.Store(true)
				}
				if orig != nil {
					orig(msg)
				}
			}
			mc, err := DialManagedUnix(ctx, rawAddr, opts)
			if err == nil {
				if names := mc.Conn().Names(); len(names) > 0 {
					n := names[0]
					busNamePtr.Store(&n)
				}
			}
			return mc, err
		},
	})
	posted := make(chan func(), 64)
	drainPosted := func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	}
	post := func(fn func()) { posted <- fn }
	rec := &focusRecorder{}

	w1 := newWindowAdapter(mgr, rec, 2, post, func() {})
	w1.SetWindowBounds(image.Rect(100, 200, 500, 400), image.Rect(100, 200, 500, 400))
	w1.SetRoot(&platform.AXNode{
		ID: "winA", Role: "window", Label: "WinA", W: 200, H: 100, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btnA", Role: "button", Label: "OK", X: 10, Y: 20, W: 50, H: 25, Checked: -1, Actions: []string{"focus"}},
		},
	})

	// Pending state: registryd accepts Embed and sets Application.Id; GetChildren is empty.
	probe := dialPrivateBus(t, addr)
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 0,
	})
	var appBusName string
	waitUntil(t, "app bus name assigned", func() bool {
		drainPosted()
		p := busNamePtr.Load()
		if p == nil || *p == "" {
			return false
		}
		appBusName = *p
		return true
	})
	// Verify real registryd invokes Properties.Set(Application.Id) (first app id is 0)
	// while Pending, and GetChildren() stays empty in Pending.
	waitUntil(t, "registryd sets Application.Id", regSetIDObserved.Load)
	var idVar dbus.Variant
	if err := probe.Object(appBusName, appRootPath).Call(propsIface+".Get", 0, applicationIface, "Id").Store(&idVar); err != nil {
		t.Fatalf("Get Application.Id err = %v", err)
	}
	if id, ok := idVar.Value().(int32); !ok || id < 0 {
		t.Fatalf("Application.Id = %#v (%T), want non-negative int32", idVar.Value(), idVar.Value())
	}
	var pendingKids []objectRef
	if err := probe.Object(appBusName, appRootPath).Call(accessibleIface+".GetChildren", 0).Store(&pendingKids); err != nil || len(pendingKids) != 0 {
		t.Fatalf("Pending GetChildren = (%v, %v), want empty", pendingKids, err)
	}

	// Transition to Active and publish two windows.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "w1 active on real registry", func() bool {
		active, _, _ := mgr.windowTarget(w1.winID)
		return active
	})
	drainPosted()
	w1.Update()

	w2 := newWindowAdapter(mgr, rec, 1, post, func() {})
	w2.SetRoot(&platform.AXNode{
		ID: "winB", Role: "window", Label: "WinB", W: 150, H: 120, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lblB", Role: "statictext", Label: "Hello", X: 5, Y: 5, W: 60, H: 20, Checked: -1},
		},
	})
	waitUntil(t, "w2 active on real registry", func() bool {
		active, _, _ := mgr.windowTarget(w2.winID)
		return active
	})
	drainPosted()
	w2.Update()

	// Run libatspi checks via python3 gi.repository.Atspi while pumping posted UI callbacks.
	pyScript := `
import json, os, sys
import gi
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi

addr, app_bus = sys.argv[1], sys.argv[2]
os.environ["AT_SPI_BUS_ADDRESS"] = addr
Atspi.init()
desk = Atspi.get_desktop(0)
app = None
for i in range(desk.get_child_count()):
    c = desk.get_child_at_index(i)
    if c is not None and c.get_application() is not None and c.get_toolkit_name() == "ambi":
        app = c
        break
assert app is not None, f"ambi app not found on desktop (children={desk.get_child_count()})"
assert app.get_child_count() == 2, f"child_count={app.get_child_count()}"
w1 = app.get_child_at_index(0)
assert w1.get_name() == "WinA", w1.get_name()
w1_comp = w1.get_component_iface()
assert w1_comp.get_layer() == Atspi.ComponentLayer.WINDOW, w1_comp.get_layer()
btn = w1.get_child_at_index(0)
comp = btn.get_component_iface()
assert comp.get_layer() == Atspi.ComponentLayer.WIDGET, comp.get_layer()
assert comp.get_accessible_at_point(25, 45, Atspi.CoordType.WINDOW) is None
hit = w1_comp.get_accessible_at_point(25, 45, Atspi.CoordType.WINDOW)
assert hit is not None and hit.get_name() == "OK", hit
pos = comp.get_position(Atspi.CoordType.SCREEN)
sz = comp.get_size()
ext = comp.get_extents(Atspi.CoordType.WINDOW)
assert (pos.x, pos.y) == (120, 240), (pos.x, pos.y)
assert (sz.x, sz.y) == (100, 50), (sz.x, sz.y)
assert (ext.x, ext.y, ext.width, ext.height) == (20, 40, 100, 50), ext
assert comp.set_extents(1, 2, 3, 4, Atspi.CoordType.WINDOW) is False
assert comp.set_size(10, 20) is False
grabbed = comp.grab_focus()
assert grabbed is True, grabbed
print(json.dumps({"app_id": app.get_id(), "toolkit": app.get_toolkit_name(), "grabbed": grabbed}))
`
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-c", pyScript, addr, appBusName)
	cmd.Env = []string{
		"AT_SPI_BUS_ADDRESS=" + addr,
		"DBUS_SESSION_BUS_ADDRESS=" + addr,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + t.TempDir(),
	}
	done := make(chan struct{})
	var out []byte
	var stderr bytes.Buffer
	var runErr error
	cmd.Stderr = &stderr
	go func() {
		defer close(done)
		out, runErr = cmd.Output()
	}()
	for {
		select {
		case fn := <-posted:
			fn()
		case <-done:
			goto finished
		}
	}
finished:
	if runErr != nil {
		t.Fatalf("python libatspi script failed: %v\nstdout:\n%s\nstderr:\n%s", runErr, string(out), stderr.String())
	}
	var res struct {
		AppID   int32  `json:"app_id"`
		Toolkit string `json:"toolkit"`
		Grabbed bool   `json:"grabbed"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &res); err != nil {
		t.Fatalf("invalid json %q: %v", string(out), err)
	}
	if res.AppID < 0 || res.Toolkit != "ambi" || !res.Grabbed {
		t.Fatalf("unexpected libatspi result: %+v", res)
	}
	if got := rec.snapshot(); len(got) != 1 || got[0] != "btnA:focus" {
		t.Fatalf("focus actions = %v, want [btnA:focus]", got)
	}
	if extEvents.Load() == 0 {
		t.Fatal("ExternalEventAccessibility not observed during libatspi run")
	}

	// Close w1, open w3: confirm zero ID collision and old w1 path returns UnknownObject.
	oldW1Path := formatNodePath(w1.winEpoch, mgr.snapshot.Load().windows[w1.winEpoch].rootID)
	w1.Close()
	c := dialPrivateBus(t, addr)
	if err := dbusErrName(c.Object(appBusName, oldW1Path).Call(accessibleIface+".GetRole", 0).Err); err != errUnknownObject {
		t.Fatalf("closed w1 path err = %s, want UnknownObject", err)
	}
	w3 := newWindowAdapter(mgr, rec, 1, post, func() {})
	w3.SetRoot(&platform.AXNode{ID: "winC", Role: "window", Label: "WinC", W: 80, H: 60, Checked: -1})
	waitUntil(t, "w3 active", func() bool {
		active, _, _ := mgr.windowTarget(w3.winID)
		return active
	})
	drainPosted()
	w3.Update()
	snap := mgr.snapshot.Load()
	if len(snap.rootEpochs) != 2 {
		t.Fatalf("rootEpochs len = %d, want 2 (WinB, WinC)", len(snap.rootEpochs))
	}
	w2.Close()
	w3.Close()
	waitUntil(t, "manager idle", func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.state == mgrIdle
	})
}

func TestRegistryE2EValueReadOnlyNoSIGABRT(t *testing.T) {
	addr := startIsolatedBus(t)
	regOwner := startRealRegistryd(t, addr)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatalf("python3 required when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v", err)
		}
		t.Skip("python3 unavailable")
	}

	var busNamePtr atomic.Pointer[string]
	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
		dialFn: func(ctx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
			mc, err := DialManagedUnix(ctx, rawAddr, opts)
			if err == nil {
				if names := mc.Conn().Names(); len(names) > 0 {
					n := names[0]
					busNamePtr.Store(&n)
				}
			}
			return mc, err
		},
	})
	posted := make(chan func(), 64)
	drainPosted := func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	}
	post := func(fn func()) { posted <- fn }
	rec := &focusRecorder{}

	minV, maxV := 0.0, 100.0
	w := newWindowAdapter(mgr, rec, 1, post, func() {})
	w.SetRoot(&platform.AXNode{
		ID: "winVal", Role: "window", Label: "ValueWin", W: 240, H: 160, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "prog", Role: "progressbar", Label: "Progress", Value: "35", Min: &minV, Max: &maxV, X: 10, Y: 10, W: 120, H: 20, Checked: -1},
			{ID: "roSlider", Role: "slider", Label: "ROSlider", Value: "20", Min: &minV, Max: &maxV, ReadOnly: true, X: 10, Y: 40, W: 120, H: 20, Checked: -1, Actions: []string{"set_value"}},
			{ID: "rwBtn", Role: "button", Label: "ActionBtn", X: 10, Y: 70, W: 80, H: 24, Checked: -1, Actions: []string{"press"}},
			{ID: "morphNode", Role: "slider", Label: "Morph", Value: "15", Min: &minV, Max: &maxV, X: 10, Y: 100, W: 120, H: 20, Checked: -1, Actions: []string{"set_value"}},
		},
	})

	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "value e2e active", func() bool {
		drainPosted()
		active, _, _ := mgr.windowTarget(w.winID)
		return active && busNamePtr.Load() != nil
	})
	w.Update()

	snapBefore := mgr.snapshot.Load().windows[w.winEpoch]
	btnPath := formatNodePath(w.winEpoch, findPubByID(snapBefore, "rwBtn").id)
	morphIDBefore := findPubByID(snapBefore, "morphNode").id
	probe := dialPrivateBus(t, addr)
	var wireRoleName string
	if err := probe.Object(*busNamePtr.Load(), btnPath).Call(accessibleIface+".GetRoleName", 0).Store(&wireRoleName); err != nil || wireRoleName != "push button" {
		t.Fatalf("wire Accessible.GetRoleName = (%q, %v), want push button", wireRoleName, err)
	}

	pyScript := `
import json, os, sys
import gi
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi

os.environ["AT_SPI_BUS_ADDRESS"] = sys.argv[1]
Atspi.init()
desk = Atspi.get_desktop(0)
app = None
for i in range(desk.get_child_count()):
    c = desk.get_child_at_index(i)
    if c is not None and c.get_application() is not None and c.get_toolkit_name() == "ambi":
        app = c
        break
assert app is not None, "ambi app missing"
win = app.get_child_at_index(0)
prog = win.get_child_at_index(0)
ro_slider = win.get_child_at_index(1)
btn = win.get_child_at_index(2)
morph = win.get_child_at_index(3)

# Verify wire role maps cleanly on both 2.52 (PUSH_BUTTON -> "push button") and 2.62+ (BUTTON -> "button").
has_button = hasattr(Atspi.Role, "BUTTON")
expected_btn_role = Atspi.Role.BUTTON if has_button else Atspi.Role.PUSH_BUTTON
assert btn.get_role() == expected_btn_role
btn_role_name = btn.get_role_name()
expected_client_name = "button" if has_button else "push button"
assert btn_role_name == expected_client_name, (btn_role_name, expected_client_name)

# Calling set_current_value on read-only Value nodes must never abort (D3614-1B-1 / D4603).
prog_val = prog.get_value_iface()
assert prog_val is not None
assert prog_val.get_current_value() == 35.0
prog_val.set_current_value(80.0)
assert prog_val.get_current_value() == 35.0

ro_val = ro_slider.get_value_iface()
assert ro_val is not None
assert ro_val.get_current_value() == 20.0
ro_val.set_current_value(77.0)
assert ro_val.get_current_value() == 20.0

# Verify Action interface works end-to-end on the same live registryd connection.
act = btn.get_action_iface()
assert act is not None and act.get_n_actions() == 1
assert act.get_action_name(0) == "click"
assert act.do_action(0) is True

# Hold a Value iface handle across a same-ID role morph (slider -> button losing Value)
# and confirm set_current_value returns cleanly without SIGABRT (D4603).
morph_val = morph.get_value_iface()
assert morph_val is not None and morph_val.get_current_value() == 15.0
print("MORPH_READY", flush=True)
assert sys.stdin.readline().strip() == "MORPH_DONE"
morph_val.set_current_value(55.0)
morphed_after = win.get_child_at_index(3)
morphed_after.clear_cache()
assert morphed_after.get_role() == expected_btn_role, morphed_after.get_role()
morph_act = morphed_after.get_action_iface()
assert morph_act is not None and morph_act.do_action(0) is True
print(json.dumps({"role_name": btn_role_name, "prog": prog_val.get_current_value(), "ro": ro_val.get_current_value()}), flush=True)
`
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-c", pyScript, addr)
	cmd.Env = []string{
		"AT_SPI_BUS_ADDRESS=" + addr,
		"DBUS_SESSION_BUS_ADDRESS=" + addr,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + t.TempDir(),
	}
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	morphReqCh := make(chan struct{}, 1)
	done := make(chan struct{})
	var lastLine string
	var runErr error
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(stdoutPipe)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "MORPH_READY" {
				morphReqCh <- struct{}{}
				continue
			}
			lastLine = line
		}
		scanErr := scanner.Err()
		waitErr := cmd.Wait()
		if scanErr != nil && waitErr == nil {
			runErr = scanErr
		} else {
			runErr = waitErr
		}
	}()
	for {
		select {
		case fn := <-posted:
			fn()
		case <-morphReqCh:
			w.SetRoot(&platform.AXNode{
				ID: "winVal", Role: "window", Label: "ValueWin", W: 240, H: 160, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "prog", Role: "progressbar", Label: "Progress", Value: "35", Min: &minV, Max: &maxV, X: 10, Y: 10, W: 120, H: 20, Checked: -1},
					{ID: "roSlider", Role: "slider", Label: "ROSlider", Value: "20", Min: &minV, Max: &maxV, ReadOnly: true, X: 10, Y: 40, W: 120, H: 20, Checked: -1, Actions: []string{"set_value"}},
					{ID: "rwBtn", Role: "button", Label: "ActionBtn", X: 10, Y: 70, W: 80, H: 24, Checked: -1, Actions: []string{"press"}},
					{ID: "morphNode", Role: "button", Label: "Morphed", X: 10, Y: 100, W: 120, H: 20, Checked: -1, Actions: []string{"press"}},
				},
			})
			w.Update()
			morphIDAfter := findPubByID(mgr.snapshot.Load().windows[w.winEpoch], "morphNode").id
			if morphIDAfter != morphIDBefore {
				t.Errorf("morphNode nodeID changed across role switch: %d -> %d", morphIDBefore, morphIDAfter)
			}
			_, _ = io.WriteString(stdinPipe, "MORPH_DONE\n")
			_ = stdinPipe.Close()
		case <-done:
			goto doneE2E
		}
	}
doneE2E:
	if runErr != nil {
		t.Fatalf("python value E2E failed (possible SIGABRT?): %v\nlast_stdout:\n%s\nstderr:\n%s", runErr, lastLine, stderr.String())
	}
	var res struct {
		RoleName string  `json:"role_name"`
		Prog     float64 `json:"prog"`
		RO       float64 `json:"ro"`
	}
	if err := json.Unmarshal([]byte(lastLine), &res); err != nil {
		t.Fatalf("invalid json %q: %v", lastLine, err)
	}
	if (res.RoleName != "push button" && res.RoleName != "button") || res.Prog != 35 || res.RO != 20 {
		t.Fatalf("unexpected value E2E result: %+v", res)
	}
	if got := rec.snapshot(); len(got) != 2 || got[0] != "rwBtn:press" || got[1] != "morphNode:press" {
		t.Fatalf("button actions = %v, want [rwBtn:press morphNode:press]", got)
	}
	w.Close()
	waitUntil(t, "manager idle", func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.state == mgrIdle
	})
}

func TestRegistryE2ETableCellSelection(t *testing.T) {
	addr := startIsolatedBus(t)
	regOwner := startRealRegistryd(t, addr)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatalf("python3 required when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v", err)
		}
		t.Skip("python3 unavailable")
	}

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})
	posted := make(chan func(), 64)
	post := func(fn func()) { posted <- fn }
	rec := &focusRecorder{}
	rowCount, colCount := 3, 2

	w := newWindowAdapter(mgr, rec, 1, post, func() {})
	w.SetRoot(&platform.AXNode{
		ID: "winTbl", Role: "window", Label: "TblWin", W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "tbl", Role: "table", Label: "Users", Multiselectable: true,
				RowCount: &rowCount, ColumnCount: &colCount, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "hr", Role: "row", Checked: -1,
						Children: []*platform.AXNode{
							{ID: "h0", Role: "columnheader", Label: "Name", Checked: -1},
							{ID: "h1", Role: "columnheader", Label: "Role", Checked: -1},
						},
					},
					{
						ID: "r1", Role: "row", Selected: true, Checked: -1, Actions: []string{"deselect"},
						Children: []*platform.AXNode{
							{ID: "c10", Role: "cell", Label: "Alice", Checked: -1},
							{ID: "c11", Role: "cell", Label: "Admin", Checked: -1},
						},
					},
					{
						ID: "r2", Role: "row", Selected: false, Checked: -1, Actions: []string{"select"},
						Children: []*platform.AXNode{
							{ID: "c20", Role: "cell", Label: "Bob", Checked: -1},
							{ID: "c21", Role: "cell", Label: "Guest", Checked: -1},
						},
					},
				},
			},
			{
				ID: "lb", Role: "listbox", Label: "Choices", Multiselectable: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "opt0", Role: "option", Label: "One", Checked: -1, Actions: []string{"select"}},
					{ID: "opt1", Role: "option", Label: "Two", Selected: true, Checked: -1, Actions: []string{"deselect"}},
				},
			},
		},
	})

	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "table e2e active", func() bool {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				active, _, _ := mgr.windowTarget(w.winID)
				return active
			}
		}
	})
	w.Update()

	pyScript := `
import json, os, sys
import gi
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi

os.environ["AT_SPI_BUS_ADDRESS"] = sys.argv[1]
Atspi.init()
desk = Atspi.get_desktop(0)
app = None
for i in range(desk.get_child_count()):
    c = desk.get_child_at_index(i)
    if c is not None and c.get_application() is not None and c.get_toolkit_name() == "ambi":
        app = c
        break
assert app is not None, "ambi app missing"
win = app.get_child_at_index(0)
tbl_node = win.get_child_at_index(0)
lb_node = win.get_child_at_index(1)

tbl = tbl_node.get_table_iface()
assert tbl is not None
assert tbl.get_n_rows() == 3 and tbl.get_n_columns() == 2
assert tbl.get_n_selected_rows() == 1 and tbl.get_n_selected_columns() == 0
assert tbl.get_selected_rows() == [1]
assert tbl.get_column_description(1) == "Role"
assert tbl.get_column_header(1).get_name() == "Role"
assert tbl.get_index_at(1, 0) == 2
assert tbl.get_row_at_index(2) == 1 and tbl.get_column_at_index(2) == 0
ext_ok, ext_r, ext_c, ext_rs, ext_cs, ext_sel = tbl.get_row_column_extents_at_index(2)
assert (ext_ok, ext_r, ext_c, ext_rs, ext_cs, ext_sel) == (True, 1, 0, 1, 1, True), (ext_ok, ext_r, ext_c, ext_rs, ext_cs, ext_sel)
oob_ok, _, _, _, _, _ = tbl.get_row_column_extents_at_index(999)
assert oob_ok is False, oob_ok
assert tbl.is_row_selected(1) is True and tbl.is_row_selected(0) is False
assert tbl.is_selected(1, 0) is True and tbl.is_selected(2, 0) is False
assert tbl.add_row_selection(2) is True
assert tbl.remove_row_selection(1) is True

c10 = tbl.get_accessible_at(1, 0)
assert c10 is not None and c10.get_name() == "Alice"
tc = c10.get_table_cell()
assert tc is not None
ok_pos, row, col = Atspi.TableCell.get_position(tc)
assert ok_pos and (row, col) == (1, 0), (ok_pos, row, col)
rr, cc, rspan, cspan = Atspi.TableCell.get_row_column_span(tc)
assert (rr, cc, rspan, cspan) == (1, 0, 1, 1), (rr, cc, rspan, cspan)
assert Atspi.TableCell.get_column_span(tc) == 1 and Atspi.TableCell.get_row_span(tc) == 1
assert Atspi.TableCell.get_table(tc).get_name() == "Users"
ch_cells = Atspi.TableCell.get_column_header_cells(tc)
assert len(ch_cells) == 1 and ch_cells[0].get_name() == "Name", ch_cells

sel = lb_node.get_selection_iface()
assert sel is not None
assert sel.get_n_selected_children() == 1
assert sel.get_selected_child(0).get_name() == "Two"
assert sel.is_child_selected(0) is False and sel.is_child_selected(1) is True
assert sel.select_all() is True
assert sel.clear_selection() is True
print(json.dumps({"ok": True}))
`
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-c", pyScript, addr)
	cmd.Env = []string{
		"AT_SPI_BUS_ADDRESS=" + addr,
		"DBUS_SESSION_BUS_ADDRESS=" + addr,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + t.TempDir(),
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	done := make(chan struct{})
	var out []byte
	var runErr error
	go func() {
		defer close(done)
		out, runErr = cmd.Output()
	}()
	for {
		select {
		case fn := <-posted:
			fn()
		case <-done:
			goto finishedTbl
		}
	}
finishedTbl:
	if runErr != nil {
		t.Fatalf("python table/selection E2E failed: %v\nstdout:\n%s\nstderr:\n%s", runErr, string(out), stderr.String())
	}
	got := rec.snapshot()
	want := []string{"r2:select", "r1:deselect", "opt0:select", "opt1:deselect"}
	if len(got) != len(want) {
		t.Fatalf("E2E actions = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("E2E actions[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
	w.Close()
	waitUntil(t, "table e2e manager idle", func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.state == mgrIdle
	})
}

func TestRegistryE2ETextEditableText(t *testing.T) {
	addr := startIsolatedBus(t)
	regOwner := startRealRegistryd(t, addr)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatal("python3 required when AMBI_REQUIRE_ATSPI_CONSTANTS=1")
		}
		t.Skip("python3 unavailable")
	}
	if err := exec.Command(py, "-c", "import gi; gi.require_version('Atspi', '2.0'); from gi.repository import Atspi").Run(); err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatalf("gi.repository.Atspi required when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v", err)
		}
		t.Skip("gi.repository.Atspi unavailable")
	}

	h := newTextTestHandler()
	h.fields["tf"] = &textTestField{
		text: "hello 你🌱z", anchor: 0, caret: 5, markStart: -1, focused: true, axTextTarget: true, returnOK: true,
		lines: []platform.TextLine{makeSimpleLine("hello 你🌱z", 10, 50, 20, false)},
	}
	h.fields["ro"] = &textTestField{text: "locked", anchor: -1, caret: -1, markStart: -1, returnOK: true}
	h.fields["pw"] = &textTestField{
		text: "你🌱", anchor: 0, caret: 0, markStart: -1, secure: true, maskedLen: 2, axTextTarget: true, returnOK: true,
		lines: []platform.TextLine{{ID: 1, Start: 0, End: 7, X: 10, Y: 130, Width: 40, Height: 20, Clusters: []int{3, 4}, ClusterX: []float32{10, 30}, ClusterWidth: []float32{20, 20}}},
	}
	h.focusedID = "tf"

	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "TextE2E", W: 500, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Caption", X: 10, Y: 10, W: 120, H: 20, Checked: -1},
			{ID: "tf", Role: "textfield", Label: "Editor", X: 10, Y: 50, W: 300, H: 30, Focused: true, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "ro", Role: "textfield", Label: "ReadOnly", ReadOnly: true, X: 10, Y: 90, W: 200, H: 30, Checked: -1, Actions: []string{"focus"}},
			{ID: "pw", Role: "textfield", Label: "Password", Secure: true, X: 10, Y: 130, W: 200, H: 30, Checked: -1, Actions: []string{"focus", "set_value"}},
			{ID: "dt", Role: "datefield", Label: "Date", Value: "2026-12-29", X: 10, Y: 170, W: 160, H: 30, Checked: -1, Actions: []string{"set_value"}},
		},
	}

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})
	posted := make(chan func(), 128)
	w := newWindowAdapter(mgr, h, 1, func(fn func()) { posted <- fn }, nil)
	w.SetFocused(true)
	w.SetRoot(root)

	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "text e2e active", func() bool {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				active, _, _ := mgr.windowTarget(w.winID)
				return active
			}
		}
	})
	w.Update()

	runPy := func(script string, extraArgs ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		args := append([]string{"-c", script, addr}, extraArgs...)
		cmd := exec.CommandContext(ctx, py, args...)
		cmd.Env = []string{
			"AT_SPI_BUS_ADDRESS=" + addr,
			"DBUS_SESSION_BUS_ADDRESS=" + addr,
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=" + t.TempDir(),
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		done := make(chan struct{})
		var out []byte
		var runErr error
		go func() {
			defer close(done)
			out, runErr = cmd.Output()
		}()
		for {
			select {
			case fn := <-posted:
				fn()
			case <-done:
				if runErr != nil {
					t.Fatalf("python text E2E failed: %v\nstdout:\n%s\nstderr:\n%s", runErr, string(out), stderr.String())
				}
				return
			}
		}
	}

	prelude := `
import json, os, sys
import gi
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi

os.environ["AT_SPI_BUS_ADDRESS"] = sys.argv[1]
Atspi.init()
desk = Atspi.get_desktop(0)
app = None
for i in range(desk.get_child_count()):
    c = desk.get_child_at_index(i)
    if c is not None and c.get_application() is not None and c.get_toolkit_name() == "ambi":
        app = c
        break
assert app is not None, "ambi app missing"
win = app.get_child_at_index(0)
lbl_node = win.get_child_at_index(0)
tf_node = win.get_child_at_index(1)
ro_node = win.get_child_at_index(2)
pw_node = win.get_child_at_index(3)
dt_node = win.get_child_at_index(4)
`

	// Phase 1: Full Text + EditableText wire decoding via libatspi 2.62.
	runPy(prelude + `
lbl_t = lbl_node.get_text_iface()
assert lbl_t is not None and lbl_node.get_editable_text_iface() is None
assert Atspi.Text.get_text(lbl_t, 0, -1) == "Caption"
assert Atspi.Text.get_caret_offset(lbl_t) == -1

t = tf_node.get_text_iface()
e = tf_node.get_editable_text_iface()
assert t is not None and e is not None
assert Atspi.Text.get_character_count(t) == 9
assert Atspi.Text.get_caret_offset(t) == 5
assert Atspi.Text.get_text(t, 0, -1) == "hello 你🌱z"
assert chr(Atspi.Text.get_character_at_offset(t, 6)) == "你"
assert chr(Atspi.Text.get_character_at_offset(t, 7)) == "🌱"

expected_at = {
    0: ("h", 0, 1),
    1: ("hello ", 0, 6),
    2: ("hello", 0, 5),
    3: ("hello 你🌱z", 0, 9),
    4: ("hello 你🌱z", 0, 9),
    5: ("hello 你🌱z", 0, 9),
    6: ("hello 你🌱z", 0, 9),
}
expected_before = {
    0: (" ", 5, 6),
    1: ("hello ", 0, 6),
    2: ("hello", 0, 5),
    3: ("", 0, 0),
    4: ("", 0, 0),
    5: ("", 0, 0),
    6: ("", 0, 0),
}
expected_after = {
    0: ("e", 1, 2),
    1: ("你🌱z", 6, 9),
    2: (" 你🌱z", 5, 9),
    3: ("", 9, 9),
    4: ("", 9, 9),
    5: ("", 9, 9),
    6: ("", 9, 9),
}
for bt in range(7):
    br_b = Atspi.Text.get_text_before_offset(t, 6, bt)
    assert (br_b.content, br_b.start_offset, br_b.end_offset) == expected_before[bt], (bt, br_b.content, br_b.start_offset, br_b.end_offset)
    br_a = Atspi.Text.get_text_at_offset(t, 0, bt)
    assert (br_a.content, br_a.start_offset, br_a.end_offset) == expected_at[bt], (bt, br_a.content, br_a.start_offset, br_a.end_offset)
    br_f = Atspi.Text.get_text_after_offset(t, 0, bt)
    assert (br_f.content, br_f.start_offset, br_f.end_offset) == expected_after[bt], (bt, br_f.content, br_f.start_offset, br_f.end_offset)
expected_gran = {
    0: ("h", 0, 1),
    1: ("hello ", 0, 6),
    2: ("hello 你🌱z", 0, 9),
    3: ("hello 你🌱z", 0, 9),
    4: ("hello 你🌱z", 0, 9),
}
for gran in range(5):
    sr = Atspi.Text.get_string_at_offset(t, 0, gran)
    assert (sr.content, sr.start_offset, sr.end_offset) == expected_gran[gran], (gran, sr.content, sr.start_offset, sr.end_offset)

ext = Atspi.Text.get_character_extents(t, 0, Atspi.CoordType.WINDOW)
assert ext.width == 10 and ext.height == 20, (ext.x, ext.y, ext.width, ext.height)
rext = Atspi.Text.get_range_extents(t, 0, 2, Atspi.CoordType.WINDOW)
assert rext.width == 20 and rext.height == 20, (rext.x, rext.y, rext.width, rext.height)
assert Atspi.Text.get_offset_at_point(t, 15, 55, Atspi.CoordType.WINDOW) == 0

assert Atspi.Text.get_n_selections(t) == 1
sel = Atspi.Text.get_selection(t, 0)
assert (sel.start_offset, sel.end_offset) == (0, 5), (sel.start_offset, sel.end_offset)
assert Atspi.Text.set_caret_offset(t, 2) is True
assert Atspi.Text.set_selection(t, 0, 4, 1) is True
assert Atspi.Text.remove_selection(t, 0) is True
assert Atspi.Text.add_selection(t, 0, 3) is True

def_attrs = Atspi.Text.get_default_attributes(t)
assert isinstance(def_attrs, dict) and len(def_attrs) == 0
assert Atspi.Text.get_text_attribute_value(t, 0, "weight") == ""
ar = Atspi.Text.get_attribute_run(t, 0, True)
assert ar.start_offset == 0 and ar.end_offset == 9
attrs, ast, aen = Atspi.Text.get_text_attributes(t, 0)
assert (ast, aen) == (0, 9) and len(attrs) == 0

# PyGObject on libatspi 2.62 crashes reading GArray<AtspiTextRange> returned by
# Atspi.Text.get_bounded_ranges; call libatspi's C API directly to verify the
# exact a(iisv) wire decoder in libatspi 2.62.
import ctypes
lib = ctypes.CDLL("libatspi.so.0")
lib.atspi_text_get_bounded_ranges.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.POINTER(ctypes.c_void_p)]
lib.atspi_text_get_bounded_ranges.restype = ctypes.c_void_p
py_capsule_ptr = ctypes.pythonapi.PyCapsule_GetPointer
py_capsule_ptr.argtypes = [ctypes.py_object, ctypes.c_char_p]
py_capsule_ptr.restype = ctypes.c_void_p
class GArray(ctypes.Structure):
    _fields_ = [("data", ctypes.c_void_p), ("len", ctypes.c_uint)]
class TextRangeC(ctypes.Structure):
    _fields_ = [("start", ctypes.c_int), ("end", ctypes.c_int), ("content", ctypes.c_char_p)]
errp = ctypes.c_void_p(0)
ga_ptr = lib.atspi_text_get_bounded_ranges(py_capsule_ptr(t.__gpointer__, None), 10, 50, 25, 20, int(Atspi.CoordType.WINDOW), int(Atspi.TextClipType.NONE), int(Atspi.TextClipType.NONE), ctypes.byref(errp))
assert errp.value is None and ga_ptr is not None
ga = ctypes.cast(ga_ptr, ctypes.POINTER(GArray)).contents
assert ga.len == 1, ga.len
tr0 = ctypes.cast(ga.data, ctypes.POINTER(TextRangeC))[0]
assert (tr0.start, tr0.end, tr0.content.decode("utf-8")) == (0, 3, "hel"), (tr0.start, tr0.end, tr0.content)
glib = ctypes.CDLL("libglib-2.0.so.0")
glib.g_array_unref.argtypes = [ctypes.c_void_p]
glib.g_array_unref(ga_ptr)
assert Atspi.Text.scroll_substring_to(t, 0, 1, Atspi.ScrollType.ANYWHERE) is False
assert Atspi.Text.scroll_substring_to_point(t, 0, 1, Atspi.CoordType.WINDOW, 0, 0) is False

# EditableText: consecutive delete_text -> insert_text with multi-byte UTF-8 length checks.
assert Atspi.EditableText.delete_text(e, 0, 5) is True
assert Atspi.EditableText.insert_text(e, 0, "你🌱z", -1) is True
assert Atspi.Text.get_text(t, 0, -1) == "你🌱z 你🌱z", Atspi.Text.get_text(t, 0, -1)
assert Atspi.EditableText.insert_text(e, 0, "你🌱z", 2) is False
assert Atspi.EditableText.insert_text(e, 0, "你🌱z", 3) is True
assert Atspi.Text.get_text(t, 0, -1) == "你你🌱z 你🌱z", Atspi.Text.get_text(t, 0, -1)
Atspi.EditableText.copy_text(e, 0, 2)
assert Atspi.EditableText.cut_text(e, 0, 2) is False
assert Atspi.EditableText.paste_text(e, 0) is False

# Read-only retains EditableText and returns False.
ro_e = ro_node.get_editable_text_iface()
assert ro_e is not None
assert Atspi.EditableText.set_text_contents(ro_e, "nope") is False

# Unfocused datefield D4640 set_text_contents succeeds.
dt_e = dt_node.get_editable_text_iface()
dt_t = dt_node.get_text_iface()
assert dt_e is not None and dt_t is not None
assert Atspi.Text.get_text(dt_t, 0, -1) == "2026-12-29"
assert Atspi.EditableText.set_text_contents(dt_e, "2027-01-01") is True

# Unfocused password starts at 2 bullets and denies EditableText writes.
pw_t = pw_node.get_text_iface()
pw_e = pw_node.get_editable_text_iface()
assert Atspi.Text.get_text(pw_t, 0, -1) == "••"
assert Atspi.EditableText.set_text_contents(pw_e, "x") is False
print(json.dumps({"ok": True}))
`)

	// Phase 2: Password MaskedLength refresh without SetRoot (!dirty Update).
	h.mu.Lock()
	h.fields["pw"].maskedLen = 3
	h.mu.Unlock()
	w.Update()
	runPy(prelude + `
pw_t = pw_node.get_text_iface()
assert Atspi.Text.get_text(pw_t, 0, -1) == "•••", Atspi.Text.get_text(pw_t, 0, -1)
assert Atspi.Text.get_character_count(pw_t) == 3
print(json.dumps({"ok": True}))
`)

	// Phase 3: Composing focused field rejects set_text_contents; focused password set_selection maps raw UTF-8 bytes.
	h.mu.Lock()
	h.fields["tf"].markStart, h.fields["tf"].markEnd = 0, 1
	h.mu.Unlock()
	runPy(prelude + `
assert Atspi.EditableText.set_text_contents(tf_node.get_editable_text_iface(), "blocked") is False
print(json.dumps({"ok": True}))
`)

	h.mu.Lock()
	h.fields["tf"].markStart, h.fields["tf"].markEnd = -1, -1
	h.fields["tf"].focused = false
	h.fields["pw"].focused = true
	h.focusedID = "pw"
	root.Children[1].Focused = false
	root.Children[3].Focused = true
	h.mu.Unlock()
	w.SetRoot(root)
	w.Update()
	runPy(prelude + `
pw_t = pw_node.get_text_iface()
assert Atspi.Text.get_text(pw_t, 0, -1) == "••"
assert Atspi.Text.set_selection(pw_t, 0, 0, 2) is True
print(json.dumps({"ok": True}))
`)
	if h.fields["pw"].anchor != 0 || h.fields["pw"].caret != 7 {
		t.Fatalf("E2E password selection mapped to (%d,%d), want (0,7)", h.fields["pw"].anchor, h.fields["pw"].caret)
	}

	w.Close()
	waitUntil(t, "text e2e manager idle", func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.state == mgrIdle
	})
}
