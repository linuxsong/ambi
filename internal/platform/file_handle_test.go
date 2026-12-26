package platform

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"testing"
)

type stubFileHandle struct {
	name   string
	mime   string
	size   int64
	path   string
	closed bool
}

func (s *stubFileHandle) Name() string     { return s.name }
func (s *stubFileHandle) MIMEType() string { return s.mime }
func (s *stubFileHandle) Size() int64      { return s.size }
func (s *stubFileHandle) Path() string     { return s.path }
func (s *stubFileHandle) OpenRead() (io.ReadCloser, error) {
	if s.closed {
		return nil, fs.ErrClosed
	}
	return nil, ErrUnsupported
}
func (s *stubFileHandle) OpenWrite() (io.WriteCloser, error) {
	if s.closed {
		return nil, fs.ErrClosed
	}
	return nil, ErrUnsupported
}
func (s *stubFileHandle) Close() error {
	s.closed = true
	return nil
}

type stubStreamFileDialogs struct{}

func (stubStreamFileDialogs) OpenFileHandles(_ context.Context, _ OpenOptions, done func([]FileHandle, error)) {
	if done != nil {
		done(nil, nil)
	}
}

func (stubStreamFileDialogs) SaveFileHandle(_ context.Context, _ SaveOptions, done func(FileHandle, error)) {
	if done != nil {
		done(nil, nil)
	}
}

var (
	_ FileHandle        = (*stubFileHandle)(nil)
	_ StreamFileDialogs = stubStreamFileDialogs{}
)

func TestFileHandleAndStreamFileDialogsContracts(t *testing.T) {
	h := &stubFileHandle{name: "demo.bin", mime: "application/octet-stream", size: -1}
	if h.Name() != "demo.bin" || h.MIMEType() != "application/octet-stream" || h.Size() != -1 || h.Path() != "" {
		t.Fatalf("unexpected handle metadata: name=%q mime=%q size=%d path=%q", h.Name(), h.MIMEType(), h.Size(), h.Path())
	}
	if err := h.Close(); err != nil {
		t.Fatalf("first Close = %v, want nil", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}
	if _, err := h.OpenRead(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenRead after Close = %v, want fs.ErrClosed", err)
	}
	if _, err := h.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenWrite after Close = %v, want fs.ErrClosed", err)
	}

	var d StreamFileDialogs = stubStreamFileDialogs{}
	openCalled := false
	saveCalled := false
	d.OpenFileHandles(context.Background(), OpenOptions{}, func(hs []FileHandle, err error) {
		openCalled = true
		if hs != nil || err != nil {
			t.Fatalf("OpenFileHandles = (%v, %v), want (nil, nil)", hs, err)
		}
	})
	d.SaveFileHandle(context.Background(), SaveOptions{}, func(fh FileHandle, err error) {
		saveCalled = true
		if fh != nil || err != nil {
			t.Fatalf("SaveFileHandle = (%v, %v), want (nil, nil)", fh, err)
		}
	})
	if !openCalled || !saveCalled {
		t.Fatalf("callbacks not invoked: open=%t save=%t", openCalled, saveCalled)
	}
}
