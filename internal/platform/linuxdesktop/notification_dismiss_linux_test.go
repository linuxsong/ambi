//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestNotificationDismissAllConnectionFailure(t *testing.T) {
	s := New("x11", nil)
	defer s.Close()
	fail := errors.New("no session bus")
	s.notify.openConn = func(context.Context) (*dbus.Conn, error) { return nil, fail }
	if err := s.DismissAllNotifications(); err != nil {
		t.Fatalf("empty batch: %v", err)
	}
	s.recordPortalNotification("pending")
	if err := s.DismissAllNotifications(); !errors.Is(err, fail) || !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("open failure: %v", err)
	}
	s.Close()
	if err := s.DismissAllNotifications(); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("closed service: %v", err)
	}
}

type unavailableNotificationBus struct{ net.Conn }

func (unavailableNotificationBus) Write([]byte) (int, error) {
	return 0, dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"}
}

func TestNotificationDismissUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		defer peer.Close()
		conn, err := dbus.NewConn(unavailableNotificationBus{client})
		if err != nil {
			t.Fatal(err)
		}
		s := New("x11", nil)
		defer s.Close()
		s.notify.conn = conn
		s.recordPortalNotification("portal")
		s.recordFDONotification("fdo", 42)
		if err := s.DismissNotification(""); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"portal", "fdo", "untracked"} {
			var busError dbus.Error
			err := s.DismissNotification(id)
			if !errors.As(err, &busError) || !strings.Contains(err.Error(), id) {
				t.Fatalf("dismiss %s: %v", id, err)
			}
		}
		err = s.DismissAllNotifications()
		if !errors.Is(err, platform.ErrUnavailable) ||
			!strings.Contains(err.Error(), `"portal"`) || !strings.Contains(err.Error(), `"fdo"`) {
			t.Fatalf("missing backend failures: %v", err)
		}
	})
}

func TestNotificationDismissAllDeadline(t *testing.T) {
	for _, phase := range []string{"open", "write"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := New("x11", nil)
				defer s.Close()
				s.recordPortalNotification("portal")
				if phase == "open" {
					s.recordFDONotification("fdo", 17)
					s.notify.openConn = func(ctx context.Context) (*dbus.Conn, error) {
						<-ctx.Done()
						return nil, ctx.Err()
					}
				} else {
					// The peer never reads. The transport write can outlive its context.
					client, peer := net.Pipe()
					defer peer.Close()
					conn, err := dbus.NewConn(client)
					if err != nil {
						t.Fatal(err)
					}
					s.notify.conn = conn
				}
				start := time.Now()
				err := s.DismissAllNotifications()
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != notificationDismissTimeout {
					t.Fatalf("elapsed = %v, err = %v", time.Since(start), err)
				}
				if s.notify.delivered["portal"] == nil || (phase == "open" && s.notify.idByFDO[17] != "fdo") {
					t.Error("timeout lost deliveries")
				}
			})
		})
	}
}

func TestNotificationDismissPartialFailure(t *testing.T) {
	s := New("x11", nil)
	s.recordPortalNotification("a")
	s.recordFDONotification("b", 2)
	s.recordPortalNotification("c")
	s.recordFDONotification("d", 4)
	s.recordFDONotification("replace", 5)
	batch := []*notificationDelivery{
		s.notify.delivered["a"], s.notify.delivered["b"], s.notify.delivered["c"],
		s.notify.delivered["d"], s.notify.delivered["replace"],
	}
	denied := errors.New("denied")
	err := s.dismissBatch(t.Context(), batch, func(d *notificationDelivery) error {
		switch d.id {
		case "a":
			return platform.ErrUnavailable
		case "b":
			return denied
		case "replace":
			s.recordFDONotification(d.id, d.fdoID)
		}
		return nil
	})
	if !errors.Is(err, platform.ErrUnavailable) || !errors.Is(err, denied) ||
		!strings.Contains(err.Error(), `"a"`) || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("missing identified failures: %v", err)
	}
	if s.notify.delivered["a"] == nil || s.notify.delivered["b"] == nil || s.notify.idByFDO[2] != "b" {
		t.Error("failed deliveries lost before retry")
	}
	if s.notify.delivered["c"] != nil || s.notify.delivered["d"] != nil || s.notify.idByFDO[4] != "" {
		t.Error("successful removals still tracked")
	}
	if s.notify.delivered["replace"] == nil || s.notify.idByFDO[5] != "replace" {
		t.Error("late reply removed the replacement")
	}
}

func TestNotificationDismissFailureBeforeTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New("x11", nil)
		s.recordPortalNotification("slow")
		s.recordPortalNotification("failed")
		batch := []*notificationDelivery{s.notify.delivered["slow"], s.notify.delivered["failed"]}
		ctx, cancel := context.WithTimeout(context.Background(), notificationDismissTimeout)
		defer cancel()
		release := make(chan struct{})
		defer close(release)
		fail := errors.New("refused")
		err := s.dismissBatch(ctx, batch, func(d *notificationDelivery) error {
			if d.id == "slow" {
				<-release
				return ctx.Err()
			}
			return fail
		})
		if !errors.Is(err, fail) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected both failure and timeout: %v", err)
		}
	})
}

func TestNotificationDismissConcurrency(t *testing.T) {
	for _, count := range []int{notificationDismissWorkers, notificationDismissWorkers + 1} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := New("x11", nil)
				batch := make([]*notificationDelivery, count)
				for i := range batch {
					batch[i] = &notificationDelivery{id: fmt.Sprint(i)}
				}
				var started atomic.Int32
				release := make(chan struct{})
				ctx, cancel := context.WithTimeout(context.Background(), notificationDismissTimeout)
				defer cancel()
				result := make(chan error, 1)
				go func() {
					result <- s.dismissBatch(ctx, batch, func(*notificationDelivery) error {
						started.Add(1)
						<-release
						return nil
					})
				}()
				synctest.Wait()
				if n := started.Load(); n != notificationDismissWorkers {
					t.Errorf("simultaneous removals = %d", n)
				}
				close(release)
				if err := <-result; err != nil || int(started.Load()) != count {
					t.Fatalf("completed batch: calls = %d, err = %v", started.Load(), err)
				}
			})
		})
	}
}
