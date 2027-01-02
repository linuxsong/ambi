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
//     recycleURLs:completionHandler: on the main thread under OutboundBarrier.
//   - Linux (X11 / Wayland): xdg-desktop-portal OpenURI.OpenDirectory (>= v3),
//     then org.freedesktop.FileManager1.ShowItems, then xdg-open on the parent
//     directory for RevealFile; Portal Trash.TrashFile, then gio trash, then a
//     FreeDesktop Trash 1.0 same-filesystem rename for TrashFile. X11 and
//     Wayland TrashFile use OutboundBarrier.RunOperation, while Wayland
//     RevealFile requests an xdg_activation_token_v1 under
//     OutboundBarrier.Begin + OperationContext + Settle.
//   - Windows: SHOpenFolderAndSelectItems and IFileOperation with
//     FOFX_RECYCLEONDELETE on an STA worker thread under
//     OutboundBarrier.RunOperation, capturing the owner HWND on the UI thread
//     and rechecking IsWindow immediately before IFileOperation.
//   - Web (js/wasm): ErrUnsupported settled asynchronously via
//     OutboundBarrier.SettleImmediate (orthogonal to BFCache suspend/resume).
//   - Android, iOS: ErrUnsupported settled asynchronously via OutboundBarrier
//     once those mobile backends exist (mobile sandboxes do not expose a
//     desktop file-manager reveal or recoverable OS trash API).
//
// Implementations follow the unified OutboundBarrier contract: done runs
// asynchronously on the UI thread at most once (never re-entrant), and a nil
// done performs zero side effects once quitting begins. While the platform is
// open, ctx is checked right before the irreversible host call (ErrCanceled
// when ended), and the real host outcome is reported afterwards. TrashFile
// never falls back to permanent deletion and leaves the source intact whenever
// it fails. On Quit, BeginQuit synchronously cancels derived operation contexts
// and rejects new requests with ErrCanceled. On normal shutdown, BeginShutdown
// runs before Handler.Closed() to drop new calls silently, DrainOnShutdown
// delivers already-settled outcomes in FIFO order and settles still-pending
// operations with ErrCanceled without blocking on unanswered host calls, and
// MarkDead seals the barrier. On fatal abort, Abort seals the barrier with zero
// user callbacks.
type ShellFiles interface {
	RevealFile(ctx context.Context, path string, from Window, done func(error))
	TrashFile(ctx context.Context, path string, from Window, done func(error))
}

// LauncherFileSupport is optionally implemented by Launcher platforms whose
// local OpenFile availability differs from URL launching (such as Web workers
// or mobile sandboxes like iOS). Platforms implementing Launcher without
// implementing LauncherFileSupport are treated as CapabilitySupported; when
// implemented, any value other than CapabilitySupported fails closed and
// short-circuits core local-file routing before os.Stat.
type LauncherFileSupport interface {
	OpenFileSupport() CapabilitySupport
}

// ShellFileSupport is optionally implemented by ShellFiles platforms to report
// whether host file-manager reveal and recoverable OS trash operations are
// supported in the active runtime environment (such as Web workers or mobile
// sandboxes). Platforms implementing ShellFiles without implementing
// ShellFileSupport are treated as CapabilitySupported; when implemented, any
// value other than CapabilitySupported fails closed and short-circuits core
// local-file routing before os.Lstat.
type ShellFileSupport interface {
	ShellFilesSupport() CapabilitySupport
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
