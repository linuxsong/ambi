//go:build linux && !android && (amd64 || arm64)

package accesskit

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

const (
	unixTestEnv  = "AMBI_ACCESSKIT_UNIX_TEST"
	unixTestRoot = "/org/a11y/atspi/accessible/root"
	registryName = "org.a11y.atspi.Registry"
	registryPath = "/org/a11y/atspi/registry"
)

type atspiReference struct {
	Name string
	Path dbus.ObjectPath
}

func TestUnixRegistryRecoversExistingWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var monitor registryMonitor
		posted := make(chan func(), 8)
		stale := make(chan func(int), 1)
		disconnected := make(chan struct{})
		var attempts atomic.Int32
		observe := func(ctx context.Context, report func(int)) {
			switch attempts.Add(1) {
			case 1:
				stale <- report
				report(1)
				select {
				case <-disconnected:
					report(0) // ObserveATSPIListeners reports zero before returning.
				case <-ctx.Done():
				}
			case 2:
				return // The first reconnect fails before reporting a snapshot.
			default:
				report(2)
				<-ctx.Done()
			}
		}
		var windows [2]UnixAdapter
		for i := range windows {
			a := &windows[i]
			a.monitor, a.observeListeners, a.nativeEpoch = &monitor, observe, 1
			a.handle = uintptr(i + 1)
			a.changed = func() {}
			a.post = func(fn func()) { posted <- fn }
			r := &unixRegistration{adapter: a, post: a.post}
			r.epoch.Store(1)
			a.registration = r
			monitor.add(r)
			defer monitor.remove(r)
			a.registryChanged(r)
		}
		check := func(wantAttempts int32, publishing bool) {
			t.Helper()
			synctest.Wait()
			for len(posted) > 0 {
				(<-posted)()
			}
			if got := attempts.Load(); got != wantAttempts || windows[0].Publishes() != publishing || windows[1].Publishes() != publishing {
				t.Fatalf("attempts=%d publishing=(%t, %t), want %d and %t for both", got, windows[0].Publishes(), windows[1].Publishes(), wantAttempts, publishing)
			}
		}
		check(1, true)
		close(disconnected)
		check(1, false)
		(<-stale)(1)
		check(1, false)
		time.Sleep(100 * time.Millisecond)
		check(2, false)
		time.Sleep(200 * time.Millisecond)
		check(3, true)
	})
}

func TestUnixRegistryBackoffStopsWithLastWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var monitor registryMonitor
		var attempts atomic.Int32
		r := &unixRegistration{adapter: &UnixAdapter{observeListeners: func(context.Context, func(int)) { attempts.Add(1) }}}
		monitor.add(r)
		defer monitor.remove(r)
		synctest.Wait()
		for i, ms := range []int{100, 200, 400, 800, 1600, 3200, 5000, 5000} {
			time.Sleep(time.Duration(ms)*time.Millisecond - time.Nanosecond)
			synctest.Wait()
			if got := attempts.Load(); got != int32(i+1) {
				t.Fatalf("before retry %d: got %d attempts", i+1, got)
			}
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			if got := attempts.Load(); got != int32(i+2) {
				t.Fatalf("after retry %d: got %d attempts", i+1, got)
			}
		}
		monitor.remove(r)
		synctest.Wait()
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		if got := attempts.Load(); monitor.stop != nil || got != 9 {
			t.Fatalf("watch still running after cancellation: attempts=%d", got)
		}
	})
}

// TestUnixRegistry also runs under -race. Memory acceptance is a separate
// no-cgo test so race instrumentation does not contribute to its RSS slope.
func TestUnixRegistry(t *testing.T) {
	switch os.Getenv(unixTestEnv) {
	case "registry-child":
		runRegistryFixture(t, nil)
		return
	case "1":
	default:
		t.Skipf("set %s=1 on a private session bus", unixTestEnv)
	}
	f := startRegistryFixture(t, "TestUnixRegistry", "registry-child", 1000, os.Stderr)
	var firstGoroutines, lastGoroutines int
	for round := 1; round <= 1000; round++ {
		f.rebuild()
		if round%50 == 0 {
			count, err := strconv.Atoi(string(f.request('c', "goroutines ")))
			if err != nil || count <= 0 {
				t.Fatalf("invalid provider goroutine count %d: %v", count, err)
			}
			if round == 50 {
				firstGoroutines = count
			}
			lastGoroutines = count
			f.checkConnections()
		}
	}
	t.Logf("completed 1000 two-window rebuilds with zero old adapter branches and 2 shared connections, provider goroutines %d -> %d", firstGoroutines, lastGoroutines)
	f.finish()
}

