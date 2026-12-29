//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

type testFileChooser struct {
	portal  fakeOpenURIPortal
	filters chan dbus.Variant
	parents chan string
}

func (f *testFileChooser) OpenFile(sender dbus.Sender, parent, _ string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	if f.parents != nil {
		f.parents <- parent
	}
	f.filters <- opts["filters"]
	return f.portal.respond(sender, opts, &fakeOpenURIRequest{})
}

func (f *testFileChooser) SaveFile(sender dbus.Sender, parent, title string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	return f.OpenFile(sender, parent, title, opts)
}

func TestFileChooserDisconnectAfterRequest(t *testing.T) {
	for _, method := range []string{"OpenFile", "SaveFile"} {
		t.Run(method, func(t *testing.T) {
			stopBus := startTestSessionBus(t)
			conn := testBusConn(t)
			waiting := make(chan struct{})
			var waitOnce sync.Once
			hook := func() { waitOnce.Do(func() { close(waiting) }) }
			prev := testPortalBeforeWait.Swap(&hook)
			t.Cleanup(func() { testPortalBeforeWait.Store(prev) })
			hold := make(chan struct{})
			defer close(hold)
			chooser := &testFileChooser{
				portal:  fakeOpenURIPortal{conn: conn, holdReply: hold},
				filters: make(chan dbus.Variant, 1),
			}
			exportTestService(t, conn, portalName, portalPath, fileChooserInterface, chooser, 3)
			t.Setenv("PATH", t.TempDir())
			posted := make(chan func(), 2)
			svc := New("x11", func(fn func()) { posted <- fn })
			var results []error
			if method == "OpenFile" {
				svc.OpenFiles(context.Background(), platform.OpenOptions{}, func(_ []string, err error) { results = append(results, err) })
			} else {
				svc.SaveFile(context.Background(), platform.SaveOptions{}, func(_ string, err error) { results = append(results, err) })
			}
			select {
			case <-waiting:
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

type stubParentWindow struct{ platform.Window }

func TestFileChooserParentWindowAndRelease(t *testing.T) {
	t.Run("portal-receives-resolved-parent-and-releases-once", func(t *testing.T) {
		for _, method := range []string{"OpenFile", "SaveFile"} {
			t.Run(method, func(t *testing.T) {
				startTestSessionBus(t)
				conn := testBusConn(t)
				chooser := &testFileChooser{
					portal:  fakeOpenURIPortal{conn: conn},
					filters: make(chan dbus.Variant, 1),
					parents: make(chan string, 1),
				}
				exportTestService(t, conn, portalName, portalPath, fileChooserInterface, chooser, 3)
				t.Setenv("PATH", t.TempDir())
				posted := make(chan func(), 4)
				svc := New("wayland", func(fn func()) { posted <- fn })
				var releases atomic.Int32
				svc.ResolveParentWindow = func(_ context.Context, parent platform.Window, done func(ParentWindowResult, error)) {
					if parent == nil {
						t.Fatal("ResolveParentWindow called with nil parent")
					}
					done(ParentWindowResult{
						PortalID: FormatWaylandParentWindow("export-handle-42"),
						Release:  func() { releases.Add(1) },
					}, nil)
				}

				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				doneCh := make(chan error, 1)
				pw := stubParentWindow{}
				if method == "OpenFile" {
					svc.OpenFiles(ctx, platform.OpenOptions{Parent: pw}, func(_ []string, err error) { doneCh <- err })
				} else {
					svc.SaveFile(ctx, platform.SaveOptions{Parent: pw}, func(_ string, err error) { doneCh <- err })
				}

				select {
				case gotParent := <-chooser.parents:
					if gotParent != "wayland:export-handle-42" {
						t.Fatalf("portal parent_window = %q, want wayland:export-handle-42", gotParent)
					}
				case <-ctx.Done():
					t.Fatal("timed out waiting for portal request")
				}
				if got := releases.Load(); got != 0 {
					t.Fatalf("parent handle released before portal finished: %d", got)
				}
				for {
					select {
					case fn := <-posted:
						fn()
					case err := <-doneCh:
						if err != nil {
							t.Fatal(err)
						}
						if got := releases.Load(); got != 1 {
							t.Fatalf("Release count = %d, want 1", got)
						}
						goto next
					case <-ctx.Done():
						t.Fatal("timed out waiting for chooser completion")
					}
				}
			next:
			})
		}
	})

	t.Run("nil-parent-never-queries-resolver", func(t *testing.T) {
		startTestSessionBus(t)
		conn := testBusConn(t)
		chooser := &testFileChooser{
			portal:  fakeOpenURIPortal{conn: conn},
			filters: make(chan dbus.Variant, 1),
			parents: make(chan string, 1),
		}
		exportTestService(t, conn, portalName, portalPath, fileChooserInterface, chooser, 3)
		t.Setenv("PATH", t.TempDir())
		posted := make(chan func(), 4)
		svc := New("x11", func(fn func()) { posted <- fn })
		svc.ResolveParentWindow = func(context.Context, platform.Window, func(ParentWindowResult, error)) {
			t.Fatal("ResolveParentWindow must not be called when Parent is nil")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		doneCh := make(chan error, 1)
		svc.OpenFiles(ctx, platform.OpenOptions{}, func(_ []string, err error) { doneCh <- err })
		select {
		case gotParent := <-chooser.parents:
			if gotParent != "" {
				t.Fatalf("portal parent_window = %q, want empty", gotParent)
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for portal request")
		}
		for {
			select {
			case fn := <-posted:
				fn()
			case err := <-doneCh:
				if err != nil {
					t.Fatal(err)
				}
				return
			case <-ctx.Done():
				t.Fatal("timed out waiting for completion")
			}
		}
	})

	t.Run("invalid-parent-error-stops-chooser", func(t *testing.T) {
		posted := make(chan func(), 2)
		svc := New("x11", func(fn func()) { posted <- fn })
		wantErr := errors.New("invalid parent")
		svc.ResolveParentWindow = func(_ context.Context, _ platform.Window, done func(ParentWindowResult, error)) {
			done(ParentWindowResult{}, wantErr)
		}
		var gotErr error
		svc.OpenFiles(context.Background(), platform.OpenOptions{Parent: stubParentWindow{}}, func(_ []string, err error) {
			gotErr = err
		})
		fn := <-posted
		fn()
		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("err = %v, want %v", gotErr, wantErr)
		}
	})

	t.Run("fallback-zenity-attach-and-release", func(t *testing.T) {
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		dir := t.TempDir()
		argsFile := filepath.Join(dir, "args")
		outFile := filepath.Join(dir, "chosen.txt")
		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\nprintf '%s\\n' '" + outFile + "'\n"
		if err := os.WriteFile(filepath.Join(dir, "zenity"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		posted := make(chan func(), 4)
		svc := New("x11", func(fn func()) { posted <- fn })
		var releases atomic.Int32
		svc.ResolveParentWindow = func(_ context.Context, _ platform.Window, done func(ParentWindowResult, error)) {
			done(ParentWindowResult{
				PortalID:    FormatX11ParentWindow(0x1234),
				AttachX11ID: 0x1234,
				Release:     func() { releases.Add(1) },
			}, nil)
		}
		var gotPaths []string
		var gotErr error
		doneCh := make(chan struct{})
		svc.OpenFiles(context.Background(), platform.OpenOptions{Title: "Attach", Parent: stubParentWindow{}}, func(paths []string, err error) {
			gotPaths, gotErr = paths, err
			close(doneCh)
		})
		deadline := time.After(5 * time.Second)
		for {
			select {
			case fn := <-posted:
				fn()
			case <-doneCh:
				if gotErr != nil || len(gotPaths) != 1 || gotPaths[0] != outFile {
					t.Fatalf("got (%v, %v), want ([%s], nil)", gotPaths, gotErr, outFile)
				}
				if got := releases.Load(); got != 1 {
					t.Fatalf("Release count = %d, want 1", got)
				}
				raw, err := os.ReadFile(argsFile)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(raw), "--attach=4660\n") {
					t.Fatalf("zenity args missing --attach=4660:\n%s", raw)
				}
				return
			case <-deadline:
				t.Fatal("timed out waiting for fallback zenity")
			}
		}
	})

	t.Run("services-close-blocks-deferred-resolution", func(t *testing.T) {
		posted := make(chan func(), 2)
		svc := New("wayland", func(fn func()) { posted <- fn })
		var releases atomic.Int32
		var finishResolve func(ParentWindowResult, error)
		svc.ResolveParentWindow = func(_ context.Context, _ platform.Window, done func(ParentWindowResult, error)) {
			finishResolve = done
		}
		var gotErr error
		svc.SaveFile(context.Background(), platform.SaveOptions{Parent: stubParentWindow{}}, func(_ string, err error) {
			gotErr = err
		})
		svc.Close()
		finishResolve(ParentWindowResult{
			PortalID: FormatWaylandParentWindow("late"),
			Release:  func() { releases.Add(1) },
		}, nil)
		(<-posted)()
		if !errors.Is(gotErr, platform.ErrCanceled) {
			t.Fatalf("err = %v, want ErrCanceled", gotErr)
		}
		if got := releases.Load(); got != 1 {
			t.Fatalf("Release count = %d, want 1", got)
		}
	})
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

func TestLinuxDesktopFileDialogDoneOnce(t *testing.T) {
	var posted []func()
	svc := New("x11", func(fn func()) { posted = append(posted, fn) })
	svc.ResolveParentWindow = func(_ context.Context, _ platform.Window, done func(ParentWindowResult, error)) {
		done(ParentWindowResult{}, errors.New("parent resolve failed"))
		done(ParentWindowResult{}, errors.New("duplicate parent resolve"))
	}
	var openCalls, saveCalls int
	svc.OpenFiles(context.Background(), platform.OpenOptions{Parent: stubParentWindow{}}, func(_ []string, _ error) {
		openCalls++
	})
	svc.SaveFile(context.Background(), platform.SaveOptions{Parent: stubParentWindow{}}, func(_ string, _ error) {
		saveCalls++
	})
	for _, fn := range posted {
		fn()
	}
	if openCalls != 1 || saveCalls != 1 {
		t.Fatalf("doneOnce calls = (open=%d, save=%d), want (1, 1)", openCalls, saveCalls)
	}

	// Duplicate successful parent resolutions must launch chooser once and run Release once.
	postedCh := make(chan func(), 4)
	svcOK := New("wayland", func(fn func()) { postedCh <- fn })
	var releases, fallbackBuilds, portalRuns, doneCalls atomic.Int32
	svcOK.ResolveParentWindow = func(_ context.Context, _ platform.Window, done func(ParentWindowResult, error)) {
		res := ParentWindowResult{
			PortalID: FormatWaylandParentWindow("dup-ok"),
			Release:  func() { releases.Add(1) },
		}
		done(res, nil)
		done(res, nil)
	}
	var gotPaths []string
	var gotErr error
	doneCh := make(chan struct{})
	svcOK.runFileChooser(
		context.Background(),
		stubParentWindow{},
		func(uint64) (string, []string) {
			fallbackBuilds.Add(1)
			return "", nil
		},
		func(string) ([]string, bool, error) {
			portalRuns.Add(1)
			return []string{"/tmp/ok.txt"}, true, nil
		},
		func(paths []string, err error) {
			if doneCalls.Add(1) == 1 {
				gotPaths = paths
				gotErr = err
				close(doneCh)
			}
		},
	)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case fn := <-postedCh:
			fn()
		case <-doneCh:
			if gotErr != nil || len(gotPaths) != 1 || gotPaths[0] != "/tmp/ok.txt" {
				t.Fatalf("dup success resolve result = (%v, %v), want ([/tmp/ok.txt], nil)", gotPaths, gotErr)
			}
			if fallbackBuilds.Load() != 1 || portalRuns.Load() != 1 || releases.Load() != 1 || doneCalls.Load() != 1 {
				t.Fatalf("dup success counts: fallback=%d portal=%d release=%d done=%d, want 1, 1, 1, 1",
					fallbackBuilds.Load(), portalRuns.Load(), releases.Load(), doneCalls.Load())
			}
			return
		case <-deadline:
			t.Fatal("timed out waiting for duplicate resolveParent test")
		}
	}
}
