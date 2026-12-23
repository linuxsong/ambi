//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"github.com/linuxsong/ambi/internal/platform/sni/snitest"
	"golang.org/x/sys/unix"
)

const (
	portalName              = "org.freedesktop.portal.Desktop"
	portalPath              = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	settingsInterface       = "org.freedesktop.portal.Settings"
	appearanceGroup         = "org.freedesktop.appearance"
	gnomeInterfaceGroup     = "org.gnome.desktop.interface"
	gnomeCalendarGroup      = "org.gnome.desktop.calendar"
	gnomeWindowManagerGroup = "org.gnome.desktop.wm.preferences"
)

type portalValues = map[string]map[string]dbus.Variant

type fakePortal struct {
	started chan []string
	reply   chan portalValues
}

func (f *fakePortal) ReadAll(groups []string) (map[string]map[string]dbus.Variant, *dbus.Error) {
	f.started <- groups
	values := <-f.reply
	return values, nil
}

func startPortalBus(t *testing.T) {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		if os.Getenv("AMBI_WAYLAND_TESTS") != "" {
			t.Fatal(err)
		}
		t.Skip("dbus-daemon unavailable")
	}
	cmd := exec.Command(bin, "--session", "--nofork", "--address=unix:tmpdir="+t.TempDir(), "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr[:len(addr)-1])
}

func servePortal(t *testing.T) (*dbus.Conn, *fakePortal) {
	t.Helper()
	c, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	f := &fakePortal{started: make(chan []string, 1), reply: make(chan portalValues, 1)}
	t.Cleanup(func() { close(f.reply) })
	if err := c.Export(f, portalPath, settingsInterface); err != nil {
		t.Fatal(err)
	}
	r, err := c.RequestName(portalName, dbus.NameFlagAllowReplacement|dbus.NameFlagReplaceExisting|dbus.NameFlagDoNotQueue)
	if err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("owning portal name: %v / %v", r, err)
	}
	return c, f
}

