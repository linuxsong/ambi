package core

import (
	"io"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
)

// spyFileHandle is a shared configurable platform.FileHandle test double for
// package core tests (file dialogs, external drag-and-drop, activation, data
// package ownership).
type spyFileHandle struct {
	name         string
	mime         string
	size         int64
	path         string
	openCalls    atomic.Int32
	closeCalls   atomic.Int32
	pathCalls    atomic.Int32
	onPath       func(call int32) string
	onClose      func()
	openReadFn   func() (io.ReadCloser, error)
	openWriteFn  func() (io.WriteCloser, error)
	closeErr     error
	panicOnClose string
	blockRead    chan struct{}
}

var _ platform.FileHandle = (*spyFileHandle)(nil)

func (f *spyFileHandle) Name() string { return f.name }

func (f *spyFileHandle) MIMEType() string { return f.mime }

func (f *spyFileHandle) Size() int64 { return f.size }

func (f *spyFileHandle) Path() string {
	n := f.pathCalls.Add(1)
	if f.onPath != nil {
		return f.onPath(n)
	}
	return f.path
}

func (f *spyFileHandle) OpenRead() (io.ReadCloser, error) {
	f.openCalls.Add(1)
	if f.blockRead != nil {
		<-f.blockRead
	}
	if f.openReadFn != nil {
		return f.openReadFn()
	}
	return nil, ErrUnsupported
}

func (f *spyFileHandle) OpenWrite() (io.WriteCloser, error) {
	if f.openWriteFn != nil {
		return f.openWriteFn()
	}
	return nil, ErrUnsupported
}

func (f *spyFileHandle) Close() error {
	f.closeCalls.Add(1)
	if f.onClose != nil {
		f.onClose()
	}
	if f.panicOnClose != "" {
		panic(f.panicOnClose)
	}
	return f.closeErr
}
