//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/dbusconn"
)

// Test seam (nil in production).
var dialPortalBus func(context.Context, dbusconn.DialOptions) (*dbusconn.ManagedConn, error)

const (
	portalName                 = "org.freedesktop.portal.Desktop"
	portalPath                 = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	settingsInterface          = "org.freedesktop.portal.Settings"
	appearanceGroup            = "org.freedesktop.appearance"
	gnomeInterfaceGroup        = "org.gnome.desktop.interface"
	gnomeCalendarGroup         = "org.gnome.desktop.calendar"
	gnomeWindowManagerGroup    = "org.gnome.desktop.wm.preferences"
	gnomePeripheralsMouseGroup = "org.gnome.desktop.peripherals.mouse"
	gnomeA11yAppsGroup         = "org.gnome.desktop.a11y.applications"
	busInterface               = "org.freedesktop.DBus"
)

// PortalSettings holds desktop preferences read from org.freedesktop.portal.Settings.
// Zero-is-unset Has* flags distinguish explicit portal settings from omitted keys
// so callers (such as X11) can fall back field-by-field to XSETTINGS.
type PortalSettings struct {
	Dark, HasColorScheme bool
	Reduced, HasReduced  bool
	HasAccent            bool
	AccentRGBA           [4]float32
	HighContrast         bool
	HasContrast          bool
	Scrollbar            platform.ScrollbarPreference
	HasScrollbar         bool
	HasTextScale         bool
	TextScale            float32
	HasCaretBlink        bool
	CaretBlinkInterval   time.Duration
	DoubleClickInterval  time.Duration
	DragThreshold        float32
	ScreenReaderEnabled  bool
	TitleBar             TitleBarSettings
	CursorTheme          string
	CursorSize           int32
}
type portalValues map[string]map[string]dbus.Variant

func parsePortalAccent(v dbus.Variant) ([4]float32, bool) {
	if !v.Signature().Empty() {
		// Unmarshal accepts []any (godbus D-Bus struct default) and Go float slices.
	}
	var rgb [3]float64
	switch raw := v.Value().(type) {
	case []any:
		if len(raw) != 3 {
			return [4]float32{}, false
		}
		for i := range 3 {
			f, ok := raw[i].(float64)
			if !ok {
				return [4]float32{}, false
			}
			rgb[i] = f
		}
	case []float64:
		if len(raw) != 3 {
			return [4]float32{}, false
		}
		copy(rgb[:], raw)
	case [3]float64:
		rgb = raw
	default:
		return [4]float32{}, false
	}
	for _, c := range rgb {
		if math.IsNaN(c) || math.IsInf(c, 0) || c < 0 || c > 1 {
			return [4]float32{}, false
		}
	}
	return [4]float32{float32(rgb[0]), float32(rgb[1]), float32(rgb[2]), 1}, true
}