type registryFixture struct {
	t        *testing.T
	ctx      context.Context
	client   *dbus.Conn
	registry dbus.BusObject
	cmd      *exec.Cmd
	input    io.WriteCloser
	output   *bufio.Scanner
	captured map[atspiReference]bool
}

func startRegistryFixture(t *testing.T, test, child string, rounds int, stderr io.Writer, env ...string) *registryFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	session, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	service := session.Object("org.a11y.Bus", "/org/a11y/bus")
	setEnabled := func(value bool) {
		t.Helper()
		if err := service.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Set", 0,
			"org.a11y.Status", "IsEnabled", dbus.MakeVariant(value)).Err; err != nil {
			t.Fatal(err)
		}
	}
	setEnabled(false)
	var address string
	if err := service.CallWithContext(ctx, "org.a11y.Bus.GetAddress", 0).Store(&address); err != nil {
		t.Fatal(err)
	}
	client, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+test+"$", "-test.v")
	cmd.Env = append(os.Environ(), unixTestEnv+"="+child, "AT_SPI_BUS_ADDRESS="+address, "GOMAXPROCS=2")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stderr = stderr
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
	t.Cleanup(func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	f := &registryFixture{
		t: t, ctx: ctx, client: client, registry: client.Object(registryName, registryPath),
		cmd: cmd, input: input, output: bufio.NewScanner(output), captured: make(map[atspiReference]bool, 2*rounds),
	}
	f.read("registry fixture ready")
	setEnabled(true)
	f.windows(0)
	return f
}

func (f *registryFixture) read(prefix string) []byte {
	f.t.Helper()
	for f.output.Scan() {
		line := f.output.Bytes()
		if bytes.HasPrefix(line, []byte(prefix)) {
			return line[len(prefix):]
		}
		f.t.Log("provider:", f.output.Text())
	}
	f.t.Fatalf("provider did not report %q: %v %v", prefix, f.output.Err(), f.ctx.Err())
	return nil
}

func (f *registryFixture) request(command byte, reply string) []byte {
	f.t.Helper()
	if _, err := f.input.Write([]byte{command}); err != nil {
		f.t.Fatal(err)
	}
	return f.read(reply)
}

