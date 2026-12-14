//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"os"
	"os/user"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/sni/snitest"
)

// trayEvents is a platform.TrayHandler that records Activated and its
// thread.
type trayEvents struct {
	activated, tid int
}

func (e *trayEvents) Activated()          { e.activated++; e.tid = syscall.Gettid() }
func (e *trayEvents) MenuSelected(string) {}

// With a session bus and a (fake) watcher, availability changes reach the
// AppHandler and Activate reaches the TrayHandler, both on the UI thread;
// Run's end removes the status item. Run under dbus-run-session.
func TestX11Tray(t *testing.T) {
	requireX11(t)
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("needs a session bus: run under dbus-run-session")
	}
	w, err := snitest.Start()
	if err != nil {
		t.Skipf("no private session bus for a fake StatusNotifierWatcher: %v", err)
	}
	defer w.Close()
	app, te := &fakeApp{}, &trayEvents{}
	var name string
	runHarness(t, func(h *harness) {
		var uiThread int
		var available bool
		h.do(func() {
			uiThread = syscall.Gettid()
			h.p.SetAppHandler(app)
			available = h.p.TrayAvailable()
		})
		if available {
			t.Error("TrayAvailable without a host")
		}
		var tr platform.Tray
		var err error
		h.do(func() { tr, err = h.p.NewTray(platform.TraySpec{Tooltip: "tray", Activate: true}, te) })
		if err != nil {
			h.fatalf("NewTray: %v", err)
		}
		var ok bool
		if name, ok = w.Registered(20 * time.Second); !ok {
			h.fatalf("the item did not register")
		}
		w.SetHost(true)
		h.waitFor("TrayAvailableChanged(true)", func() bool {
			return slices.Equal(app.trayAvailable, []bool{true}) && h.p.TrayAvailable()
		})
		if err := w.Conn().Object(name, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(0), int32(0)).Err; err != nil {
			h.fatalf("Activate: %v", err)
		}
		h.waitFor("Activated", func() bool { return te.activated == 1 })
		if te.tid != uiThread {
			t.Errorf("Activated on thread %d, UI thread %d", te.tid, uiThread)
		}
		h.do(func() { tr.Update(platform.TraySpec{Tooltip: "updated", Activate: true}) })
		w.SetHost(false)
		h.waitFor("TrayAvailableChanged(false)", func() bool {
			return slices.Equal(app.trayAvailable, []bool{true, false}) && !h.p.TrayAvailable()
		})
	})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var has bool
		if err := w.Conn().BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&has); err != nil {
			t.Fatal(err)
		}
		if !has {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the status item outlived Run")
		}
	}
}

// Without a session bus TrayAvailable is false and NewTray fails; no bus
// is autolaunched.
func TestX11TrayWithoutSessionBus(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	os.Unsetenv("DBUS_SESSION_BUS_ADDRESS")
	if u, err := user.Current(); err == nil {
		if _, err := os.Stat("/run/user/" + u.Uid + "/bus"); err == nil {
			// godbus would find the user's bus there.
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/ambi-test-bus")
		}
	}
	runHarness(t, func(h *harness) {
		h.do(func() {
			if h.p.TrayAvailable() {
				t.Error("TrayAvailable without a session bus")
			}
			if tr, err := h.p.NewTray(platform.TraySpec{}, &trayEvents{}); err == nil {
				tr.Close()
				t.Error("NewTray succeeded without a session bus")
			}
		})
	})
}
