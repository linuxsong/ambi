package core

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/linuxsong/ambi/internal/platform"
)

// FileHandle represents an owned file resource crossing framework boundaries
// (clipboard, file dialogs, external drag-and-drop, and Resource[T]).
//
// Callers own returned handles and must call Close when done. Metadata methods
// remain readable after Close; OpenRead and OpenWrite return fs.ErrClosed.
//
// Custom non-pointer FileHandle value types (struct values rather than pointer
// receivers) MUST keep Close idempotent and MUST NOT share mutable external
// destructible state across value copies. If a handle manages shared
// destructible OS/native state, implement FileHandle with a pointer receiver
// (or wrap in a reference-counted handle / opt out via WithDispose[T](nil)).
type FileHandle interface {
	Name() string
	MIMEType() string
	Size() int64
	Path() string
	OpenRead() (io.ReadCloser, error)
	OpenWrite() (io.WriteCloser, error)
	Close() error
}

var (
	_ platform.FileHandle = (FileHandle)(nil)
	_ FileHandle          = (platform.FileHandle)(nil)
)

var errInvalidFileHandlePath = fmt.Errorf("%w: invalid file path", ErrInvalidInput)

// Seam hooks for deterministic fault/concurrency testing; zero struct overhead.
var (
	localFileOpen        = os.Open
	localFileCreateTemp  = os.CreateTemp
	localFileRename      = os.Rename
	localFileRemove      = os.Remove
	localFileOnAbortWait func()
)

type localFileState uint8

const (
	localFileOpenState    localFileState = iota // accepting OpenRead / OpenWrite
	localFileClosingState                       // rejecting new writers; aborting Open & awaiting Committing
	localFileClosedState                        // all writers terminal; closeDone closed
)

type stagedWriterState uint8

const (
	stagedWriterOpen       stagedWriterState = iota // active, registered in f.active
	stagedWriterCommitting                          // won f.mu commit slot; running off-lock Close + Rename
	stagedWriterAborting                            // aborted by f.Close(); running off-lock temp cleanup before done closes
	stagedWriterCommitted                           // Rename succeeded; closeErr == nil
	stagedWriterFailed                              // tmp.Close or os.Rename failed; closeErr != nil
	stagedWriterAborted                             // cleanup finished after f.Close() abort; closeErr includes fs.ErrClosed
)

type localFileHandle struct {
	path       string
	mu         sync.Mutex // unique acyclic lock order: f.mu -> w.mu
	state      localFileState
	closeDone  chan struct{}
	active     []*localStagedWriter
	committing int
	commitCond *sync.Cond
}

type localStagedWriter struct {
	handle     *localFileHandle
	targetPath string
	tmpPath    string
	mu         sync.Mutex
	tmp        *os.File
	state      stagedWriterState
	done       chan struct{}
	closeErr   error
}

// LocalFile returns a FileHandle backed by path on the local filesystem.
// Non-empty paths without NUL bytes are normalized with filepath.Clean.
// Empty paths and paths containing NUL bytes are preserved verbatim and fail
// OpenRead/OpenWrite with an error wrapping ErrInvalidInput.
func LocalFile(path string) FileHandle {
	clean := path
	if path != "" && !strings.ContainsRune(path, '\x00') {
		clean = filepath.Clean(path)
	}
	f := &localFileHandle{path: clean}
	f.commitCond = sync.NewCond(&f.mu)
	return f
}

func validateLocalFilePath(path string) error {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return errInvalidFileHandlePath
	}
	return nil
}

func isExistingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func removeStagedTemp(tmpPath string) error {
	if tmpPath == "" {
		return nil
	}
	err := localFileRemove(tmpPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func cleanupStagedTemp(tmp *os.File, tmpPath string) error {
	var closeErr error
	if tmp != nil {
		closeErr = tmp.Close()
	}
	return errors.Join(closeErr, removeStagedTemp(tmpPath))
}

func (f *localFileHandle) isOpen() bool {
	f.mu.Lock()
	open := f.state == localFileOpenState
	f.mu.Unlock()
	return open
}

func (f *localFileHandle) Name() string {
	if f.path == "" {
		return ""
	}
	return filepath.Base(f.path)
}

func (f *localFileHandle) MIMEType() string {
	if f.path == "" {
		return ""
	}
	ext := filepath.Ext(f.path)
	if ext == "" {
		return ""
	}
	return mime.TypeByExtension(ext)
}

func (f *localFileHandle) Path() string {
	return f.path
}

func (f *localFileHandle) Size() int64 {
	if f.path == "" || strings.ContainsRune(f.path, '\x00') {
		return -1
	}
	info, err := os.Stat(f.path)
	if err != nil || info.IsDir() {
		return -1
	}
	return info.Size()
}

func (f *localFileHandle) OpenRead() (io.ReadCloser, error) {
	if !f.isOpen() {
		return nil, fs.ErrClosed
	}
	if err := validateLocalFilePath(f.path); err != nil {
		return nil, err
	}
	file, err := localFileOpen(f.path)
	if err != nil {
		return nil, err
	}
	info, statErr := file.Stat()
	if statErr != nil {
		return nil, errors.Join(statErr, file.Close())
	}
	if info.IsDir() {
		return nil, errors.Join(ErrUnsupported, file.Close())
	}
	if !f.isOpen() {
		return nil, errors.Join(fs.ErrClosed, file.Close())
	}
	return file, nil
}

func (f *localFileHandle) OpenWrite() (io.WriteCloser, error) {
	if !f.isOpen() {
		return nil, fs.ErrClosed
	}
	if err := validateLocalFilePath(f.path); err != nil {
		return nil, err
	}
	if isExistingDir(f.path) {
		return nil, ErrUnsupported
	}
	tmp, err := localFileCreateTemp(filepath.Dir(f.path), ".ambi-write-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	f.mu.Lock()
	if f.state != localFileOpenState {
		f.mu.Unlock()
		return nil, errors.Join(fs.ErrClosed, cleanupStagedTemp(tmp, tmpPath))
	}
	w := &localStagedWriter{
		handle:     f,
		targetPath: f.path,
		tmpPath:    tmpPath,
		tmp:        tmp,
		state:      stagedWriterOpen,
	}
	f.active = append(f.active, w)
	f.mu.Unlock()
	return w, nil
}

func (f *localFileHandle) detachActiveWriterLocked(target *localStagedWriter) {
	for i, w := range f.active {
		if w == target {
			f.active = slices.Delete(f.active, i, i+1)
			return
		}
	}
}

func (f *localFileHandle) Close() error {
	f.mu.Lock()
	switch f.state {
	case localFileClosedState:
		f.mu.Unlock()
		return nil
	case localFileClosingState:
		done := f.closeDone
		f.mu.Unlock()
		<-done
		return nil
	default:
	}
	f.state = localFileClosingState
	done := make(chan struct{})
	f.closeDone = done
	pending := f.active
	f.active = nil
	f.mu.Unlock()

	var errs []error
	for _, w := range pending {
		w.mu.Lock()
		var (
			tmp       *os.File
			tmpPath   string
			abortDone chan struct{}
		)
		if w.state == stagedWriterOpen {
			tmp, tmpPath = w.tmp, w.tmpPath
			w.tmp, w.tmpPath = nil, ""
			abortDone = make(chan struct{})
			w.done = abortDone
			w.state = stagedWriterAborting
		}
		w.mu.Unlock()
		if abortDone != nil {
			if err := cleanupStagedTemp(tmp, tmpPath); err != nil {
				errs = append(errs, err)
			}
			w.mu.Lock()
			w.state = stagedWriterAborted
			w.closeErr = fs.ErrClosed
			close(abortDone)
			w.mu.Unlock()
		}
	}

	f.mu.Lock()
	for f.committing > 0 {
		f.commitCond.Wait()
	}
	f.state = localFileClosedState
	close(done)
	f.mu.Unlock()
	return errors.Join(errs...)
}

func (w *localStagedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state != stagedWriterOpen || w.tmp == nil {
		return 0, fs.ErrClosed
	}
	return w.tmp.Write(p)
}

func (w *localStagedWriter) Close() error {
	f := w.handle
	// Unique acyclic lock order: f.mu -> w.mu. All blocking disk I/O runs
	// strictly outside both locks while done coordinates concurrent w.Close().
	f.mu.Lock()
	w.mu.Lock()
	switch w.state {
	case stagedWriterCommitting, stagedWriterAborting:
		done := w.done
		st := w.state
		w.mu.Unlock()
		f.mu.Unlock()
		if st == stagedWriterAborting && localFileOnAbortWait != nil {
			localFileOnAbortWait()
		}
		<-done
		w.mu.Lock()
		err := w.closeErr
		w.mu.Unlock()
		return err
	case stagedWriterCommitted, stagedWriterFailed, stagedWriterAborted:
		err := w.closeErr
		w.mu.Unlock()
		f.mu.Unlock()
		return err
	default:
	}

	f.detachActiveWriterLocked(w)
	tmp, tmpPath, targetPath := w.tmp, w.tmpPath, w.targetPath
	w.tmp, w.tmpPath, w.targetPath = nil, "", ""
	aborted := f.state != localFileOpenState
	done := make(chan struct{})
	w.done = done
	w.state = stagedWriterCommitting
	f.committing++
	w.mu.Unlock()
	f.mu.Unlock()

	var termState stagedWriterState
	var termErr error
	if aborted {
		termState = stagedWriterAborted
		termErr = errors.Join(fs.ErrClosed, cleanupStagedTemp(tmp, tmpPath))
	} else {
		termState, termErr = commitStagedTemp(tmp, tmpPath, targetPath)
	}

	w.mu.Lock()
	w.state = termState
	w.closeErr = termErr
	close(done)
	w.mu.Unlock()

	f.mu.Lock()
	f.committing--
	if f.committing == 0 {
		f.commitCond.Broadcast()
	}
	f.mu.Unlock()
	return termErr
}

func commitStagedTemp(tmp *os.File, tmpPath, targetPath string) (stagedWriterState, error) {
	if closeErr := tmp.Close(); closeErr != nil {
		return stagedWriterFailed, errors.Join(closeErr, removeStagedTemp(tmpPath))
	}
	if renameErr := localFileRename(tmpPath, targetPath); renameErr != nil {
		if errors.Is(renameErr, syscall.EISDIR) || isExistingDir(targetPath) {
			renameErr = ErrUnsupported
		}
		return stagedWriterFailed, errors.Join(renameErr, removeStagedTemp(tmpPath))
	}
	return stagedWriterCommitted, nil
}
