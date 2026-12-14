//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

type testFileChooser struct {
	portal  fakeOpenURIPortal
	filters chan dbus.Variant
}

func (f *testFileChooser) OpenFile(sender dbus.Sender, _, _ string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	f.filters <- opts["filters"]
	return f.portal.respond(sender, opts, &fakeOpenURIRequest{})
}

func (f *testFileChooser) SaveFile(sender dbus.Sender, parent, title string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	return f.OpenFile(sender, parent, title, opts)
}

// The method RPC uses a child context. Once the chooser has been called,
// callPortalRequest next checks the parent Done channel to wait for Response.
type portalWaitContext struct {
	context.Context
	called  chan struct{}
	waiting chan struct{}
}

func (c *portalWaitContext) Done() <-chan struct{} {
	select {
	case <-c.called:
		close(c.waiting)
	default:
	}
	return c.Context.Done()
}

func TestFileChooserDisconnectAfterRequest(t *testing.T) {
	for _, method := range []string{"OpenFile", "SaveFile"} {
		t.Run(method, func(t *testing.T) {
			stopBus := startTestSessionBus(t)
			conn := testBusConn(t)
			ctx := &portalWaitContext{Context: context.Background(), called: make(chan struct{}, 1), waiting: make(chan struct{})}
			hold := make(chan struct{})
			defer close(hold)
			chooser := &testFileChooser{
				portal:  fakeOpenURIPortal{conn: conn, called: ctx.called, holdReply: hold},
				filters: make(chan dbus.Variant, 1),
			}
			exportTestService(t, conn, portalName, portalPath, fileChooserInterface, chooser, 3)
			t.Setenv("PATH", t.TempDir())
			posted := make(chan func(), 2)
			svc := New("x11", func(fn func()) { posted <- fn })
			var results []error
			if method == "OpenFile" {
				svc.OpenFiles(ctx, platform.OpenOptions{}, func(_ []string, err error) { results = append(results, err) })
			} else {
				svc.SaveFile(ctx, platform.SaveOptions{}, func(_ string, err error) { results = append(results, err) })
			}
			select {
			case <-ctx.waiting:
			case <-time.After(3 * time.Second):
				t.Fatal("request did not reach the Portal response wait")
			}
			if err := stopBus(); err != nil {
				t.Fatal(err)
			}
			select {
			case fn := <-posted:
				fn()
			case <-time.After(3 * time.Second):
				t.Fatal("request did not finish after the bus disconnected")
			}
			if len(results) != 1 || !errors.Is(results[0], dbus.ErrClosed) || len(posted) != 0 {
				t.Fatalf("results = %v, pending posts = %d, want one dbus.ErrClosed", results, len(posted))
			}
		})
	}
}

func TestFileChooserSnapshotsSuffixes(t *testing.T) {
	startTestSessionBus(t)
	conn := testBusConn(t)
	chooser := &testFileChooser{portal: fakeOpenURIPortal{conn: conn}, filters: make(chan dbus.Variant, 1)}
	exportTestService(t, conn, portalName, portalPath, fileChooserInterface, chooser, 3)
	t.Setenv("PATH", t.TempDir())
	posted := make(chan func(), 1)
	svc := New("x11", func(fn func()) { posted <- fn })
	for _, method := range []string{"OpenFile", "SaveFile"} {
		t.Run(method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			suffixes := []string{"txt"}
			var result error
			if method == "OpenFile" {
				svc.OpenFiles(ctx, platform.OpenOptions{AllowedSuffixes: suffixes}, func(_ []string, err error) { result = err })
			} else {
				svc.SaveFile(ctx, platform.SaveOptions{AllowedSuffixes: suffixes}, func(_ string, err error) { result = err })
			}
			suffixes[0] = "png"
			select {
			case v := <-chooser.filters:
				var filters []dbusFilter
				if err := v.Store(&filters); err != nil || len(filters) != 1 || len(filters[0].Rules) != 1 || filters[0].Rules[0].Pattern != "*.txt" {
					t.Fatalf("filters = %+v, %v, want *.txt", filters, err)
				}
			case <-ctx.Done():
				t.Fatal("no FileChooser request")
			}
			select {
			case fn := <-posted:
				fn()
				if result != nil {
					t.Fatal(result)
				}
			case <-ctx.Done():
				t.Fatal("no FileChooser completion")
			}
		})
	}
}
