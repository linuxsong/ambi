//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

// TestX11XSettingsAppearance plays an XSETTINGS manager on the test
// connection: it starts (MANAGER message), changes the theme and animation
// preferences, then exits.
func TestX11XSettingsAppearance(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		x := tx.x
		calls := 0 // UI thread only
		h.do(func() {
			if p.DarkAppearance() || p.MotionMode(false) != platform.MotionFull {
				t.Error("non-default preferences without a settings manager")
			}
			if p.MotionMode(true) != platform.MotionInstant {
				t.Error("forced reduction should finish animations instantly")
			}
			p.WatchAppearance(func() { calls++ })
		})
		owner := x.createWindow(tx.dpy, tx.root, -10, -10, 1, 1, 0, 0, classInputOnly, 0, 0, nil)
		setPreferences := func(theme string, animations int32) {
			data := encodeXSettings(binary.LittleEndian, xsetting{"Net/ThemeName", theme},
				xsetting{"Gtk/EnableAnimations", animations})
			x.changeProperty(tx.dpy, owner, p.atoms.xsettingsSettings, p.atoms.xsettingsSettings, 8, propModeReplace, &data[0], int32(len(data)))
			tx.sync()
		}
		setPreferences("Adwaita-dark", 0)
		x.setSelectionOwner(tx.dpy, p.atoms.xsettings, owner, 0)
		var ev xEvent
		cm := eventAs[xClientMessageEvent](&ev)
		cm.Type, cm.Window, cm.MessageType, cm.Format = evClientMessage, tx.root, p.atoms.manager, 32
		cm.Data[1], cm.Data[2] = int64(p.atoms.xsettings), int64(owner)
		x.sendEvent(tx.dpy, tx.root, 0, maskStructure, &ev)
		tx.sync()
		state := func() string {
			return fmt.Sprintf("dark %v, motion %v, callbacks %d", p.DarkAppearance(), p.MotionMode(false), calls)
		}
		wait := func(desc string, dark bool, mode platform.MotionMode, count int) {
			h.waitFor(desc, func() bool {
				return p.DarkAppearance() == dark && p.MotionMode(false) == mode && calls == count
			}, state)
		}
		wait("initial preferences", true, platform.MotionInstant, 1)
		setPreferences("Adwaita-dark", 1)
		wait("animation setting changed without a theme change", true, platform.MotionFull, 2)
		setPreferences("Adwaita", 1)
		wait("light theme", false, platform.MotionFull, 3)
		setPreferences("Breeze-Dark", 0)
		wait("dark theme and animations disabled again", true, platform.MotionInstant, 4)
		x.destroyWindow(tx.dpy, owner)
		tx.sync()
		wait("defaults after the manager exited", false, platform.MotionFull, 5)
		h.do(func() {
			if p.xsettingsOwner != 0 {
				t.Errorf("settings owner %#x after it was destroyed", p.xsettingsOwner)
			}
		})
	})
}

func TestX11XSettingsScrollbars(t *testing.T) {
	p := runHarness(t, func(h *harness) {
		p, tx, x := h.p, h.tx, h.tx.x
		calls := 0
		h.do(func() {
			if p.ScrollbarPreference() != platform.ScrollbarAlways {
				t.Error("scrollbars should stay visible without a settings manager")
			}
			p.WatchScrollbarPreference(func() { calls++ })
		})
		write := func(owner uint64, settings ...xsetting) {
			data := encodeXSettings(binary.LittleEndian, settings...)
			x.changeProperty(tx.dpy, owner, p.atoms.xsettingsSettings, p.atoms.xsettingsSettings, 8, propModeReplace, &data[0], int32(len(data)))
			tx.sync()
		}
		announce := func(settings ...xsetting) uint64 {
			owner := x.createWindow(tx.dpy, tx.root, -10, -10, 1, 1, 0, 0, classInputOnly, 0, 0, nil)
			write(owner, settings...)
			x.setSelectionOwner(tx.dpy, p.atoms.xsettings, owner, 0)
			var ev xEvent
			cm := eventAs[xClientMessageEvent](&ev)
			cm.Type, cm.Window, cm.MessageType, cm.Format = evClientMessage, tx.root, p.atoms.manager, 32
			cm.Data[1], cm.Data[2] = int64(p.atoms.xsettings), int64(owner)
			x.sendEvent(tx.dpy, tx.root, 0, maskStructure, &ev)
			tx.sync()
			return owner
		}
		wait := func(desc string, owner uint64, preference platform.ScrollbarPreference, count int) {
			h.waitFor(desc, func() bool {
				return p.xsettingsOwner == owner && p.ScrollbarPreference() == preference && calls == count
			}, func() string {
				return fmt.Sprintf("manager %#x, preference %v, callbacks %d", p.xsettingsOwner, p.ScrollbarPreference(), calls)
			})
		}
		auto := xsetting{"Gtk/OverlayScrolling", int32(1)}
		first := announce(auto)
		wait("manager enabled overlay scrolling", first, platform.ScrollbarAutoHide, 1)
		write(first, xsetting{"Gtk/OverlayScrolling", int32(0)})
		wait("live setting made scrollbars always visible", first, platform.ScrollbarAlways, 2)
		write(first, auto)
		wait("live setting enabled overlay scrolling", first, platform.ScrollbarAutoHide, 3)
		write(first, xsetting{"Gtk/OverlayScrolling", int32(2)})
		wait("invalid preference fell back to always visible", first, platform.ScrollbarAlways, 4)
		second := announce(auto)
		wait("replacement manager enabled overlay scrolling", second, platform.ScrollbarAutoHide, 5)
		write(first, xsetting{"Gtk/OverlayScrolling", int32(0)})
		x.destroyWindow(tx.dpy, first)
		tx.sync()
		wait("old manager stopped affecting policy", second, platform.ScrollbarAutoHide, 5)
		x.destroyWindow(tx.dpy, second)
		tx.sync()
		wait("manager exit restored the fallback", 0, platform.ScrollbarAlways, 6)
	})
	if p.scrollbarPreferenceChanged != nil {
		t.Fatal("shutdown retained the scrollbar observer")
	}
}