func (v portalValues) desktopSettings() PortalSettings {
	var p PortalSettings
	app := v[appearanceGroup]
	iface := v[gnomeInterfaceGroup]

	if color, ok := app["color-scheme"].Value().(uint32); ok {
		switch color {
		case 1:
			p.HasColorScheme, p.Dark = true, true
		case 2:
			p.HasColorScheme, p.Dark = true, false
		}
	}
	if rgba, ok := parsePortalAccent(app["accent-color"]); ok {
		p.HasAccent, p.AccentRGBA = true, rgba
	}
	if contrast, ok := app["contrast"].Value().(uint32); ok && (contrast == 0 || contrast == 1) {
		p.HasContrast = true
		p.HighContrast = contrast == 1
	}

	motion, okMotion := app["reduced-motion"].Value().(uint32)
	animations, compat := iface["enable-animations"].Value().(bool)
	switch {
	case okMotion:
		if motion == 0 || motion == 1 {
			p.HasReduced = true
			p.Reduced = motion == 1
		}
	case compat:
		p.HasReduced = true
		p.Reduced = !animations
	}

	if overlay, ok := iface["overlay-scrolling"].Value().(bool); ok {
		p.HasScrollbar = true
		if overlay {
			p.Scrollbar = platform.ScrollbarAutoHide
		}
	}
	if scale, ok := iface["text-scaling-factor"].Value().(float64); ok && !math.IsNaN(scale) && !math.IsInf(scale, 0) && scale > 0 {
		p.HasTextScale = true
		p.TextScale = float32(scale)
	}
	blink, okBlink := iface["cursor-blink"].Value().(bool)
	blinkMs, okBlinkTime := iface["cursor-blink-time"].Value().(int32)
	if okBlink && !blink {
		p.HasCaretBlink = true
		p.CaretBlinkInterval = 0
	} else if okBlinkTime && blinkMs > 0 && (!okBlink || blink) {
		p.HasCaretBlink = true
		p.CaretBlinkInterval = time.Duration(blinkMs) * time.Millisecond / 2
	}

	mouse := v[gnomePeripheralsMouseGroup]
	if dbl, ok := mouse["double-click"].Value().(int32); ok && dbl > 0 {
		p.DoubleClickInterval = time.Duration(dbl) * time.Millisecond
	}
	if drag, ok := mouse["drag-threshold"].Value().(int32); ok && drag > 0 {
		p.DragThreshold = float32(drag)
	}
	if sr, ok := v[gnomeA11yAppsGroup]["screen-reader-enabled"].Value().(bool); ok {
		p.ScreenReaderEnabled = sr
	}

	p.CursorTheme, _ = iface["cursor-theme"].Value().(string)
	p.CursorSize, _ = iface["cursor-size"].Value().(int32)
	// Corresponds to GTK's gdksettings-wayland.c portal mapping.
	settings := v[gnomeWindowManagerGroup]
	p.TitleBar.Layout, p.TitleBar.HasLayout = settings["button-layout"].Value().(string)
	if value, ok := settings["action-double-click-titlebar"].Value().(string); ok {
		p.TitleBar.DoubleClick = ParseTitleBarAction(value)
	}
	if value, ok := settings["action-middle-click-titlebar"].Value().(string); ok {
		p.TitleBar.MiddleClick = ParseTitleBarAction(value)
	}
	if value, ok := settings["action-right-click-titlebar"].Value().(string); ok {
		p.TitleBar.RightClick = ParseTitleBarAction(value)
	}
	return p
}

// StartPortal watches GNOME's date preferences and, when desktopChanged is
// set, the desktop preferences and AT-SPI listener count. Callbacks run on
// the UI thread.
func (s *Services) StartPortal(desktopChanged func(PortalSettings)) {
	groups := []string{gnomeInterfaceGroup, gnomeCalendarGroup}
	if desktopChanged != nil {
		groups = append(groups, appearanceGroup, gnomeWindowManagerGroup, gnomePeripheralsMouseGroup, gnomeA11yAppsGroup)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelPortal = cancel
	if desktopChanged != nil {
		go ObserveATSPIListeners(ctx, func(count int) {
			active := count > 0
			s.post(func() {
				if ctx.Err() != nil {
					return
				}
				if s.atspiActive == active {
					return
				}
				s.atspiActive = active
				if s.atspiChanged != nil {
					s.atspiChanged(active)
				}
			})
		})
	}
	go watchPortal(ctx, groups, func(values portalValues) {
		dates := values.datePreferences()
		var desktop PortalSettings
		if desktopChanged != nil {
			desktop = values.desktopSettings()
		}
		s.post(func() {
			if ctx.Err() != nil {
				return
			}
			changed := dates != s.dates
			s.dates = dates
			if desktopChanged != nil {
				desktopChanged(desktop)
			}
			if changed && s.localeChanged != nil {
				s.localeChanged()
			}
		})
	})
}

var _ platform.LocaleWatcher = (*Services)(nil)
var _ platform.LocaleDatePreferences = (*Services)(nil)

// WatchLocale observes changes to the GNOME portal date settings. Language
// and regional format environment variables are read once at startup.
func (s *Services) WatchLocale(changed func()) { s.localeChanged = changed }

// DatePreferences returns the latest settings received from the portal.
func (s *Services) DatePreferences() platform.DatePreferences {
	result := platform.DatePreferences{HourCycle: s.dates.hourCycle}
	if s.dates.hasWeekday {
		result.FirstWeekday = new(s.dates.weekday)
	}
	return result
}

type portalDatePreferences struct {
	weekday    time.Weekday
	hasWeekday bool
	hourCycle  uint8
}

func (v portalValues) datePreferences() portalDatePreferences {
	var result portalDatePreferences
	weekday, _ := v[gnomeCalendarGroup]["week-start-day"].Value().(string)
	for day, name := range [...]string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"} {
		if weekday == name {
			result.weekday, result.hasWeekday = time.Weekday(day), true
			break
		}
	}
	clock, _ := v[gnomeInterfaceGroup]["clock-format"].Value().(string)
	switch clock {
	case "12h":
		result.hourCycle = 12
	case "24h":
		result.hourCycle = 24
	}
	return result
}

