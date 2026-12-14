//go:build linux && !android && (amd64 || arm64) && !cgo

package accesskit

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestUnixTextATSPI(t *testing.T) {
	switch os.Getenv(unixTestEnv) {
	case "text-child":
		runUnixTextWindow(t)
		return
	case "1":
	default:
		t.Skipf("set %s=1 on a private session bus", unixTestEnv)
	}
	f := startRegistryFixture(t, "TestUnixTextATSPI", "text-child", 0, os.Stderr)
	f.register()
	ref := f.windows(1)[0]
	window := f.client.Object(ref.Name, ref.Path)
	var children []atspiReference
	if err := window.CallWithContext(f.ctx, "org.a11y.atspi.Accessible.GetChildren", 0).Store(&children); err != nil || len(children) != 4 {
		t.Fatalf("expected four external fields: %v (%v)", children, err)
	}
	field := func(i int) dbus.BusObject { return f.client.Object(children[i].Name, children[i].Path) }
	edit, read, secret := field(0), field(1), field(2)
	wait := func(label string, ready func() bool) {
		t.Helper()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for !ready() {
			select {
			case <-tick.C:
			case <-timer.C:
				t.Fatalf("waiting for external %s", label)
			}
		}
	}
	textIs := func(object dbus.BusObject, want string) bool {
		var value string
		err := object.CallWithContext(f.ctx, "org.a11y.atspi.Text.GetText", 0, int32(0), int32(-1)).Store(&value)
		return err == nil && value == want
	}
	getSelections := func() (int32, error) {
		var count int32
		err := edit.CallWithContext(f.ctx, "org.a11y.atspi.Text.GetNSelections", 0).Store(&count)
		return count, err
	}
	var accepted bool
	wait("unfocused text", func() bool {
		return textIs(edit, "你🌱z") && textIs(read, "read only") && textIs(secret, "••") && textIs(field(3), "Choice")
	})
	if err := read.CallWithContext(f.ctx, "org.a11y.atspi.EditableText.SetTextContents", 0, "blocked").Store(&accepted); err != nil || accepted {
		t.Fatalf("read-only write accepted=%t, err=%v", accepted, err)
	}
	_ = edit.CallWithContext(f.ctx, "org.a11y.atspi.EditableText.SetTextContents", 0, "blocked").Err
	_ = edit.CallWithContext(f.ctx, "org.a11y.atspi.Text.SetSelection", 0, int32(0), int32(0), int32(2)).Err
	f.request('f', "focused")
	wait("caret after focus", func() bool {
		var value dbus.Variant
		err := edit.CallWithContext(f.ctx, "org.freedesktop.DBus.Properties.Get", 0, "org.a11y.atspi.Text", "CaretOffset").Store(&value)
		return err == nil && value.Value() == int32(1)
	})
	if count, err := getSelections(); err != nil || count != 0 || !textIs(edit, "你🌱z") {
		t.Fatalf("unfocused write or selection reached the field: count=%d, err=%v", count, err)
	}
	if err := edit.CallWithContext(f.ctx, "org.a11y.atspi.Text.SetSelection", 0, int32(0), int32(1), int32(2)).Store(&accepted); err != nil || !accepted {
		t.Fatalf("focused selection accepted=%t, err=%v", accepted, err)
	}
	wait("selection in Unicode scalar offsets", func() bool {
		var start, end int32
		err := edit.CallWithContext(f.ctx, "org.a11y.atspi.Text.GetSelection", 0, int32(0)).Store(&start, &end)
		return err == nil && start == 1 && end == 2
	})
	if err := edit.CallWithContext(f.ctx, "org.a11y.atspi.EditableText.SetTextContents", 0, "東京").Store(&accepted); err != nil || !accepted {
		t.Fatalf("focused whole-value write accepted=%t, err=%v", accepted, err)
	}
	wait("focused write", func() bool { return textIs(edit, "東京") })
	f.request('b', "blurred")
	wait("text without selection after blur", func() bool {
		count, err := getSelections()
		return err == nil && count == 0 && textIs(edit, "東京")
	})
	passwordEvents := make(chan *dbus.Signal, 16)
	f.client.Signal(passwordEvents)
	defer f.client.RemoveSignal(passwordEvents)
	if err := f.client.AddMatchSignal(dbus.WithMatchInterface("org.a11y.atspi.Event.Object"),
		dbus.WithMatchMember("TextChanged"), dbus.WithMatchObjectPath(children[2].Path)); err != nil {
		t.Fatal(err)
	}
	if err := f.registry.CallWithContext(f.ctx, registryName+".RegisterEvent", 0,
		"object:text-changed", []string{}, "").Err; err != nil {
		t.Fatal(err)
	}
	f.request('p', "masked")
	wait("updated masked text after an unchanged AX tree", func() bool { return textIs(secret, "•••") })
	select {
	case event := <-passwordEvents:
		if len(event.Body) < 4 {
			t.Fatal("password text change had no payload")
		}
		payload, ok := event.Body[3].(dbus.Variant)
		if !ok || payload.Value() != "•" {
			t.Fatal("password text change payload was not exactly one mask character")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("password text change did not reach the external listener")
	}
	f.finish()
}

type unixTextWindow struct {
	platform.Handler
	textFieldFixture
	publish func()
}

func (w *unixTextWindow) AXTextTarget(id string) bool { return id == "edit" && w.focus == id }

func (w *unixTextWindow) TextState() (platform.TextState, bool) {
	return platform.TextState{Text: w.value, MarkStart: -1, MarkEnd: -1}, w.focus == "edit"
}

func (w *unixTextWindow) SelectText(start, end int) {
	w.anchor, w.caret = start, end
	w.publish()
}

func (w *unixTextWindow) AXSetValue(_, value string) {
	w.value, w.anchor, w.caret = value, 0, 0
	w.publish()
}

func runUnixTextWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if os.Getenv(libraryEnv) == "" {
		t.Fatalf("set %s to the pinned Linux library", libraryEnv)
	}
	library, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	w := &unixTextWindow{textFieldFixture: textFieldFixture{value: "你🌱z", secretLength: 2}}
	posted := make(chan func(), 32)
	var adapter *UnixAdapter
	w.publish = func() {
		adapter.SetRoot(w.root())
		adapter.Update()
	}
	adapter = library.NewUnixAdapter(w, 1, func(fn func()) { posted <- fn }, w.publish, linuxdesktop.ObserveATSPIListeners)
	defer adapter.Close()
	adapter.SetFocused(true)
	requests := make(chan byte)
	go func() {
		defer close(requests)
		var input [1]byte
		for {
			if _, err := io.ReadFull(os.Stdin, input[:]); err != nil {
				return
			}
			requests <- input[0]
		}
	}()
	fmt.Println("registry fixture ready")
	for {
		select {
		case job := <-posted:
			job()
		case command, ok := <-requests:
			if !ok {
				return
			}
			switch command {
			case 'f':
				w.focus, w.anchor, w.caret = "edit", len("你"), len("你")
				w.publish()
				fmt.Println("focused")
			case 'b':
				w.focus = ""
				w.publish()
				fmt.Println("blurred")
			case 'p':
				w.secretLength++
				adapter.Update()
				fmt.Println("masked")
			default:
				t.Fatalf("unknown command %q", command)
			}
		}
	}
}