func TestX11SystemPreferencesFallbackAndClickInterval(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, tx, x := h.p, h.tx, h.tx.x
		prefCalls := 0
		h.do(func() {
			if got := p.DoubleClickInterval(); got != platform.DefaultDoubleClickInterval {
				t.Fatalf("default DoubleClickInterval = %v, want %v", got, platform.DefaultDoubleClickInterval)
			}
			p.WatchSystemPreferences(func() { prefCalls++ })
		})
		owner := x.createWindow(tx.dpy, tx.root, -10, -10, 1, 1, 0, 0, classInputOnly, 0, 0, nil)
		data := encodeXSettings(binary.LittleEndian,
			xsetting{"Net/ThemeName", "Adwaita-HighContrast"},
			xsetting{"Gdk/WindowScalingFactor", int32(2)},
			xsetting{"Xft/DPI", int32(294912)},
			xsetting{"Net/CursorBlink", int32(0)},
			xsetting{"Net/DoubleClickTime", int32(250)},
			xsetting{"Net/DndDragThreshold", int32(12)},
		)
		x.changeProperty(tx.dpy, owner, p.atoms.xsettingsSettings, p.atoms.xsettingsSettings, 8, propModeReplace, &data[0], int32(len(data)))
		tx.sync()
		x.setSelectionOwner(tx.dpy, p.atoms.xsettings, owner, 0)
		var ev xEvent
		cm := eventAs[xClientMessageEvent](&ev)
		cm.Type, cm.Window, cm.MessageType, cm.Format = evClientMessage, tx.root, p.atoms.manager, 32
		cm.Data[1], cm.Data[2] = int64(p.atoms.xsettings), int64(owner)
		x.sendEvent(tx.dpy, tx.root, 0, maskStructure, &ev)
		tx.sync()
		h.waitFor("XSETTINGS system preferences update", func() bool {
			return prefCalls >= 1 && p.SystemPreferences().HighContrast
		}, func() string { return fmt.Sprintf("prefCalls=%d snap=%+v", prefCalls, p.SystemPreferences()) })
		h.do(func() {
			snap := p.SystemPreferences()
			if !snap.HighContrast || snap.TextScale != 1.5 || snap.CaretBlinkInterval != 0 ||
				snap.DoubleClickInterval != 250*time.Millisecond || snap.DragThreshold != 12 {
				t.Fatalf("unexpected X11 XSETTINGS fallback snap = %+v", snap)
			}
			var cc clickCounter
			if cc.press(platform.PointerButtonPrimary, 1000, 10, 10, p.DoubleClickInterval()) != 1 ||
				cc.press(platform.PointerButtonPrimary, 1200, 10, 10, p.DoubleClickInterval()) != 2 ||
				cc.press(platform.PointerButtonPrimary, 1500, 10, 10, p.DoubleClickInterval()) != 1 {
				t.Fatal("dynamic X11 DoubleClickInterval did not bound clickCounter")
			}
		})
		x.destroyWindow(tx.dpy, owner)
		tx.sync()
	})
}

