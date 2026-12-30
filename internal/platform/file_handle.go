package platform

import (
	"context"
	"io"
)

// FileHandle represents a host-provided or sandboxed file reference that can be
// inspected and streamed without assuming direct OS path access on sandboxed,
// mobile, or web platforms (ADR-078 §5, ADR-084 §4.3.7, D2929).
//
// The 7-method shape mirrors core/ui's FileHandle contract byte-for-byte using
// only standard library types so higher layers can alias it directly.
type FileHandle interface {
	// Name returns the base display file name.
	Name() string
	// MIMEType returns the inferred or reported MIME content type, or "" if unknown.
	MIMEType() string
	// Size returns the file size in bytes, or -1 if unknown, inaccessible, or write-only.
	Size() int64
	// Path returns the underlying OS filesystem path when available, or "" on
	// virtual/sandboxed handles.
	Path() string
	// OpenRead opens the handle for sequential reading. Read-only handles may open
	// multiple independent readers; write-only handles return ErrUnsupported while
	// open and fs.ErrClosed after Close.
	OpenRead() (io.ReadCloser, error)
	// OpenWrite opens or creates the target for writing. Read-only handles return
	// ErrUnsupported while open and fs.ErrClosed after Close. Calling Close on the
	// returned writer before closing the handle commits the stream; closing the
	// handle while a write stream is still open aborts uncommitted data.
	OpenWrite() (io.WriteCloser, error)
	// Close releases any handle-level resources held by the FileHandle itself.
	// Calling Close more than once is idempotent and returns nil.
	Close() error
}

// StreamFileDialogs is optionally implemented by a Platform that presents open
// and save dialogs returning streaming FileHandle values instead of OS paths.
//
// Tier-1 platform contracts (D1200):
//   - macOS: NSOpenPanel / NSSavePanel with security-scoped URLs or local paths
//   - Windows: IFileOpenDialog / IFileSaveDialog
//   - Linux (X11/Wayland): xdg-desktop-portal FileChooser document FDs
//   - Android: Storage Access Framework (ACTION_OPEN_DOCUMENT / ACTION_CREATE_DOCUMENT)
//   - iOS: UIDocumentPickerViewController with security-scoped URLs
//   - Web: File System Access API (showOpenFilePicker / showSaveFilePicker) with
//     <input type="file"> (native cancel + change, Fail-Closed when absent) and
//     Blob <a download> fallback (D2929)
//
// Web capability and unloading boundaries (D2929):
//   - On Web Blob fallback, Writer.Close() returning nil means the bytes have
//     been fully assembled and handed off to the browser download flow (when
//     transient user activation is inactive, rendered as a non-blocking in-page
//     download bar entry the user can click or dismiss); it does not guarantee
//     durable disk persistence.
//   - On pagehide(persisted=false), the main thread synchronously releases DOM
//     elements, buffered chunks, ObjectURLs, relay/download bars, and browser
//     handles, issues best-effort writable.abort(), and stops delivering results.
//     Go/Worker-side abortAllIO, single-settlement ErrCanceled callbacks, and
//     terminal zero counters are guaranteed for Quit, ShowFatalMessage, and
//     delivered graceful unloads; abrupt browser tab kills remain best-effort.
//   - A nil ctx is tolerated; when ctx != nil and already canceled, cancellation
//     takes precedence and reports ErrCanceled. User dismissal reports (nil, nil);
//     programmatic/lifecycle aborts report (nil, ErrCanceled).
type StreamFileDialogs interface {
	// OpenFileHandles presents a file open dialog and delivers handles on the UI
	// thread. User cancellation invokes done(nil, nil); abort or ctx cancellation
	// invokes done(nil, ErrCanceled). Native backends must guard done with a
	// per-request sync.Once so duplicate native triggers are silently suppressed
	// and done executes at most once.
	OpenFileHandles(ctx context.Context, opts OpenOptions, done func(handles []FileHandle, err error))
	// SaveFileHandle presents a save dialog and delivers a write-only handle on
	// the UI thread. User cancellation invokes done(nil, nil); abort or ctx
	// cancellation invokes done(nil, ErrCanceled). Native backends must guard done
	// with a per-request sync.Once so duplicate native triggers are silently
	// suppressed and done executes at most once.
	SaveFileHandle(ctx context.Context, opts SaveOptions, done func(handle FileHandle, err error))
}