// godbus invokes DeliverSignal in wire order before making later method
// replies available. Drain those signals before accepting a ReadAll result.
type portalSignals struct {
	mu      sync.Mutex
	signals []*dbus.Signal
	wake    chan struct{}
}

func (q *portalSignals) DeliverSignal(_, _ string, sig *dbus.Signal) {
	q.mu.Lock()
	q.signals = append(q.signals, sig)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *portalSignals) drain() []*dbus.Signal {
	q.mu.Lock()
	defer q.mu.Unlock()
	signals := q.signals
	q.signals = nil
	return signals
}

// Recover from short startup and restart gaps. A nil channel leaves only
// D-Bus signals and cancellation active after the last retry.
type preferenceRetries int

func (r *preferenceRetries) next() <-chan time.Time {
	delays := [...]time.Duration{250 * time.Millisecond, time.Second}
	if int(*r) >= len(delays) {
		return nil
	}
	delay := delays[*r]
	*r += 1
	return time.After(delay)
}

// Each watch returns true on loss of an established subscription. A broken
// connection clears stale state and starts a fresh, bounded reconnect window.
func watchPreferenceBus(ctx context.Context, watch func() bool, clear func()) {
	var retries preferenceRetries
	for ctx.Err() == nil {
		connected := watch()
		if ctx.Err() != nil {
			return
		}
		if connected {
			retries = 0
		}
		if retries == 0 {
			clear()
		}
		retry := retries.next()
		if retry == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-retry:
		}
	}
}

func ownerMissing(err error) bool {
	var e dbus.Error
	return errors.As(err, &e) && (e.Name == dbusName+".Error.NameHasNoOwner" || e.Name == dbusName+".Error.ServiceUnknown")
}

func watchPortal(ctx context.Context, groups []string, publish func(portalValues)) {
	watchPreferenceBus(ctx, func() bool {
		return watchPortalBus(ctx, groups, publish)
	}, func() { publish(nil) })
}

