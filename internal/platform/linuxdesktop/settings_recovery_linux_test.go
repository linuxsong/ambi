//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestPreferenceBusRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts, clears int
		watchPreferenceBus(context.Background(), func() bool {
			attempts++
			// Recover on the last retry, then lose the bus again.
			return attempts == 3
		}, func() { clears++ })
		if attempts != 5 || clears != 2 {
			t.Fatalf("attempts=%d, clears=%d; want 5 attempts and 2 clears", attempts, clears)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel()
		watchPreferenceBus(ctx, func() bool { attempts++; return false }, func() {})
		if attempts != 6 {
			t.Fatalf("retried after cancellation: %d attempts", attempts)
		}
	})
}

func requestPreferenceName(t *testing.T, conn *dbus.Conn, name string) {
	t.Helper()
	if r, err := conn.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName(%s) = %v, %v", name, r, err)
	}
}

func TestPortalSnapshotRecovery(t *testing.T) {
	startTestSessionBus(t)
	conn := testBusConn(t)
	var reads atomic.Int32
	readAll := func([]string) (portalValues, *dbus.Error) {
		n := reads.Add(1)
		if n == 1 {
			return nil, dbus.NewError(dbusName+".Error.NoReply", nil)
		}
		values := portalValues{appearanceGroup: {"color-scheme": dbus.MakeVariant(uint32(1))}}
		if n == 2 {
			// A live signal during a partial read wins over both snapshots.
			if err := conn.Emit(portalPath, settingsInterface+".SettingChanged", appearanceGroup, "color-scheme", dbus.MakeVariant(uint32(2))); err != nil {
				return nil, dbus.MakeFailedError(err)
			}
		} else if n == 3 {
			values[gnomeInterfaceGroup] = map[string]dbus.Variant{"text-scaling-factor": dbus.MakeVariant(1.25)}
		} else if n == 6 {
			// This owner never supplies the requested GNOME group.
			values[appearanceGroup]["contrast"] = dbus.MakeVariant(uint32(1))
		}
		return values, nil
	}
	if err := conn.ExportMethodTable(map[string]any{"ReadAll": readAll}, portalPath, settingsInterface); err != nil {
		t.Fatal(err)
	}
	updates := make(chan PortalSettings, 8)
	go watchPortal(t.Context(), []string{appearanceGroup, gnomeInterfaceGroup}, func(v portalValues) {
		updates <- v.desktopSettings()
	})
	wait := func(want PortalSettings) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			select {
			case got := <-updates:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("missing settings %+v after %d reads", want, reads.Load())
			}
		}
	}
	wait(PortalSettings{}) // No owner at startup.
	requestPreferenceName(t, conn, portalName)
	wait(PortalSettings{HasColorScheme: true, HasTextScale: true, TextScale: 1.25})
	if n := reads.Load(); n != 3 {
		t.Fatalf("ReadAll calls = %d, want 3", n)
	}
	if _, err := conn.ReleaseName(portalName); err != nil {
		t.Fatal(err)
	}
	wait(PortalSettings{})
	requestPreferenceName(t, conn, portalName)
	want := PortalSettings{HasColorScheme: true, Dark: true, HasContrast: true, HighContrast: true}
	wait(want)
	select {
	case got := <-updates:
		t.Fatalf("unexpected update after retry exhaustion: %+v", got)
	case <-time.After(1100 * time.Millisecond): // Longer than the longest retry delay.
	}
	if err := conn.Emit(portalPath, settingsInterface+".SettingChanged", gnomeInterfaceGroup, "text-scaling-factor", dbus.MakeVariant(1.5)); err != nil {
		t.Fatal(err)
	}
	want.HasTextScale, want.TextScale = true, 1.5
	wait(want)
	if n := reads.Load(); n != 6 {
		t.Fatalf("ReadAll calls = %d, want 3 per owner", n)
	}
}

