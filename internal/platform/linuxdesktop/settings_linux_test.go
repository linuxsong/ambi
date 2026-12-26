//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"bufio"
	"math"
	"os/exec"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestPortalFallback(t *testing.T) {
	for _, tc := range []struct {
		scheme, motion, animations, overlay any
		want                                PortalSettings
	}{
		{nil, nil, nil, nil, PortalSettings{}},
		{"dark", "invalid", false, false, PortalSettings{HasReduced: true, Reduced: true, HasScrollbar: true}},
		{uint32(1), uint32(0), false, true, PortalSettings{HasColorScheme: true, Dark: true, HasReduced: true, HasScrollbar: true, Scrollbar: platform.ScrollbarAutoHide}},
		{uint32(2), uint32(1), true, uint32(1), PortalSettings{HasColorScheme: true, HasReduced: true, Reduced: true}},
		{uint32(99), uint32(99), false, "true", PortalSettings{}},
		{true, nil, uint32(0), nil, PortalSettings{}},
	} {
		values := portalValues{appearanceGroup: {}, gnomeInterfaceGroup: {}}
		if tc.scheme != nil {
			values[appearanceGroup]["color-scheme"] = dbus.MakeVariant(tc.scheme)
		}
		if tc.motion != nil {
			values[appearanceGroup]["reduced-motion"] = dbus.MakeVariant(tc.motion)
		}
		if tc.animations != nil {
			values[gnomeInterfaceGroup]["enable-animations"] = dbus.MakeVariant(tc.animations)
		}
		if tc.overlay != nil {
			values[gnomeInterfaceGroup]["overlay-scrolling"] = dbus.MakeVariant(tc.overlay)
		}
		if got := values.desktopSettings(); got != tc.want {
			t.Fatalf("settings %v = %+v, want %+v", values, got, tc.want)
		}
	}
}

func TestPortalDateSettings(t *testing.T) {
	for _, tc := range []struct {
		day, clock any
		want       portalDatePreferences
	}{
		{nil, nil, portalDatePreferences{}},
		{"default", "12h", portalDatePreferences{hourCycle: 12}},
		{"sunday", "24h", portalDatePreferences{weekday: time.Sunday, hasWeekday: true, hourCycle: 24}},
		{"monday", "unknown", portalDatePreferences{weekday: time.Monday, hasWeekday: true}},
		{"tuesday", uint32(24), portalDatePreferences{weekday: time.Tuesday, hasWeekday: true}},
		{"wednesday", "12h", portalDatePreferences{weekday: time.Wednesday, hasWeekday: true, hourCycle: 12}},
		{"thursday", "24h", portalDatePreferences{weekday: time.Thursday, hasWeekday: true, hourCycle: 24}},
		{"friday", "12h", portalDatePreferences{weekday: time.Friday, hasWeekday: true, hourCycle: 12}},
		{"saturday", "24h", portalDatePreferences{weekday: time.Saturday, hasWeekday: true, hourCycle: 24}},
		{"notaday", "12h", portalDatePreferences{hourCycle: 12}},
		{uint32(1), nil, portalDatePreferences{}},
	} {
		values := portalValues{gnomeCalendarGroup: {}, gnomeInterfaceGroup: {}}
		if tc.day != nil {
			values[gnomeCalendarGroup]["week-start-day"] = dbus.MakeVariant(tc.day)
		}
		if tc.clock != nil {
			values[gnomeInterfaceGroup]["clock-format"] = dbus.MakeVariant(tc.clock)
		}
		if got := values.datePreferences(); got != tc.want {
			t.Errorf("date settings (%v, %v) = %+v, want %+v", tc.day, tc.clock, got, tc.want)
		}
	}
}

func TestPortalSystemPreferencesFullKeys(t *testing.T) {
	values := portalValues{
		appearanceGroup: {
			"color-scheme":   dbus.MakeVariant(uint32(1)),
			"accent-color":   dbus.MakeVariant([]any{0.2, 0.4, 0.8}),
			"contrast":       dbus.MakeVariant(uint32(1)),
			"reduced-motion": dbus.MakeVariant(uint32(1)),
		},
		gnomeInterfaceGroup: {
			"overlay-scrolling":   dbus.MakeVariant(true),
			"text-scaling-factor": dbus.MakeVariant(1.5),
			"cursor-blink":        dbus.MakeVariant(true),
			"cursor-blink-time":   dbus.MakeVariant(int32(1200)),
		},
		gnomePeripheralsMouseGroup: {
			"double-click":   dbus.MakeVariant(int32(300)),
			"drag-threshold": dbus.MakeVariant(int32(12)),
		},
		gnomeA11yAppsGroup: {
			"screen-reader-enabled": dbus.MakeVariant(true),
		},
	}
	got := values.desktopSettings()
	want := PortalSettings{
		HasColorScheme:      true,
		Dark:                true,
		HasReduced:          true,
		Reduced:             true,
		HasAccent:           true,
		AccentRGBA:          [4]float32{0.2, 0.4, 0.8, 1},
		HasContrast:         true,
		HighContrast:        true,
		HasScrollbar:        true,
		Scrollbar:           platform.ScrollbarAutoHide,
		HasTextScale:        true,
		TextScale:           1.5,
		HasCaretBlink:       true,
		CaretBlinkInterval:  600 * time.Millisecond,
		DoubleClickInterval: 300 * time.Millisecond,
		DragThreshold:       12,
		ScreenReaderEnabled: true,
	}
	if got != want {
		t.Fatalf("full PortalSettings = %+v, want %+v", got, want)
	}

	// Out-of-range accent-color & disabled cursor-blink steady mode.
	bad := portalValues{
		appearanceGroup: {
			"accent-color": dbus.MakeVariant([]any{-0.1, 0.5, 1.2}),
		},
		gnomeInterfaceGroup: {
			"cursor-blink":        dbus.MakeVariant(false),
			"cursor-blink-time":   dbus.MakeVariant(int32(1200)),
			"text-scaling-factor": dbus.MakeVariant(math.NaN()),
		},
	}
	bg := bad.desktopSettings()
	if bg.HasAccent || bg.HasTextScale || !bg.HasCaretBlink || bg.CaretBlinkInterval != 0 {
		t.Fatalf("invalid portal values not sanitized: %+v", bg)
	}
}