func TestPortalSnapshotAndRestart(t *testing.T) {
	startPortalBus(t)
	first, old := servePortal(t)
	posted := make(chan func(), 32)
	services := linuxdesktop.New("wayland", func(fn func()) { posted <- fn })
	updated := make(chan linuxdesktop.PortalSettings, 32)
	services.StartPortal(func(v linuxdesktop.PortalSettings) { updated <- v })
	t.Cleanup(services.Close)

	waitRead := func(f *fakePortal) {
		t.Helper()
		select {
		case groups := <-f.started:
			if !slices.Contains(groups, gnomeWindowManagerGroup) {
				t.Fatalf("ReadAll groups = %v, missing %s", groups, gnomeWindowManagerGroup)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("ReadAll not called")
		}
	}
	expect := func(want linuxdesktop.PortalSettings) {
		t.Helper()
		// StartPortal also posts unrelated AT-SPI observer callbacks onto the
		// UI thread; pump posted closures until desktopChanged delivers a value.
		deadline := time.After(3 * time.Second)
		for {
			select {
			case got := <-updated:
				if got != want {
					t.Fatalf("settings = %+v, want %+v", got, want)
				}
				return
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %+v", want)
			}
		}
	}
	// A signal sent while ReadAll is outstanding wins over its stale field.
	waitRead(old)
	changeSetting(t, first, appearanceGroup, "color-scheme", uint32(1))
	changeSetting(t, first, gnomeInterfaceGroup, "overlay-scrolling", true)
	changeSetting(t, first, gnomeWindowManagerGroup, "button-layout", "close:minimize")
	old.reply <- portalValues{appearanceGroup: {"color-scheme": dbus.MakeVariant(uint32(2))},
		gnomeInterfaceGroup: {"enable-animations": dbus.MakeVariant(false), "overlay-scrolling": dbus.MakeVariant(false)},
		gnomeWindowManagerGroup: {
			"button-layout":                dbus.MakeVariant(""),
			"action-double-click-titlebar": dbus.MakeVariant("minimize"),
			"action-middle-click-titlebar": dbus.MakeVariant("menu"),
			"action-right-click-titlebar":  dbus.MakeVariant("lower"),
		}}
	titleBar := linuxdesktop.TitleBarSettings{
		Layout: "close:minimize", HasLayout: true,
		DoubleClick: linuxdesktop.TitleBarActionMinimize,
		MiddleClick: linuxdesktop.TitleBarActionMenu,
		RightClick:  linuxdesktop.TitleBarActionLower,
	}
	expect(linuxdesktop.PortalSettings{HasColorScheme: true, Dark: true, HasReduced: true, Reduced: true, HasScrollbar: true, Scrollbar: platform.ScrollbarAutoHide, TitleBar: titleBar})
	changeSetting(t, first, gnomeWindowManagerGroup, "button-layout", "")
	titleBar.Layout = ""
	expect(linuxdesktop.PortalSettings{HasColorScheme: true, Dark: true, HasReduced: true, Reduced: true, HasScrollbar: true, Scrollbar: platform.ScrollbarAutoHide, TitleBar: titleBar})
	changeSetting(t, first, gnomeWindowManagerGroup, "action-double-click-titlebar", "none")
	titleBar.DoubleClick = linuxdesktop.TitleBarActionNone
	expect(linuxdesktop.PortalSettings{HasColorScheme: true, Dark: true, HasReduced: true, Reduced: true, HasScrollbar: true, Scrollbar: platform.ScrollbarAutoHide, TitleBar: titleBar})
	changeSetting(t, first, appearanceGroup, "reduced-motion", uint32(0))
	expect(linuxdesktop.PortalSettings{HasColorScheme: true, Dark: true, HasReduced: true, HasScrollbar: true, Scrollbar: platform.ScrollbarAutoHide, TitleBar: titleBar})

	// A second service starts a read, then loses its name before replying.
	second, intermediate := servePortal(t)
	waitRead(intermediate)
	third, last := servePortal(t)
	waitRead(last)
	last.reply <- portalValues{appearanceGroup: {"reduced-motion": dbus.MakeVariant(uint32(1))}}
	expect(linuxdesktop.PortalSettings{HasReduced: true, Reduced: true})
	intermediate.reply <- portalValues{appearanceGroup: {"color-scheme": dbus.MakeVariant(uint32(1))},
		gnomeInterfaceGroup: {"overlay-scrolling": dbus.MakeVariant(true)}}
	changeSetting(t, third, appearanceGroup, "reduced-motion", uint32(0))
	expect(linuxdesktop.PortalSettings{HasReduced: true})
	for _, oldOwner := range []*dbus.Conn{first, second} {
		if _, err := oldOwner.ReleaseName(portalName); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := third.ReleaseName(portalName); err != nil {
		t.Fatal(err)
	}
	expect(linuxdesktop.PortalSettings{})
}

func TestX11PortalDatePreferences(t *testing.T) {
	startPortalBus(t)
	portal, service := servePortal(t)
	posted := make(chan func(), 32)
	desktop := linuxdesktop.New("x11", func(fn func()) { posted <- fn })
	desktop.StartPortal(nil)
	t.Cleanup(desktop.Close)
	changes := 0
	desktop.WatchLocale(func() { changes++ })
	select {
	case groups := <-service.started:
		if !slices.Equal(groups, []string{gnomeInterfaceGroup, gnomeCalendarGroup}) {
			t.Fatalf("X11 portal groups = %v", groups)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReadAll not called")
	}
	changeSetting(t, portal, gnomeCalendarGroup, "week-start-day", "sunday")
	service.reply <- portalValues{
		gnomeCalendarGroup:  {"week-start-day": dbus.MakeVariant("monday")},
		gnomeInterfaceGroup: {"clock-format": dbus.MakeVariant("12h")},
	}
	expect := func(calls int, day *time.Weekday, hours uint8) {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("no posted update")
		}
		got := desktop.DatePreferences()
		sameDay := got.FirstWeekday == day || (got.FirstWeekday != nil && day != nil && *got.FirstWeekday == *day)
		if !sameDay || got.HourCycle != hours || changes != calls {
			t.Fatalf("settings = %+v, notifications = %d, want first day %v and %dh with %d notifications", got, changes, day, hours, calls)
		}
	}
	expect(1, new(time.Sunday), 12)
	changeSetting(t, portal, gnomeInterfaceGroup, "clock-format", "12h")
	expect(1, new(time.Sunday), 12)
	changeSetting(t, portal, gnomeInterfaceGroup, "clock-format", "24h")
	expect(2, new(time.Sunday), 24)
	changeSetting(t, portal, gnomeCalendarGroup, "week-start-day", "default")
	expect(3, nil, 24)
	if _, err := portal.ReleaseName(portalName); err != nil {
		t.Fatal(err)
	}
	expect(4, nil, 0)
}

func changeSetting(t *testing.T, c *dbus.Conn, group, key string, value any) {
	t.Helper()
	if err := c.Emit(portalPath, settingsInterface+".SettingChanged", group, key, dbus.MakeVariant(value)); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopServicesOnWayland(t *testing.T) {
	startPortalBus(t)
	portal, f := servePortal(t)
	watcher, err := snitest.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	p := &Platform{wake: [2]int{-1, -1}}
	p.startDesktopServices()
	defer p.Services.Close()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread := unix.Gettid()
	appearanceCalls, scrollbarCalls, localeCalls := 0, 0, 0
	checkThread := func() {
		t.Helper()
		if unix.Gettid() != thread {
			t.Error("callback ran off UI thread")
		}
	}
	csdChanges, ssdChanges := 0, 0
	csd := &window{p: p, current: wlConfigureState{csd: true}, options: platform.WindowOptions{Resizable: true},
		handler: titleBarRecorder{changed: func() { checkThread(); csdChanges++ }}}
	p.windows = map[uintptr]*window{
		1: csd,
		2: {p: p, handler: titleBarRecorder{changed: func() { ssdChanges++ }}},
	}
	p.WatchAppearance(func() { checkThread(); appearanceCalls++ })
	p.WatchScrollbarPreference(func() { checkThread(); scrollbarCalls++ })
	p.WatchLocale(func() { checkThread(); localeCalls++ })
	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no portal ReadAll")
	}
	f.reply <- portalValues{appearanceGroup: {"color-scheme": dbus.MakeVariant(uint32(1)), "reduced-motion": dbus.MakeVariant(uint32(1))},
		gnomeInterfaceGroup: {"overlay-scrolling": dbus.MakeVariant(true), "clock-format": dbus.MakeVariant("12h")},
		gnomeCalendarGroup:  {"week-start-day": dbus.MakeVariant("friday")}}
	waitPosted := func(ready func() bool) {
		t.Helper()
		for limit := time.Now().Add(3 * time.Second); time.Now().Before(limit); time.Sleep(time.Millisecond) {
			p.mu.Lock()
			work := p.posted
			p.posted = nil
			p.mu.Unlock()
			for _, fn := range work {
				fn()
			}
			if ready() {
				return
			}
		}
		t.Fatal("no matching UI callback")
	}
	waitPosted(func() bool { return scrollbarCalls > 0 })
	dates := p.DatePreferences()
	if localeCalls != 1 || dates.HourCycle != 12 || dates.FirstWeekday == nil || *dates.FirstWeekday != time.Friday {
		t.Fatalf("date settings = %+v, locale calls %d", dates, localeCalls)
	}
	changeSetting(t, portal, gnomeCalendarGroup, "week-start-day", "default")
	waitPosted(func() bool { return localeCalls == 2 })
	if got := p.DatePreferences(); got.FirstWeekday != nil || got.HourCycle != 12 {
		t.Fatalf("date settings after reset = %+v", got)
	}
	if appearanceCalls != 1 || scrollbarCalls != 1 || p.ScrollbarPreference() != platform.ScrollbarAutoHide ||
		p.MotionMode(false) != platform.MotionWithoutMovement || !p.DarkAppearance() {
		t.Fatalf("snapshot = %+v, appearance calls %d, scrollbar calls %d", p.settings, appearanceCalls, scrollbarCalls)
	}
	changeSetting(t, portal, gnomeInterfaceGroup, "overlay-scrolling", true)
	changeSetting(t, portal, gnomeInterfaceGroup, "overlay-scrolling", false)
	waitPosted(func() bool { return p.ScrollbarPreference() == platform.ScrollbarAlways })
	if appearanceCalls != 1 || scrollbarCalls != 2 {
		t.Fatalf("scrollbar-only change: appearance calls %d, scrollbar calls %d", appearanceCalls, scrollbarCalls)
	}
	changeSetting(t, portal, gnomeInterfaceGroup, "overlay-scrolling", "invalid")
	changeSetting(t, portal, appearanceGroup, "reduced-motion", uint32(0))
	waitPosted(func() bool { return p.MotionMode(false) == platform.MotionFull })
	if appearanceCalls != 2 || scrollbarCalls != 2 {
		t.Fatalf("motion change: appearance calls %d, scrollbar calls %d", appearanceCalls, scrollbarCalls)
	}
	csd.SetTitleBarDirection(true)
	changeSetting(t, portal, gnomeWindowManagerGroup, "button-layout", "close:minimize,maximize,close")
	waitPosted(func() bool { return csdChanges > 0 })
	left, right, style := csd.DrawnControls()
	if csdChanges != 1 || ssdChanges != 0 || style != platform.WindowControlStyleGNOME ||
		!slices.Equal(left, []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose}) ||
		!slices.Equal(right, []platform.WindowControl{platform.WindowControlClose}) ||
		csd.StandardTitleBarHeight() != platform.LinuxTitleBarStandardHeight {
		t.Fatalf("title bar after setting change: controls (%v, %v), style %v, notifications CSD=%d SSD=%d", left, right, style, csdChanges, ssdChanges)
	}
	replacementCalls := 0
	p.WatchScrollbarPreference(func() { checkThread(); replacementCalls++ })
	changeSetting(t, portal, gnomeInterfaceGroup, "overlay-scrolling", true)
	waitPosted(func() bool { return p.ScrollbarPreference() == platform.ScrollbarAutoHide })
	p.WatchScrollbarPreference(nil)
	changeSetting(t, portal, gnomeInterfaceGroup, "overlay-scrolling", false)
	waitPosted(func() bool { return p.ScrollbarPreference() == platform.ScrollbarAlways })
	if appearanceCalls != 2 || scrollbarCalls != 2 || replacementCalls != 1 {
		t.Fatalf("replaced/unsubscribed watcher: appearance calls %d, old scrollbar calls %d, new calls %d", appearanceCalls, scrollbarCalls, replacementCalls)
	}
	// The Wayland backend uses the same D-Bus SNI service and external
	// chooser contract as X11. Neither needs an X display in the client.
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "ambi-service-test")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "zenity"), []byte("#!/bin/sh\n[ -n \"$WAYLAND_DISPLAY\" ] && echo /chosen/file\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	var selected string
	p.SaveFile(nil, platform.SaveOptions{Name: "file"}, func(path string, err error) {
		checkThread()
		if err != nil {
			t.Error(err)
		}
		selected = path
	})
	waitPosted(func() bool { return selected == "/chosen/file" })
	activated := false
	tr, err := p.NewTray(platform.TraySpec{Tooltip: "test", Activate: true}, trayAction(func() { checkThread(); activated = true }))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	name, ok := watcher.Registered(3 * time.Second)
	if !ok {
		t.Fatal("status item was not registered")
	}
	if err := watcher.Conn().Object(name, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(0), int32(0)).Err; err != nil {
		t.Fatal(err)
	}
	waitPosted(func() bool { return activated })

	// Verify SystemPreferencesSource reads full portal preference keys and fires WatchSystemPreferences.
	prefCalls := 0
	p.WatchSystemPreferences(func() { checkThread(); prefCalls++ })
	changeSetting(t, portal, appearanceGroup, "contrast", uint32(1))
	changeSetting(t, portal, gnomeInterfaceGroup, "text-scaling-factor", 1.5)
	changeSetting(t, portal, gnomeInterfaceGroup, "cursor-blink", false)
	changeSetting(t, portal, gnomePeripheralsMouseGroup, "double-click", int32(260))
	changeSetting(t, portal, gnomePeripheralsMouseGroup, "drag-threshold", int32(10))
	changeSetting(t, portal, gnomeA11yAppsGroup, "screen-reader-enabled", true)
	waitPosted(func() bool {
		sp := p.SystemPreferences()
		return prefCalls > 0 && sp.HighContrast && sp.TextScale == 1.5 && sp.CaretBlinkInterval == 0 &&
			sp.DoubleClickInterval == 260*time.Millisecond && sp.DragThreshold == 10 && sp.ScreenReaderActive
	})
}