func watchPortalBus(ctx context.Context, groups []string, publish func(portalValues)) bool {
	if ctx.Err() != nil {
		return false
	}
	queue := &portalSignals{wake: make(chan struct{}, 1)}
	writeFailCh := make(chan struct{}, 1)
	opts := dbusconn.DialOptions{
		SignalHandler: queue,
		WriteTimeout:  dbusWriteTimeout,
		OnWriteFail: func() {
			signalWake(writeFailCh)
		},
	}
	handshakeCtx, cancelHandshake := context.WithTimeout(ctx, dbusHandshakeTimeout)
	var (
		mc  *dbusconn.ManagedConn
		err error
	)
	if dialPortalBus != nil {
		mc, err = dialPortalBus(handshakeCtx, opts)
	} else {
		mc, err = dbusconn.DialManagedSessionBus(handshakeCtx, opts)
	}
	cancelHandshake()
	if err != nil {
		return false
	}
	stopCtx := mc.CloseOnContext(ctx)
	defer func() {
		stopCtx()
		_ = mc.Close()
	}()
	conn := mc.Conn()
	setup, cancel := context.WithTimeout(ctx, dbusHandshakeTimeout)
	defer cancel()
	if conn.AddMatchSignalContext(setup, dbus.WithMatchSender(busInterface), dbus.WithMatchInterface(busInterface), dbus.WithMatchObjectPath("/org/freedesktop/DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, portalName)) != nil {
		return false
	}
	if conn.AddMatchSignalContext(setup, dbus.WithMatchSender(portalName), dbus.WithMatchInterface(settingsInterface), dbus.WithMatchObjectPath(portalPath), dbus.WithMatchMember("SettingChanged")) != nil {
		return false
	}

	initial := conn.BusObject().CallWithContext(setup, busInterface+".GetNameOwner", 0, portalName)
	cancel()
	var owner string
	if err := initial.Store(&owner); err != nil {
		if !ownerMissing(err) {
			return false
		}
		// Let the bus activate the desktop portal on first use. Its
		// NameOwnerChanged will start the same read as a replacement.
		conn.BusObject().GoWithContext(ctx, busInterface+".StartServiceByName", 0, nil, portalName, uint32(0))
	}
	var read *dbus.Call
	var result <-chan *dbus.Call
	var cancelRead context.CancelFunc
	var retries preferenceRetries
	var retry <-chan time.Time
	values := portalValues{}
	readAll := func() {
		var readContext context.Context
		readContext, cancelRead = context.WithTimeout(ctx, 10*time.Second)
		read = conn.Object(owner, portalPath).GoWithContext(readContext, settingsInterface+".ReadAll", 0, nil, groups)
		result = read.Done
	}
	readOwner := func(next string) {
		if cancelRead != nil {
			cancelRead()
			cancelRead = nil
		}
		owner, read, result, values = next, nil, nil, portalValues{}
		retries, retry = 0, nil
		if owner == "" {
			publish(nil)
			return
		}
		readAll()
	}
	defer func() {
		if cancelRead != nil {
			cancelRead()
		}
	}()
	readOwner(owner)
	for {
		var completed *dbus.Call
		select {
		case <-ctx.Done():
			return false
		case <-writeFailCh:
			return ctx.Err() == nil
		case <-conn.Context().Done():
			return ctx.Err() == nil
		case <-retry:
			retry = nil
			if ctx.Err() != nil {
				return false
			}
			readAll()
		case <-queue.wake:
		case completed = <-result:
		}
		if ctx.Err() != nil {
			return false
		}
		for _, sig := range queue.drain() {
			// GetNameOwner already observed every earlier ownership transition.
			if sig.Sequence <= initial.ResponseSequence {
				continue
			}
			switch sig.Name {
			case busInterface + ".NameOwnerChanged":
				if sig.Sender != busInterface || len(sig.Body) != 3 || sig.Body[0] != portalName {
					continue
				}
				if next, ok := sig.Body[2].(string); ok {
					readOwner(next)
				}
			case settingsInterface + ".SettingChanged":
				if sig.Sender != owner || sig.Path != portalPath || len(sig.Body) != 3 {
					continue
				}
				group, okGroup := sig.Body[0].(string)
				key, okKey := sig.Body[1].(string)
				v, ok := sig.Body[2].(dbus.Variant)
				if !okGroup || !okKey || !ok || !slices.Contains(groups, group) {
					continue
				}
				if values[group] == nil {
					values[group] = make(map[string]dbus.Variant)
				}
				values[group][key] = v
				if read == nil {
					publish(values)
				}
			}
		}
		if completed != nil && completed == read {
			var snapshot portalValues
			err := completed.Store(&snapshot)
			if err == nil {
				for group, keys := range snapshot {
					if values[group] == nil {
						values[group] = keys
						continue
					}
					for key, v := range keys {
						if _, changed := values[group][key]; !changed {
							values[group][key] = v
						}
					}
				}
			}
			read, result = nil, nil
			cancelRead()
			cancelRead = nil
			// A backend may still be starting. Fill missing groups without
			// overwriting SettingChanged values or assuming GNOME is present.
			if !ownerMissing(err) && (err != nil || slices.ContainsFunc(groups, func(group string) bool {
				return len(values[group]) == 0
			})) {
				retry = retries.next()
			}
			publish(values)
		}
	}
}