func (f *registryFixture) finish() {
	f.t.Helper()
	if err := f.input.Close(); err != nil {
		f.t.Fatal(err)
	}
	for f.output.Scan() {
		f.t.Log("provider:", f.output.Text())
	}
	if err := f.cmd.Wait(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *registryFixture) windows(wanted int) []atspiReference {
	f.t.Helper()
	return waitForRegistryWindows(f.t, f.ctx, f.client, wanted)
}

const registryFixtureEvent = "object:state-changed:focused"

func (f *registryFixture) register() {
	f.t.Helper()
	if err := f.registry.CallWithContext(f.ctx, registryName+".RegisterEvent", 0, registryFixtureEvent, []string{}, "").Err; err != nil {
		f.t.Fatal(err)
	}
}

func (f *registryFixture) rebuild() {
	f.t.Helper()
	f.register()
	windows := f.windows(2)
	for _, w := range windows {
		if f.captured[w] {
			f.t.Fatalf("reused an old window reference: %+v", w)
		}
		f.captured[w] = true
	}
	if err := f.registry.CallWithContext(f.ctx, registryName+".DeregisterEvent", 0, registryFixtureEvent).Err; err != nil {
		f.t.Fatal(err)
	}
	f.windows(0)
	for _, old := range windows {
		f.checkRemoved(old)
	}
}

func (f *registryFixture) checkRemoved(old atspiReference) {
	f.t.Helper()
	// GetRole can fail while zbus still exports its dead objects. Introspect
	// the adapter's namespace itself to distinguish a removed branch.
	path := string(old.Path)
	separator := strings.LastIndexByte(path, '/')
	if separator <= len("/org/a11y/atspi/accessible/") || !strings.HasPrefix(path, "/org/a11y/atspi/accessible/") {
		f.t.Fatalf("unexpected published window path %q", path)
	}
	branch := dbus.ObjectPath(path[:separator])
	ctx, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	retry := time.NewTicker(5 * time.Millisecond)
	defer retry.Stop()
	for {
		err := f.client.Object(old.Name, branch).CallWithContext(ctx, "org.freedesktop.DBus.Introspectable.Introspect", 0).Err
		var remote dbus.Error
		if errors.As(err, &remote) && remote.Name == "org.freedesktop.DBus.Error.UnknownObject" {
			return
		}
		if err != nil {
			f.t.Fatalf("inspect released adapter branch %s: %v", branch, err)
		}
		select {
		case <-retry.C:
		case <-ctx.Done():
			f.t.Fatalf("released adapter branch %s still exists: %v", branch, ctx.Err())
		}
	}
}

func (f *registryFixture) checkConnections() {
	f.t.Helper()
	var names []string
	if err := f.client.BusObject().CallWithContext(f.ctx, "org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		f.t.Fatal(err)
	}
	connections := 0
	for _, name := range names {
		if !strings.HasPrefix(name, ":") {
			continue
		}
		var pid uint32
		if err := f.client.BusObject().CallWithContext(f.ctx, "org.freedesktop.DBus.GetConnectionUnixProcessID", 0, name).Store(&pid); err == nil && pid == uint32(f.cmd.Process.Pid) {
			connections++
		}
	}
	if connections != 2 {
		f.t.Fatalf("provider has %d auxiliary connections, want 1 Rust connection and 1 shared monitor", connections)
	}
}

func waitForRegistryWindows(t *testing.T, ctx context.Context, client *dbus.Conn, wanted int) []atspiReference {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	desktop := client.Object(registryName, unixTestRoot)
	for {
		var apps, windows []atspiReference
		if desktop.CallWithContext(ctx, "org.a11y.atspi.Accessible.GetChildren", 0).Store(&apps) == nil && len(apps) == 1 {
			app := client.Object(apps[0].Name, apps[0].Path)
			if app.CallWithContext(ctx, "org.a11y.atspi.Accessible.GetChildren", 0).Store(&windows) == nil && len(windows) == wanted {
				return windows
			}
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("waiting for one application and %d windows: %+v %+v %v", wanted, apps, windows, ctx.Err())
		}
	}
}

func runRegistryFixture(t *testing.T, sample func(byte)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if os.Getenv(libraryEnv) == "" {
		t.Fatalf("set %s to the pinned Linux library", libraryEnv)
	}
	library, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 32)
	post := func(fn func()) { posted <- fn }
	publications := 0
	for i := range 2 {
		var adapter *UnixAdapter
		root := windowTree(&platform.AXNode{ID: "button", Role: "button", Label: "Press", Actions: []string{"press"}, Checked: -1})
		root.Label = fmt.Sprintf("ambi registry fixture %d", i+1)
		adapter = library.NewUnixAdapter(&unixActionRecorder{}, 1, post, func() {
			if adapter.Publishes() {
				adapter.SetRoot(root)
				adapter.Update()
				publications++
				if sample == nil && publications%4 == 0 {
					runtime.GC()
				}
			}
		}, linuxdesktop.ObserveATSPIListeners)
		defer adapter.Close()
	}
	requests := make(chan byte)
	go func() {
		defer close(requests)
		var input [1]byte
		for {
			if _, err := io.ReadFull(os.Stdin, input[:]); err != nil {
				return
			}
			requests <- input[0]
		}
	}()
	fmt.Println("registry fixture ready")
	for {
		select {
		case fn := <-posted:
			fn()
		case request, open := <-requests:
			if !open {
				return
			}
			// Let both replacement adapters join before checking resources.
			for {
				unixRegistry.mu.Lock()
				ready := unixRegistry.ready && len(unixRegistry.members) == 2
				unixRegistry.mu.Unlock()
				if ready {
					break
				}
				(<-posted)()
			}
			switch request {
			case 'g':
				runtime.GC()
				_, _ = os.Stdout.WriteString("collected\n")
			case 's', 'm':
				sample(request)
			case 'c':
				fmt.Printf("goroutines %d\n", runtime.NumGoroutine())
			default:
				t.Fatalf("unknown fixture request %q", request)
			}
		}
	}
}