func TestATSPIRegistryRecovery(t *testing.T) {
	startTestSessionBus(t)
	t.Setenv("AT_SPI_BUS_ADDRESS", os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	conn := testBusConn(t)
	var reads atomic.Int32
	blocked, release := make(chan struct{}), make(chan struct{})
	events := func() ([]registryListener, *dbus.Error) {
		switch reads.Add(1) {
		case 1:
			return []registryListener{{":1.2", "Object"}}, nil
		case 2, 4, 5, 6:
			return nil, dbus.NewError(dbusName+".Error.NoReply", nil)
		case 8:
			close(blocked)
			select {
			case <-release:
			case <-t.Context().Done():
			}
			return []registryListener{{":1.2", "Old"}}, nil
		default:
			return []registryListener{{":1.2", "Object"}, {":1.2", "Window"}}, nil
		}
	}
	if err := conn.ExportMethodTable(map[string]any{"GetRegisteredEvents": events}, registryPath, registryName); err != nil {
		t.Fatal(err)
	}
	counts := make(chan int, 8)
	go ObserveATSPIListeners(t.Context(), func(n int) { counts <- n })
	expect := func(want int, calls int32) {
		t.Helper()
		select {
		case got := <-counts:
			if got != want || reads.Load() != calls {
				t.Fatalf("listeners=%d calls=%d, want %d and %d", got, reads.Load(), want, calls)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("waiting for %d listeners after %d reads", want, reads.Load())
		}
	}
	change := func() {
		t.Helper()
		if err := conn.Emit(registryPath, registryName+".EventListenerRegistered"); err != nil {
			t.Fatal(err)
		}
	}
	expect(0, 0) // No owner at startup.
	requestPreferenceName(t, conn, registryName)
	expect(1, 1)
	change()
	expect(2, 3) // A transient timeout must not publish a spurious zero.
	change()
	expect(0, 6) // The initial request and both retries failed.
	change()
	expect(2, 7) // The subscription survived retry exhaustion.
	change()
	select {
	case <-blocked:
	case <-time.After(4 * time.Second):
		t.Fatal("missing in-flight registry read")
	}
	if _, err := conn.ReleaseName(registryName); err != nil {
		t.Fatal(err)
	}
	expect(0, 8) // Registry exit must not wait for the in-flight read.
	close(release)
	requestPreferenceName(t, conn, registryName)
	expect(2, 9)
}

func TestPreferenceBusReconnect(t *testing.T) {
	serve := func(t *testing.T, n int) {
		t.Helper()
		startTestSessionBus(t)
		t.Setenv("AT_SPI_BUS_ADDRESS", os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
		conn := testBusConn(t)
		events := func() ([]registryListener, *dbus.Error) { return make([]registryListener, n), nil }
		if err := conn.ExportMethodTable(map[string]any{"GetRegisteredEvents": events}, registryPath, registryName); err != nil {
			t.Fatal(err)
		}
		requestPreferenceName(t, conn, registryName)
		values := portalValues{appearanceGroup: {"color-scheme": dbus.MakeVariant(uint32(n))}}
		exportTestService(t, conn, portalName, portalPath, settingsInterface, &mockPortalSettingsServer{vals: values}, 0)
	}
	counts := make(chan int, 8)
	settings := make(chan PortalSettings, 8)
	wait := func(t *testing.T, n int) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		var count int
		var latest PortalSettings
		for count != n || !latest.HasColorScheme || latest.Dark != (n == 1) {
			select {
			case count = <-counts:
			case latest = <-settings:
			case <-deadline:
				t.Fatalf("bus %d: count=%d settings=%+v", n, count, latest)
			}
		}
	}
	// Subtest cleanup closes the first bus and restores both addresses.
	serve(t, 2)
	ctx := t.Context()
	if t.Run("first", func(t *testing.T) {
		serve(t, 1)
		go ObserveATSPIListeners(ctx, func(n int) { counts <- n })
		go watchPortal(ctx, []string{appearanceGroup}, func(v portalValues) { settings <- v.desktopSettings() })
		wait(t, 1)
	}) {
		wait(t, 2)
	}
}