type mockPortalSettingsServer struct {
	vals portalValues
}

func (m *mockPortalSettingsServer) ReadAll(groups []string) (map[string]map[string]dbus.Variant, *dbus.Error) {
	return m.vals, nil
}

func TestPortalHotReloadIsolatedBus(t *testing.T) {
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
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

	c, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	srv := &mockPortalSettingsServer{
		vals: portalValues{
			appearanceGroup:     {"color-scheme": dbus.MakeVariant(uint32(1)), "contrast": dbus.MakeVariant(uint32(1))},
			gnomeInterfaceGroup: {"text-scaling-factor": dbus.MakeVariant(1.25)},
		},
	}
	if err := c.Export(srv, portalPath, settingsInterface); err != nil {
		t.Fatal(err)
	}
	if r, err := c.RequestName(portalName, dbus.NameFlagReplaceExisting|dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName: %v / %v", r, err)
	}

	posted := make(chan func(), 16)
	services := New("linuxdesktop-test", func(fn func()) { posted <- fn })
	t.Cleanup(services.Close)
	var latest PortalSettings
	services.StartPortal(func(v PortalSettings) { latest = v })

	waitPosted := func(check func() bool) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for !check() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for portal update; latest=%+v", latest)
			}
		}
	}
	waitPosted(func() bool {
		return latest.HasColorScheme && latest.Dark && latest.HighContrast && latest.TextScale == 1.25
	})

	if err := c.Emit(portalPath, settingsInterface+".SettingChanged", gnomePeripheralsMouseGroup, "double-click", dbus.MakeVariant(int32(280))); err != nil {
		t.Fatal(err)
	}
	waitPosted(func() bool { return latest.DoubleClickInterval == 280*time.Millisecond })
}

func TestDrainRegSignalsTwoPassAndValidation(t *testing.T) {
	newLoop := func() (*watcherLoop, *portalSignals) {
		q := &portalSignals{wake: make(chan struct{}, 1)}
		l := &watcherLoop{
			w:      newATSPIWatcher(),
			genCtx: t.Context(),
			myGen:  1,
			reg: registryWatcher{
				queue:     q,
				owner:     ":1.1",
				ownerSeq:  5,
				eventsSeq: 8,
				ready:     true,
				count:     2,
			},
		}
		return l, q
	}

	// Same-batch ordering: listener signal before NameOwnerChanged(newOwner) must
	// not override ownerSeq or trigger against the stale owner.
	l, q := newLoop()
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 9, Sender: ":1.1", Path: registryPath, Name: registryName + ".EventListenerRegistered"})
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 10, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{registryName, ":1.1", ":1.9"}})
	l.drainRegSignals()
	if l.reg.owner != ":1.9" || l.reg.ownerSeq != 10 || l.reg.eventsSeq != 0 || l.reg.ready || l.reg.count != 0 || !l.reg.dirty {
		t.Fatalf("owner switch in batch wrong: %+v", l.reg)
	}

	// Stale NameOwnerChanged, wrong sender, or unrelated name are ignored.
	l, q = newLoop()
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 5, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{registryName, ":1.1", ""}})
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 6, Sender: ":1.99", Name: dbusOwnerSignal, Body: []any{registryName, ":1.1", ""}})
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 7, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{"org.example.Other", ":1.2", ""}})
	l.drainRegSignals()
	if l.reg.owner != ":1.1" || l.reg.ownerSeq != 5 || !l.reg.ready || l.reg.count != 2 || l.reg.dirty {
		t.Fatalf("invalid NameOwnerChanged mutated state: %+v", l.reg)
	}

	// Owner exit clears owner, ready, counts, eventsSeq, and dirty.
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 9, Sender: dbusName, Name: dbusOwnerSignal, Body: []any{registryName, ":1.1", ""}})
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 10, Sender: ":1.1", Path: registryPath, Name: registryName + ".EventListenerRegistered"})
	l.drainRegSignals()
	if l.reg.owner != "" || l.reg.ownerSeq != 9 || l.reg.eventsSeq != 0 || l.reg.ready || l.reg.count != 0 || l.reg.dirty {
		t.Fatalf("owner exit did not clear state: %+v", l.reg)
	}

	// Listener signal validation: wrong sender, wrong path, or seq <= eventsSeq ignored; valid marks dirty.
	l, q = newLoop()
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 10, Sender: ":1.2", Path: registryPath, Name: registryName + ".EventListenerRegistered"})
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 10, Sender: ":1.1", Path: "/wrong", Name: registryName + ".EventListenerRegistered"})
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 8, Sender: ":1.1", Path: registryPath, Name: registryName + ".EventListenerRegistered"})
	l.drainRegSignals()
	if l.reg.dirty {
		t.Fatalf("invalid listener signals marked dirty: %+v", l.reg)
	}
	q.DeliverSignal("", "", &dbus.Signal{Sequence: 11, Sender: ":1.1", Path: registryPath, Name: registryName + ".EventListenerDeregistered"})
	l.drainRegSignals()
	if !l.reg.dirty {
		t.Fatalf("valid EventListenerDeregistered did not mark dirty: %+v", l.reg)
	}
}
