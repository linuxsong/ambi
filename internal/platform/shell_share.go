package platform

import (
	"context"
	"io"
)

// CapabilitySupport describes how an optional host OS capability behaves in the
// active runtime environment. Values match ui.CapabilitySupport.
type CapabilitySupport uint8

const (
	// CapabilitySupported indicates the capability is supported natively.
	CapabilitySupported CapabilitySupport = iota
	// CapabilityUnsupported indicates the capability is not supported on this platform.
	CapabilityUnsupported
	// CapabilityRequiresPackage indicates the capability requires a packaged
	// application identity (such as a macOS .app bundle or Windows AUMID).
	CapabilityRequiresPackage
)

// ShellFiles is optionally implemented by platforms that expose host file
// manager reveal and recoverable OS trash operations (ADR-083 stage 4).
//
// Cross-platform behavior across the Tier-1 platforms (D1200):
//   - macOS: NSWorkspace activateFileViewerSelectingURLs: and
//     recycleURLs:completionHandler:.
//   - Linux (X11 / Wayland): xdg-desktop-portal OpenURI.OpenDirectory (>= v3),
//     then org.freedesktop.FileManager1.ShowItems, then xdg-open on the parent
//     directory for RevealFile; Portal Trash.TrashFile, then gio trash, then a
//     FreeDesktop Trash 1.0 same-filesystem rename for TrashFile.
//   - Windows: SHOpenFolderAndSelectItems and IFileOperation with
//     FOFX_RECYCLEONDELETE on an STA worker thread.
//   - Android, iOS, Web (js/wasm): ErrUnsupported.
//
// Implementations follow RunShellOperation's contract: done runs exactly once
// on the UI thread (never re-entrant), ctx is checked once right before the
// irreversible host call (ErrCanceled when it has ended), and the real host
// outcome is reported afterwards. Windows runs its work through
// RunShellOperation, Linux backends run theirs through
// OutboundBarrier.RunOperation, and macOS calls NSWorkspace on the main thread
// under OutboundBarrier while checking OutboundBarrier.Canceled(ctx) in the
// same run-loop turn, which gives the same contract. TrashFile never
// falls back to permanent deletion and leaves the source intact whenever it
// fails. During platform shutdown, OutboundBarrier.DrainOnShutdown may settle
// still-pending operations with ErrCanceled without blocking on unanswered host
// calls while preserving outcomes that have already settled.
type ShellFiles interface {
	RevealFile(ctx context.Context, path string, from Window, done func(error))
	TrashFile(ctx context.Context, path string, from Window, done func(error))
}

// ShellCanceled returns ErrCanceled when ctx has been canceled or its deadline
// has passed, and nil otherwise. Outbound shell backends call it once right
// before an irreversible host call (ADR-083 4.1.1).
func ShellCanceled(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ErrCanceled
	}
	return nil
}

// RunShellOperation runs op on a new goroutine and posts its result to done
// exactly once through post (the UI thread). op performs its preparation and
// availability probes first, calls ShellCanceled right before the irreversible
// host call, and then returns the real outcome; a later cancellation never
// replaces that outcome. A ctx that has already ended reports ErrCanceled
// without running op. This describes live ctx cancellation; platform exit
// uses OutboundBarrier.DrainOnShutdown to settle unanswered handles without
// blocking shutdown while preserving already-settled outcomes.
func RunShellOperation(ctx context.Context, post func(func()), done func(error), op func() error) {
	report := func(err error) {
		if done != nil {
			post(func() { done(err) })
		}
	}
	if err := ShellCanceled(ctx); err != nil {
		report(err)
		return
	}
	go func() { report(op()) }()
}

// ShareStreamFile carries a file without a guaranteed host filesystem path for
// mobile and web platforms (Android FileProvider/ContentProvider, iOS
// UIActivityItemSource, or Web navigator.share File blobs). Desktop backends
// share local files via ShareData.Clipboard.Files and return ErrUnsupported when
// only virtual streams are supplied.
type ShareStreamFile struct {
	Name     string
	MIMEType string
	Size     int64
	OpenRead func() (io.ReadCloser, error)
}

// ShareData describes a validated outbound share payload crossing the platform
// boundary.
type ShareData struct {
	// Clipboard carries text, HTML, PNG image, URLs, local file paths, and
	// optional custom representations.
	Clipboard ClipboardData
	// StreamFiles carries FileHandle entries without a local filesystem path.
	// Desktop backends that require filesystem paths return ErrUnsupported when
	// StreamFiles is non-empty.
	StreamFiles []ShareStreamFile
}

// ShareTarget is optionally implemented by platforms that present a native share
// sheet (ADR-083 stage 4).
//
// Cross-platform behavior across the Tier-1 platforms (D1200):
//   - macOS: NSSharingServicePicker anchored to anchor in top-left logical
//     window coordinates; ShareSupport returns CapabilitySupported.
//   - Windows: WinRT DataTransferManager / IDataTransferManagerInterop bound to
//     the target HWND (anchor unused); ShareSupport probes the target window (and
//     requires an AUMID / package identity when required by the host).
//   - Linux (X11 / Wayland): ShareSupport returns CapabilityUnsupported and
//     Share asynchronously reports ErrUnsupported.
//   - Android: Intent.ACTION_SEND / ACTION_SEND_MULTIPLE via Intent.createChooser
//     supporting both local paths and FileProvider streams (anchor ignored).
//   - iOS: UIActivityViewController presented from the window's root view
//     controller, with popoverPresentationController anchored to anchor on iPad.
//   - Web (js/wasm): navigator.share requiring transient user activation (anchor
//     ignored; reports ErrUnavailable without gesture or ErrUnsupported when
//     unsupported).
//
// Share validates the target window and invokes done exactly once,
// asynchronously on the UI thread (never re-entrant). nil means the host
// reported completion: a macOS sharing service finished, or on Windows the
// DataPackage raised ShareCompleted (Windows builds without ShareCanceled report
// nil once the data has been handed to the share broker). User dismissal, ctx
// cancellation, closing w, and a newer Share on the same window report
// ErrCanceled. Native resources are released in every case.
type ShareTarget interface {
	// ShareSupport probes whether native sharing is available on the host. When w
	// is non-nil, window-scoped backends (such as Windows WinRT
	// IDataTransferManagerInterop) probe with w.
	ShareSupport(w Window) CapabilitySupport
	// Share opens the host share UI for data anchored at anchor (window logical
	// coordinates, top-left origin).
	Share(ctx context.Context, w Window, data ShareData, anchor Rect, done func(error))
}

// StreamShareTarget is optionally implemented by ShareTarget platforms that
// natively support sharing non-local FileHandle streams (ShareData.StreamFiles).
// Platforms that do not implement StreamShareTarget (current desktop backends)
// are treated as unsupported for stream files without reading caller streams.
type StreamShareTarget interface {
	SupportsShareStreams() bool
}

// ShareStreamRetainer is optionally implemented by platform-backed FileHandles
// (such as Web File blobs or mobile content URIs) that can produce an
// independent retained ShareStreamFile synchronously on the UI thread without
// blocking on JS, IPC, or disk I/O.
type ShareStreamRetainer interface {
	RetainShareStream() (ShareStreamFile, error)
}
