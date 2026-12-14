//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"image/color"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

type mockPortalProps struct {
	mu      sync.Mutex
	version uint32
}

func (m *mockPortalProps) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	if iface == portalNotificationInterface && prop == "version" {
		m.mu.Lock()
		v := m.version
		m.mu.Unlock()
		if v > 0 {
			return dbus.MakeVariant(v), nil
		}
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
}

type mockPortalNotif struct {
	mu          sync.Mutex
	addSenders  []string
	added       map[string]map[string]dbus.Variant
	removed     []string
	failAdd     bool
	failRemove  bool
	beforeAdd   func()
	conn        *dbus.Conn
	sendUnicast bool
}

func (m *mockPortalNotif) AddNotification(sender dbus.Sender, id string, notif map[string]dbus.Variant) *dbus.Error {
	if m.beforeAdd != nil {
		m.beforeAdd()
	}
	m.mu.Lock()
	if m.failAdd {
		m.mu.Unlock()
		return dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
	}
	if m.added == nil {
		m.added = map[string]map[string]dbus.Variant{}
	}
	m.addSenders = append(m.addSenders, string(sender))
	m.added[id] = notif
	conn := m.conn
	unicast := m.sendUnicast
	m.mu.Unlock()

	if conn != nil && unicast {
		body := []any{id, "app.notify-action", []dbus.Variant{dbus.MakeVariant("reply")}}
		msg := &dbus.Message{
			Type:  dbus.TypeSignal,
			Flags: dbus.FlagNoReplyExpected,
			Headers: map[dbus.HeaderField]dbus.Variant{
				dbus.FieldDestination: dbus.MakeVariant(string(sender)),
				dbus.FieldPath:        dbus.MakeVariant(portalPath),
				dbus.FieldInterface:   dbus.MakeVariant(portalNotificationInterface),
				dbus.FieldMember:      dbus.MakeVariant("ActionInvoked"),
				dbus.FieldSignature:   dbus.MakeVariant(dbus.SignatureOf(body...)),
			},
			Body: body,
		}
		if err := msg.IsValid(); err != nil {
			return dbus.MakeFailedError(err)
		}
		_ = conn.Send(msg, nil)
	}
	return nil
}

func (m *mockPortalNotif) RemoveNotification(id string) *dbus.Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removed = append(m.removed, id)
	if m.failRemove {
		m.failRemove = false
		return dbus.NewError("org.freedesktop.DBus.Error.Failed", nil)
	}
	delete(m.added, id)
	return nil
}

type mockFDONotif struct {
	beforeNotify func(string)
	beforeClose  func(uint32)
	mu           sync.Mutex
	nextID       uint32
	failOnce     map[uint32]bool
	closed       []uint32
	hints        []map[string]dbus.Variant
}

