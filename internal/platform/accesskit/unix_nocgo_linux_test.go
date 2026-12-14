//go:build linux && !android && (amd64 || arm64) && !cgo

package accesskit

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

const (
	unixTestWindow = "ambi AccessKit Unix ABI"
	unixTestButton = uint64(2)
)

type atspiRectangle struct{ X, Y, Width, Height int32 }

// TestUnixNoCGO exercises the real library in a disposable process. The
// parent is the independent AT-SPI client on a fresh session bus.
func TestUnixNoCGO(t *testing.T) {
	switch os.Getenv(unixTestEnv) {
	case "child":
		runUnixTestAdapter(t)
		return
	case "1":
	default:
		t.Skipf("set %s=1 to require the live AccessKit Unix test", unixTestEnv)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	session, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	bus := session.Object("org.a11y.Bus", "/org/a11y/bus")
	setEnabled := func(enabled bool) {
		t.Helper()
		err := bus.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Set", 0,
			"org.a11y.Status", "IsEnabled", dbus.MakeVariant(enabled)).Err
		if err != nil {
			t.Fatalf("set IsEnabled=%v: %v", enabled, err)
		}
	}
	setEnabled(false)
	var address string
	if err := bus.CallWithContext(ctx, "org.a11y.Bus.GetAddress", 0).Store(&address); err != nil {
		t.Fatal(err)
	}
	client, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnixNoCGO$", "-test.v")
	cmd.Env = append(os.Environ(), unixTestEnv+"=child", "AT_SPI_BUS_ADDRESS="+address)
	cmd.Stderr = os.Stderr
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	scanner := bufio.NewScanner(output)
	waitFor := func(marker string) {
		t.Helper()
		for scanner.Scan() {
			line := scanner.Text()
			t.Log("adapter:", line)
			if line == marker {
				return
			}
		}
		t.Fatalf("adapter did not reach %q: %v %v", marker, scanner.Err(), ctx.Err())
	}
	waitFor("adapter ready")
	for round := range 2 {
		setEnabled(true)
		waitFor("adapter published")
		window := waitForUnixTestWindow(t, ctx, client)
		for _, sample := range []struct {
			coordinate uint32
			want       atspiRectangle
		}{
			{0, atspiRectangle{-30, -60, 400, 400}}, // SCREEN
			{1, atspiRectangle{0, 0, 400, 400}},     // WINDOW
		} {
			var got atspiRectangle
			err := window.CallWithContext(ctx, "org.a11y.atspi.Component.GetExtents", 0, sample.coordinate).Store(&got)
			if err != nil || got != sample.want {
				t.Fatalf("coordinate type %d: got %+v, want %+v: %v", sample.coordinate, got, sample.want, err)
			}
		}
		var children []atspiReference
		if err := window.CallWithContext(ctx, "org.a11y.atspi.Accessible.GetChildren", 0).Store(&children); err != nil || len(children) != 1 {
			t.Fatalf("window children = %v: %v", children, err)
		}
		var clicked bool
		button := client.Object(children[0].Name, children[0].Path)
		if err := button.CallWithContext(ctx, "org.a11y.atspi.Action.DoAction", 0, int32(0)).Store(&clicked); err != nil || !clicked {
			t.Fatalf("button action = %v: %v", clicked, err)
		}
		waitFor("adapter handled action")
		if round == 0 {
			setEnabled(false)
			waitFor("adapter deactivated")
		}
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	for scanner.Scan() {
		t.Log("adapter:", scanner.Text())
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func waitForUnixTestWindow(t *testing.T, ctx context.Context, conn *dbus.Conn) dbus.BusObject {
	t.Helper()
	registry := conn.Object("org.a11y.atspi.Registry", unixTestRoot)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var apps []atspiReference
		if registry.CallWithContext(ctx, "org.a11y.atspi.Accessible.GetChildren", 0).Store(&apps) == nil {
			for _, app := range apps {
				var windows []atspiReference
				root := conn.Object(app.Name, app.Path)
				if root.CallWithContext(ctx, "org.a11y.atspi.Accessible.GetChildren", 0).Store(&windows) != nil {
					continue // an application can disappear during enumeration
				}
				for _, ref := range windows {
					window := conn.Object(ref.Name, ref.Path)
					var name dbus.Variant
					err := window.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0,
						"org.a11y.atspi.Accessible", "Name").Store(&name)
					if err == nil && name.Value() == unixTestWindow {
						return window
					}
				}
			}
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("waiting for the external window:", ctx.Err())
		}
	}
}

func runUnixTestAdapter(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if os.Getenv(libraryEnv) == "" {
		t.Fatalf("set %s to the real pinned library", libraryEnv)
	}
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var debug func(uintptr) *byte
	var freeString func(*byte)
	for _, binding := range []symbolBinding{
		{"accesskit_unix_adapter_debug", &debug},
		{"accesskit_string_free", &freeString},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatalf("bind test symbol %s: %v", binding.name, err)
		}
	}

	type callback struct {
		kind  string
		tid   int
		token uintptr
		actionRequest
	}
	const token = uintptr(0x4132)
	uiThread := unix.Gettid()
	posted := make(chan func() callback, 8)
	post := func(call callback) { posted <- func() callback { return call } }
	activation := purego.NewCallback(func(data uintptr) uintptr {
		post(callback{kind: "activation", tid: unix.Gettid(), token: data})
		return 0
	})
	actionCallback := purego.NewCallback(func(request *nativeActionRequest, data uintptr) {
		copied, ok := request.copy()
		lib.common.actionRequestFree(request)
		kind := "action"
		if !ok {
			kind = "invalid action"
		}
		post(callback{kind: kind, tid: unix.Gettid(), token: data, actionRequest: copied})
	})
	deactivation := purego.NewCallback(func(data uintptr) {
		post(callback{kind: "deactivation", tid: unix.Gettid(), token: data})
	})
	await := func(kind string) callback {
		t.Helper()
		select {
		case run := <-posted:
			call := run()
			if call.kind != kind || call.tid == uiThread || unix.Gettid() != uiThread || call.token != token {
				t.Fatalf("callback = %+v, want %s from Rust and token %#x, UI tid %d", call, kind, token, uiThread)
			}
			t.Logf("%s callback tid=%d, handler tid=%d", kind, call.tid, uiThread)
			return call
		case <-time.After(10 * time.Second):
			t.Fatalf("missing %s callback", kind)
			return callback{}
		}
	}
	p := &lib.platform
	handle := p.newAdapter(activation, token, actionCallback, token, deactivation, token)
	defer p.freeAdapter(handle)
	p.setWindowBounds(handle, rect{-50, -90, 405, 409}, rect{-30, -60, 370, 340})
	p.updateWindowFocus(handle, true)

	factories := 0
	factoryThread := 0
	factory := purego.NewCallback(func(data uintptr) uintptr {
		factories++
		factoryThread = unix.Gettid()
		if data != token {
			t.Errorf("factory token = %#x, want %#x", data, token)
		}
		return lib.common.makeUpdate(treeUpdate{root: rootID, focus: unixTestButton, nodes: []node{
			{id: rootID, role: roleWindow, label: unixTestWindow, bounds: rect{0, 0, 500, 500}, children: []uint64{unixTestButton}},
			{id: unixTestButton, role: roleButton, label: "Click", bounds: rect{10, 10, 45, 35}, actions: []action{actionClick}},
		}}, 1)
	})
	checkFactories := func(want int) {
		t.Helper()
		p.updateIfActive(handle, factory, token)
		if factories != want || (factories != 0 && factoryThread != uiThread) {
			t.Fatalf("factories = %d, latest tid = %d, want %d on UI tid %d", factories, factoryThread, want, uiThread)
		}
	}
	checkFactories(0)
	fmt.Println("adapter ready")
	for round := range 2 {
		await("activation")
		// The activation handler posts while Rust holds its state mutex. A
		// setter waits for Pending before Debug tries to read that mutex.
		p.updateWindowFocus(handle, true)
		message := debug(handle)
		bounds := copyCString(message)
		freeString(message)
		for _, want := range []string{
			"Pending", "outer: Rect { x0: -50.0, y0: -90.0, x1: 405.0, y1: 409.0 }",
			"inner: Rect { x0: -30.0, y0: -60.0, x1: 370.0, y1: 340.0 }",
		} {
			if !strings.Contains(bounds, want) {
				t.Fatalf("debug state missing %q: %s", want, bounds)
			}
		}
		runtime.GC()
		checkFactories(round + 1)
		fmt.Println("adapter published")
		if got := await("action"); got.target != unixTestButton || got.action != actionClick {
			t.Fatalf("action request = %+v", got)
		}
		fmt.Println("adapter handled action")
		if round == 0 {
			await("deactivation")
			checkFactories(1)
			fmt.Println("adapter deactivated")
		}
	}
	// Keep the D-Bus server alive until the parent receives the last reply.
	_, _ = os.Stdin.Read(make([]byte, 1))
}
