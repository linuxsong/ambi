//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestNotificationConcurrentOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New("x11", nil)
		defer s.Close()
		fail := errors.New("handshake failed")
		var calls atomic.Int32
		release := make(chan struct{})
		s.notify.openConn = func(context.Context) (*dbus.Conn, error) {
			calls.Add(1)
			<-release
			return nil, fail
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		first := make(chan error, 1)
		go func() { _, err := s.ensureNotificationConn(ctx); first <- err }()
		synctest.Wait()
		if !s.notify.connMu.TryLock() {
			close(release)
			t.Fatal("opening the bus held connMu")
		}
		s.notify.connMu.Unlock()
		others := make(chan error, 8)
		for range cap(others) {
			go func() { _, err := s.ensureNotificationConn(nil); others <- err }()
		}
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(first) != 1 || len(others) != 0 {
			t.Error("cancel should unblock only the first waiter before the dial returns")
		}
		close(release)
		if err := <-first; !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("canceled waiter: %v", err)
		}
		for range cap(others) {
			if err := <-others; !errors.Is(err, fail) {
				t.Fatalf("shared result: %v", err)
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("concurrent opens = %d, want 1", calls.Load())
		}
		if _, err := s.ensureNotificationConn(nil); !errors.Is(err, fail) || calls.Load() != 2 {
			t.Fatalf("retry: err = %v, calls = %d", err, calls.Load())
		}
	})
}

func TestNotificationHandshakeTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New("x11", nil)
		defer s.Close()
		s.notify.openConn = func(ctx context.Context) (*dbus.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if _, err := s.ensureNotificationConn(nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("handshake timeout: %v", err)
		}
	})
}

func TestNotificationCloseDuringHandshake(t *testing.T) {
	for _, phase := range []string{"dial", "subscribe"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := New("x11", nil)
				client, peer := net.Pipe()
				defer peer.Close()
				conn, err := dbus.NewConn(client)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				release := make(chan struct{})
				s.notify.openConn = func(context.Context) (*dbus.Conn, error) {
					if phase == "dial" {
						<-release // Simulate a dialer that ignores cancellation.
					}
					return conn, nil
				}
				result := make(chan error, 1)
				go func() { _, err := s.ensureNotificationConn(nil); result <- err }()
				if phase == "subscribe" {
					// Read the first match request but never acknowledge it.
					if _, err := dbus.DecodeMessage(peer); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait()
				if !s.notify.connMu.TryLock() {
					close(release)
					t.Fatal("handshake held connMu")
				}
				if s.notify.conn != nil || s.notify.watchDone != nil {
					t.Error("published connection before completing subscriptions")
				}
				s.notify.connMu.Unlock()
				s.Close()
				if err := <-result; !errors.Is(err, platform.ErrCanceled) {
					t.Fatalf("Close: %v", err)
				}
				close(release)
				synctest.Wait()
				if conn.Connected() || s.notify.opening != nil || s.notify.conn != nil || s.notify.watchDone != nil {
					t.Fatal("connection survived Close")
				}
			})
		})
	}
}
