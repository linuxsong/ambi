package ui

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type fakeFileDialogPlatform struct {
	platform.Platform
	posted     []func()
	openPaths  []string
	savePath   string
	openCancel bool
}

func (f *fakeFileDialogPlatform) Post(fn func()) {
	f.posted = append(f.posted, fn)
}

func (f *fakeFileDialogPlatform) drain() {
	for len(f.posted) > 0 {
		q := f.posted
		f.posted = nil
		for _, fn := range q {
			fn()
		}
	}
}

func (f *fakeFileDialogPlatform) OpenFiles(ctx context.Context, _ platform.OpenOptions, done func([]string, error)) {
	if ctx != nil && ctx.Err() != nil {
		f.Post(func() { done(nil, platform.ErrCanceled) })
		return
	}
	f.Post(func() {
		if ctx != nil && ctx.Err() != nil {
			done(nil, platform.ErrCanceled)
			return
		}
		done(f.openPaths, nil)
	})
}

func (f *fakeFileDialogPlatform) SaveFile(ctx context.Context, _ platform.SaveOptions, done func(string, error)) {
	if ctx != nil && ctx.Err() != nil {
		f.Post(func() { done("", platform.ErrCanceled) })
		return
	}
	f.Post(func() {
		if ctx != nil && ctx.Err() != nil {
			done("", platform.ErrCanceled)
			return
		}
		done(f.savePath, nil)
	})
}

func TestLocalFileHandleReadWriteAndMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.json")
	h := LocalFile(path)

	w, err := h.OpenWrite()
	if err != nil {
		t.Fatalf("OpenWrite: %v", err)
	}
	if _, err := io.WriteString(w, `{"ok":true}`); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close writer: %v", err)
	}

	if h.Name() != "sample.json" || h.Path() != path {
		t.Fatalf("Name=%q Path=%q", h.Name(), h.Path())
	}
	if mt := h.MIMEType(); mt == "" {
		t.Fatalf("expected non-empty MIME type for .json")
	}
	if h.Size() != int64(len(`{"ok":true}`)) {
		t.Fatalf("Size = %d", h.Size())
	}

	r, err := h.OpenRead()
	if err != nil {
		t.Fatalf("OpenRead: %v", err)
	}
	data, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || string(data) != `{"ok":true}` {
		t.Fatalf("ReadAll = %q, %v", data, err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close handle: %v", err)
	}

	empty := LocalFile("")
	if empty.Size() != -1 || empty.Name() != "" {
		t.Fatalf("empty handle metadata: name=%q size=%d", empty.Name(), empty.Size())
	}
	if _, err := empty.OpenRead(); err == nil {
		t.Fatal("expected OpenRead on empty path to fail")
	}
}

func TestActivationEventFilesConversion(t *testing.T) {
	plat := &fakeActivationPlatform{}
	app := newApp(plat, nil)

	var got []ActivationEvent
	app.OnActivation(func(ev ActivationEvent) {
		got = append(got, ev)
	})
	app.handlePlatformActivation(platform.ActivationPayload{
		Kind:  platform.ActivationFiles,
		Paths: []string{"/tmp/a.md", "/tmp/b.txt"},
	})
	for len(plat.posted) > 0 {
		q := plat.posted
		plat.posted = nil
		for _, fn := range q {
			fn()
		}
	}
	if len(got) != 1 || got[0].Kind != ActivationFiles || len(got[0].Files) != 2 {
		t.Fatalf("activation files = %+v", got)
	}
	if got[0].Files[0].Path() != filepath.FromSlash("/tmp/a.md") || got[0].Files[1].Name() != "b.txt" {
		t.Fatalf("file handles = %v, %v", got[0].Files[0].Path(), got[0].Files[1].Name())
	}
}

func TestOpenFilesAndSaveFileAsyncAndCancellation(t *testing.T) {
	t.Run("headless unsupported and non-reentrant", func(t *testing.T) {
		h := headless(t, emptyView())
		var errs []error
		var calledSync bool
		h.Run(func(a *App) {
			inCall := true
			a.OpenFiles(context.Background(), OpenFileOptions{}, func(_ []FileHandle, err error) {
				if inCall {
					calledSync = true
				}
				errs = append(errs, err)
			})
			a.SaveFile(context.Background(), SaveFileOptions{}, func(_ FileHandle, err error) {
				if inCall {
					calledSync = true
				}
				errs = append(errs, err)
			})
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			a.OpenFiles(ctx, OpenFileOptions{}, func(_ []FileHandle, err error) {
				if inCall {
					calledSync = true
				}
				errs = append(errs, err)
			})
			inCall = false
		})
		h.Settle()
		if calledSync {
			t.Fatal("done callback ran synchronously inside OpenFiles/SaveFile")
		}
		if len(errs) != 3 || !errors.Is(errs[0], ErrUnsupported) || !errors.Is(errs[1], ErrUnsupported) || !errors.Is(errs[2], ErrCanceled) {
			t.Fatalf("errors = %v, want [ErrUnsupported ErrUnsupported ErrCanceled]", errs)
		}
	})

	t.Run("fake platform file handles and context cancel", func(t *testing.T) {
		plat := &fakeFileDialogPlatform{
			openPaths: []string{"/tmp/one.txt", "/tmp/two.md"},
			savePath:  "/tmp/out.csv",
		}
		a := newApp(plat, nil)

		var opened []string
		var openErr error
		a.OpenFiles(context.Background(), OpenFileOptions{Multiple: true}, func(files []FileHandle, err error) {
			openErr = err
			for _, f := range files {
				opened = append(opened, f.Path())
			}
		})
		plat.drain()
		if openErr != nil || !reflect.DeepEqual(opened, []string{filepath.FromSlash("/tmp/one.txt"), filepath.FromSlash("/tmp/two.md")}) {
			t.Fatalf("OpenFiles = %v (%v)", opened, openErr)
		}

		ctx, cancel := context.WithCancel(context.Background())
		var saved FileHandle
		var saveErr error
		a.SaveFile(ctx, SaveFileOptions{}, func(file FileHandle, err error) {
			saved = file
			saveErr = err
		})
		cancel()
		plat.drain()
		if !errors.Is(saveErr, ErrCanceled) || saved != nil || a.unownedModalFilePanels != 0 {
			t.Fatalf("canceled SaveFile: handle=%v err=%v modal=%d", saved, saveErr, a.unownedModalFilePanels)
		}
	})
}