func TestX11GNOMEStartupOffsetAndHotSwitch(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	tx := openTestX(t, x)
	screen := x.defaultScreen(tx.dpy)
	rmAtom := x.internAtom(tx.dpy, "RESOURCE_MANAGER", 0)
	strAtom := x.internAtom(tx.dpy, "STRING", 0)
	xsSelAtom := x.internAtom(tx.dpy, fmt.Sprintf("_XSETTINGS_S%d", screen), 0)
	xsPropAtom := x.internAtom(tx.dpy, "_XSETTINGS_SETTINGS", 0)

	origRM, origRMType := tx.property(tx.root, rmAtom)
	t.Cleanup(func() {
		if len(origRM) > 0 && origRMType != 0 {
			x.changeProperty(tx.dpy, tx.root, rmAtom, origRMType, 8, propModeReplace, &origRM[0], int32(len(origRM)))
		} else {
			x.deleteProperty(tx.dpy, tx.root, rmAtom)
		}
		tx.sync()
	})

	rm := []byte("Xft.dpi:\t240\n")
	x.changeProperty(tx.dpy, tx.root, rmAtom, strAtom, 8, propModeReplace, &rm[0], int32(len(rm)))

	owner := x.createWindow(tx.dpy, tx.root, -10, -10, 1, 1, 0, 0, classInputOnly, 0, 0, nil)
	t.Cleanup(func() {
		x.destroyWindow(tx.dpy, owner)
		tx.sync()
	})
	writeOwner := func(settings ...xsetting) {
		data := encodeXSettings(binary.LittleEndian, settings...)
		x.changeProperty(tx.dpy, owner, xsPropAtom, xsPropAtom, 8, propModeReplace, &data[0], int32(len(data)))
		tx.sync()
	}
	writeOwner(
		xsetting{"Gdk/WindowScalingFactor", int32(2)},
		xsetting{"Gdk/UnscaledDPI", int32(122880)},
		xsetting{"Xft/DPI", int32(245760)},
	)
	x.setSelectionOwner(tx.dpy, xsSelAtom, owner, 0)
	tx.sync()

	t.Run("gnome_240dpi_startup_offset_and_hot_switch", func(t *testing.T) {
		t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
		runHarness(t, func(h *harness) {
			p := h.p
			prefCalls := 0
			h.do(func() {
				if p.scale != 2.5 {
					t.Fatalf("p.scale = %v, want 2.5", p.scale)
				}
				if got := p.StartupTextScaleFactor(); got != 1.25 {
					t.Fatalf("StartupTextScaleFactor() = %v, want 1.25", got)
				}
				if got := p.SystemPreferences().TextScale; got != 1.25 {
					t.Fatalf("initial TextScale = %v, want 1.25", got)
				}
				p.WatchSystemPreferences(func() { prefCalls++ })
			})

			// Hot-switch GNOME text scale back to 1.0: startup B must remain frozen at 1.25.
			writeOwner(
				xsetting{"Gdk/WindowScalingFactor", int32(2)},
				xsetting{"Gdk/UnscaledDPI", int32(98304)},
				xsetting{"Xft/DPI", int32(196608)},
			)
			h.waitFor("hot-switch TextScale to 1.0", func() bool {
				return prefCalls >= 1 && p.SystemPreferences().TextScale == 1.0
			}, func() string { return fmt.Sprintf("prefCalls=%d snap=%+v", prefCalls, p.SystemPreferences()) })

			h.do(func() {
				if got := p.StartupTextScaleFactor(); got != 1.25 {
					t.Fatalf("hot-switch altered StartupTextScaleFactor() to %v, want frozen 1.25", got)
				}
				// Portal updates must never change StartupTextScaleFactor either.
				p.applyPortalSettings(linuxdesktop.PortalSettings{HasTextScale: true, TextScale: 1.5})
				if got := p.StartupTextScaleFactor(); got != 1.25 {
					t.Fatalf("Portal update altered StartupTextScaleFactor() to %v, want frozen 1.25", got)
				}
				if got := p.SystemPreferences().TextScale; got != 1.5 {
					t.Fatalf("Portal TextScale = %v, want 1.5", got)
				}
			})
		})
	})

	for _, desk := range []string{"KDE", "XFCE", "MATE", "i3"} {
		t.Run("non_gnome_"+desk+"_no_offset", func(t *testing.T) {
			t.Setenv("XDG_CURRENT_DESKTOP", desk)
			t.Setenv("DESKTOP_SESSION", desk)
			writeOwner(
				xsetting{"Gdk/WindowScalingFactor", int32(2)},
				xsetting{"Gdk/UnscaledDPI", int32(122880)},
				xsetting{"Xft/DPI", int32(245760)},
			)
			runHarness(t, func(h *harness) {
				h.do(func() {
					if got := h.p.StartupTextScaleFactor(); got != 1.0 {
						t.Fatalf("%s StartupTextScaleFactor() = %v, want 1.0", desk, got)
					}
				})
			})
		})
	}
}