func (m *mockFDONotif) Notify(appName string, replacesID uint32, appIcon, summary, body string, actions []string, hints map[string]dbus.Variant, expire int32) (uint32, *dbus.Error) {
	if m.beforeNotify != nil {
		m.beforeNotify(summary)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hints = append(m.hints, hints)
	if replacesID != 0 {
		return replacesID, nil
	}
	m.nextID++
	return m.nextID, nil
}

func (m *mockFDONotif) CloseNotification(id uint32) *dbus.Error {
	if m.beforeClose != nil {
		m.beforeClose(id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = append(m.closed, id)
	if m.failOnce[id] {
		delete(m.failOnce, id)
		return dbus.NewError("org.freedesktop.DBus.Error.Failed", nil)
	}
	return nil
}

func TestNotificationSharedConnPortalAndFDO(t *testing.T) {
	startTestSessionBus(t)

	portalConn, err := openPortalSession(context.Background())
	if err != nil {
		t.Fatalf("open portal mock bus: %v", err)
	}
	defer portalConn.Close()
	if reply, err := portalConn.RequestName(portalName, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName portal = (%v, %v)", reply, err)
	}

	props := &mockPortalProps{version: 2}
	portal := &mockPortalNotif{conn: portalConn, sendUnicast: true}
	if err := portalConn.Export(props, portalPath, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	if err := portalConn.Export(portal, portalPath, portalNotificationInterface); err != nil {
		t.Fatal(err)
	}

	fdoConn, err := openPortalSession(context.Background())
	if err != nil {
		t.Fatalf("open fdo mock bus: %v", err)
	}
	defer fdoConn.Close()
	if reply, err := fdoConn.RequestName(fdoNotifyName, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName fdo = (%v, %v)", reply, err)
	}
	fdo := &mockFDONotif{}
	if err := fdoConn.Export(fdo, fdoNotifyPath, fdoNotifyInterface); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []platform.ActivationPayload
	s := New("x11", func(fn func()) { fn() })
	defer s.Close()
	s.SetIdentity(platform.AppIdentity{ID: "dev.ambi.test", Name: "Ambi Test"})
	s.SetActivationHandler(func(p platform.ActivationPayload) {
		mu.Lock()
		events = append(events, p)
		mu.Unlock()
	})

	pngBytes := makeTestPNG(t, 2, 2, color.NRGBA{R: 255, G: 0, B: 0, A: 255})

	// 1. Portal send + unicast ActionInvoked over the same persistent connection.
	sendDone := make(chan error, 1)
	s.SendNotification(context.Background(), platform.NotificationSpec{
		ID:      "p1",
		Title:   "Hello",
		Body:    "World",
		IconPNG: pngBytes,
		Silent:  true,
		Actions: []platform.NotificationAction{{ID: "reply", Label: "Reply"}},
	}, func(err error) { sendDone <- err })
	if err := <-sendDone; err != nil {
		t.Fatalf("Portal SendNotification err: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(events)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(events) != 1 || events[0].NotificationID != "p1" || events[0].ActionID != "reply" {
		t.Fatalf("events after portal unicast = %+v", events)
	}
	mu.Unlock()

	// Send second portal notification to test DismissAll later (without firing
	// a synthetic ActionInvoked that would dismiss p2 immediately).
	portal.mu.Lock()
	portal.sendUnicast = false
	portal.mu.Unlock()
	s.SendNotification(context.Background(), platform.NotificationSpec{ID: "p2", Title: "Stay"}, func(err error) { sendDone <- err })
	if err := <-sendDone; err != nil {
		t.Fatalf("Portal SendNotification p2 err: %v", err)
	}

	// Verify both sends came from the same unique connection name.
	portal.mu.Lock()
	if len(portal.addSenders) != 2 || portal.addSenders[0] == "" || portal.addSenders[0] != portal.addSenders[1] {
		t.Fatalf("expected shared persistent sender, got %v", portal.addSenders)
	}
	// Make AddNotification fall back to FDO for f1/f2 while keeping RemoveNotification reachable.
	portal.failAdd = true
	portal.mu.Unlock()

	// 2. FDO fallback + NotificationClosed reason filtering (1/3 ignored, 2 emitted).
	s.SendNotification(context.Background(), platform.NotificationSpec{
		ID:      "f1",
		Title:   "FDO One",
		IconPNG: pngBytes,
		Silent:  true,
	}, func(err error) { sendDone <- err })
	if err := <-sendDone; err != nil {
		t.Fatalf("FDO SendNotification f1 err: %v", err)
	}
	s.SendNotification(context.Background(), platform.NotificationSpec{
		ID:    "f2",
		Title: "FDO Two",
	}, func(err error) { sendDone <- err })
	if err := <-sendDone; err != nil {
		t.Fatalf("FDO SendNotification f2 err: %v", err)
	}

	// Expired (1) and programmatic close (3) for f1/temp must NOT emit Dismissed,
	// whereas user dismiss (2) for f2 MUST emit Dismissed.
	if err := fdoConn.Emit(fdoNotifyPath, fdoNotifyInterface+".NotificationClosed", uint32(1), uint32(1)); err != nil {
		t.Fatalf("emit NotificationClosed(1, 1): %v", err)
	}
	if err := fdoConn.Emit(fdoNotifyPath, fdoNotifyInterface+".NotificationClosed", uint32(2), uint32(2)); err != nil {
		t.Fatalf("emit NotificationClosed(2, 2): %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(events)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	if len(events) != 2 || events[1].NotificationID != "f2" || !events[1].Dismissed {
		t.Fatalf("events after NotificationClosed = %+v", events)
	}
	mu.Unlock()

	// 3. Re-add f1 and verify DismissAllNotifications closes both Portal p2 and FDO f1.
	s.SendNotification(context.Background(), platform.NotificationSpec{ID: "f1", Title: "FDO Active"}, func(err error) { sendDone <- err })
	if err := <-sendDone; err != nil {
		t.Fatalf("FDO re-send f1 err: %v", err)
	}
	if err := s.DismissAllNotifications(); err != nil {
		t.Fatalf("DismissAllNotifications err: %v", err)
	}
	portal.mu.Lock()
	if !slices.Contains(portal.removed, "p2") {
		t.Fatalf("expected portal RemoveNotification(p2), got %v", portal.removed)
	}
	portal.mu.Unlock()
	fdo.mu.Lock()
	if !reflect.DeepEqual(fdo.closed, []uint32{3}) {
		t.Fatalf("expected fdo CloseNotification([3]), got %v", fdo.closed)
	}
	fdo.mu.Unlock()

	// 4. Close stops watcher cleanly and clears connection.
	s.Close()
	s.notify.connMu.Lock()
	if s.notify.conn != nil || s.notify.watchDone != nil {
		s.notify.connMu.Unlock()
		t.Fatal("expected notification D-Bus connection cleared after Close")
	}
	s.notify.connMu.Unlock()
}

func notificationService(t *testing.T, fdo any, portal *mockPortalNotif) *Services {
	t.Helper()
	startTestSessionBus(t)
	if fdo != nil {
		exportTestService(t, testBusConn(t), fdoNotifyName, fdoNotifyPath, fdoNotifyInterface, fdo, 0)
	}
	if portal != nil {
		exportTestService(t, testBusConn(t), portalName, portalPath, portalNotificationInterface, portal, 2)
	}
	s := New("x11", func(fn func()) { fn() })
	t.Cleanup(s.Close)
	return s
}

func sendTestNotification(t *testing.T, s *Services, id, title string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	s.SendNotification(t.Context(), platform.NotificationSpec{ID: id, Title: title}, func(err error) { done <- err })
	return done
}

func waitNotification[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for notification operation")
		var zero T
		return zero
	}
}

func TestNotificationDismissRetry(t *testing.T) {
	fdo := &mockFDONotif{failOnce: map[uint32]bool{1: true, 2: true}}
	s := notificationService(t, fdo, nil)
	for _, id := range []string{"a", "b"} {
		if err := waitNotification(t, sendTestNotification(t, s, id, id)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id string, number uint32, want bool) {
		t.Helper()
		s.notify.mu.Lock()
		defer s.notify.mu.Unlock()
		d := s.notify.delivered[id]
		if (d != nil) != want || d != nil && d.fdoID != number || (s.notify.idByFDO[number] == id) != want {
			t.Fatalf("mapping %q: delivery=%v, reverse=%q, want ID %d present=%v", id, d, s.notify.idByFDO[number], number, want)
		}
	}
	if err := s.DismissNotification("a"); err == nil {
		t.Fatal("lost CloseNotification error")
	}
	check("a", 1, true)
	if err := s.DismissAllNotifications(); err == nil {
		t.Fatal("lost partial close failure")
	}
	check("a", 1, false)
	check("b", 2, true)
	if err := s.DismissAllNotifications(); err != nil {
		t.Fatal(err)
	}
	check("b", 2, false)
	fdo.mu.Lock()
	defer fdo.mu.Unlock()
	if len(fdo.closed) != 4 || fdo.closed[0] != 1 || fdo.closed[3] != 2 ||
		!slices.Equal(slices.Sorted(slices.Values(fdo.closed[1:3])), []uint32{1, 2}) {
		t.Fatalf("close attempts = %v", fdo.closed)
	}
}

func TestNotificationPortalDismissRetry(t *testing.T) {
	portal := &mockPortalNotif{failRemove: true}
	s := notificationService(t, nil, portal)
	if err := waitNotification(t, sendTestNotification(t, s, "p", "Portal")); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissAllNotifications(); err == nil {
		t.Fatal("lost RemoveNotification error")
	}
	if err := s.DismissAllNotifications(); err != nil {
		t.Fatal(err)
	}
	portal.mu.Lock()
	defer portal.mu.Unlock()
	if !slices.Equal(portal.removed, []string{"p", "p"}) || len(portal.added) != 0 {
		t.Fatalf("portal removals = %v, active = %v", portal.removed, portal.added)
	}
}

func TestNotificationInFlightSend(t *testing.T) {
	for _, op := range []string{"single", "all", "replace", "reuse", "portal"} {
		t.Run(op, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()
			block := func() {
				close(started)
				<-release
			}
			var s *Services
			var portal *mockPortalNotif
			var fdo *mockFDONotif
			if op == "portal" {
				portal = &mockPortalNotif{beforeAdd: block}
				s = notificationService(t, nil, portal)
			} else {
				fdo = &mockFDONotif{beforeNotify: func(title string) {
					if title == "old" {
						block()
					}
				}}
				s = notificationService(t, fdo, nil)
			}
			if op == "reuse" {
				// The blocked Notify will reuse this delivery's numeric ID.
				if err := waitNotification(t, sendTestNotification(t, s, "id", "initial")); err != nil {
					t.Fatal(err)
				}
			}
			old := sendTestNotification(t, s, "id", "old")
			waitNotification(t, started)
			var next <-chan error
			var err error
			switch op {
			case "single":
				err = s.DismissNotification("id")
			case "all", "portal":
				err = s.DismissAllNotifications()
			case "replace", "reuse":
				next = sendTestNotification(t, s, "id", "new")
			}
			if err != nil {
				t.Fatal(err)
			}
			resume()
			if err := waitNotification(t, old); !errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("stale send returned %v", err)
			}
			if next != nil {
				if err := waitNotification(t, next); err != nil {
					t.Fatal(err)
				}
			}
			s.notify.mu.Lock()
			defer s.notify.mu.Unlock()
			if len(s.notify.pending) != 0 || s.notify.idByFDO[1] != "" {
				t.Fatalf("stale state: pending=%v reverse=%v", s.notify.pending, s.notify.idByFDO)
			}
			if next == nil {
				if len(s.notify.delivered) != 0 {
					t.Fatalf("published stale send: %v", s.notify.delivered)
				}
			} else if d := s.notify.delivered["id"]; d == nil || d.fdoID != 2 || s.notify.idByFDO[2] != "id" {
				t.Fatalf("replacement lost: %v reverse=%v", d, s.notify.idByFDO)
			}
			if portal != nil {
				portal.mu.Lock()
				defer portal.mu.Unlock()
				if !slices.Equal(portal.removed, []string{"id"}) || len(portal.added) != 0 {
					t.Fatalf("portal removals=%v active=%v", portal.removed, portal.added)
				}
			} else {
				fdo.mu.Lock()
				defer fdo.mu.Unlock()
				if !slices.Equal(fdo.closed, []uint32{1}) {
					t.Fatalf("compensating closes = %v, want [1]", fdo.closed)
				}
			}
		})
	}
}

func TestNotificationReplaceDuringClose(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	fdo := &mockFDONotif{beforeClose: func(id uint32) {
		if id == 1 {
			close(started)
			<-release
		}
	}}
	s := notificationService(t, fdo, nil)
	if err := waitNotification(t, sendTestNotification(t, s, "id", "first")); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- s.DismissAllNotifications() }()
	waitNotification(t, started)
	next := sendTestNotification(t, s, "id", "second")
	// Another ID must still make progress while CloseNotification is blocked.
	if err := waitNotification(t, sendTestNotification(t, s, "other", "third")); err != nil {
		t.Fatal(err)
	}
	resume()
	if err := waitNotification(t, closed); err != nil {
		t.Fatal(err)
	}
	if err := waitNotification(t, next); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissAllNotifications(); err != nil {
		t.Fatal(err)
	}
	fdo.mu.Lock()
	defer fdo.mu.Unlock()
	if len(fdo.closed) != 3 || fdo.closed[0] != 1 ||
		!slices.Equal(slices.Sorted(slices.Values(fdo.closed[1:])), []uint32{2, 3}) {
		t.Fatalf("close attempts = %v, want old then replacement and other", fdo.closed)
	}
}

type malformedNotificationReply struct{}

func (malformedNotificationReply) Notify(string, uint32, string, string, string, []string, map[string]dbus.Variant, int32) (string, *dbus.Error) {
	return "bad ID", nil
}

func TestNotificationFDOStoreError(t *testing.T) {
	s := notificationService(t, malformedNotificationReply{}, nil)
	err := waitNotification(t, sendTestNotification(t, s, "id", "Broken reply"))
	if err == nil || !strings.Contains(err.Error(), "dbus.Store") {
		t.Fatalf("Notify = %v, want Store error", err)
	}
	s.notify.mu.Lock()
	defer s.notify.mu.Unlock()
	if len(s.notify.delivered) != 0 || len(s.notify.pending) != 0 {
		t.Fatalf("malformed reply left state: %v, %v", s.notify.delivered, s.notify.pending)
	}
}