const (
	gnomePeripheralsMouseGroup = "org.gnome.desktop.peripherals.mouse"
	gnomeA11yAppsGroup         = "org.gnome.desktop.a11y.applications"
)

type trayAction func()

func (f trayAction) Activated()          { f() }
func (f trayAction) MenuSelected(string) {}

type titleBarRecorder struct {
	platform.Handler
	changed func()
}

func (t titleBarRecorder) TitleBarChanged() { t.changed() }

func TestPortalTitleBarChangedSkipsClosedSibling(t *testing.T) {
	startPortalBus(t)
	portal, f := servePortal(t)
	p := &Platform{wake: [2]int{-1, -1}}
	p.startDesktopServices()
	defer p.Services.Close()

	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no portal ReadAll")
	}
	f.reply <- portalValues{}

	var calls int
	var w1, w2 *window
	w1 = &window{
		p:       p,
		current: wlConfigureState{csd: true},
		handler: titleBarRecorder{changed: func() {
			calls++
			w2.closed = true
		}},
	}
	w2 = &window{
		p:       p,
		current: wlConfigureState{csd: true},
		handler: titleBarRecorder{changed: func() {
			calls++
			w1.closed = true
		}},
	}
	p.windows = map[uintptr]*window{1: w1, 2: w2}

	changeSetting(t, portal, gnomeWindowManagerGroup, "button-layout", "close:maximize")
	for limit := time.Now().Add(3 * time.Second); time.Now().Before(limit); time.Sleep(time.Millisecond) {
		p.mu.Lock()
		work := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range work {
			fn()
		}
		if calls > 0 {
			break
		}
	}
	if calls != 1 {
		t.Fatalf("TitleBarChanged calls = %d, want 1 (closed sibling must be skipped)", calls)
	}
}
