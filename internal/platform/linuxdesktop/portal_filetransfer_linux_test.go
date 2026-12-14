//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
	"github.com/linuxsong/ambi/internal/platform"
)

type fakeFileTransferPortal struct {
	mu      sync.Mutex
	files   map[string][]string
	lastKey string
}

func (f *fakeFileTransferPortal) RetrieveFiles(key string, _ map[string]dbus.Variant) ([]string, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastKey = key
	paths, ok := f.files[key]
	if !ok {
		return nil, dbus.NewError("org.freedesktop.portal.Error.InvalidArgument", []any{"unknown transfer key"})
	}
	return paths, nil
}

func (f *fakeFileTransferPortal) snapshotLastKey() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastKey
}

func TestPortalFileTransferDBus(t *testing.T) {
	// Unavailable session bus -> handled=false so callers can fall back to text/uri-list.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent-ambi-ft-bus")
	if files, handled, err := RetrievePortalTransferFiles(context.Background(), "key-1"); handled || err != nil || len(files) != 0 {
		t.Fatalf("unavailable bus = (%v, %v, %v), want (nil, false, nil)", files, handled, err)
	}

	// Pre-canceled context -> ErrCanceled.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, handled, err := RetrievePortalTransferFiles(cctx, "key-1"); !handled || !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled ctx = (handled=%v, err=%v), want (true, ErrCanceled)", handled, err)
	}

	// Fake org.freedesktop.portal.FileTransfer DBus service.
	startTestSessionBus(t)
	conn, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.Auth(nil); err != nil {
		t.Fatal(err)
	}
	if err := conn.Hello(); err != nil {
		t.Fatal(err)
	}

	ft := &fakeFileTransferPortal{
		files: map[string][]string{
			"ft-key-9": {"/run/user/1000/doc/9/a.txt", "/run/user/1000/doc/9/中文.pdf"},
		},
	}
	if err := conn.Export(ft, documentsPortalPath, fileTransferInterface); err != nil {
		t.Fatal(err)
	}
	props, err := prop.Export(conn, documentsPortalPath, prop.Map{
		fileTransferInterface: {
			"version": {Value: uint32(1), Writable: false, Emit: prop.EmitTrue},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = props
	reply, err := conn.RequestName(documentsPortalName, dbus.NameFlagAllowReplacement|dbus.NameFlagReplaceExisting|dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName(%s) = (%v, %v)", documentsPortalName, reply, err)
	}

	svc := New("wayland", nil)
	got, handled, err := svc.RetrievePortalTransferFiles(context.Background(), "ft-key-9\x00")
	if !handled || err != nil {
		t.Fatalf("RetrievePortalTransferFiles valid = (handled=%v, err=%v)", handled, err)
	}
	want := []string{"/run/user/1000/doc/9/a.txt", "/run/user/1000/doc/9/中文.pdf"}
	gotKey := ft.snapshotLastKey()
	if !reflect.DeepEqual(got, want) || gotKey != "ft-key-9" {
		t.Fatalf("RetrievePortalTransferFiles paths=%q key=%q, want %q", got, gotKey, want)
	}

	if _, handled, err := svc.RetrievePortalTransferFiles(context.Background(), "missing-key"); !handled || err == nil {
		t.Fatalf("unknown key = (handled=%v, err=%v), want error", handled, err)
	}
}
